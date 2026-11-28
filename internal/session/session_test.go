package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/store"
)

func publishWorkflowSkill(t *testing.T, root string, name string) (string, *registry.Cache) {
	t.Helper()
	dir := registry.SkillDirPath(root, name)
	cache := registry.NewCache(root)
	if _, err := store.CreateDraft(dir, name, store.CreateOptions{
		Kind:        model.SkillWorkflow,
		Description: "Audit workflow v1",
		Mode:        model.ModeReadOnly,
		MaxSteps:    10,
	}); err != nil {
		t.Fatalf("CreateDraft: %v", err)
	}
	schema := model.JSONSchema{
		"type":     "object",
		"required": []any{"findings"},
	}
	if _, err := store.UpdateDraft(dir, func(d *model.Draft) error {
		d.Skill.OutputSchema = &schema
		d.Skill.CleanupPolicy = []model.CleanupAction{{Type: model.CleanupRemoveSessionScratch}}
		d.Nodes = []model.Node{
			{ID: "scan", Kind: model.NodeBranch, Title: "Scan", Instructions: "v1 scan instructions"},
			{ID: "report", Kind: model.NodeStep, Title: "Report", Instructions: "v1 report instructions"},
			{ID: "recover", Kind: model.NodeStep, Title: "Recover", Instructions: "v1 recover"},
		}
		d.Edges = []model.Edge{
			{ID: "e1", Kind: model.EdgeBranch, From: "scan", To: "report", Label: "ok", Predicate: &model.Predicate{Field: "clean", Op: model.PredicateEq, Value: true}},
			{ID: "e2", Kind: model.EdgeOnFailure, From: "scan", To: "recover"},
		}
		return nil
	}); err != nil {
		t.Fatalf("UpdateDraft: %v", err)
	}
	if _, err := store.Publish(context.Background(), dir, cache, "", store.PublishOptions{ExpectedBase: 0, Version: "1.0.0"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	return dir, cache
}

func mustStartSession(t *testing.T, sStore *Store, dir string, name string) *StartResult {
	t.Helper()
	res, err := Start(context.Background(), sStore, dir, name, StartOptions{})
	if err != nil {
		t.Fatalf("Start(%s): %v", name, err)
	}
	return res
}

func mustNextSession(t *testing.T, sStore *Store, req NextRequest) *NextResult {
	t.Helper()
	res, err := Next(context.Background(), sStore, req)
	if err != nil {
		t.Fatalf("Next(%s): %v", req.From, err)
	}
	return res
}

func TestWorkflowPredicateBranchAndRequestIDReplay(t *testing.T) {
	root := t.TempDir()
	dir, _ := publishWorkflowSkill(t, root, "audit")
	sStore := NewStore(root)

	started := mustStartSession(t, sStore, dir, "audit")
	sessID := started.Session.SessionID

	step1 := mustNextSession(t, sStore, NextRequest{
		SkillName: "audit", SessionID: sessID, From: "scan",
		Result: map[string]any{"clean": true}, RequestID: "req-1",
	})
	if step1.Node == nil || step1.Node.ID != "report" {
		t.Fatalf("Next(scan) = %+v, want node report", step1)
	}
	replay := mustNextSession(t, sStore, NextRequest{
		SkillName: "audit", SessionID: sessID, From: "scan",
		Result: map[string]any{"clean": true}, RequestID: "req-1",
	})
	if !replay.Replayed || replay.Revision != step1.Revision {
		t.Fatalf("replay = %+v, want Replayed=true rev=%d", replay, step1.Revision)
	}
	if _, err := Finish(context.Background(), sStore, sessID, false); !errors.Is(err, ErrSessionConflict) {
		t.Fatalf("premature Finish err = %v, want ErrSessionConflict", err)
	}
}

func TestWorkflowTerminalVerifyGateAndCleanup(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir, _ := publishWorkflowSkill(t, root, "audit")
	sStore := NewStore(root)

	sessID := mustStartSession(t, sStore, dir, "audit").Session.SessionID
	mustNextSession(t, sStore, NextRequest{SkillName: "audit", SessionID: sessID, From: "scan", Branch: "ok"})
	done := mustNextSession(t, sStore, NextRequest{
		SkillName: "audit", SessionID: sessID, From: "report",
		Result: map[string]any{"findings": []any{}},
	})
	if !done.Terminal || done.Status != StatusReadyToFinish {
		t.Fatalf("terminal Next = %+v", done)
	}

	assertVerifyGateAndCleanup(t, ctx, sStore, sessID)
}

func mustVerifyArtifact(t *testing.T, sStore *Store, sessID string, body string) *VerifyResult {
	t.Helper()
	path := filepath.Join(t.TempDir(), "artifact.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write artifact: %v", err)
	}
	res, err := Verify(context.Background(), sStore, sessID, path)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	return res
}

func assertVerifyGateAndCleanup(t *testing.T, ctx context.Context, sStore *Store, sessID string) {
	t.Helper()
	if vBad := mustVerifyArtifact(t, sStore, sessID, `{"wrong": 1}`); vBad.Record.Passed {
		t.Fatalf("bad Verify unexpectedly passed: %+v", vBad)
	}
	if _, err := Finish(ctx, sStore, sessID, false); !errors.Is(err, ErrVerificationRequired) {
		t.Fatalf("Finish without passing verify err = %v, want ErrVerificationRequired", err)
	}
	if vGood := mustVerifyArtifact(t, sStore, sessID, `{"findings": []}`); !vGood.Record.Passed {
		t.Fatalf("good Verify failed: %+v", vGood)
	}
	fin, err := Finish(ctx, sStore, sessID, false)
	if err != nil || fin.Status != StatusFinished || fin.CleanupState != CleanupDone {
		t.Fatalf("Finish = %+v, err=%v", fin, err)
	}
	scratch, _ := sStore.ScratchDir(sessID)
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Fatal("scratch directory should have been removed by typed cleanup")
	}
}

