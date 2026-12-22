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
	"github.com/xDarkicex/libra-skill/internal/session"
	"github.com/xDarkicex/libra-skill/internal/store"
)

func TestReceiptObserver(t *testing.T) {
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
	id := started.Session.SessionID
	calls := 0
	observe := func(dir string, s *session.Session) string {
		calls++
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
		if calls == 1 {
			return ""
		}
		return "advisory only"
	}
	for _, exit := range []string{"0", "2"} {
		var out, stderr bytes.Buffer
		code := RunWithObserver([]string{"script", "tools", "run.sh", "--root", root, "--json", "--session", id, "--", exit}, &out, &stderr, observe)
		var result struct {
			Data map[string]any `json:"data"`
		}
		if code != 0 {
			out = stderr
		}
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err, out.String(), stderr.String())
		}
		if result.Data["stdout"] != "actual\n" {
			t.Fatal(result)
		}
		_, hint := result.Data["advisory"]
		if exit == "0" && (code != 0 || hint) {
			t.Fatal(code, result)
		}
		if exit == "2" && (code != 1 || result.Data["advisory"] != "advisory only" || result.Data["exit_code"] != float64(2)) {
			t.Fatal(code, result)
		}
	}
	if calls != 2 {
		t.Fatal(calls)
	}
}
