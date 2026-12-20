package runner

import (
	"os/exec"
	"slices"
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
