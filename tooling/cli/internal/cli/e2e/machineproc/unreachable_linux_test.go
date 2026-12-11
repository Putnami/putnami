//go:build linux

package machineproc_test

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/machineproc"
)

// TestASupervisorWhoseDirectoryIsRemovedStopsWithItsWorkers removes the
// directory of a supervisor that serves a worker, as a test that gives the
// CLI a home of its own and removes it does: no client can reach that
// supervisor again, and it stops with its worker instead of waiting for its
// idle bound.
func TestASupervisorWhoseDirectoryIsRemovedStopsWithItsWorkers(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "an-unreachable-machine-process-stops", "a-supervisor-whose-directory-is-removed-stops-with-its-workers")
	clitest.RequireShell(t)
	clitest.UnsetHostRunEnvironment(t)
	root := clitest.WritingCountsFixture(t, 1)
	startSupervisor(t)
	t.Setenv(machineproc.Env, "on")
	if code, out := clitest.RunGateArgs(t, root, "lint", "--all"); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	runs, workers := workerRuns(t)
	if runs == 0 || len(workers) == 0 {
		t.Fatalf("no worker served the run (last run in its own process: %+v)", machineproc.ReadLastLocal())
	}
	supervisor := supervisorPID(t)
	dir, err := machineproc.Dir(os.Getenv, false)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	awaitExit(t, supervisor)
	for _, pid := range workers {
		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			t.Errorf("worker %d outlived its supervisor: %v", pid, err)
		}
	}
}

// TestASupervisorWhoseDirectoryIsGoneBeforeItStartsCreatesNothing starts a
// supervisor whose directory is already gone, as when a test removes the
// home of a CLI run before the supervisor that run detached looks for it: the
// supervisor exits and creates nothing again.
func TestASupervisorWhoseDirectoryIsGoneBeforeItStartsCreatesNothing(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "an-unreachable-machine-process-stops", "a-supervisor-whose-directory-is-removed-stops-with-its-workers")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	removed := filepath.Join(t.TempDir(), "removed-home")
	// The bound only turns a supervisor that serves anyway into a failure.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "__machine", "supervise") //nolint:gosec // this test binary
	cmd.Dir = t.TempDir()
	cmd.Env = []string{"HOME=" + removed, "PUTNAMI_HOME=" + filepath.Join(removed, ".putnami"), "PATH=" + os.Getenv("PATH")}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the supervisor failed: %v\n%s", err, out)
	}
	if _, err := os.Lstat(removed); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the supervisor created %s again: %v\n%s", removed, err, out)
	}
}

// TestAReplacedSocketStopsTheSupervisorAndStaysInPlace moves a successor's
// socket over the supervisor's: the supervisor stops, and leaves the
// successor's socket and description where they are.
func TestAReplacedSocketStopsTheSupervisorAndStaysInPlace(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "an-unreachable-machine-process-stops", "a-replaced-socket-stops-the-supervisor-and-stays-in-place")
	startSupervisor(t)
	supervisor := supervisorPID(t)
	dir, err := machineproc.Dir(os.Getenv, false)
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "supervisor.sock")
	description := filepath.Join(dir, "supervisor.json")
	staged := filepath.Join(dir, "successor.sock")
	successor, err := net.ListenUnix("unix", &net.UnixAddr{Name: staged, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	successor.SetUnlinkOnClose(false)
	// Runs before startSupervisor's cleanup, whose stop request would
	// otherwise wait on a listener that never answers.
	t.Cleanup(func() {
		_ = successor.Close()
		_ = os.Remove(sock)
	})

	if err := os.Rename(staged, sock); err != nil {
		t.Fatal(err)
	}
	const successorDescription = "{\"pid\":0}\n"
	if err := os.WriteFile(description, []byte(successorDescription), 0o600); err != nil {
		t.Fatal(err)
	}
	awaitExit(t, supervisor)

	bound, err := os.Lstat(sock)
	if err != nil {
		t.Fatalf("the supervisor removed its successor's socket: %v", err)
	}
	if bound.Mode()&os.ModeSocket == 0 {
		t.Fatalf("%s is no longer a socket: %v", sock, bound.Mode())
	}
	if got, err := os.ReadFile(description); err != nil || string(got) != successorDescription {
		t.Fatalf("the supervisor changed its successor's description: %q, %v", got, err)
	}
}

// supervisorPID is the pid of the running supervisor.
func supervisorPID(t *testing.T) int {
	t.Helper()
	r, err := machineproc.Query("status")
	if err != nil || r.Status == nil || r.Status.PID == 0 {
		t.Fatalf("machine status: %+v, %v", r, err)
	}
	return r.Status.PID
}

// awaitExit waits for the supervisor, which this test process started, to
// exit, and reaps it. The bound only turns a supervisor that never stops
// into a failure.
func awaitExit(t *testing.T, pid int) {
	t.Helper()
	exited := make(chan error, 1)
	go func() {
		var status syscall.WaitStatus
		_, err := syscall.Wait4(pid, &status, 0, nil)
		exited <- err
	}()
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("wait for supervisor %d: %v", pid, err)
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("supervisor %d did not stop once no client could reach it", pid)
	}
}
