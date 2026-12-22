package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/session"
	"github.com/xDarkicex/libra-skill/internal/store"
)

// Default resource bounds for the restricted script runner (§12).
const (
	DefaultTimeout        = 30 * time.Second
	DefaultMaxOutputBytes = 1024 * 1024 // 1 MiB per stream
)

// Sentinel errors returned by the restricted script runner.
var (
	ErrUntrustedScript   = errors.New("script is not trusted for its current content hash")
	ErrScriptNotDeclared = errors.New("script is not declared in the published skill manifest")
	ErrPathContainment   = errors.New("script path violates containment boundary")
	ErrModeRefused       = errors.New("execution mode forbids non-read-only script")
	ErrScriptTimeout     = errors.New("script exceeded wall-clock timeout")
	ErrOutputCapExceeded = errors.New("script exceeded stdout/stderr capture limit")
	ErrInputCapExceeded  = errors.New("script input exceeds its evidence binding limit")
	ErrScriptFailed      = errors.New("script exited with non-zero status")
)

// ReceiptObserver runs after the session lock is released. The snapshot
// includes the new receipt as its last run. Its reply is advisory only.
type ReceiptObserver func(root string, saved *session.Session) string

// ExecRequest describes one restricted script invocation.
type ExecRequest struct {
	Observe         ReceiptObserver
	Root            string
	SkillDir        string
	SkillName       string
	ScriptName      string
	Args            []string
	SessionID       string
	MaxOutputBytes  int
	TimeoutOverride time.Duration
}

// ExecResult is the structured output of one script execution (§12).
type ExecResult struct {
	Advisory   string `json:"advisory,omitempty"`
	SkillName  string `json:"skill_name"`
	ScriptName string `json:"script_name"`
	SHA256     string `json:"sha256"`
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	DurationMS int64  `json:"duration_ms"`
	SessionID  string `json:"session_id,omitempty"`
}

type resolvedScript struct {
	skillDir   string
	skill      model.Skill
	resource   model.Resource
	mode       model.ExecutionMode
	scratchDir string
	ephemeral  bool
}

// Run executes a declared, explicitly trusted script from the immutable object
// store within a restricted environment and process-group timeout (§12).
func Run(ctx context.Context, req ExecRequest) (*ExecResult, error) {
	if err := validateScriptName(req.ScriptName); err != nil {
		return nil, err
	}
	resolved, err := resolveScriptTarget(ctx, req)
	if err != nil {
		return nil, err
	}
	if resolved.ephemeral {
		defer os.RemoveAll(resolved.scratchDir)
	}
	if err := enforcePolicyAndTrust(req.Root, resolved); err != nil {
		return nil, err
	}
	execPath, cleanup, err := materializePinnedScript(resolved)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	evidence, err := prepareScriptEvidence(&req, resolved)
	if err != nil {
		return nil, err
	}
	defer evidence.cleanup()
	res, runErr := executeProcess(ctx, req, resolved, execPath)
	return res, errors.Join(runErr, recordSessionScriptRun(req, res, evidence))
}

const maxRecordedScriptOutput = 32 * 1024

type scriptEvidence struct {
	inputSHA256 string
	inputFields map[string]string
	bound       bool
	inputPath   string
}

func (e scriptEvidence) cleanup() {
	if e.inputPath != "" {
		_ = os.Remove(e.inputPath) // best effort removal of the input snapshot
	}
}

func prepareScriptEvidence(req *ExecRequest, resolved *resolvedScript) (scriptEvidence, error) {
	if req.SessionID == "" || !session.HasBoundEvidence(resolved.skill.OutputSchema) {
		return scriptEvidence{}, nil
	}
	e := scriptEvidence{bound: true}
	limit := session.BoundScriptInputLimit(resolved.skill.OutputSchema, resolved.resource.Name)
	raw, err := snapshotEvidenceInput(req, resolved.scratchDir, &e, limit)
	if err != nil {
		e.cleanup()
		return scriptEvidence{}, err
	}
	e.inputSHA256, e.inputFields = session.FingerprintScriptInput(raw)
	if err := beginBoundScriptRun(req); err != nil {
		e.cleanup()
		return scriptEvidence{}, err
	}
	return e, nil
}

