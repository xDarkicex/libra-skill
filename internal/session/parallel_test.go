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

func publishParallelWorkflowSkill(t *testing.T, root string, name string, maxSteps int) string {
	t.Helper()
	skillDir := filepath.Join(root, "skills", name)
	if _, err := store.CreateDraft(skillDir, name, store.CreateOptions{
		Kind:        model.SkillWorkflow,
		Description: "Parallel fan-out/join workflow",
		Mode:        model.ModeReadOnly,
		MaxSteps:    maxSteps,
	}); err != nil {
		t.Fatalf("create draft: %v", err)
	}
	if _, err := store.UpdateDraft(skillDir, func(d *model.Draft) error {
		d.EntryNode = "fanout"
		d.Skill.EntryNode = "fanout"
		d.Nodes = []model.Node{
			{ID: "fanout", Kind: model.NodeFork, Title: "Fork"},
			{ID: "branch_a", Kind: model.NodeStep, Title: "Branch A", Instructions: "Run check A"},
			{ID: "branch_b", Kind: model.NodeStep, Title: "Branch B", Instructions: "Run check B"},
			{ID: "sync", Kind: model.NodeJoin, Title: "Join", Instructions: "Combine A and B"},
			{ID: "final", Kind: model.NodeStep, Title: "Final", Instructions: "Emit summary"},
		}
		d.Edges = []model.Edge{
			{ID: "e1", From: "fanout", To: "branch_a", Kind: model.EdgeNext},
			{ID: "e2", From: "fanout", To: "branch_b", Kind: model.EdgeNext},
			{ID: "e3", From: "branch_a", To: "sync", Kind: model.EdgeNext},
			{ID: "e4", From: "branch_b", To: "sync", Kind: model.EdgeNext},
			{ID: "e5", From: "sync", To: "final", Kind: model.EdgeNext},
		}
		return nil
	}); err != nil {
		t.Fatalf("update draft: %v", err)
	}
	cache := registry.NewCache(root)
	if _, err := store.Publish(context.Background(), skillDir, cache, "", store.PublishOptions{
		ExpectedBase: 0,
		Version:      "1.0.0",
	}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	return skillDir
}

func TestParallelForkJoinLifecycleAndResume(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	skillDir := publishParallelWorkflowSkill(t, root, "par-wf", 10)
	sStore := NewStore(root)

	started, err := Start(ctx, sStore, skillDir, "par-wf", StartOptions{})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	sid := started.Session.SessionID

	// 1. Fork fans out to branch_a and branch_b.
	fanout, err := Next(ctx, sStore, NextRequest{SkillName: "par-wf", SessionID: sid, From: "fanout", Result: map[string]any{"ok": true}})
	if err != nil {
		t.Fatalf("fork next: %v", err)
	}
	if len(fanout.Nodes) != 2 || len(fanout.ActiveNodes) != 2 {
		t.Fatalf("expected 2 parallel nodes, got nodes=%d active=%v", len(fanout.Nodes), fanout.ActiveNodes)
	}
	if fanout.Node != nil {
		t.Fatalf("fork fanout should not duplicate first node in Node field, got %+v", fanout.Node)
	}

	// 2. Resume exposes both active parallel nodes.
	resumed, err := Resume(ctx, sStore, sid, 0)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if len(resumed.ActiveNodes) != 2 {
		t.Fatalf("resume active_nodes = %d, want 2", len(resumed.ActiveNodes))
	}

	// 3. Complete branch_a -> waits at join barrier; duplicate branch_a rejected.
	assertBranchWaitsAndJoinActivates(t, ctx, sStore, sid)

	// 4. Advance sync -> final -> ready_to_finish -> finish.
	advanceAndFinishParallel(t, ctx, sStore, sid)
}

func assertBranchWaitsAndJoinActivates(t *testing.T, ctx context.Context, sStore *Store, sid string) {
	t.Helper()
	waitRes, err := Next(ctx, sStore, NextRequest{SkillName: "par-wf", SessionID: sid, From: "branch_a", Result: map[string]any{"a": 1}})
	if err != nil {
		t.Fatalf("branch_a next: %v", err)
	}
	if waitRes.WaitingForJoin != "sync" || waitRes.Node != nil || len(waitRes.ActiveNodes) != 1 {
		t.Fatalf("expected waiting_for_join=sync with 1 active node, got %+v", waitRes)
	}
	if _, err := Next(ctx, sStore, NextRequest{SkillName: "par-wf", SessionID: sid, From: "branch_a"}); !errors.Is(err, ErrCursorConflict) {
		t.Fatalf("duplicate branch_a err = %v, want ErrCursorConflict", err)
	}
	joinRes, err := Next(ctx, sStore, NextRequest{SkillName: "par-wf", SessionID: sid, From: "branch_b", Result: map[string]any{"b": 2}})
	if err != nil {
		t.Fatalf("branch_b next: %v", err)
	}
	assertJoinActivated(t, joinRes, "sync", "branch_a", "branch_b")
}

func assertJoinActivated(t *testing.T, res *NextResult, joinID string, preds ...string) {
	t.Helper()
	if res.Node == nil || res.Node.ID != joinID {
		t.Fatalf("expected %s node activation, got %+v", joinID, res)
	}
	for _, p := range preds {
		if res.JoinedResults[p] == nil {
			t.Fatalf("expected joined_results[%q], got %+v", p, res.JoinedResults)
		}
	}
}

func advanceAndFinishParallel(t *testing.T, ctx context.Context, sStore *Store, sid string) {
	t.Helper()
	step, err := Next(ctx, sStore, NextRequest{SkillName: "par-wf", SessionID: sid, From: "sync"})
	if err != nil || step.Node == nil || step.Node.ID != "final" {
		t.Fatalf("sync->final err=%v res=%+v", err, step)
	}
	term, err := Next(ctx, sStore, NextRequest{SkillName: "par-wf", SessionID: sid, From: "final"})
	if err != nil || !term.Terminal || term.Status != StatusReadyToFinish {
		t.Fatalf("final terminal err=%v res=%+v", err, term)
	}
	fin, err := Finish(ctx, sStore, sid, false)
	if err != nil || fin.Status != StatusFinished {
		t.Fatalf("finish err=%v res=%+v", err, fin)
	}
}

func TestParallelBranchesConcurrentCompletion(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	skillDir := publishParallelWorkflowSkill(t, root, "par-race", 10)
	sStore := NewStore(root)

	started, err := Start(ctx, sStore, skillDir, "par-race", StartOptions{})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	sid := started.Session.SessionID
	if _, err := Next(ctx, sStore, NextRequest{SkillName: "par-race", SessionID: sid, From: "fanout"}); err != nil {
		t.Fatalf("fork: %v", err)
	}

	// Complete branch_a and branch_b concurrently; both must succeed, one waits
	// and the second activates the join barrier.
	results := make([]*NextResult, 2)
	errs := make([]error, 2)
	gate := make(chan struct{})
	var wg sync.WaitGroup
	for i, branch := range []string{"branch_a", "branch_b"} {
		wg.Add(1)
		go func(idx int, nodeID string) {
			defer wg.Done()
			<-gate
			results[idx], errs[idx] = Next(ctx, sStore, NextRequest{
				SkillName: "par-race",
				SessionID: sid,
				From:      nodeID,
				Result:    map[string]any{"branch": nodeID},
			})
		}(i, branch)
	}
	close(gate)
	wg.Wait()

	assertConcurrentJoinResults(t, results, errs)
}

func assertConcurrentJoinResults(t *testing.T, results []*NextResult, errs []error) {
	t.Helper()
	waited, joined := 0, 0
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("branch %d failed: %v", i, errs[i])
		}
		if results[i].WaitingForJoin == "sync" {
			waited++
		}
		if results[i].Node != nil && results[i].Node.ID == "sync" {
			joined++
		}
	}
	if waited != 1 || joined != 1 {
		t.Fatalf("expected 1 wait and 1 join activation, got waited=%d joined=%d", waited, joined)
	}
}

