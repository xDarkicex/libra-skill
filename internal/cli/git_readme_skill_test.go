package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

func TestGitReadmeWorkflow(t *testing.T) {
	python := exec.Command("python3", "-c", "import tomllib")
	if err := python.Run(); err != nil {
		t.Skip("git-readme helpers require Python 3.11 or newer")
	}

	root := t.TempDir()
	source := filepath.Join("..", "..", "skills", "git-readme", "skill.yaml")
	mustRunOK(t, "ingest", "git-readme", source, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "validate", "git-readme", "--root", root, "--json")
	mustRunOK(t, "commit", "git-readme", "--base", "0", "--version", "1.0.0", "--root", root, "--json")
	started := mustRunJSONData(t, "start", "git-readme", "--root", root, "--json")
	assertGitReadmeNode(t, started, "scope")
	sid := started["session"].(map[string]any)["session_id"].(string)

	repo := gitReadmeFixture(t)
	target := filepath.Join(repo, "README.md")
	baseline := fmt.Sprintf("%x", sha256.Sum256([]byte("# Fixture\n")))
	scope := map[string]any{
		"root": repo, "target": target, "delivery": "draft",
		"existing_content": "preserve", "audience": "users",
	}
	assertGitReadmeNode(t, gitReadmeNext(t, root, sid, "scope", scope), "inventory")
	inventory := checkGitReadmeInventory(t, root, sid, repo)
	fork := gitReadmeNext(t, root, sid, "inventory", map[string]any{
		"inventory": inventory, "baseline": baseline, "limitations": []string{},
	})
	legs := []string{"interfaces", "dependencies", "structure", "request-flow", "data-flow"}
	if len(fork["active_nodes"].([]any)) != len(legs) {
		t.Fatalf("unexpected fork frontier: %v", fork["active_nodes"])
	}
	completeGitReadmeAnalysis(t, root, sid, legs)
	assertGitReadmeNode(t, gitReadmeNext(t, root, sid, "synthesize", map[string]any{
		"template": "wizard", "sections": []string{"Fixture"}, "limitations": []string{}, "banner": "skip",
	}), "draft")

	draft := filepath.Join(t.TempDir(), "README.md")
	assertGitReadmeNode(t, gitReadmeNext(t, root, sid, "draft", map[string]any{"draft_path": draft}), "review")
	digest := checkGitReadmeDraft(t, root, sid, repo, draft)
	assertGitReadmeNode(t, gitReadmeNext(t, root, sid, "review", map[string]any{
		"ok": true, "sha256": digest, "limitations": []string{},
	}), "deliver")
	finishGitReadme(t, root, sid, draft, digest)
}

