package cli

import (
	"bytes"
	"encoding/json"
	"testing"
	"testing/quick"
)

// TestPropertyRunAlwaysAnswersWithACode checks that no invocation can make
// the CLI answer with something outside the taxonomy.
//
// The exit code is the contract a caller branches on, so every path — an
// unknown command, a malformed flag, a missing argument — has to land on
// one of the eight codes.
func TestPropertyRunAlwaysAnswersWithACode(t *testing.T) {
	property := func(args []string) bool {
		code, _, _ := runArgs(args)
		return code >= 0 && code <= 8
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyJSONRepliesAreEnvelopes checks that a --json invocation
// always answers with an envelope, and never with a page of text.
//
// A caller that asked for JSON parses what it gets; a reply that is not an
// envelope is a broken contract even when the command itself succeeded.
// Help is included: a help request in JSON mode answers with the
// description of the command, not with Cobra's page of text.
func TestPropertyJSONRepliesAreEnvelopes(t *testing.T) {
	property := func(args []string) bool {
		if !jsonRequested(args) {
			return true
		}
		code, stdout, stderr := runArgs(args)
		if code == 0 {
			return isEnvelope(stdout.Bytes())
		}
		return stdout.Len() == 0 && isEnvelope(stderr.Bytes())
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyTheSeparatorEndsTheCLIFlags checks that an argument after the
// -- separator is the command's own, not the CLI's.
//
// A script's arguments must not be read as the CLI's flags: `script skill
// name -- --version` passes --version to the script.
func TestPropertyTheSeparatorEndsTheCLIFlags(t *testing.T) {
	property := func(args []string) bool {
		separator := -1
		for i, arg := range args {
			if arg == "--" {
				separator = i
				break
			}
		}
		if separator < 0 {
			return true
		}
		scanned := scan(args, globalValueFlags)
		return !scanned.json && !scanned.version && !scanned.help
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyFailuresAreReportedOnStderr checks that a failure never
// reaches stdout.
//
// A caller pipes stdout somewhere; a failure written there would be read as
// the command's answer.
func TestPropertyFailuresAreReportedOnStderr(t *testing.T) {
	property := func(args []string) bool {
		code, stdout, stderr := runArgs(args)
		if code == 0 {
			return true
		}
		if jsonRequested(args) {
			return stdout.Len() == 0
		}
		return stderr.Len() > 0
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyTheCommandNameIsAlwaysReported checks that a failure names
// the command it belongs to.
//
// An envelope that says nothing about what failed is of little use to the
// caller reading it.
func TestPropertyTheCommandNameIsAlwaysReported(t *testing.T) {
	property := func(args []string) bool {
		code, _, stderr := runArgs(args)
		if code == 0 || !jsonRequested(args) {
			return true
		}
		var envelope map[string]any
		if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
			return false
		}
		name, present := envelope["command"].(string)
		if !present || name == "" {
			return false
		}
		return envelope["ok"] == false
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

// runArgs executes the CLI with args and returns the exit code and streams.
func runArgs(args []string) (int, *bytes.Buffer, *bytes.Buffer) {
	var stdout, stderr bytes.Buffer
	code := Run(args, &stdout, &stderr)
	return code, &stdout, &stderr
}

// jsonRequested reports whether an invocation asked for JSON.
//
// It reads the arguments the way the CLI reads them, so a flag written as
// --json=true counts, and an argument after the -- separator does not.
func jsonRequested(args []string) bool {
	return scan(args, globalValueFlags).json
}

// isEnvelope reports whether raw is a protocol envelope.
func isEnvelope(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	var envelope map[string]any
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return false
	}
	_, hasProtocol := envelope["protocol_version"]
	_, hasCommand := envelope["command"]
	_, hasOK := envelope["ok"]
	_, hasData := envelope["data"]
	return hasProtocol && hasCommand && hasOK && hasData
}
