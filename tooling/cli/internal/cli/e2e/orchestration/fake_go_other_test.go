//go:build !unix

package orchestration

import "errors"

// execProgram is not offered here: this platform cannot replace a process,
// and the test, which reads the process tree from /proc, skips off Linux.
func execProgram(string, []string, []string) error {
	return errors.New("the fake go command runs on Linux only")
}
