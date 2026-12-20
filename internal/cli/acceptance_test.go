package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/xDarkicex/libra-skill/internal/errs"
	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/store"
)

// TestLayer3GoldenEnvelopeMatrix verifies the exact protocol v1 JSON envelope
// and stream routing across all nine exit codes (0..8) in SPEC.md §14 & §17.
func TestLayer3GoldenEnvelopeMatrix(t *testing.T) {
	root := t.TempDir()
	setupGoldenMatrixFixtures(t, root)

	// Hold draft.lock on locked-skill so code 7 (unreachable) triggers on real flock timeout.
	lockPath := store.DraftLockPath(registry.SkillDirPath(root, "locked-skill"))
	heldLock, err := registry.Acquire(lockPath, time.Second)
	if err != nil {
		t.Fatalf("acquire draft.lock: %v", err)
	}
	defer heldLock.Release()

	cases := []struct {
		name     string
		args     []string
		wantCode int
		wantCmd  string
	}{
		{name: "0_ok", args: []string{"version", "--json"}, wantCode: errs.CodeOK, wantCmd: "version"},
		{name: "1_failed_script_nonzero", args: []string{"script", "matrix-skill", "fail.sh", "--root", root, "--json"}, wantCode: errs.CodeFailed, wantCmd: "script"},
		{name: "2_usage", args: []string{"no-such-command", "--json"}, wantCode: errs.CodeUsage, wantCmd: "no-such-command"},
		{name: "3_notfound", args: []string{"show", "does-not-exist", "--root", root, "--json"}, wantCode: errs.CodeNotFound, wantCmd: "show"},
		{name: "4_conflict", args: []string{"commit", "matrix-skill", "--base", "99", "--root", root, "--json"}, wantCode: errs.CodeConflict, wantCmd: "commit"},
		{name: "5_refused", args: []string{"script", "matrix-skill", "untrusted.sh", "--root", root, "--json"}, wantCode: errs.CodeRefused, wantCmd: "script"},
		{name: "6_config", args: []string{"validate", "invalid-wf", "--root", root, "--json"}, wantCode: errs.CodeConfig, wantCmd: "validate"},
		{name: "7_unreachable", args: []string{"update", "locked-skill", "--description", "blocked", "--root", root, "--json"}, wantCode: errs.CodeUnreachable, wantCmd: "update"},
		{name: "8_indeterminate", args: []string{"script", "matrix-skill", "slow.sh", "--root", root, "--json"}, wantCode: errs.CodeIndeterminate, wantCmd: "script"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertGoldenEnvelopeCase(t, tc.args, tc.wantCode, tc.wantCmd)
		})
	}
}

func assertGoldenEnvelopeCase(t *testing.T, args []string, wantCode int, wantCmd string) {
	t.Helper()
	code, stdout, stderr := run(t, args...)
	if code != wantCode {
		t.Fatalf("exit code = %d, want %d (stdout=%s stderr=%s)", code, wantCode, stdout, stderr)
	}
	if wantCode == errs.CodeOK {
		if stderr != "" {
			t.Fatalf("expected empty stderr on exit 0, got %q", stderr)
		}
		env := decodeEnvelopeMap(t, stdout)
		assertEnvelopeHeader(t, env, wantCmd, true)
		return
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout on exit %d, got %q", wantCode, stdout)
	}
	env := decodeEnvelopeMap(t, stderr)
	assertEnvelopeHeader(t, env, wantCmd, false)
	assertEnvelopeError(t, env, wantCode)
}

func assertEnvelopeHeader(t *testing.T, env map[string]any, wantCmd string, wantOK bool) {
	t.Helper()
	if env["protocol_version"] != "1" {
		t.Fatalf("protocol_version = %v, want \"1\"", env["protocol_version"])
	}
	if env["command"] != wantCmd {
		t.Fatalf("command = %v, want %q", env["command"], wantCmd)
	}
	if env["ok"] != wantOK {
		t.Fatalf("ok = %v, want %v", env["ok"], wantOK)
	}
}

