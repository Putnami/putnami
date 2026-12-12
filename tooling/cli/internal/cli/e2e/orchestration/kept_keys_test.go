package orchestration

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	"go.putnami.dev/tooling/cli/internal/hometest"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
)

// TestWithoutTheMachineProcessAChangeKeysOnlyWhatItReaches holds that a run
// in its own process keys only the tasks an edit of one project's file
// reaches, executes only those, and starts every other task at the key a run
// computes in full: each job starts at the key the run's precompute derives
// from the tree as it stands. It holds the same after a run that executed.
func TestWithoutTheMachineProcessAChangeKeysOnlyWhatItReaches(t *testing.T) {
	clitest.RequireShell(t)
	clitest.UnsetHostRunEnvironment(t)
	hometest.Temp(t)
	t.Setenv("PUTNAMI_STORE_DIR", filepath.Join(t.TempDir(), "store"))
	root := clitest.CountsFixture(t, 5, false)
	command := []string{"lint,test,build", "--all"}
	settle := func() { time.Sleep(fileindex.Margin + 100*time.Millisecond) }

	// run runs the command once and returns the jobs it executed and the
	// keys it derived in full, besides those its trace precomputed.
	run := func(trace bool) (executed []string, keyed int64, summary keyTraceSummary) {
		t.Helper()
		var keyTrace *scheduler.KeyTrace
		stop := func() {}
		if trace {
			keyTrace, stop = scheduler.TraceKeys()
		}
		before := cachekey.KeysComputed()
		executed, ended := clitest.ExecutedTasks(t, root, command...)
		keyed = cachekey.KeysComputed() - before
		stop()
		if ended != 15 {
			t.Fatalf("the run ended %d tasks, want 15", ended)
		}
		if trace {
			summary = holdPrecomputedKeys(t, keyTrace)
			keyed -= int64(summary.precomputed)
		}
		slices.Sort(executed)
		return executed, keyed, summary
	}
	edit := func(project string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "apps", project, "src.txt"), []byte(project+" edited\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		settle()
	}

	settle()
	if executed, _, _ := run(false); len(executed) != 15 {
		t.Fatalf("the cold run executed %v, want every task", executed)
	}
	settle()
	if executed, keyed, _ := run(false); len(executed) != 0 || keyed != 0 {
		t.Errorf("the unchanged run after the cold run executed %v and keyed %d tasks, want none", executed, keyed)
	}

	for _, project := range []string{"p001", "p003"} {
		edit(project)
		want := []string{"/apps/" + project + ":build~build", "/apps/" + project + ":lint~lint", "/apps/" + project + ":test~test"}
		executed, keyed, summary := run(true)
		if !slices.Equal(executed, want) || keyed != 3 {
			t.Errorf("after an edit of %s, the run executed %v and keyed %d tasks, want %v and 3", project, executed, keyed, want)
		}
		if summary.traced != 15 || summary.precomputed != 15 {
			t.Errorf("after an edit of %s, the trace is %s, want 15 jobs, each precomputed", project, summary)
		}
		settle()
	}
	if executed, keyed, _ := run(false); len(executed) != 0 || keyed != 0 {
		t.Errorf("the unchanged run after them executed %v and keyed %d tasks, want none", executed, keyed)
	}
	if !t.Failed() {
		spectest.Proves(t, "cli/job-planning-execution", "single-engine",
			"without-it-a-changed-tree-run-keys-only-what-the-change-reaches")
	}
}
