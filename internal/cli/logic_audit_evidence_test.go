package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogicAuditControlFlowEvidence(t *testing.T) {
	buildLogicCheckForTest(t)
	root := publishLogicAuditSkill(t)
	cases := []struct {
		name          string
		adjust        func(*logicEvidenceFixture)
		wantSchema    bool
		wantVerifyErr string
		wantCaveats   bool
		sourceKind    string
	}{
		{name: "exact control-flow and return property"},
		{name: "function mismatch", adjust: func(f *logicEvidenceFixture) {
			f.parsed["function_name"] = "other"
			f.target, f.intakeTarget = "other", "other"
		}, wantVerifyErr: "did not establish"},
		{name: "intake mismatch", adjust: func(f *logicEvidenceFixture) {
			f.intakeTarget = "other"
		}, wantVerifyErr: "nodes.intake.target_function"},
		{name: "extraction mode mismatch", adjust: func(f *logicEvidenceFixture) {
			f.parsed["extraction_mode"] = "predicate_abstract"
		}, wantVerifyErr: "did not establish"},
		{name: "file label mismatch", adjust: func(f *logicEvidenceFixture) {
			f.parsed["source_file"] = "/different/source.go"
		}, wantVerifyErr: "controlflow-source-label"},
		{name: "intake file mismatch", adjust: func(f *logicEvidenceFixture) {
			f.intakeFile = "/different/source.go"
		}, wantVerifyErr: "controlflow-intake-file"},
		{name: "method receiver matches intake", sourceKind: "method"},
		{name: "method receiver mismatches intake", sourceKind: "method", adjust: func(f *logicEvidenceFixture) {
			f.intakeReceiver = "Other"
		}, wantVerifyErr: "controlflow-intake-receiver"},
		{name: "unrelated validity proof", adjust: func(f *logicEvidenceFixture) {
			delete(f.parsed, "property_equivalence_checks")
			f.parsed["property_validity_checks"] = []any{map[string]any{
				"target": "return spec", "payload": map[string]any{"conclusion": "p -> p"},
			}}
		}, wantSchema: true},
		{name: "empty pure bool formula", adjust: func(f *logicEvidenceFixture) {
			f.parsed["return_formula"] = ""
			delete(f.parsed, "intended_property")
			delete(f.parsed, "property_equivalence_checks")
		}, wantSchema: true},
		{name: "unrelated equivalence left side", adjust: func(f *logicEvidenceFixture) {
			f.equivalence["expr_a"] = "b"
			f.equivalence["expr_b"] = "b"
			f.parsed["intended_property"] = "b"
		}, wantVerifyErr: "did not establish"},
		{name: "unrelated equivalence right side", adjust: func(f *logicEvidenceFixture) {
			f.parsed["intended_property"] = "!a"
		}, wantVerifyErr: "did not establish"},
		{name: "precondition narrows equivalence", adjust: func(f *logicEvidenceFixture) {
			f.equivalence["expr_b"] = "true"
			f.equivalence["preconditions"] = []any{map[string]any{"id": "fix-a", "formula": "a"}}
			f.parsed["intended_property"] = "true"
		}, wantSchema: true},
		{name: "altered control-flow payload", adjust: func(f *logicEvidenceFixture) {
			f.payload["preconditions"] = []string{"true"}
		}, wantVerifyErr: "did not establish"},
		{name: "altered provenance span", adjust: func(f *logicEvidenceFixture) {
			f.provenance["source_span"].(map[string]any)["start_line"] = 40
		}, wantVerifyErr: "did not establish"},
		{name: "altered report provenance", adjust: func(f *logicEvidenceFixture) {
			f.reportAdjust = func(report map[string]any) { delete(report, "go_provenance") }
		}, wantVerifyErr: "report.go_provenance"},
		{name: "omitted extractor receipt", adjust: func(f *logicEvidenceFixture) {
			f.reportAdjust = func(report map[string]any) {
				report["formal_checks"] = report["formal_checks"].([]any)[1:]
			}
		}, wantVerifyErr: "requires a passing recorded"},
		{name: "missing receipt digest", adjust: func(f *logicEvidenceFixture) {
			f.reportAdjust = func(report map[string]any) {
				delete(report["formal_checks"].([]any)[0].(map[string]any), "solver_binary_sha256")
			}
		}, wantSchema: true},
		{name: "incorrect receipt digest", adjust: func(f *logicEvidenceFixture) {
			f.reportAdjust = func(report map[string]any) {
				report["formal_checks"].([]any)[0].(map[string]any)["model_digest"] = "sha256:" + strings.Repeat("a", 64)
			}
		}, wantVerifyErr: "did not establish"},
		{name: "changed source before verify", adjust: func(f *logicEvidenceFixture) {
			f.reportAdjust = func(_ map[string]any) {
				writeLogicAuditFile(f.t, f.sourcePath, "// edited since the run\n"+logicEvidenceSource)
			}
		}, wantVerifyErr: "changed since extraction"},
		{name: "changed source after verify", adjust: func(f *logicEvidenceFixture) {
			f.afterVerify = func() func() {
				writeLogicAuditFile(f.t, f.sourcePath, "// edited after verify\n"+logicEvidenceSource)
				return func() { writeLogicAuditFile(f.t, f.sourcePath, logicEvidenceSource) }
			}
		}},
		{name: "typed package inlining and exact proof", sourceKind: "typed"},
		{name: "typed helper source changed before verify", sourceKind: "typed", adjust: func(f *logicEvidenceFixture) {
			f.reportAdjust = func(_ map[string]any) {
				writeLogicAuditFile(f.t, filepath.Join(filepath.Dir(f.sourcePath), "helper.go"), "package p\nfunc Pass(x Flag) Flag { return !x }\ntype Flag = bool\n")
			}
		}, wantVerifyErr: "controlflow-package-snapshot"},
		{name: "typed package inventory changed after verify", sourceKind: "typed", adjust: func(f *logicEvidenceFixture) {
			f.afterVerify = func() func() {
				added := filepath.Join(filepath.Dir(f.sourcePath), "added.go")
				writeLogicAuditFile(f.t, added, "package p\nconst Added = true\n")
				return func() {
					if err := os.Remove(added); err != nil {
						f.t.Fatal(err)
					}
				}
			}
		}},
		{name: "typed provenance cannot omit inlined helper", sourceKind: "typed", adjust: func(f *logicEvidenceFixture) {
			delete(f.provenance, "inlined_helpers")
		}, wantVerifyErr: "did not establish"},
		{name: "typed provenance cannot omit package sources", sourceKind: "typed", adjust: func(f *logicEvidenceFixture) {
			delete(f.provenance, "package_sources")
		}, wantVerifyErr: "did not establish"},
		{name: "inline source sound", sourceKind: "inline", wantVerifyErr: "controlflow-sound"},
		{name: "inline source with caveats", sourceKind: "inline", wantCaveats: true},
		{name: "opaque return sound", sourceKind: "opaque", wantVerifyErr: "controlflow-sound"},
		{name: "opaque return with caveats", sourceKind: "opaque", wantCaveats: true},
		{name: "opaque coverage altered", sourceKind: "opaque", adjust: func(f *logicEvidenceFixture) {
			f.provenance["coverage"].(map[string]any)["fully_modeled"] = true
		}, wantVerifyErr: "did not establish"},
		{name: "manual sound without extractor runs", sourceKind: "manual", wantVerifyErr: "controlflow-sound"},
		{name: "manual with caveats", sourceKind: "manual", wantCaveats: true},
		{name: "manual check function mismatch", sourceKind: "manual", adjust: func(f *logicEvidenceFixture) {
			f.payload["function_name"] = "other"
		}, wantCaveats: true, wantVerifyErr: "did not establish"},
		{name: "void control flow sound", sourceKind: "void"},
		{name: "invented void return formula", sourceKind: "void", adjust: func(f *logicEvidenceFixture) {
			f.parsed["return_formula"] = "true"
		}, wantVerifyErr: "did not establish"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newLogicEvidenceFixture(t, root, tc.sourceKind)
			if tc.adjust != nil {
				tc.adjust(f)
			}
			report, rejected := f.submitReport(tc.wantCaveats)
			if rejected != tc.wantSchema {
				t.Fatalf("schema rejection=%v, want %v", rejected, tc.wantSchema)
			}
			if !rejected {
				f.verifyAndFinish(report, tc.wantVerifyErr)
			}
		})
	}
}

