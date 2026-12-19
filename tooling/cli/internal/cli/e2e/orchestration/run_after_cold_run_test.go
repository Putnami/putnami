package orchestration

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/planner"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// runWork is the work one run of the CLI did in its own process, without the
// machine process: the plans it computed, the task keys it derived, the file
// contents it read, by path, and the processes it started, as the run's
// orchestration ledger reports them.
type runWork struct {
	plans, keys int64
	read        []string
	ledger      string
}

func (w runWork) String() string {
	return fmt.Sprintf("plans %d · keys %d · reads %d · %s", w.plans, w.keys, len(w.read), w.ledger)
}

// countRun runs the CLI once in the workspace at root and returns the work it
// did. It fails the test unless the command exits 0.
func countRun(t *testing.T, root string, args ...string) runWork {
	t.Helper()
	var mu sync.Mutex
	var read []string
	restore := fileindex.ObserveReads(func(path, _ string) {
		mu.Lock()
		read = append(read, path)
		mu.Unlock()
	})
	defer restore()
	plans, keys, reads := planner.PlansComputed(), cachekey.KeysComputed(), fileindex.ContentReads()
	code, out := clitest.RunGateArgs(t, root, append(slices.Clone(args), "--output=json")...)
	if code != 0 {
		t.Fatalf("putnami %s exit %d:\n%s", strings.Join(args, " "), code, out)
	}
	work := runWork{
		plans:  planner.PlansComputed() - plans,
		keys:   cachekey.KeysComputed() - keys,
		ledger: clitest.ParseCounts(t, out).Ledger(),
	}
	mu.Lock()
	defer mu.Unlock()
	if int64(len(read)) != fileindex.ContentReads()-reads {
		t.Fatalf("the run read %d file contents, %d of them observed", fileindex.ContentReads()-reads, len(read))
	}
	for _, path := range read {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			t.Fatal(err)
		}
		work.read = append(work.read, filepath.ToSlash(rel))
	}
	slices.Sort(work.read)
	return work
}

// afterColdRunLedger is the work the unchanged run right after a cold run
// still does that the unchanged run after it does not, each with the reason
// that requires it. The file index and the input record trust a stat only
// when every time it carries is older than the clock of the run that records
// it by the coarsest tick a filesystem keeps (fileindex.Margin), and that
// clock is read when the run starts: whatever a run writes, it cannot record,
// and the run after it reads it once.
//
//   - keys: every task. A run keeps the keys it computed with the stats of
//     the worktree it took before it keyed anything, and the next run keys
//     again each task whose key reads a file that moved since; the cold
//     run's tasks wrote their outputs after it took them, some of which no
//     key reads, and a moved file no key reads may move what the run loaded,
//     as a machine worker weighs it, so the next run keys every task. The
//     unchanged run after it keys none.
//   - reads: the outputs the cold run's tasks wrote. The run after it digests
//     each to check that the work tree still holds what the cache entry
//     restored; a stat recorded in the tick of the write could hide a
//     rewrite of the same size in that tick.
//   - git status and ls-files: the cold run's tasks write their outputs in
//     directories Git ignores, inside the project's directory. That moves
//     the project directory's stat, which witnesses the work tree's status,
//     and adds a name to the directories the ignored listing walks, so both
//     answers are read again once, and kept from then on.
var afterColdRunLedger = struct {
	keys  int64
	reads []string
	git   string
}{
	keys: 6,
	reads: []string{
		".putnami/out/lib/~test/coverage.html",
		".putnami/out/lib/~test/coverage.out",
		".putnami/out/lib/~test/putnami-evidence.jsonl",
		".putnami/out/lib/~test/test-identity.json",
		"lib/.gen/generate-result.json",
		"lib/.gen/version.json",
	},
	git: "engine git 4 · other 1 | engine git ls-files 2 · status 2 | jobs none | jobs git none",
}

