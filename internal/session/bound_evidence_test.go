package session

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xDarkicex/libra-skill/internal/model"
)

func TestBoundEvidenceRequiresMatchingSuccessfulOutcome(t *testing.T) {
	const input = `{"expr_a":"a","expr_b":"a"}`
	schema, sess, report := testBoundSession(t, input)
	pass := makeProofRun(input, `{"result":"equivalent","model":{"valid":false}}`)
	cases := []struct {
		name string
		runs []ScriptRunRecord
		want string
	}{
		{"no run", nil, "missing recorded"},
		{"different input", []ScriptRunRecord{makeProofRun(`{"expr_a":"b","expr_b":"b"}`, `{"result":"equivalent"}`)}, "missing recorded"},
		{"missing outcome", []ScriptRunRecord{makeProofRun(input, "broken")}, "did not establish"},
		{"inconclusive outcome", []ScriptRunRecord{makeProofRun(input, `{"result":"undetermined"}`)}, "did not establish"},
		{"latest matching failure", []ScriptRunRecord{pass, makeProofRun(input, `{"result":"inequivalent"}`)}, "did not establish"},
		{"pass with model assignment", []ScriptRunRecord{pass}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess.ScriptRuns = tc.runs
			got := strings.Join(ValidateSessionEvidence(&schema, sess, report), "\n")
			if (tc.want == "" && got != "") || (tc.want != "" && !strings.Contains(got, tc.want)) {
				t.Errorf("ValidateSessionEvidence = %q, want substring %q", got, tc.want)
			}
		})
	}
}

func TestBoundEvidenceRequiresReportEntryAtCaveatedVerdicts(t *testing.T) {
	const input = `{"property":"false"}`
	schema, sess, report := testBoundSession(t, input)
	report["overall_logical_status"] = "valid_with_caveats"
	sess.ScriptRuns = []ScriptRunRecord{makeProofRun(input, `{"result":"inequivalent"}`)}
	var optIn model.JSONSchema
	if err := DecodeJSON([]byte(`{"x-evidence-bindings":{"report_node":"report","bindings":[{"node":"parse","list":"checks","payload":"payload","script":"check_equivalence.sh","target_key":"target","require_report_entry":true,"require":[{"field":"result","op":"eq","value":"equivalent"}]}]}}`), &optIn); err != nil {
		t.Fatal(err)
	}
	failed := map[string]any{"script": "check_equivalence.sh", "target": "planned", "passed": false}
	passed := map[string]any{"script": "check_equivalence.sh", "target": "planned", "passed": true}
	other := map[string]any{"script": "check_equivalence.sh", "target": "other", "passed": false}
	for _, tc := range []struct {
		name   string
		schema *model.JSONSchema
		items  []any
		want   string
	}{
		{"opt-in requires disclosure", &optIn, []any{}, "requires exactly one entry"},
		{"honest failure", &optIn, []any{failed}, ""},
		{"duplicate failures", &optIn, []any{failed, failed}, "requires exactly one entry"},
		{"wrong target", &optIn, []any{other}, "requires exactly one entry"},
		{"fabricated pass", &optIn, []any{passed}, "did not establish"},
		{"legacy binding", &schema, []any{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report["formal_checks"] = tc.items
			got := strings.Join(ValidateSessionEvidence(tc.schema, sess, report), "\n")
			if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
				t.Fatalf("evidence errors = %q, want %q", got, tc.want)
			}
		})
	}
}

