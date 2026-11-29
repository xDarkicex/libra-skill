package session

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/store"
)

func TestStartHonorsDeclaredEntryNodeWithMultipleRoots(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir := registry.SkillDirPath(root, "multi-root")
	cache := registry.NewCache(root)

	if _, err := store.CreateDraft(dir, "multi-root", store.CreateOptions{
		Kind: model.SkillWorkflow, Description: "Multi root", MaxSteps: 5,
	}); err != nil {
		t.Fatalf("CreateDraft: %v", err)
	}
	if _, err := store.UpdateDraft(dir, func(d *model.Draft) error {
		d.EntryNode = "main-entry"
		d.Nodes = []model.Node{
			{ID: "alt-root", Kind: model.NodeStep},
			{ID: "main-entry", Kind: model.NodeStep},
			{ID: "done", Kind: model.NodeStep},
		}
		d.Edges = []model.Edge{
			{ID: "e1", Kind: model.EdgeNext, From: "main-entry", To: "done"},
		}
		return nil
	}); err != nil {
		t.Fatalf("UpdateDraft: %v", err)
	}
	if _, err := store.Publish(ctx, dir, cache, "", store.PublishOptions{ExpectedBase: 0, AllowUnreachable: true}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	started, err := Start(ctx, NewStore(root), dir, "multi-root", StartOptions{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if started.Node.ID != "main-entry" {
		t.Fatalf("entry node = %q, want %q", started.Node.ID, "main-entry")
	}
}

func TestSemverMatchConstraint(t *testing.T) {
	cases := []struct {
		ver        string
		constraint string
		want       bool
	}{
		{"1.4.0", "^1.0.0", true},
		{"2.0.0", "^1.0.0", false},
		{"1.2.5", "~1.2.0", true},
		{"1.3.0", "~1.2.0", false},
		{"1.5.0", ">=1.0.0, <2.0.0", true},
		{"0.9.0", ">=1.0.0, <2.0.0", false},
		{"v1.2.3", "1.2.3", true},
	}
	for _, tc := range cases {
		got, err := MatchConstraint(tc.ver, tc.constraint)
		if err != nil || got != tc.want {
			t.Fatalf("MatchConstraint(%q, %q) = %v, %v; want %v", tc.ver, tc.constraint, got, err, tc.want)
		}
	}
}

func TestFailureTransitionEnforcesMaxSteps(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir := registry.SkillDirPath(root, "fail-cap")
	cache := registry.NewCache(root)

	if _, err := store.CreateDraft(dir, "fail-cap", store.CreateOptions{
		Kind: model.SkillWorkflow, Description: "Cap", MaxSteps: 1,
	}); err != nil {
		t.Fatalf("CreateDraft: %v", err)
	}
	if _, err := store.UpdateDraft(dir, func(d *model.Draft) error {
		d.Nodes = []model.Node{
			{ID: "n1", Kind: model.NodeStep},
			{ID: "n2", Kind: model.NodeStep},
		}
		d.Edges = []model.Edge{{ID: "f1", Kind: model.EdgeOnFailure, From: "n1", To: "n2"}}
		return nil
	}); err != nil {
		t.Fatalf("UpdateDraft: %v", err)
	}
	if _, err := store.Publish(ctx, dir, cache, "", store.PublishOptions{ExpectedBase: 0}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	sStore := NewStore(root)
	sessID := mustStartSession(t, sStore, dir, "fail-cap").Session.SessionID
	if _, err := Next(ctx, sStore, NextRequest{
		SkillName: "fail-cap", SessionID: sessID, From: "n1", Status: "fail",
	}); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("on_failure over max_steps err = %v, want ErrBudgetExceeded", err)
	}
}

func TestReleaseSessionResourceCleanupRemovesTargetAndRejectsEscape(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir, _ := publishWorkflowSkill(t, root, "rel-clean")
	sStore := NewStore(root)

	// Valid target under scratch is actually deleted.
	s1 := mustStartSession(t, sStore, dir, "rel-clean").Session.SessionID
	scratch1, _ := sStore.ScratchDir(s1)
	resFile := filepath.Join(scratch1, "temp.lock")
	if err := os.WriteFile(resFile, []byte("held"), 0o644); err != nil {
		t.Fatalf("write resource: %v", err)
	}
	_, _ = sStore.Mutate(s1, func(s *Session) (bool, error) {
		s.CleanupPolicy = []model.CleanupAction{{Type: model.CleanupReleaseSessionResource, Target: "temp.lock"}}
		return true, nil
	})
	fin1, err := Abort(ctx, sStore, s1)
	if err != nil || fin1.CleanupState != CleanupDone {
		t.Fatalf("Abort valid release = %+v, err=%v", fin1, err)
	}
	if _, err := os.Stat(resFile); !os.IsNotExist(err) {
		t.Fatal("release_session_resource did not remove target file")
	}

	// Escaping or empty target yields CleanupIndeterminate.
	s2 := mustStartSession(t, sStore, dir, "rel-clean").Session.SessionID
	_, _ = sStore.Mutate(s2, func(s *Session) (bool, error) {
		s.CleanupPolicy = []model.CleanupAction{{Type: model.CleanupReleaseSessionResource, Target: "../escape"}}
		return true, nil
	})
	fin2, err := Abort(ctx, sStore, s2)
	if err != nil || fin2.CleanupState != CleanupIndeterminate {
		t.Fatalf("Abort escaping release = %+v, want CleanupIndeterminate", fin2)
	}
}

func TestResumeStrictlyEnforcesMaxBytesBound(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir, _ := publishWorkflowSkill(t, root, "budget-res")
	sStore := NewStore(root)

	sessID := mustStartSession(t, sStore, dir, "budget-res").Session.SessionID
	res, err := Resume(ctx, sStore, sessID, 380)
	if err != nil {
		t.Fatalf("Resume(380): %v", err)
	}
	raw, _ := json.Marshal(res)
	if len(raw) > 380 || !res.Truncated {
		t.Fatalf("Resume(380) bytes=%d truncated=%v, want <=380 and truncated=true", len(raw), res.Truncated)
	}
	if _, err := Resume(ctx, sStore, sessID, 32); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("Resume(32) err = %v, want ErrBudgetExceeded", err)
	}
}

func TestPruneAcquiresLockAndPreservesLockInode(t *testing.T) {
	root := t.TempDir()
	dir, _ := publishWorkflowSkill(t, root, "lock-prune")
	sStore := NewStore(root)

	sessID := mustStartSession(t, sStore, dir, "lock-prune").Session.SessionID
	if _, err := sStore.Abandon(sessID); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	pruned, err := sStore.Prune(0)
	if err != nil || len(pruned) != 1 {
		t.Fatalf("Prune = %v, err=%v", pruned, err)
	}
	lockPath, _ := sStore.LockPath(sessID)
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("lock file should remain to preserve inode stability: %v", err)
	}
}

func TestResolveDependenciesWrapsUnderlyingError(t *testing.T) {
	sentinel := errors.New("registry offline")
	deps := []model.Dependency{{ID: "d1", Kind: model.DepDependsOn, TargetSkill: "pg-locks"}}
	_, _, err := resolveDependencies(context.Background(), deps, func(context.Context, model.Dependency) (PinnedDep, error) {
		return PinnedDep{}, sentinel
	})
	if !errors.Is(err, ErrDependencyUnresolved) {
		t.Fatalf("err = %v, want ErrDependencyUnresolved", err)
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want underlying sentinel preserved via %%w", err)
	}
}
