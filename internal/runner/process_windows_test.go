package runner

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestScriptCommandWindows(t *testing.T) {
	for _, name := range []string{"tool.sh", "tool.py", "tool.js", "tool.exe"} {
		cmd := scriptCommand("pinned", name, []string{"one arg"})
		if !slices.Equal(cmd.Args[len(cmd.Args)-2:], []string{"pinned", "one arg"}) {
			t.Fatal(cmd.Args)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if scriptCommand("pinned", "tool.sh", nil).Err == nil {
		t.Fatal("missing Git accepted")
	}
}
func TestJobStartFailure(t *testing.T) {
	var g processGroup
	defer g.close()
	if g.start(exec.Command(t.TempDir()+"/absent.exe")) == nil {
		t.Fatal("missing executable started")
	}
}

func TestGitBashArgumentRoundTrip(t *testing.T) {
	path := t.TempDir() + "/echo args.sh"
	if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf '%s\\0' \"$@\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{`{"file":"C:\\Users\\sample path\\model.go","quote":"a\"b","end":"\\"}`, `{"file":"C:\\Users\\a"}`, `\\host\share`, `abc\\`, `two words\\`, `a\b`, `a\\\z`, "", "☃", `x && $(echo fail)`}
	cmd := scriptCommand(path, "fixture.sh", args)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	got := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(got) != len(args) {
		t.Fatalf("argument count: %q", got)
	}
	for i, want := range args {
		if got[i] != want {
			t.Errorf("argument %d: got %q, want %q", i, got[i], want)
		}
	}
}
