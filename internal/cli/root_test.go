package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// run executes the CLI with args and returns the exit code and the two
// streams.
func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestVersionCommandSucceeds(t *testing.T) {
	code, stdout, stderr := run(t, "version")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stdout, "libra-skill") {
		t.Fatalf("stdout = %q, want the build identity", stdout)
	}
}

func TestVersionCommandEmitsTheEnvelope(t *testing.T) {
	code, stdout, _ := run(t, "version", "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if envelope["command"] != "version" {
		t.Fatalf("command = %v, want %q", envelope["command"], "version")
	}
	if envelope["ok"] != true {
		t.Fatalf("ok = %v, want true", envelope["ok"])
	}
	if envelope["protocol_version"] != "1" {
		t.Fatalf("protocol_version = %v, want %q", envelope["protocol_version"], "1")
	}
}

func TestUnknownCommandIsAUsageError(t *testing.T) {
	code, _, stderr := run(t, "nope")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(stderr, "usage") {
		t.Fatalf("stderr = %q, want a usage failure", stderr)
	}
}

func TestUnknownCommandEmitsTheErrorEnvelope(t *testing.T) {
	code, stdout, stderr := run(t, "nope", "--json")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if envelope["ok"] != false {
		t.Fatalf("ok = %v, want false", envelope["ok"])
	}
	if envelope["command"] != "nope" {
		t.Fatalf("command = %v, want %q", envelope["command"], "nope")
	}
	failure, ok := envelope["error"].(map[string]any)
	if !ok {
		t.Fatalf("error = %v, want an object", envelope["error"])
	}
	if failure["code"] != float64(2) {
		t.Fatalf("error.code = %v, want 2", failure["code"])
	}
	if failure["kind"] != "usage" {
		t.Fatalf("error.kind = %v, want %q", failure["kind"], "usage")
	}
}

func TestUnknownFlagNamesTheCommand(t *testing.T) {
	code, _, stderr := run(t, "commit", "--bogus", "--json")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if envelope["command"] != "commit" {
		t.Fatalf("command = %v, want %q", envelope["command"], "commit")
	}
}

func TestVersionFlagEmitsTheEnvelope(t *testing.T) {
	code, stdout, stderr := run(t, "--version", "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if envelope["command"] != "version" {
		t.Fatalf("command = %v, want %q", envelope["command"], "version")
	}
	if envelope["ok"] != true {
		t.Fatalf("ok = %v, want true", envelope["ok"])
	}
	data, ok := envelope["data"].(map[string]any)
	if !ok {
		t.Fatalf("data = %v, want an object", envelope["data"])
	}
	if data["version"] != buildVersion() {
		t.Fatalf("version = %v, want %q", data["version"], buildVersion())
	}
}

func TestVersionFlagPrintsText(t *testing.T) {
	code, stdout, _ := run(t, "--version")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if !strings.Contains(stdout, "libra-skill") {
		t.Fatalf("stdout = %q, want the build identity", stdout)
	}
}

func TestJSONHelpFlagEmitsAnEnvelope(t *testing.T) {
	code, stdout, stderr := run(t, "--json", "--help")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
		t.Fatalf("stdout is not an envelope: %v", err)
	}
	if envelope["ok"] != true {
		t.Fatalf("ok = %v, want true", envelope["ok"])
	}
	data, ok := envelope["data"].(map[string]any)
	if !ok {
		t.Fatalf("data = %v, want an object", envelope["data"])
	}
	if _, present := data["commands"]; !present {
		t.Fatalf("data = %v, want the command surface", data)
	}
}

func TestJSONHelpFlagDescribesTheCommand(t *testing.T) {
	code, stdout, stderr := run(t, "list", "--json", "--help")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
		t.Fatalf("stdout is not an envelope: %v", err)
	}
	if envelope["command"] != "list" {
		t.Fatalf("command = %v, want %q", envelope["command"], "list")
	}
	data, ok := envelope["data"].(map[string]any)
	if !ok {
		t.Fatalf("data = %v, want an object", envelope["data"])
	}
	if data["path"] != "libra-skill list" {
		t.Fatalf("path = %v, want %q", data["path"], "libra-skill list")
	}
}

