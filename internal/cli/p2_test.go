package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/model"
	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/store"
	"github.com/xDarkicex/libra-skill/internal/testutil"
)

func decodeEnvelopeMap(t *testing.T, raw string) map[string]any {
	t.Helper()
	var env map[string]any
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatalf("decode envelope %q: %v", raw, err)
	}
	return env
}

func mustRunOK(t *testing.T, args ...string) string {
	t.Helper()
	code, stdout, stderr := run(t, args...)
	if code != 0 {
		t.Fatalf("run %v exit=%d stderr=%s", args, code, stderr)
	}
	return stdout
}

func TestP2IngestAgentSkillAndExportHistorical(t *testing.T) {
	root := t.TempDir()
	srcDir := t.TempDir()
	writeAgentSkillFixture(t, srcDir)

	stdout := mustRunOK(t, "ingest", "pg-guide", srcDir, "--format", "agent-skill", "--root", root, "--json")
	env := decodeEnvelopeMap(t, stdout)
	data := env["data"].(map[string]any)
	if data["resources"].(float64) != 2 {
		t.Fatalf("ingested resources = %v, want 2", data["resources"])
	}

	mustRunOK(t, "validate", "pg-guide", "--root", root, "--json")
	mustRunOK(t, "commit", "pg-guide", "--base", "0", "--version", "1.0.0", "--root", root, "--json")
	mustRunOK(t, "update", "pg-guide", "--description", "Updated v2 Postgres guide", "--root", root, "--json")
	mustRunOK(t, "commit", "pg-guide", "--base", "1", "--version", "2.0.0", "--root", root, "--json")

	// Export v1.0.0 historically and verify original description is reconstructed.
	yamlV1 := mustRunOK(t, "export", "pg-guide", "--revision", "1.0.0", "--root", root)
	if !strings.Contains(yamlV1, "Postgres tuning handbook") || strings.Contains(yamlV1, "Updated v2") {
		t.Fatalf("historical export v1 unexpected:\n%s", yamlV1)
	}

	// Re-ingest exported skill.yaml into a second skill name, then validate,
	// commit, and hydrate its resource to prove pinned bytes survived round-trip.
	yamlPath := filepath.Join(t.TempDir(), "skill.yaml")
	if err := os.WriteFile(yamlPath, []byte(yamlV1), 0o644); err != nil {
		t.Fatalf("write skill.yaml: %v", err)
	}
	mustRunOK(t, "ingest", "pg-guide-copy", yamlPath, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "validate", "pg-guide-copy", "--root", root, "--json")
	mustRunOK(t, "commit", "pg-guide-copy", "--base", "0", "--version", "1.0.0", "--root", root, "--json")
	resOut := mustRunOK(t, "resource", "get", "pg-guide-copy", "ref-locks-md", "--mode", "content", "--root", root, "--json")
	if !strings.Contains(resOut, "ACCESS EXCLUSIVE") {
		t.Fatalf("round-tripped resource content missing: %s", resOut)
	}
}