func snapshotEvidenceInput(req *ExecRequest, scratchDir string, e *scriptEvidence, limit int64) ([]byte, error) {
	argCount := len(req.Args)
	if argCount == 1 && !strings.HasPrefix(req.Args[0], "--input=") {
		if limit > 0 && int64(len(req.Args[0])) > limit {
			return nil, evidenceInputCapError(limit)
		}
		return []byte(req.Args[0]), nil
	}
	var path string
	switch {
	case argCount == 1 && strings.HasPrefix(req.Args[0], "--input="):
		path = strings.TrimPrefix(req.Args[0], "--input=")
	case argCount == 2 && req.Args[0] == "--input":
		path = req.Args[1]
	default:
		return nil, errors.New("a bound script requires one JSON argument or --input <file>")
	}
	return copyEvidenceInput(req, scratchDir, path, e, limit)
}

func copyEvidenceInput(req *ExecRequest, scratchDir, path string, e *scriptEvidence, limit int64) ([]byte, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(scratchDir, path)
	}
	raw, err := readEvidenceInput(path, limit)
	if err != nil {
		return nil, fmt.Errorf("read script input: %w", err)
	}
	f, err := os.CreateTemp(scratchDir, "script-input-*.json")
	if err != nil {
		return nil, fmt.Errorf("create script input snapshot: %w", err)
	}
	e.inputPath = f.Name()
	_, writeErr := f.Write(raw)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return nil, fmt.Errorf("write script input snapshot: %w", err)
	}
	req.Args = []string{"--input", e.inputPath}
	return raw, nil
}

func readEvidenceInput(path string, limit int64) ([]byte, error) {
	if limit == 0 {
		return os.ReadFile(path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(data)) > limit {
		return nil, evidenceInputCapError(limit)
	}
	return data, err
}

func evidenceInputCapError(limit int64) error {
	return fmt.Errorf("%w of %d bytes", ErrInputCapExceeded, limit)
}

func beginBoundScriptRun(req *ExecRequest) error {
	sStore := session.NewStore(req.Root)
	_, err := sStore.Mutate(req.SessionID, func(s *session.Session) (bool, error) {
		switch s.Status {
		case session.StatusActive, session.StatusReadyToFinish:
			s.PendingScriptRuns++
			return true, nil
		default:
			return false, fmt.Errorf("%w: cannot add evidence to a %s session", session.ErrSessionConflict, s.Status)
		}
	})
	return err
}

func recordSessionScriptRun(req ExecRequest, res *ExecResult, evidence scriptEvidence) error {
	if req.SessionID == "" || (res == nil && !evidence.bound) {
		return nil
	}
	rec := makeScriptRunRecord(req, res, evidence)
	sStore := session.NewStore(req.Root)
	saved, err := sStore.Mutate(req.SessionID, func(s *session.Session) (bool, error) {
		if evidence.bound {
			s.PendingScriptRuns--
		}
		s.ScriptRuns = append(s.ScriptRuns, rec)
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("record session script evidence: %w", err)
	}
	if req.Observe != nil && res != nil {
		res.Advisory = req.Observe(req.Root, saved)
	}
	return nil
}

func makeScriptRunRecord(req ExecRequest, res *ExecResult, evidence scriptEvidence) session.ScriptRunRecord {
	rec := session.ScriptRunRecord{
		ScriptName:  req.ScriptName,
		ExitCode:    -1,
		InputSHA256: evidence.inputSHA256,
		InputFields: evidence.inputFields,
		RanAt:       time.Now().UTC().Format(time.RFC3339),
	}
	if res == nil {
		return rec
	}
	rec.ScriptName = res.ScriptName
	rec.SHA256 = res.SHA256
	rec.ExitCode = res.ExitCode
	rec.Stdout = truncateScriptOutput(res.Stdout, maxRecordedScriptOutput)
	rec.Stderr = truncateScriptOutput(res.Stderr, maxRecordedScriptOutput)
	rec.DurationMS = res.DurationMS
	if evidence.bound {
		rec.Outcome = session.ReadScriptOutcome(res.Stdout)
	}
	return rec
}

func truncateScriptOutput(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[:limit]
}

// VerifyContainedPath verifies that target resolves strictly inside root after
// canonicalizing symlinks and relative segments (§12).
func VerifyContainedPath(root string, target string) error {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("%w: resolve root: %v", ErrPathContainment, err)
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return fmt.Errorf("%w: resolve target: %v", ErrPathContainment, err)
	}
	rel, err := filepath.Rel(realRoot, realTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%w: %q escapes %q", ErrPathContainment, target, root)
	}
	return nil
}

func validateScriptName(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("%w: empty or dot script name", ErrPathContainment)
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return fmt.Errorf("%w: script name %q must not contain path separators", ErrPathContainment, name)
	}
	return nil
}