func TestJSONHelpCommandDescribesTheCommand(t *testing.T) {
	code, stdout, stderr := run(t, "--json", "help", "show")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
		t.Fatalf("stdout is not an envelope: %v", err)
	}
	if envelope["command"] != "show" {
		t.Fatalf("command = %v, want %q", envelope["command"], "show")
	}
}

func TestJSONHelpCommandRejectsAnUnknownCommand(t *testing.T) {
	code, _, stderr := run(t, "--json", "help", "nope")
	if code != 3 {
		t.Fatalf("exit code = %d, want 3", code)
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
		t.Fatalf("stderr is not an envelope: %v", err)
	}
	if envelope["ok"] != false {
		t.Fatalf("ok = %v, want false", envelope["ok"])
	}
}

func TestHelpFlagPrintsTextWithoutJSON(t *testing.T) {
	code, stdout, _ := run(t, "--help")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if !strings.Contains(stdout, "Usage:") {
		t.Fatalf("stdout = %q, want the usage text", stdout)
	}
}

func TestArgumentsAfterTheSeparatorAreNotCLIFlags(t *testing.T) {
	// A script's own arguments must not be read as the CLI's flags.
	code, stdout, stderr := run(t, "script", "my-skill", "parse-log", "--root", t.TempDir(), "--", "--version")
	if code != 3 {
		t.Fatalf("exit code = %d, want 3 (notfound)", code)
	}
	if strings.Contains(stdout, "libra-skill dev") {
		t.Fatalf("stdout = %q, want the script's arguments left alone", stdout)
	}
	if !strings.Contains(stderr, "notfound") {
		t.Fatalf("stderr = %q, want the script command to run and report missing skill", stderr)
	}
}

func TestJSONEqualsFormIsRecognized(t *testing.T) {
	code, _, stderr := run(t, "--json=true", "nope")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
		t.Fatalf("stderr is not an envelope: %v", err)
	}
	if envelope["command"] != "nope" {
		t.Fatalf("command = %v, want %q", envelope["command"], "nope")
	}
}

func TestGlobalValueFlagsMatchTheRootCommand(t *testing.T) {
	// The raw scan steps over the value of a flag it does not know, so the
	// two lists have to agree.
	cmd := NewRootCmd()
	derived := valueTakingFlags(cmd)
	if len(derived) != len(globalValueFlags) {
		t.Fatalf("value flags = %v, want %v", derived, globalValueFlags)
	}
	for name := range globalValueFlags {
		if !derived[name] {
			t.Fatalf("value flags = %v, want %q among them", derived, name)
		}
	}
}

func TestLeafRejectsExtraArguments(t *testing.T) {
	code, _, stderr := run(t, "list", "extra")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(stderr, "usage") {
		t.Fatalf("stderr = %q, want a usage failure", stderr)
	}
}

func TestMissingRequiredArgumentIsAUsageError(t *testing.T) {
	code, _, stderr := run(t, "show")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(stderr, "requires 1 argument") {
		t.Fatalf("stderr = %q, want the missing-argument failure", stderr)
	}
}

func TestMissingRequiredFlagIsAUsageError(t *testing.T) {
	code, _, stderr := run(t, "commit", "my-skill")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(stderr, "requires --base") {
		t.Fatalf("stderr = %q, want the missing-flag failure", stderr)
	}
}

