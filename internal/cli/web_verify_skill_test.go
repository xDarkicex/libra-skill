package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWebVerifyPackagePublishesAndQueriesCatalogs(t *testing.T) {
	root := t.TempDir()
	manifest := filepath.Join("..", "..", "skills", "web-verify", "skill.yaml")
	mustRunOK(t, "ingest", "web-verify", manifest, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "validate", "web-verify", "--root", root, "--json")
	mustRunOK(t, "commit", "web-verify", "--base", "0", "--version", "1.0.0", "--root", root, "--json")

	profiles := mustRunJSONData(t, "query", "web-verify", "--root", root, "--collection", "profiles", "--json")
	if profiles["count"] != float64(5) {
		t.Fatalf("profile count = %v, want five profiles", profiles["count"])
	}
	defects := mustRunJSONData(t, "query", "web-verify", "--root", root, "--collection", "defects", "--where", `{"code":"DEAD_SCROLL"}`, "--json")
	if defects["count"] != float64(1) {
		t.Fatalf("DEAD_SCROLL query count = %v, want one", defects["count"])
	}

	started := mustRunJSONEnvelope(t, "start", "web-verify", "--root", root, "--json")
	sid := mustStringField(t, started, "session_id")
	data := started["data"].(map[string]any)
	if node := data["node"].(map[string]any)["id"]; node != "scope_and_preflight" {
		t.Fatalf("entry node = %v, want scope_and_preflight", node)
	}
	assertGitReadmeNode(t, webVerifyNext(t, root, sid, "scope_and_preflight", map[string]any{
		"target": "fixture", "profile": "general", "out_dir": t.TempDir(), "fix_authorized": false, "chrome_available": true,
	}), "sweep_1")
	sweep := map[string]any{
		"ok": true, "profile": "general", "mechanical_pass": true,
		"report_path": filepath.Join(t.TempDir(), "report.json"), "contact_sheets": []string{"sheet.png"},
		"blocker_count": 0, "warning_count": 0, "defect_codes": []string{},
	}
	assertGitReadmeNode(t, webVerifyNext(t, root, sid, "sweep_1", sweep), "review_1")
	assertGitReadmeNode(t, webVerifyNext(t, root, sid, "review_1", map[string]any{
		"decision": "clean", "mechanical_pass": true, "visual_issues": []string{}, "fix_plan": []string{},
	}), "report")
	verdict := map[string]any{
		"verdict": "pass", "profile": "general", "target": "fixture", "rounds_run": 1,
		"latest_report_path": sweep["report_path"], "contact_sheets": []string{"sheet.png"},
		"mechanical_pass": true, "visual_findings_resolved": []string{}, "open_defects": []string{}, "not_checked": []string{},
	}
	terminal := webVerifyNext(t, root, sid, "report", verdict)
	if terminal["status"] != "ready_to_finish" {
		t.Fatalf("workflow status = %v, want ready_to_finish", terminal["status"])
	}
	artifact := filepath.Join(t.TempDir(), "verdict.json")
	encoded, err := json.Marshal(verdict)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(artifact, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	mustRunOK(t, "verify", "--session", sid, "--artifact", artifact, "--root", root, "--json")
	mustRunOK(t, "finish", "--session", sid, "--root", root, "--json")
}

func webVerifyNext(t *testing.T, root, sid, from string, result any) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	return mustRunJSONData(t, "next", "web-verify", "--root", root, "--session", sid, "--from", from, "--result", string(encoded), "--json")
}

