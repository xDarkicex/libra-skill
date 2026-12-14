package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func buildParityForTest(t *testing.T) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "paritycheck")
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Dir = filepath.Join("..", "..", "skills", "formal-logic-audit", "tools", "paritycheck")
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOTOOLCHAIN=local")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build parity helper: %v: %s", err, out)
	}
	t.Setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
}
func parityFixture() map[string]any {
	return map[string]any{"game": map[string]any{"semantics": "max_even", "start": "observe", "vertices": []any{map[string]any{"id": "observe", "owner": 0, "priority": 0, "successors": []string{"observe"}}}}}
}
func parityScriptResult(t *testing.T, root, sid, name string, payload any) map[string]any {
	t.Helper()
	mustRunOK(t, "trust", "formal-logic-audit", name, "--root", root, "--json")
	env := decodeEnvelopeMap(t, mustRunOK(t, "script", "formal-logic-audit", name, "--root", root, "--session", sid, "--json", "--", recallJSON(t, payload)))
	data := env["data"].(map[string]any)
	var out map[string]any
	if err := json.Unmarshal([]byte(data["stdout"].(string)), &out); err != nil {
		t.Fatal(err)
	}
	return out
}
func TestParityWorkflowScriptsAndPlannerRoute(t *testing.T) {
	buildParityForTest(t)
	root := publishMnemePlannerSkills(t)
	parent := startMnemePlanner(t, root)
	advanceMnemePlanner(t, root, parent, "orient", mnemeOrient("strategy"), "model-strategy")
	env := decodeEnvelopeMap(t, mustRunOK(t, "start", "formal-logic-audit", "--parent-session", parent, "--root", root, "--json"))
	child := env["data"].(map[string]any)["session"].(map[string]any)["session_id"].(string)
	payload := parityFixture()
	solved, checked := advanceRealParity(t, root, child, payload)
	advanceParentPolicy(t, root, parent, payload, solved, checked)
}
func advanceRealParity(t *testing.T, root, child string, payload map[string]any) (map[string]any, map[string]any) {
	t.Helper()
	advanceLogicAudit(t, root, child, "intake", logicAuditIntake("parity"), "model-parity")
	advanceLogicAudit(t, root, child, "model-parity", map[string]any{"parity_payload": payload, "model_audit": map[string]any{"objective": "safety only"}}, "solve-parity")
	solved := parityScriptResult(t, root, child, "solve_parity_game.sh", payload)
	advanceLogicAudit(t, root, child, "solve-parity", map[string]any{"parity_strategy_result": solved}, "verify-parity")
	checked := parityScriptResult(t, root, child, "check_parity_strategy.sh", map[string]any{"game": payload["game"], "certificate": solved["certificate"]})
	if solved["status"] != "solved" || checked["status"] != "valid" {
		t.Fatal(solved, checked)
	}
	advanceLogicAudit(t, root, child, "verify-parity", map[string]any{"parity_strategy_check": checked}, "synthesize-report")
	report := logicAuditReport("parity")
	report["parity_strategy_result"], report["parity_strategy_check"] = solved, checked
	finishLogicAudit(t, root, child, report)
	return solved, checked
}
func advanceParentPolicy(t *testing.T, root, sid string, payload, solved, checked map[string]any) {
	t.Helper()
	advanceMnemePlanner(t, root, sid, "model-strategy", map[string]any{"parity_payload": payload, "model_audit": map[string]any{}, "task_coverage": map[string]any{"observe": "T-0001"}}, "solve-strategy")
	advanceMnemePlanner(t, root, sid, "solve-strategy", map[string]any{"strategy_result": solved}, "verify-strategy")
	advanceMnemePlanner(t, root, sid, "verify-strategy", map[string]any{"strategy_check": checked}, "recommend")
	rep := mnemeReport("strategy")
	rep["strategy_result"], rep["strategy_check"] = solved, checked
	rep["model_audit"].(map[string]any)["planning_horizon"] = "strategy"
	rep["forced_tasks"], rep["dead_tasks"] = []string{}, []string{}
	advanceMnemePlanner(t, root, sid, "recommend", rep, "")
	path := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(path, []byte(recallJSON(t, rep)), 0o600); err != nil {
		t.Fatal(err)
	}
	mustRunOK(t, "verify", "--session", sid, "--artifact", path, "--root", root, "--json")
	mustRunOK(t, "finish", "--session", sid, "--root", root, "--json")
}
func TestPlannerUnknownPolicyHasNoFalseFeasibility(t *testing.T) {
	root := publishMnemePlannerSkills(t)
	sid := startMnemePlanner(t, root)
	advanceMnemePlanner(t, root, sid, "orient", mnemeOrient("strategy"), "model-strategy")
	advanceMnemePlanner(t, root, sid, "model-strategy", map[string]any{"parity_payload": parityFixture(), "model_audit": map[string]any{}, "task_coverage": map[string]any{}}, "solve-strategy")
	unknown := map[string]any{"status": "unknown", "verified": false}
	advanceMnemePlanner(t, root, sid, "solve-strategy", map[string]any{"strategy_result": unknown}, "verify-strategy")
	advanceMnemePlanner(t, root, sid, "verify-strategy", map[string]any{"strategy_check": map[string]any{"status": "skipped"}}, "recommend")
	rep := mnemeReport("strategy")
	rep["feasible"] = nil
	rep["model_audit"].(map[string]any)["planning_horizon"] = "strategy"
	rep["forced_tasks"], rep["dead_tasks"] = []string{}, []string{}
	rep["summary"] = "Unknown; no task advice"
	rep["strategy_check"] = map[string]any{"status": "skipped"}
	rep["recommended_mneme_commands"] = []string{}
	rep["recommended_tasks"] = []any{}
	rep["strategy_result"] = unknown
	advanceMnemePlanner(t, root, sid, "recommend", rep, "")
	path := filepath.Join(t.TempDir(), "unknown.json")
	if err := os.WriteFile(path, []byte(recallJSON(t, rep)), 0o600); err != nil {
		t.Fatal(err)
	}
	mustRunOK(t, "verify", "--session", sid, "--artifact", path, "--root", root, "--json")
	mustRunOK(t, "finish", "--session", sid, "--root", root, "--json")
}
