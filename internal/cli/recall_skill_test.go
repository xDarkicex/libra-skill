package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func publishRecallSkill(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	source := filepath.Join("..", "..", "skills", "libravdb-recall", "skill.yaml")
	mustRunOK(t, "ingest", "libravdb-recall", source, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "validate", "libravdb-recall", "--root", root, "--json")
	mustRunOK(t, "commit", "libravdb-recall", "--base", "0", "--version", "1.0.0", "--root", root, "--json")
	return root
}

func startRecallSkill(t *testing.T, root string) string {
	t.Helper()
	env := decodeEnvelopeMap(t, mustRunOK(t, "start", "libravdb-recall", "--root", root, "--json"))
	data := env["data"].(map[string]any)
	if data["node"].(map[string]any)["id"] != "cards" {
		t.Fatalf("unexpected entry: %v", data["node"])
	}
	if len(data["resources"].([]any)) != 1 {
		t.Fatalf("missing bound recall contract: %v", data["resources"])
	}
	return data["session"].(map[string]any)["session_id"].(string)
}

func recallLedger(route string) map[string]any {
	return map[string]any{
		"question": "Did contact resume?", "as_of": "2026-11-26", "roster_status": "read",
		"route": route, "stop_reason": "fixture", "calls": []any{}, "evidence": []any{},
		"claims": []any{}, "challenges": []any{}, "frontier": []any{}, "gaps": []any{},
	}
}

func recallJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func advanceRecall(t *testing.T, root, sid, from string, result any, want string) {
	t.Helper()
	env := decodeEnvelopeMap(t, mustRunOK(t, "next", "libravdb-recall", "--session", sid,
		"--from", from, "--result", recallJSON(t, result), "--root", root, "--json"))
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

func TestRecallSkillWorkflow(t *testing.T) {
	root := publishRecallSkill(t)
	cases := []struct {
		name   string
		nodes  []string
		routes []string
	}{
		{"full-depth", []string{"cards", "discover", "hop-1", "hop-2", "challenge", "review"}, []string{"continue", "continue", "continue", "challenge", "review"}},
		{"early-sufficient", []string{"cards", "discover", "challenge", "review"}, []string{"continue", "challenge", "review"}},
		{"card-challenge", []string{"cards", "challenge", "review"}, []string{"challenge", "review"}},
		{"roster-or-unavailable", []string{"cards", "review"}, []string{"review"}},
		{"recall-failure", []string{"cards", "discover", "review"}, []string{"continue", "review"}},
		{"stalled-hop", []string{"cards", "discover", "hop-1", "challenge", "review"}, []string{"continue", "continue", "challenge", "review"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sid := startRecallSkill(t, root)
			for i, route := range tc.routes {
				advanceRecall(t, root, sid, tc.nodes[i], recallLedger(route), tc.nodes[i+1])
			}
			artifact := map[string]any{
				"status": "insufficient", "answer": "The available evidence does not establish whether contact resumed.",
				"claims": []any{}, "conflicts": []any{}, "limitations": []string{"No supporting excerpts in this simulated run."},
			}
			advanceRecall(t, root, sid, "review", artifact, "answer")
			advanceRecall(t, root, sid, "answer", artifact, "")
			if code, _, _ := run(t, "finish", "--session", sid, "--root", root, "--json"); code != 4 {
				t.Fatalf("finish before verification exit=%d, want 4", code)
			}
			path := filepath.Join(t.TempDir(), "answer.json")
			if err := os.WriteFile(path, []byte(recallJSON(t, artifact)), 0o600); err != nil {
				t.Fatal(err)
			}
			mustRunOK(t, "verify", "--session", sid, "--artifact", path, "--root", root, "--json")
			mustRunOK(t, "finish", "--session", sid, "--root", root, "--json")
		})
	}
}

func TestRecallSkillRejectsInvalidResults(t *testing.T) {
	root := publishRecallSkill(t)
	cases := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"missing-challenges", func(v map[string]any) { delete(v, "challenges") }},
		{"invalid-route", func(v map[string]any) { v["route"] = "answer" }},
		{"invalid-evidence", func(v map[string]any) { v["evidence"] = []any{map[string]any{"id": "e1"}} }},
		{"invalid-challenge-outcome", func(v map[string]any) {
			v["challenges"] = []any{map[string]any{
				"claim_ids": []string{"c1"}, "query": "resumed contact", "outcome": "proved_absent", "evidence_ids": []any{},
			}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sid := startRecallSkill(t, root)
			value := recallLedger("continue")
			tc.mutate(value)
			code, _, stderr := run(t, "next", "libravdb-recall", "--session", sid, "--from", "cards",
				"--result", recallJSON(t, value), "--root", root, "--json")
			if code != 6 {
				t.Fatalf("invalid result exit=%d, want 6: %s", code, stderr)
			}
			// A valid retry from the same node proves rejection preserved the cursor.
			advanceRecall(t, root, sid, "cards", recallLedger("continue"), "discover")
		})
	}
}

func TestRecallSkillCarriesCounterevidenceThroughResume(t *testing.T) {
	root := publishRecallSkill(t)
	sid := startRecallSkill(t, root)
	advanceRecall(t, root, sid, "cards", recallLedger("challenge"), "challenge")
	ledger := recallLedger("review")
	ledger["calls"] = []any{map[string]any{
		"tool": "libravdb_memory_search", "purpose": "challenge",
		"query_or_ref": "resumed contact November", "outcome": "hits",
	}}
	ledger["evidence"] = []any{map[string]any{
		"id": "e1", "source_type": "memory", "source_ref": "tenant::record-1",
		"excerpt": "We resumed contact on November 20.", "event_time": "2026-11-20", "quality": "direct",
	}}
	ledger["claims"] = []any{map[string]any{
		"id": "c1", "text": "There was no contact in November.",
		"evidence_ids": []string{"e1"}, "state": "conflicting", "material": true,
	}}
	ledger["challenges"] = []any{map[string]any{
		"claim_ids": []string{"c1"}, "query": "resumed contact November",
		"outcome": "counterevidence", "evidence_ids": []string{"e1"},
	}}
	advanceRecall(t, root, sid, "challenge", ledger, "review")
	env := decodeEnvelopeMap(t, mustRunOK(t, "resume", sid, "--root", root, "--json"))
	results := env["data"].(map[string]any)["node_results"].(map[string]any)
	got := results["challenge"].(map[string]any)
	if recallJSON(t, got) != recallJSON(t, ledger) {
		t.Fatalf("resume lost counterevidence ledger: %v", got)
	}
}