// The audit overlay supplies TestAuditEmbedSnapshotBypass, so this regression
// uses a suffix and both tests can run together.
func TestAuditEmbedSnapshotBypassInTree(t *testing.T) {
	buildLogicCheckForTest(t)
	root := publishLogicAuditSkill(t)
	for _, file := range []string{"data.txt", "go.sum"} {
		t.Run(file, func(t *testing.T) {
			f := newLogicEvidenceFixture(t, root, "typed-embed")
			f.reportAdjust = func(map[string]any) {
				writeLogicAuditFile(t, filepath.Join(filepath.Dir(f.sourcePath), file), "mutated")
			}
			report, rejected := f.submitReport(false)
			if rejected {
				t.Fatal("report schema rejected the fixture")
			}
			f.verifyAndFinish(report, "controlflow-package-snapshot")
		})
	}
}

const logicEvidenceSource = `package p
func audit(a bool) bool { return a }
func other(a bool) bool { if a { return true }; if a { return true }; return false }
func opaque() bool { return unknown() }
func unknown() bool { return true }
func void(a bool) { if a { return } }
type Guard struct{}
type Other struct{}
func (Guard) method(a bool) bool { return a }
func (Other) method(a bool) bool { return !a }
`

type logicEvidenceFixture struct {
	t              *testing.T
	root           string
	sid            string
	sourcePath     string
	target         string
	intakeTarget   string
	intakeFile     string
	intakeReceiver string
	request        map[string]any
	extraction     map[string]any
	provenance     map[string]any
	parsed         map[string]any
	payload        map[string]any
	equivalence    map[string]any
	reportAdjust   func(map[string]any)
	afterVerify    func() func()
}