func TestParallelForkRespectsMaxStepsBudget(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	// Entry counts as step 1; fan-out of 2 needs step 3, so maxSteps=2 must fail.
	skillDir := publishParallelWorkflowSkill(t, root, "par-budget", 2)
	sStore := NewStore(root)

	started, err := Start(ctx, sStore, skillDir, "par-budget", StartOptions{})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := Next(ctx, sStore, NextRequest{SkillName: "par-budget", SessionID: started.Session.SessionID, From: "fanout"}); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("fork budget err = %v, want ErrBudgetExceeded", err)
	}
}

func TestParallelForkAndResumeHydrateAllBranchResources(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	skillDir := filepath.Join(root, "skills", "par-res")
	if _, err := store.CreateDraft(skillDir, "par-res", store.CreateOptions{
		Kind:        model.SkillWorkflow,
		Description: "Parallel workflow with per-branch resources",
		Mode:        model.ModeReadOnly,
		MaxSteps:    10,
	}); err != nil {
		t.Fatalf("create draft: %v", err)
	}
	writeBranchRefFile(t, skillDir, "references/a.md", "doc A")
	writeBranchRefFile(t, skillDir, "references/b.md", "doc B")
	if _, err := store.UpdateDraft(skillDir, func(d *model.Draft) error {
		d.EntryNode = "fanout"
		d.Skill.EntryNode = "fanout"
		d.Resources = []model.DraftResource{
			{Resource: model.Resource{ID: "ref_a", Name: "a.md", Kind: model.ResourceReference}, SourcePath: "references/a.md"},
			{Resource: model.Resource{ID: "ref_b", Name: "b.md", Kind: model.ResourceReference}, SourcePath: "references/b.md"},
		}
		d.Nodes = []model.Node{
			{ID: "fanout", Kind: model.NodeFork, Title: "Fork"},
			{ID: "branch_a", Kind: model.NodeStep, Title: "A", References: []string{"ref_a"}},
			{ID: "branch_b", Kind: model.NodeStep, Title: "B", References: []string{"ref_b"}},
			{ID: "sync", Kind: model.NodeJoin, Title: "Join"},
		}
		d.Edges = []model.Edge{
			{ID: "e1", From: "fanout", To: "branch_a", Kind: model.EdgeNext},
			{ID: "e2", From: "fanout", To: "branch_b", Kind: model.EdgeNext},
			{ID: "e3", From: "branch_a", To: "sync", Kind: model.EdgeNext},
			{ID: "e4", From: "branch_b", To: "sync", Kind: model.EdgeNext},
		}
		return nil
	}); err != nil {
		t.Fatalf("update draft: %v", err)
	}
	if _, err := store.Publish(ctx, skillDir, registry.NewCache(root), "", store.PublishOptions{ExpectedBase: 0, Version: "1.0.0"}); err != nil {
		t.Fatalf("publish: %v", err)
	}

	sStore := NewStore(root)
	started, err := Start(ctx, sStore, skillDir, "par-res", StartOptions{})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	sid := started.Session.SessionID

	fanout, err := Next(ctx, sStore, NextRequest{SkillName: "par-res", SessionID: sid, From: "fanout"})
	if err != nil {
		t.Fatalf("fork next: %v", err)
	}
	assertResourceIDs(t, "fork", fanout.Resources, "ref_a", "ref_b")

	resumed, err := Resume(ctx, sStore, sid, 0)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	assertResourceIDs(t, "resume", resumed.Resources, "ref_a", "ref_b")
}