func gitReadmeFixture(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "--template="},
		{"config", "remote.origin.url", "git@github.com:example/readme.git"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	writeGitReadmeFile(t, filepath.Join(repo, "package.json"), `{"name":"fixture","description":"Test project"}`)
	writeGitReadmeFile(t, filepath.Join(repo, "pnpm-lock.yaml"), "")
	writeGitReadmeFile(t, filepath.Join(repo, "README.md"), "# Fixture\n")
	workflowDir := filepath.Join(repo, ".github", "workflows")
	if err := os.MkdirAll(workflowDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeGitReadmeFile(t, filepath.Join(workflowDir, "ci.yml"), "name: CI\n")
	return repo
}

func checkGitReadmeInventory(t *testing.T, root, sid, repo string) map[string]any {
	t.Helper()
	refused, _, _ := run(t, "script", "git-readme", "scan_project.py", "--root", root, "--session", sid, "--", repo)
	if refused != 5 {
		t.Fatalf("untrusted helper exit = %d, want 5", refused)
	}
	mustRunOK(t, "trust", "git-readme", "scan_project.py", "--root", root, "--json")
	invalid, _, _ := run(t, "script", "git-readme", "scan_project.py", "--root", root, "--session", sid, "--", t.TempDir())
	if invalid != 1 {
		t.Fatalf("non-Git directory exit = %d, want 1", invalid)
	}
	inventory := gitReadmeScript(t, root, sid, "scan_project.py", repo)
	for key, want := range map[string]any{
		"github_slug": "example/readme",
		"project":     map[string]any{"name": "fixture", "description": "Test project", "source": "package.json"},
		"tool_hints":  []any{"pnpm"}, "workflow_files": []any{".github/workflows/ci.yml"},
		"readmes": []any{"README.md"}, "licenses": []any{},
	} {
		if !reflect.DeepEqual(inventory[key], want) {
			t.Errorf("inventory %s = %v, want %v", key, inventory[key], want)
		}
	}
	return inventory
}

func completeGitReadmeAnalysis(t *testing.T, root, sid string, legs []string) {
	t.Helper()
	result := map[string]any{
		"status": "applicable", "findings": []string{"Project metadata is available"},
		"sources": []string{"package.json"}, "limitations": []string{},
	}
	for i, leg := range legs[:len(legs)-1] {
		arrival := gitReadmeNext(t, root, sid, leg, result)
		if arrival["waiting_for_join"] != "synthesize" || len(arrival["active_nodes"].([]any)) != len(legs)-i-1 {
			t.Fatalf("unexpected join wait after %s: %v", leg, arrival)
		}
	}
	last := gitReadmeNext(t, root, sid, legs[len(legs)-1], map[string]any{
		"status": "not_applicable", "findings": []string{}, "sources": []string{}, "limitations": []string{},
	})
	assertGitReadmeNode(t, last, "synthesize")
	if len(last["joined_results"].(map[string]any)) != len(legs) {
		t.Fatalf("join did not receive all analyses: %v", last)
	}
}

func checkGitReadmeDraft(t *testing.T, root, sid, repo, draft string) string {
	t.Helper()
	mustRunOK(t, "trust", "git-readme", "check_readme.py", "--root", root, "--json")
	writeGitReadmeFile(t, draft, "# Fixture\n\nTODO [missing](missing.md) [escape](../)\n```\n{{FILE_TREE}}")
	bad := gitReadmeScript(t, root, sid, "check_readme.py", repo, draft)
	if bad["ok"] != false || bad["issue_count"] != float64(5) {
		t.Fatalf("expected five Markdown defects, got %v", bad)
	}
	rejected, _, stderr := run(t, "next", "git-readme", "--root", root, "--session", sid,
		"--from", "review", "--result", `{"ok":false,"sha256":"unchecked","limitations":[]}`, "--json")
	if rejected == 0 {
		t.Fatalf("review accepted failed check: %s", stderr)
	}
	content := "# Fixture\n\nSee [metadata](package.json).\n\n```text\nTODO\n```\n"
	writeGitReadmeFile(t, draft, content)
	good := gitReadmeScript(t, root, sid, "check_readme.py", repo, draft)
	want := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	if good["ok"] != true || good["sha256"] != want {
		t.Fatalf("unexpected successful check result: %v", good)
	}
	return want
}

func finishGitReadme(t *testing.T, root, sid, draft, digest string) {
	t.Helper()
	result := map[string]any{
		"status": "drafted", "path": draft, "sha256": digest,
		"summary": "Added an evidence-backed documentation link.", "limitations": []string{},
	}
	terminal := gitReadmeNext(t, root, sid, "deliver", result)
	if terminal["terminal"] != true || terminal["status"] != "ready_to_finish" {
		t.Fatalf("unexpected delivery state: %v", terminal)
	}
	artifact := filepath.Join(t.TempDir(), "delivery.json")
	writeGitReadmeFile(t, artifact, gitReadmeJSON(t, result))
	mustRunOK(t, "verify", "--session", sid, "--artifact", artifact, "--root", root, "--json")
	finished := mustRunJSONData(t, "finish", "--session", sid, "--root", root, "--json")
	if finished["status"] != "finished" {
		t.Fatalf("unexpected final state: %v", finished)
	}
}

func gitReadmeNext(t *testing.T, root, sid, node string, result any) map[string]any {
	t.Helper()
	return mustRunJSONData(t, "next", "git-readme", "--root", root, "--session", sid,
		"--from", node, "--result", gitReadmeJSON(t, result), "--json")
}

func assertGitReadmeNode(t *testing.T, data map[string]any, want string) {
	t.Helper()
	node, _ := data["node"].(map[string]any)
	if node["id"] != want {
		t.Fatalf("want node %q, got %v", want, node)
	}
}

func gitReadmeScript(t *testing.T, root, sid, name string, args ...string) map[string]any {
	t.Helper()
	command := []string{"script", "git-readme", name, "--root", root, "--session", sid, "--json", "--"}
	data := mustRunJSONData(t, append(command, args...)...)
	var report map[string]any
	if err := json.Unmarshal([]byte(data["stdout"].(string)), &report); err != nil {
		t.Fatalf("decode %s stdout: %v", name, err)
	}
	return report
}

func gitReadmeJSON(t *testing.T, value any) string {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func writeGitReadmeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