func writeAgentSkillFixture(t *testing.T, dir string) {
	t.Helper()
	skillMD := "---\nname: PG Guide\ndescription: Postgres tuning handbook\nkind: knowledge\nmode: read_only\n---\n\n# Postgres Tuning\n\nUse EXPLAIN ANALYZE before adding indexes.\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(skillMD), 0o644); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
	for rel, body := range map[string]string{
		"references/locks.md": "# Locks\nACCESS EXCLUSIVE blocks reads and writes.\n",
		"scripts/check.sh":    "#!/bin/sh\necho ok\n",
	} {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
}

func TestP2ShimClaudeAndCodex(t *testing.T) {
	root := t.TempDir()
	publishMinimalKnowledgeSkill(t, root, "pg-locks", "Postgres lock reference")

	outClaude := filepath.Join(t.TempDir(), "claude")
	code, stdout, stderr := run(t, "shim", "--target", "claude", "--skill", "pg-locks", "--out", outClaude, "--root", root, "--json")
	if code != 0 {
		t.Fatalf("shim claude exit=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "SKILL.md") {
		t.Fatalf("shim claude stdout = %s", stdout)
	}
	raw, err := os.ReadFile(filepath.Join(outClaude, "pg-locks", "SKILL.md"))
	if err != nil || !strings.Contains(string(raw), "libra-skill context --skill pg-locks --json") {
		t.Fatalf("claude SKILL.md invalid: err=%v content=%s", err, string(raw))
	}

	outCodex := filepath.Join(t.TempDir(), "codex")
	code, _, stderr = run(t, "shim", "--target", "codex", "--skill", "pg-locks", "--out", outCodex, "--root", root, "--json")
	if code != 0 {
		t.Fatalf("shim codex exit=%d stderr=%s", code, stderr)
	}
	agentsRaw, err := os.ReadFile(filepath.Join(outCodex, "AGENTS.md"))
	if err != nil || !strings.Contains(string(agentsRaw), "libra-skill show pg-locks --json") {
		t.Fatalf("codex AGENTS.md invalid: err=%v content=%s", err, string(agentsRaw))
	}

	if code, _, _ := run(t, "shim", "--target", "invalid", "--skill", "pg-locks", "--out", outCodex, "--root", root); code != 2 {
		t.Fatalf("invalid target exit=%d, want 2", code)
	}
}

func TestP2SchemaAndAllCommandsImplemented(t *testing.T) {
	stdout := mustRunOK(t, "schema", "commit", "--json")
	env := decodeEnvelopeMap(t, stdout)
	data := env["data"].(map[string]any)
	if data["command"] != "commit" || data["implemented"] != true {
		t.Fatalf("schema commit unexpected: %+v", data)
	}

	stdout = mustRunOK(t, "schema", "node add", "--json")
	if !strings.Contains(stdout, `"command": "node add"`) {
		t.Fatalf("schema node add stdout = %s", stdout)
	}

	if code, _, _ := run(t, "schema", "no-such-cmd", "--json"); code != 3 {
		t.Fatalf("schema unknown exit=%d, want 3", code)
	}
	assertAllCapabilitiesImplemented(t)
}

func assertAllCapabilitiesImplemented(t *testing.T) {
	t.Helper()
	stdout := mustRunOK(t, "capabilities", "--json")
	capEnv := decodeEnvelopeMap(t, stdout)
	capData := capEnv["data"].(map[string]any)
	for _, rawCmd := range capData["commands"].([]any) {
		c := rawCmd.(map[string]any)
		if c["name"] == "help" {
			continue
		}
		if c["implemented"] != true {
			t.Fatalf("command %v is not implemented", c["path"])
		}
	}
}

func TestGoldenEnvelopeShapes(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name     string
		args     []string
		wantCode int
		wantOK   bool
		wantKind string
	}{
		{name: "ok", args: []string{"version", "--json"}, wantCode: 0, wantOK: true},
		{name: "usage", args: []string{"unknown-cmd", "--json"}, wantCode: 2, wantOK: false, wantKind: "usage"},
		{name: "notfound", args: []string{"show", "missing", "--root", root, "--json"}, wantCode: 3, wantOK: false, wantKind: "notfound"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := run(t, tc.args...)
			if code != tc.wantCode {
				t.Fatalf("code=%d, want %d (stderr=%s)", code, tc.wantCode, stderr)
			}
			stream := stdout
			if !tc.wantOK {
				stream = stderr
			}
			env := decodeEnvelopeMap(t, stream)
			if env["protocol_version"] != "1" || env["ok"] != tc.wantOK {
				t.Fatalf("envelope=%+v", env)
			}
			if !tc.wantOK {
				errObj := env["error"].(map[string]any)
				if errObj["kind"] != tc.wantKind {
					t.Fatalf("error.kind=%v, want %q", errObj["kind"], tc.wantKind)
				}
			}
		})
	}
}

// TestEndToEndDBMigrationAuditorAcceptance verifies the complete SPEC.md §17
// acceptance scenario end-to-end through the CLI.
func TestEndToEndDBMigrationAuditorAcceptance(t *testing.T) {
	root := t.TempDir()
	setupDBMigrationAuditorDraft(t, root)

	// 1. Validate & commit.
	mustRunOK(t, "validate", "db-migration-auditor", "--root", root, "--json")
	mustRunOK(t, "commit", "db-migration-auditor", "--base", "0", "--version", "1.0.0", "--root", root, "--json")

	// 2. Match by intent (zero DB opens) & query lock_rules.
	matchOut := mustRunOK(t, "match", "--intent", "audit my postgres migration for lock contention", "--root", root, "--json")
	if !strings.Contains(matchOut, `"db-migration-auditor"`) {
		t.Fatalf("match did not return db-migration-auditor: %s", matchOut)
	}
	queryOut := mustRunOK(t, "query", "db-migration-auditor", "--collection", "lock_rules", "--root", root, "--json")
	if !strings.Contains(queryOut, "ACCESS EXCLUSIVE") {
		t.Fatalf("query lock_rules missing rule: %s", queryOut)
	}

	// 3. Start session, advance nodes, run trusted script, verify, and finish.
	sessionID := startAndAdvanceAuditorSession(t, root)
	verifyAuditorScriptAndFinish(t, root, sessionID)
}

