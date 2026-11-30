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
// path, and returns the process's exit code. It only reads the terminal's
// size, unlike the stty of uutils coreutils, which also sets its attributes
// for `stty size`.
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
