package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/agentdocs"
	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/store"
)

// publishSkill writes a published skill into the storage root.
//
// It is how a test gets a skill that the routing cache can hold.
func publishSkill(t *testing.T, root string, name string) {
	t.Helper()
	publishSkillIn(t, registry.SkillsDirPath(root), name)
}

// publishSkillIn writes a published skill into a skills directory.
func publishSkillIn(t *testing.T, skillsDir string, name string) {
	t.Helper()
	dir := filepath.Join(skillsDir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create skill directory: %v", err)
	}
	opened, err := store.Open(context.Background(), dir, name)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer opened.Close()
	skill := model.Skill{
		SkillID:      "01JQ8A",
		DBID:         "01JQ8B",
		Name:         name,
		DisplayName:  "DB Migration Auditor",
		Kind:         model.SkillHybrid,
		State:        model.StatePublished,
		Description:  "Audits PostgreSQL migrations for lock contention.",
		Version:      "1.4.0",
		Revision:     4,
		PublishedLSN: 4821,
		Mode:         model.ModeReadOnly,
		MaxSteps:     40,
		ContentHash:  "sha256:9f2b",
		PublishedAt:  "2026-11-27T10:00:00Z",
		Triggers:     model.TriggerSpec{Regex: []string{"(?i)audit.*migration"}},
	}
	if _, err := opened.WriteSkill(context.Background(), skill); err != nil {
		t.Fatalf("write skill: %v", err)
	}
}

// envelope reads the data of a JSON reply.
func envelope(t *testing.T, raw string) map[string]any {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	return decoded
}

func TestInitCreatesTheStorageRoot(t *testing.T) {
	root := t.TempDir()
	t.Chdir(t.TempDir())

	code, stdout, stderr := run(t, "init", "--root", root, "--no-docs", "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	for _, dir := range []string{root, registry.SkillsDirPath(root), registry.SessionsDirPath(root), registry.ScratchDirPath(root)} {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			t.Fatalf("%s was not created", dir)
		}
	}
	if _, err := os.Stat(registry.RegistryPath(root)); err != nil {
		t.Fatalf("registry was not created: %v", err)
	}
	data := envelope(t, stdout)["data"].(map[string]any)
	if data["root"] != root {
		t.Fatalf("root = %v, want %q", data["root"], root)
	}
}

