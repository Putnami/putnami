//go:build linux && (amd64 || arm64)

package jobcontrol

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"go.putnami.dev/protocol/features/spectest"
)

// terminalUseRole makes the test binary a process that uses its controlling
// terminal from the background, as the value says: "<call> <thread>", where
// call is set (it sets the terminal's attributes) or read (it reads the
// terminal), and thread is main (its main thread makes the call), other
// (another thread makes it) or other-past-a-read (another thread makes it once
// the main thread waits in a read of a pseudo-terminal of its own, a
// character device that is not its terminal). leadRole makes it the leader of a session whose
// controlling terminal is its standard input, which starts the terminal user
// in a process group of its own, in the background, and prints its PID.
const (
	terminalUseRole = "PUTNAMI_JOBCONTROL_TEST_TERMINAL_USE"
	leadRole        = "PUTNAMI_JOBCONTROL_TEST_LEAD"
)

func init() {
	// The main goroutine runs on the main thread until init ends; locked, it
	// stays there, and another goroutine locked to its thread runs on another.
	if os.Getenv(terminalUseRole) != "" {
		runtime.LockOSThread()
	}
}

func TestMain(m *testing.M) {
	if use := os.Getenv(terminalUseRole); use != "" {
		os.Exit(useTheTerminal(use))
	}
	if os.Getenv(leadRole) != "" {
		os.Exit(lead())
	}
	os.Exit(m.Run())
}

func useTheTerminal(use string) int {
	call, thread, _ := strings.Cut(use, " ")
	for _, sig := range stopSignals {
		if err := setSigaction(sig, &sigaction{}, nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fd := int(tty.Fd())
	useIt := func() error {
		if call == "read" {
			_, err := unix.Read(fd, make([]byte, 1))
			return err
		}
		termios, err := unix.IoctlGetTermios(fd, unix.TCGETS)
		if err == nil {
			err = unix.IoctlSetTermios(fd, unix.TCSETS, termios)
		}
		return err
	}
	switch thread {
	case "main":
		err = useIt()
	case "other-past-a-read":
		err = useItPastARead(useIt)
	default:
		done := make(chan error)
		go func() {
			runtime.LockOSThread()
			done <- useIt()
		}()
		err = <-done
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// useItPastARead runs useIt on another thread once the main thread waits in a
// read of the master side of a pseudo-terminal it opened, which nothing
// writes: the main thread, read first, is then in a read of a character
// device that is not the process's terminal.
func useItPastARead(useIt func() error) error {
	master, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return err
	}
	if err := unix.IoctlSetPointerInt(master, unix.TIOCSPTLCK, 0); err != nil {
		return err
	}
	main := "/proc/self/task/" + strconv.Itoa(os.Getpid()) + "/syscall"
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(10 * time.Millisecond) {
			data, err := os.ReadFile(main)
			if fields := strings.Fields(string(data)); err == nil && len(fields) > 1 &&
				fields[0] == strconv.Itoa(unix.SYS_READ) && fields[1] == fmt.Sprintf("0x%x", master) {
				break
			}
			if time.Now().After(deadline) {
				done <- errors.New("the main thread did not wait in its read")
				os.Exit(1)
			}
		}
		done <- useIt()
		os.Exit(0)
	}()
	_, _ = unix.Read(master, make([]byte, 1))
	return <-done
}

func lead() int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), leadRole+"=", terminalUseRole+"="+os.Getenv(leadRole))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdin, os.Stdin
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println(cmd.Process.Pid)
	_ = cmd.Wait()
	return 0
}

// stoppedTerminalUser starts a process that uses a pseudo-terminal from its
// background as use says (terminalUseRole), waits until job control stopped
// it, and returns its PID. The process and its session's leader end with t.
func stoppedTerminalUser(t *testing.T, use string) int {
	t.Helper()
	mfd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	master := os.NewFile(uintptr(mfd), "master")
	t.Cleanup(func() { _ = master.Close() })
	if err := unix.IoctlSetPointerInt(mfd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetUint32(mfd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	slave, err := os.OpenFile("/dev/pts/"+strconv.Itoa(int(n)), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer slave.Close() //nolint:errcheck // the leader holds its own copy

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), leadRole+"="+use)
	cmd.Stdin, cmd.Stderr = slave, os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	printed := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		printed <- line
	}()
	var line string
	select {
	case line = <-printed:
	case <-time.After(time.Minute):
		t.Fatal("the leader did not print the PID of the process that uses the terminal")
	}
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("the leader printed %q", line)
	}
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		state, err := processState(pid)
		if err != nil {
			t.Fatal(err)
		}
		if state == "T" {
			return pid
		}
	}
	t.Fatalf("the process that uses the terminal (%q) was not stopped in time", use)
	return 0
}

// processState returns the state /proc gives the process pid, such as T for
// a stopped one.
func processState(pid int) (string, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", err
	}
	end := bytes.LastIndexByte(data, ')')
	if end < 0 {
		return "", errors.New("no command in /proc/" + strconv.Itoa(pid) + "/stat")
	}
	fields := bytes.Fields(data[end+1:])
	if len(fields) == 0 {
		return "", errors.New("no state in /proc/" + strconv.Itoa(pid) + "/stat")
	}
	return string(fields[0]), nil
}

// The report names the signal from the thread that used the terminal,
// whichever it is: a Go or Node process makes the call from any of its
// threads, more often from another than the main one on a loaded host.
func TestAStoppedProcessIsReportedWithTheSignalOfTheThreadThatUsedTheTerminal(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "a-background-job-is-never-held-by-its-terminal",
		"a-process-stopped-by-job-control-is-reported-and-ended")
	for _, tc := range []struct{ use, want string }{
		{"set main", "SIGTTOU"},
		{"set other", "SIGTTOU"},
		{"read main", "SIGTTIN"},
		{"read other", "SIGTTIN"},
		{"set other-past-a-read", "SIGTTOU"},
	} {
		t.Run(tc.use, func(t *testing.T) {
			pid := stoppedTerminalUser(t, tc.use)
			found := false
			for _, stopped := range stoppedInTheBackground() {
				for _, p := range stopped {
					found = found || p.PID == pid
				}
			}
			if !found {
				t.Errorf("process %d is not found stopped in the background", pid)
			}
			if got := stopSignal(pid); got != tc.want {
				t.Errorf("process %d stopped with %s, want %s", pid, got, tc.want)
			}
		})
	}
}
