package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/platform"
	"github.com/xDarkicex/libra-skill/internal/store"
	"github.com/xDarkicex/libra-skill/internal/testutil"
)

func hubGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	b, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, b)
	}
	return string(b)
}

func testHub(t *testing.T, roots ...string) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_AUTHOR_NAME", "Hub Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "hub@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "Hub Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "hub@example.invalid")
	dir := t.TempDir()
	hubGit(t, dir, "init", "--bare", "-b", "main")
	for _, root := range roots {
		mustRunOK(t, "--root", root, "hub", "init", dir)
	}
	return dir
}

func expectHubCode(t *testing.T, root string, want int, args ...string) {
	t.Helper()
	code, _, stderr := run(t, append([]string{"--json", "--root", root, "hub"}, args...)...)
	if code != want {
		t.Fatalf("%v: want %d got %d %s", args, want, code, stderr)
	}
}

func testHubFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestHubFullWorkflow(t *testing.T) {
	a, b, c := t.TempDir(), t.TempDir(), t.TempDir()
	repo := testHub(t, a, b, c)
	src := t.TempDir()
	guide := filepath.Join(src, "guide")
	if err := os.MkdirAll(filepath.Join(guide, "templates"), 0755); err != nil {
		t.Fatal(err)
	}
	writeAgentSkillFixture(t, guide)
	if err := os.WriteFile(filepath.Join(guide, "templates", "doc"), []byte("{{.Name}}\r\n"), 0751); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LIBRA_SKILL_ROOT", a)
	mustRunOK(t, "ingest", "guide", guide, "--format", "agent-skill")
	mustRunOK(t, "commit", "guide", "--base", "0", "--version", "1.0.0", "--message", "original")
	mustRunOK(t, "create", "private", "--kind", "knowledge", "--description", "excluded")
	mustRunOK(t, "commit", "private", "--base", "0")
	mustRunOK(t, "update", "guide", "--description", "working draft")
	push := []string{"hub", "push", "--all", "--source-root", src, "--history"}
	mustRunOK(t, push...)
	checkHubCatalog(t, repo, b, push)
	checkHubRestore(t, a, b)
	checkHubUpdates(t, b, c, src)
}

func checkHubCatalog(t *testing.T, repo, b string, push []string) {
	t.Helper()
	head := hubGit(t, repo, "rev-parse", "HEAD")
	mustRunOK(t, push...)
	if head != hubGit(t, repo, "rev-parse", "HEAD") {
		t.Fatal("non-idempotent push")
	}
	if !strings.Contains(mustRunOK(t, "hub", "status"), "current") {
		t.Fatal("publisher status")
	}
	index := hubGit(t, repo, "show", "HEAD:README.md")
	if strings.Contains(index, "private") || !strings.Contains(index, "[guide]") {
		t.Fatal(index)
	}
	for _, args := range [][]string{{"skills"}, {"search", "postgres"}, {"info", "guide"}, {"versions", "guide"}, {"status"}} {
		out := mustRunOK(t, append([]string{"--root", b, "hub"}, args...)...)
		if !strings.Contains(out, "1.0.0") {
			t.Fatal(out)
		}
	}
	mustRunJSONData(t, "schema", "hub push", "--json")
}

func checkHubRestore(t *testing.T, a, b string) {
	t.Helper()
	mustRunJSONData(t, "hub", "download", "--root", b, "--all", "--json")
	for _, f := range []string{"guide.libravdb", "draft.json", "scripts/check.sh", "references/locks.md"} {
		if !bytes.Equal(testHubFile(t, filepath.Join(a, "skills/guide", f)), testHubFile(t, filepath.Join(b, "skills/guide", f))) {
			t.Fatal(f)
		}
	}
	tmpl := filepath.Join(b, "skills/guide/hub-source/templates/doc")
	if string(testHubFile(t, tmpl)) != "{{.Name}}\r\n" {
		t.Fatal("template bytes")
	}
	if stat, err := os.Stat(tmpl); err != nil || (runtime.GOOS != "windows" && stat.Mode().Perm() != 0751) {
		t.Fatal("template mode", err)
	}
	if !strings.Contains(mustRunOK(t, "--root", b, "resource", "get", "guide", "ref-locks-md", "--mode", "content"), "ACCESS EXCLUSIVE") {
		t.Fatal("lost pinned resource")
	}
	if !strings.Contains(mustRunOK(t, "--root", b, "hub", "download", "guide"), "current") {
		t.Fatal("non-idempotent download")
	}
}