func verifyAuditorScriptAndFinish(t *testing.T, root, sessionID string) {
	t.Helper()
	if code, _, _ := run(t, "script", "db-migration-auditor", "parse_ddl.sh", "--session", sessionID, "--root", root, "--json"); code != 5 {
		t.Fatalf("untrusted script exit=%d, want 5", code)
	}
	mustRunOK(t, "trust", "db-migration-auditor", "parse_ddl.sh", "--root", root, "--json")
	scriptOut := mustRunOK(t, "script", "db-migration-auditor", "parse_ddl.sh", "--session", sessionID, "--root", root, "--json")
	if !strings.Contains(scriptOut, "parsed-ddl-ok") {
		t.Fatalf("trusted script stdout=%s", scriptOut)
	}

	artifact := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(artifact, []byte(`{"status":"safe","findings":1}`), 0o644); err != nil {
		t.Fatalf("write report.json: %v", err)
	}
	verifyOut := mustRunOK(t, "verify", "--session", sessionID, "--artifact", artifact, "--root", root, "--json")
	if !strings.Contains(verifyOut, `"passed": true`) || !strings.Contains(verifyOut, `"status": "ready_to_finish"`) {
		t.Fatalf("verify stdout=%s", verifyOut)
	}
	finishOut := mustRunOK(t, "finish", "--session", sessionID, "--root", root, "--json")
	if !strings.Contains(finishOut, `"status": "finished"`) || !strings.Contains(finishOut, `"cleanup_state": "done"`) {
		t.Fatalf("finish stdout=%s", finishOut)
	}
}

