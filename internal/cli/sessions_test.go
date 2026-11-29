package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/store"
)

func setupPublishedCLIWorkflow(t *testing.T, root string, name string) {
	t.Helper()
	dir := registry.SkillDirPath(root, name)
	cache := registry.NewCache(root)
	if _, err := store.CreateDraft(dir, name, store.CreateOptions{
		Kind:        model.SkillWorkflow,
		Description: "CLI workflow test",
		Mode:        model.ModeReadOnly,
		MaxSteps:    5,
	}); err != nil {
		t.Fatalf("CreateDraft: %v", err)
	}
	schema := model.JSONSchema{"type": "object", "required": []any{"ok"}}
	if _, err := store.UpdateDraft(dir, func(d *model.Draft) error {
		d.Skill.OutputSchema = &schema
		d.Nodes = []model.Node{
			{ID: "n1", Kind: model.NodeStep, Title: "Step 1", Instructions: "Do step 1"},
			{ID: "n2", Kind: model.NodeStep, Title: "Step 2", Instructions: "Do step 2"},
		}
		d.Edges = []model.Edge{{ID: "e1", Kind: model.EdgeNext, From: "n1", To: "n2"}}
		return nil
	}); err != nil {
		t.Fatalf("UpdateDraft: %v", err)
	}
	if _, err := store.Publish(context.Background(), dir, cache, "", store.PublishOptions{ExpectedBase: 0, Version: "1.0.0"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
}

func TestSessionCLIEndToEndWorkflow(t *testing.T) {
	root := t.TempDir()
	setupPublishedCLIWorkflow(t, root, "wf")

	startEnv := mustRunJSONEnvelope(t, "start", "wf", "--root", root, "--json")
	sessID := mustStringField(t, startEnv, "session_id")
	if startEnv["session_revision"] != float64(1) {
		t.Fatalf("unexpected start envelope: %v", startEnv)
	}

	nextEnv := mustRunJSONEnvelope(t, "next", "wf", "--root", root, "--session", sessID, "--from", "n1", "--result", `{"done":true}`, "--json")
	if nextEnv["session_revision"] != float64(2) {
		t.Fatalf("next revision = %v, want 2", nextEnv["session_revision"])
	}
	mustRunJSONData(t, "resume", sessID, "--root", root, "--json")

	// Complete terminal node n2.
	termData := mustRunJSONData(t, "next", "wf", "--root", root, "--session", sessID, "--from", "n2", "--json")
	if termData["terminal"] != true || termData["status"] != "ready_to_finish" {
		t.Fatalf("terminal next = %v", termData)
	}

	// Verify artifact and finish.
	art := filepath.Join(t.TempDir(), "report.json")
	_ = os.WriteFile(art, []byte(`{"ok":true}`), 0o644)
	mustRunJSONData(t, "verify", "--root", root, "--session", sessID, "--artifact", art, "--json")
	finData := mustRunJSONData(t, "finish", "--root", root, "--session", sessID, "--json")
	if finData["status"] != "finished" {
		t.Fatalf("finish = %v", finData)
	}

	// Inspect and prune finished session.
	listData := mustRunJSONData(t, "sessions", "list", "--root", root, "--skill", "wf", "--json")
	if listData["count"] != float64(1) {
		t.Fatalf("sessions list count = %v, want 1", listData["count"])
	}
	mustRunJSONData(t, "sessions", "show", sessID, "--root", root, "--json")
	pruneData := mustRunJSONData(t, "sessions", "prune", "--root", root, "--older-than", "0s", "--json")
	if pruneData["count"] != float64(1) {
		t.Fatalf("prune count = %v, want 1", pruneData["count"])
	}
}

func mustRunJSONEnvelope(t *testing.T, args ...string) map[string]any {
	t.Helper()
	code, stdout, stderr := run(t, args...)
	if code != 0 {
		t.Fatalf("command %v: exit code = %d (stderr: %s)", args, code, stderr)
	}
	return envelope(t, stdout)
}

func mustStringField(t *testing.T, m map[string]any, key string) string {
	t.Helper()
	val, ok := m[key].(string)
	if !ok || val == "" {
		t.Fatalf("%s = %v, want non-empty string", key, m[key])
	}
	return val
}

func TestStartRejectsIncompatibleDependencyVersionConstraint(t *testing.T) {
	root := t.TempDir()
	cache := registry.NewCache(root)

	// Publish dependency at 1.0.0.
	depDir := registry.SkillDirPath(root, "pg-locks")
	if _, err := store.CreateDraft(depDir, "pg-locks", store.CreateOptions{Kind: model.SkillKnowledge, Description: "locks"}); err != nil {
		t.Fatalf("CreateDraft dep: %v", err)
	}
	if _, err := store.Publish(context.Background(), depDir, cache, "", store.PublishOptions{ExpectedBase: 0, Version: "1.0.0"}); err != nil {
		t.Fatalf("Publish dep: %v", err)
	}

	// Publish workflow requiring pg-locks ^2.0.0.
	wfDir := registry.SkillDirPath(root, "auditor")
	if _, err := store.CreateDraft(wfDir, "auditor", store.CreateOptions{Kind: model.SkillWorkflow, Description: "audit", MaxSteps: 5}); err != nil {
		t.Fatalf("CreateDraft wf: %v", err)
	}
	if _, err := store.UpdateDraft(wfDir, func(d *model.Draft) error {
		d.Nodes = []model.Node{{ID: "n1", Kind: model.NodeStep}}
		d.Dependencies = []model.Dependency{{ID: "d1", TargetSkill: "pg-locks", Kind: model.DepDependsOn, VersionConstraint: "^2.0.0"}}
		return nil
	}); err != nil {
		t.Fatalf("UpdateDraft wf: %v", err)
	}
	if _, err := store.Publish(context.Background(), wfDir, cache, "", store.PublishOptions{ExpectedBase: 0, Version: "1.0.0"}); err != nil {
		t.Fatalf("Publish wf: %v", err)
	}

	if code, _, _ := run(t, "start", "auditor", "--root", root, "--json"); code == 0 {
		t.Fatal("start must fail when required dependency version does not satisfy constraint")
	}
}

func TestSessionsListHumanTextIncludesRowDetails(t *testing.T) {
	root := t.TempDir()
	setupPublishedCLIWorkflow(t, root, "wf")

	startEnv := mustRunJSONEnvelope(t, "start", "wf", "--root", root, "--json")
	sessID := startEnv["session_id"].(string)

	code, stdout, stderr := run(t, "sessions", "list", "--root", root)
	if code != 0 {
		t.Fatalf("sessions list text exit=%d stderr=%s", code, stderr)
	}
	for _, want := range []string{sessID, "wf", "active", "active=n1"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("sessions list text output %q missing %q", stdout, want)
		}
	}
}