func TestSameSessionConcurrentNextExactlyOneWins(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir, _ := publishWorkflowSkill(t, root, "race-audit")
	sStore := NewStore(root)

	started, err := Start(ctx, sStore, dir, "race-audit", StartOptions{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	conflicts := 0

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := Next(ctx, sStore, NextRequest{
				SkillName: "race-audit",
				SessionID: started.Session.SessionID,
				From:      "scan",
				Branch:    "ok",
			})
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				wins++
			} else if errors.Is(err, ErrCursorConflict) {
				conflicts++
			}
		}()
	}
	wg.Wait()
	if wins != 1 || conflicts != workers-1 {
		t.Fatalf("wins=%d conflicts=%d, want wins=1 conflicts=%d", wins, conflicts, workers-1)
	}
}

func TestSessionLSNPinningAndDeleteRecreateIdentityCheck(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir, cache := publishWorkflowSkill(t, root, "pinned")
	sStore := NewStore(root)

	started, err := Start(ctx, sStore, dir, "pinned", StartOptions{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	sessID := started.Session.SessionID

	// Publish rev 2 changing report instructions; session must still see v1.
	if _, err := store.UpdateDraft(dir, func(d *model.Draft) error {
		d.Nodes[1].Instructions = "v2 CHANGED report instructions"
		return nil
	}); err != nil {
		t.Fatalf("UpdateDraft: %v", err)
	}
	if _, err := store.Publish(ctx, dir, cache, "", store.PublishOptions{ExpectedBase: 1, Version: "2.0.0"}); err != nil {
		t.Fatalf("Publish v2: %v", err)
	}

	res, err := Next(ctx, sStore, NextRequest{SkillName: "pinned", SessionID: sessID, From: "scan", Branch: "ok"})
	if err != nil || res.Node.Instructions != "v1 report instructions" {
		t.Fatalf("session did not stay pinned to v1: %+v, err=%v", res, err)
	}

	// Delete and recreate skill with the same name -> session must reject mismatched identity!
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	_ = cache.Update(func(reg *registry.Registry) error {
		delete(reg.Skills, "pinned")
		return nil
	})
	publishWorkflowSkill(t, root, "pinned")

	if _, err := Resume(ctx, sStore, sessID, 0); !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("Resume after delete+recreate err = %v, want ErrIdentityMismatch", err)
	}
}

func TestInvalidBranchLeavesSessionUnchangedAndFailureFollowsOnFailure(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir, _ := publishWorkflowSkill(t, root, "branch-test")
	sStore := NewStore(root)

	started, err := Start(ctx, sStore, dir, "branch-test", StartOptions{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	sessID := started.Session.SessionID

	if _, err := Next(ctx, sStore, NextRequest{
		SkillName: "branch-test", SessionID: sessID, From: "scan", Branch: "nonexistent",
	}); !errors.Is(err, ErrBranchConflict) {
		t.Fatalf("invalid branch err = %v, want ErrBranchConflict", err)
	}
	afterInvalid, _ := sStore.Load(sessID)
	if afterInvalid.Revision != 1 || afterInvalid.CurrentNode != "scan" {
		t.Fatalf("invalid branch mutated session: rev=%d node=%q", afterInvalid.Revision, afterInvalid.CurrentNode)
	}

	// --status fail follows on_failure edge to "recover".
	failRes, err := Next(ctx, sStore, NextRequest{
		SkillName: "branch-test", SessionID: sessID, From: "scan", Status: "fail",
	})
	if err != nil || failRes.Node == nil || failRes.Node.ID != "recover" {
		t.Fatalf("on_failure transition = %+v, err=%v", failRes, err)
	}
}

func TestResumeBudgetAbandonAndPruneProtectsActive(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir, _ := publishWorkflowSkill(t, root, "prune-test")
	sStore := NewStore(root)

	s1 := mustStartSession(t, sStore, dir, "prune-test")
	s2 := mustStartSession(t, sStore, dir, "prune-test")

	resumed, err := Resume(ctx, sStore, s1.Session.SessionID, 420)
	if err != nil || !resumed.Truncated {
		t.Fatalf("Resume bounded = %+v, err=%v", resumed, err)
	}
	if _, err := sStore.Abandon(s2.Session.SessionID); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	pruned, err := sStore.Prune(0)
	if err != nil || len(pruned) != 1 || pruned[0] != s2.Session.SessionID {
		t.Fatalf("Prune = %v, err=%v; want only abandoned s2 pruned", pruned, err)
	}
	if _, err := sStore.Load(s1.Session.SessionID); err != nil {
		t.Fatalf("active session s1 should not have been pruned: %v", err)
	}
}
