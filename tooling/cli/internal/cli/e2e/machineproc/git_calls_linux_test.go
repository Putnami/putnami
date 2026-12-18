//go:build linux

package machineproc_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	"go.putnami.dev/tooling/cli/internal/machineproc"
)

// countGitProcesses puts a git first on PATH that records each start, by
// any process (the client, the supervisor, a worker, a job), then runs the
// git found before. The returned function reads the starts since the last
// call, one line of arguments each.
func countGitProcesses(t *testing.T) func() []string {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not on PATH")
	}
	bin := t.TempDir()
	log := filepath.Join(bin, "starts")
	clitest.WriteFile(t, filepath.Join(bin, "git"), "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '"+log+"'\nexec '"+real+"' \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() []string {
		t.Helper()
		data, err := os.ReadFile(log)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.Remove(log); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if text := strings.TrimSpace(string(data)); text != "" {
			return strings.Split(text, "\n")
		}
		return nil
	}
}

// TestTheRunAfterAColdRunStartsNoGitProcess counts the git processes of the
// unchanged run right after a cold run, every process of
// the machine included: in its own process, and as the first request of a
// warm machine process, whose supervisor started after the cold run. Both
// start none, and both give the same tasks. The workspace ran before, as
// one whose dependencies were installed: its .putnami directory exists
// before the cold run, which writes into it.
func TestTheRunAfterAColdRunStartsNoGitProcess(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "single-engine", "the-run-after-a-cold-run-starts-no-git-process")
	clitest.RequireShell(t)
	clitest.UnsetHostRunEnvironment(t)
	args := []string{"lint,test,build", "--all"}
	settle := func() { time.Sleep(fileindex.Margin + 100*time.Millisecond) }
	coldThenUnchanged := func(t *testing.T, served bool) []string {
		t.Helper()
		aHomeOfItsOwn(t)
		root := clitest.WritingCountsFixture(t, 2)
		clitest.WriteFile(t, filepath.Join(root, ".gitignore"), ".putnami\n.gen\n")
		if err := os.MkdirAll(filepath.Join(root, ".putnami"), 0o755); err != nil {
			t.Fatal(err)
		}
		clitest.RunGit(t, root, "add", "-A")
		clitest.RunGit(t, root, "commit", "-m", "ignore the run's state")
		// A status settles the index, as in a workspace committed earlier:
		// files committed within the second Git writes its index are racily
		// clean, and the cold run's status would rewrite the index, which the
		// record does not keep a Git answer under within its margin.
		settle()
		clitest.RunGit(t, root, "status", "--porcelain")
		gitStarts := countGitProcesses(t)
		t.Setenv(machineproc.Env, "off")
		// The workspace ran before: its outputs stay in the worktree. A run
		// that creates them changes what Git lists as untracked, and the next
		// run asks Git again, once.
		if code, out := clitest.RunGateArgs(t, root, args...); code != 0 {
			t.Fatalf("the first run: exit %d\n%s", code, out)
		}
		if code, out := clitest.RunGateArgs(t, root, "cache", "clean"); code != 0 {
			t.Fatalf("cache clean: exit %d\n%s", code, out)
		}
		settle()
		gitStarts()
		if code, out := clitest.RunGateArgs(t, root, args...); code != 0 {
			t.Fatalf("the cold run: exit %d\n%s", code, out)
		}
		// The counter sees git: the cold run reads Git's state through it.
		if cold := gitStarts(); len(cold) == 0 {
			t.Fatal("the cold run started no git process the wrapper saw: the counter does not count")
		}
		settle()
		step := "the unchanged run in its own process"
		if served {
			startSupervisor(t)
			gitStarts()
			step = "the unchanged run, the worker's first request"
			t.Setenv(machineproc.Env, "on")
		}
		code, out := clitest.RunGateArgs(t, root, args...)
		if served {
			if d := awaitMemoryDecision(t, step); !strings.Contains(d.Reason, "not watched before") {
				t.Fatalf("%s: %+v, want the worker's first request", step, d)
			}
		}
		if code != 0 {
			t.Fatalf("%s: exit %d\n%s", step, code, out)
		}
		if calls := gitStarts(); len(calls) != 0 {
			t.Errorf("%s started %d git processes, want none: %q", step, len(calls), calls)
		}
		return latestTasks(t, root)
	}
	var own, answered []string
	t.Run("in its own process", func(t *testing.T) { own = coldThenUnchanged(t, false) })
	t.Run("through a warm machine process", func(t *testing.T) { answered = coldThenUnchanged(t, true) })
	if got, want := strings.Join(normalize(answered), "\n"), strings.Join(normalize(own), "\n"); got != want || len(own) != 6 {
		t.Errorf("tasks differ, or are not the 6 asked\nthrough the worker:\n%s\nin its own process:\n%s", got, want)
	}
}

