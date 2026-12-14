package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func publishLibraVDBSkill(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	source := filepath.Join("..", "..", "skills", "libravdb", "skill.yaml")
	mustRunOK(t, "ingest", "libravdb", source, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "validate", "libravdb", "--root", root, "--json")
	mustRunOK(t, "commit", "libravdb", "--base", "0", "--version", "1.0.0", "--root", root, "--json")
	return root
}

func marshalLibraVDBJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func advanceLibraVDB(t *testing.T, root, sid, from string, result any, want string) {
	t.Helper()
	env := decodeEnvelopeMap(t, mustRunOK(t, "next", "libravdb", "--session", sid,
		"--from", from, "--result", marshalLibraVDBJSON(t, result), "--root", root, "--json"))
	data := env["data"].(map[string]any)
	if want == "" {
		if data["terminal"] != true || data["status"] != "ready_to_finish" {
			t.Fatalf("unexpected terminal result: %v", data)
		}
		return
	}
	if data["node"].(map[string]any)["id"] != want {
		t.Fatalf("from %s: want %s, got %v", from, want, data["node"])
	}
}

func TestLibraVDBSkillKnowledgeQueries(t *testing.T) {
	root := publishLibraVDBSkill(t)

	matchEnv := decodeEnvelopeMap(t, mustRunOK(t, "match",
		"--intent", "libraVDB 4-modality sql with vector graph temporal and pgwire multiple connections",
		"--root", root, "--json"))
	candidates := matchEnv["data"].(map[string]any)["candidates"].([]any)
	if len(candidates) == 0 || candidates[0].(map[string]any)["name"] != "libravdb" {
		t.Fatalf("expected libravdb top match, got %v", candidates)
	}

	rulesEnv := decodeEnvelopeMap(t, mustRunOK(t, "query", "libravdb",
		"--sql", "SELECT id, category FROM libravdb_rules WHERE category IN ('multi_conn','pgwire')",
		"--root", root, "--json"))
	if rulesEnv["data"].(map[string]any)["count"].(float64) < 6 {
		t.Fatalf("expected at least 6 multi_conn/pgwire rules, got %v", rulesEnv["data"])
	}

	recipeEnv := decodeEnvelopeMap(t, mustRunOK(t, "query", "libravdb",
		"--sql", "SELECT id, title FROM libravdb_recipes WHERE category IN ('multimodal','cypher','sql_advanced')",
		"--root", root, "--json"))
	if recipeEnv["data"].(map[string]any)["count"].(float64) < 8 {
		t.Fatalf("expected multimodal, cypher, and sql_advanced recipes, got %v", recipeEnv["data"])
	}

	graphEnv := decodeEnvelopeMap(t, mustRunOK(t, "query", "libravdb",
		"--sql", "SELECT tgt.id FROM nodes src JOIN MATCH (src)-[:branch]->(tgt) WHERE src.id = 'route_mode'",
		"--root", root, "--json"))
	if graphEnv["data"].(map[string]any)["count"].(float64) != 4 {
		t.Fatalf("expected 4 branch targets from route_mode, got %v", graphEnv["data"])
	}
}

func TestLibraVDBSkillSearchAndSections(t *testing.T) {
	root := publishLibraVDBSkill(t)

	for _, term := range []string{"SCRAM channel binding", "shortestPath", "jsonb_array_elements_text"} {
		searchEnv := decodeEnvelopeMap(t, mustRunOK(t, "search", term,
			"--skill", "libravdb", "--root", root, "--json"))
		if searchEnv["data"].(map[string]any)["count"].(float64) < 1 {
			t.Fatalf("expected FTS hit for %q, got %v", term, searchEnv["data"])
		}
	}

	secEnv := decodeEnvelopeMap(t, mustRunOK(t, "resource", "get", "libravdb", "unified-sql-and-multimodal",
		"--mode", "section",
		"--section", "Single-Query 4-Modality Composition (Vector + Graph + Relational + Temporal)",
		"--max-bytes", "1024", "--root", root, "--json"))
	content := secEnv["data"].(map[string]any)["content"].(string)
	if !strings.Contains(content, "VECTOR_DISTANCE") || !strings.Contains(content, "JOIN MATCH") {
		t.Fatalf("section missing 4-modality example: %q", content)
	}

	cypherSecEnv := decodeEnvelopeMap(t, mustRunOK(t, "resource", "get", "libravdb", "cypher-and-graph-queries",
		"--mode", "section",
		"--section", "Multi-Stage `WITH` Pipelines (Graph + Vector + Aggregation)",
		"--max-bytes", "1200", "--root", root, "--json"))
	cypherContent := cypherSecEnv["data"].(map[string]any)["content"].(string)
	if !strings.Contains(cypherContent, "array_cosine_similarity") {
		t.Fatalf("cypher section missing array_cosine_similarity pipeline: %q", cypherContent)
	}
}

