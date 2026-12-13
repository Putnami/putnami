//go:build unix

package markedrun

import "syscall"

// lowerProcessPriority sets the niceness of the process pid, which the
// processes it starts from then on inherit. A failure leaves the default
// priority, which changes when the process runs, never its outcome.
func lowerProcessPriority(pid, niceness int) {
	_ = syscall.Setpriority(syscall.PRIO_PROCESS, pid, niceness)
}
