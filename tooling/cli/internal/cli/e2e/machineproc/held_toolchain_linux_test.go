//go:build linux

package machineproc_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/machineproc"
)

// TestAToolchainPinMoveKeepsTheHeldPlanAndReKeysOnlyItsTasks moves, through a
// warm worker, the pin of the toolchain the test tasks declare, and then only
// another platform's integrity. The pin move keeps what the held run loaded
// and planned: the worker keys the 2 test tasks, which declare the toolchain,
// and answers the 2 lint tasks, which declare none, from the held run, at the
// keys they had. Every key is the one a run in its own process computes. The
// move of another platform's integrity moves nothing this host reads: the
// worker keys no task.
func TestAToolchainPinMoveKeepsTheHeldPlanAndReKeysOnlyItsTasks(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "single-engine",
		"a-toolchain-pin-move-keeps-the-held-plan-and-re-keys-only-its-tasks")
	clitest.RequireShell(t)
	clitest.UnsetHostRunEnvironment(t)
	aHomeOfItsOwn(t)
	root := toolchainFixtureWith(t, "1.0.0", "a", true)
	if err := os.MkdirAll(filepath.Join(root, ".putnami"), 0o755); err != nil {
		t.Fatal(err)
	}
	args := []string{"lint,test", "--all"}
	startSupervisor(t)
	// An older release of tool2 stands: installing the pinned one moves only
	// tool2's directory of the Putnami home, which the worker witnesses too.
	if err := os.MkdirAll(filepath.Join(os.Getenv("PUTNAMI_HOME"), "toolchains", "tool2", "tool2-1.9.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(machineproc.SettleEnv, "on")
	served := func(step string) ([]string, *machineproc.MemoryDecision) {
		t.Helper()
		t.Setenv(machineproc.Env, "on")
		code, out := clitest.RunGateArgs(t, root, args...)
		d := awaitMemoryDecision(t, step)
		if code != 0 {
			t.Fatalf("%s: exit %d through the worker\n%s", step, code, out)
		}
		return latestTasks(t, root), d
	}
	own := func(step string) []string {
		t.Helper()
		t.Setenv(machineproc.Env, "off")
		if code, out := clitest.RunGateArgs(t, root, args...); code != 0 {
			t.Fatalf("%s: exit %d in its own process\n%s", step, code, out)
		}
		return latestTasks(t, root)
	}
	settled := func(step string) {
		t.Helper()
		if d := awaitSettled(t, step); d.Kept != "kept" || !d.Answered {
			t.Fatalf("%s: the settling run %+v, want it answered and kept", step, d)
		}
	}
	// lintKeys are the keys of the lint tasks, which declare no toolchain.
	lintKeys := func(tasks []string) []string {
		var keys []string
		for _, task := range tasks {
			if strings.Contains(task, `"lint"`) {
				keys = append(keys, task)
			}
		}
		return keys
	}

	before, _ := served("the cold run")
	settled("after the cold run")

	writeToolLocks(t, root, "1.1.0", "a", true)
	tasks, d := served("after the pin move")
	t.Logf("after the pin move: %+v", d)
	if !d.ChangedTree || d.WorkspaceLoads != 0 || d.PlansComputed != 0 || !d.DispatchHeld || !d.PlanSkipped || d.Replanned != "" {
		t.Errorf("after the pin move: %+v, want the held dispatch and plan taken, with no load and no plan", d)
	}
	if d.TasksKeyed != 2 || d.TasksAnswered != 2 {
		t.Errorf("after the pin move: %d tasks keyed and %d answered, want the 2 test tasks keyed and the 2 lint tasks answered", d.TasksKeyed, d.TasksAnswered)
	}
	if got, want := lintKeys(tasks), lintKeys(before); len(want) != 2 || !slices.Equal(normalize(got), normalize(want)) {
		t.Errorf("after the pin move: the lint tasks moved\nbefore:\n%s\nafter:\n%s", strings.Join(want, "\n"), strings.Join(got, "\n"))
	}
	if slices.Equal(normalize(tasks), normalize(before)) {
		t.Errorf("after the pin move: no key moved, the test proves nothing:\n%s", strings.Join(tasks, "\n"))
	}
	if got, want := strings.Join(normalize(tasks), "\n"), strings.Join(normalize(own("after the pin move")), "\n"); got != want {
		t.Errorf("after the pin move: tasks differ\nthrough the worker:\n%s\nin its own process:\n%s", got, want)
	}

	// An install of the moved pin adds the toolchain to the Putnami home: with
	// the lock change, the worker takes the held plan, and the engine resolves
	// every toolchain again.
	settled("after the pin move")
	installed := func(version string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(os.Getenv("PUTNAMI_HOME"), "toolchains", "tool", "tool-"+version), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	installed("1.2.0")
	writeToolLocks(t, root, "1.2.0", "a", true)
	tasks, d = served("after a pin move whose install moved the toolchain store")
	t.Logf("after a pin move whose install moved the toolchain store: %+v", d)
	if !d.ChangedTree || d.WorkspaceLoads != 0 || d.PlansComputed != 0 || !d.PlanSkipped || d.TasksKeyed != 2 || d.TasksAnswered != 2 {
		t.Errorf("after a pin move whose install moved the toolchain store: %+v, want the held plan taken and the 2 test tasks keyed", d)
	}
	if got, want := strings.Join(normalize(tasks), "\n"), strings.Join(normalize(own("after a pin move whose install moved the toolchain store")), "\n"); got != want {
		t.Errorf("after a pin move whose install moved the toolchain store: tasks differ\nthrough the worker:\n%s\nin its own process:\n%s", got, want)
	}

	settled("after the install")
	writeToolLocks(t, root, "1.2.0", "b", true)
	tasks, d = served("after another platform's integrity moved")
	t.Logf("after another platform's integrity moved: %+v", d)
	if !d.ChangedTree || d.WorkspaceLoads != 0 || d.PlansComputed != 0 || !d.PlanSkipped || d.TasksKeyed != 0 || d.TasksAnswered != 4 {
		t.Errorf("after another platform's integrity moved: %+v, want the held plan taken and every task answered", d)
	}
	if got, want := strings.Join(normalize(tasks), "\n"), strings.Join(normalize(own("after another platform's integrity moved")), "\n"); got != want {
		t.Errorf("after another platform's integrity moved: tasks differ\nthrough the worker:\n%s\nin its own process:\n%s", got, want)
	}

	// An install that provisions a toolchain the held run found unavailable,
	// with a lock change that moves only another platform's integrity: the
	// worker takes the held plan, the engine resolves every toolchain again,
	// and the test tasks, which declare it, are keyed as a run in its own
	// process keys them.
	settled("after another platform's integrity moved")
	before = tasks
	tool2 := filepath.Join(os.Getenv("PUTNAMI_HOME"), filepath.FromSlash(strings.ReplaceAll(tool2Path, "{version}", tool2Version)))
	clitest.WriteFile(t, tool2, "#!/bin/sh\necho "+tool2Version+"\n")
	if err := os.Chmod(tool2, 0o755); err != nil {
		t.Fatal(err)
	}
	writeToolLocks(t, root, "1.2.0", "d", true)
	tasks, d = served("after a provisioning install")
	t.Logf("after a provisioning install: %+v", d)
	if !d.ChangedTree || d.WorkspaceLoads != 0 || d.PlansComputed != 0 || !d.PlanSkipped || d.TasksKeyed != 2 || d.TasksAnswered != 2 {
		t.Errorf("after a provisioning install: %+v, want the held plan taken and the 2 test tasks keyed", d)
	}
	if slices.Equal(normalize(tasks), normalize(before)) {
		t.Errorf("after a provisioning install: no key moved, the test proves nothing:\n%s", strings.Join(tasks, "\n"))
	}
	if got, want := strings.Join(normalize(tasks), "\n"), strings.Join(normalize(own("after a provisioning install")), "\n"); got != want {
		t.Errorf("after a provisioning install: tasks differ\nthrough the worker:\n%s\nin its own process:\n%s", got, want)
	}

	// Without a lock change, a toolchain added to the Putnami home moves what
	// no journal sees: the run is computed whole. The witness is the stat of
	// the store's directory, which a toolchain of another name moves.
	settled("after the provisioning install")
	if err := os.MkdirAll(filepath.Join(os.Getenv("PUTNAMI_HOME"), "toolchains", "other"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, d = served("after an install alone"); d.ChangedTree || d.Answerable || !strings.Contains(d.Reason, "a witness outside the worktree moved") {
		t.Errorf("after an install alone: %+v, want the run unanswerable for the moved toolchain store", d)
	}
}