func buildLogicCheckForTest(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command("go", "build", "-o", filepath.Join(dir, "logiccheck"), ".")
	cmd.Dir = filepath.Join("..", "..", "skills", "formal-logic-audit", "tools", "logiccheck")
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOTOOLCHAIN=local")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build logiccheck: %v: %s", err, out)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func newLogicEvidenceFixture(t *testing.T, root, sourceKind string) *logicEvidenceFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.go")
	writeLogicAuditFile(t, path, logicEvidenceSource)
	f := &logicEvidenceFixture{
		t: t, root: root, sid: startLogicAudit(t, root), sourcePath: path, target: "audit",
		request: map[string]any{"file": path, "function": "audit", "mode": "pure_bool"},
	}
	f.intakeTarget = "audit"
	switch sourceKind {
	case "manual":
		useManualLogicEvidence(f)
	case "inline":
		f.request = map[string]any{"source": logicEvidenceSource, "function": "audit", "mode": "pure_bool"}
	case "opaque", "void":
		f.target, f.intakeTarget = sourceKind, sourceKind
		f.request = map[string]any{"file": f.sourcePath, "function": sourceKind, "mode": "predicate_abstract"}
	case "method":
		f.target, f.intakeTarget = "method", "method"
		f.intakeFile, f.intakeReceiver = path, "Guard"
		f.request = map[string]any{"file": path, "function": "method", "receiver": "Guard", "mode": "predicate_abstract"}
	case "typed", "typed-embed":
		writeLogicAuditFile(t, filepath.Join(filepath.Dir(path), "go.mod"), "module audit.test/fixture\n\ngo 1.25\n")
		helper := "package p\ntype Flag = bool\nfunc Pass(x Flag) Flag { return x }\n"
		if sourceKind == "typed-embed" {
			helper = "package p\nimport _ \"embed\"\n//go:embed data.txt\nvar embedded string\n" + strings.TrimPrefix(helper, "package p\n")
			writeLogicAuditFile(t, filepath.Join(filepath.Dir(path), "data.txt"), "original")
			writeLogicAuditFile(t, filepath.Join(filepath.Dir(path), "go.sum"), "")
		}
		writeLogicAuditFile(t, filepath.Join(filepath.Dir(path), "helper.go"), helper)
		writeLogicAuditFile(t, path, "package p\nfunc audit(a Flag) Flag { return Pass(a) }\n")
		f.request["type_aware"], f.request["inline_helpers"] = true, true
	}
	if sourceKind != "manual" {
		f.extract()
	}
	return f
}