func setupDBMigrationAuditorDraft(t *testing.T, root string) {
	t.Helper()
	if code, _, stderr := run(t, "create", "db-migration-auditor", "--kind", "hybrid", "--description", "Audit postgres SQL migrations for lock contention", "--mode", "read_only", "--max-steps", "5", "--root", root, "--json"); code != 0 {
		t.Fatalf("create exit=%d stderr=%s", code, stderr)
	}
	skillDir := registry.SkillDirPath(root, "db-migration-auditor")
	scriptSrc := filepath.Join(t.TempDir(), "parse_ddl.sh")
	if err := os.WriteFile(scriptSrc, []byte("#!/bin/sh\necho parsed-ddl-ok\n"), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	for _, args := range [][]string{
		{"node", "add", "db-migration-auditor", "--id", "inspect", "--kind", "step", "--title", "Inspect DDL", "--instructions", "Check DDL statements against lock_rules", "--root", root, "--json"},
		{"node", "add", "db-migration-auditor", "--id", "report", "--kind", "step", "--title", "Emit Report", "--instructions", "Write report.json matching output schema", "--root", root, "--json"},
		{"edge", "add", "db-migration-auditor", "--from", "inspect", "--to", "report", "--kind", "next", "--root", root, "--json"},
		{"resource", "add", "db-migration-auditor", "--id", "parser", "--name", "parse_ddl.sh", "--kind", "script", "--path", scriptSrc, "--read-only", "--root", root, "--json"},
		{"resource", "bind", "db-migration-auditor", "parser", "inspect", "--kind", "uses_script", "--root", root, "--json"},
		{"collection", "add", "db-migration-auditor", "--name", "lock_rules", "--record", `{"id":"r1","data":{"statement":"ALTER TABLE","lock":"ACCESS EXCLUSIVE"}}`, "--root", root, "--json"},
	} {
		if code, _, stderr := run(t, args...); code != 0 {
			t.Fatalf("setup %v exit=%d stderr=%s", args[:2], code, stderr)
		}
	}
	schema := model.JSONSchema{
		"type":     "object",
		"required": []any{"status", "findings"},
	}
	if _, err := store.UpdateDraft(skillDir, func(d *model.Draft) error {
		d.EntryNode = "inspect"
		d.Skill.EntryNode = "inspect"
		d.Skill.OutputSchema = &schema
		d.Skill.CleanupPolicy = []model.CleanupAction{{Type: model.CleanupRemoveSessionScratch}}
		return nil
	}); err != nil {
		t.Fatalf("update draft schema/cleanup: %v", err)
	}
}

func startAndAdvanceAuditorSession(t *testing.T, root string) string {
	t.Helper()
	code, stdout, stderr := run(t, "start", "db-migration-auditor", "--root", root, "--json")
	if code != 0 {
		t.Fatalf("start exit=%d stderr=%s", code, stderr)
	}
	env := decodeEnvelopeMap(t, stdout)
	sessionID := env["session_id"].(string)

	code, stdout, stderr = run(t, "next", "db-migration-auditor", "--session", sessionID, "--from", "inspect", "--result", `{"findings":1}`, "--root", root, "--json")
	if code != 0 || !strings.Contains(stdout, `"id": "report"`) {
		t.Fatalf("next inspect->report exit=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "next", "db-migration-auditor", "--session", sessionID, "--from", "report", "--result", `{"done":true}`, "--root", root, "--json")
	if code != 0 || !strings.Contains(stdout, `"status": "ready_to_finish"`) || !strings.Contains(stdout, `"terminal": true`) {
		t.Fatalf("next report terminal exit=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	return sessionID
}

func publishMinimalKnowledgeSkill(t *testing.T, root, name, desc string) {
	t.Helper()
	for _, args := range [][]string{
		{"create", name, "--kind", "knowledge", "--description", desc, "--root", root, "--json"},
		{"node", "add", name, "--id", "n1", "--kind", "knowledge", "--title", "Overview", "--instructions", desc, "--root", root, "--json"},
		{"commit", name, "--base", "0", "--version", "1.0.0", "--root", root, "--json"},
	} {
		if code, _, stderr := run(t, args...); code != 0 {
			t.Fatalf("publish %s (%v) exit=%d stderr=%s", name, args[:2], code, stderr)
		}
	}
}

func TestP2IngestValidationAndFormatVersion(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "missing_version",
			yaml: "skill:\n  name: bad-v0\n  kind: knowledge\n  mode: read_only\nnodes:\n  - id: n1\n    kind: knowledge\n    title: T\n    instructions: I\n",
		},
		{
			name: "unsupported_version",
			yaml: "version: 99\nskill:\n  name: bad-v99\n  kind: knowledge\n  mode: read_only\nnodes:\n  - id: n1\n    kind: knowledge\n    title: T\n    instructions: I\n",
		},
		{
			name: "invalid_workflow_zero_max_steps",
			yaml: "version: 1\nentry_node: s1\nskill:\n  name: bad-wf\n  kind: workflow\n  mode: read_only\n  max_steps: 0\n  entry_node: s1\nnodes:\n  - id: s1\n    kind: step\n    title: S1\n    instructions: Do work\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "skill.yaml")
			if err := os.WriteFile(p, []byte(tc.yaml), 0o644); err != nil {
				t.Fatalf("write yaml: %v", err)
			}
			if code, _, stderr := run(t, "ingest", tc.name, p, "--format", "skill-yaml", "--root", root, "--json"); code != 6 {
				t.Fatalf("ingest %s exit=%d, want 6 (stderr=%s)", tc.name, code, stderr)
			}
			if _, err := os.Stat(store.DraftPath(registry.SkillDirPath(root, tc.name))); !os.IsNotExist(err) {
				t.Fatalf("failed ingest %s should not leave draft.json behind", tc.name)
			}
		})
	}

	// Agent-skill ingest must also run ValidateDraft (workflow with max_steps=0 fails).
	badAgent := t.TempDir()
	if err := os.WriteFile(filepath.Join(badAgent, "SKILL.md"), []byte("---\nkind: workflow\nmax_steps: 0\n---\nBody\n"), 0o644); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
	if code, _, stderr := run(t, "ingest", "bad-agent", badAgent, "--format", "agent-skill", "--root", root, "--json"); code != 6 {
		t.Fatalf("invalid agent-skill exit=%d, want 6 (stderr=%s)", code, stderr)
	}
}

func TestP2IngestAgentSkillRejectsEscapingSymlink(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("top-secret"), 0o644); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	srcDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcDir, "SKILL.md"), []byte("---\ndescription: symlink test\n---\nBody\n"), 0o644); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
	refsDir := filepath.Join(srcDir, "references")
	if err := os.MkdirAll(refsDir, 0o755); err != nil {
		t.Fatalf("mkdir references: %v", err)
	}
	if err := testutil.Symlink(t, outside, filepath.Join(refsDir, "leak.md")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if code, _, stderr := run(t, "ingest", "sym-skill", srcDir, "--format", "agent-skill", "--root", root, "--json"); code != 5 {
		t.Fatalf("escaping symlink ingest exit=%d, want 5 (stderr=%s)", code, stderr)
	}
	if _, err := os.Stat(store.DraftPath(registry.SkillDirPath(root, "sym-skill"))); !os.IsNotExist(err) {
		t.Fatal("rejected symlink ingest should not write draft.json")
	}
}

