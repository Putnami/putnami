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
// The tests swap the process streams and the working directory, and set the
// environment of the runs they count, so no two of them share a test binary
// at once: within a binary they run one after another, and the repository
// suite runs each in a process of its own (markedrun's processPerTest).
package orchestration

import (
	"os"
	"path/filepath"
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
	if runAsFakeGo() {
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
	os.Exit(clitest.Main(m))
}