func (f *logicEvidenceFixture) extract() {
	f.t.Helper()
	f.extraction = f.script("extract_go_controlflow.sh", f.request)
	f.provenance = map[string]any{"receiver": ""}
	if receiver, exists := f.extraction["receiver"]; exists {
		f.provenance["receiver"] = receiver
	}
	for _, key := range []string{"function_name", "mode", "source_span", "source_sha256", "source_file_sha256", "controlflow_core_sha256", "coverage", "assumptions"} {
		f.provenance[key] = f.extraction[key]
	}
	for _, key := range []string{"package_sources", "inlined_helpers"} {
		if value, exists := f.extraction[key]; exists {
			f.provenance[key] = value
		}
	}
	formula, _ := f.extraction["return_formula"].(string)
	f.payload = f.extraction["controlflow_payload"].(map[string]any)
	f.parsed = map[string]any{
		"function_name": f.target, "extraction_mode": f.extraction["mode"], "extract_go_request": f.request,
		"source_sha256": f.extraction["source_sha256"], "controlflow_core_sha256": f.extraction["controlflow_core_sha256"],
		"source_file":   f.extraction["source_span"].(map[string]any)["file"],
		"go_provenance": f.provenance, "return_formula": formula, "atoms": []any{}, "controlflow_payload": f.payload,
	}
	if f.target == "audit" {
		f.equivalence = map[string]any{"expr_a": formula, "expr_b": "a"}
		f.parsed["intended_property"] = "a"
		f.parsed["property_equivalence_checks"] = []any{map[string]any{"target": "return spec", "payload": f.equivalence}}
	}
}

func useManualLogicEvidence(f *logicEvidenceFixture) {
	f.payload = map[string]any{"function_name": f.target, "branches": []any{map[string]any{"id": "only", "is_else": true}}}
	f.parsed = map[string]any{
		"function_name": f.target, "extraction_mode": "manual", "atoms": []any{}, "controlflow_payload": f.payload,
		"omitted_constructs": []string{"Manual guard translation"},
	}
}

func (f *logicEvidenceFixture) script(name string, input any) map[string]any {
	f.t.Helper()
	mustRunOK(f.t, "trust", "formal-logic-audit", name, "--root", f.root, "--json")
	env := decodeEnvelopeMap(f.t, mustRunOK(f.t, "script", "formal-logic-audit", name, "--root", f.root,
		"--session", f.sid, "--json", "--", recallJSON(f.t, input)))
	var output map[string]any
	if err := json.Unmarshal([]byte(env["data"].(map[string]any)["stdout"].(string)), &output); err != nil {
		f.t.Fatal(err)
	}
	return output
}

func (f *logicEvidenceFixture) submitReport(caveats bool) (map[string]any, bool) {
	f.t.Helper()
	f.submitIntake()
	if !f.submitNode("parse-controlflow", f.parsed) {
		return nil, true
	}
	report := logicAuditReport("controlflow")
	if !caveats {
		report["overall_logical_status"] = "sound"
	}
	report["formal_checks"] = f.checkControlFlow()
	for _, field := range []string{"go_provenance", "return_formula", "intended_property", "omitted_constructs"} {
		if value, exists := f.parsed[field]; exists {
			report[field] = value
		}
	}
	if f.reportAdjust != nil {
		f.reportAdjust(report)
	}
	return report, !f.submitNode("synthesize-report", report)
}

