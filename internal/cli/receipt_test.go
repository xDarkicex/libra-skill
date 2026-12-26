package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/runner"
	"github.com/xDarkicex/libra-skill/internal/session"
	"github.com/xDarkicex/libra-skill/internal/store"
)

func TestReceiptObserver(t *testing.T) {
	root, st, id := setupReceiptObserverTest(t)
	calls := 0
	observe := func(dir string, s *session.Session) string {
		calls++
		assertReceiptObserverCall(t, root, st, id, dir, s, calls)
		if calls == 1 {
			return ""
		}
		return "advisory only"
	}
	assertReceiptRun(t, root, id, "0", "", observe)
	assertReceiptRun(t, root, id, "2", "advisory only", observe)
	if calls != 2 {
		t.Fatal(calls)
	}
}

func setupReceiptObserverTest(t *testing.T) (string, *session.Store, string) {
	t.Helper()
	root := t.TempDir()
	dir := registry.SkillDirPath(root, "tools")
	if _, err := store.CreateDraft(dir, "tools", store.CreateOptions{Kind: model.SkillWorkflow, Description: "test", Mode: model.ModeReadOnly, MaxSteps: 5}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.ScriptsDir, "run.sh")
	if err := os.WriteFile(filepath.Join(dir, path), []byte("#!/bin/sh\necho actual\nexit \"$1\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateDraft(dir, func(d *model.Draft) error {
		d.Nodes = []model.Node{{ID: "n1", Kind: model.NodeStep, Scripts: []string{"run.sh"}}}
		d.Resources = []model.DraftResource{{Resource: model.Resource{ID: "run", Name: "run.sh", Kind: model.ResourceScript, MediaType: "text/x-shellscript", ReadOnly: true}, SourcePath: path}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Publish(context.Background(), dir, registry.NewCache(root), "", store.PublishOptions{Version: "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	mustRunJSONData(t, "trust", "tools", "run.sh", "--root", root, "--json")
	st := session.NewStore(root)
	started, err := session.Start(context.Background(), st, registry.SkillDirPath(root, "tools"), "tools", session.StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return root, st, started.Session.SessionID
}

func assertReceiptObserverCall(t *testing.T, root string, st *session.Store, id, dir string, s *session.Session, calls int) {
	t.Helper()
	if dir != root || s.SessionID != id || len(s.ScriptRuns) != calls {
		t.Fatal(dir, s)
	}
	if _, err := st.Mutate(id, func(saved *session.Session) (bool, error) {
		if len(saved.ScriptRuns) != calls || saved.ScriptRuns[calls-1].Stdout != "actual\n" {
			t.Fatal(saved.ScriptRuns)
		}
		return false, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func assertReceiptRun(t *testing.T, root, id, exit, wantAdvisory string, observe runner.ReceiptObserver) {
	t.Helper()
	var out, stderr bytes.Buffer
	code := RunWithObserver([]string{"script", "tools", "run.sh", "--root", root, "--json", "--session", id, "--", exit}, &out, &stderr, observe)
	data := decodeReceiptData(t, code, &out, &stderr)
	if data["stdout"] != "actual\n" {
		t.Fatal(data)
	}
	assertReceiptOutcome(t, exit, code, data, wantAdvisory)
}

func decodeReceiptData(t *testing.T, code int, stdout, stderr *bytes.Buffer) map[string]any {
	t.Helper()
	raw := stdout
	if code != 0 {
		raw = stderr
	}
	var result struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw.Bytes(), &result); err != nil {
		t.Fatal(err, stdout.String(), stderr.String())
	}
	return result.Data
}

func assertReceiptOutcome(t *testing.T, exit string, code int, data map[string]any, wantAdvisory string) {
	t.Helper()
	_, hint := data["advisory"]
	if exit == "0" {
		if code != 0 || hint {
			t.Fatal(code, data)
		}
		return
	}
	if code != 1 || data["advisory"] != wantAdvisory || data["exit_code"] != float64(2) {
		t.Fatal(code, data)
	}
}
