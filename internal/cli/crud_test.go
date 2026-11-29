package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/registry"
	"github.com/xDarkicex/libra-skill/internal/store"
)

func TestNodeEdgeAndDepCRUDNonUpsertAndGraph(t *testing.T) {
	root := t.TempDir()
	mustRunJSONData(t, "create", "auditor", "--root", root, "--kind", "hybrid", "--description", "Auditor", "--max-steps", "10", "--json")

	// Node CRUD + duplicate conflict (4).
	mustRunJSONData(t, "node", "add", "auditor", "--root", root, "--id", "n1", "--kind", "step", "--title", "Scan", "--instructions", "Scan SQL", "--json")
	if code, _, _ := run(t, "node", "add", "auditor", "--root", root, "--id", "n1", "--json"); code != 4 {
		t.Fatalf("duplicate node add exit code = %d, want 4", code)
	}
	mustRunJSONData(t, "node", "add", "auditor", "--root", root, "--id", "n2", "--kind", "step", "--title", "Report", "--json")
	mustRunJSONData(t, "node", "add", "auditor", "--root", root, "--id", "k1", "--kind", "knowledge", "--title", "Locks", "--json")
	mustRunJSONData(t, "node", "update", "auditor", "n1", "--root", root, "--title", "Scan v2", "--json")
	if mustRunJSONData(t, "node", "get", "auditor", "n1", "--root", root, "--json")["title"] != "Scan v2" {
		t.Fatal("node update did not persist")
	}

	// Edge CRUD (control-flow + knowledge projections) + duplicate conflict (4).
	mustRunJSONData(t, "edge", "add", "auditor", "--root", root, "--from", "n1", "--to", "n2", "--kind", "next", "--json")
	if code, _, _ := run(t, "edge", "add", "auditor", "--root", root, "--from", "n1", "--to", "n2", "--kind", "next", "--json"); code != 4 {
		t.Fatalf("duplicate edge add exit code = %d, want 4", code)
	}
	mustRunJSONData(t, "edge", "add", "auditor", "--root", root, "--from", "n1", "--to", "k1", "--kind", "reference", "--json")

	// Dep CRUD + duplicate conflict (4).
	mustRunJSONData(t, "dep", "add", "auditor", "--root", root, "--target", "pg-locks", "--kind", "optional", "--constraint", "^1.0.0", "--json")
	if code, _, _ := run(t, "dep", "add", "auditor", "--root", root, "--target", "pg-locks", "--json"); code != 4 {
		t.Fatalf("duplicate dep add exit code = %d, want 4", code)
	}
	mustRunJSONData(t, "dep", "remove", "auditor", "pg-locks", "--root", root, "--json")

	// Publish and inspect two-projection graph.
	mustRunJSONData(t, "commit", "auditor", "--root", root, "--base", "0", "--version", "1.0.0", "--json")
	g := mustRunJSONData(t, "graph", "auditor", "--root", root, "--json")
	if len(g["control_flow_edges"].([]any)) != 1 || len(g["knowledge_edges"].([]any)) != 1 {
		t.Fatalf("unexpected graph projections: %v", g)
	}

	// Remove node & verify notfound (3).
	mustRunJSONData(t, "node", "remove", "auditor", "k1", "--root", root, "--json")
	if code, _, _ := run(t, "node", "get", "auditor", "k1", "--root", root, "--json"); code != 3 {
		t.Fatalf("get removed node exit code = %d, want 3", code)
	}
}

