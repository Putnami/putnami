package orchestration

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/procstat"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	"go.putnami.dev/tooling/cli/internal/hometest"
)

// The budgets of the CLI's hot paths (specs/hot-path-budgets.json). Each test below
// measures one hot path on a generated workspace and publishes what it
// measured through spectest.ObserveMeasurement, and nothing else: the budget
// is authored in features/hot-path-budgets.json only, and the spec gate recomputes
// the verdict from it, so a change that exceeds one fails the gate with the
// measured value and the budget.
//
// Every measure is a count the host's speed and load do not change: the
// processes the engine starts, the file contents it reads, and the heap
// objects it allocates per project or per task. Wall times are not measured.
const budgetsFeature = "cli/hot-path-budgets"

// budgetProjects is the size of the workspaces the budgets are measured on:
// large enough that the cost per project or per task dominates what any
// command spends once, small enough to run in a few seconds.
const budgetProjects = 60

// measured is what one invocation of the CLI cost the engine: the processes
// it started, of every kind, and the heap objects it allocated.
type measured struct {
	processes int64
	allocs    uint64
}

// measure runs the CLI once in the workspace at root and returns what it cost
// the engine. It fails the test unless the command exits 0.
func measure(t *testing.T, root string, args ...string) measured {
	t.Helper()
	clitest.AntedateGitState(t, root)
	before := procstat.Take()
	var beforeMem, afterMem runtime.MemStats
	runtime.ReadMemStats(&beforeMem)
	code, out := clitest.RunGateArgs(t, root, args...)
	runtime.ReadMemStats(&afterMem)
	after := procstat.Take()
	if code != 0 {
		t.Fatalf("putnami %s exit %d:\n%s", strings.Join(args, " "), code, out)
	}
	var processes int64
	for _, kind := range procstat.Kinds {
		processes += after.Of(kind).Starts - before.Of(kind).Starts
	}
	return measured{processes: processes, allocs: afterMem.Mallocs - beforeMem.Mallocs}
}

// budgetsPrelude prepares a budget test: the host's run environment is
// cleared, the store and the home are the test's own, and the allocation
// counts, which the race detector multiplies, are not taken under it. It
// returns what publishes the test's measurements.
func budgetsPrelude(t *testing.T) observer {
	t.Helper()
	// Clearing the host's run environment clears the directory the Putnami
	// test adapter gave this process for its fragments too; the measurements
	// are published there once the CLI no longer runs.
	fragments := os.Getenv(spectest.FragmentDirEnv)
	clitest.RequireShell(t)
	clitest.UnsetHostRunEnvironment(t)
	if raceEnabled {
		t.Skip("the race detector changes what the engine allocates")
	}
	hometest.Temp(t)
	t.Setenv("PUTNAMI_STORE_DIR", filepath.Join(t.TempDir(), "store"))
	return observer{t: t, fragments: fragments}
}

// observer publishes the measurements of one budget test.
type observer struct {
	t         *testing.T
	fragments string
}

func (o observer) observe(requirement, check, metric, aggregation string, value float64, unit string) {
	o.t.Helper()
	o.t.Logf("%s: %s = %g %s", requirement, metric, value, unit)
	if o.fragments != "" {
		o.t.Setenv(spectest.FragmentDirEnv, o.fragments)
	}
	spectest.ObserveMeasurement(o.t, budgetsFeature, requirement, check, spectest.Measurement{
		Name: metric, Aggregation: aggregation, Value: value, Unit: unit,
	})
}

// TestTheDiscoveryBudget measures workspace discovery and the project graph
// in a CLI process already started, which is what an invocation of the binary
// adds to its package initialization: listing the projects of a workspace
// loads its manifests and its graph, and starts no process.
func TestTheDiscoveryBudget(t *testing.T) {
	o := budgetsPrelude(t)
	root := clitest.CountsFixture(t, budgetProjects, false)
	measure(t, root, "projects", "list", "--output=json")
	listing := measure(t, root, "projects", "list", "--output=json")
	o.observe("discovery-starts-no-process", "listing-the-projects-starts-no-process",
		"discovery.processes", "value", float64(listing.processes), "processes")
	o.observe("discovery-allocations", "listing-the-projects-allocates-within-its-budget",
		"discovery.allocations", "avg", float64(listing.allocs)/budgetProjects, "allocations-per-project")
}

// TestTheSelectionBudget measures project selection over the graph: an
// impacted selection after one project changed, planned without running.
func TestTheSelectionBudget(t *testing.T) {
	o := budgetsPrelude(t)
	root := clitest.CountsFixture(t, budgetProjects, false)
	clitest.WriteFile(t, filepath.Join(root, "apps", "p001", "src.txt"), "changed\n")
	measure(t, root, "build", "--impacted", "--baseline", "HEAD", "--dry-run")
	selection := measure(t, root, "build", "--impacted", "--baseline", "HEAD", "--dry-run")
	o.observe("selection-processes", "an-impacted-selection-starts-at-most-its-budget-of-processes",
		"selection.processes", "value", float64(selection.processes), "processes")
	o.observe("selection-allocations", "an-impacted-selection-allocates-within-its-budget",
		"selection.allocations", "avg", float64(selection.allocs)/budgetProjects, "allocations-per-project")
}