func TestSuppliedRequiredFlagReachesTheCommand(t *testing.T) {
	code, _, stderr := run(t, "shim", "--skill", "my-skill", "--out", t.TempDir(), "--root", t.TempDir())
	if code != 3 {
		t.Fatalf("exit code = %d, want 3 (notfound) (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stderr, "notfound") {
		t.Fatalf("stderr = %q, want notfound from implemented shim handler", stderr)
	}
}

func TestMatchReturnsZeroMatchesWithExitOK(t *testing.T) {
	code, stdout, stderr := run(t, "match", "--root", t.TempDir(), "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stdout, `"count": 0`) {
		t.Fatalf("stdout = %q, want empty match result", stdout)
	}
}

func TestGroupCommandRequiresASubcommand(t *testing.T) {
	code, _, stderr := run(t, "node")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(stderr, "requires a subcommand") {
		t.Fatalf("stderr = %q, want the missing-subcommand failure", stderr)
	}
}

func TestCapabilitiesReportsTheSurface(t *testing.T) {
	code, stdout, stderr := run(t, "capabilities", "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	data, ok := envelope["data"].(map[string]any)
	if !ok {
		t.Fatalf("data = %v, want an object", envelope["data"])
	}
	if data["protocol_version"] != "1" {
		t.Fatalf("protocol_version = %v, want %q", data["protocol_version"], "1")
	}
	commands, ok := data["commands"].([]any)
	if !ok {
		t.Fatalf("commands = %v, want a list", data["commands"])
	}
	if len(commands) == 0 {
		t.Fatal("commands must not be empty")
	}
	kinds, ok := data["error_kinds"].([]any)
	if !ok || len(kinds) != 9 {
		t.Fatalf("error_kinds = %v, want nine entries", data["error_kinds"])
	}
}

func TestRootFlagSelectsTheStorageRoot(t *testing.T) {
	root := t.TempDir()
	code, stdout, stderr := run(t, "capabilities", "--json", "--root", root)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	quoted, _ := json.Marshal(root)
	if !strings.Contains(stdout, string(quoted)) {
		t.Fatalf("stdout = %q, want the resolved root %q", stdout, root)
	}
}

func TestCapabilitiesReportsArgumentsAndFlags(t *testing.T) {
	byPath := capabilityCommands(t)

	show, found := byPath["libra-skill show"]
	if !found {
		t.Fatal("the report must describe the show command")
	}
	arguments, ok := show["args"].([]any)
	if !ok || len(arguments) != 1 {
		t.Fatalf("show args = %v, want one argument", show["args"])
	}
	argument, ok := arguments[0].(map[string]any)
	if !ok {
		t.Fatalf("argument = %v, want an object", arguments[0])
	}
	if argument["name"] != "skill" || argument["required"] != true {
		t.Fatalf("show argument = %v, want a required skill", argument)
	}
}

func TestCapabilitiesReportsCommandFlags(t *testing.T) {
	byPath := capabilityCommands(t)

	commit, found := byPath["libra-skill commit"]
	if !found {
		t.Fatal("the report must describe the commit command")
	}
	flags, ok := commit["flags"].([]any)
	if !ok {
		t.Fatalf("commit flags = %v, want a list", commit["flags"])
	}
	names := map[string]bool{}
	for _, entry := range flags {
		flag, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("flag = %v, want an object", entry)
		}
		names[flag["name"].(string)] = true
	}
	if !names["base"] {
		t.Fatalf("commit flags = %v, want a base flag", names)
	}
}

// capabilityCommands runs the capability report and indexes its commands by
// their paths.
func capabilityCommands(t *testing.T) map[string]map[string]any {
	t.Helper()
	code, stdout, stderr := run(t, "capabilities", "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	data, ok := envelope["data"].(map[string]any)
	if !ok {
		t.Fatalf("data = %v, want an object", envelope["data"])
	}
	commands, ok := data["commands"].([]any)
	if !ok {
		t.Fatalf("commands = %v, want a list", data["commands"])
	}
	byPath := map[string]map[string]any{}
	for _, entry := range commands {
		command, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("command = %v, want an object", entry)
		}
		path, ok := command["path"].(string)
		if !ok {
			t.Fatalf("command path = %v, want a string", command["path"])
		}
		byPath[path] = command
	}
	return byPath
}
