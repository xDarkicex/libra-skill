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

const stateMachineScript = "check_statemachine.sh"

type machineEvidenceCase struct {
	name, formula, result             string
	init, guard                       string
	checkDeadlock, constrained        bool
	terminal                          string
	maxSteps, exit                    int
	alterInput                        bool
	unsetFixed                        bool
	alterScope, dropDigest            string
	emitCoverage, wrongSolver         bool
	unreachableCoverageTarget         bool
	coverageBudget, flatCoverageSpoof bool
	replayFinding                     string
	wantPass                          bool
}

func TestLogicAuditStateMachineEvidence(t *testing.T) {
	pin := installStateMachineTestSolver(t)
	root := publishLogicAuditSkill(t)
	args := []string{"trust", "formal-logic-audit", stateMachineScript, "--root", root, "--json"}
	assertUntrustedStateMachine(t, root)
	mustRunOK(t, args...)
	for _, tc := range []machineEvidenceCase{
		{name: "matching fixed point", formula: "true", result: "safe", checkDeadlock: true, constrained: true, terminal: "lamp", wantPass: true},
		{name: "verified coverage through runner", result: "safe", checkDeadlock: true, terminal: "lamp", emitCoverage: true, wantPass: true},
		{name: "sound model with uncovered coverage", result: "safe", guard: "false", emitCoverage: true, unreachableCoverageTarget: true, wantPass: true},
		{name: "flat coverage fields rejected", result: "safe", guard: "false", emitCoverage: true, flatCoverageSpoof: true},
		{name: "hidden uncovered action", result: "safe", guard: "false", emitCoverage: true, alterScope: "uncovered_actions"},
		{name: "hidden uncovered target", result: "safe", guard: "false", emitCoverage: true, unreachableCoverageTarget: true, alterScope: "uncovered_targets"},
		{name: "changed trace digest", result: "safe", emitCoverage: true, alterScope: "coverage_traces_digest"},
		{name: "sound model with indeterminate coverage", result: "safe", emitCoverage: true, coverageBudget: true, wantPass: true},
		{name: "indeterminate coverage reported as completed", result: "safe", emitCoverage: true, coverageBudget: true, alterScope: "coverage_status"},
		{name: "unsubstantiated replay finding", result: "safe", replayFinding: "missing_details"},
		{name: "Go replay claim rejected for sound", result: "safe", replayFinding: "sound"},
		{name: "Go replay finding under caveats", result: "safe", replayFinding: "valid_with_caveats", wantPass: true},
		{name: "safe invariants in stuck model without checking deadlock", guard: "false", result: "safe", wantPass: true},
		{name: "changed planned input", alterInput: true, result: "safe"},
		{name: "no fixed point in receipt", unsetFixed: true, result: "safe"},
		{name: "invariant violation despite completed exit", formula: "!lamp", result: "unsafe"},
		{name: "deadlock despite fixed point", guard: "false", checkDeadlock: true, result: "deadlock"},
		{name: "vacuous despite completed exit", init: "false", result: "vacuous_init"},
		{name: "step exhaustion", maxSteps: 1, exit: 3},
		{name: "invented deadlock exemption", result: "safe", checkDeadlock: true, terminal: "lamp", alterScope: "terminal_states"},
		{name: "hidden state constraint", result: "safe", constrained: true, alterScope: "state_constraints"},
		{name: "invented deadlock check", result: "safe", alterScope: "check_deadlock"},
		{name: "invented deadlock freedom", result: "safe", alterScope: "deadlock_free"},
		{name: "missing binary digest", result: "safe", dropDigest: "solver_binary_sha256"},
		{name: "missing model digest", result: "safe", dropDigest: "model_digest"},
		{name: "changed reported solver digest", result: "safe", wrongSolver: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runStateMachineEvidenceCase(t, root, pin, tc)
		})
	}

	t.Run("oversized snapshot fails before the script starts", func(t *testing.T) {
		sid := startLogicAudit(t, root)
		const limit = 4 * 1024 * 1024
		oversized := strings.Repeat(" ", limit+1)
		path := filepath.Join(t.TempDir(), "oversize.json")
		writeLogicAuditFile(t, path, oversized)
		for _, args := range [][]string{{oversized}, {"--input", path}} {
			argv := []string{"script", "formal-logic-audit", stateMachineScript, "--session", sid, "--root", root, "--json", "--"}
			code, _, stderr := run(t, append(argv, args...)...)
			if code != 8 || !strings.Contains(stderr, fmt.Sprintf("%d bytes", limit)) {
				t.Fatalf("expected capped input to return indeterminate, got %d: %s", code, stderr)
			}
		}
		state, err := session.NewStore(root).Load(sid)
		if err != nil || state.PendingScriptRuns != 0 || len(state.ScriptRuns) != 0 {
			t.Fatalf("oversized input started a run: %+v, %v", state, err)
		}
	})
}