func TestLibraVDBSkillWorkflowModes(t *testing.T) {
	root := publishLibraVDBSkill(t)
	modes := []string{"embedded_go", "unified_query", "pgwire_server", "advanced_ops"}

	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			startEnv := decodeEnvelopeMap(t, mustRunOK(t, "start", "libravdb", "--root", root, "--json"))
			data := startEnv["data"].(map[string]any)
			if data["node"].(map[string]any)["id"] != "inspect_workspace" {
				t.Fatalf("unexpected entry node: %v", data["node"])
			}
			sid := data["session"].(map[string]any)["session_id"].(string)

			advanceLibraVDB(t, root, sid, "inspect_workspace", map[string]any{"inspected": true}, "route_mode")
			advanceLibraVDB(t, root, sid, "route_mode", map[string]any{"mode": mode}, mode)
			advanceLibraVDB(t, root, sid, mode, map[string]any{"implemented": true}, "verify_integration")
			advanceLibraVDB(t, root, sid, "verify_integration", map[string]any{"passed": true}, "deliver")

			report := map[string]any{
				"mode":                 mode,
				"target_dir":           "/tmp/example",
				"integration_surfaces": []string{mode},
				"files_changed":        []string{"store.go"},
				"vet_passed":           true,
				"tests_passed":         true,
				"pitfalls_checked":     []string{"no_db_exec"},
				"not_checked":          []string{},
			}
			advanceLibraVDB(t, root, sid, "deliver", report, "")

			if code, _, _ := run(t, "finish", "--session", sid, "--root", root, "--json"); code != 4 {
				t.Fatalf("finish before verify exit=%d, want 4", code)
			}
			reportPath := filepath.Join(t.TempDir(), "report.json")
			if err := os.WriteFile(reportPath, []byte(marshalLibraVDBJSON(t, report)), 0o600); err != nil {
				t.Fatal(err)
			}
			mustRunOK(t, "verify", "--session", sid, "--artifact", reportPath, "--root", root, "--json")
			mustRunOK(t, "finish", "--session", sid, "--root", root, "--json")
		})
	}
}

func TestLibraVDBSkillRejectsInvalidRouteMode(t *testing.T) {
	root := publishLibraVDBSkill(t)
	startEnv := decodeEnvelopeMap(t, mustRunOK(t, "start", "libravdb", "--root", root, "--json"))
	sid := startEnv["data"].(map[string]any)["session"].(map[string]any)["session_id"].(string)

	advanceLibraVDB(t, root, sid, "inspect_workspace", map[string]any{"inspected": true}, "route_mode")
	code, _, stderr := run(t, "next", "libravdb", "--session", sid, "--from", "route_mode",
		"--result", `{"mode":"unknown_mode"}`, "--root", root, "--json")
	if code != 6 {
		t.Fatalf("invalid route mode exit=%d, want 6: %s", code, stderr)
	}
	// Cursor remains intact and accepts a valid mode.
	advanceLibraVDB(t, root, sid, "route_mode", map[string]any{"mode": "pgwire_server"}, "pgwire_server")
}

func TestLibraVDBSkillHelperScripts(t *testing.T) {
	root := publishLibraVDBSkill(t)
	mustRunOK(t, "trust", "libravdb", "inspect_libravdb_app.sh", "--root", root, "--json")
	mustRunOK(t, "trust", "libravdb", "verify_libravdb.sh", "--root", root, "--json")

	sampleDir := t.TempDir()
	sampleCode := `package demo
import "github.com/xDarkicex/libravdb/libravdb"
func bad(db *libravdb.Database) {
	_, _ = db.QueryWithParams(nil, "SELECT $id FROM docs", libravdb.QueryParams{"$id": "1"})
}
`
	if err := os.WriteFile(filepath.Join(sampleDir, "bad.go"), []byte(sampleCode), 0o600); err != nil {
		t.Fatal(err)
	}

	inspectEnv := decodeEnvelopeMap(t, mustRunOK(t, "script", "libravdb", "inspect_libravdb_app.sh",
		"--root", root, "--json", "--", sampleDir))
	inspectOut := inspectEnv["data"].(map[string]any)["stdout"].(string)
	if !strings.Contains(inspectOut, `"go_file_count": 1`) {
		t.Fatalf("unexpected inspect output: %s", inspectOut)
	}

	verifyEnv := decodeEnvelopeMap(t, mustRunOK(t, "script", "libravdb", "verify_libravdb.sh",
		"--root", root, "--json", "--", sampleDir))
	verifyOut := verifyEnv["data"].(map[string]any)["stdout"].(string)
	if !strings.Contains(verifyOut, "keys must omit the prefix") {
		t.Fatalf("expected QueryParams prefix pitfall warning, got: %s", verifyOut)
	}
}