func TestInitWritesTheInstructionBlock(t *testing.T) {
	root := t.TempDir()
	project := t.TempDir()
	t.Chdir(project)

	code, _, stderr := run(t, "init", "--root", root)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	for _, name := range []string{agentdocs.ClaudeFile, agentdocs.CodexFile} {
		content, err := os.ReadFile(filepath.Join(project, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if !strings.Contains(string(content), agentdocs.BeginMarker) {
			t.Fatalf("%s does not hold the managed block", name)
		}
	}
}

func TestInitWithoutDocsLeavesTheHostFilesAlone(t *testing.T) {
	root := t.TempDir()
	project := t.TempDir()
	t.Chdir(project)

	code, _, stderr := run(t, "init", "--root", root, "--no-docs")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(project, agentdocs.ClaudeFile)); !os.IsNotExist(err) {
		t.Fatal("init wrote the instruction file even though it was told not to")
	}
}

func TestReindexBuildsTheRegistryFromTheDatabases(t *testing.T) {
	root := t.TempDir()
	publishSkill(t, root, "db-migration-auditor")

	code, stdout, stderr := run(t, "reindex", "--root", root, "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	data := envelope(t, stdout)["data"].(map[string]any)
	if data["count"] != float64(1) {
		t.Fatalf("count = %v, want 1", data["count"])
	}

	cache := registry.NewCache(root)
	loaded, err := cache.Load()
	if err != nil {
		t.Fatalf("load registry: %v", err)
	}
	entry, present := loaded.Skills["db-migration-auditor"]
	if !present {
		t.Fatalf("registry = %v, want the published skill", loaded.Names())
	}
	if entry.Version != "1.4.0" || entry.PublishedRevision != 4 {
		t.Fatalf("entry = %+v, want the published version", entry)
	}
	if entry.Kind != string(model.SkillHybrid) {
		t.Fatalf("kind = %q, want %q", entry.Kind, model.SkillHybrid)
	}
	if len(entry.Triggers.Regex) != 1 {
		t.Fatalf("triggers = %v, want the published regex", entry.Triggers)
	}
}

func TestReindexSkipsADraft(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(registry.SkillsDirPath(root), "draft-skill")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create skill directory: %v", err)
	}

	code, stdout, stderr := run(t, "reindex", "--root", root, "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	data := envelope(t, stdout)["data"].(map[string]any)
	if data["count"] != float64(0) {
		t.Fatalf("count = %v, want 0: a draft is not published", data["count"])
	}
}

func TestListReadsTheRegistry(t *testing.T) {
	root := t.TempDir()
	publishSkill(t, root, "db-migration-auditor")
	if code, _, stderr := run(t, "reindex", "--root", root); code != 0 {
		t.Fatalf("reindex: exit code = %d (stderr: %s)", code, stderr)
	}

	code, stdout, stderr := run(t, "list", "--root", root, "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	data := envelope(t, stdout)["data"].(map[string]any)
	if data["count"] != float64(1) {
		t.Fatalf("count = %v, want 1", data["count"])
	}
	skills := data["skills"].([]any)
	entry := skills[0].(map[string]any)
	if entry["name"] != "db-migration-auditor" {
		t.Fatalf("name = %v, want %q", entry["name"], "db-migration-auditor")
	}
}

func TestListFiltersByKind(t *testing.T) {
	root := t.TempDir()
	publishSkill(t, root, "db-migration-auditor")
	if code, _, stderr := run(t, "reindex", "--root", root); code != 0 {
		t.Fatalf("reindex: exit code = %d (stderr: %s)", code, stderr)
	}

	code, stdout, stderr := run(t, "list", "--root", root, "--kind", "knowledge", "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	data := envelope(t, stdout)["data"].(map[string]any)
	if data["count"] != float64(0) {
		t.Fatalf("count = %v, want 0", data["count"])
	}
}

func TestListOnAnEmptyRegistrySucceeds(t *testing.T) {
	root := t.TempDir()
	code, stdout, stderr := run(t, "list", "--root", root, "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	data := envelope(t, stdout)["data"].(map[string]any)
	if data["count"] != float64(0) {
		t.Fatalf("count = %v, want 0", data["count"])
	}
}

func TestIndexReportsTheRoutingCache(t *testing.T) {
	root := t.TempDir()
	publishSkill(t, root, "db-migration-auditor")
	if code, _, stderr := run(t, "reindex", "--root", root); code != 0 {
		t.Fatalf("reindex: exit code = %d (stderr: %s)", code, stderr)
	}

	code, stdout, stderr := run(t, "index", "--root", root, "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	data := envelope(t, stdout)["data"].(map[string]any)
	if data["count"] != float64(1) {
		t.Fatalf("count = %v, want 1", data["count"])
	}
	if data["version"] != float64(1) {
		t.Fatalf("version = %v, want 1", data["version"])
	}
}

func TestStatusReportsDrift(t *testing.T) {
	root := t.TempDir()
	publishSkill(t, root, "db-migration-auditor")
	if code, _, stderr := run(t, "reindex", "--root", root); code != 0 {
		t.Fatalf("reindex: exit code = %d (stderr: %s)", code, stderr)
	}
	// A skill directory that the cache does not know about.
	if err := os.MkdirAll(filepath.Join(registry.SkillsDirPath(root), "unregistered"), 0o755); err != nil {
		t.Fatalf("create skill directory: %v", err)
	}

	code, stdout, stderr := run(t, "status", "--root", root, "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	data := envelope(t, stdout)["data"].(map[string]any)
	unregistered := data["unregistered_dirs"].([]any)
	if len(unregistered) != 1 || unregistered[0] != "unregistered" {
		t.Fatalf("unregistered = %v, want the skill that is not cached", unregistered)
	}
	if data["registered"] != float64(1) {
		t.Fatalf("registered = %v, want 1", data["registered"])
	}
}

func TestStatusReportsAMissingDirectory(t *testing.T) {
	root := t.TempDir()
	publishSkill(t, root, "db-migration-auditor")
	if code, _, stderr := run(t, "reindex", "--root", root); code != 0 {
		t.Fatalf("reindex: exit code = %d (stderr: %s)", code, stderr)
	}
	if err := os.RemoveAll(filepath.Join(registry.SkillsDirPath(root), "db-migration-auditor")); err != nil {
		t.Fatalf("remove skill directory: %v", err)
	}

	code, stdout, stderr := run(t, "status", "--root", root, "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	data := envelope(t, stdout)["data"].(map[string]any)
	missing := data["missing_dirs"].([]any)
	if len(missing) != 1 || missing[0] != "db-migration-auditor" {
		t.Fatalf("missing = %v, want the cached skill with no directory", missing)
	}
}

func TestStatusIntegrityComparesTheContentHashes(t *testing.T) {
	root := t.TempDir()
	publishSkill(t, root, "db-migration-auditor")
	if code, _, stderr := run(t, "reindex", "--root", root); code != 0 {
		t.Fatalf("reindex: exit code = %d (stderr: %s)", code, stderr)
	}

	code, stdout, stderr := run(t, "status", "--root", root, "--integrity", "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	data := envelope(t, stdout)["data"].(map[string]any)
	checks := data["integrity"].([]any)
	if len(checks) != 1 {
		t.Fatalf("integrity = %v, want one check", checks)
	}
	check := checks[0].(map[string]any)
	if check["ok"] != true {
		t.Fatalf("check = %v, want the hashes to match", check)
	}
}

func TestAgentdocsSyncIsIdempotent(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	t.Setenv("LIBRA_SKILL_ROOT", t.TempDir())

	code, _, stderr := run(t, "agentdocs", "sync", "--target", "claude")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	first, err := os.ReadFile(filepath.Join(project, agentdocs.ClaudeFile))
	if err != nil {
		t.Fatalf("read instruction file: %v", err)
	}
	code, _, stderr = run(t, "agentdocs", "sync", "--target", "claude")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	second, err := os.ReadFile(filepath.Join(project, agentdocs.ClaudeFile))
	if err != nil {
		t.Fatalf("read instruction file: %v", err)
	}
	if string(first) != string(second) {
		t.Fatal("a second sync changed the file")
	}
}

func TestAgentdocsSyncKeepsTheRestOfTheFile(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	t.Setenv("LIBRA_SKILL_ROOT", t.TempDir())
	original := "# My project\n\nSome rules of my own.\n"
	if err := os.WriteFile(filepath.Join(project, agentdocs.ClaudeFile), []byte(original), 0o644); err != nil {
		t.Fatalf("write instruction file: %v", err)
	}

	code, _, stderr := run(t, "agentdocs", "sync", "--target", "claude")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	content, err := os.ReadFile(filepath.Join(project, agentdocs.ClaudeFile))
	if err != nil {
		t.Fatalf("read instruction file: %v", err)
	}
	if !strings.Contains(string(content), "Some rules of my own.") {
		t.Fatal("the sync dropped the text around the block")
	}
	if !strings.Contains(string(content), agentdocs.BeginMarker) {
		t.Fatal("the sync did not write the block")
	}
}

func TestAgentdocsStatusReportsTheBlock(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	t.Setenv("LIBRA_SKILL_ROOT", t.TempDir())

	code, stdout, stderr := run(t, "agentdocs", "status", "--target", "claude", "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	data := envelope(t, stdout)["data"].(map[string]any)
	files := data["files"].([]any)
	state := files[0].(map[string]any)
	if state["present"] != false {
		t.Fatalf("state = %v, want no block", state)
	}

	if code, _, stderr := run(t, "agentdocs", "sync", "--target", "claude"); code != 0 {
		t.Fatalf("sync: exit code = %d (stderr: %s)", code, stderr)
	}
	code, stdout, stderr = run(t, "agentdocs", "status", "--target", "claude", "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	data = envelope(t, stdout)["data"].(map[string]any)
	files = data["files"].([]any)
	state = files[0].(map[string]any)
	if state["present"] != true || state["current"] != true {
		t.Fatalf("state = %v, want a current block", state)
	}
}

func TestProjectSkillsDoNotLeakIntoTheGlobalCache(t *testing.T) {
	root := t.TempDir()
	project := t.TempDir()
	publishSkill(t, root, "global-skill")
	publishSkillIn(t, registry.OverlaySkillsDir(project), "project-skill")

	t.Chdir(project)
	if code, _, stderr := run(t, "reindex", "--root", root); code != 0 {
		t.Fatalf("reindex: exit code = %d (stderr: %s)", code, stderr)
	}
	code, stdout, stderr := run(t, "list", "--root", root, "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	data := envelope(t, stdout)["data"].(map[string]any)
	if data["count"] != float64(2) {
		t.Fatalf("count = %v, want the global skill and the project's", data["count"])
	}

	// Outside the project, the project's skill is not offered.
	elsewhere := t.TempDir()
	t.Chdir(elsewhere)
	code, stdout, stderr = run(t, "list", "--root", root, "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	data = envelope(t, stdout)["data"].(map[string]any)
	if data["count"] != float64(1) {
		t.Fatalf("count = %v, want only the global skill", data["count"])
	}
	skills := data["skills"].([]any)
	entry := skills[0].(map[string]any)
	if entry["name"] != "global-skill" {
		t.Fatalf("name = %v, want %q", entry["name"], "global-skill")
	}
}

func TestAProjectSkillShadowsTheGlobalOne(t *testing.T) {
	root := t.TempDir()
	project := t.TempDir()
	publishSkill(t, root, "shared")
	publishSkillIn(t, registry.OverlaySkillsDir(project), "shared")

	t.Chdir(project)
	if code, _, stderr := run(t, "reindex", "--root", root); code != 0 {
		t.Fatalf("reindex: exit code = %d (stderr: %s)", code, stderr)
	}
	code, stdout, stderr := run(t, "list", "--root", root, "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	data := envelope(t, stdout)["data"].(map[string]any)
	if data["count"] != float64(1) {
		t.Fatalf("count = %v, want the shadowed skill once", data["count"])
	}
	skills := data["skills"].([]any)
	entry := skills[0].(map[string]any)
	if !strings.HasPrefix(entry["path"].(string), project) {
		t.Fatalf("path = %v, want the project's copy", entry["path"])
	}
}

func TestStatusIntegrityDoesNotCreateAMissingDatabase(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(registry.SkillsDirPath(root), "no-database")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create skill directory: %v", err)
	}
	cache := registry.NewCache(root)
	err := cache.Update(func(loaded *registry.Registry) error {
		loaded.Skills["no-database"] = registry.Entry{
			Name:        "no-database",
			Path:        dir,
			ContentHash: "sha256:abc",
		}
		return nil
	})
	if err != nil {
		t.Fatalf("update registry: %v", err)
	}

	code, _, stderr := run(t, "status", "--root", root, "--integrity", "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "no-database.libravdb")); !os.IsNotExist(err) {
		t.Fatal("the integrity check created a database")
	}
}

func mustRunJSONData(t *testing.T, args ...string) map[string]any {
	t.Helper()
	code, stdout, stderr := run(t, args...)
	if code != 0 {
		t.Fatalf("command %v: exit code = %d (stderr: %s)", args, code, stderr)
	}
	return envelope(t, stdout)["data"].(map[string]any)
}

func TestReindexDropsRemovedLastProjectOverlaySkill(t *testing.T) {
	root := t.TempDir()
	project := t.TempDir()
	overlay := registry.OverlaySkillsDir(project)
	publishSkillIn(t, overlay, "ephemeral")

	t.Chdir(project)
	data := mustRunJSONData(t, "reindex", "--root", root, "--json")
	if data["count"] != float64(1) {
		t.Fatalf("count = %v, want 1", data["count"])
	}

	if err := os.RemoveAll(filepath.Join(overlay, "ephemeral")); err != nil {
		t.Fatalf("remove overlay skill: %v", err)
	}
	data = mustRunJSONData(t, "reindex", "--root", root, "--json")
	if data["count"] != float64(0) {
		t.Fatalf("count after removal = %v, want 0", data["count"])
	}
	dropped := data["dropped"].([]any)
	if len(dropped) != 1 || dropped[0] != "ephemeral" {
		t.Fatalf("dropped = %v, want [ephemeral]", dropped)
	}

	listData := mustRunJSONData(t, "list", "--root", root, "--json")
	if listData["count"] != float64(0) {
		t.Fatalf("list still sees removed project skill: %v", listData)
	}
}

func TestRegistryFlagOverridesDefaultCachePath(t *testing.T) {
	root := t.TempDir()
	customRegistry := filepath.Join(t.TempDir(), "custom-registry.json")
	publishSkill(t, root, "audit")

	code, _, stderr := run(t, "reindex", "--root", root, "--registry", customRegistry, "--json")
	if code != 0 {
		t.Fatalf("reindex: exit code = %d (stderr: %s)", code, stderr)
	}
	if _, err := os.Stat(customRegistry); err != nil {
		t.Fatalf("expected custom registry at %s: %v", customRegistry, err)
	}
	if _, err := os.Stat(registry.RegistryPath(root)); !os.IsNotExist(err) {
		t.Fatalf("default registry should not have been written")
	}

	code, stdout, stderr := run(t, "list", "--root", root, "--registry", customRegistry, "--json")
	if code != 0 {
		t.Fatalf("list: exit code = %d (stderr: %s)", code, stderr)
	}
	if envelope(t, stdout)["data"].(map[string]any)["count"] != float64(1) {
		t.Fatalf("list via --registry returned wrong count: %s", stdout)
	}
}
