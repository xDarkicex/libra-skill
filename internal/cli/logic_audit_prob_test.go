package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/session"
)

const probabilityScript = "check_prob.sh"

type probAuditCase struct {
	name, failure, outcome, verifyError string
}

func TestLogicAuditProbabilityEvidence(t *testing.T) {
	buildLogicCheckForTest(t)
	root := publishLogicAuditSkill(t)
	mustRunOK(t, "trust", "formal-logic-audit", probabilityScript, "--root", root, "--json")
	binary, err := exec.LookPath("logiccheck")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	solverDigest := fmt.Sprintf("sha256:%x", sha256.Sum256(raw))

	for _, tc := range []probAuditCase{
		{name: "verify and finish", outcome: "computed"},
		{name: "missing receipt", failure: "missing", verifyError: "missing recorded"},
		{name: "receipt for a different input", failure: "input", outcome: "computed", verifyError: "missing recorded"},
		{name: "mismatched model digest", failure: "model_digest", outcome: "computed", verifyError: "did not establish"},
		{name: "mismatched solver digest", failure: "solver_binary_sha256", outcome: "computed", verifyError: "did not establish"},
		{name: "contradictory evidence cannot pass", failure: "contradictory", outcome: "contradictory_evidence", verifyError: "did not establish"},
		{name: "zero mass cannot pass", failure: "zero_mass", outcome: "zero_evidence_mass", verifyError: "did not establish"},
		{name: "caveated report can disclose zero mass", failure: "caveat", outcome: "zero_evidence_mass"},
	} {
		t.Run(tc.name, func(t *testing.T) { runProbAuditCase(t, root, solverDigest, tc) })
	}
	t.Run("bound input size", func(t *testing.T) { assertProbAuditInputCap(t, root) })
}

func assertProbAuditInputCap(t *testing.T, root string) {
	t.Helper()
	const inputCap = 524288
	payload := probAuditPayload(probAuditCase{})
	input := recallJSON(t, payload)
	atLimit := input + strings.Repeat(" ", inputCap-len(input))
	overLimit := atLimit + " "
	sid := startLogicAudit(t, root)
	advanceLogicAudit(t, root, sid, "intake", logicAuditIntake("architecture"), "parse-architecture")
	advanceLogicAudit(t, root, sid, "parse-architecture", map[string]any{
		"assumptions": []any{}, "limitations": []any{},
		"fol_checks": []any{}, "taxonomy_checks": []any{}, "topology_checks": []any{}, "equivalence_checks": []any{},
		"prob_checks": []any{map[string]any{"target": "failure", "payload": payload}},
	}, "check-architecture")
	args := []string{"script", "formal-logic-audit", probabilityScript, "--session", sid, "--root", root, "--json", "--"}
	path := filepath.Join(t.TempDir(), "prob.json")
	writeLogicAuditFile(t, path, overLimit)
	for _, inputArgs := range [][]string{{overLimit}, {"--input", path}} {
		code, _, stderr := run(t, append(args, inputArgs...)...)
		if code != 8 || !strings.Contains(stderr, "524288 bytes") {
			t.Fatalf("oversized bound input: exit %d, stderr %s", code, stderr)
		}
	}
	store := session.NewStore(root)
	s, err := store.Load(sid)
	if err != nil {
		t.Fatal(err)
	}
	if s.PendingScriptRuns != 0 || len(s.ScriptRuns) != 0 {
		t.Fatalf("oversized input should be rejected before recording a run: %+v", s)
	}
	writeLogicAuditFile(t, path, atLimit)
	mustRunOK(t, append(args, "--input", path)...)
	s, err = store.Load(sid)
	if err != nil {
		t.Fatal(err)
	}
	digest, _ := session.FingerprintScriptInput([]byte(input))
	if s.PendingScriptRuns != 0 || len(s.ScriptRuns) != 1 || s.ScriptRuns[0].InputSHA256 != digest {
		t.Fatalf("expected a receipt for input at the byte cap: %+v", s)
	}
}

