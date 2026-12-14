//go:build unix

package markedrun

import (
	"os/exec"
	"syscall"
)

// inOwnGroup starts cmd in a process group of its own, so stopGroup reaches
// the test binary it starts too.
func inOwnGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// stopGroup kills the process group of a command inOwnGroup started.
func stopGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
