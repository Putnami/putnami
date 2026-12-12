package clitest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.putnami.dev/tooling/cli/internal/cli"
	"go.putnami.dev/tooling/cli/internal/engine"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/machineproc"
)

// ServeMachineRole runs this test binary as the machine process's supervisor
// or worker when the supervisor started it so (`__machine supervise|work`),
// and exits; it returns false for any other start. A package whose tests
// serve runs through the machine process calls it first in its TestMain.
func ServeMachineRole() bool {
	if len(os.Args) != 3 || os.Args[1] != "__machine" {
		return false
	}
	switch os.Args[2] {
	case "supervise":
		os.Exit(machineproc.Supervise())
	case "work":
		engine.ServeHeldRuns(machineproc.RunMemory{})
		scheduler.ServeHeldRuns(machineproc.RunMemory{})
		os.Exit(machineproc.Work(func(ctx context.Context, args []string) int {
			app, err := cli.NewApp()
			if err != nil {
				return cli.ExitError
			}
			ForgetProcessMemos()
			return app.Run(ctx, args)
		}))
	}
	return false
}

// StartMachineSupervisor starts a supervisor of this test binary for the
// test, in a home of its own, and stops it when the test ends. The test's
// package serves its roles (ServeMachineRole). Settling is off: a test that
// serves requests in turn and decides on each keeps it off, and a test of the
// settling turns it on (machineproc.SettleEnv). keepHome keeps the test's
// PUTNAMI_HOME, which holds what a case provisioned, and places only the
// supervisor's socket in a short directory of its own.
func StartMachineSupervisor(t *testing.T, keepHome bool) {
	t.Helper()
	// A short directory keeps the socket path within the platform's limit.
	dir, err := os.MkdirTemp("", "pm")
	if err != nil {
		t.Fatal(err)
	}
	if keepHome {
		t.Setenv("XDG_RUNTIME_DIR", dir)
	} else {
		t.Setenv("PUTNAMI_HOME", dir)
		t.Setenv("XDG_RUNTIME_DIR", "")
	}
	t.Setenv("TMPDIR", "")
	// The test's CI does not turn the machine process off for the test, and
	// a worker, which starts without the runtime's startup variables, serves
	// a client that has none either.
	for _, name := range machineproc.CIVariables {
		t.Setenv(name, "")
	}
	for _, name := range []string{"GOMAXPROCS", "GOGC", "GOMEMLIMIT", "GODEBUG", "GOTRACEBACK", "TZ"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(machineproc.SettleEnv, "off")
	// Registered after the Setenv calls, so it runs before they are undone
	// and stops this test's supervisor, not the user's.
	t.Cleanup(func() {
		_, _ = machineproc.Query("stop")
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := machineproc.Query("status"); err != nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		_ = os.RemoveAll(dir)
	})
	if err := machineproc.Start(); err != nil {
		t.Fatalf("start the supervisor: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := machineproc.Query("status"); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the supervisor did not answer in time")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// AwaitMemoryDecision waits for the worker's decision on the run it just
// served, which it records once the client has its exit, and removes it so
// the next run's is not mistaken for it.
func AwaitMemoryDecision(t *testing.T, step string) *machineproc.MemoryDecision {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if d := machineproc.ReadLastMemory(); d != nil && d.Kept != "" {
			_ = os.Remove(machineFile(t, "last-memory.json"))
			return d
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s: the worker recorded no decision (last run in its own process: %+v)", step, machineproc.ReadLastLocal())
	return nil
}

// AwaitSettled waits, up to timeout, for the worker to settle the run it
// last served: its settling runs end with one answered from memory and kept,
// or with one not kept. It returns the last settling run's decision.
func AwaitSettled(t *testing.T, step string, timeout time.Duration) *machineproc.MemoryDecision {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if d := machineproc.ReadLastSettle(); d != nil && (d.Answered || d.Kept != "kept") {
			_ = os.Remove(machineFile(t, "last-settle.json"))
			return d
		}
		time.Sleep(50 * time.Millisecond)
	}
	logData, _ := os.ReadFile(machineFile(t, "supervisor.log"))
	t.Fatalf("%s: the worker did not settle the run (last settling run: %+v)\n%s", step, machineproc.ReadLastSettle(), logData)
	return nil
}

// machineFile is the path of name in the machine process's directory.
func machineFile(t *testing.T, name string) string {
	t.Helper()
	dir, err := machineproc.Dir(os.Getenv, false)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, name)
}
