package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func publishMnemePlannerSkills(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	logicSrc := filepath.Join("..", "..", "skills", "formal-logic-audit", "skill.yaml")
	mustRunOK(t, "ingest", "formal-logic-audit", logicSrc, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "commit", "formal-logic-audit", "--base", "0", "--version", "1.2.0", "--root", root, "--json")

	mnemeSrc := filepath.Join("..", "..", "skills", "mneme-planner-logic", "skill.yaml")
	mustRunOK(t, "ingest", "mneme-planner-logic", mnemeSrc, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "validate", "mneme-planner-logic", "--root", root, "--json")
	mustRunOK(t, "commit", "mneme-planner-logic", "--base", "0", "--version", "1.0.0", "--root", root, "--json")
	return root
}

func startMnemePlanner(t *testing.T, root string) string {
	t.Helper()
	env := decodeEnvelopeMap(t, mustRunOK(t, "start", "mneme-planner-logic", "--root", root, "--json"))
	data := env["data"].(map[string]any)
	if data["node"].(map[string]any)["id"] != "orient" {
		t.Fatalf("unexpected entry node: %v", data["node"])
	}
	return data["session"].(map[string]any)["session_id"].(string)
}

func advanceMnemePlanner(t *testing.T, root, sid, from string, result any, want string) {
	t.Helper()
	env := decodeEnvelopeMap(t, mustRunOK(t, "next", "mneme-planner-logic", "--session", sid,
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

func mnemeOrient(mode string) map[string]any {
	return map[string]any{
		"mode":            mode,
		"scope_summary":   "fixture " + mode,
		"active_specs":    []string{"S-0001"},
		"candidate_tasks": []string{"T-0001", "T-0002"},
	}
}

func mnemeReport(mode string) map[string]any {
	return map[string]any{
		"model_audit": map[string]any{
			"planning_horizon": map[string]string{"select": "wave", "validate_spec": "spec_consistency", "verify_decomposition": "decomposition"}[mode], "objective": "fixture goal", "variable_roles": map[string]any{"T_0001": "choice"},
			"assumptions": []string{}, "weight_rationale": "fixture weights", "payload_artifacts": []string{}, "limitations": []string{},
		},
		"mode":                       mode,
		"summary":                    "Fixture planner recommendation.",
		"feasible":                   true,
		"recommended_tasks":          []any{map[string]any{"task_id": "T-0001", "spec_id": "S-0001", "rationale": "Forced optimal"}},
		"recommended_specs":          []string{"S-0001"},
		"forced_tasks":               []string{"T-0001"},
		"dead_tasks":                 []string{},
		"robustness_summary":         "Robust across all uncertainty states.",
		"conflicts":                  []string{},
		"recommended_mneme_commands": []string{"mneme next --spec S-0001"},
	}
}

func finishMnemePlanner(t *testing.T, root, sid, mode string) {
	t.Helper()
	rep := mnemeReport(mode)
	advanceMnemePlanner(t, root, sid, "recommend", rep, "")
	path := filepath.Join(t.TempDir(), "recommend.json")
	if err := os.WriteFile(path, []byte(recallJSON(t, rep)), 0o600); err != nil {
		t.Fatal(err)
	}
	mustRunOK(t, "verify", "--session", sid, "--artifact", path, "--root", root, "--json")
	mustRunOK(t, "finish", "--session", sid, "--root", root, "--json")
}

func TestMnemePlannerWorkflows(t *testing.T) {
	root := publishMnemePlannerSkills(t)

	t.Run("select", func(t *testing.T) {
		sid := startMnemePlanner(t, root)
		advanceMnemePlanner(t, root, sid, "orient", mnemeOrient("select"), "model-tasks")
		advanceMnemePlanner(t, root, sid, "model-tasks", map[string]any{
			"id_map": map[string]any{"T_0001": "T-0001"}, "maxsat_payload": map[string]any{}, "optionality_payload": map[string]any{},
		}, "run-maxsat")
		advanceMnemePlanner(t, root, sid, "run-maxsat", map[string]any{
			"feasible": true, "selected_candidates": []any{}, "achieved_weight": 10, "total_possible_weight": 10,
		}, "run-bdd")
		advanceMnemePlanner(t, root, sid, "run-bdd", map[string]any{"optionality_result": map[string]any{}}, "recommend")
		finishMnemePlanner(t, root, sid, "select")
	})

	t.Run("validate_spec", func(t *testing.T) {
		sid := startMnemePlanner(t, root)
		advanceMnemePlanner(t, root, sid, "orient", mnemeOrient("validate_spec"), "model-spec")
		advanceMnemePlanner(t, root, sid, "model-spec", map[string]any{"consistency_payload": map[string]any{}}, "check-spec-logic")
		advanceMnemePlanner(t, root, sid, "check-spec-logic", map[string]any{
			"consistent": true, "conflicting_ids": []string{}, "equivalence_results": []any{},
		}, "recommend")
		finishMnemePlanner(t, root, sid, "validate_spec")
	})

	t.Run("verify_decomposition", func(t *testing.T) {
		sid := startMnemePlanner(t, root)
		advanceMnemePlanner(t, root, sid, "orient", mnemeOrient("verify_decomposition"), "model-decomp")
		advanceMnemePlanner(t, root, sid, "model-decomp", map[string]any{"equivalence_payload": map[string]any{}}, "check-decomp-bdd")
		advanceMnemePlanner(t, root, sid, "check-decomp-bdd", map[string]any{"equivalence_result": map[string]any{}}, "recommend")
		finishMnemePlanner(t, root, sid, "verify_decomposition")
	})
}

func TestMnemePlannerRequiresFormalLogicAudit(t *testing.T) {
	root := t.TempDir()
	mnemeSrc := filepath.Join("..", "..", "skills", "mneme-planner-logic", "skill.yaml")
	mustRunOK(t, "ingest", "mneme-planner-logic", mnemeSrc, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "commit", "mneme-planner-logic", "--base", "0", "--version", "1.0.0", "--root", root, "--json")
	if code, _, _ := run(t, "start", "mneme-planner-logic", "--root", root, "--json"); code == 0 {
		t.Fatalf("expected start to fail when required dependency formal-logic-audit is missing")
	}
}

func TestMnemePlannerRejectsRecommendationWithoutModelAudit(t *testing.T) {
	root := publishMnemePlannerSkills(t)
	sid := startMnemePlanner(t, root)
	advanceMnemePlanner(t, root, sid, "orient", mnemeOrient("select"), "model-tasks")
	advanceMnemePlanner(t, root, sid, "model-tasks", map[string]any{"id_map": map[string]any{}, "maxsat_payload": map[string]any{}, "optionality_payload": map[string]any{}}, "run-maxsat")
	advanceMnemePlanner(t, root, sid, "run-maxsat", map[string]any{"feasible": true, "selected_candidates": []any{}, "achieved_weight": 0, "total_possible_weight": 0}, "run-bdd")
	advanceMnemePlanner(t, root, sid, "run-bdd", map[string]any{"optionality_result": map[string]any{}}, "recommend")
	report := mnemeReport("select")
	delete(report, "model_audit")
	code, _, _ := run(t, "next", "mneme-planner-logic", "--session", sid, "--from", "recommend", "--result", recallJSON(t, report), "--root", root, "--json")
	if code == 0 {
		t.Fatal("recommendation accepted without its model audit")
	}
	finishMnemePlanner(t, root, sid, "select")
}
