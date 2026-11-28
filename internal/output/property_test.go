package output

import (
	"bytes"
	"encoding/json"
	"testing"
	"testing/quick"
)

// TestPropertySuccessEnvelopeIsWellFormed checks that a successful reply is
// always a JSON envelope with the versioned keys.
//
// The key set is the protocol: a caller that reads protocol_version,
// command, ok and data can read every reply, whatever the command.
func TestPropertySuccessEnvelopeIsWellFormed(t *testing.T) {
	property := func(command string, data map[string]string, sessionID string, revision int64) bool {
		var out, errOut bytes.Buffer
		printer := NewPrinter(&out, &errOut, true)
		payload := map[string]any{}
		for key, value := range data {
			payload[key] = value
		}
		err := printer.OK(command, Result{
			SessionID:       sessionID,
			SessionRevision: revision,
			Data:            payload,
		})
		if err != nil {
			return false
		}
		return wellFormed(out.Bytes(), command, true)
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyFailureEnvelopeIsWellFormed checks that a failure is always a
// JSON envelope carrying the code and kind it was given.
func TestPropertyFailureEnvelopeIsWellFormed(t *testing.T) {
	property := func(command string, code int, kind string, message string) bool {
		var out, errOut bytes.Buffer
		printer := NewPrinter(&out, &errOut, true)
		if err := printer.Fail(command, code, kind, message); err != nil {
			return false
		}
		if out.Len() != 0 {
			return false
		}
		return wellFormed(errOut.Bytes(), command, false)
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyTextModeNeverWritesAnEnvelope checks that the human rendering
// is not mistaken for a protocol reply.
//
// The two modes write to the same stream and a caller pipes stdout
// somewhere; an accidental envelope in text mode would be read as data.
func TestPropertyTextModeNeverWritesAnEnvelope(t *testing.T) {
	property := func(text string, data map[string]string) bool {
		var out, errOut bytes.Buffer
		printer := NewPrinter(&out, &errOut, false)
		payload := map[string]any{}
		for key, value := range data {
			payload[key] = value
		}
		if err := printer.OK("property", Result{Data: payload, Text: text}); err != nil {
			return false
		}
		var decoded map[string]any
		if json.Unmarshal(out.Bytes(), &decoded) != nil {
			return true
		}
		_, isEnvelope := decoded["protocol_version"]
		return !isEnvelope
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

// wellFormed reports whether raw is an envelope for the given command.
func wellFormed(raw []byte, command string, ok bool) bool {
	var envelope map[string]any
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return false
	}
	if envelope["protocol_version"] != ProtocolVersion {
		return false
	}
	if envelope["command"] != command {
		return false
	}
	if envelope["ok"] != ok {
		return false
	}
	if _, present := envelope["data"]; !present {
		return false
	}
	return ok || failureIsWellFormed(envelope)
}

// failureIsWellFormed reports whether an envelope carries a failure body.
func failureIsWellFormed(envelope map[string]any) bool {
	failure, isObject := envelope["error"].(map[string]any)
	if !isObject {
		return false
	}
	_, hasCode := failure["code"]
	_, hasKind := failure["kind"]
	return hasCode && hasKind
}
