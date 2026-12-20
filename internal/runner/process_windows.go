package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func scriptCommand(path, name string, args []string) *exec.Cmd {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".sh":
		bash, err := gitBash()
		if err != nil {
			return &exec.Cmd{Err: err}
		}
		cmd := exec.Command(bash, append([]string{"--noprofile", "--norc", path}, args...)...)
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: gitBashCommandLine(cmd.Args)}
		return cmd
	case ".py":
		return exec.Command("python", append([]string{path}, args...)...)
	case ".js":
		return exec.Command("node", append([]string{path}, args...)...)
	}
	return exec.Command(path, args...)
}

// Git Bash parses backslash pairs even before ordinary characters.
// Quote every argument for MSYS, without evaluating any shell source.
func gitBashCommandLine(args []string) string {
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = `"` + escape.Replace(arg) + `"`
	}
	return strings.Join(quoted, " ")
}

func gitBash() (string, error) {
	git, err := exec.LookPath("git.exe")
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(git), "..", "bin", "bash.exe"), nil
}

type processGroup struct{ job windows.Handle }

func (g processGroup) close() {
	if g.job != 0 {
		windows.CloseHandle(g.job)
	}
}

func (g processGroup) kill(_ *exec.Cmd) error { return windows.TerminateJobObject(g.job, 1) }

// Start suspended so no descendant can escape before assignment to the job.
func (g *processGroup) start(cmd *exec.Cmd) error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	g.job = job
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	if err != nil {
		return err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	cmd.Env = append(cmd.Env, "SystemRoot="+os.Getenv("SystemRoot"))
	if err = cmd.Start(); err != nil {
		return err
	}
	if err = g.attach(uint32(cmd.Process.Pid)); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return err
	}
	return nil
}

func (g processGroup) attach(pid uint32) error {
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(p)
	if err = windows.AssignProcessToJobObject(g.job, p); err != nil {
		return err
	}
	return resumePrimary(pid)
}

func resumePrimary(pid uint32) error {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snap)
	var e windows.ThreadEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Thread32First(snap, &e); err == nil; err = windows.Thread32Next(snap, &e) {
		if e.OwnerProcessID != pid {
			continue
		}
		h, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, e.ThreadID)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(h)
		_, err = windows.ResumeThread(h)
		return err
	}
	return err
}
