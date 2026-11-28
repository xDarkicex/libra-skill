package output

import (
	"bytes"
	"encoding/json"
	"testing"
	"unicode/utf8"
)

// FuzzEnvelope checks that a reply is always a well-formed envelope,
// whatever payload it carries.
func FuzzEnvelope(f *testing.F) {
	f.Add("scan", int64(1), true)
	f.Add("", int64(0), false)
	f.Add("é中文", int64(-1), true)

	f.Fuzz(func(t *testing.T, name string, revision int64, indexed bool) {
		var out, errOut bytes.Buffer
		printer := NewPrinter(&out, &errOut, true)
		data := map[string]any{
			"name":    name,
			"indexed": indexed,
		}
		err := printer.OK("fuzz", Result{
			SessionID:       name,
			SessionRevision: revision,
			Data:            data,
		})
		if err != nil {
			t.Fatalf("OK: %v", err)
		}
		checkEnvelope(t, out.Bytes(), "fuzz", name)
	})
}

// FuzzFailureEnvelope checks that a failure is always a well-formed
// envelope carrying the code and kind it was given.
func FuzzFailureEnvelope(f *testing.F) {
	f.Add("script", 5, "refused", "script is not trusted")
	f.Add("", 0, "", "")

	f.Fuzz(func(t *testing.T, command string, code int, kind string, message string) {
		var out, errOut bytes.Buffer
		printer := NewPrinter(&out, &errOut, true)
		if err := printer.Fail(command, code, kind, message); err != nil {
			t.Fatalf("Fail: %v", err)
		}
		if out.Len() != 0 {
			t.Fatalf("stdout = %q, want empty", out.String())
		}
		checkFailure(t, errOut.Bytes(), command, code, kind, message)
	})
}

// checkEnvelope checks a successful envelope and its payload.
func checkEnvelope(t *testing.T, raw []byte, command string, name string) {
	t.Helper()
	envelope := decode(t, raw)
	if envelope["protocol_version"] != ProtocolVersion {
		t.Fatalf("protocol_version = %v, want %q", envelope["protocol_version"], ProtocolVersion)
	}
	if envelope["command"] != command {
		t.Fatalf("command = %v, want %q", envelope["command"], command)
	}
	if envelope["ok"] != true {
		t.Fatalf("ok = %v, want true", envelope["ok"])
	}
	payload, isObject := envelope["data"].(map[string]any)
	if !isObject {
		t.Fatalf("data = %v, want an object", envelope["data"])
	}
	if _, isString := payload["name"].(string); !isString {
		t.Fatalf("data.name = %v, want a string", payload["name"])
	}
	// JSON carries valid UTF-8 exactly and replaces the bytes that are not
	// valid UTF-8 with the replacement character, so the round trip is
	// exact only for the strings a document may contain.
	if utf8.ValidString(name) && payload["name"] != name {
		t.Fatalf("data.name = %v, want %q", payload["name"], name)
	}
}

// checkFailure checks a failure envelope and its body.
func checkFailure(t *testing.T, raw []byte, command string, code int, kind string, message string) {
	t.Helper()
	envelope := decode(t, raw)
	if envelope["ok"] != false {
		t.Fatalf("ok = %v, want false", envelope["ok"])
	}
	failure, isObject := envelope["error"].(map[string]any)
	if !isObject {
		t.Fatalf("error = %v, want an object", envelope["error"])
	}
	checkFailureBody(t, failure, code, kind, message)
	if command == "" || !utf8.ValidString(command) {
		return
	}
	if envelope["command"] != command {
		t.Fatalf("command = %v, want %q", envelope["command"], command)
	}
}

// checkFailureBody checks the body of a failure envelope.
func checkFailureBody(t *testing.T, failure map[string]any, code int, kind string, message string) {
	t.Helper()
	if failure["code"] != float64(code) {
		t.Fatalf("error.code = %v, want %d", failure["code"], code)
	}
	if failure["kind"] != kind && utf8.ValidString(kind) {
		t.Fatalf("error.kind = %v, want %q", failure["kind"], kind)
	}
	if failure["message"] != message && utf8.ValidString(message) {
		t.Fatalf("error.message = %v, want %q", failure["message"], message)
	}
}

// decode decodes an envelope into a generic map.
func decode(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var envelope map[string]any
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("envelope is not JSON: %v", err)
	}
	return envelope
}
