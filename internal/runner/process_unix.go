//go:build !windows

package runner

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"
)

type processGroup struct{}

func scriptCommand(path, name string, args []string) *exec.Cmd { return exec.Command(path, args...) }
func (processGroup) start(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd.Start()
}

func (processGroup) close()                   {}
func (processGroup) kill(cmd *exec.Cmd) error { return killProcessGroup(cmd) }
func killProcessGroup(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err == nil || errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return fmt.Errorf("kill process group %d: %w", cmd.Process.Pid, err)
}
