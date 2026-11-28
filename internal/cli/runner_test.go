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

func setupPublishedCLIScriptSkill(t *testing.T, root string, name string, body string) {
	t.Helper()
	dir := registry.SkillDirPath(root, name)
	cache := registry.NewCache(root)
	if _, err := store.CreateDraft(dir, name, store.CreateOptions{
		Kind: model.SkillKnowledge, Description: "CLI script skill", Mode: model.ModeReadOnly,
	}); err != nil {
		t.Fatalf("CreateDraft: %v", err)
	}
	scriptFile := filepath.Join(dir, store.ScriptsDir, "run.sh")
	if err := os.WriteFile(scriptFile, []byte(body), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	if _, err := store.UpdateDraft(dir, func(d *model.Draft) error {
		d.Resources = []model.DraftResource{{
			Resource: model.Resource{
				ID: "run", Name: "run.sh", Kind: model.ResourceScript,
				MediaType: "text/x-shellscript", ReadOnly: true,
			},
			SourcePath: filepath.Join(store.ScriptsDir, "run.sh"),
		}}
		return nil
	}); err != nil {
		t.Fatalf("UpdateDraft: %v", err)
	}
	if _, err := store.Publish(context.Background(), dir, cache, "", store.PublishOptions{ExpectedBase: 0, Version: "1.0.0"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
}

func TestTrustScriptAndUntrustCLIFlow(t *testing.T) {
	root := t.TempDir()
	setupPublishedCLIScriptSkill(t, root, "tools", "#!/bin/sh\necho \"args:$*\"\n")

	// Untrusted script refused with exit 5.
	if code, _, _ := run(t, "script", "tools", "run.sh", "--root", root, "--json"); code != 5 {
		t.Fatalf("untrusted script exit code = %d, want 5", code)
	}

	// Trust and run with args after -- separator.
	mustRunJSONData(t, "trust", "tools", "run.sh", "--root", root, "--json")
	data := mustRunJSONData(t, "script", "tools", "run.sh", "--root", root, "--json", "--", "--flag-for-script", "val")
	if !strings.Contains(data["stdout"].(string), "args:--flag-for-script val") {
		t.Fatalf("unexpected stdout: %v", data["stdout"])
	}

	// Untrust revokes approval -> exit 5 again.
	mustRunJSONData(t, "untrust", "tools", "run.sh", "--root", root, "--json")
	if code, _, _ := run(t, "script", "tools", "run.sh", "--root", root, "--json"); code != 5 {
		t.Fatalf("untrusted after revoke exit code = %d, want 5", code)
	}
}

func TestScriptChildExit2ReturnsCLICode1AndDataExitCode2(t *testing.T) {
	root := t.TempDir()
	setupPublishedCLIScriptSkill(t, root, "exiter", "#!/bin/sh\nexit 2\n")
	mustRunJSONData(t, "trust", "exiter", "run.sh", "--root", root, "--json")

	code, _, stderr := run(t, "script", "exiter", "run.sh", "--root", root, "--json")
	if code != 1 {
		t.Fatalf("CLI exit code = %d, want 1 (never mirror child exit 2)", code)
	}
	env := envelope(t, stderr)
	data := env["data"].(map[string]any)
	if data["exit_code"] != float64(2) {
		t.Fatalf("data.exit_code = %v, want 2", data["exit_code"])
	}
}

func TestUntrustByResourceIDRevokesApproval(t *testing.T) {
	root := t.TempDir()
	setupPublishedCLIScriptSkill(t, root, "byid", "#!/bin/sh\necho ok\n")

	// Trust by resource ID ("run"), then untrust by resource ID ("run").
	mustRunJSONData(t, "trust", "byid", "run", "--root", root, "--json")
	untrustData := mustRunJSONData(t, "untrust", "byid", "run", "--root", root, "--json")
	if untrustData["revoked"] != float64(1) {
		t.Fatalf("revoked = %v, want 1", untrustData["revoked"])
	}
	if code, _, _ := run(t, "script", "byid", "run.sh", "--root", root, "--json"); code != 5 {
		t.Fatalf("script after untrust by ID exit code = %d, want 5", code)
	}
}
