// Package session owns durable workflow sessions (§9).
//
// A session is a cursor over one published revision of one skill. It pins the
// skill's identity (skill_id, db_id) and LSN at start so a later publication
// or delete-and-recreate cannot silently alter an active run. Each session
// lives in its own JSON file guarded by a per-session flock.
package session

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
)

// Session lifecycle statuses (§9.2, §9.3).
const (
	StatusActive        = "active"
	StatusReadyToFinish = "ready_to_finish"
	StatusFailed        = "failed"
	StatusFinished      = "finished"
	StatusAborted       = "aborted"
	StatusAbandoned     = "abandoned"
)

// Cleanup states recorded on finalization (§9.3).
const (
	CleanupPending       = "pending"
	CleanupDone          = "done"
	CleanupIndeterminate = "indeterminate"
)

// Sentinel errors returned by session operations.
var (
	ErrSessionNotFound      = errors.New("session not found")
	ErrInvalidSessionID     = errors.New("invalid session id")
	ErrSessionConflict      = errors.New("session state conflict")
	ErrCursorConflict       = errors.New("session cursor mismatch")
	ErrBranchConflict       = errors.New("invalid or ambiguous branch selection")
	ErrIdentityMismatch     = errors.New("skill identity or database identity mismatch")
	ErrNotWorkflow          = errors.New("skill is not workflow-bearing")
	ErrBudgetExceeded       = errors.New("session step budget exceeded")
	ErrSchemaValidation     = errors.New("schema validation failed")
	ErrVerificationRequired = errors.New("passing verification required before finish")
	ErrDependencyUnresolved = errors.New("required dependency unresolved")
)

// PinnedDep records the exact resolved identity and LSN of a dependency.
type PinnedDep struct {
	SkillID  string `json:"skill_id"`
	DBID     string `json:"db_id"`
	Revision int64  `json:"revision"`
	LSN      uint64 `json:"lsn"`
}

// BranchStep records one cursor transition in the session history.
type BranchStep struct {
	From      string `json:"from"`
	To        string `json:"to,omitempty"`
	EdgeKind  string `json:"edge_kind,omitempty"`
	Label     string `json:"label,omitempty"`
	Status    string `json:"status"`
	Timestamp string `json:"timestamp"`
}

// VerificationRecord stores one verify invocation's outcome.
type VerificationRecord struct {
	Passed         bool     `json:"passed"`
	ArtifactPath   string   `json:"artifact_path"`
	ArtifactSHA256 string   `json:"artifact_sha256"`
	Errors         []string `json:"errors,omitempty"`
	VerifiedAt     string   `json:"verified_at"`
	ScriptRunCount int      `json:"script_run_count,omitempty"`
}

// ScriptRunRecord durably records one trusted script invocation attached to a
// session so verify can reconcile final artifacts against actual script outcomes.
type ScriptRunRecord struct {
	ScriptName  string            `json:"script_name"`
	SHA256      string            `json:"sha256"`
	ExitCode    int               `json:"exit_code"`
	Stdout      string            `json:"stdout,omitempty"`
	Stderr      string            `json:"stderr,omitempty"`
	DurationMS  int64             `json:"duration_ms"`
	RanAt       string            `json:"ran_at"`
	InputSHA256 string            `json:"input_sha256,omitempty"`
	InputFields map[string]string `json:"input_fields,omitempty"`
	Outcome     *ScriptOutcome    `json:"outcome,omitempty"`
}

// Session is the durable state of one workflow execution (§9.2).
type Session struct {
	SessionID          string                     `json:"session_id"`
	SkillID            string                     `json:"skill_id"`
	DBID               string                     `json:"db_id"`
	SkillName          string                     `json:"skill_name"`
	SkillDir           string                     `json:"skill_dir"`
	PublishedRevision  int64                      `json:"published_revision"`
	Version            string                     `json:"version,omitempty"`
	PinnedLSN          uint64                     `json:"pinned_lsn"`
	PinnedDependencies map[string]PinnedDep       `json:"pinned_dependencies"`
	ParentSessionID    string                     `json:"parent_session_id,omitempty"`
	ChildSessionIDs    []string                   `json:"child_session_ids"`
	Revision           int64                      `json:"revision"`
	CurrentNode        string                     `json:"current_node"`
	ActiveNodes        []string                   `json:"active_nodes,omitempty"`
	JoinArrivals       map[string][]string        `json:"join_arrivals,omitempty"`
	Status             string                     `json:"status"`
	Mode               model.ExecutionMode        `json:"mode"`
	MaxSteps           int                        `json:"max_steps"`
	StepCount          int                        `json:"step_count"`
	Visited            []string                   `json:"visited"`
	CompletedNodes     []string                   `json:"completed_nodes"`
	NodeResults        map[string]any             `json:"node_results"`
	BranchHistory      []BranchStep               `json:"branch_history"`
	ScriptRuns         []ScriptRunRecord          `json:"script_runs,omitempty"`
	PendingScriptRuns  int                        `json:"pending_script_runs,omitempty"`
	Verifications      []VerificationRecord       `json:"verifications"`
	ForcedFinish       bool                       `json:"forced_finish,omitempty"`
	CleanupPolicy      []model.CleanupAction      `json:"cleanup_policy,omitempty"`
	CleanupState       string                     `json:"cleanup_state"`
	Requests           map[string]json.RawMessage `json:"requests,omitempty"`
	RequestOrder       []string                   `json:"request_order,omitempty"`
	StartedAt          string                     `json:"started_at"`
	UpdatedAt          string                     `json:"updated_at"`
}