func TestResourceAndCollectionCRUDAndHydrationBounds(t *testing.T) {
	root := t.TempDir()
	mustRunJSONData(t, "create", "kb", "--root", root, "--kind", "knowledge", "--description", "KB", "--json")
	mustRunJSONData(t, "node", "add", "kb", "--root", root, "--id", "k1", "--kind", "knowledge", "--json")

	// Resource add, bind, section/bounded get, update, unbind, remove.
	srcFile := filepath.Join(t.TempDir(), "locks.md")
	_ = os.WriteFile(srcFile, []byte("# Overview\nIntro.\n\n## DDL\nDROP TABLE acquires ACCESS EXCLUSIVE.\n"), 0o644)

	mustRunJSONData(t, "resource", "add", "kb", "--root", root, "--id", "locks", "--name", "locks.md", "--kind", "reference", "--path", srcFile, "--indexed", "--json")
	if code, _, _ := run(t, "resource", "add", "kb", "--root", root, "--id", "locks", "--name", "locks.md", "--json"); code != 4 {
		t.Fatalf("duplicate resource add exit code = %d, want 4", code)
	}
	mustRunJSONData(t, "resource", "bind", "kb", "locks", "k1", "--root", root, "--json")

	secData := mustRunJSONData(t, "resource", "get", "kb", "locks", "--root", root, "--section", "DDL", "--max-bytes", "24", "--json")
	if !strings.Contains(secData["content"].(string), "## DDL") || secData["truncated"] != true {
		t.Fatalf("bounded section get = %v", secData)
	}
	mustRunJSONData(t, "resource", "unbind", "kb", "locks", "k1", "--root", root, "--json")
	mustRunJSONData(t, "resource", "remove", "kb", "locks", "--root", root, "--json")

	// Collection add, get, update, remove.
	mustRunJSONData(t, "collection", "add", "kb", "--root", root, "--name", "lock_rules",
		"--schema", `{"operation":{"type":"string","indexed":true}}`,
		"--record", `{"id":"r1","operation":"DROP TABLE"}`, "--json")
	if code, _, _ := run(t, "collection", "add", "kb", "--root", root, "--name", "lock_rules", "--json"); code != 4 {
		t.Fatalf("duplicate collection add exit code = %d, want 4", code)
	}
	colData := mustRunJSONData(t, "collection", "update", "kb", "lock_rules", "--root", root,
		"--record", `{"id":"r2","operation":"ALTER TABLE"}`, "--json")
	if len(colData["records"].([]any)) != 2 {
		t.Fatalf("collection records = %v, want 2", colData["records"])
	}
	mustRunJSONData(t, "collection", "remove", "kb", "lock_rules", "--root", root, "--json")
	if code, _, _ := run(t, "collection", "get", "kb", "lock_rules", "--root", root, "--json"); code != 3 {
		t.Fatalf("get removed collection exit code = %d, want 3", code)
	}
}

