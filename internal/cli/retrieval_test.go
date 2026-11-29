package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/store"
)

func TestQuerySearchContextAndVerifyIntegrityCLI(t *testing.T) {
	root := t.TempDir()
	mustRunJSONData(t, "create", "pg-kb", "--root", root, "--kind", "knowledge", "--description", "Postgres KB", "--json")
	mustRunJSONData(t, "node", "add", "pg-kb", "--root", root, "--id", "k1", "--kind", "knowledge",
		"--title", "Locking", "--instructions", "Check advisory lock contention before DDL.", "--json")

	refSrc := filepath.Join(t.TempDir(), "locks.md")
	_ = os.WriteFile(refSrc, []byte("# DDL Rules\nDROP TABLE acquires ACCESS EXCLUSIVE lock.\n"), 0o644)
	mustRunJSONData(t, "resource", "add", "pg-kb", "--root", root, "--id", "locks", "--name", "locks.md",
		"--kind", "reference", "--path", refSrc, "--indexed", "--json")
	mustRunJSONData(t, "collection", "add", "pg-kb", "--root", root, "--name", "lock_rules",
		"--schema", `{"operation":{"type":"string","indexed":true},"risk":{"type":"string","indexed":true}}`,
		"--record", `{"id":"r1","operation":"DROP TABLE","risk":"critical"}`, "--json")
	pub := mustRunJSONData(t, "commit", "pg-kb", "--root", root, "--base", "0", "--version", "1.0.0", "--json")

	// Structured query + read-only SQL query + refused SQL (exit 5).
	qStruct := mustRunJSONData(t, "query", "pg-kb", "--root", root, "--collection", "lock_rules", "--where", `{"risk":"critical"}`, "--json")
	if qStruct["count"] != float64(1) {
		t.Fatalf("structured query = %v", qStruct)
	}
	qSQL := mustRunJSONData(t, "query", "pg-kb", "--root", root, "--sql", "SELECT operation FROM lock_rules WHERE risk = 'critical'", "--json")
	if qSQL["count"] != float64(1) {
		t.Fatalf("sql query = %v", qSQL)
	}
	if code, _, _ := run(t, "query", "pg-kb", "--root", root, "--sql", "SELECT * FROM publications", "--json"); code != 5 {
		t.Fatalf("system collection SQL exit code = %d, want 5", code)
	}

	// Search + bounded context projection.
	sData := mustRunJSONData(t, "search", "ACCESS EXCLUSIVE", "--root", root, "--skill", "pg-kb", "--json")
	if sData["count"].(float64) < 1 {
		t.Fatalf("search hits = %v, want >= 1", sData)
	}
	ctxData := mustRunJSONData(t, "context", "--root", root, "--skill", "pg-kb", "--query", "advisory lock", "--max-bytes", "2048", "--json")
	if len(ctxData["hits"].([]any)) < 1 {
		t.Fatalf("context query hits = %v, want >= 1", ctxData)
	}

	// verify-integrity passes, then fails (exit 6) when an immutable object is tampered.
	viOK := mustRunJSONData(t, "verify-integrity", "--root", root, "--json")
	if viOK["ok"] != true || viOK["objects_checked"] != float64(1) {
		t.Fatalf("verify-integrity ok = %v", viOK)
	}
	manifest := pub["publication"].(map[string]any)["resource_manifest"].(map[string]any)
	objHash := manifest["locks"].(string)
	objPath, _ := store.ObjectPath(registry.SkillDirPath(root, "pg-kb"), objHash)
	_ = os.WriteFile(objPath, []byte("tampered!"), 0o644)
	if code, _, _ := run(t, "verify-integrity", "--root", root, "--json"); code != 6 {
		t.Fatalf("tampered verify-integrity exit code = %d, want 6", code)
	}
}

func TestContextInfersSkillFromSession(t *testing.T) {
	root := t.TempDir()
	setupPublishedCLIWorkflow(t, root, "wf-ctx")

	startEnv := mustRunJSONEnvelope(t, "start", "wf-ctx", "--root", root, "--json")
	sessID := mustStringField(t, startEnv, "session_id")

	ctxData := mustRunJSONData(t, "context", "--root", root, "--session", sessID, "--json")
	if ctxData["skill"] != "wf-ctx" {
		t.Fatalf("context skill = %v, want wf-ctx", ctxData["skill"])
	}
	if code, _, _ := run(t, "context", "--root", root, "--json"); code != 2 {
		t.Fatalf("context without --skill or --session exit code = %d, want 2", code)
	}
}
