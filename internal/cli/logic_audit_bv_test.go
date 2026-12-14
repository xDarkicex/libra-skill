package cli

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/session"
)

const bitVectorScript = "check_bv.sh"

type bitVectorEvidenceCase struct {
	name, property, assumption, result, evidence string
	changeInput, changeDigest                    bool
	caveatedEntry                                string
}

func TestLogicAuditBitVectorEvidence(t *testing.T) {
	if _, err := exec.LookPath("z3"); err != nil {
		if _, err := exec.LookPath("/opt/homebrew/bin/z3"); err != nil {
			t.Skip("Z3 executable is unavailable")
		}
	}
	buildLogicCheckForTest(t)
	root := publishLogicAuditSkill(t)
	mustRunOK(t, "trust", "formal-logic-audit", bitVectorScript, "--root", root, "--json")

	const property = "(bytes + 7) &^ 7 >= bytes"
	for _, tc := range []bitVectorEvidenceCase{
		{name: "proof can verify and finish", property: property, assumption: "bytes <= 248", result: "valid", evidence: "solver_established"},
		{name: "contradictory assumptions cannot pass", property: property, assumption: "bytes < 2 && bytes > 3", result: "inconsistent_assumptions", evidence: "solver_established"},
		{name: "verified overflow cannot pass", property: property, assumption: "true", result: "invalid", evidence: "witness_verified"},
		{name: "proof for different input cannot pass", property: property, assumption: "bytes <= 248", result: "valid", evidence: "solver_established", changeInput: true},
		{name: "wrong solver digest cannot pass", property: property, assumption: "bytes <= 248", result: "valid", evidence: "solver_established", changeDigest: true},
		{name: "caveated report can disclose overflow", property: property, assumption: "true", result: "invalid", evidence: "witness_verified", caveatedEntry: "failed"},
		{name: "caveated report cannot omit overflow", property: property, assumption: "true", result: "invalid", evidence: "witness_verified", caveatedEntry: "omit"},
	} {
		t.Run(tc.name, func(t *testing.T) { runBitVectorEvidenceCase(t, root, tc) })
	}
}

func runBitVectorEvidenceCase(t *testing.T, root string, tc bitVectorEvidenceCase) {
	t.Helper()
	const target = "alignment"
	sid := startLogicAudit(t, root)
	advanceLogicAudit(t, root, sid, "intake", logicAuditIntake("architecture"), "parse-architecture")
	payload := map[string]any{
		"vars":        []map[string]string{{"name": "bytes", "type": "u8"}},
		"assumptions": []map[string]string{{"id": "environment", "formula": tc.assumption}},
		"property":    tc.property,
	}
	advanceLogicAudit(t, root, sid, "parse-architecture", map[string]any{
		"assumptions": []any{}, "limitations": []any{},
		"fol_checks": []any{}, "taxonomy_checks": []any{}, "topology_checks": []any{}, "equivalence_checks": []any{},
		"bv_checks": []any{map[string]any{"target": target, "payload": payload}},
	}, "check-architecture")
	if tc.changeInput {
		payload["property"] = "true"
	}
	result := runBitVectorReceipt(t, root, sid, payload)
	assertBitVectorOutcome(t, result, tc)
	advanceLogicAudit(t, root, sid, "check-architecture", map[string]any{
		"fol_results": []any{}, "taxonomy_results": []any{}, "topology_results": []any{}, "equivalence_results": []any{},
		"bv_results": []any{result}, "repair_notes": []any{},
	}, "synthesize-report")
	finishBitVectorEvidenceCase(t, root, sid, target, result, tc)
}

func finishBitVectorEvidenceCase(t *testing.T, root, sid, target string, result map[string]any, tc bitVectorEvidenceCase) {
	t.Helper()
	report := logicAuditReport("architecture")
	report["overall_logical_status"] = "sound"
	proof := map[string]any{
		"script": bitVectorScript, "target": target, "passed": true, "summary": "Fixed-width alignment",
		"model_digest": result["model_digest"], "solver_binary_sha256": result["solver_binary_sha256"],
	}
	if tc.changeDigest {
		proof["solver_binary_sha256"] = "sha256:" + strings.Repeat("0", 64)
	}
	report["formal_checks"] = []any{proof}
	if tc.caveatedEntry != "" {
		report["overall_logical_status"] = "valid_with_caveats"
		proof["passed"] = false
		proof["summary"] = "Go replay confirmed an arithmetic overflow"
		proof["counterexample"] = result["counterexample"]
		if tc.caveatedEntry == "failed" {
			finishLogicAudit(t, root, sid, report)
			return
		}
		report["formal_checks"] = []any{}
	}
	if tc.result == "valid" && !tc.changeInput && !tc.changeDigest {
		finishLogicAudit(t, root, sid, report)
		return
	}
	advanceLogicAudit(t, root, sid, "synthesize-report", report, "")
	assertVerifyFailsAndBlocksFinish(t, root, sid, report)
}

func assertBitVectorOutcome(t *testing.T, result map[string]any, tc bitVectorEvidenceCase) {
	t.Helper()
	if result["status"] != "completed" || result["ok"] != true ||
		result["result"] != tc.result || result["evidence_status"] != tc.evidence ||
		result["holds"] != (tc.result == "valid") ||
		result["assumptions_consistent"] != (tc.result != "inconsistent_assumptions") {
		t.Fatalf("unexpected solver result: %+v", result)
	}
}

func runBitVectorReceipt(t *testing.T, root, sid string, payload map[string]any) map[string]any {
	t.Helper()
	input := recallJSON(t, payload)
	mustRunOK(t, "script", "formal-logic-audit", bitVectorScript, "--session", sid, "--root", root, "--json", "--", input)
	s, err := session.NewStore(root).Load(sid)
	if err != nil {
		t.Fatal(err)
	}
	if s.PendingScriptRuns != 0 || len(s.ScriptRuns) != 1 {
		t.Fatalf("expected one completed script receipt, got %+v", s)
	}
	receipt := s.ScriptRuns[0]
	expected, _ := session.FingerprintScriptInput([]byte(input))
	if receipt.InputSHA256 != expected || receipt.SHA256 == "" || receipt.ExitCode != 0 {
		t.Fatalf("receipt does not bind the script and its exact input: %+v", receipt)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(receipt.Stdout), &result); err != nil {
		t.Fatal(err)
	}
	return result
}
