package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// FuzzRun drives the whole command tree with arbitrary arguments.
//
// The CLI is a process boundary that agent callers hit with whatever they
// like, so the invariant that matters is that no argument vector can make it
// crash, hang, or answer outside the exit taxonomy.
func FuzzRun(f *testing.F) {
	f.Add("version")
	f.Add("capabilities\x00--json")
	f.Add("nope\x00--json")
	f.Add("node")
	f.Add("node\x00list")
	f.Add("commit\x00my-skill\x00--base\x003")
	f.Add("--json")
	f.Add("--root")
	f.Add("--\x00--json")
	f.Add("script\x00my-skill\x00parse-log\x00--\x00--verbose")
	f.Add("\x00--json")
	f.Add("--json=true\x00version")
	f.Add("next\x00my-skill\x00--session\x00s\x00--from\x00n")
	f.Add("")

	f.Fuzz(func(t *testing.T, raw string) {
		args := splitArgs(raw)
		var stdout, stderr bytes.Buffer
		code := Run(args, &stdout, &stderr)
		if code < 0 || code > 8 {
			t.Fatalf("exit code = %d, want a code in the taxonomy", code)
		}
		if code == 0 && stdout.Len() == 0 && stderr.Len() == 0 {
			t.Fatal("a successful invocation must say something")
		}
	})
}

// FuzzRunJSONEnvelope drives the tree with arbitrary arguments and checks
// the shape of the reply a JSON caller receives.
//
// Both answers are checked: a successful invocation answers with an
// envelope on stdout, and a failed one answers with an envelope on stderr.
// A JSON caller never receives anything else.
func FuzzRunJSONEnvelope(f *testing.F) {
	f.Add("version\x00--json")
	f.Add("capabilities\x00--json")
	f.Add("nope\x00--json")
	f.Add("commit\x00my-skill\x00--json")
	f.Add("--json\x00--help")
	f.Add("--json=true\x00version")
	f.Add("--help\x00--json")
	f.Add("script\x00my-skill\x00parse-log\x00--\x00--version")
	f.Add("")

	f.Fuzz(func(t *testing.T, raw string) {
		args := splitArgs(raw)
		if !jsonRequested(args) {
			return
		}
		var stdout, stderr bytes.Buffer
		code := Run(args, &stdout, &stderr)
		if code == 0 {
			checkSuccessEnvelope(t, stdout.Bytes())
			return
		}
		checkFailureEnvelope(t, stdout.Bytes(), stderr.Bytes(), code)
	})
}

// checkSuccessEnvelope checks the reply a successful JSON invocation gives.
func checkSuccessEnvelope(t *testing.T, stdout []byte) {
	t.Helper()
	if len(stdout) == 0 {
		t.Fatal("stdout is empty, want an envelope")
	}
	var envelope map[string]any
	if err := json.Unmarshal(stdout, &envelope); err != nil {
		t.Fatalf("stdout is not an envelope: %v", err)
	}
	if envelope["ok"] != true {
		t.Fatalf("ok = %v, want true", envelope["ok"])
	}
	if envelope["protocol_version"] != "1" {
		t.Fatalf("protocol_version = %v, want %q", envelope["protocol_version"], "1")
	}
	if name, present := envelope["command"].(string); !present || name == "" {
		t.Fatalf("command = %v, want the command that answered", envelope["command"])
	}
}

// checkFailureEnvelope checks the failure reply a JSON caller receives.
func checkFailureEnvelope(t *testing.T, stdout, stderr []byte, code int) {
	t.Helper()
	if len(stdout) != 0 {
		t.Fatalf("stdout = %q, want a failure to stay on stderr", stdout)
	}
	var envelope map[string]any
	if err := json.Unmarshal(stderr, &envelope); err != nil {
		t.Fatalf("stderr is not an envelope: %v", err)
	}
	if envelope["ok"] != false {
		t.Fatalf("ok = %v, want false", envelope["ok"])
	}
	if envelope["protocol_version"] != "1" {
		t.Fatalf("protocol_version = %v, want %q", envelope["protocol_version"], "1")
	}
	if name, present := envelope["command"].(string); !present || name == "" {
		t.Fatalf("command = %v, want the command that failed", envelope["command"])
	}
	failure, isObject := envelope["error"].(map[string]any)
	if !isObject {
		t.Fatalf("error = %v, want an object", envelope["error"])
	}
	if failure["code"] != float64(code) {
		t.Fatalf("error.code = %v, want %d", failure["code"], code)
	}
}

// splitArgs turns a fuzzed string into an argument vector.
//
// The separator is NUL, so an argument may contain spaces, newlines and
// quotes without changing the shape of the vector.
func splitArgs(raw string) []string {
	if raw == "" {
		return nil
	}
	return strings.Split(raw, "\x00")
}