// Store manages durable session files and per-session locks under a storage root.
type Store struct {
	Root string
}

// NewStore creates a session store rooted at root.
func NewStore(root string) *Store { return &Store{Root: root} }

// SessionPath returns <root>/sessions/<id>.json.
func (s *Store) SessionPath(id string) (string, error) {
	if !ValidSessionID(id) {
		return "", fmt.Errorf("%w: %q", ErrInvalidSessionID, id)
	}
	return filepath.Join(registry.SessionsDirPath(s.Root), id+".json"), nil
}

// LockPath returns <root>/sessions/<id>.lock.
func (s *Store) LockPath(id string) (string, error) {
	if !ValidSessionID(id) {
		return "", fmt.Errorf("%w: %q", ErrInvalidSessionID, id)
	}
	return filepath.Join(registry.SessionsDirPath(s.Root), id+".lock"), nil
}

// ScratchDir returns <root>/scratch/<id>.
func (s *Store) ScratchDir(id string) (string, error) {
	if !ValidSessionID(id) {
		return "", fmt.Errorf("%w: %q", ErrInvalidSessionID, id)
	}
	return filepath.Join(registry.ScratchDirPath(s.Root), id), nil
}

// ValidSessionID reports whether id is a safe single-segment identifier.
func ValidSessionID(id string) bool {
	if id == "" || id == "." || id == ".." {
		return false
	}
	for _, r := range id {
		if r >= utf8.RuneSelf || !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_", r) {
			return false
		}
	}
	return true
}

// Load reads one session record without mutating it.
func (s *Store) Load(id string) (*Session, error) {
	path, err := s.SessionPath(id)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("read session %s: %w", id, err)
	}
	var sess Session
	if err := DecodeJSON(raw, &sess); err != nil {
		return nil, fmt.Errorf("parse session %s: %w", id, err)
	}
	normalizeSession(&sess)
	return &sess, nil
}

// Create persists a brand-new session record under its per-session lock and
// creates its isolated scratch directory.
func (s *Store) Create(sess *Session) error {
	lockPath, err := s.LockPath(sess.SessionID)
	if err != nil {
		return err
	}
	scratchDir, err := s.ScratchDir(sess.SessionID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		return fmt.Errorf("create session scratch: %w", err)
	}
	if err := os.Chmod(scratchDir, 0o700); err != nil {
		return fmt.Errorf("restrict session scratch permissions: %w", err)
	}
	lock, err := registry.Acquire(lockPath, registry.LockTimeout)
	if err != nil {
		return err
	}
	defer lock.Release()

	normalizeSession(sess)
	return s.writeUnlocked(sess)
}

// Mutate acquires the per-session flock, loads the session, runs fn, and if
// changed is true, increments Revision, stamps UpdatedAt, and writes atomically.
func (s *Store) Mutate(id string, fn func(*Session) (changed bool, err error)) (*Session, error) {
	lockPath, err := s.LockPath(id)
	if err != nil {
		return nil, err
	}
	lock, err := registry.Acquire(lockPath, registry.LockTimeout)
	if err != nil {
		return nil, err
	}
	defer lock.Release()

	sess, err := s.Load(id)
	if err != nil {
		return nil, err
	}
	changed, err := fn(sess)
	if err != nil {
		return nil, err
	}
	if !changed {
		return sess, nil
	}
	sess.Revision++
	sess.UpdatedAt = nowRFC3339()
	if err := s.writeUnlocked(sess); err != nil {
		return nil, err
	}
	return sess, nil
}

// List returns all durable sessions (optionally filtered by skill name),
// sorted by StartedAt descending then SessionID.
func (s *Store) List(skillFilter string) ([]*Session, error) {
	entries, err := os.ReadDir(registry.SessionsDirPath(s.Root))
	if errors.Is(err, os.ErrNotExist) {
		return []*Session{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	out := s.loadMatchingSessions(entries, skillFilter)
	sortSessions(out)
	return out, nil
}

func (s *Store) loadMatchingSessions(entries []os.DirEntry, skillFilter string) []*Session {
	out := make([]*Session, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		sess, err := s.Load(strings.TrimSuffix(entry.Name(), ".json"))
		if err != nil || (skillFilter != "" && sess.SkillName != skillFilter) {
			continue
		}
		out = append(out, sess)
	}
	return out
}

func sortSessions(out []*Session) {
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAt != out[j].StartedAt {
			return out[i].StartedAt > out[j].StartedAt
		}
		return out[i].SessionID < out[j].SessionID
	})
}