func checkHubUpdates(t *testing.T, b, c, src string) {
	t.Helper()
	mustRunOK(t, "commit", "guide", "--base", "1", "--version", "2.0.0")
	mustRunOK(t, "hub", "push", "guide", "--version", "2.0.0", "--source-root", src, "--history")
	if !strings.Contains(mustRunOK(t, "--root", b, "hub", "update", "--all", "--dry-run"), "update available") {
		t.Fatal("dry run")
	}
	if !strings.Contains(mustRunOK(t, "--root", b, "show", "guide", "--json"), "1.0.0") {
		t.Fatal("dry run mutated skill")
	}
	mustRunOK(t, "--root", b, "hub", "update", "--all")
	if !strings.Contains(mustRunOK(t, "--root", b, "show", "guide", "--json"), "2.0.0") {
		t.Fatal("update failed")
	}
	if !strings.Contains(mustRunOK(t, "--root", b, "export", "guide", "--revision", "1.0.0"), "Postgres tuning") {
		t.Fatal("lost history")
	}
	mustRunOK(t, "--root", c, "hub", "download", "guide", "--version", "1.0.0")
	mustRunOK(t, "--root", c, "update", "guide", "--description", "local edit")
	expectHubCode(t, c, 4, "update", "guide")
	expectHubCode(t, c, 4, "push", "guide")
	if !bytes.Contains(testHubFile(t, filepath.Join(c, "skills/guide/draft.json")), []byte("local edit")) {
		t.Fatal("overwrote draft")
	}
	expectHubCode(t, b, 4, "download", "guide", "--version", "1.0.0")
	expectHubCode(t, b, 3, "download", "guide", "--version", "9.0.0")
}