func testBoundSession(t *testing.T, raw string) (model.JSONSchema, *Session, map[string]any) {
	t.Helper()
	var schema model.JSONSchema
	if err := DecodeJSON([]byte(`{"x-evidence-bindings":{"report_node":"report","bindings":[{"node":"parse","list":"checks","payload":"payload","script":"check_equivalence.sh","target_key":"target","require":[{"field":"result","op":"eq","value":"equivalent"}]}]}}`), &schema); err != nil {
		t.Fatal(err)
	}
	var payload any
	if err := DecodeJSON([]byte(raw), &payload); err != nil {
		t.Fatal(err)
	}
	report := map[string]any{
		"mode": "architecture", "overall_logical_status": "sound",
		"formal_checks": []any{map[string]any{"script": "check_equivalence.sh", "target": "planned", "passed": true}},
	}
	results := map[string]any{
		"intake": map[string]any{"mode": "architecture"},
		"parse":  map[string]any{"checks": []any{map[string]any{"target": "planned", "payload": payload}}},
		"report": report,
	}
	return schema, &Session{NodeResults: results}, report
}

func makeProofRun(input, output string) ScriptRunRecord {
	digest, fields := FingerprintScriptInput([]byte(input))
	return ScriptRunRecord{ScriptName: "check_equivalence.sh", InputSHA256: digest, InputFields: fields, Outcome: ReadScriptOutcome(output)}
}

func TestBoundEvidenceFingerprintPreservesInteger(t *testing.T) {
	a, _ := FingerprintScriptInput([]byte(`{"limit":9007199254740992}`))
	b, _ := FingerprintScriptInput([]byte(`{"limit":9007199254740993}`))
	if a == "" || b == "" || a == b {
		t.Fatalf("distinct integers produced fingerprints %q and %q", a, b)
	}
}

func TestBoundEvidenceReportOutcomeDigest(t *testing.T) {
	match := []reportFieldMatch{{Field: "scope", ReportField: "scope"}}
	outcome := ReadScriptOutcome(`{"scope":{"enabled":false,"number":9007199254740993}}`)
	for _, tc := range []struct {
		report string
		want   bool
	}{
		{`{"scope":{"number":9007199254740993,"enabled":false}}`, true},
		{`{"scope":{"enabled":false,"number":9007199254740992}}`, false},
		{`{"scope":{"enabled":true,"number":9007199254740993}}`, false},
		{`{"scope":null}`, false},
		{`{}`, false},
	} {
		if got := matchesReportOutcomeDigests(match, []byte(tc.report), outcome.ObjectSHA256); got != tc.want {
			t.Fatalf("matchesReportOutcomeDigests(%s) = %v, want %v", tc.report, got, tc.want)
		}
	}
	if matchesReportOutcomeDigests(match, []byte(`{"scope":{}}`), nil) {
		t.Fatal("a missing recorded object digest satisfied the binding")
	}
}

func TestBoundScriptInputLimitUsesTightestNamedBinding(t *testing.T) {
	var schema model.JSONSchema
	raw := `{"x-evidence-bindings":{"report_node":"report","bindings":[
		{"script":"first","max_input_bytes":512},
		{"script":"other","max_input_bytes":64},
		{"script":"first","max_input_bytes":128},
		{"script":"first"}
	]}}`
	if err := DecodeJSON([]byte(raw), &schema); err != nil {
		t.Fatal(err)
	}
	if limit := BoundScriptInputLimit(&schema, "first"); limit != 128 {
		t.Fatalf("first limit = %d, want 128", limit)
	}
	if BoundScriptInputLimit(&schema, "absent") != 0 || BoundScriptInputLimit(nil, "first") != 0 {
		t.Fatal("an unconfigured script must have no cap")
	}
}

func TestEvidenceMatchUsesFieldPresence(t *testing.T) {
	match := fieldMatch{Field: "expr_a", NodeField: "formula", Optional: true}
	fields := map[string]string{"expr_a": evidenceDigest("a")}
	if !matchesInputField(match, map[string]any{}, fields) {
		t.Fatal("absent optional field should skip its match")
	}
	if matchesInputField(match, map[string]any{"formula": ""}, fields) {
		t.Fatal("present empty string should still have to match the recorded input")
	}
	if !matchesOutcomeField(match, map[string]any{"formula": ""}, map[string]any{"expr_a": evidenceDigest("")}, true) {
		t.Fatal("present empty string should match its recorded digest")
	}
}

