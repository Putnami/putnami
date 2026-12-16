//go:build linux

package machineproc_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	"go.putnami.dev/tooling/cli/internal/machineproc"
)

// TestAnUnchangedRunThatRewritesTheBuildStampsIsHeld serves two unchanged
// runs in a row on a tree whose build stamps name the tree an earlier run
// started from: here a run on an edited source the edit was then taken back
// from, as after a run whose lint fix or tidy rewrote a tracked file. The
// first run brings the stamps to its identity before it keys anything,
// through a temporary file beside each; those writes are the run's own, and
// the worker holds the run. The second is answered from memory. The worker
// settles nothing, so the hold is the first run's.
func TestAnUnchangedRunThatRewritesTheBuildStampsIsHeld(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "single-engine", "an-unchanged-run-that-rewrites-the-build-stamps-is-held")
	clitest.RequireShell(t)
	clitest.UnsetHostRunEnvironment(t)
	aHomeOfItsOwn(t)
	root := clitest.CountsFixture(t, 2, false)
	clitest.WriteFile(t, filepath.Join(root, ".gitignore"), ".putnami\n.gen\n")
	clitest.RunGit(t, root, "add", "-A")
	clitest.RunGit(t, root, "commit", "-m", "ignore the run's state")
	if err := os.MkdirAll(filepath.Join(root, ".putnami"), 0o755); err != nil {
		t.Fatal(err)
	}
	args := []string{"lint,test,build", "--all"}
	local := func(step string) {
		t.Helper()
		t.Setenv(machineproc.Env, "off")
		if code, out := clitest.RunGateArgs(t, root, args...); code != 0 {
			t.Fatalf("%s: exit %d in its own process\n%s", step, code, out)
		}
	}
	src := filepath.Join(root, "apps", "p001", "src.txt")
	committed, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	local("the run on the committed tree")
	clitest.WriteFile(t, src, "p001 edited\n")
	local("the run on the edited tree")
	clitest.WriteFile(t, src, string(committed))
	// Every entry the next runs serve is then the file index's margin old.
	settled := time.Now().Add(fileindex.Margin)
	stamp := filepath.Join(root, "apps", "p000", ".gen", "version.json")
	before, err := os.ReadFile(stamp)
	if err != nil {
		t.Fatal(err)
	}

	startSupervisor(t)
	t.Setenv(machineproc.SettleEnv, "off")
	time.Sleep(time.Until(settled))
	served := func(step string) *machineproc.MemoryDecision {
		t.Helper()
		t.Setenv(machineproc.Env, "on")
		code, out := clitest.RunGateArgs(t, root, args...)
		d := awaitMemoryDecision(t, step)
		if code != 0 {
			t.Fatalf("%s: exit %d through the worker\n%s", step, code, out)
		}
		return d
	}

	if d := served("the first unchanged run"); d.Kept != "kept" {
		t.Fatalf("the first unchanged run: %+v, want it kept although it rewrote the build stamps", d)
	}
	after, err := os.ReadFile(stamp)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) == string(before) {
		t.Fatalf("the first unchanged run left the build stamp as it was: the test proves nothing\n%s", after)
	}
	if d := served("the second unchanged run"); !d.Answerable || !d.Answered || d.Kept != "kept" {
		t.Fatalf("the second unchanged run: %+v, want it answered from memory and kept", d)
	}
}
