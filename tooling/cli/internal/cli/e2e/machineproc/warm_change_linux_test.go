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

// TestAChangedLeafRunWorksOnlyOnWhatItReaches counts, phase by phase, the
// work of a run a warm worker serves after one leaf file of one project
// changed, without measuring time. The fixture plans 9 tasks, 3 per project;
// the change reaches the 3 of its project. Each count is bounded by what the
// change reaches, plus the fixed part named here:
//
//   - load: no workspace is loaded, neither by App.Run before it dispatches
//     nor by the engine: both take what the held run loaded, since no changed
//     path is a file they read;
//   - plan: no plan is computed: the held plan is the plan of the tree;
//   - keys: the 3 tasks the change reaches are keyed, the 6 others answered
//     from the held run;
//   - cache: only those 3 are looked up in the store;
//   - read: the file index reads or answers only the files those 3 keys read,
//     the project's 3 files, plus the fixed part: the version snapshot's
//     dirty hash, which Git computes, reads nothing through it;
//   - report: the session records the 9 tasks; the 6 answered replay their
//     held result, with no lookup.
//
// The run gives the tasks, keys and exit code a run in its own process gives
// on the same tree. A changed project configuration is read again alone,
// plans again only the units of the projects it reaches, and keys and looks
// up only the tasks it reaches, the 3 whose keys read it; the workspace's
// configuration reaches what the run loads and plans: that run loads and
// plans again. Each gives the same keys too.
func TestAChangedLeafRunWorksOnlyOnWhatItReaches(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "single-engine", "a-changed-leaf-run-works-only-on-what-it-reaches")
	spectest.Proves(t, "cli/job-planning-execution", "single-engine", "a-warm-project-configuration-change-plans-only-what-it-reaches")
	clitest.RequireShell(t)
	clitest.UnsetHostRunEnvironment(t)
	aHomeOfItsOwn(t)
	root := clitest.CountsFixture(t, 3, false)
	clitest.WriteFile(t, filepath.Join(root, ".gitignore"), ".putnami\n.gen\n")
	clitest.RunGit(t, root, "add", "-A")
	clitest.RunGit(t, root, "commit", "-m", "ignore the run's state")
	if err := os.MkdirAll(filepath.Join(root, ".putnami"), 0o755); err != nil {
		t.Fatal(err)
	}
	args := []string{"lint,test,build", "--all"}
	startSupervisor(t)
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
	sameAsItsOwnProcess := func(step string, tasks []string) {
		t.Helper()
		t.Setenv(machineproc.Env, "off")
		if code, out := clitest.RunGateArgs(t, root, args...); code != 0 {
			t.Fatalf("%s: exit %d in its own process\n%s", step, code, out)
		}
		own := latestTasks(t, root)
		if got, want := strings.Join(normalize(tasks), "\n"), strings.Join(normalize(own), "\n"); got != want || len(own) != 9 {
			t.Errorf("%s: tasks or keys differ, or are not the 9 asked\nthrough the worker:\n%s\nin its own process:\n%s", step, got, want)
		}
	}
	// settled waits until the worker holds what the run's phases computed:
	// its settling run, answered from the plans the run left, holds them with
	// the engine run that planned it.
	settled := func(step string) {
		t.Helper()
		if d := awaitSettled(t, step); d.Kept != "kept" || !d.Answered {
			t.Fatalf("%s: the settling run %+v, want it answered and kept", step, d)
		}
	}

	_, cold := served("the cold run")
	// The cold run loads and plans, its first-use install included, and
	// looks up every task.
	if cold.WorkspaceLoads == 0 || cold.PlansComputed == 0 || cold.CacheLookups != 9 {
		t.Fatalf("the cold run: %+v, want loads, plans and 9 lookups", cold)
	}
	settled("after the cold run")

	leaf := filepath.Join(root, "apps", "p001", "src.txt")
	clitest.WriteFile(t, leaf, "p001 edited\n")
	tasks, d := served("after a leaf change")
	t.Logf("after a leaf change: %+v", d)
	if !d.ChangedTree || !strings.Contains(d.Reason, leaf) {
		t.Fatalf("after a leaf change: %+v, want the change weighed", d)
	}
	// Load and plan.
	if d.WorkspaceLoads != 0 || d.PlansComputed != 0 || !d.DispatchHeld || !d.PlanSkipped || d.Replanned != "" {
		t.Errorf("after a leaf change: %d workspace loads and %d plans (replanned: %q), want none", d.WorkspaceLoads, d.PlansComputed, d.Replanned)
	}
	// Keys.
	if d.TasksKeyed != 3 || d.TasksAnswered != 6 {
		t.Errorf("after a leaf change: %d tasks keyed and %d answered, want 3 and 6", d.TasksKeyed, d.TasksAnswered)
	}
	// Cache: the 3 keyed tasks are looked up; an answered task is not, and
	// the report replays its held result without reading its entry.
	if d.CacheLookups != 3 {
		t.Errorf("after a leaf change: %d tasks looked up, want 3", d.CacheLookups)
	}
	// Reads: each of the three keys reads its project's two files, its
	// source and its configuration, the latter as its content and as its
	// configuration layer: 4 answers or reads of the file index per key.
	if n := d.DigestsAnswered + d.FilesRead; n == 0 || n > perKeyReads*d.TasksKeyed {
		t.Errorf("after a leaf change: the file index answered %d digests and read %d files, want at most %d per key keyed",
			d.DigestsAnswered, d.FilesRead, perKeyReads)
	}
	// Report: every planned task is recorded.
	if len(tasks) != 9 {
		t.Errorf("after a leaf change: the session records %d tasks, want 9", len(tasks))
	}
	sameAsItsOwnProcess("after a leaf change", tasks)

	// A project's configuration is read again alone: App.Run and the engine
	// take the rest of what the held run loaded, and the plan takes the held
	// units whose keys hold. A configuration rewritten with the same content
	// plans no unit again.
	settled("after the leaf change")
	config := filepath.Join(root, "apps", "p001", "putnami.json")
	data, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, config, string(data)+"\n")
	tasks, d = served("after a configuration rewrite")
	t.Logf("after a configuration rewrite: %+v", d)
	if d.WorkspaceLoads != 0 || d.PlansComputed != 0 || !d.DispatchHeld || d.ProjectsReloaded != 1 || d.Replanned != "" {
		t.Errorf("after a configuration rewrite: %+v, want the configuration read again alone, for %s", d, config)
	}
	if d.UnitsComputed != 0 || d.UnitsReused == 0 {
		t.Errorf("after a configuration rewrite: %d units computed and %d reused, want every unit reused", d.UnitsComputed, d.UnitsReused)
	}
	// The keys of p001's 3 tasks read its configuration: they are keyed and
	// looked up, and the 6 others answered from the held run.
	if d.TasksKeyed != 3 || d.TasksAnswered != 6 || d.CacheLookups != 3 {
		t.Errorf("after a configuration rewrite: %d tasks keyed, %d answered and %d looked up, want 3, 6 and 3",
			d.TasksKeyed, d.TasksAnswered, d.CacheLookups)
	}
	sameAsItsOwnProcess("after a configuration rewrite", tasks)

	// An option of the project plans again the units of that project alone.
	settled("after the configuration rewrite")
	clitest.WriteFile(t, config, `{"name":"p001","extensions":["@fixture/counts"],"options":{"test":{"edited":true}}}`)
	tasks, d = served("after a configuration change")
	t.Logf("after a configuration change: %+v", d)
	if d.WorkspaceLoads != 0 || d.PlansComputed != 0 || d.ProjectsReloaded != 1 ||
		!slices.Equal(d.ProjectsReplanned, []string{"/apps/p001"}) || d.UnitsComputed == 0 || d.UnitsReused == 0 {
		t.Errorf("after a configuration change: %+v, want the units of /apps/p001 alone planned again", d)
	}
	if d.TasksKeyed != 3 || d.TasksAnswered != 6 || d.CacheLookups != 3 {
		t.Errorf("after a configuration change: %d tasks keyed, %d answered and %d looked up, want 3, 6 and 3",
			d.TasksKeyed, d.TasksAnswered, d.CacheLookups)
	}
	sameAsItsOwnProcess("after a configuration change", tasks)

	// The workspace's configuration reaches what the run loads and plans.
	settled("after the configuration change")
	wsConfig := filepath.Join(root, "putnami.workspace.json")
	if data, err = os.ReadFile(wsConfig); err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, wsConfig, string(data)+"\n")
	tasks, d = served("after a workspace configuration change")
	if d.WorkspaceLoads != 2 || d.PlansComputed != 1 || !strings.Contains(d.Reason, wsConfig) {
		t.Errorf("after a workspace configuration change: %+v, want App.Run and the engine to load and plan, for %s", d, wsConfig)
	}
	sameAsItsOwnProcess("after a workspace configuration change", tasks)
}

// perKeyReads is what the key of a task of the fixture reads through the
// file index: its project's source and configuration, the configuration both
// as content and as its configuration layer.
const perKeyReads = 4
