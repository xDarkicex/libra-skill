//go:build !windows

package runner

import (
	"os/exec"
	"testing"
)

func TestKillProcessGroupHandlesNilAndExitedProcess(t *testing.T) {
	if err := killProcessGroup(nil); err != nil {
		t.Fatalf("killProcessGroup(nil) = %v, want nil", err)
	}
	if err := killProcessGroup(&exec.Cmd{}); err != nil {
		t.Fatalf("killProcessGroup(empty cmd) = %v, want nil", err)
	}
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatalf("run true: %v", err)
	}
	if err := killProcessGroup(cmd); err != nil {
		t.Fatalf("killProcessGroup(exited) = %v, want nil (ESRCH ignored)", err)
	}
}