func TestHubDependenciesIntegrityAndFailure(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	repo := testHub(t, a, b)
	t.Setenv("LIBRA_SKILL_ROOT", a)
	for _, name := range []string{"dep", "flow"} {
		mustRunOK(t, "create", name, "--kind", "knowledge", "--description", "test")
		if name == "flow" {
			_, err := store.UpdateDraft(filepath.Join(a, "skills", name), func(d *model.Draft) error {
				d.Dependencies = []model.Dependency{{ID: "d1", TargetSkill: "dep", Kind: model.DepDependsOn, VersionConstraint: "^1.0.0"}}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		mustRunOK(t, "commit", name, "--base", "0", "--version", "1.0.0")
	}
	mustRunOK(t, "hub", "push", "flow")
	expectHubCode(t, b, 3, "download", "flow", "--with-deps")
	mustRunOK(t, "hub", "push", "--all")
	mustRunOK(t, "--root", b, "hub", "download", "flow", "--with-deps")
	mustRunOK(t, "--root", b, "show", "dep")
	mustRunOK(t, "update", "dep", "--description", "new")
	mustRunOK(t, "commit", "dep", "--base", "1")
	mustRunOK(t, "hub", "push", "dep")
	checkout := t.TempDir()
	hubGit(t, checkout, "clone", repo, ".")
	if err := os.WriteFile(filepath.Join(checkout, "skills/dep/versions/r2/installed/dep.libravdb"), []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	hubGit(t, checkout, "commit", "-am", "corrupt")
	hubGit(t, checkout, "push")
	expectHubCode(t, b, 6, "update", "dep")
	mustRunOK(t, "--root", b, "show", "dep")
	expectHubCode(t, a, 2, "download", "--all", "dep")
	expectHubCode(t, a, 2, "push", "../test")
	expectHubCode(t, a, 2, "init", "ext::bad")
	expectHubCode(t, a, 3, "info", "absent")
	t.Run("reject symlink", func(t *testing.T) {
		if err := testutil.Symlink(t, a, filepath.Join(a, "skills/flow/link")); err != nil {
			t.Fatal(err)
		}
		expectHubCode(t, a, 5, "push", "flow")
	})
	dir, err := platform.OpenStorage(a)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err = platform.TryLock(dir, false); err != nil {
		t.Fatal(err)
	}
	expectHubCode(t, a, 7, "download", "--all")
}

func TestHubPreservesWorkflowPinsAndRollsBackRegistryFailure(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	testHub(t, a, b)
	setupPublishedCLIWorkflow(t, a, "wf")
	mustRunOK(t, "--root", a, "hub", "push", "wf")
	mustRunOK(t, "--root", b, "hub", "download", "wf")
	env := mustRunJSONEnvelope(t, "start", "wf", "--root", b, "--json")
	id := mustStringField(t, env, "session_id")
	mustRunOK(t, "--root", a, "update", "wf", "--description", "v2")
	mustRunOK(t, "--root", a, "commit", "wf", "--base", "1", "--version", "2.0.0")
	mustRunOK(t, "--root", a, "hub", "push", "wf")
	old := filepath.Join(b, "skills/wf/wf.libravdb")
	before := testHubFile(t, old)
	if code, _, _ := run(t, "--root", b, "--registry", t.TempDir(), "hub", "update", "wf"); code == 0 {
		t.Fatal("accepted directory as registry")
	}
	if !bytes.Equal(before, testHubFile(t, old)) {
		t.Fatal("failed registry update replaced DB")
	}
	mustRunOK(t, "--root", b, "hub", "update", "wf")
	next := mustRunJSONEnvelope(t, "next", "wf", "--root", b, "--session", id, "--from", "n1", "--result", `{"done":true}`, "--json")
	if next["session_revision"] != float64(2) {
		t.Fatal(next)
	}
}

func TestHubLockAllowsDiscovery(t *testing.T) {
	root := t.TempDir()
	dir, err := platform.OpenStorage(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err = platform.TryLock(dir, true); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"version"}, {"capabilities"}, {"schema", "hub push"}} {
		mustRunOK(t, append([]string{"--root", root, "--json"}, args...)...)
	}
	if code, _, _ := run(t, "--root", root, "node"); code != 2 {
		t.Fatal(code)
	}
	if code, _, _ := run(t, "--root", root, "show", "wf"); code != 7 {
		t.Fatal(code)
	}
}

func TestHubFromDoesNotChangePushDestination(t *testing.T) {
	publisher, reader, guest := t.TempDir(), t.TempDir(), t.TempDir()
	source := testHub(t, publisher)
	destination := testHub(t, reader)
	setupPublishedCLIWorkflow(t, publisher, "shared")
	mustRunOK(t, "--root", publisher, "hub", "push", "shared")
	for _, root := range []string{guest, reader} {
		if !strings.Contains(mustRunOK(t, "--root", root, "hub", "list", "--from", source), "shared") {
			t.Fatal("missing shared skill")
		}
		mustRunOK(t, "--root", root, "hub", "download", "shared", "--from", source)
		mustRunOK(t, "--root", root, "hub", "update", "shared", "--from", source)
	}
	expectHubCode(t, guest, 6, "push", "shared")
	expectHubCode(t, reader, 2, "push", "shared", "--from", source)
	if got := mustRunOK(t, "--root", reader, "hub", "skills"); strings.Contains(got, "shared") {
		t.Fatal("destination changed")
	}
	mustRunOK(t, "--root", reader, "hub", "push", "shared")
	if !strings.Contains(hubGit(t, destination, "show", "HEAD:README.md"), "shared") {
		t.Fatal("push missed destination")
	}
}

func TestHubNamedRepositories(t *testing.T) {
	root, guest := t.TempDir(), t.TempDir()
	primary, other := testHub(t, root), testHub(t)
	setupPublishedCLIWorkflow(t, root, "sample")
	mustRunOK(t, "--root", root, "hub", "add", "team", other)
	mustRunOK(t, "--root", root, "hub", "push", "sample", "--to", "team")
	if hubGit(t, primary, "branch", "--list") != "" {
		t.Fatal("named push wrote to default")
	}
	mustRunOK(t, "--root", guest, "hub", "add", "team", other)
	mustRunOK(t, "--root", guest, "hub", "download", "sample", "--from", "team")
	expectHubCode(t, guest, 6, "push", "sample")
	mustRunOK(t, "--root", root, "hub", "push", "sample", "--to", "default")
	if !strings.Contains(hubGit(t, primary, "show", "HEAD:README.md"), "sample") {
		t.Fatal("lost default")
	}
	checkSavedHubs(t, root, other)
}

func checkSavedHubs(t *testing.T, root, other string) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
	hubs := mustRunJSONData(t, "--root", root, "hub", "list", "--json")["hubs"].([]any)
	if len(hubs) != 2 || hubs[0].(map[string]any)["default"] != true || hubs[1].(map[string]any)["url"] != other {
		t.Fatal(hubs)
	}
	mustRunOK(t, "--root", root, "hub", "remove", "default")
	expectHubCode(t, root, 6, "push", "sample")
	if !strings.Contains(mustRunOK(t, "--root", root, "hub", "list"), "team") {
		t.Fatal("lost named hub")
	}
	mustRunOK(t, "--root", root, "hub", "remove", "team")
	if _, err := os.Stat(filepath.Join(other, "HEAD")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "skills/sample/sample.libravdb")); err != nil {
		t.Fatal(err)
	}
	expectHubCode(t, root, 3, "remove", "team")
	expectHubCode(t, root, 3, "list", "--from", "team")
}

func TestHubConfigMigrationAndInvalidInput(t *testing.T) {
	root := t.TempDir()
	primary, other := testHub(t), testHub(t)
	path := filepath.Join(root, "hub.json")
	legacy, err := json.Marshal(primary)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	mustRunOK(t, "--root", root, "hub", "add", "second", other)
	if !strings.Contains(mustRunOK(t, "--root", root, "hub", "list"), primary) {
		t.Fatal("lost legacy config")
	}
	before := testHubFile(t, path)
	expectHubCode(t, root, 4, "add", "second", primary)
	expectHubCode(t, root, 2, "add", "default", primary)
	expectHubCode(t, root, 2, "add", "../bad", primary)
	expectHubCode(t, root, 2, "add", "token", "https://user:token@github.com/x/y")
	expectHubCode(t, root, 7, "add", "absent", filepath.Join(root, "missing"))
	expectHubCode(t, root, 3, "push", "sample", "--to", "absent")
	expectHubCode(t, root, 2, "push", "sample", "--to=")
	if !bytes.Equal(before, testHubFile(t, path)) {
		t.Fatal("invalid operation changed config")
	}
}

func TestHubPrivateBundle(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	repo := testHub(t, a, b)
	setupPublishedCLIWorkflow(t, a, "wf")
	t.Chdir(t.TempDir())
	for _, file := range []string{".private-tests/internal/cli/local_test.go", "skills/wf/templates/example"} {
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	mustRunOK(t, "--root", a, "hub", "push", "wf")
	if strings.Contains(hubGit(t, repo, "ls-tree", "--name-only", "HEAD"), "private-tests") {
		t.Fatal("implicit test publication")
	}
	expectHubCode(t, b, 3, "download", "--all", "--with-tests")
	expectHubCode(t, a, 2, "push-tests")
	mustRunOK(t, "--root", a, "hub", "push-tests", "--to", "default")
	t.Chdir(t.TempDir())
	mustRunOK(t, "--root", b, "hub", "download", "--all")
	if _, err := os.Stat(".private-tests"); !os.IsNotExist(err) {
		t.Fatal("implicit test restoration")
	}
	expectHubCode(t, b, 2, "download", "wf", "--with-tests")
	for range 2 {
		mustRunOK(t, "--root", b, "hub", "download", "--all", "--with-tests")
	}
	checkPrivateFiles(t, b)
}

func checkPrivateFiles(t *testing.T, root string) {
	for _, file := range []string{".private-tests/internal/cli/local_test.go", "skills/wf/templates/example"} {
		if string(testHubFile(t, file)) != "fixture" {
			t.Fatal(file)
		}
	}
	if err := os.WriteFile("skills/wf/templates/example", []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	expectHubCode(t, root, 4, "download", "--all", "--with-tests")
}

func TestHubTrackedVersionAndGitHistory(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	other := testHub(t, a, b)
	repo := testHub(t)
	for _, root := range []string{a, b} {
		mustRunOK(t, "--root", root, "hub", "add", "team", repo)
	}
	setupPublishedCLIWorkflow(t, a, "wf")
	mustRunOK(t, "--root", a, "hub", "push", "wf", "--to", "team")
	first := strings.TrimSpace(hubGit(t, repo, "rev-parse", "HEAD"))
	mustRunOK(t, "--root", b, "hub", "download", "wf", "--from", "team")
	mustRunOK(t, "--root", a, "update", "wf", "--description", "second")
	result := mustRunJSONData(t, "--root", a, "commit", "wf", "--base", "1", "--version", "2.0.0", "--json")
	if result["hub"] == nil || result["publication"] == nil {
		t.Fatal(result)
	}
	second := strings.TrimSpace(hubGit(t, repo, "rev-parse", "HEAD"))
	if first == second || hubGit(t, other, "branch", "--list") != "" {
		t.Fatal("incorrect push routing")
	}
	log := mustRunOK(t, "--root", b, "hub", "log", "wf")
	if !strings.Contains(log, first) || !strings.Contains(log, second) {
		t.Fatal(log)
	}
	mustRunOK(t, "--root", b, "hub", "update", "--all")
	checkGitRestore(t, b, first, second)
	mustRunOK(t, "--root", b, "start", "wf")
	expectHubCode(t, b, 4, "rollback", "wf", first)
	mustRunOK(t, "--root", a, "update", "wf", "--description", "draft")
	expectHubCode(t, a, 4, "pin", "wf", first)
}

func checkGitRestore(t *testing.T, b, first, second string) {
	t.Helper()
	expectHubCode(t, b, 2, "pin", "wf", "HEAD~1")
	expectHubCode(t, b, 3, "rollback", "wf", strings.Repeat("0", 40))
	mustRunOK(t, "--root", b, "hub", "rollback", "wf", first[:12])
	if !strings.Contains(mustRunOK(t, "--root", b, "show", "wf", "--json"), "1.0.0") {
		t.Fatal("wrong rollback")
	}
	mustRunOK(t, "--root", b, "hub", "update", "wf")
	mustRunOK(t, "--root", b, "hub", "pin", "wf", first)
	if !strings.Contains(mustRunOK(t, "--root", b, "hub", "update", "--all"), "pinned") {
		t.Fatal("pin ignored")
	}
	if code, _, _ := run(t, "--root", b, "commit", "wf", "--base", "1"); code != 4 {
		t.Fatal(code)
	}
	expectHubCode(t, b, 4, "push", "wf")
	expectHubCode(t, b, 4, "untrack", "wf")
	expectHubCode(t, b, 4, "rollback", "wf", second)
	mustRunOK(t, "--root", b, "hub", "unpin", "wf")
	mustRunOK(t, "--root", b, "hub", "update", "wf")
	if !strings.Contains(mustRunOK(t, "--root", b, "show", "wf", "--json"), "2.0.0") {
		t.Fatal("wrong version after unpin")
	}
}

func TestHubExplicitTrackingAndNoRedirect(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	repo := testHub(t, a, b)
	setupPublishedCLIWorkflow(t, a, "wf")
	mustRunOK(t, "--root", a, "hub", "push", "wf")
	mustRunOK(t, "--root", b, "hub", "download", "wf")
	t.Setenv("LIBRA_SKILL_ROOT", b)
	if !strings.Contains(mustRunOK(t, "hub", "tracking", "wf"), "publish=false") {
		t.Fatal("download enabled publication")
	}
	mustRunOK(t, "hub", "track", "--all")
	if !strings.Contains(mustRunOK(t, "hub", "tracking", "wf"), "publish=true") {
		t.Fatal("missing binding")
	}
	head := hubGit(t, repo, "rev-parse", "HEAD")
	mustRunOK(t, "commit", "wf", "--base", "1", "--version", "2.0.0", "--no-push")
	if head != hubGit(t, repo, "rev-parse", "HEAD") {
		t.Fatal("ignored --no-push")
	}
	mustRunOK(t, "hub", "push", "wf")
	replacement := testHub(t, b)
	code, _, stderr := run(t, "commit", "wf", "--base", "2", "--version", "3.0.0")
	if code != 4 || !strings.Contains(stderr, "locally") {
		t.Fatal(code, stderr)
	}
	if hubGit(t, replacement, "branch", "--list") != "" {
		t.Fatal("leaked to new default")
	}
	if !strings.Contains(mustRunOK(t, "show", "wf", "--json"), "3.0.0") {
		t.Fatal("lost local publication")
	}
	expectHubCode(t, b, 4, "push", "wf")
	mustRunOK(t, "hub", "untrack", "wf")
	expectHubCode(t, b, 3, "tracking", "wf")
}
