package output

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestOKWritesTheVersionedEnvelope(t *testing.T) {
	var out, errOut bytes.Buffer
	printer := NewPrinter(&out, &errOut, true)
	if err := printer.OK("next", Result{
		SessionID:       "01JQ8X",
		SessionRevision: 4,
		Data:            map[string]any{"node": "scan"},
	}); err != nil {
		t.Fatalf("OK: %v", err)
	}
	if errOut.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", errOut.String())
	}

	envelope := decodeEnvelope(t, out.Bytes())
	if envelope["protocol_version"] != ProtocolVersion {
		t.Fatalf("protocol_version = %v, want %q", envelope["protocol_version"], ProtocolVersion)
	}
	if envelope["command"] != "next" {
		t.Fatalf("command = %v, want %q", envelope["command"], "next")
	}
	if envelope["ok"] != true {
		t.Fatalf("ok = %v, want true", envelope["ok"])
	}
	if envelope["session_id"] != "01JQ8X" {
		t.Fatalf("session_id = %v, want %q", envelope["session_id"], "01JQ8X")
	}
	if envelope["session_revision"] != float64(4) {
		t.Fatalf("session_revision = %v, want 4", envelope["session_revision"])
	}
	if _, present := envelope["error"]; present {
		t.Fatal("a successful envelope carries no error")
	}
}

func TestOKCarriesThePayload(t *testing.T) {
	var out, errOut bytes.Buffer
	printer := NewPrinter(&out, &errOut, true)
	if err := printer.OK("next", Result{Data: map[string]any{"node": "scan"}}); err != nil {
		t.Fatalf("OK: %v", err)
	}

	envelope := decodeEnvelope(t, out.Bytes())
	data, ok := envelope["data"].(map[string]any)
	if !ok {
		t.Fatalf("data = %v, want an object", envelope["data"])
	}
	if data["node"] != "scan" {
		t.Fatalf("data.node = %v, want %q", data["node"], "scan")
	}
}

// decodeEnvelope decodes an envelope into a generic map.
func decodeEnvelope(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var envelope map[string]any
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	return envelope
}

func TestOKOmitsSessionFieldsWithoutASession(t *testing.T) {
	var out, errOut bytes.Buffer
	printer := NewPrinter(&out, &errOut, true)
	if err := printer.OK("list", Result{}); err != nil {
		t.Fatalf("OK: %v", err)
	}

	var envelope map[string]any
	if err := json.Unmarshal(out.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if _, present := envelope["session_id"]; present {
		t.Fatal("a sessionless envelope carries no session_id")
	}
	data, ok := envelope["data"].(map[string]any)
	if !ok || len(data) != 0 {
		t.Fatalf("data = %v, want an empty object", envelope["data"])
	}
}

func TestFailWritesTheErrorEnvelopeToStderr(t *testing.T) {
	var out, errOut bytes.Buffer
	printer := NewPrinter(&out, &errOut, true)
	if err := printer.Fail("script", 5, "refused", "script is not trusted"); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", out.String())
	}

	var envelope map[string]any
	if err := json.Unmarshal(errOut.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if envelope["ok"] != false {
		t.Fatalf("ok = %v, want false", envelope["ok"])
	}
	failure, ok := envelope["error"].(map[string]any)
	if !ok {
		t.Fatalf("error = %v, want an object", envelope["error"])
	}
	if failure["code"] != float64(5) {
		t.Fatalf("error.code = %v, want 5", failure["code"])
	}
	if failure["kind"] != "refused" {
		t.Fatalf("error.kind = %v, want %q", failure["kind"], "refused")
	}
	if failure["message"] != "script is not trusted" {
		t.Fatalf("error.message = %v", failure["message"])
	}
}

func TestTextModeWritesTheRendering(t *testing.T) {
	var out, errOut bytes.Buffer
	printer := NewPrinter(&out, &errOut, false)
	if err := printer.OK("version", Result{Text: "libra-skill dev"}); err != nil {
		t.Fatalf("OK: %v", err)
	}
	if got := out.String(); got != "libra-skill dev\n" {
		t.Fatalf("stdout = %q, want %q", got, "libra-skill dev\n")
	}
}

func TestTextModeFallsBackToTheData(t *testing.T) {
	var out, errOut bytes.Buffer
	printer := NewPrinter(&out, &errOut, false)
	if err := printer.OK("list", Result{Data: map[string]any{"count": 0}}); err != nil {
		t.Fatalf("OK: %v", err)
	}
	if !strings.Contains(out.String(), "\"count\": 0") {
		t.Fatalf("stdout = %q, want the rendered data", out.String())
	}
}

func TestTextModeWritesTheFailureKind(t *testing.T) {
	var out, errOut bytes.Buffer
	printer := NewPrinter(&out, &errOut, false)
	if err := printer.Fail("next", 4, "conflict", "revision mismatch"); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	if got := errOut.String(); got != "conflict: revision mismatch\n" {
		t.Fatalf("stderr = %q", got)
	}
}

func TestJSONOutputDoesNotHTMLEscapeAngleBrackets(t *testing.T) {
	var out, errOut bytes.Buffer
	printer := NewPrinter(&out, &errOut, true)
	if err := printer.OK("start", Result{Data: map[string]any{"hint": "a -> b <id> & c"}}); err != nil {
		t.Fatalf("OK: %v", err)
	}
	raw := out.String()
	if strings.Contains(raw, `\u003c`) || strings.Contains(raw, `\u003e`) || strings.Contains(raw, `\u0026`) {
		t.Fatalf("JSON output HTML-escaped angle brackets/ampersand: %s", raw)
	}
	if !strings.Contains(raw, `"a -> b <id> & c"`) {
		t.Fatalf("JSON output missing literal string: %s", raw)
	}
}