func (f *logicEvidenceFixture) submitIntake() {
	f.t.Helper()
	intake := logicAuditIntake("controlflow")
	intake["target_function"] = f.intakeTarget
	if f.intakeFile != "" {
		intake["target_source_file"] = f.intakeFile
	}
	if f.intakeReceiver != "" {
		intake["target_receiver"] = f.intakeReceiver
	}
	advanceLogicAudit(f.t, f.root, f.sid, "intake", intake, "parse-controlflow")
}

func (f *logicEvidenceFixture) checkControlFlow() []any {
	f.t.Helper()
	var receipts []any
	if f.extraction != nil {
		receipts = append(receipts, logicEvidenceReceipt("extract_go_controlflow.sh", f.target, f.extraction))
	}
	checked := f.script("check_controlflow.sh", f.payload)
	receipts = append(receipts, logicEvidenceReceipt("check_controlflow.sh", f.target, checked))
	if _, planned := f.parsed["property_equivalence_checks"]; planned {
		eq := f.script("check_equivalence.sh", f.equivalence)
		receipts = append(receipts, logicEvidenceReceipt("check_equivalence.sh", "return spec", eq))
	}
	advanceLogicAudit(f.t, f.root, f.sid, "check-controlflow", map[string]any{
		"function_name": f.target, "logical": true, "issues": []any{}, "suggested_rewrites": []any{},
	}, "synthesize-report")
	return receipts
}

func (f *logicEvidenceFixture) submitNode(node string, result any) bool {
	f.t.Helper()
	code, _, stderr := run(f.t, "next", "formal-logic-audit", "--session", f.sid,
		"--from", node, "--result", recallJSON(f.t, result), "--root", f.root, "--json")
	if code != 0 && code != 6 {
		f.t.Fatalf("submit %s: exit=%d: %s", node, code, stderr)
	}
	if code != 0 {
		f.t.Log(stderr)
	}
	return code == 0
}

func logicEvidenceReceipt(script, target string, result map[string]any) map[string]any {
	return map[string]any{"script": script, "target": target, "passed": true, "summary": "Recorded fixture result",
		"model_digest": result["model_digest"], "solver_binary_sha256": result["solver_binary_sha256"]}
}

func (f *logicEvidenceFixture) verifyAndFinish(report map[string]any, wantErr string) {
	f.t.Helper()
	artifact := filepath.Join(f.t.TempDir(), "report.json")
	writeLogicAuditFile(f.t, artifact, recallJSON(f.t, report))
	env := decodeEnvelopeMap(f.t, mustRunOK(f.t, "verify", "--session", f.sid, "--artifact", artifact, "--root", f.root, "--json"))
	record := env["data"].(map[string]any)["record"].(map[string]any)
	if record["passed"] != (wantErr == "") || (wantErr != "" && !strings.Contains(recallJSON(f.t, record["errors"]), wantErr)) {
		f.t.Fatalf("verify = %+v, expected error containing %q", record, wantErr)
	}
	var restore func()
	if f.afterVerify != nil {
		restore = f.afterVerify()
	}
	code, _, stderr := run(f.t, "finish", "--session", f.sid, "--root", f.root, "--json")
	wantCode := 0
	if wantErr != "" || f.afterVerify != nil {
		wantCode = 4
	}
	if code != wantCode {
		f.t.Fatalf("finish exit=%d, want %d: %s", code, wantCode, stderr)
	}
	if restore != nil {
		restore()
		mustRunOK(f.t, "finish", "--session", f.sid, "--root", f.root, "--json")
	}
}

func writeLogicAuditFile(t *testing.T, path, source string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
}
