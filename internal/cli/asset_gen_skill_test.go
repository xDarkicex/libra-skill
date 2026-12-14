package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestAssetGenWorkflow(t *testing.T) {
	root := t.TempDir()
	publishAssetWorkflowFixture(t, root, "asset-gen")
	for _, state := range []string{"ready", "stopped"} {
		t.Run(state, func(t *testing.T) {
			started := mustRunJSONData(t, "start", "asset-gen", "--root", root, "--json")
			runAssetGenFixture(t, root, started, state)
		})
	}
	t.Run("venice", func(t *testing.T) {
		started := mustRunJSONData(t, "start", "asset-gen", "--root", root, "--json")
		assertGitReadmeNode(t, started, "brief")
		sid := started["session"].(map[string]any)["session_id"].(string)
		assertGitReadmeNode(t, assetGenNext(t, root, sid, "brief", map[string]any{
			"title": "Venice Cutout", "prompt": "Botanical cutout", "asset_type": "illustration",
			"source": "venice", "model": "mai-image-2-7-flash", "count": 2, "generation_authorized": true,
		}), "probe")
		assertGitReadmeNode(t, assetGenNext(t, root, sid, "probe", map[string]any{"state": "ready"}), "prepare")
		assertGitReadmeNode(t, assetGenNext(t, root, sid, "prepare", map[string]any{
			"job_dir": t.TempDir(), "count": 2,
		}), "submit")
		assertGitReadmeNode(t, assetGenNext(t, root, sid, "submit", map[string]any{"outcome": "response"}), "collect")
		result := map[string]any{
			"status": "generated",
			"assets": []any{
				map[string]any{"original_path": "/fixture/v1.png", "original_url": "/download/v1.png"},
				map[string]any{"original_path": "/fixture/v2.png", "original_url": "/download/v2.png"},
			},
			"limitations": []string{},
		}
		if terminal := assetGenNext(t, root, sid, "collect", result); terminal["status"] != "ready_to_finish" {
			t.Fatalf("venice asset generation did not reach delivery: %v", terminal)
		}
		artifact := filepath.Join(t.TempDir(), "result.json")
		writeGitReadmeFile(t, artifact, gitReadmeJSON(t, result))
		mustRunOK(t, "verify", "--session", sid, "--artifact", artifact, "--root", root, "--json")
		mustRunOK(t, "finish", "--session", sid, "--root", root, "--json")
	})
}

func TestGitReadmeBannerWorkflow(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("README checker requires python3")
	}
	root := t.TempDir()
	publishAssetWorkflowFixture(t, root, "asset-gen")
	publishAssetWorkflowFixture(t, root, "git-readme")
	repo := gitReadmeFixture(t)
	parent := mustRunJSONData(t, "start", "git-readme", "--root", root, "--json")
	sid := parent["session"].(map[string]any)["session_id"].(string)
	enterGitReadmeBanner(t, root, sid, repo)
	child := mustRunJSONData(t, "start", "asset-gen", "--parent-session", sid, "--root", root, "--json")
	if child["session"].(map[string]any)["parent_session_id"] != sid {
		t.Fatalf("child is not linked to the README session: %v", child)
	}
	runAssetGenFixture(t, root, child, "ready")
	checkStagedGitReadmeBanner(t, root, sid, repo)
}

func publishAssetWorkflowFixture(t *testing.T, root, name string) {
	t.Helper()
	path := filepath.Join("..", "..", "skills", name, "skill.yaml")
	mustRunOK(t, "ingest", name, path, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "validate", name, "--root", root, "--json")
	mustRunOK(t, "commit", name, "--base", "0", "--version", "1.0.0", "--root", root, "--json")
}

func runAssetGenFixture(t *testing.T, root string, started map[string]any, state string) {
	t.Helper()
	assertGitReadmeNode(t, started, "brief")
	sid := started["session"].(map[string]any)["session_id"].(string)
	assertGitReadmeNode(t, assetGenNext(t, root, sid, "brief", map[string]any{
		"title": "Fixture", "prompt": "A blue landscape", "asset_type": "banner",
		"source": "modal", "count": 1, "generation_authorized": true,
	}), "probe")
	initial := assetGenNext(t, root, sid, "probe", map[string]any{"state": state})
	if state == "stopped" {
		assertGitReadmeNode(t, initial, "start-studio")
		initial = assetGenNext(t, root, sid, "start-studio", map[string]any{"options_path": "/fixture/options.json"})
	}
	assertGitReadmeNode(t, initial, "prepare")
	assertGitReadmeNode(t, assetGenNext(t, root, sid, "prepare", map[string]any{
		"job_dir": t.TempDir(), "count": 1,
	}), "submit")
	assertGitReadmeNode(t, assetGenNext(t, root, sid, "submit", map[string]any{"outcome": "uncertain"}), "collect")
	result := map[string]any{
		"status": "uncertain", "assets": []any{}, "limitations": []string{"Fixture response timed out"},
	}
	if state == "ready" {
		result = map[string]any{
			"status": "generated", "assets": []any{map[string]any{
				"original_path": "/fixture/banner.png", "original_url": "/download/banner.png", "seed": 42,
			}}, "limitations": []string{},
		}
	}
	if terminal := assetGenNext(t, root, sid, "collect", result); terminal["status"] != "ready_to_finish" {
		t.Fatalf("asset generation did not reach delivery: %v", terminal)
	}
	artifact := filepath.Join(t.TempDir(), "result.json")
	writeGitReadmeFile(t, artifact, gitReadmeJSON(t, result))
	mustRunOK(t, "verify", "--session", sid, "--artifact", artifact, "--root", root, "--json")
	mustRunOK(t, "finish", "--session", sid, "--root", root, "--json")
}

