package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/skills/formal-logic-audit/tools/tracereplay"
)

const lifecycleModel = `{
  "name": "session_lifecycle",
  "state_vars": [
    {"name":"phase","type":"enum","values":["active","ready_to_finish","finished","aborted"]},
    {"name":"locked","type":"bool"},
    {"name":"verified","type":"bool"}
  ],
  "init": "phase == active && !locked && !verified",
  "actions": [
    {"name":"lock","guard":"!locked && (phase == active || phase == ready_to_finish)","updates":{"locked":"true"}},
    {"name":"unlock","guard":"locked","updates":{"locked":"false"}},
    {"name":"mark_ready","guard":"phase == active && !locked","updates":{"phase":"ready_to_finish"}},
    {"name":"verify","guard":"phase == ready_to_finish && !locked","updates":{"verified":"true"}},
    {"name":"finish","guard":"phase == ready_to_finish && !locked && verified","updates":{"phase":"finished"}},
    {"name":"abort","guard":"!locked && (phase == active || phase == ready_to_finish)","updates":{"phase":"aborted"}}
  ],
  "invariants": [
    {"id":"finish_needs_verify","formula":"phase == finished -> verified"},
    {"id":"terminal_unlocked","formula":"(phase == finished || phase == aborted) -> !locked"}
  ],
  "check_deadlock": true,
  "terminal_states": "phase == finished || phase == aborted",
  "emit_coverage_traces": true,
  "coverage_targets": [
    {"id":"normal_finish","formula":"phase == finished"},
    {"id":"abort_after_verify","formula":"phase == aborted && verified"},
    {"id":"locked_ready","formula":"phase == ready_to_finish && locked"}
  ]
}`

func TestSessionLifecycleTraceReplay(t *testing.T) {
	solver := buildLifecycleSolver(t)
	root := t.TempDir()
	dir, _ := publishWorkflowSkill(t, root, "audit")
	artifact := filepath.Join(root, "report.json")
	if err := os.WriteFile(artifact, []byte(`{"findings":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	newAdapter := func() *lifecycleAdapter {
		return &lifecycleAdapter{store: NewStore(root), skillDir: dir, artifact: artifact}
	}

	t.Run("safe coverage", func(t *testing.T) {
		traces := runLifecycleModel(t, solver, lifecycleModel)
		seen := make(map[string]bool)
		for _, trace := range traces {
			t.Run(trace.Name, func(t *testing.T) {
				a := newAdapter()
				t.Cleanup(func() { _ = a.lock.Release() })
				if trace.EvidenceStatus != "witness_verified" || trace.Kind == "invariant_violation" || trace.Kind == "deadlock" {
					t.Fatalf("expected verified safe coverage, got %+v", trace)
				}
				if err := tracereplay.Replay(trace, a); err != nil {
					t.Fatal(err)
				}
				for _, step := range trace.Steps {
					seen[step.Action] = true
				}
			})
		}
		for _, action := range []string{"lock", "unlock", "mark_ready", "verify", "finish", "abort"} {
			if !seen[action] {
				t.Errorf("no replay covered %q", action)
			}
		}
	})

	t.Run("unsafe counterexample", func(t *testing.T) {
		badModel := strings.Replace(lifecycleModel, `"guard":"phase == ready_to_finish && !locked && verified"`,
			`"guard":"phase == ready_to_finish && !locked"`, 1)
		traces := runLifecycleModel(t, solver, badModel)
		if len(traces) != 1 || traces[0].Kind != "invariant_violation" || traces[0].InvariantID != "finish_needs_verify" ||
			traces[0].EvidenceStatus != "witness_verified" || traces[0].Length != 2 {
			t.Fatalf("expected shortest verification failure: %+v", traces)
		}
		correct := newAdapter()
		t.Cleanup(func() { _ = correct.lock.Release() })
		err := tracereplay.Replay(traces[0], correct)
		if !errors.Is(err, ErrVerificationRequired) || !strings.Contains(err.Error(), "step 2 (finish)") {
			t.Fatalf("real workflow did not reject the counterexample's finish at step 2: %v", err)
		}

		buggy := newAdapter()
		t.Cleanup(func() { _ = buggy.lock.Release() })
		buggy.bypassVerification = true // Simulate the missing guard via the deliberate force path.
		err = tracereplay.Replay(traces[0], buggy)
		if !errors.Is(err, errFinishedUnverified) || !strings.Contains(err.Error(), "step 2 (finish): snapshot") {
			t.Fatalf("counterexample did not expose the buggy adapter at step 2: %v", err)
		}
	})
}

func buildLifecycleSolver(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "logiccheck")
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Dir = filepath.Join("..", "..", "skills", "formal-logic-audit", "tools", "logiccheck")
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOTOOLCHAIN=local")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build logiccheck: %v: %s", err, out)
	}
	return bin
}

func runLifecycleModel(t *testing.T, solver, model string) []tracereplay.Trace {
	t.Helper()
	cmd := exec.Command(solver, "statemachine")
	cmd.Stdin = strings.NewReader(model)
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("run logiccheck statemachine: %v", err)
	}
	traces, err := tracereplay.Load(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("load solver traces: %v\n%s", err, raw)
	}
	return traces
}

var errFinishedUnverified = errors.New("finish_needs_verify: persisted session finished without passing verification")

type lifecycleAdapter struct {
	store              *Store
	skillDir, artifact string
	id, lockPath       string
	lock               *registry.Lock
	bypassVerification bool
}

func (a *lifecycleAdapter) Init(tracereplay.State) error {
	ctx := context.Background()
	started, err := Start(ctx, a.store, a.skillDir, "audit", StartOptions{})
	if err != nil {
		return err
	}
	a.id = started.Session.SessionID
	a.lockPath, err = a.store.LockPath(a.id)
	if err != nil {
		return err
	}
	// The modeled active state starts at the reporting node. Reaching it
	// keeps the session active and leaves both the lock and verification clear.
	_, err = Next(ctx, a.store, NextRequest{SkillName: "audit", SessionID: a.id, From: "scan", Branch: "ok"})
	return err
}

func (a *lifecycleAdapter) Apply(action string) error {
	ctx := context.Background()
	switch action {
	case "lock":
		lock, err := registry.Acquire(a.lockPath, 0)
		a.lock = lock
		return err
	case "unlock":
		err := a.lock.Release()
		a.lock = nil
		return err
	case "mark_ready":
		_, err := Next(ctx, a.store, NextRequest{SkillName: "audit", SessionID: a.id, From: "report",
			Result: map[string]any{"findings": []any{}}})
		return err
	case "verify":
		_, err := Verify(ctx, a.store, a.id, a.artifact)
		return err
	case "finish":
		_, err := Finish(ctx, a.store, a.id, a.bypassVerification)
		return err
	case "abort":
		_, err := Abort(ctx, a.store, a.id)
		return err
	default:
		return fmt.Errorf("unknown lifecycle action %q", action)
	}
}

func (a *lifecycleAdapter) Snapshot() (tracereplay.State, error) {
	s, err := a.store.Load(a.id)
	if err != nil {
		return nil, err
	}
	verified := hasPassingVerification(s.Verifications)
	if s.Status == StatusFinished && !verified {
		return nil, errFinishedUnverified
	}
	locked, err := a.observeLock()
	if err != nil {
		return nil, err
	}
	return tracereplay.State{"phase": s.Status, "locked": locked, "verified": verified}, nil
}

func (a *lifecycleAdapter) observeLock() (bool, error) {
	probe, err := registry.Acquire(a.lockPath, 0)
	if errors.Is(err, registry.ErrLockTimeout) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, probe.Release()
}