func TestResourceGetRejectsCorruptPublishedObject(t *testing.T) {
	root := t.TempDir()
	name := "corrupt-resource"
	mustRunJSONData(t, "create", name, "--root", root, "--kind", "knowledge", "--description", "Corrupt resource", "--json")

	content := []byte("# Guide\nTrusted reference text.\n")
	source := filepath.Join(t.TempDir(), "guide.md")
	if err := os.WriteFile(source, content, 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}
	mustRunJSONData(t, "resource", "add", name, "--root", root, "--id", "guide", "--name", "guide.md", "--kind", "reference", "--path", source, "--json")
	mustRunJSONData(t, "commit", name, "--root", root, "--base", "0", "--version", "1.0.0", "--json")

	sum := sha256.Sum256(content)
	hash := hex.EncodeToString(sum[:])
	objectPath, err := store.ObjectPath(registry.SkillDirPath(root, name), hash)
	if err != nil {
		t.Fatalf("ObjectPath: %v", err)
	}
	if err := os.WriteFile(objectPath, []byte("corrupted published content"), 0o600); err != nil {
		t.Fatalf("corrupt published object: %v", err)
	}

	code, _, stderr := run(t, "resource", "get", name, "guide", "--root", root, "--mode", "content", "--json")
	if code != 6 {
		t.Fatalf("corrupt resource get exit code = %d, want 6 (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stderr, "integrity") {
		t.Fatalf("corrupt resource get error = %q, want integrity failure", stderr)
	}
}

func TestDuplicateResourceAddDoesNotOverwriteStagedFileAndUnbindByNameWorks(t *testing.T) {
	root := t.TempDir()
	mustRunJSONData(t, "create", "kb2", "--root", root, "--kind", "knowledge", "--description", "KB2", "--json")
	mustRunJSONData(t, "node", "add", "kb2", "--root", root, "--id", "k1", "--kind", "knowledge", "--json")

	src1 := filepath.Join(t.TempDir(), "v1.md")
	src2 := filepath.Join(t.TempDir(), "v2.md")
	_ = os.WriteFile(src1, []byte("original-content"), 0o644)
	_ = os.WriteFile(src2, []byte("attacker-overwrite"), 0o644)

	mustRunJSONData(t, "resource", "add", "kb2", "--root", root, "--id", "doc", "--name", "guide.md", "--path", src1, "--json")
	if code, _, _ := run(t, "resource", "add", "kb2", "--root", root, "--id", "doc", "--name", "guide.md", "--path", src2, "--json"); code != 4 {
		t.Fatalf("duplicate add exit code = %d, want 4", code)
	}
	got := mustRunJSONData(t, "resource", "get", "kb2", "doc", "--root", root, "--mode", "content", "--json")
	if got["content"] != "original-content" {
		t.Fatalf("failed duplicate add overwrote staged file: got %q", got["content"])
	}

	// Bind by ID, unbind by resource Name ("guide.md"), then verify second unbind returns 3 (notfound).
	mustRunJSONData(t, "resource", "bind", "kb2", "doc", "k1", "--root", root, "--json")
	mustRunJSONData(t, "resource", "unbind", "kb2", "guide.md", "k1", "--root", root, "--json")
	if code, _, _ := run(t, "resource", "unbind", "kb2", "guide.md", "k1", "--root", root, "--json"); code != 3 {
		t.Fatalf("second unbind exit code = %d, want 3", code)
	}
}

func TestCRUDRejectsUnsafeResourceAndCollectionNames(t *testing.T) {
	root := t.TempDir()
	mustRunOK(t, "create", "safe-names", "--kind", "knowledge", "--description", "Name validation", "--root", root, "--json")

	srcFile := filepath.Join(t.TempDir(), "x.txt")
	if err := os.WriteFile(srcFile, []byte("hello"), 0o644); err != nil {
		t.Fatalf("write src: %v", err)
	}
	for _, badRes := range []string{"..", ".", "a/b.sh", `a\b.sh`} {
		if code, _, _ := run(t, "resource", "add", "safe-names", "--id", "r1", "--name", badRes, "--kind", "script", "--path", srcFile, "--root", root, "--json"); code != 2 {
			t.Fatalf("resource add --name %q exit=%d, want 2", badRes, code)
		}
	}
	for _, badCol := range []string{"Tasks", "p; delete from skills", "bad name"} {
		if code, _, _ := run(t, "collection", "add", "safe-names", "--name", badCol, "--root", root, "--json"); code != 2 {
			t.Fatalf("collection add --name %q exit=%d, want 2", badCol, code)
		}
	}
}

func TestResourceGetMissingSectionReturnsNotFoundExit3(t *testing.T) {
	root := t.TempDir()
	mustRunJSONData(t, "create", "sec-kb", "--root", root, "--kind", "knowledge", "--description", "Section test", "--json")
	src := filepath.Join(t.TempDir(), "guide.md")
	if err := os.WriteFile(src, []byte("# Intro\nHello.\n"), 0o644); err != nil {
		t.Fatalf("write guide: %v", err)
	}
	mustRunJSONData(t, "resource", "add", "sec-kb", "--root", root, "--id", "guide", "--name", "guide.md", "--path", src, "--json")

	code, _, stderr := run(t, "resource", "get", "sec-kb", "guide", "--root", root, "--mode", "section", "--section", "NoSuchSection", "--json")
	if code != 3 {
		t.Fatalf("missing section exit code = %d, want 3 (stderr: %s)", code, stderr)
	}
	errEnv := envelope(t, stderr)
	errObj := errEnv["error"].(map[string]any)
	if errObj["kind"] != "notfound" {
		t.Fatalf("error.kind = %v, want notfound", errObj["kind"])
	}
}

func TestCollectionRepeatableRecordFlags(t *testing.T) {
	root := t.TempDir()
	mustRunJSONData(t, "create", "multi-rec", "--root", root, "--kind", "knowledge", "--description", "Multi record test", "--json")

	added := mustRunJSONData(t, "collection", "add", "multi-rec", "--root", root,
		"--name", "rules",
		"--record", `{"id":"r1","note":"a, b, c"}`,
		"--record", `{"id":"r2","note":"x, y"}`,
		"--json")
	if len(added["records"].([]any)) != 2 {
		t.Fatalf("collection add records = %v, want 2", added["records"])
	}

	updated := mustRunJSONData(t, "collection", "update", "multi-rec", "rules", "--root", root,
		"--record", `{"id":"r3","note":"d"}`,
		"--record", `{"id":"r4","note":"e"}`,
		"--json")
	if len(updated["records"].([]any)) != 4 {
		t.Fatalf("collection update records = %v, want 4", updated["records"])
	}

	if code, _, _ := run(t, "collection", "update", "multi-rec", "rules", "--root", root,
		"--record", `{"id":"r5"}`,
		"--record", `{bad-json`,
		"--json"); code != 2 {
		t.Fatalf("invalid second --record exit code = %d, want 2", code)
	}
}