func resolveScriptTarget(ctx context.Context, req ExecRequest) (*resolvedScript, error) {
	if req.SessionID != "" {
		return resolveFromSession(ctx, req)
	}
	return resolveFromPublished(ctx, req)
}

func resolveFromSession(ctx context.Context, req ExecRequest) (*resolvedScript, error) {
	sStore := session.NewStore(req.Root)
	sess, err := sStore.Load(req.SessionID)
	if err != nil {
		return nil, err
	}
	if sess.SkillName != req.SkillName {
		return nil, fmt.Errorf("%w: session belongs to %q, not %q", session.ErrSessionConflict, sess.SkillName, req.SkillName)
	}
	st, err := store.OpenExisting(ctx, sess.SkillDir, sess.SkillName)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	if err := verifySessionIdentity(ctx, st, sess); err != nil {
		return nil, err
	}
	skill, res, err := lookupScriptAtLSN(ctx, st, sess.PinnedLSN, req.ScriptName)
	if err != nil {
		return nil, err
	}
	scratchDir, err := sStore.ScratchDir(sess.SessionID)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(scratchDir, 0o700); err != nil {
		return nil, err
	}
	return &resolvedScript{
		skillDir:   sess.SkillDir,
		skill:      *skill,
		resource:   res,
		mode:       sess.Mode,
		scratchDir: scratchDir,
	}, nil
}

func verifySessionIdentity(ctx context.Context, st *store.Store, sess *session.Session) error {
	cur, err := st.PublishedSkill(ctx)
	if err != nil {
		return err
	}
	if cur.SkillID != sess.SkillID || cur.DBID != sess.DBID {
		return fmt.Errorf("%w: skill identity changed since session start", session.ErrIdentityMismatch)
	}
	return nil
}

func resolveFromPublished(ctx context.Context, req ExecRequest) (*resolvedScript, error) {
	st, err := store.OpenExisting(ctx, req.SkillDir, req.SkillName)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	cur, err := st.PublishedSkill(ctx)
	if err != nil {
		return nil, err
	}
	lsn := cur.PublishedLSN
	if lsn == 0 {
		lsn, err = st.LatestLSN(ctx)
		if err != nil {
			return nil, err
		}
	}
	skill, res, err := lookupScriptAtLSN(ctx, st, lsn, req.ScriptName)
	if err != nil {
		return nil, err
	}
	scratchDir, err := os.MkdirTemp("", "libra-skill-run-*")
	if err != nil {
		return nil, fmt.Errorf("create scratch dir: %w", err)
	}
	return &resolvedScript{
		skillDir:   req.SkillDir,
		skill:      *skill,
		resource:   res,
		mode:       skill.Mode,
		scratchDir: scratchDir,
		ephemeral:  true,
	}, nil
}

