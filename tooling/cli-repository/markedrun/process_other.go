//go:build !unix

package markedrun

import "os/exec"

// inOwnGroup leaves cmd in the runner's process group where the host has none
// to give it.
func inOwnGroup(*exec.Cmd) {}

// stopGroup kills the command's own process.
func stopGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
