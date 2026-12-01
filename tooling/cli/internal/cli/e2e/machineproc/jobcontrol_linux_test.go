//go:build linux && (amd64 || arm64)

package machineproc_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/machineproc"
)

// terminalUseArg makes the test binary a job's command that uses its
// controlling terminal from the background as its mode says, then writes
// what happened to the file it names:
//   - set: it sets the terminal's attributes, with the signal dispositions it
//     inherited, and writes "set";
//   - set-default: it first gives SIGTTOU and SIGTTIN their default
//     disposition, as Node and Bun do for the processes they spawn, then sets
//     the attributes and writes "set";
//   - read: it reads the terminal, and writes "EIO" when the read fails so.
//
// It uses the terminal from a thread other than its main one, as a Go
// program may: its main goroutine stays on the main thread (init), and the
// terminal is used from another goroutine.
const terminalUseArg = "__terminal-use"

func init() {
	testRoles[terminalUseArg] = useTerminal
	if len(os.Args) > 1 && os.Args[1] == terminalUseArg {
		// Locked during init, the main goroutine runs on the main thread, and
		// no other goroutine does.
		runtime.LockOSThread()
	}
}

// useTerminal plays the terminal-use role from a goroutine that cannot run on
// the main thread.
func useTerminal(args []string) int {
	code := make(chan int)
	go func() { code <- useTerminalFromAnotherThread(args) }()
	return <-code
}

func useTerminalFromAnotherThread(args []string) int {
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: mode report")
		return 2
	}
	mode, report := args[0], args[1]
	if mode == "set-default" {
		for _, sig := range []unix.Signal{unix.SIGTTOU, unix.SIGTTIN} {
			if err := setSigaction(sig, &sigaction{}, nil); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
		}
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer tty.Close() //nolint:errcheck // the result is written to report
	result := "set"
	switch mode {
	case "set", "set-default":
		termios, err := unix.IoctlGetTermios(int(tty.Fd()), unix.TCGETS)
		if err == nil {
			err = unix.IoctlSetTermios(int(tty.Fd()), unix.TCSETS, termios)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	case "read":
		_, err := tty.Read(make([]byte, 1))
		if !errors.Is(err, syscall.EIO) {
			fmt.Fprintln(os.Stderr, "read the terminal:", err)
			return 1
		}
		result = "EIO"
	default:
		fmt.Fprintln(os.Stderr, "unknown mode", mode)
		return 2
	}
	if err := os.WriteFile(report, []byte(result+"\n"), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// sigaction is the kernel's struct sigaction on linux/amd64 and linux/arm64.
type sigaction struct {
	handler  uintptr
	flags    uint64
	restorer uintptr
	mask     uint64
}

func setSigaction(sig unix.Signal, act, old *sigaction) error {
	if _, _, errno := unix.RawSyscall6(unix.SYS_RT_SIGACTION, uintptr(sig),
		uintptr(unsafe.Pointer(act)), uintptr(unsafe.Pointer(old)), unsafe.Sizeof(act.mask), 0, 0); errno != 0 {
		return errno
	}
	return nil
}

// defaultStopSignals gives SIGTTOU and SIGTTIN their default disposition in
// this process, and so in the supervisor and the CLI it starts, until t ends:
// the test binary runs as a job, which a CLI may have started with them
// ignored, and a run that inherited them ignored would prove nothing.
func defaultStopSignals(t *testing.T) {
	t.Helper()
	for _, sig := range []unix.Signal{unix.SIGTTOU, unix.SIGTTIN} {
		var old sigaction
		if err := setSigaction(sig, &sigaction{}, &old); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = setSigaction(sig, &old, nil) })
	}
}

// terminalUseFixture is the fixture whose three tasks run the test binary in
// the terminal-use mode.
func terminalUseFixture(t *testing.T, mode string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The command quotes the path for the shell, then for the manifest.
	command, err := json.Marshal(`'` + strings.ReplaceAll(exe, `'`, `'\''`) + `' ` + terminalUseArg + ` ` + mode + ` "$1"`)
	if err != nil {
		t.Fatal(err)
	}
	root := clitest.WritingCountsFixture(t, 1)
	clitest.WriteFile(t, filepath.Join(root, ".gitignore"), ".putnami\n.gen\n")
	manifestPath := filepath.Join(root, "extension", "putnami.extension.json")
	manifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	using := strings.ReplaceAll(string(manifest), `printf '%s\\n' \"$0\" \u003e \"$1\"`,
		string(command[1:len(command)-1]))
	if using == string(manifest) {
		t.Fatalf("the fixture's task command was not found in %s", manifest)
	}
	clitest.WriteFile(t, manifestPath, using)
	clitest.RunGit(t, root, "add", "-A")
	clitest.RunGit(t, root, "commit", "-m", "tasks use the terminal")
	return root
}

// checkReports fails t unless each of the fixture's three jobs wrote want to
// its report.
func checkReports(t *testing.T, root, want string) {
	t.Helper()
	reports, err := filepath.Glob(filepath.Join(root, ".putnami", "out", "apps", "p000", "*", "report.txt"))
	if err != nil || len(reports) != 3 {
		t.Fatalf("reports %v, %v; want 3", reports, err)
	}
	for _, report := range reports {
		data, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(string(data)); got != want {
			t.Errorf("%s: %q, want %q", report, got, want)
		}
	}
}

// runInAWorker runs the fixture that fixture writes for mode at a
// pseudo-terminal through a worker, and returns the run's exit code, the
// terminal's output and the fixture's root.
func runInAWorker(t *testing.T, fixture func(*testing.T, string) string, mode string) (int, string, string) {
	t.Helper()
	clitest.RequireShell(t)
	defaultStopSignals(t)
	clitest.UnsetHostRunEnvironment(t)
	root := fixture(t, mode)
	startSupervisor(t)
	t.Setenv(machineproc.Env, "on")
	term := openTerminal(t, 40, 120)

	code := term.run(t, root, "lint,test,build", "--all")
	worker := busyWorker(t)
	var got int
	select {
	case got = <-code:
	case <-time.After(2 * time.Minute):
		reportStuckRun(t, worker, root, term.output())
	}
	out := term.drained(t)
	if strings.Contains(out, "running it again") {
		t.Fatalf("the run did not go through the worker:\n%s", out)
	}
	if last := machineproc.ReadLastLocal(); last != nil {
		t.Fatalf("the run ran in its own process: %+v", last)
	}
	return got, out, root
}

// runInItsOwnProcess runs the fixture that fixture writes for mode from a CLI
// in a process of its own, the session leader of a pseudo-terminal it holds
// in the foreground, as a person's shell starts it, and returns the run's
// exit code, the terminal's output and the fixture's root.
func runInItsOwnProcess(t *testing.T, fixture func(*testing.T, string) string, mode string) (int, string, string) {
	t.Helper()
	clitest.RequireShell(t)
	defaultStopSignals(t)
	clitest.UnsetHostRunEnvironment(t)
	root := fixture(t, mode)
	home, err := os.MkdirTemp("", "pm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("PUTNAMI_HOME", home)
	t.Setenv(machineproc.Env, "off")
	term := openTerminal(t, 40, 120)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(exe, cliArg, "lint,test,build", "--all")
	cmd.Dir = root
	cmd.Stdin, cmd.Stdout, cmd.Stderr = term.slave, term.slave, term.slave
	// A new session whose controlling terminal is the pseudo-terminal, with
	// the CLI's group in its foreground.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	select {
	case <-waited:
	case <-time.After(2 * time.Minute):
		pid := cmd.Process.Pid
		for _, line := range packLines("processes under the CLI "+strconv.Itoa(pid)+":", processTree(pid)) {
			t.Error(line)
		}
		t.Errorf("the terminal ends with %q", tail(stripEscapes(term.output()), lineLimit/2))
		// The CLI leads its session and its group: end both, and the jobs.
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		<-waited
		t.Fatal("the run did not end")
	}
	return cmd.ProcessState.ExitCode(), term.drained(t), root
}

// The jobs below are not interactive: each runs in a process group of its
// own, in the background of the run's terminal, where the kernel stops a
// process that sets the terminal's attributes with SIGTTOU and one that reads
// it with SIGTTIN, unless it ignores them.

func TestAJobThatSetsTheTerminalAttributesEndsInAWorker(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "a-background-job-is-never-held-by-its-terminal",
		"a-job-that-sets-the-terminal-ends-in-a-worker-and-in-its-own-process")
	code, out, root := runInAWorker(t, terminalUseFixture, "set")
	if code != 0 {
		t.Fatalf("exit %d at the terminal\n%s", code, out)
	}
	checkReports(t, root, "set")
}

