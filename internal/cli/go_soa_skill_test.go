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
)

const goSOAClean = "package sample\ntype Rows struct{ X, Y []int }\n"
const goSOADirty = "package sample\ntype Row struct{ X, Y int }\nvar rows []Row\n"

func TestGoSOASkillWorkflow(t *testing.T) {
	buildGoSOAChecker(t)
	root := publishGoSOASkill(t)
	t.Run("requires a recorded check", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "rows.go")
		writeFixtureFile(t, file, goSOAClean)
		s := startGoSOA(t, root, file, "ast")
		s.advance(t, emptyGoSOAScan())
		sources := []any{map[string]any{"path": file, "sha256": fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(goSOAClean)))}}
		artifact := s.submit(t, sources)
		s.verify(t, artifact, false, "missing recorded")
		s.finishBlocked(t)
	})
	t.Run("rejects checker exit 2", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "rows.go")
		writeFixtureFile(t, file, goSOADirty)
		s := startGoSOA(t, root, file, "ast")
		scan := s.check(t, 2)
		s.advance(t, scan)
		artifact := s.submit(t, scan["sources"])
		s.verify(t, artifact, false, "did not establish")
		s.finishBlocked(t)
	})
	t.Run("rejects edits after a passing check", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "rows.go")
		writeFixtureFile(t, file, goSOAClean)
		s := startGoSOA(t, root, file, "ast")
		s.advance(t, s.check(t, 0))
		result := s.check(t, 0)
		writeFixtureFile(t, file, goSOAClean+"// modified after the receipt\n")
		artifact := s.submit(t, result["sources"])
		s.verify(t, artifact, false, "has changed")
		s.finishBlocked(t)
	})
	t.Run("passes after refactor and recheck", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "rows.go")
		writeFixtureFile(t, file, goSOADirty)
		s := startGoSOA(t, root, file, "ast")
		s.advance(t, s.check(t, 2))
		writeFixtureFile(t, file, goSOAClean)
		final := s.check(t, 0)
		testGoSOAFixture(t, file)
		artifact := s.submit(t, final["sources"])
		s.verify(t, artifact, true, "")
		writeFixtureFile(t, file, goSOAClean+"// modified after verification\n")
		s.finishBlocked(t)
		writeFixtureFile(t, file, goSOAClean)
		mustRunOK(t, "finish", "--session", s.id, "--root", root, "--json")
	})
	t.Run("finish rechecks recursive package membership", func(t *testing.T) {
		dir := t.TempDir()
		writeFixtureFile(t, filepath.Join(dir, "go.mod"), "module example.test/rows\n\ngo 1.25\n")
		writeFixtureFile(t, filepath.Join(dir, "rows.go"), goSOAClean)
		s := startGoSOA(t, root, dir+"/...", "typed")
		s.advance(t, s.check(t, 0))
		artifact := s.submit(t, s.check(t, 0)["sources"])
		s.verify(t, artifact, true, "")
		writeFixtureFile(t, filepath.Join(dir, "new", "rows.go"), goSOADirty)
		s.finishBlocked(t)
		s.verify(t, artifact, false, "has changed")
	})
}

func buildGoSOAChecker(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	cmd := exec.Command("go", "build", "-o", filepath.Join(bin, "gosoa"), ".")
	cmd.Dir = filepath.Join("..", "..", "skills", "go-soa", "tools", "gosoa")
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build gosoa: %v\n%s", err, output)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func publishGoSOASkill(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	manifest := filepath.Join("..", "..", "skills", "go-soa", "skill.yaml")
	mustRunOK(t, "ingest", "go-soa", manifest, "--format", "skill-yaml", "--root", root, "--json")
	mustRunOK(t, "validate", "go-soa", "--root", root, "--json")
	mustRunOK(t, "commit", "go-soa", "--base", "0", "--version", "1.0.0", "--root", root, "--json")
	mustRunOK(t, "trust", "go-soa", "check_soa.sh", "--root", root, "--json")
	catalog := mustRunJSONData(t, "query", "go-soa", "--root", root, "--collection", "anti_patterns", "--json")
	if catalog["count"] != float64(9) {
		t.Fatalf("anti_patterns: %v", catalog)
	}
	for _, code := range []string{"AOS_GENERIC", "UNTYPED_CONTAINER", "HOT_LOOP_AOS", "DTO_ESCAPE"} {
		row := mustRunJSONData(t, "query", "go-soa", "--root", root, "--collection", "anti_patterns",
			"--where", fmt.Sprintf(`{"code":%q}`, code), "--json")
		if row["count"] != float64(1) {
			t.Fatalf("missing %s catalog entry: %v", code, row)
		}
	}
	return root
}

