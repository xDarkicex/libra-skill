package cli

import (
	"testing"
)

func TestLifecycleCreateCommitShowAndTag(t *testing.T) {
	root := t.TempDir()

	createData := mustRunJSONData(t, "create", "pg-guide", "--root", root, "--kind", "knowledge", "--description", "Postgres guide", "--json")
	if createData["draft_rev"] != float64(1) {
		t.Fatalf("draft_rev = %v, want 1", createData["draft_rev"])
	}
	mustRunJSONData(t, "update", "pg-guide", "--root", root, "--description", "Postgres lock guide", "--json")
	mustRunJSONData(t, "validate", "pg-guide", "--root", root, "--json")

	commitData := mustRunJSONData(t, "commit", "pg-guide", "--root", root, "--base", "0", "--version", "1.0.0", "--message", "initial", "--json")
	if commitData["publication"].(map[string]any)["revision"] != float64(1) {
		t.Fatalf("revision = %v, want 1", commitData["publication"])
	}
	showData := mustRunJSONData(t, "show", "pg-guide", "--root", root, "--json")
	if showData["description"] != "Postgres lock guide" {
		t.Fatalf("show description = %v", showData["description"])
	}
	if code, _, _ := run(t, "tag", "pg-guide", "1.0.0", "--root", root, "--json"); code != 4 {
		t.Fatalf("duplicate tag exit code = %d, want 4", code)
	}
	mustRunJSONData(t, "tag", "pg-guide", "1.0.1", "--root", root, "--json")
}

func TestLifecycleRollbackHistoryCloneGCAndDelete(t *testing.T) {
	root := t.TempDir()

	mustRunJSONData(t, "create", "pg-guide", "--root", root, "--kind", "knowledge", "--description", "v1 desc", "--json")
	mustRunJSONData(t, "commit", "pg-guide", "--root", root, "--base", "0", "--version", "1.0.0", "--json")
	mustRunJSONData(t, "update", "pg-guide", "--root", root, "--description", "v2 desc", "--json")
	mustRunJSONData(t, "commit", "pg-guide", "--root", root, "--base", "1", "--json")

	rbData := mustRunJSONData(t, "rollback", "pg-guide", "1.0.0", "--root", root, "--json")
	if rbData["skill"].(map[string]any)["description"] != "v1 desc" {
		t.Fatalf("rollback description = %v, want v1 desc", rbData["skill"])
	}
	histData := mustRunJSONData(t, "history", "pg-guide", "--root", root, "--json")
	if len(histData["publications"].([]any)) != 3 {
		t.Fatalf("history count = %d, want 3", len(histData["publications"].([]any)))
	}

	mustRunJSONData(t, "clone", "pg-guide", "pg-guide-copy", "--root", root, "--json")
	mustRunJSONData(t, "gc", "--root", root, "--json")
	mustRunJSONData(t, "delete", "pg-guide", "--root", root, "--force", "--json")
	if code, _, _ := run(t, "show", "pg-guide", "--root", root, "--json"); code != 3 {
		t.Fatalf("show after delete exit code = %d, want 3", code)
	}
}