func assertEnvelopeError(t *testing.T, env map[string]any, wantCode int) {
	t.Helper()
	errObj, ok := env["error"].(map[string]any)
	if !ok {
		t.Fatalf("error = %v, want object", env["error"])
	}
	code, ok := errObj["code"].(float64)
	if !ok || int(code) != wantCode {
		t.Fatalf("error.code = %v, want %d", errObj["code"], wantCode)
	}
	if errObj["kind"] != errs.Kind(wantCode) {
		t.Fatalf("error.kind = %v, want %q", errObj["kind"], errs.Kind(wantCode))
	}
	if msg, _ := errObj["message"].(string); msg == "" {
		t.Fatal("error.message must be non-empty")
	}
}

func setupGoldenMatrixFixtures(t *testing.T, root string) {
	t.Helper()
	src := t.TempDir()
	failScript := writeExecScript(t, src, "fail.sh", "#!/bin/sh\necho failing\nexit 7\n")
	untrustedScript := writeExecScript(t, src, "untrusted.sh", "#!/bin/sh\necho nope\n")
	slowScript := writeExecScript(t, src, "slow.sh", "#!/bin/sh\nsleep 5\n")

	mustRunOK(t, "create", "matrix-skill", "--kind", "knowledge", "--description", "Golden matrix skill", "--mode", "autonomous", "--root", root, "--json")
	mustRunOK(t, "node", "add", "matrix-skill", "--id", "n1", "--kind", "knowledge", "--title", "N1", "--instructions", "Body", "--root", root, "--json")
	mustRunOK(t, "resource", "add", "matrix-skill", "--id", "fail", "--name", "fail.sh", "--kind", "script", "--path", failScript, "--root", root, "--json")
	mustRunOK(t, "resource", "add", "matrix-skill", "--id", "untrusted", "--name", "untrusted.sh", "--kind", "script", "--path", untrustedScript, "--root", root, "--json")
	mustRunOK(t, "resource", "add", "matrix-skill", "--id", "slow", "--name", "slow.sh", "--kind", "script", "--path", slowScript, "--root", root, "--json")

	// Set a short 100ms timeout on slow.sh so exit 8 (indeterminate) triggers fast.
	skillDir := registry.SkillDirPath(root, "matrix-skill")
	if _, err := store.UpdateDraft(skillDir, func(d *model.Draft) error {
		for i := range d.Resources {
			if d.Resources[i].ID == "slow" {
				d.Resources[i].TimeoutMS = 100
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("set slow timeout: %v", err)
	}
	mustRunOK(t, "commit", "matrix-skill", "--base", "0", "--version", "1.0.0", "--root", root, "--json")
	mustRunOK(t, "trust", "matrix-skill", "fail.sh", "--root", root, "--json")
	mustRunOK(t, "trust", "matrix-skill", "slow.sh", "--root", root, "--json")

	// Drafts for code 6 (invalid workflow) and code 7 (lock timeout).
	mustRunOK(t, "create", "invalid-wf", "--kind", "workflow", "--description", "Invalid workflow", "--max-steps", "0", "--root", root, "--json")
	mustRunOK(t, "create", "locked-skill", "--kind", "knowledge", "--description", "Locked skill", "--root", root, "--json")
}

func writeExecScript(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		t.Fatalf("write script %s: %v", name, err)
	}
	return p
}

// TestLayer4MultiProcessNextContention spawns concurrent OS processes invoking
// `next` against the same session and verifies exactly one wins while all
// others exit 4 (conflict) without lost updates (SPEC.md §17).
func TestLayer4MultiProcessNextContention(t *testing.T) {
	binPath := buildCLIBinaryForTest(t)
	root := t.TempDir()

	mustRunOK(t, "create", "race-wf", "--kind", "workflow", "--description", "Contention test", "--max-steps", "5", "--root", root, "--json")
	mustRunOK(t, "node", "add", "race-wf", "--id", "s1", "--kind", "step", "--title", "S1", "--instructions", "Step 1", "--root", root, "--json")
	mustRunOK(t, "node", "add", "race-wf", "--id", "s2", "--kind", "step", "--title", "S2", "--instructions", "Step 2", "--root", root, "--json")
	mustRunOK(t, "edge", "add", "race-wf", "--from", "s1", "--to", "s2", "--kind", "next", "--root", root, "--json")
	mustRunOK(t, "commit", "race-wf", "--base", "0", "--version", "1.0.0", "--root", root, "--json")

	startOut := mustRunOK(t, "start", "race-wf", "--root", root, "--json")
	sessionID := decodeEnvelopeMap(t, startOut)["session_id"].(string)

	const workers = 6
	codes := runParallelNextProcesses(t, binPath, root, sessionID, workers)
	assertSingleWinnerConflictRest(t, codes, workers)

	// Session state must be consistent at revision 2 on node s2.
	showOut := mustRunOK(t, "sessions", "show", sessionID, "--root", root, "--json")
	data := decodeEnvelopeMap(t, showOut)["data"].(map[string]any)
	if int(data["revision"].(float64)) != 2 || data["current_node"] != "s2" {
		t.Fatalf("unexpected post-contention session state: %+v", data)
	}
}

func buildCLIBinaryForTest(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "libra-skill")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, "../../cmd/libra-skill")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build test binary: %v\n%s", err, string(out))
	}
	return bin
}