type goSOASession struct {
	root, id, requestPath string
	request               map[string]any
}

func startGoSOA(t *testing.T, root, target, mode string) goSOASession {
	t.Helper()
	started := mustRunJSONEnvelope(t, "start", "go-soa", "--root", root, "--json")
	assertGitReadmeNode(t, started["data"].(map[string]any), "intake")
	s := goSOASession{
		root: root, id: mustStringField(t, started, "session_id"), requestPath: filepath.Join(t.TempDir(), "request.json"),
		request: map[string]any{"paths": []string{target}, "mode": mode, "strict_layout": false, "strict_tests": false},
	}
	writeJSONFile(t, s.requestPath, s.request)
	return s
}

func (s goSOASession) check(t *testing.T, want int) map[string]any {
	t.Helper()
	code, stdout, stderr := run(t, "script", "go-soa", "check_soa.sh", "--session", s.id, "--root", s.root,
		"--json", "--", "--input", s.requestPath)
	if (want == 0 && code != 0) || (want == 2 && code != 1) {
		t.Fatalf("script envelope exit=%d, expected child exit %d: %s\n%s", code, want, stdout, stderr)
	}
	var envelope struct {
		Data struct {
			ExitCode int    `json:"exit_code"`
			Stdout   string `json:"stdout"`
		} `json:"data"`
	}
	raw := stdout
	if want != 0 {
		raw = stderr
	}
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil || envelope.Data.ExitCode != want {
		t.Fatalf("script result exit=%d, want %d: %v\n%s\n%s", envelope.Data.ExitCode, want, err, stdout, stderr)
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(envelope.Data.Stdout), &report); err != nil || report["ok"] != (want == 0) {
		t.Fatalf("checker report: %v\n%s", err, envelope.Data.Stdout)
	}
	return report
}

func testGoSOAFixture(t *testing.T, file string) {
	t.Helper()
	cmd := exec.Command("go", "test", filepath.Base(file))
	cmd.Dir = filepath.Dir(file)
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("test refactored source: %v\n%s", err, output)
	}
}

func emptyGoSOAScan() map[string]any {
	return map[string]any{"violations": []any{}, "suggested_rewrites": []any{}}
}

func (s goSOASession) advance(t *testing.T, scan map[string]any) {
	t.Helper()
	assertGitReadmeNode(t, s.next(t, "intake", map[string]any{
		"mode": "refactor", "check": s.request, "violations": scan["violations"], "suggested_rewrites": scan["suggested_rewrites"],
	}), "refactor")
	assertGitReadmeNode(t, s.next(t, "refactor", map[string]any{
		"changes": []string{}, "unresolved": []string{},
	}), "verify")
}

func (s goSOASession) next(t *testing.T, node string, result any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	return mustRunJSONData(t, "next", "go-soa", "--session", s.id, "--from", node, "--result", string(raw), "--root", s.root, "--json")
}

func (s goSOASession) submit(t *testing.T, sources any) string {
	t.Helper()
	report := map[string]any{
		"mode": "refactor", "check": s.request, "verdict": "pass",
		"summary": "Clean Go columns.", "go_test": "pass", "sources": sources,
		"formal_checks": []map[string]any{{"script": "check_soa.sh", "target": "go-source", "passed": true}},
	}
	result := s.next(t, "verify", report)
	if result["status"] != "ready_to_finish" {
		t.Fatalf("terminal result=%v", result)
	}
	artifact := filepath.Join(t.TempDir(), "report.json")
	writeJSONFile(t, artifact, report)
	return artifact
}

func (s goSOASession) verify(t *testing.T, artifact string, passed bool, message string) {
	t.Helper()
	result := mustRunJSONData(t, "verify", "--session", s.id, "--artifact", artifact, "--root", s.root, "--json")
	record := result["record"].(map[string]any)
	if record["passed"] != passed || !strings.Contains(fmt.Sprint(record["errors"]), message) {
		t.Fatalf("verification = %v, want passed=%v error including %q", record, passed, message)
	}
}

func (s goSOASession) finishBlocked(t *testing.T) {
	t.Helper()
	if code, out, stderr := run(t, "finish", "--session", s.id, "--root", s.root, "--json"); code != 4 {
		t.Fatalf("finish exit=%d want 4: %s\n%s", code, out, stderr)
	}
}