func lookupScriptAtLSN(ctx context.Context, st *store.Store, lsn uint64, name string) (*model.Skill, model.Resource, error) {
	skill, err := st.PublishedSkillAtLSN(ctx, lsn)
	if err != nil {
		return nil, model.Resource{}, err
	}
	resources, err := st.ResourcesAtLSN(ctx, lsn)
	if err != nil {
		return nil, model.Resource{}, err
	}
	for _, r := range resources {
		if r.Kind == model.ResourceScript && (r.Name == name || r.ID == name) {
			return skill, r, nil
		}
	}
	return nil, model.Resource{}, fmt.Errorf("%w: %q", ErrScriptNotDeclared, name)
}

func enforcePolicyAndTrust(root string, resolved *resolvedScript) error {
	if resolved.mode == model.ModeReadOnly && !resolved.resource.ReadOnly {
		return fmt.Errorf("%w: script %q is not marked read_only under mode=read_only", ErrModeRefused, resolved.resource.Name)
	}
	if !store.ValidSHA256(resolved.resource.SHA256) {
		return fmt.Errorf("%w: malformed script sha256 %q", ErrPathContainment, resolved.resource.SHA256)
	}
	trusted, err := NewTrustStore(root).IsTrusted(resolved.skill.SkillID, resolved.resource.Name, resolved.resource.SHA256)
	if err != nil {
		return err
	}
	if !trusted {
		return fmt.Errorf("%w: run `libra-skill trust %s %s` to approve sha256:%s",
			ErrUntrustedScript, resolved.skill.Name, resolved.resource.Name, shortHash(resolved.resource.SHA256))
	}
	return nil
}

func shortHash(h string) string {
	if len(h) <= 12 {
		return h
	}
	return h[:12]
}

func materializePinnedScript(resolved *resolvedScript) (string, func(), error) {
	objRoot := filepath.Join(resolved.skillDir, store.ObjectsDir, store.ObjectsSHA256Dir)
	objPath, err := store.ObjectPath(resolved.skillDir, resolved.resource.SHA256)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %v", ErrPathContainment, err)
	}
	if err := VerifyContainedPath(objRoot, objPath); err != nil {
		return "", nil, err
	}
	data, err := store.GetObject(resolved.skillDir, resolved.resource.SHA256)
	if err != nil {
		return "", nil, err
	}
	tmp, err := os.CreateTemp(resolved.scratchDir, ".exec-*")
	if err != nil {
		return "", nil, fmt.Errorf("stage executable: %w", err)
	}
	execPath := tmp.Name()
	if err := writeExecutable(tmp, execPath, data); err != nil {
		_ = os.Remove(execPath)
		return "", nil, err
	}
	return execPath, func() { _ = os.Remove(execPath) }, nil
}

func writeExecutable(f *os.File, path string, data []byte) error {
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Chmod(path, 0o700)
}

func executeProcess(ctx context.Context, req ExecRequest, resolved *resolvedScript, execPath string) (*ExecResult, error) {
	timeout := resolveTimeout(req, resolved.resource)
	maxBytes := req.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxOutputBytes
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	stdout := newCappedBuffer(maxBytes, cancel)
	stderr := newCappedBuffer(maxBytes, cancel)

	cmd := exec.Command(execPath, req.Args...)
	cmd.Dir = resolved.scratchDir
	cmd.Env = buildAllowedEnv(resolved.skillDir, resolved.scratchDir, req.SessionID)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start script %q: %w", resolved.resource.Name, err)
	}
	waitErr := waitWithProcessGroupKill(runCtx, cmd)
	dur := time.Since(start)

	return buildExecResult(req, resolved, stdout, stderr, dur, runCtx.Err(), waitErr)
}

func resolveTimeout(req ExecRequest, res model.Resource) time.Duration {
	if req.TimeoutOverride > 0 {
		return req.TimeoutOverride
	}
	if res.TimeoutMS > 0 {
		return time.Duration(res.TimeoutMS) * time.Millisecond
	}
	return DefaultTimeout
}