// TestAnUnchangedRunAWarmWorkerAnswersStartsNoGitProcess counts the git
// processes of an unchanged run, every process of the machine included,
// without measuring time: in its own process, and answered by a warm worker,
// which starts none and gives the same tasks and keys. The worker
// witnesses the index's entries in-process: an entry that moves in the index
// alone, which no file event of the worktree reports, still makes the next
// request unanswerable, and that run gives what a run in its own process
// gives.
func TestAnUnchangedRunAWarmWorkerAnswersStartsNoGitProcess(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "single-engine", "an-answered-unchanged-run-starts-no-git-process")
	clitest.RequireShell(t)
	clitest.UnsetHostRunEnvironment(t)
	aHomeOfItsOwn(t)
	root := clitest.WritingCountsFixture(t, 2)
	clitest.WriteFile(t, filepath.Join(root, ".gitignore"), ".putnami\n.gen\n")
	clitest.RunGit(t, root, "add", "-A")
	clitest.RunGit(t, root, "commit", "-m", "ignore the run's state")
	starts := countGitProcesses(t)
	args := []string{"lint,test,build", "--all"}
	// Each run waits the margin of the input record's clock: a Git answer is
	// kept only once the files it read, the index a status refreshed
	// included, are older than that margin.
	settle := func() { time.Sleep(fileindex.Margin + 100*time.Millisecond) }
	local := func(step string) []string {
		t.Helper()
		t.Setenv(machineproc.Env, "off")
		code, out := clitest.RunGateArgs(t, root, args...)
		if code != 0 {
			t.Fatalf("%s: exit %d in its own process\n%s", step, code, out)
		}
		settle()
		return latestTasks(t, root)
	}
	served := func(step string) ([]string, *machineproc.MemoryDecision) {
		t.Helper()
		t.Setenv(machineproc.Env, "on")
		code, out := clitest.RunGateArgs(t, root, args...)
		d := awaitMemoryDecision(t, step)
		if code != 0 {
			t.Fatalf("%s: exit %d through the worker\n%s", step, code, out)
		}
		settle()
		return latestTasks(t, root), d
	}

	local("the cold run")
	// The counter sees git: the cold run reads Git's state through it.
	if cold := starts(); len(cold) == 0 {
		t.Fatal("the cold run started no git process the wrapper saw: the counter does not count")
	}
	for _, step := range []string{"the first unchanged run", "the second unchanged run"} {
		local(step)
	}
	starts()
	own := local("an unchanged run in its own process")
	// In its own process, a Git answer whose witness a run moves itself is
	// asked again: the ignore check of paths reads the directory .putnami,
	// where each run records its session. The count is reported, not held.
	ownCalls := starts()
	t.Logf("an unchanged run in its own process started %d git processes: %q", len(ownCalls), ownCalls)

	startSupervisor(t)
	settle()
	// Both requests are kept, so no settling run starts in the window that
	// counts the answered run's git processes.
	for _, step := range []string{"the first request", "the second request"} {
		if _, d := served(step); d.Kept != "kept" {
			t.Fatalf("%s: %+v, want it kept", step, d)
		}
	}
	starts()
	answered, d := served("the unchanged request")
	calls := starts()
	if !d.Answerable || !d.Answered || !d.PlanSkipped || !d.VersionsHeld || d.Kept != "kept" {
		t.Fatalf("the unchanged request: %+v, want it answered from memory without a plan or a Git read", d)
	}
	if len(calls) != 0 {
		t.Errorf("an unchanged run a warm worker answered started %d git processes, want none: %q", len(calls), calls)
	}
	if got, want := strings.Join(normalize(answered), "\n"), strings.Join(normalize(own), "\n"); got != want || len(own) != 6 {
		t.Errorf("tasks differ, or are not the 6 asked\nanswered from memory:\n%s\nin its own process:\n%s", got, want)
	}

	// The index alone moves: the worktree's journal reports nothing, and the
	// witness of the index's entries does.
	clitest.RunGit(t, root, "update-index", "--chmod=+x", "apps/p001/src.txt")
	settle()
	computed, d := served("after an entry moved in the index alone")
	if d.Answerable || d.Answered || !strings.Contains(d.Reason, "git index entries") {
		t.Fatalf("after an entry moved in the index alone: %+v, want unanswerable for the witness of the index's entries", d)
	}
	own = local("a run in its own process after the index moved")
	if got, want := strings.Join(normalize(computed), "\n"), strings.Join(normalize(own), "\n"); got != want || len(own) != 6 {
		t.Errorf("after the index moved: tasks differ, or are not the 6 asked\nthrough the worker:\n%s\nin its own process:\n%s", got, want)
	}
}