func runProbAuditCase(t *testing.T, root, solverDigest string, tc probAuditCase) {
	t.Helper()
	const target = "failure given retry"
	sid := startLogicAudit(t, root)
	advanceLogicAudit(t, root, sid, "intake", logicAuditIntake("architecture"), "parse-architecture")
	payload := probAuditPayload(tc)
	advanceLogicAudit(t, root, sid, "parse-architecture", map[string]any{
		"assumptions": []any{}, "limitations": []any{},
		"fol_checks": []any{}, "taxonomy_checks": []any{}, "topology_checks": []any{}, "equivalence_checks": []any{},
		"prob_checks": []any{map[string]any{"target": target, "payload": payload}},
	}, "check-architecture")
	const incorrectDigest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	results := []any{}
	var result map[string]any
	if tc.failure == "missing" {
		result = map[string]any{"model_digest": incorrectDigest, "solver_binary_sha256": solverDigest}
	} else {
		if tc.failure == "input" {
			payload["queries"] = []map[string]string{{"id": "failure", "formula": "!failure"}}
		}
		result = runProbAuditReceipt(t, root, sid, solverDigest, payload, tc.outcome)
		results = append(results, result)
	}
	advanceLogicAudit(t, root, sid, "check-architecture", map[string]any{
		"fol_results": []any{}, "taxonomy_results": []any{}, "topology_results": []any{}, "equivalence_results": []any{},
		"prob_results": results, "repair_notes": []any{},
	}, "synthesize-report")
	report := logicAuditReport("architecture")
	report["overall_logical_status"] = "sound"
	proof := logicEvidenceReceipt(probabilityScript, target, result)
	switch tc.failure {
	case "model_digest", "solver_binary_sha256":
		proof[tc.failure] = incorrectDigest
	case "caveat":
		proof["passed"] = false
		proof["summary"] = "Satisfiable evidence has zero mass and the conditional is undefined"
		report["overall_logical_status"] = "valid_with_caveats"
	}
	report["formal_checks"] = []any{proof}
	advanceLogicAudit(t, root, sid, "synthesize-report", report, "")
	fixture := logicEvidenceFixture{t: t, root: root, sid: sid}
	fixture.verifyAndFinish(report, tc.verifyError)
}

func probAuditPayload(tc probAuditCase) map[string]any {
	retryProb := 0.5
	if tc.failure == "zero_mass" || tc.failure == "caveat" {
		retryProb = 0
	}
	evidence := []map[string]string{{"id": "observed_retry", "formula": "retry"}}
	if tc.failure == "contradictory" {
		evidence = append(evidence, map[string]string{"id": "no_retry", "formula": "!retry"})
	}
	return map[string]any{
		"weights":  map[string]map[string]float64{"retry": {"prob": retryProb}},
		"evidence": evidence,
		"queries":  []map[string]string{{"id": "failure", "formula": "failure"}},
	}
}

func runProbAuditReceipt(t *testing.T, root, sid, solverDigest string, payload map[string]any, want string) map[string]any {
	t.Helper()
	input := recallJSON(t, payload)
	mustRunOK(t, "script", "formal-logic-audit", probabilityScript, "--session", sid, "--root", root, "--json", "--", input)
	s, err := session.NewStore(root).Load(sid)
	if err != nil {
		t.Fatal(err)
	}
	if s.PendingScriptRuns != 0 || len(s.ScriptRuns) != 1 {
		t.Fatalf("expected one completed script receipt, got %+v", s)
	}
	run := s.ScriptRuns[0]
	plannedDigest, _ := session.FingerprintScriptInput([]byte(input))
	if plannedDigest == "" || run.ScriptName != probabilityScript || run.InputSHA256 != plannedDigest || run.SHA256 == "" || run.ExitCode != 0 {
		t.Fatalf("receipt does not bind the script and its input: %+v", run)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(run.Stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result["status"] != "completed" || result["ok"] != true || result["result"] != want ||
		result["solver_binary_sha256"] != solverDigest || !strings.HasPrefix(fmt.Sprint(result["model_digest"]), "sha256:") {
		t.Fatalf("unexpected probability receipt: %+v", result)
	}
	if want == "computed" {
		query := result["queries"].([]any)[0].(map[string]any)
		if query["prior_prob"] != 0.5 || query["conditional_prob"] != 0.5 || query["joint_prob"] != 0.25 {
			t.Fatalf("unexpected weighted query: %+v", query)
		}
	}
	return result
}
