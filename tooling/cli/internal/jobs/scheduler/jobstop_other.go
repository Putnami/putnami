//go:build !linux

package scheduler

// stoppedProcess is a process of a job that job control stopped in the
// background of its terminal. Only Linux watches for one (jobstop_linux.go).
type stoppedProcess struct{}

func (stoppedProcess) message() string { return "" }

// watchJobControlStops watches nothing outside Linux.
func watchJobControlStops(int, func(stoppedProcess)) (unwatch func()) { return func() {} }

// endStoppedGroup does nothing outside Linux.
func endStoppedGroup(int) {}