func runParallelNextProcesses(t *testing.T, binPath, root, sessionID string, workers int) []int {
	t.Helper()
	codes := make([]int, workers)
	startGate := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			payload := fmt.Sprintf(`{"worker":%d}`, idx)
			cmd := exec.Command(binPath, "next", "race-wf", "--session", sessionID, "--from", "s1", "--result", payload, "--root", root, "--json")
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			codes[idx] = exitCodeFromExec(err)
			validateProcessJSONEnvelope(t, codes[idx], stdout.String(), stderr.String())
		}(i)
	}
	close(startGate)
	wg.Wait()
	return codes
}

func exitCodeFromExec(err error) int {
	if err == nil {
		return 0
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		return exitErr.ExitCode()
	}
	return -1
}

func validateProcessJSONEnvelope(t *testing.T, code int, stdout, stderr string) {
	t.Helper()
	raw := stdout
	if code != 0 {
		raw = stderr
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Errorf("worker exit=%d emitted invalid JSON %q: %v", code, raw, err)
	}
}

func assertSingleWinnerConflictRest(t *testing.T, codes []int, workers int) {
	t.Helper()
	winners, conflicts := 0, 0
	for _, c := range codes {
		switch c {
		case errs.CodeOK:
			winners++
		case errs.CodeConflict:
			conflicts++
		default:
			t.Fatalf("unexpected worker exit code %d in %v", c, codes)
		}
	}
	if winners != 1 || conflicts != workers-1 {
		t.Fatalf("got winners=%d conflicts=%d (codes=%v), want 1 winner and %d conflicts", winners, conflicts, codes, workers-1)
	}
}

// TestLayer4ConcurrentIngestAndCommitUnderLocks exercises parallel ingest and
// commit calls against the same skill under -race to verify lock safety and
// post-soak integrity (SPEC.md §17).
func TestLayer4ConcurrentIngestAndCommitUnderLocks(t *testing.T) {
	root := t.TempDir()
	yamlPath := writeConcurrentIngestYAML(t)
	mustRunOK(t, "ingest", "soak-skill", yamlPath, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "commit", "soak-skill", "--base", "0", "--version", "1.0.0", "--root", root, "--json")

	const workers = 6
	var wg sync.WaitGroup
	var mu sync.Mutex
	commitSuccesses := 0
	startGate := make(chan struct{})

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			if idx%2 == 0 {
				code, _, stderr := run(t, "ingest", "soak-skill", yamlPath, "--format", "skill-yaml", "--root", root, "--json")
				if code != errs.CodeOK && code != errs.CodeUnreachable {
					t.Errorf("concurrent ingest %d exit=%d stderr=%s", idx, code, stderr)
				}
				return
			}
			code, _, stderr := run(t, "commit", "soak-skill", "--base", "1", "--root", root, "--json")
			if code == errs.CodeOK {
				mu.Lock()
				commitSuccesses++
				mu.Unlock()
				return
			}
			if code != errs.CodeConflict && code != errs.CodeUnreachable {
				t.Errorf("concurrent commit %d exit=%d stderr=%s", idx, code, stderr)
			}
		}(i)
	}
	close(startGate)
	wg.Wait()

	if commitSuccesses != 1 {
		t.Fatalf("expected exactly 1 commit with --base 1 to succeed, got %d", commitSuccesses)
	}
	mustRunOK(t, "verify-integrity", "--root", root, "--json")
}