func assetGenNext(t *testing.T, root, sid, node string, result any) map[string]any {
	t.Helper()
	return mustRunJSONData(t, "next", "asset-gen", "--root", root, "--session", sid,
		"--from", node, "--result", gitReadmeJSON(t, result), "--json")
}

func enterGitReadmeBanner(t *testing.T, root, sid, repo string) {
	t.Helper()
	assertGitReadmeNode(t, gitReadmeNext(t, root, sid, "scope", map[string]any{
		"root": repo, "target": filepath.Join(repo, "README.md"), "delivery": "draft",
		"existing_content": "preserve", "audience": "users", "generate_banner": true,
	}), "inventory")
	gitReadmeNext(t, root, sid, "inventory", map[string]any{
		"inventory": map[string]any{}, "baseline": "fixture", "limitations": []string{},
	})
	completeGitReadmeAnalysis(t, root, sid, []string{"interfaces", "dependencies", "structure", "request-flow", "data-flow"})
	assertGitReadmeNode(t, gitReadmeNext(t, root, sid, "synthesize", map[string]any{
		"template": "wizard", "sections": []string{"Fixture"}, "limitations": []string{}, "banner": "generate",
	}), "generate-banner")
}

func checkStagedGitReadmeBanner(t *testing.T, root, sid, repo string) {
	t.Helper()
	stage := t.TempDir()
	relative := "assets/readme/banner-e1c2ab48.svg"
	banner := filepath.Join(stage, relative)
	if err := os.MkdirAll(filepath.Dir(banner), 0o700); err != nil {
		t.Fatal(err)
	}
	writeGitReadmeFile(t, banner, `<svg xmlns="http://www.w3.org/2000/svg"/>`)
	assertGitReadmeNode(t, gitReadmeNext(t, root, sid, "generate-banner", map[string]any{
		"status": "staged", "staged_path": banner, "relative_path": relative,
		"sha256": "fixture", "alt": "Blue landscape", "limitations": []string{},
	}), "draft")
	draft := filepath.Join(stage, "README.md")
	writeGitReadmeFile(t, draft, "![Blue landscape]("+relative+")\n\n# Fixture\n\nSee [manifest](package.json).\n")
	assertGitReadmeNode(t, gitReadmeNext(t, root, sid, "draft", map[string]any{"draft_path": draft}), "review")
	mustRunOK(t, "trust", "git-readme", "check_readme.py", "--root", root, "--json")
	if without := gitReadmeScript(t, root, sid, "check_readme.py", repo, draft); without["ok"] != false {
		t.Fatalf("unstaged repository link passed: %v", without)
	}
	checked := gitReadmeScript(t, root, sid, "check_readme.py", repo, draft, relative)
	if checked["ok"] != true {
		t.Fatalf("staged banner link was not found: %v", checked)
	}
	assertInvalidStagedBanners(t, root, sid, repo, draft)
	assertGitReadmeNode(t, gitReadmeNext(t, root, sid, "review", map[string]any{
		"ok": true, "sha256": checked["sha256"], "limitations": []string{},
	}), "deliver")
	finishGitReadme(t, root, sid, draft, checked["sha256"].(string))
}

func assertInvalidStagedBanners(t *testing.T, root, sid, repo, draft string) {
	t.Helper()
	escaped := "assets/readme/escape.svg"
	outside := filepath.Join(t.TempDir(), "escape.svg")
	writeGitReadmeFile(t, outside, "<svg/>")
	if err := os.Symlink(outside, filepath.Join(filepath.Dir(draft), escaped)); err != nil {
		t.Fatal(err)
	}
	for _, relative := range []string{"../escape.svg", "assets/readme/missing.svg", escaped} {
		code, _, _ := run(t, "script", "git-readme", "check_readme.py", "--root", root,
			"--session", sid, "--json", "--", repo, draft, relative)
		if code == 0 {
			t.Errorf("checker accepted invalid staged banner %q", relative)
		}
	}
}