func installStateMachineTestSolver(t *testing.T) string {
	t.Helper()
	buildLogicCheckForTest(t)
	helper, err := exec.LookPath("logiccheck")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(helper)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
}

func TestStateMachineWrapperLookupOrder(t *testing.T) {
	wrapper := filepath.Join("..", "..", "skills", "formal-logic-audit", "scripts", stateMachineScript)
	for _, tc := range []struct {
		name                           string
		hasPath, hasSkillBin, hasGoBin bool
	}{
		{name: "path", hasPath: true, hasSkillBin: true, hasGoBin: true},
		{name: "skill", hasSkillBin: true, hasGoBin: true},
		{name: "go", hasGoBin: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, path := t.TempDir(), t.TempDir()
			if err := os.Symlink("/bin/sh", filepath.Join(path, "sh")); err != nil {
				t.Fatal(err)
			}
			for _, candidate := range []struct {
				present   bool
				dir, name string
			}{
				{tc.hasPath, path, "path"},
				{tc.hasSkillBin, filepath.Join(home, ".libra-skill", "bin"), "skill"},
				{tc.hasGoBin, filepath.Join(home, "go", "bin"), "go"},
			} {
				if !candidate.present {
					continue
				}
				if err := os.MkdirAll(candidate.dir, 0o700); err != nil {
					t.Fatal(err)
				}
				source := "#!/bin/sh\nprintf '%s:%s:%s' '" + candidate.name + "' \"$1\" \"$2\"\n"
				if err := os.WriteFile(filepath.Join(candidate.dir, "logiccheck"), []byte(source), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(wrapper, "payload")
			cmd.Env = []string{"HOME=" + home, "PATH=" + path}
			out, err := cmd.CombinedOutput()
			if err != nil || string(out) != tc.name+":statemachine:payload" {
				t.Fatalf("wrapper = %q, %v", out, err)
			}
		})
	}
}

func assertUntrustedStateMachine(t *testing.T, root string) {
	t.Helper()
	sid := startLogicAudit(t, root)
	code, _, stderr := run(t, "script", "formal-logic-audit", stateMachineScript, "--session", sid, "--root", root,
		"--json", "--", recallJSON(t, stateMachineModel(machineEvidenceCase{})))
	if code != 5 {
		t.Fatalf("expected untrusted wrapper exit 5, got %d: %s", code, stderr)
	}
}

func stateMachineModel(tc machineEvidenceCase) map[string]any {
	initial, guard, formula := tc.init, tc.guard, tc.formula
	if initial == "" {
		initial = "!lamp"
	}
	if guard == "" {
		guard = "true"
	}
	if formula == "" {
		formula = "true"
	}
	payload := map[string]any{
		"name": "lamp", "state_vars": []any{map[string]any{"name": "lamp", "type": "bool"}},
		"init":           initial,
		"actions":        []any{map[string]any{"name": "turn_on", "guard": guard, "updates": map[string]string{"lamp": "true"}}},
		"invariants":     []any{map[string]string{"id": "light", "formula": formula}},
		"check_deadlock": tc.checkDeadlock,
	}
	if tc.constrained {
		payload["state_constraints"] = []any{map[string]string{"id": "environment", "formula": "!lamp || lamp"}}
	}
	if tc.terminal != "" {
		payload["terminal_states"] = tc.terminal
	}
	if tc.maxSteps != 0 {
		payload["limits"] = map[string]int{"max_steps": tc.maxSteps}
	}
	if tc.emitCoverage {
		payload["emit_coverage_traces"] = true
	}
	if tc.unreachableCoverageTarget {
		payload["coverage_targets"] = []map[string]string{{"id": "lit", "formula": "lamp"}}
	}
	if tc.coverageBudget {
		payload["coverage_targets"] = []map[string]string{{"id": strings.Repeat(`"`, 150000), "formula": "lamp"}}
	}
	return payload
}

func runStateMachineEvidenceCase(t *testing.T, root, pin string, tc machineEvidenceCase) {
	t.Helper()
	const target = "lifecycle"
	sid := startLogicAudit(t, root)
	advanceLogicAudit(t, root, sid, "intake", logicAuditIntake("architecture"), "parse-architecture")
	payload := stateMachineModel(tc)
	parsed := map[string]any{
		"assumptions": []any{}, "limitations": []any{"finite model"},
		"fol_checks": []any{}, "taxonomy_checks": []any{}, "topology_checks": []any{}, "equivalence_checks": []any{},
		"statemachine_checks": []any{map[string]any{"target": target, "payload": payload}},
	}
	advanceLogicAudit(t, root, sid, "parse-architecture", parsed, "check-architecture")
	if tc.alterInput {
		payload["name"] = "unrelated"
	}
	result, record := runStateMachineReceipt(t, root, sid, payload, tc.exit)
	gotResult, _ := result["result"].(string)
	if gotResult != tc.result || result["solver_binary_sha256"] != pin || record.SHA256 == "" {
		t.Fatalf("unexpected result or receipt: %v, %+v", result, record)
	}
	if tc.result == "deadlock" && result["fixed_point_reached"] != true {
		t.Fatal("expected a deadlock receipt with a reached fixed point")
	}
	if tc.wantPass && !tc.checkDeadlock && result["deadlock_free"] != false {
		t.Fatal("an invariant-only check claimed deadlock freedom")
	}
	assertStateMachineReceiptCoverage(t, tc, result)
	if tc.unsetFixed {
		// Exercise verification against an incomplete receipt independently of
		// the CLI solver, which already refuses to call this case safe.
		_, err := session.NewStore(root).Mutate(sid, func(s *session.Session) (bool, error) {
			s.ScriptRuns[0].Outcome.Fields["fixed_point_reached"] = false
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	checked := map[string]any{
		"fol_results": []any{}, "taxonomy_results": []any{}, "topology_results": []any{}, "equivalence_results": []any{},
		"statemachine_results": []any{result}, "repair_notes": []any{},
	}
	advanceLogicAudit(t, root, sid, "check-architecture", checked, "synthesize-report")
	report := logicAuditReport("architecture")
	report["overall_logical_status"] = "sound"
	proof := map[string]any{
		"script": stateMachineScript, "target": target, "passed": true, "summary": "Reachability evidence",
		"model_digest": result["model_digest"], "solver_binary_sha256": result["solver_binary_sha256"],
		"statemachine_provenance": stateMachineReportScope(result, tc.alterScope),
	}
	if tc.wrongSolver {
		proof["solver_binary_sha256"] = "sha256:" + strings.Repeat("0", 64)
	}
	report["formal_checks"] = []any{proof}
	if field := tamperStateMachineReport(tc, report, proof); field != "" {
		assertAuditReportSchemaReject(t, root, sid, report, field)
		return
	}
	if tc.wantPass {
		finishLogicAudit(t, root, sid, report)
	} else {
		advanceLogicAudit(t, root, sid, "synthesize-report", report, "")
		assertVerifyFailsAndBlocksFinish(t, root, sid, report)
	}
}

func assertStateMachineReceiptCoverage(t *testing.T, tc machineEvidenceCase, result map[string]any) {
	t.Helper()
	if !tc.emitCoverage {
		return
	}
	if tc.coverageBudget {
		if result["coverage_status"] != "indeterminate" {
			t.Fatalf("expected coverage budget exhaustion: %v", result)
		}
		return
	}
	traces, ok := result["coverage_traces"].([]any)
	if !ok || len(traces) != 1 || result["coverage_status"] != "completed" {
		t.Fatalf("missing coverage in the runner result: %v", result)
	}
	if trace, ok := traces[0].(map[string]any); !ok || trace["evidence_status"] != "witness_verified" {
		t.Fatalf("runner did not retain the verified trace: %v", traces)
	}
	if tc.guard == "false" && recallJSON(t, result["uncovered_actions"]) != `["turn_on"]` {
		t.Fatalf("expected an unreachable action: %v", result)
	}
	if tc.unreachableCoverageTarget && recallJSON(t, result["uncovered_targets"]) != `["lit"]` {
		t.Fatalf("expected an unreachable target: %v", result)
	}
}

func tamperStateMachineReport(tc machineEvidenceCase, report, proof map[string]any) string {
	switch {
	case tc.dropDigest != "":
		delete(proof, tc.dropDigest)
		return tc.dropDigest
	case tc.flatCoverageSpoof:
		proof["coverage_status"] = "completed"
		proof["coverage_traces"] = []any{}
		proof["uncovered_actions"] = []any{}
		proof["uncovered_targets"] = []any{}
		return "coverage_status: additional property"
	case tc.replayFinding != "":
		return addStateMachineReplayFinding(report, tc.replayFinding)
	default:
		return ""
	}
}

func addStateMachineReplayFinding(report map[string]any, verdict string) string {
	finding := map[string]any{"kind": "go_replay", "target": "lifecycle", "result": "passed"}
	report["architecture_findings"] = []any{finding}
	if verdict == "missing_details" {
		report["overall_logical_status"] = "valid_with_caveats"
		return "test: required field missing"
	}
	finding["test"] = "TestSessionLifecycleTraceReplay"
	finding["adapter"] = "lifecycleAdapter"
	finding["traces"] = []any{"turn_on"}
	report["overall_logical_status"] = verdict
	if verdict != "valid_with_caveats" {
		return "overall_logical_status"
	}
	return ""
}

func assertAuditReportSchemaReject(t *testing.T, root, sid string, report map[string]any, field string) {
	t.Helper()
	code, _, stderr := run(t, "next", "formal-logic-audit", "--session", sid, "--from", "synthesize-report",
		"--result", recallJSON(t, report), "--root", root, "--json")
	if code != 6 || !strings.Contains(stderr, field) {
		t.Fatalf("expected report schema to reject %s, exit %d: %s", field, code, stderr)
	}
}

func stateMachineReportScope(result map[string]any, alter string) map[string]any {
	scope := map[string]any{
		"check_deadlock": false, "deadlock_free": false, "terminal_states": nil, "state_constraints": []any{},
		"coverage_status": "disabled", "uncovered_actions": []any{}, "uncovered_targets": []any{}, "coverage_traces_digest": nil,
	}
	if actual, ok := result["statemachine_provenance"].(map[string]any); ok {
		for k, v := range actual {
			scope[k] = v
		}
	}
	switch alter {
	case "terminal_states":
		scope[alter] = "true"
	case "state_constraints", "uncovered_actions", "uncovered_targets":
		scope[alter] = []any{}
	case "check_deadlock", "deadlock_free":
		scope[alter] = true
	case "coverage_status":
		scope[alter] = "completed"
	case "coverage_traces_digest":
		scope[alter] = "sha256:" + strings.Repeat("0", 64)
	}
	return scope
}

func runStateMachineReceipt(t *testing.T, root, sid string, payload map[string]any, wantExit int) (map[string]any, session.ScriptRunRecord) {
	t.Helper()
	input := recallJSON(t, payload)
	path := filepath.Join(t.TempDir(), "machine.json")
	writeLogicAuditFile(t, path, input)
	code, stdout, stderr := run(t, "script", "formal-logic-audit", stateMachineScript, "--session", sid,
		"--root", root, "--json", "--", "--input", path)
	if (wantExit == 0 && code != 0) || (wantExit != 0 && code != 1) {
		t.Fatalf("unexpected runner exit %d for child exit %d: %s %s", code, wantExit, stdout, stderr)
	}

	store := session.NewStore(root)
	s, err := store.Load(sid)
	if err != nil {
		t.Fatal(err)
	}
	if s.PendingScriptRuns != 0 || len(s.ScriptRuns) != 1 {
		t.Fatalf("snapshot did not complete with one receipt: %+v", s)
	}
	record := s.ScriptRuns[0]
	inputHash, _ := session.FingerprintScriptInput([]byte(input))
	if record.ExitCode != wantExit || record.InputSHA256 != inputHash {
		t.Fatalf("expected exact snapshot with exit %d, got %+v", wantExit, record)
	}
	var result map[string]any
	if record.Stdout != "" {
		if err := json.Unmarshal([]byte(record.Stdout), &result); err != nil {
			t.Fatal(err)
		}
	}
	return result, record
}
