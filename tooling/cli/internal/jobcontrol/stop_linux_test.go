//go:build linux

package jobcontrol

import (
	"bytes"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// openPseudoTerminal returns the master and the slave of a new
// pseudo-terminal, closed when t ends.
func openPseudoTerminal(t *testing.T) (master, slave *os.File) {
	t.Helper()
	mfd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	master = os.NewFile(uintptr(mfd), "master")
	t.Cleanup(func() { _ = master.Close() })
	if err := unix.IoctlSetPointerInt(mfd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetUint32(mfd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	slave, err = os.OpenFile("/dev/pts/"+strconv.Itoa(int(n)), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = slave.Close() })
	return master, slave
}

// startReading starts script in a shell that leads a session whose
// controlling terminal is slave, with stdin as its standard input, and returns
// its pid and the terminal's device number once the shell waits in a read.
func startReading(t *testing.T, slave, stdin *os.File, script string) (pid, tty int) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.Stdin = stdin
	cmd.ExtraFiles = []*os.File{slave}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 3}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	pid = cmd.Process.Pid
	dir := "/proc/" + strconv.Itoa(pid)
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		call, err := os.ReadFile(dir + "/syscall")
		if err != nil {
			t.Fatal(err)
		}
		// A read of the standard input, not one of the shell's start.
		if fields := bytes.Fields(call); len(fields) < 2 || string(fields[0]) != strconv.Itoa(syscall.SYS_READ) ||
			string(fields[1]) != "0x0" {
			continue
		}
		stat, err := os.ReadFile(dir + "/stat")
		if err != nil {
			t.Fatal(err)
		}
		// After the command: state ppid pgrp session tty_nr …
		fields := bytes.Fields(stat[bytes.LastIndexByte(stat, ')')+1:])
		if tty, err = strconv.Atoi(string(fields[4])); err != nil || tty == 0 {
			t.Fatalf("the shell's terminal is %q", fields[4])
		}
		return pid, tty
	}
	t.Fatalf("the shell %q did not wait in a read", script)
	return 0, 0
}

// stopSignal names the signal only from a call on the controlling terminal,
// opened by its own name or as /dev/tty: a read of a pipe names neither
// signal alone.
func TestOnlyACallOnTheTerminalNamesTheStopSignal(t *testing.T) {
	_, slave := openPseudoTerminal(t)
	pipe, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = pipe.Close()
		_ = writer.Close()
	})

	for _, c := range []struct {
		name   string
		stdin  *os.File
		script string
		want   string
	}{
		{"a read of the terminal", slave, "read line", "SIGTTIN"},
		{"a read of /dev/tty", pipe, "read line < /dev/tty", "SIGTTIN"},
		{"a read of a pipe", pipe, "read line", "SIGTTOU or SIGTTIN"},
	} {
		t.Run(c.name, func(t *testing.T) {
			pid, tty := startReading(t, slave, c.stdin, c.script)
			if got := stopSignal(pid, tty); got != c.want {
				t.Errorf("stopSignal = %q, want %q", got, c.want)
			}
		})
	}
}