func TestFinishRequiresCurrentBoundEvidence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	raw := []byte("{}")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	record := VerificationRecord{Passed: true, ArtifactPath: path, ArtifactSHA256: "sha256:" + hex.EncodeToString(sum[:]), ScriptRunCount: 1}
	cases := []struct {
		name    string
		runs    int
		pending int
		records []VerificationRecord
		want    bool
	}{
		{"current", 1, 0, []VerificationRecord{record}, true},
		{"added run", 2, 0, []VerificationRecord{record}, false},
		{"later failure", 1, 0, []VerificationRecord{record, {}}, false},
		{"in flight", 1, 1, []VerificationRecord{record}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := &Session{Verifications: tc.records, ScriptRuns: make([]ScriptRunRecord, tc.runs), PendingScriptRuns: tc.pending}
			if err := checkBoundFinish(sess); (err == nil) != tc.want {
				t.Errorf("checkBoundFinish = %v, want success=%v", err, tc.want)
			}
		})
	}
}

func makeNamedProofRun(script, input, output string) ScriptRunRecord {
	digest, fields := FingerprintScriptInput([]byte(input))
	return ScriptRunRecord{ScriptName: script, InputSHA256: digest, InputFields: fields, Outcome: ReadScriptOutcome(output)}
}

func TestBoundEvidenceCrossScriptControlFlowChain(t *testing.T) {
	var schema model.JSONSchema
	const rawSchema = `{
		"x-evidence-bindings": {
			"report_node": "synthesize-report",
			"bindings": [
				{
					"node": "parse-controlflow",
					"payload": "extract_go_request",
					"optional": true,
					"target_key": "function_name",
					"script": "extract_go_controlflow.sh",
					"require": [{"field":"ok","op":"eq","value":true},{"field":"status","op":"eq","value":"completed"}],
					"match_outcome": [
						{"field":"source_sha256","node_field":"source_sha256"},
						{"field":"controlflow_core_sha256","node_field":"controlflow_core_sha256"}
					],
					"match_outcome_digest": [
						{"field":"return_formula_digest","node_field":"return_formula","optional":true}
					]
				},
				{
					"node": "parse-controlflow",
					"payload": "controlflow_payload",
					"target_key": "function_name",
					"script": "check_controlflow.sh",
					"require": [{"field":"logical","op":"eq","value":true}],
					"match_outcome": [
						{"field":"controlflow_core_sha256","node_field":"controlflow_core_sha256","optional":true}
					]
				},
				{
					"node": "parse-controlflow",
					"list": "property_equivalence_checks",
					"payload": "payload",
					"optional": true,
					"target_key": "target",
					"script": "check_equivalence.sh",
					"require": [{"field":"status","op":"eq","value":"completed"},{"field":"equivalent","op":"eq","value":true}],
					"match_input": [
						{"field":"expr_a","node_field":"return_formula","optional":true}
					]
				}
			]
		}
	}`
	if err := DecodeJSON([]byte(rawSchema), &schema); err != nil {
		t.Fatal(err)
	}

	const (
		extractIn   = `{"function":"allowed","mode":"pure_bool","source":"package p"}`
		cfIn        = `{"branches":[{"condition":"suspended","id":"b1"},{"id":"b2","is_else":true}],"function_name":"allowed","ordered":true,"require_exhaustive":true}`
		retFormula  = `(!(suspended) & (admin | owner))`
		eqIn        = `{"expr_a":"(!(suspended) & (admin | owner))","expr_b":"!suspended & (admin | owner)"}`
		eqTampered  = `{"expr_a":"true","expr_b":"true"}`
		sourceHash  = "sha256:src111"
		coreHash    = "sha256:core222"
		badCoreHash = "sha256:core999"
	)
	retDigest := evidenceDigest(retFormula)

	decodeMap := func(raw string) any {
		var out any
		if err := DecodeJSON([]byte(raw), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	buildCase := func(eqPayload string, cfOutCore, savedSrcHash, savedRet string) (*Session, map[string]any) {
		report := map[string]any{
			"mode":                   "controlflow",
			"overall_logical_status": "sound",
			"formal_checks": []any{
				map[string]any{"script": "extract_go_controlflow.sh", "target": "allowed", "passed": true},
				map[string]any{"script": "check_controlflow.sh", "target": "allowed", "passed": true},
				map[string]any{"script": "check_equivalence.sh", "target": "allowed_spec", "passed": true},
			},
		}
		parseNode := map[string]any{
			"function_name":           "allowed",
			"extract_go_request":      decodeMap(extractIn),
			"source_sha256":           savedSrcHash,
			"controlflow_core_sha256": coreHash,
			"return_formula":          savedRet,
			"controlflow_payload":     decodeMap(cfIn),
			"property_equivalence_checks": []any{
				map[string]any{"target": "allowed_spec", "payload": decodeMap(eqPayload)},
			},
		}
		extractRun := makeNamedProofRun("extract_go_controlflow.sh", extractIn,
			`{"ok":true,"status":"completed","source_sha256":"`+sourceHash+`","controlflow_core_sha256":"`+coreHash+`","return_formula_digest":"`+retDigest+`"}`)
		cfRun := makeNamedProofRun("check_controlflow.sh", cfIn,
			`{"ok":true,"logical":true,"controlflow_core_sha256":"`+cfOutCore+`"}`)
		eqRun := makeNamedProofRun("check_equivalence.sh", eqPayload,
			`{"ok":true,"status":"completed","equivalent":true,"result":"equivalent"}`)
		sess := &Session{
			NodeResults: map[string]any{
				"intake":            map[string]any{"mode": "controlflow"},
				"parse-controlflow": parseNode,
				"synthesize-report": report,
			},
			ScriptRuns: []ScriptRunRecord{extractRun, cfRun, eqRun},
		}
		return sess, report
	}

	cases := []struct {
		name      string
		eqPayload string
		cfOutCore string
		srcHash   string
		savedRet  string
		wantErr   string
	}{
		{"valid_full_chain", eqIn, coreHash, sourceHash, retFormula, ""},
		{"tampered_controlflow_branches", eqIn, badCoreHash, sourceHash, retFormula, "did not establish"},
		{"tampered_source_sha256", eqIn, coreHash, "sha256:forged", retFormula, "did not establish"},
		{"spoofed_return_formula", eqIn, coreHash, sourceHash, "true", "did not establish"},
		{"equivalence_wrong_expr_a", eqTampered, coreHash, sourceHash, retFormula, "did not establish"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess, report := buildCase(tc.eqPayload, tc.cfOutCore, tc.srcHash, tc.savedRet)
			got := strings.Join(ValidateSessionEvidence(&schema, sess, report), "\n")
			if (tc.wantErr == "" && got != "") || (tc.wantErr != "" && !strings.Contains(got, tc.wantErr)) {
				t.Errorf("ValidateSessionEvidence = %q, want substring %q", got, tc.wantErr)
			}
		})
	}

	t.Run("optional_extraction_omitted_for_manual_mode", func(t *testing.T) {
		report := map[string]any{
			"mode":                   "controlflow",
			"overall_logical_status": "sound",
			"formal_checks": []any{
				map[string]any{"script": "check_controlflow.sh", "target": "allowed", "passed": true},
			},
		}
		sess := &Session{
			NodeResults: map[string]any{
				"intake":            map[string]any{"mode": "controlflow"},
				"parse-controlflow": map[string]any{"function_name": "allowed", "controlflow_payload": decodeMap(cfIn)},
				"synthesize-report": report,
			},
			ScriptRuns: []ScriptRunRecord{makeNamedProofRun("check_controlflow.sh", cfIn, `{"ok":true,"logical":true,"controlflow_core_sha256":"`+coreHash+`"}`)},
		}
		if errs := ValidateSessionEvidence(&schema, sess, report); len(errs) != 0 {
			t.Fatalf("optional bindings should skip cleanly when absent, got %v", errs)
		}
	})
}
