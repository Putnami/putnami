// Package orchestration holds the orchestration counts of this repository
// under their ceilings: what a run of the real CLI starts, read from its
// run.orchestration report, for the engine and for each extension built here.
// These are tests of this repository only: they run when Putnami changes and
// never in a consumer workspace.
//
// A count below its ceiling passes with no edit. A pull request that raises a
// count raises its ceiling here and says why next to it, in one short
// comment. The engine's allocations per task (engine_cpu_test.go) are held
// within a margin of their baseline either way, so a change that lowers them
// past it lowers the baseline. Wall times are not tested: they are read from the tooling bench.
//
// The budgets of the CLI's hot paths (budgets_test.go) are the exception to
// "here": their tests publish what they measure and hold nothing, and each
// budget is a threshold of tooling/cli/features/hot-path-budgets.json, which
// the spec gate holds the measure to. A pull request that raises one raises
// it there and in the sentence of tooling/cli/specs/hot-path-budgets.json that
// states it.
//
// Each test runs the real CLI in a fixture workspace and reads the counts from
// its run.orchestration report (clitest.RunCounts; the report is described in
// protocols/cli/doc/02-result-v2.md#orchestration-report). Each extension case
// holds two ceiling ledgers, one line each: the run with --no-cache, every
// task executed, and the plan of the unchanged workspace; a third run of the
// unchanged workspace from the cache holds the tasks it executes. A ledger
// names every process kind the engine started, its git calls by subcommand,
// then the CLI starts and git calls of the jobs. The tools jobs run (go, bun,
// cargo) are the jobs' work and are left out. Each extension built here is
// either the subject of a case or listed in skippedExtensions with the reason
// it holds no count (TestEveryExtensionBuiltHereIsCounted).
//
// What each count is, and how it is lowered:
//
//   - Git calls per job: the engine's git calls on runs of 6 and 15 tasks,
//     whose difference is held at 0, and the git calls of the SDK jobs by
//     subcommand. The engine reads the tree once per run and hands its facts
//     to jobs in the job context; it reads the index and the work tree
//     in-process and asks Git only for objects, status, refs and the states
//     its reader does not read.
//   - Processes started by planning an unchanged workspace: every process
//     --dry-run starts (git, toolchain probes, control processes), read from
//     the process-wide ledger around the plan (clitest.PlanCounts). A probe or
//     a read that does not depend on the change is answered from what the
//     run already knows, or from state kept between runs.
//   - Tasks a second run executes: the tasks a run of the unchanged workspace
//     executes once a first run filled the cache (clitest.ExecutedTasks).
//     Most cases execute none, but the tasks a case names as never served
//     from the cache, each with its reason. A key reads only what the tree
//     holds: a fixture ignores .gen as putnami init writes it, no lint
//     rewrites what another task generated, and a fixture's sources are
//     written as its lint formats them.
//   - CLI starts per job: the putnami processes the SDK jobs start, such as a
//     registry credential a job resolves itself. The engine materializes what
//     jobs ask the CLI for once per run (and, for a task that declares
//     nativeRegistryCredential, once per origin and per 4-minute window) and
//     hands it to them.
//   - Extension processes per run: the job, batch and control processes the
//     engine starts. Ready tasks share a batch process, or one extension
//     process runs many jobs.
//   - Engine cost per task: the CLI process's own CPU, and the heap objects
//     and bytes it allocates, per task on 300 and on 1,200 trivial batchable
//     tasks run with --no-cache on four workers, each the least of three runs
//     after a first one. The CPU per task may grow 1.5 times from the smaller
//     plan to the larger, and the objects or bytes per task on the larger plan
//     may move 1.25 or 1.5 times, either way, from their committed baselines:
//     a count that falls past its margin fails too, so the change that lowers
//     it lowers the baseline. No time is read against a fixed threshold, since
//     a host's speed and load move it by a factor of three. Work the engine
//     repeats per task or per pending candidate is done once per run, or once
//     per job. The race detector multiplies the CPU, so a run with -race
//     skips that test.
//   - Work of the run after a cold run: without the machine process, the
//     plans, task keys, file reads and ledger of the Go case's test,build over
//     a cold run and two unchanged runs. The run right after the cold run
//     keys every task again and reads what afterColdRunLedger lists, each with
//     its reason; the run after it keys no task and looks each up at the key
//     the run before kept (.putnami/kept-keys). Work the first does that the
//     second does not is state the cold run leaves, or a cost the ledger lists
//     with the correctness reason that requires it.
//
// The tests swap the process streams and the working directory, and set the
// environment of the runs they count, so no two of them share a test binary
// at once: within a binary they run one after another, and the repository
// suite runs each in a process of its own (markedrun's processPerTest).
package orchestration

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// repoRoot is the root of this repository, absolute, since the CLI runs change
// the working directory.
var repoRoot string

// sharedGoCache and sharedArtifacts are the Go cache root and the artifact
// store the runner of the marked tests shares (repotest.SharedGoCacheEnv),
// read before a test unsets the PUTNAMI_* variables of the host
// (clitest.UnsetHostRunEnvironment).
var sharedGoCache, sharedArtifacts string

func TestMain(m *testing.M) {
	// Started as go, the binary is the fake go command of the cold-run test
	// and never runs a test.
	if runAsFakeGo() || runAsFakeTool() {
		return
	}
	clitest.AnswerRegistryTokenSeam()
	// Started by the machine process's supervisor, the binary is its
	// supervisor or a worker (warm_change_test.go).
	clitest.ServeMachineRole()
	abs, err := filepath.Abs("../../../../../..")
	if err != nil {
		panic(err)
	}
	repoRoot = abs
	sharedGoCache = os.Getenv(repotest.SharedGoCacheEnv)
	sharedArtifacts = os.Getenv(repotest.SharedArtifactDirEnv)
	// The first run of a process reports the process since it started; this
	// clock takes that place, so every run a test counts reports its own share.
	scheduler.NewOrchestrationClock()
	// A run counts one seam call per host however long it takes.
	scheduler.HoldNativeCredentialsForTest(time.Hour)
	if runtime.GOOS == "windows" {
		// A run keeps no settings answer there: the platform exposes no
		// change time to hold it under.
		os.Exit(clitest.Main(m))
	}
	path, err := ownPath(os.Getenv("PATH"))
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("PATH", path); err != nil {
		panic(err)
	}
	code := clitest.Main(m)
	_ = os.RemoveAll(path)
	os.Exit(code)
}

// ownPath returns a new directory that links the programs of the directories
// path names, the first of each name, as a lookup finds it.
//
// No other process writes it. A run keeps the answer of a toolchain's settings
// command, which the tests count on, only when no directory of PATH changed
// since a margin (fileindex.Margin) before the command, and other processes
// write the directories of the PATH the tests inherit: each ./putnamiw stamps
// its use in the directory of the CLI, which is one of them.
func ownPath(path string) (string, error) {
	dir, err := os.MkdirTemp("", "putnami-orchestration-path-")
	if err != nil {
		return "", err
	}
	for _, from := range filepath.SplitList(path) {
		if !filepath.IsAbs(from) {
			continue
		}
		// A directory that is absent or cannot be listed links nothing.
		entries, _ := os.ReadDir(from)
		for _, entry := range entries {
			program := filepath.Join(from, entry.Name())
			info, err := os.Stat(program)
			if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
				continue
			}
			if err := os.Symlink(program, filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, fs.ErrExist) {
				return "", err
			}
		}
	}
	return dir, nil
}