// Abandon explicitly marks a non-terminal session as abandoned so it becomes
// eligible for pruning (§9.2).
func (s *Store) Abandon(id string) (*Session, error) {
	return s.Mutate(id, func(sess *Session) (bool, error) {
		if sess.markAbandoned() {
			return true, nil
		}
		if sess.Status == StatusAbandoned {
			return false, nil
		}
		return false, fmt.Errorf("%w: session %s is already %s", ErrSessionConflict, id, sess.Status)
	})
}

// markNext applies the status effect of an accepted workflow step. A routed
// failure or a partial frontier leaves the session active.
func (s *Session) markNext(terminal, failed bool) bool {
	if s.Status != StatusActive {
		return false
	}
	if failed {
		s.Status = StatusFailed
	} else if terminal {
		s.Status = StatusReadyToFinish
	}
	return true
}

// markFinished takes the result of the caller's schema and evidence checks.
func (s *Session) markFinished(force, evidenceOK bool) bool {
	switch s.Status {
	case StatusFinished, StatusAborted:
		return false
	}
	if !force && (s.Status != StatusReadyToFinish || !evidenceOK) {
		return false
	}
	if force {
		s.ForcedFinish = true
	}
	s.Status = StatusFinished
	return true
}

func (s *Session) markAborted() bool {
	switch s.Status {
	case StatusFinished, StatusAborted:
		return false
	default:
		s.Status = StatusAborted
		return true
	}
}

// markAbandoned reports whether the caller must persist a status change.
// The caller holds the session lock and distinguishes retries from conflicts.
func (s *Session) markAbandoned() bool {
	if s.Status == StatusFinished || s.Status == StatusAborted || s.Status == StatusAbandoned {
		return false
	}
	s.Status = StatusAbandoned
	return true
}

// Prune deletes only terminal (finished, aborted) or explicitly abandoned
// sessions older than olderThan. Active sessions are never pruned (§9.2).
//
// Each candidate is locked with its per-session flock and re-checked from disk
// before removal so Prune never races with a concurrent mutation. The lock
// file itself is not unlinked so concurrent lockers share one inode.
func (s *Store) Prune(olderThan time.Duration) ([]string, error) {
	sessions, err := s.List("")
	if err != nil {
		return nil, err
	}
	cutoff := time.Now().UTC().Add(-olderThan)
	pruned := make([]string, 0)
	for _, sess := range sessions {
		ok, err := s.pruneOne(sess.SessionID, cutoff)
		if err != nil {
			return pruned, err
		}
		if ok {
			pruned = append(pruned, sess.SessionID)
		}
	}
	return pruned, nil
}

func (s *Store) pruneOne(id string, cutoff time.Time) (bool, error) {
	lockPath, err := s.LockPath(id)
	if err != nil {
		return false, err
	}
	lock, err := registry.Acquire(lockPath, registry.LockTimeout)
	if err != nil {
		return false, err
	}
	defer lock.Release()

	fresh, err := s.Load(id)
	if errors.Is(err, ErrSessionNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !isPrunable(fresh, cutoff) {
		return false, nil
	}
	if err := s.removeSessionDataUnlocked(id); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) removeSessionDataUnlocked(id string) error {
	path, err := s.SessionPath(id)
	if err != nil {
		return err
	}
	scratchDir, err := s.ScratchDir(id)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(scratchDir); err != nil {
		return fmt.Errorf("remove session scratch %q: %w", scratchDir, err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func isPrunable(sess *Session, cutoff time.Time) bool {
	switch sess.Status {
	case StatusFinished, StatusAborted, StatusAbandoned:
	default:
		return false
	}
	updated, err := time.Parse(time.RFC3339, sess.UpdatedAt)
	if err != nil {
		return true
	}
	return !updated.After(cutoff)
}

func (s *Store) writeUnlocked(sess *Session) error {
	path, err := s.SessionPath(sess.SessionID)
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return fmt.Errorf("encode session: %w", err)
	}
	return writeFileAtomic(path, append(raw, '\n'))
}

func normalizeSession(sess *Session) {
	normalizeSessionMaps(sess)
	normalizeSessionSlices(sess)
	if sess.CleanupState == "" {
		sess.CleanupState = CleanupPending
	}
}

func normalizeSessionMaps(sess *Session) {
	if sess.PinnedDependencies == nil {
		sess.PinnedDependencies = map[string]PinnedDep{}
	}
	if sess.NodeResults == nil {
		sess.NodeResults = map[string]any{}
	}
}

func normalizeSessionSlices(sess *Session) {
	if sess.ChildSessionIDs == nil {
		sess.ChildSessionIDs = []string{}
	}
	if sess.Visited == nil {
		sess.Visited = []string{}
	}
	if sess.CompletedNodes == nil {
		sess.CompletedNodes = []string{}
	}
	if sess.BranchHistory == nil {
		sess.BranchHistory = []BranchStep{}
	}
	if sess.Verifications == nil {
		sess.Verifications = []VerificationRecord{}
	}
}

func newSessionID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate session id: %w", err)
	}
	return "sess_" + hex.EncodeToString(b[:]), nil
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func writeFileAtomic(path string, content []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create dir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	name := tmp.Name()
	defer os.Remove(name)

	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
