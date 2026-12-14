package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func publishLogicAuditSkill(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	source := filepath.Join("..", "..", "skills", "formal-logic-audit", "skill.yaml")
	mustRunOK(t, "ingest", "formal-logic-audit", source, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "validate", "formal-logic-audit", "--root", root, "--json")
	mustRunOK(t, "commit", "formal-logic-audit", "--base", "0", "--version", "1.0.0", "--root", root, "--json")
	return root
}

func startLogicAudit(t *testing.T, root string) string {
	t.Helper()
	env := decodeEnvelopeMap(t, mustRunOK(t, "start", "formal-logic-audit", "--root", root, "--json"))
	data := env["data"].(map[string]any)
	if data["node"].(map[string]any)["id"] != "intake" {
		t.Fatalf("unexpected entry node: %v", data["node"])
	}
	return data["session"].(map[string]any)["session_id"].(string)
}

func advanceLogicAudit(t *testing.T, root, sid, from string, result any, want string) {
	t.Helper()
	env := decodeEnvelopeMap(t, mustRunOK(t, "next", "formal-logic-audit", "--session", sid,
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

func logicAuditIntake(mode string) map[string]any {
	return map[string]any{
		"mode":                mode,
		"scope_summary":       "fixture " + mode,
		"me_identity":         "alice",
		"opponent_identities": []string{"bob"},
		"other_identities":    []string{},
		"target_function":     "authorize",
	}
}

func logicAuditParsed(mode string, modal bool) map[string]any {
	return map[string]any{
		"mode":             mode,
		"speakers":         []any{map[string]any{"name": "alice", "role": "ME"}},
		"ontologies":       []any{},
		"arguments":        []any{},
		"has_modal_claims": modal,
	}
}

func logicAuditFormalized(mode, route string) map[string]any {
	return map[string]any{
		"mode":             mode,
		"route":            route,
		"atoms":            []any{map[string]any{"symbol": "P1", "meaning": "premise 1"}},
		"consistency_sets": []any{},
		"validity_checks":  []any{},
		"modal_checks":     []any{},
	}
}

func logicAuditReport(mode string) map[string]any {
	return map[string]any{
		"mode":                   mode,
		"summary":                "Fixture audit completed.",
		"overall_logical_status": "valid_with_caveats",
		"atoms":                  []any{},
		"ontologies":             []any{},
		"formal_checks":          []any{},
		"logical_errors":         []any{},
		"fallacies":              []any{},
		"rhetorical_styles":      []any{},
		"suggested_rewrites":     []any{},
		"suggested_rebuttals":    []any{},
		"control_flow_failures":  []any{},
		"plan_selections":        []any{},
	}
}

func finishLogicAudit(t *testing.T, root, sid string, report map[string]any) {
	t.Helper()
	advanceLogicAudit(t, root, sid, "synthesize-report", report, "")
	path := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(path, []byte(recallJSON(t, report)), 0o600); err != nil {
		t.Fatal(err)
	}
	mustRunOK(t, "verify", "--session", sid, "--artifact", path, "--root", root, "--json")
	mustRunOK(t, "finish", "--session", sid, "--root", root, "--json")
}

func TestLogicAuditDebateAndDraftWorkflows(t *testing.T) {
	root := publishLogicAuditSkill(t)
	cases := []struct {
		name  string
		mode  string
		route string
	}{
		{"debate-classical-and-modal", "debate", "modal"},
		{"debate-classical-only", "debate", "rhetoric"},
		{"draft-classical-only", "draft", "rhetoric"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sid := startLogicAudit(t, root)
			parseNode := "parse-" + tc.mode
			advanceLogicAudit(t, root, sid, "intake", logicAuditIntake(tc.mode), parseNode)
			advanceLogicAudit(t, root, sid, parseNode, logicAuditParsed(tc.mode, tc.route == "modal"), "formalize")
			advanceLogicAudit(t, root, sid, "formalize", logicAuditFormalized(tc.mode, tc.route), "check-classical")
			classicalRes := map[string]any{"route": tc.route, "consistency_results": []any{}, "validity_results": []any{}}
			if tc.route == "modal" {
				advanceLogicAudit(t, root, sid, "check-classical", classicalRes, "check-modal")
				advanceLogicAudit(t, root, sid, "check-modal", map[string]any{"modal_results": []any{}}, "analyze-rhetoric")
			} else {
				advanceLogicAudit(t, root, sid, "check-classical", classicalRes, "analyze-rhetoric")
			}
			rhetoricRes := map[string]any{
				"fallacies": []any{}, "rhetorical_styles": []any{},
				"draft_rewrites": []any{}, "draft_rebuttals": []any{},
			}
			advanceLogicAudit(t, root, sid, "analyze-rhetoric", rhetoricRes, "synthesize-report")
			finishLogicAudit(t, root, sid, logicAuditReport(tc.mode))
		})
	}
}

func TestLogicAuditControlFlowWorkflow(t *testing.T) {
	root := publishLogicAuditSkill(t)
	sid := startLogicAudit(t, root)
	advanceLogicAudit(t, root, sid, "intake", logicAuditIntake("controlflow"), "parse-controlflow")
	parsedCF := map[string]any{
		"function_name":      "authorize",
		"extraction_mode":    "manual",
		"omitted_constructs": []string{"Manual translation does not model side effects."},
		"atoms":              []any{map[string]any{"symbol": "is_admin", "meaning": "user is admin"}},
		"controlflow_payload": map[string]any{
			"function_name": "authorize",
			"branches":      []any{map[string]any{"id": "b1", "condition": "is_admin"}},
		},
	}
	// Extractor-backed mode without provenance digests must fail schema validation.
	missingProv := map[string]any{
		"function_name":       "authorize",
		"extraction_mode":     "pure_bool",
		"atoms":               parsedCF["atoms"],
		"controlflow_payload": parsedCF["controlflow_payload"],
	}
	if code, _, stderr := run(t, "next", "formal-logic-audit", "--session", sid,
		"--from", "parse-controlflow", "--result", recallJSON(t, missingProv), "--root", root, "--json"); code != 6 {
		t.Fatalf("pure_bool without provenance exit=%d, want 6: %s", code, stderr)
	}
	advanceLogicAudit(t, root, sid, "parse-controlflow", parsedCF, "check-controlflow")
	checkedCF := map[string]any{
		"function_name":      "authorize",
		"logical":            false,
		"issues":             []any{map[string]any{"kind": "non_exhaustive", "message": "missing else"}},
		"suggested_rewrites": []any{},
	}
	advanceLogicAudit(t, root, sid, "check-controlflow", checkedCF, "synthesize-report")
	report := logicAuditReport("controlflow")
	report["overall_logical_status"] = "flawed"
	report["omitted_constructs"] = parsedCF["omitted_constructs"]
	finishLogicAudit(t, root, sid, report)
}

func TestLogicAuditPlanWorkflow(t *testing.T) {
	root := publishLogicAuditSkill(t)
	sid := startLogicAudit(t, root)
	advanceLogicAudit(t, root, sid, "intake", logicAuditIntake("plan"), "parse-plan")
	parsedPlan := map[string]any{
		"atoms": []any{map[string]any{"symbol": "task_auth", "meaning": "fix auth race"}},
		"plan_payload": map[string]any{
			"candidates":   []any{map[string]any{"id": "task_auth", "spec_id": "spec_v2", "weight": 10}},
			"min_selected": 1,
			"max_selected": 1,
		},
	}
	advanceLogicAudit(t, root, sid, "parse-plan", parsedPlan, "check-plan")
	checkedPlan := map[string]any{
		"feasible":              true,
		"selected_candidates":   []any{map[string]any{"id": "task_auth", "spec_id": "spec_v2", "weight": 10}},
		"rejected_candidates":   []any{},
		"satisfied_goals":       []string{},
		"violated_goals":        []string{},
		"achieved_weight":       10,
		"total_possible_weight": 10,
	}
	advanceLogicAudit(t, root, sid, "check-plan", checkedPlan, "synthesize-report")
	report := logicAuditReport("plan")
	report["plan_selections"] = []any{
		map[string]any{"id": "task_auth", "spec_id": "spec_v2", "weight": 10, "rationale": "Highest feasible weight"},
	}
	finishLogicAudit(t, root, sid, report)
}

func TestLogicAuditCollectionsAndInvalidSchema(t *testing.T) {
	root := publishLogicAuditSkill(t)
	env := decodeEnvelopeMap(t, mustRunOK(t, "query", "formal-logic-audit",
		"--sql", "SELECT name, category FROM fallacies WHERE category = 'formal'", "--root", root, "--json"))
	rows := env["data"].(map[string]any)["rows"].([]any)
	if len(rows) < 2 {
		t.Fatalf("expected formal fallacy rows, got %v", rows)
	}
	sid := startLogicAudit(t, root)
	bad := logicAuditIntake("invalid_mode")
	code, _, stderr := run(t, "next", "formal-logic-audit", "--session", sid,
		"--from", "intake", "--result", recallJSON(t, bad), "--root", root, "--json")
	if code != 6 {
		t.Fatalf("invalid intake mode exit=%d, want 6: %s", code, stderr)
	}
}

func TestLogicAuditArchitectureWorkflow(t *testing.T) {
	root := publishLogicAuditSkill(t)
	sid := startLogicAudit(t, root)
	advanceLogicAudit(t, root, sid, "intake", logicAuditIntake("architecture"), "parse-architecture")
	parsedArch := map[string]any{
		"assumptions":        []string{"Imports is closed over listed packages"},
		"limitations":        []string{"Manual extraction; dynamic dispatch excluded"},
		"fol_checks":         []any{map[string]any{"target": "db_mut", "payload": map[string]any{}}},
		"taxonomy_checks":    []any{},
		"topology_checks":    []any{},
		"equivalence_checks": []any{},
	}
	advanceLogicAudit(t, root, sid, "parse-architecture", parsedArch, "check-architecture")
	checkedArch := map[string]any{
		"fol_results":         []any{map[string]any{"result": "entailed", "evidence_status": "solver_established"}},
		"taxonomy_results":    []any{},
		"topology_results":    []any{},
		"equivalence_results": []any{},
		"repair_notes":        []string{},
	}
	advanceLogicAudit(t, root, sid, "check-architecture", checkedArch, "synthesize-report")
	report := logicAuditReport("architecture")
	report["formal_checks"] = []any{
		map[string]any{
			"script":          "check_fol.sh",
			"target":          "db_mut",
			"passed":          false,
			"summary":         "Routing fixture has no recorded solver run",
			"evidence_status": "solver_established",
			"model_digest":    "sha256:fixture",
		},
	}
	report["assumptions"] = []string{"Imports is closed over listed packages"}
	report["limitations"] = []string{"Manual extraction; dynamic dispatch excluded"}
	report["architecture_findings"] = []any{map[string]any{"kind": "fol_entailment", "target": "db_mut"}}
	finishLogicAudit(t, root, sid, report)
}

func TestLogicAuditVerifyBlocksFalseSoundOnIndeterminate(t *testing.T) {
	root := publishLogicAuditSkill(t)
	sid := startLogicAudit(t, root)
	advanceLogicAudit(t, root, sid, "intake", logicAuditIntake("architecture"), "parse-architecture")
	parsedArch := map[string]any{
		"assumptions": []string{"BDD node budget capped"}, "limitations": []string{"bounded"},
		"fol_checks": []any{}, "taxonomy_checks": []any{}, "topology_checks": []any{},
		"equivalence_checks": []any{map[string]any{"target": "eq_budget", "payload": map[string]any{}}},
	}
	advanceLogicAudit(t, root, sid, "parse-architecture", parsedArch, "check-architecture")
	checkedArch := map[string]any{
		"fol_results": []any{}, "taxonomy_results": []any{}, "topology_results": []any{},
		"equivalence_results": []any{map[string]any{"ok": false, "status": "indeterminate"}},
		"repair_notes":        []string{},
	}
	advanceLogicAudit(t, root, sid, "check-architecture", checkedArch, "synthesize-report")

	// 1. Submitting a false "sound" report with empty formal_checks is rejected
	// immediately at synthesize-report (exit 6).
	falseSound := logicAuditReport("architecture")
	falseSound["overall_logical_status"] = "sound"
	falseSound["formal_checks"] = []any{}
	if code, _, _ := run(t, "next", "formal-logic-audit", "--session", sid,
		"--from", "synthesize-report", "--result", recallJSON(t, falseSound), "--root", root, "--json"); code != 6 {
		t.Fatalf("expected synthesize-report exit 6 on sound with empty formal_checks, got %d", code)
	}

	// 2. Even if an agent fabricates a passing formal_checks entry to advance
	// synthesize-report, verify reconciles against recorded indeterminate session
	// evidence, fails verification, and blocks finish.
	falseSoundWithCheck := logicAuditReport("architecture")
	falseSoundWithCheck["overall_logical_status"] = "sound"
	falseSoundWithCheck["formal_checks"] = []any{map[string]any{
		"script": "check_equivalence.sh", "target": "eq_budget", "passed": true, "summary": "Unsupported passing claim",
	}}
	advanceLogicAudit(t, root, sid, "synthesize-report", falseSoundWithCheck, "")
	assertVerifyFailsAndBlocksFinish(t, root, sid, falseSound)
	assertVerifyFailsAndBlocksFinish(t, root, sid, falseSoundWithCheck)
}

func assertVerifyFailsAndBlocksFinish(t *testing.T, root, sid string, report map[string]any) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(path, []byte(recallJSON(t, report)), 0o600); err != nil {
		t.Fatal(err)
	}
	env := decodeEnvelopeMap(t, mustRunOK(t, "verify", "--session", sid, "--artifact", path, "--root", root, "--json"))
	rec := env["data"].(map[string]any)["record"].(map[string]any)
	if rec["passed"] != false {
		t.Fatalf("expected verify to reject false sound verdict, got %+v", rec)
	}
	if code, _, _ := run(t, "finish", "--session", sid, "--root", root, "--json"); code != 4 {
		t.Fatalf("expected finish conflict exit 4 after failed verify, got %d", code)
	}
}
