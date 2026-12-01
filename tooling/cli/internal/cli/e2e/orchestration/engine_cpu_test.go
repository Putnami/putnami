package orchestration

import (
	"runtime"
	"testing"
	"time"

	"go.putnami.dev/tooling/cli/internal/cli/clitest"
)

// engineCPUGrowth is the largest ratio of the engine's CPU per task on a plan
// four times as large to that on the smaller plan. An engine whose work per
// task is the same whatever the plan reads below 1.4 on a 4-core Linux
// container, most often below 1.0; work repeated for each pending candidate
// grows with the plan and reads above 1.6.
const engineCPUGrowth = 1.5

// engineThreads is the GOMAXPROCS the test runs the engine with. A Putnami run
// sets GOMAXPROCS to a job's CPU budget, and the test binary inherits it; the
// engine's CPU and its growth depend on it.
const engineThreads = 4

// engineAllocsPerTask and engineAllocBytesPerTask are the baselines: the heap
// objects the engine allocates per task on the larger plan, and their bytes,
// each the least of three runs, read on a 4-core Linux container. Unlike a
// time, neither moves with the host's speed or load: the same tree reads the
// objects within 4 % and the bytes within 25 % whether the host is idle or
// runs three times as many busy threads as it has CPUs, with coverage or
// without. The bytes also follow path lengths and GOGC, so their margin is
// wider; work that allocates few large buffers per task shows in them alone.
const (
	engineAllocsPerTask     = 1300
	engineAllocBytesPerTask = 300_000
)

// engineAllocsMargin and engineAllocBytesMargin are the largest ratios,
// either way, between the engine's allocations per task on the larger plan
// and their baselines. A change that moves a count past its margin moves
// the baseline in the same pull request and says why next to it.
const (
	engineAllocsMargin     = 1.25
	engineAllocBytesMargin = 1.5
)

// TestTheEngineCPUPerTask holds what the engine process spends per task when
// the tasks themselves cost nothing: planning, dispatch, batching and the
// results of trivial batchable tasks, on plans of 300 and 1,200 tasks run in
// batch processes on four workers. It runs with --no-cache, since writing cache
// entries costs file system calls whose CPU depends on the disk, not on the
// engine. Each plan reads the least of three runs after a first one, with the
// engine on engineThreads threads.
//
// No reading is a time: a host's speed and load change the engine's CPU by a
// factor of three on the same tree. Two readings stand for the engine's cost
// instead. The growth of its CPU per task from one plan to the other is a
// ratio of two readings of the same host and run. The heap objects it
// allocates per task on the larger plan, and their bytes, are counts of its
// work that no host changes, held against committed baselines.
//
// Work the scheduler repeats for each pending batchable candidate, such as
// building its whole job context to compute its batch key, adds no process and
// no git call: this test is what notices it, as CPU per task that grows with
// the plan. Work added to every task alike shows as allocations per task.
func TestTheEngineCPUPerTask(t *testing.T) {
	clitest.RequireShell(t)
	clitest.UnsetHostRunEnvironment(t)
	if raceEnabled {
		t.Skip("the race detector multiplies the engine's CPU")
	}
	previous := runtime.GOMAXPROCS(engineThreads)
	t.Cleanup(func() { runtime.GOMAXPROCS(previous) })
	small := leastPerTask(t, 100)
	large := leastPerTask(t, 400)
	growth := float64(large.cpu) / float64(small.cpu)
	t.Logf("engine per task: %s, %d allocations, %d bytes on 300 tasks; %s, %d allocations, %d bytes on 1,200 tasks; CPU growth %.2f (baselines %d allocations, %d bytes)",
		small.cpu, small.allocs, small.bytes, large.cpu, large.allocs, large.bytes, growth,
		engineAllocsPerTask, engineAllocBytesPerTask)
	if growth >= engineCPUGrowth {
		t.Errorf("engine CPU per task grows %.2f times from 300 to 1,200 tasks, at least %.1f: the engine repeats work for each pending task; %s",
			growth, engineCPUGrowth, countsHint)
	}
	holdPerTask(t, "allocations", "engineAllocsPerTask", large.allocs, engineAllocsPerTask, engineAllocsMargin)
	holdPerTask(t, "allocated bytes", "engineAllocBytesPerTask", large.bytes, engineAllocBytesPerTask, engineAllocBytesMargin)
}

// holdPerTask fails the test when got, a count per task on the larger plan,
// is more than margin times its baseline or less than baseline/margin.
func holdPerTask(t *testing.T, what, constant string, got uint64, baseline, margin float64) {
	t.Helper()
	if ratio := float64(got) / baseline; ratio > margin || ratio < 1/margin {
		t.Errorf("engine %s per task = %d on 1,200 tasks, %.2f times its baseline %.0f, beyond %.2f either way: a change that moves the engine's work per task moves %s in the same pull request and says why; %s",
			what, got, ratio, baseline, margin, constant, countsHint)
	}
}

// perTask is the engine's cost per task on one plan: its CPU, the heap
// objects it allocates and their bytes.
type perTask struct {
	cpu           time.Duration
	allocs, bytes uint64
}

// leastPerTask is the least engine CPU, allocations and allocated bytes per
// task, each of three runs of a plan of projects projects, each with three batchable
// tasks, after a first run that writes the workspace's index and first state.
func leastPerTask(t *testing.T, projects int) perTask {
	t.Helper()
	t.Setenv("PUTNAMI_STORE_DIR", t.TempDir())
	root := clitest.CountsFixture(t, projects, true)
	args := []string{"lint,test,build", "--all", "--no-cache", "--max-parallel", "4"}
	clitest.RunCounts(t, root, args...)
	var least perTask
	for range 3 {
		run := clitest.RunCounts(t, root, args...)
		if !run.CPUMeasured {
			t.Skip("this platform measures no process CPU")
		}
		if run.Tasks != 3*projects {
			t.Fatalf("selected tasks = %d, want %d", run.Tasks, 3*projects)
		}
		if cpu := run.EngineCPU / time.Duration(run.Tasks); least.cpu == 0 || cpu < least.cpu {
			least.cpu = cpu
		}
		if allocs := run.EngineAllocs / uint64(run.Tasks); least.allocs == 0 || allocs < least.allocs {
			least.allocs = allocs
		}
		if bytes := run.EngineAllocBytes / uint64(run.Tasks); least.bytes == 0 || bytes < least.bytes {
			least.bytes = bytes
		}
	}
	return least
}