func writeConcurrentIngestYAML(t *testing.T) string {
	t.Helper()
	yamlDoc := `version: 1
skill:
  name: soak-skill
  kind: knowledge
  mode: read_only
  description: Concurrency soak skill
nodes:
  - id: n1
    kind: knowledge
    title: Overview
    instructions: Safe under concurrent ingest and commit
`
	p := filepath.Join(t.TempDir(), "skill.yaml")
	if err := os.WriteFile(p, []byte(yamlDoc), 0o644); err != nil {
		t.Fatalf("write soak skill.yaml: %v", err)
	}
	return p
}

// TestP3ParallelForkJoinCLI verifies end-to-end parallel fan-out and join
// scheduling through the CLI (node add --kind fork|join -> commit -> start -> next -> finish).
func TestP3ParallelForkJoinCLI(t *testing.T) {
	root := t.TempDir()
	mustRunOK(t, "create", "par-cli", "--kind", "workflow", "--description", "Parallel CLI workflow", "--max-steps", "10", "--root", root, "--json")
	for _, args := range [][]string{
		{"node", "add", "par-cli", "--id", "fork1", "--kind", "fork", "--title", "Fork", "--root", root, "--json"},
		{"node", "add", "par-cli", "--id", "left", "--kind", "step", "--title", "Left", "--instructions", "Check left", "--root", root, "--json"},
		{"node", "add", "par-cli", "--id", "right", "--kind", "step", "--title", "Right", "--instructions", "Check right", "--root", root, "--json"},
		{"node", "add", "par-cli", "--id", "join1", "--kind", "join", "--title", "Join", "--instructions", "Merge results", "--root", root, "--json"},
		{"edge", "add", "par-cli", "--from", "fork1", "--to", "left", "--kind", "next", "--root", root, "--json"},
		{"edge", "add", "par-cli", "--from", "fork1", "--to", "right", "--kind", "next", "--root", root, "--json"},
		{"edge", "add", "par-cli", "--from", "left", "--to", "join1", "--kind", "next", "--root", root, "--json"},
		{"edge", "add", "par-cli", "--from", "right", "--to", "join1", "--kind", "next", "--root", root, "--json"},
		{"validate", "par-cli", "--root", root, "--json"},
		{"commit", "par-cli", "--base", "0", "--version", "1.0.0", "--root", root, "--json"},
	} {
		mustRunOK(t, args...)
	}

	sid := decodeEnvelopeMap(t, mustRunOK(t, "start", "par-cli", "--root", root, "--json"))["session_id"].(string)
	fanOut := mustRunOK(t, "next", "par-cli", "--session", sid, "--from", "fork1", "--root", root, "--json")
	fanData := decodeEnvelopeMap(t, fanOut)["data"].(map[string]any)
	if len(fanData["active_nodes"].([]any)) != 2 {
		t.Fatalf("expected 2 active nodes after fork, got %+v", fanData)
	}
	waitOut := mustRunOK(t, "next", "par-cli", "--session", sid, "--from", "left", "--result", `{"ok":true}`, "--root", root, "--json")
	if decodeEnvelopeMap(t, waitOut)["data"].(map[string]any)["waiting_for_join"] != "join1" {
		t.Fatalf("expected waiting_for_join=join1, got %s", waitOut)
	}
	joinOut := mustRunOK(t, "next", "par-cli", "--session", sid, "--from", "right", "--result", `{"ok":true}`, "--root", root, "--json")
	joinNode := decodeEnvelopeMap(t, joinOut)["data"].(map[string]any)["node"].(map[string]any)
	if joinNode["id"] != "join1" {
		t.Fatalf("expected join1 activated, got %+v", joinNode)
	}
	mustRunOK(t, "next", "par-cli", "--session", sid, "--from", "join1", "--result", `{"merged":true}`, "--root", root, "--json")
	mustRunOK(t, "finish", "--session", sid, "--root", root, "--json")
}
