//go:build linux || darwin

package machineproc_test

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// terminalSizeArg makes the test binary a job's command that writes the size
// of its controlling terminal to the file it names: rows, a space, columns.
const terminalSizeArg = "__terminal-size"

// writeTerminalSize writes the size of the process's controlling terminal to
// path, and returns the process's exit code. It only reads the terminal: a
// job runs in a process group of its own, in the background of the run's
// terminal, where a command that also sets the terminal's attributes, as the
// stty of uutils coreutils does for `stty size`, is stopped by SIGTTOU.
func writeTerminalSize(path string) int {
	tty, err := os.Open("/dev/tty")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer tty.Close() //nolint:errcheck // read only
	ws, err := unix.IoctlGetWinsize(int(tty.Fd()), unix.TIOCGWINSZ)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := os.WriteFile(path, fmt.Appendf(nil, "%d %d\n", ws.Row, ws.Col), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