// TestThePlanningBudget measures planning a run of every task of the
// workspace, keyed to show what the cache serves, without executing it.
func TestThePlanningBudget(t *testing.T) {
	o := budgetsPrelude(t)
	root := clitest.CountsFixture(t, budgetProjects, false)
	measure(t, root, "lint,test,build", "--all", "--dry-run")
	plan := measure(t, root, "lint,test,build", "--all", "--dry-run")
	tasks := float64(3 * budgetProjects)
	o.observe("planning-processes", "planning-starts-at-most-its-budget-of-processes",
		"planning.processes", "value", float64(plan.processes), "processes")
	o.observe("planning-allocations", "planning-allocates-within-its-budget",
		"planning.allocations", "avg", float64(plan.allocs)/tasks, "allocations-per-task")
}

// TestTheCachedRunBudget measures a run of an unchanged workspace whose every
// task the cache serves: it computes every cache key, hashes its inputs from
// the file index, looks each entry up and serves it, and starts no process.
func TestTheCachedRunBudget(t *testing.T) {
	o := budgetsPrelude(t)
	root := clitest.CountsFixture(t, budgetProjects, false)
	// .putnami holds what runs write, which Git ignores: a run that wrote in
	// the work tree would change what Git answers.
	clitest.WriteFile(t, filepath.Join(root, ".gitignore"), ".putnami/\n")
	clitest.RunGit(t, root, "add", ".gitignore")
	clitest.RunGit(t, root, "commit", "-m", "ignore .putnami")
	args := []string{"lint,test,build", "--all", "--output=json"}
	// The first run executes every task; the next ones record, once the
	// fixture's writes are a margin older than the file index's clock, what
	// the margin left out.
	for range 3 {
		measure(t, root, args...)
		time.Sleep(fileindex.Margin + 100*time.Millisecond)
	}
	reads := fileindex.ContentReads()
	unchanged := measure(t, root, args...)
	reads = fileindex.ContentReads() - reads
	tasks := float64(3 * budgetProjects)
	o.observe("cached-run-starts-no-process", "an-unchanged-run-starts-no-process",
		"cached-run.processes", "value", float64(unchanged.processes), "processes")
	o.observe("input-hashing-reads-no-content", "an-unchanged-run-reads-no-file-content",
		"input-hashing.content-reads", "value", float64(reads), "reads")
	o.observe("cached-run-allocations", "an-unchanged-run-allocates-within-its-budget",
		"cached-run.allocations", "avg", float64(unchanged.allocs)/tasks, "allocations-per-task")
}

// TestTheInputHashingBudget measures hashing the inputs of a cold run on one
// worker: each input file is read at most once for each reading the run
// takes of it, whatever the number of tasks that key on it. The fixture's
// files are first left a margin older than the file index's clock, as a
// checkout's are.
func TestTheInputHashingBudget(t *testing.T) {
	o := budgetsPrelude(t)
	root := clitest.CountsFixture(t, budgetProjects, false)
	time.Sleep(fileindex.Margin + 100*time.Millisecond)
	var mu sync.Mutex
	reads := map[string]int{}
	restore := fileindex.ObserveReads(func(path, variant string) {
		mu.Lock()
		defer mu.Unlock()
		reads[path+"\x00"+variant]++
	})
	// One worker: two tasks that key on the same file at once would each
	// read it before either recorded it, as many times as the host's load
	// lets them overlap.
	cold := measure(t, root, "lint,test,build", "--all", "--max-parallel", "1", "--output=json")
	restore()
	if len(reads) == 0 {
		t.Fatal("the cold run read no file content: the count counts nothing")
	}
	most := 0
	for read, n := range reads {
		if n > 1 {
			t.Logf("read %d times: %s", n, strings.ReplaceAll(read, "\x00", " as "))
		}
		most = max(most, n)
	}
	o.observe("input-hashing-reads-each-file-once", "a-cold-run-reads-each-input-file-at-most-once",
		"input-hashing.reads-per-file", "max", float64(most), "reads")
	// The same run dispatches and executes every task: its job processes
	// and git calls, and what the engine allocates around them.
	tasks := float64(3 * budgetProjects)
	o.observe("cold-run-processes", "a-cold-run-starts-at-most-its-budget-of-processes",
		"cold-run.processes", "value", float64(cold.processes), "processes")
	o.observe("cold-run-allocations", "a-cold-run-allocates-within-its-budget",
		"cold-run.allocations", "avg", float64(cold.allocs)/tasks, "allocations-per-task")
}