func TestAJobThatSetsTheTerminalAttributesEndsInItsOwnProcess(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "a-background-job-is-never-held-by-its-terminal",
		"a-job-that-sets-the-terminal-ends-in-a-worker-and-in-its-own-process")
	code, out, root := runInItsOwnProcess(t, terminalUseFixture, "set")
	if code != 0 {
		t.Fatalf("exit %d at the terminal\n%s", code, out)
	}
	checkReports(t, root, "set")
}

func TestAJobThatReadsTheTerminalFailsToReadItInsteadOfStopping(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "a-background-job-is-never-held-by-its-terminal",
		"a-job-that-reads-the-terminal-gets-eio")
	code, out, root := runInItsOwnProcess(t, terminalUseFixture, "read")
	if code != 0 {
		t.Fatalf("exit %d at the terminal\n%s", code, out)
	}
	checkReports(t, root, "EIO")
}

// checkStoppedJobReported fails t unless the run failed and said which
// process job control stopped, by which signal.
func checkStoppedJobReported(t *testing.T, code int, out string) {
	t.Helper()
	if code == 0 {
		t.Fatalf("exit 0 for jobs that job control stopped\n%s", out)
	}
	flat := strings.Join(strings.Fields(stripEscapes(out)), " ")
	if !strings.Contains(flat, "job control stopped process") || !strings.Contains(flat, "with SIGTTOU:") {
		t.Fatalf("the run did not report the stopped process and its signal:\n%s", flat)
	}
}

func TestAJobWhoseProcessRestoresTheStopSignalsIsReportedInAWorker(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "a-background-job-is-never-held-by-its-terminal",
		"a-process-stopped-by-job-control-is-reported-and-ended")
	code, out, _ := runInAWorker(t, terminalUseFixture, "set-default")
	checkStoppedJobReported(t, code, out)
}

func TestAJobWhoseProcessRestoresTheStopSignalsIsReportedInItsOwnProcess(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "a-background-job-is-never-held-by-its-terminal",
		"a-process-stopped-by-job-control-is-reported-and-ended")
	code, out, _ := runInItsOwnProcess(t, terminalUseFixture, "set-default")
	checkStoppedJobReported(t, code, out)
}