func writeBranchRefFile(t *testing.T, skillDir, rel, body string) {
	t.Helper()
	p := filepath.Join(skillDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func assertResourceIDs(t *testing.T, label string, got []model.Resource, want ...string) {
	t.Helper()
	seen := map[string]bool{}
	for _, r := range got {
		seen[r.ID] = true
	}
	for _, id := range want {
		if !seen[id] {
			t.Fatalf("%s resources missing %q: got %+v", label, id, got)
		}
	}
}

func TestWaitAtJoinBarrierFailsWhenNoActiveNodesRemain(t *testing.T) {
	sess := &Session{
		SessionID: "sess_deadlock_guard",
		Status:    StatusActive,
		MaxSteps:  5,
		StepCount: 2,
	}
	res := waitAtJoinBarrier(sess, "sync", "branch_a")
	if sess.Status != StatusFailed || res.Status != StatusFailed {
		t.Fatalf("expected failed status when waiting at join with 0 active nodes, got sess=%s res=%s", sess.Status, res.Status)
	}
}

func TestRecordRequestResultBoundsHistory(t *testing.T) {
	sess := &Session{SessionID: "sess_bound"}
	for i := 0; i < maxRequestHistory+25; i++ {
		id := "req-" + string(rune('a'+i%26)) + "-" + filepath.Base(t.TempDir())
		recordRequestResult(sess, id, &NextResult{SessionID: sess.SessionID, Revision: int64(i + 1)})
	}
	if len(sess.Requests) != maxRequestHistory || len(sess.RequestOrder) != maxRequestHistory {
		t.Fatalf("request history size = (%d, %d), want (%d, %d)", len(sess.Requests), len(sess.RequestOrder), maxRequestHistory, maxRequestHistory)
	}
}
