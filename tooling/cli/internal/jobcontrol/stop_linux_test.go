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
// character device that is not its terminal). "signal-set" and "signal-read"
// send the process the signal of the call instead, and make no call: it stops
// with no thread in one, as when another thread takes the signal and the one
// that used the terminal is stopped before it starts its call again. leadRole makes it the leader of a session whose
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
	call, signaled := strings.CutPrefix(call, "signal-")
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
		if signaled {
			sig := syscall.SIGTTOU
			if call == "read" {
				sig = syscall.SIGTTIN
			}
			if err := syscall.Kill(os.Getpid(), sig); err != nil {
				return err
			}
			// Another thread may take the signal: stay up until it stops all.
			time.Sleep(time.Minute)
			return errors.New("the signal did not stop the process")
		}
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
// each of its threads, as the watch's two looks a second apart do, and returns
// its PID. The process and its session's leader end with t.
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
		stopped, err := everyThreadStopped(pid)
		if err != nil {
			t.Fatal(err)
		}
		if stopped {
			return pid
		}
	}
	t.Fatalf("the process that uses the terminal (%q) was not stopped in time", use)
	return 0
}

// everyThreadStopped reports whether each thread of the process pid is
// stopped. The kernel says which signal stopped a process once all are.
func everyThreadStopped(pid int) (bool, error) {
	dir := "/proc/" + strconv.Itoa(pid) + "/task/"
	threads, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, thread := range threads {
		state, err := threadState(dir + thread.Name())
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			return false, nil // the thread ended since the listing
		}
		if err != nil || state != "T" {
			return false, err
		}
	}
	return len(threads) > 0, nil
}

// threadState returns the state /proc gives the thread at dir, such as T for
// a stopped one.
func threadState(dir string) (string, error) {
	data, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return "", err
	}
	end := bytes.LastIndexByte(data, ')')
	if end < 0 {
		return "", errors.New("no command in " + dir + "/stat")
	}
	fields := bytes.Fields(data[end+1:])
	if len(fields) == 0 {
		return "", errors.New("no state in " + dir + "/stat")
	}
	return string(fields[0]), nil
}

// kernelReportsStopSignal reports whether this kernel gives the signal that
// stopped a process in its stat: Linux 5.17 and later do.
func kernelReportsStopSignal(t *testing.T) bool {
	t.Helper()
	var name unix.Utsname
	if err := unix.Uname(&name); err != nil {
		t.Fatal(err)
	}
	release := unix.ByteSliceToString(name.Release[:])
	var major, minor int
	if _, err := fmt.Sscanf(release, "%d.%d", &major, &minor); err != nil {
		t.Fatalf("kernel release %q: %v", release, err)
	}
	return major > 5 || major == 5 && minor >= 17
}

// The report names the signal whichever thread used the terminal, and when none
// is in the call that used it: a Go or Node process makes the call from any of
// its threads, more often from another than the main one on a loaded host.
func TestAStoppedProcessIsReportedWithTheSignalOfTheThreadThatUsedTheTerminal(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "a-background-job-is-never-held-by-its-terminal",
		"a-process-stopped-by-job-control-is-reported-and-ended")
	for _, tc := range []struct{ use, want string }{
		{"set main", "SIGTTOU"},
		{"set other", "SIGTTOU"},
		{"read main", "SIGTTIN"},
		{"read other", "SIGTTIN"},
		{"set other-past-a-read", "SIGTTOU"},
		{"signal-set main", "SIGTTOU"},
		{"signal-read main", "SIGTTIN"},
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
			// The threads tell the signal where one is in a call; a kernel that
			// does not report the signal leaves them alone to tell it.
			threads := tc.want
			if strings.HasPrefix(tc.use, "signal-") {
				threads = "SIGTTOU or SIGTTIN"
			}
			if got := threadsStopSignal(pid); got != threads {
				t.Errorf("the threads of process %d tell %s, want %s", pid, got, threads)
			}
			want := tc.want
			if !kernelReportsStopSignal(t) {
				want = threads
			}
			if got := stopSignal(pid); got != want {
				t.Errorf("process %d stopped with %s, want %s", pid, got, want)
			}
		})
	}
}