const postKillDrainTimeout = 2 * time.Second

func killProcessGroup(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err == nil || errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return fmt.Errorf("kill process group %d: %w", cmd.Process.Pid, err)
}

func waitWithProcessGroupKill(ctx context.Context, cmd *exec.Cmd) error {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		killErr := killProcessGroup(cmd)
		select {
		case err := <-done:
			return errors.Join(err, killErr)
		case <-time.After(postKillDrainTimeout):
			return errors.Join(ctx.Err(), killErr)
		}
	}
}

func buildExecResult(
	req ExecRequest,
	resolved *resolvedScript,
	stdout *cappedBuffer,
	stderr *cappedBuffer,
	dur time.Duration,
	ctxErr error,
	waitErr error,
) (*ExecResult, error) {
	res := &ExecResult{
		SkillName:  resolved.skill.Name,
		ScriptName: resolved.resource.Name,
		SHA256:     resolved.resource.SHA256,
		Stdout:     stdout.String(),
		Stderr:     stderr.String(),
		DurationMS: dur.Milliseconds(),
		SessionID:  req.SessionID,
	}
	if stdout.Overflowed() || stderr.Overflowed() {
		res.ExitCode = -1
		return res, fmt.Errorf("%w: output exceeded %d bytes", ErrOutputCapExceeded, stdout.max)
	}
	if errors.Is(ctxErr, context.DeadlineExceeded) {
		res.ExitCode = -1
		return res, fmt.Errorf("%w: timed out after %dms", ErrScriptTimeout, dur.Milliseconds())
	}
	return classifyExitError(res, waitErr)
}

func classifyExitError(res *ExecResult, waitErr error) (*ExecResult, error) {
	if waitErr == nil {
		res.ExitCode = 0
		return res, nil
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		res.ExitCode = exitErr.ExitCode()
		return res, fmt.Errorf("%w: exited with status %d", ErrScriptFailed, res.ExitCode)
	}
	res.ExitCode = -1
	return res, fmt.Errorf("%w: %w", ErrScriptFailed, waitErr)
}

// buildAllowedEnv constructs the explicit minimal environment allowlist (§12).
func buildAllowedEnv(skillDir string, scratchDir string, sessionID string) []string {
	env := make([]string, 0, 7)
	for _, key := range []string{"PATH", "HOME", "TMPDIR", "LANG"} {
		if val, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+val)
		}
	}
	env = append(env,
		"LIBRA_SKILL_SKILL_DIR="+skillDir,
		"LIBRA_SKILL_SCRATCH="+scratchDir,
	)
	if sessionID != "" {
		env = append(env, "LIBRA_SKILL_SESSION_ID="+sessionID)
	}
	return env
}

type cappedBuffer struct {
	mu         sync.Mutex
	buf        bytes.Buffer
	max        int
	overflowed bool
	onOverflow func()
}

func newCappedBuffer(max int, onOverflow func()) *cappedBuffer {
	return &cappedBuffer{max: max, onOverflow: onOverflow}
}

// Write appends up to the remaining byte cap, silently discarding excess bytes
// so subprocess writes never block, and invokes onOverflow once on the first truncation.
// It is safe for concurrent use.
func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rem := c.max - c.buf.Len()
	if len(p) > rem {
		if rem > 0 {
			_, _ = c.buf.Write(p[:rem])
		}
		if !c.overflowed {
			c.overflowed = true
			if c.onOverflow != nil {
				c.onOverflow()
			}
		}
		return len(p), nil
	}
	return c.buf.Write(p)
}

// String returns the captured output accumulated within the byte cap.
// It is safe for concurrent use.
func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

// Overflowed reports whether any write exceeded the buffer cap.
// It is safe for concurrent use.
func (c *cappedBuffer) Overflowed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.overflowed
}