func TestP2IngestYAMLPreservesSameBasenameResources(t *testing.T) {
	root := t.TempDir()
	srcDir := t.TempDir()
	writeFileInDir(t, srcDir, "a/guide.md", "alpha guide content")
	writeFileInDir(t, srcDir, "b/guide.md", "beta guide content")

	yamlDoc := `version: 1
skill:
  name: dual-guides
  kind: knowledge
  mode: read_only
  description: Two guides with same basename
nodes:
  - id: n1
    kind: knowledge
    title: Guides
    instructions: Read both guides
    references: [guide-a, guide-b]
resources:
  - id: guide-a
    name: a/guide.md
    kind: reference
    source_path: a/guide.md
  - id: guide-b
    name: b/guide.md
    kind: reference
    source_path: b/guide.md
`
	yamlPath := filepath.Join(srcDir, "skill.yaml")
	if err := os.WriteFile(yamlPath, []byte(yamlDoc), 0o644); err != nil {
		t.Fatalf("write skill.yaml: %v", err)
	}
	mustRunOK(t, "ingest", "dual-guides", yamlPath, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "commit", "dual-guides", "--base", "0", "--version", "1.0.0", "--root", root, "--json")

	outA := mustRunOK(t, "resource", "get", "dual-guides", "guide-a", "--mode", "content", "--root", root, "--json")
	outB := mustRunOK(t, "resource", "get", "dual-guides", "guide-b", "--mode", "content", "--root", root, "--json")
	if !strings.Contains(outA, "alpha guide content") || !strings.Contains(outB, "beta guide content") {
		t.Fatalf("resource collision detected:\nA=%s\nB=%s", outA, outB)
	}
}

func writeFileInDir(t *testing.T, dir, rel, body string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func TestP2IngestAgentSkillReferenceAliasAndAllowedTools(t *testing.T) {
	root := t.TempDir()
	srcDir := t.TempDir()
	skillMD := "---\nname: Review Skill\ndescription: Code review guide\nallowed-tools:\n  - Read\n  - Grep\n  - Bash\n---\n\n# Review\nFollow checklist.\n"
	writeFileInDir(t, srcDir, "SKILL.md", skillMD)
	writeFileInDir(t, srcDir, "reference/go.md", "# Go Guide\nAlways wrap errors with %w.\n")

	stdout := mustRunOK(t, "ingest", "review-alias", srcDir, "--format", "agent-skill", "--root", root, "--json")
	data := decodeEnvelopeMap(t, stdout)["data"].(map[string]any)
	if data["resources"].(float64) != 1 {
		t.Fatalf("expected 1 resource from reference/ dir, got %v", data["resources"])
	}
	mustRunOK(t, "commit", "review-alias", "--base", "0", "--version", "1.0.0", "--root", root, "--json")

	showOut := mustRunOK(t, "show", "review-alias", "--root", root, "--json")
	if !strings.Contains(showOut, `"Read"`) || !strings.Contains(showOut, `"Bash"`) {
		t.Fatalf("allowed-tools not preserved in required_tools: %s", showOut)
	}
	resOut := mustRunOK(t, "resource", "get", "review-alias", "ref-go-md", "--mode", "content", "--root", root, "--json")
	if !strings.Contains(resOut, "Always wrap errors") {
		t.Fatalf("reference/go.md content missing: %s", resOut)
	}
}