func TestWebVerifyRemediationDAG(t *testing.T) {
	root := t.TempDir()
	manifest := filepath.Join("..", "..", "skills", "web-verify", "skill.yaml")
	mustRunOK(t, "ingest", "web-verify", manifest, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "validate", "web-verify", "--root", root, "--json")
	mustRunOK(t, "commit", "web-verify", "--base", "0", "--version", "1.0.0", "--root", root, "--json")
	started := mustRunJSONEnvelope(t, "start", "web-verify", "--root", root, "--json")
	sid := mustStringField(t, started, "session_id")
	webVerifyNext(t, root, sid, "scope_and_preflight", map[string]any{
		"target": "fixture", "profile": "general", "out_dir": t.TempDir(), "fix_authorized": true, "chrome_available": true,
	})
	sweep := map[string]any{
		"ok": true, "profile": "general", "mechanical_pass": false,
		"report_path": filepath.Join(t.TempDir(), "round-1-report.json"), "contact_sheets": []string{"round-1-sheet.png"},
		"blocker_count": 1, "warning_count": 0, "defect_codes": []string{"OVERFLOW_X"},
	}
	webVerifyNext(t, root, sid, "sweep_1", sweep)
	assertGitReadmeNode(t, webVerifyNext(t, root, sid, "review_1", map[string]any{
		"decision": "fix_needed", "mechanical_pass": false, "visual_issues": []string{"horizontal overflow"}, "fix_plan": []string{"constrain overflowing section"},
	}), "fix_round_1")
	assertGitReadmeNode(t, webVerifyNext(t, root, sid, "fix_round_1", map[string]any{
		"changes": []string{"constrained section width"}, "addressed_issues": []string{"horizontal overflow"},
	}), "sweep_2")
	sweep["mechanical_pass"] = true
	sweep["blocker_count"] = 0
	sweep["defect_codes"] = []string{}
	sweep["report_path"] = filepath.Join(t.TempDir(), "round-2-report.json")
	sweep["contact_sheets"] = []string{"round-2-sheet.png"}
	webVerifyNext(t, root, sid, "sweep_2", sweep)
	assertGitReadmeNode(t, webVerifyNext(t, root, sid, "review_2", map[string]any{
		"decision": "clean", "mechanical_pass": true, "visual_issues": []string{}, "fix_plan": []string{},
	}), "report")
	verdict := map[string]any{
		"verdict": "pass", "profile": "general", "target": "fixture", "rounds_run": 2,
		"latest_report_path": sweep["report_path"], "contact_sheets": []string{"round-2-sheet.png"},
		"mechanical_pass": true, "visual_findings_resolved": []string{"horizontal overflow"}, "open_defects": []string{}, "not_checked": []string{},
	}
	webVerifyNext(t, root, sid, "report", verdict)
	artifact := filepath.Join(t.TempDir(), "verdict.json")
	encoded, err := json.Marshal(verdict)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(artifact, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	mustRunOK(t, "verify", "--session", sid, "--artifact", artifact, "--root", root, "--json")
	mustRunOK(t, "finish", "--session", sid, "--root", root, "--json")
}

func TestWebVerifyRejectsFalsePassVerdict(t *testing.T) {
	root := t.TempDir()
	manifest := filepath.Join("..", "..", "skills", "web-verify", "skill.yaml")
	mustRunOK(t, "ingest", "web-verify", manifest, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "validate", "web-verify", "--root", root, "--json")
	mustRunOK(t, "commit", "web-verify", "--base", "0", "--version", "1.1.0", "--root", root, "--json")
	started := mustRunJSONEnvelope(t, "start", "web-verify", "--root", root, "--json")
	sid := mustStringField(t, started, "session_id")
	webVerifyNext(t, root, sid, "scope_and_preflight", map[string]any{
		"target": "fixture", "profile": "scroll", "out_dir": t.TempDir(), "fix_authorized": false, "chrome_available": true,
	})
	sweep := map[string]any{
		"ok": true, "profile": "scroll", "mechanical_pass": false,
		"report_path": filepath.Join(t.TempDir(), "report.json"), "contact_sheets": []string{"sheet.png"},
		"blocker_count": 1, "warning_count": 0, "defect_codes": []string{"DEAD_SCROLL"},
	}
	webVerifyNext(t, root, sid, "sweep_1", sweep)
	webVerifyNext(t, root, sid, "review_1", map[string]any{
		"decision": "clean", "mechanical_pass": false, "visual_issues": []string{}, "fix_plan": []string{},
	})
	badVerdict := map[string]any{
		"verdict": "pass", "profile": "scroll", "target": "fixture", "rounds_run": 1,
		"latest_report_path": sweep["report_path"], "contact_sheets": []string{"sheet.png"},
		"mechanical_pass": false, "visual_findings_resolved": []string{}, "open_defects": []string{"DEAD_SCROLL"}, "not_checked": []string{},
	}
	webVerifyNext(t, root, sid, "report", badVerdict)
	artifact := filepath.Join(t.TempDir(), "bad-verdict.json")
	encoded, err := json.Marshal(badVerdict)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(artifact, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	badVerify := mustRunJSONData(t, "verify", "--session", sid, "--artifact", artifact, "--root", root, "--json")
	badRec := badVerify["record"].(map[string]any)
	if badRec["passed"] != false || len(badRec["errors"].([]any)) == 0 {
		t.Fatalf("expected x-session-checks to fail verify for false pass, got %v", badRec)
	}
	if code, _, _ := run(t, "finish", "--session", sid, "--root", root, "--json"); code != 4 {
		t.Fatalf("expected finish to reject unverified session with exit 4, got %d", code)
	}
}