// TestTheRunAfterAColdRunDoesTheWorkOfARunInARow holds, without the machine
// process, that a cold run leaves what the next run needs: the unchanged run
// right after it computes no plan and no key, reads no file and starts no
// program that the unchanged run after that does not, but the work
// afterColdRunLedger lists with its reason. The unchanged run after it keys
// no task: it looks each up at the key the run before kept.
func TestTheRunAfterAColdRunDoesTheWorkOfARunInARow(t *testing.T) {
	repotest.Require(t)
	proves := keepFragmentDir(t)
	clitest.RequireShell(t)
	tc := extensionCaseNamed(t, "go")
	// The case's lint tools are not what this test counts: test and build
	// generate, compile and test the project, and run every phase of a run.
	tc.provisioned = nil
	tc.command = []string{"test,build", "--all", "--max-parallel", "1"}
	root := prepareExtensionCase(t, t.TempDir(), tc)
	// Each run starts a margin after the one before it, so that what a run
	// leaves is old enough for the next one to trust: the fixture's files
	// before the cold run, the cold run's outputs before the next.
	settle := func() { time.Sleep(fileindex.Margin + 100*time.Millisecond) }
	settle()
	started := time.Now()
	cold := countRun(t, root, tc.command...)
	settle()
	first := countRun(t, root, tc.command...)
	settle()
	second := countRun(t, root, tc.command...)
	t.Logf("cold run:       %s", cold)
	t.Logf("run after it:   %s\n  read %v", first, first.read)
	t.Logf("run after that: %s\n  read %v", second, second.read)

	if cold.keys == 0 || len(cold.read) == 0 {
		t.Fatalf("the cold run keyed %d tasks and read %d files: the counts count nothing", cold.keys, len(cold.read))
	}
	if first.plans != second.plans || second.keys != 0 || first.keys > afterColdRunLedger.keys {
		t.Errorf("the run after the cold run computed %d plans and %d keys, the run after it %d and %d; want as many plans, "+
			"at most %d keys and none", first.plans, first.keys, second.plans, second.keys, afterColdRunLedger.keys)
	}
	if len(second.read) != 0 {
		t.Errorf("an unchanged run in a row read %v, want nothing", second.read)
	}
	holdCeiling(t, "an unchanged run in a row", second.ledger, "engine other 1 | engine git none | jobs none | jobs git none")
	holdCeiling(t, "the run after the cold run", first.ledger, afterColdRunLedger.git)
	for _, rel := range first.read {
		if !slices.Contains(afterColdRunLedger.reads, rel) {
			t.Errorf("the run after the cold run read %s, which the ledger does not list", rel)
			continue
		}
		info, err := os.Stat(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		if info.ModTime().Before(started) {
			t.Errorf("the run after the cold run read %s, which the cold run did not write", rel)
		}
	}
	if !t.Failed() {
		proves("cli/job-planning-execution", "single-engine",
			"without-it-the-run-after-a-cold-run-does-the-work-of-a-run-in-a-row")
		// The go case's workspace configures Go settings and a module proxy,
		// and the unchanged run in a row keyed no task and started no job. It
		// needs no provisioned lint tool, so a machine without them proves it
		// too, where TestTheExtensionCounts skips the go case.
		proves("cli/task-environment", "an-unchanged-go-workspace-with-settings-executes-no-task",
			"the-go-case-with-settings-settles")
		// The Go extension declares its environment catalog, the cold run
		// keyed and executed the case's tasks, and the unchanged run in a row
		// keyed none and started no job. TestTheExtensionCounts proves it too
		// on a machine that has the lint tools its go case provisions.
		proves("cli/task-environment", "a-key-reads-the-environment-its-catalog-names",
			"an-unchanged-stack-workspace-with-a-catalog-executes-no-task")
	}

}

// TestARunInARowReadsNoMachineFileANullDeviceNames holds that a machine file
// a variable points at /dev/null, as a CI runner points GIT_CONFIG_GLOBAL and
// GIT_CONFIG_SYSTEM to turn git's user and system configuration off, is no
// file a run reads: the go case keys it as absent, and an unchanged run in a
// row reads nothing.
func TestARunInARowReadsNoMachineFileANullDeviceNames(t *testing.T) {
	repotest.Require(t)
	clitest.RequireShell(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	tc := extensionCaseNamed(t, "go")
	tc.provisioned = nil
	tc.command = []string{"build", "--all", "--max-parallel", "1"}
	root := prepareExtensionCase(t, t.TempDir(), tc)
	settle := func() { time.Sleep(fileindex.Margin + 100*time.Millisecond) }
	settle()
	countRun(t, root, tc.command...)
	settle()
	countRun(t, root, tc.command...)
	settle()
	if again := countRun(t, root, tc.command...); len(again.read) != 0 {
		t.Errorf("an unchanged run in a row with GIT_CONFIG_GLOBAL and GIT_CONFIG_SYSTEM at %s read %v, want nothing", os.DevNull, again.read)
	}
}

// keepFragmentDir returns what publishes a proof of t once the test cleared
// the host's run environment (clitest.UnsetHostRunEnvironment), which clears
// the directory the Putnami test adapter gave this process for its proofs
// too: the proof is published there, as budgetsPrelude publishes its
// measurements.
func keepFragmentDir(t *testing.T) func(feature, requirement, check string) {
	t.Helper()
	fragments := os.Getenv(spectest.FragmentDirEnv)
	return func(feature, requirement, check string) {
		t.Helper()
		if fragments != "" {
			t.Setenv(spectest.FragmentDirEnv, fragments)
		}
		spectest.Proves(t, feature, requirement, check)
	}
}

func extensionCaseNamed(t *testing.T, name string) extensionCase {
	t.Helper()
	for _, tc := range extensionCases {
		if tc.name == name {
			return tc
		}
	}
	t.Fatalf("no extension case %q", name)
	return extensionCase{}
}
