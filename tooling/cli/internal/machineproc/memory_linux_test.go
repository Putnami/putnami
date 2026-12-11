package machineproc

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"go.putnami.dev/sdk/extension/gitread"
)

// armMemory makes w the worker's watcher and arms the memory of a run in
// root with run, for the test. A run given a check is offered under the
// decision's state taken now.
func armMemory(t *testing.T, w *Watcher, root string, run runMemory) {
	t.Helper()
	run.armed, run.root = true, root
	if run.check != nil {
		syncPoint(t, w, root)
		run.check = &memoryCheck{root: root, seq: w.Since(root, ^uint64(0)).Seq, witness: outsideWitness(root)}
	}
	memory.Lock()
	previous := memory.watcher
	memory.watcher, memory.run = w, run
	memory.Unlock()
	t.Cleanup(func() {
		memory.Lock()
		memory.watcher, memory.run = previous, runMemory{}
		memory.Unlock()
	})
}

// TestAnEngineRunIsHeldAndOfferedOnlyWithItsPlansRecord pins how the worker
// pairs what an engine run computed with the record of the plan it handed the
// scheduler. An engine run whose plan was answered from a
// record is held, one whose plan ran is not; a later run is offered what the
// held engine run computed only at the same plan position, before any plan of
// it ran, and while nothing the decision witnessed moved.
func TestAnEngineRunIsHeldAndOfferedOnlyWithItsPlansRecord(t *testing.T) {
	// The witnesses under the Putnami home are the test's own.
	t.Setenv("HOME", t.TempDir())
	w, root := watchedTree(t, 0)
	m := RunMemory{}

	armMemory(t, w, root, runMemory{})
	if offered := m.TakeRun(root); offered != nil {
		t.Fatalf("a run not decided answerable was offered %v", offered)
	}
	m.Take(root)
	m.Keep(root, "answered plan", true)
	m.KeepRun(root, "first engine run", false)
	m.TakeRun(root)
	m.Take(root)
	m.Keep(root, "computed plan", false)
	m.KeepRun(root, "second engine run", false)
	memory.Lock()
	kept := memory.run
	memory.Unlock()
	if len(kept.runs) != 1 || kept.runs[0] != (heldEngineRun{record: "first engine run", plan: 0}) || !kept.runsPartial || kept.planned != 2 {
		t.Fatalf("kept %+v (partial %v, planned %d), want the first engine run paired with plan 0 and the second refused",
			kept.runs, kept.runsPartial, kept.planned)
	}

	offer := func() runMemory {
		return runMemory{
			check:       &memoryCheck{},
			offered:     []any{"answered plan"},
			offeredRuns: []heldEngineRun{{record: "first engine run", plan: 0}},
		}
	}
	armMemory(t, w, root, offer())
	if offered := m.TakeRun(root); offered != "first engine run" {
		t.Fatalf("an answerable run was offered %v, want what the held engine run computed", offered)
	}
	if record := m.Take(root); record != "answered plan" {
		t.Fatalf("its plan was offered %v, want the paired record", record)
	}
	m.Keep(root, "answered plan", true)
	m.KeepRun(root, "first engine run", true)
	memory.Lock()
	kept = memory.run
	memory.Unlock()
	if len(kept.runs) != 1 || kept.runsPartial || kept.skipped != 1 || kept.planned != 0 {
		t.Fatalf("an answered engine run kept %+v (partial %v, skipped %d, planned %d), want it held again",
			kept.runs, kept.runsPartial, kept.skipped, kept.planned)
	}

	for name, arm := range map[string]func(*runMemory){
		"another plan position": func(r *runMemory) { r.offeredRuns[0].plan = 1 },
		"a plan that ran":       func(r *runMemory) { r.computed = 1 },
		"an engine run planned": func(r *runMemory) { r.planned = 1 },
		"no check":              func(r *runMemory) { r.check = nil },
	} {
		run := offer()
		arm(&run)
		armMemory(t, w, root, run)
		if offered := m.TakeRun(root); offered != nil {
			t.Errorf("%s: offered %v, want nothing", name, offered)
		}
	}

	armMemory(t, w, root, offer())
	write(t, filepath.Join(root, "c", "g.txt"), "written by a before-hook")
	if offered := m.TakeRun(root); offered != nil {
		t.Errorf("a write after the decision: offered %v, want nothing", offered)
	}
}

// TestARefusedAnswerRecordsWhy pins what the worker records of a run decided
// answerable whose plan the scheduler refused to answer from the held record,
// because an entry a task of the held run was served from moved since: the
// decision is not answered, and gives the first reason the scheduler told for
// this worktree.
func TestARefusedAnswerRecordsWhy(t *testing.T) {
	dir, err := os.MkdirTemp("", "pm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)
	if _, err := Dir(os.Getenv, true); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	m := RunMemory{}

	armMemory(t, nil, root, runMemory{})
	m.Refused(t.TempDir(), "another worktree's entry moved")
	m.Refused(root, "a served task's cache entry moved: /app:test")
	m.Refused(root, "a later reason")
	m.Take(root)
	m.Keep(root, nil, false)
	afterRun(nil, MemoryDecision{Root: root, Answerable: true}, 0)
	d := ReadLastMemory()
	if d == nil || !d.Answerable || d.Answered || d.Reason != "a served task's cache entry moved: /app:test" {
		t.Fatalf("recorded %+v, want answerable, not answered, with the scheduler's first reason for this worktree", d)
	}
}

// TestPeekRunOffersWhatTakeRunWouldWithoutTakingIt pins how an engine run
// reads the version snapshot the held run read before its hooks: it is offered what TakeRun would offer, under the same check of what
// the decision witnessed, and the engine run still takes its position after.
func TestPeekRunOffersWhatTakeRunWouldWithoutTakingIt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	w, root := watchedTree(t, 0)
	m := RunMemory{}
	offer := func() runMemory {
		return runMemory{
			check:       &memoryCheck{},
			offered:     []any{"answered plan"},
			offeredRuns: []heldEngineRun{{record: "first engine run", plan: 0}},
		}
	}
	armMemory(t, w, root, offer())
	for range 2 {
		if offered := m.PeekRun(root); offered != "first engine run" {
			t.Fatalf("peeked %v, want what the held engine run computed", offered)
		}
	}
	if offered := m.TakeRun(root); offered != "first engine run" {
		t.Fatalf("took %v after the peeks, want what the held engine run computed", offered)
	}
	if offered := m.PeekRun(root); offered != nil {
		t.Fatalf("peeked %v past the held engine runs, want nothing", offered)
	}

	armMemory(t, w, root, offer())
	write(t, filepath.Join(root, "c", "g.txt"), "written by a first-use bootstrap")
	if offered := m.PeekRun(root); offered != nil {
		t.Errorf("a write after the decision: peeked %v, want nothing", offered)
	}
	armMemory(t, w, root, runMemory{})
	if offered := m.PeekRun(root); offered != nil {
		t.Errorf("a run not decided answerable: peeked %v, want nothing", offered)
	}
}

// TestADecisionSaysAStepWasHeldOnlyWhenEveryEngineRunTookIt pins the
// decision's versionsHeld: every engine run of the run that reached the step
// took it from the held run, and at least one did.
func TestADecisionSaysAStepWasHeldOnlyWhenEveryEngineRunTookIt(t *testing.T) {
	dir, err := os.MkdirTemp("", "pm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)
	if _, err := Dir(os.Getenv, true); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	m := RunMemory{}
	for name, c := range map[string]struct {
		held, computed int
		want           bool
	}{
		"every engine run took it": {2, 0, true},
		"one computed it":          {1, 1, false},
		"none reached it":          {0, 0, false},
		"all computed it":          {0, 1, false},
	} {
		armMemory(t, nil, root, runMemory{})
		m.Reused(t.TempDir(), "versions", false)
		for range c.held {
			m.Reused(root, "versions", true)
		}
		for range c.computed {
			m.Reused(root, "versions", false)
		}
		afterRun(nil, MemoryDecision{Root: root, Answerable: true}, 0)
		if d := ReadLastMemory(); d == nil || d.VersionsHeld != c.want {
			t.Errorf("%s: recorded %+v, want versionsHeld %v", name, d, c.want)
		}
	}
}

// TestTheWitnessTakesGitsConfigurationAndWhatItNames pins what the decision
// witnesses of Git beyond HEAD, the refs and the index, which a held version
// snapshot depends on: the global configuration, a file it
// includes, the excludes file it names, the default global ignore file, the
// repository's own exclude file and the directory of its packs.
func TestTheWitnessTakesGitsConfigurationAndWhatItNames(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// Git reads an empty GIT_CONFIG_GLOBAL as no global configuration.
	for _, name := range []string{"XDG_CONFIG_HOME", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	if out, err := exec.Command(gitread.Executable(), "-C", root, "init", "-q").CombinedOutput(); err != nil { //nolint:gosec // fixed arguments
		t.Fatalf("git init: %v\n%s", err, out)
	}
	write(t, filepath.Join(home, ".gitconfig"), "[core]\n\texcludesFile = ~/excludes\n[include]\n\tpath = extra.inc\n")
	write(t, filepath.Join(home, "excludes"), "")
	if err := os.MkdirAll(filepath.Join(root, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := outsideWitness(root)
	for _, change := range []struct {
		name, path string
		write      func(path string)
	}{
		{"the excludes file the global configuration names", filepath.Join(home, "excludes"), func(p string) { write(t, p, "*.log\n") }},
		{"a file the global configuration includes", filepath.Join(home, "extra.inc"), func(p string) { write(t, p, "[core]\n\tabbrev = 12\n") }},
		{"the global configuration", filepath.Join(home, ".gitconfig"), func(p string) {
			write(t, p, "[core]\n\texcludesFile = ~/excludes\n\tabbrev = 9\n[include]\n\tpath = extra.inc\n")
		}},
		{"the default global ignore file", filepath.Join(home, ".config", "git", "ignore"), func(p string) {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			write(t, p, "*.tmp\n")
		}},
		{"the repository's exclude file", filepath.Join(root, ".git", "info", "exclude"), func(p string) { write(t, p, "scratch/\n") }},
		{"the directory of the packs", filepath.Join(root, ".git", "objects", "pack"), func(p string) { write(t, filepath.Join(p, "pack-x.keep"), "") }},
	} {
		change.write(change.path)
		after := outsideWitness(root)
		if moved := movedWitness(before, after); moved != change.path {
			t.Errorf("%s: moved %q, want %q", change.name, moved, change.path)
		}
		before = after
	}
	if moved := movedWitness(before, outsideWitness(root)); moved != "" {
		t.Errorf("nothing changed: moved %q", moved)
	}
}

// TestAHeldDispatchIsOfferedOnlyBeforeTheRunComputedAnything pins how the
// worker offers App.Run what the held run's App.Run loaded before it
// dispatched: to a run decided answerable, before any
// engine run or plan of it, and while nothing the decision witnessed moved. A
// file App.Run read that no witness covers and that moved withdraws every
// offer of the run, and the decision says why.
func TestAHeldDispatchIsOfferedOnlyBeforeTheRunComputedAnything(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	w, root := watchedTree(t, 0)
	offer := func() runMemory {
		return runMemory{
			check:           &memoryCheck{},
			offered:         []any{"answered plan"},
			offeredRuns:     []heldEngineRun{{record: "first engine run", plan: 0}},
			offeredDispatch: "dispatch",
		}
	}
	armMemory(t, w, root, offer())
	if offered := TakeDispatch(t.TempDir()); offered != nil {
		t.Fatalf("another worktree was offered %v", offered)
	}
	if offered := TakeDispatch(root); offered != "dispatch" {
		t.Fatalf("offered %v, want what the held run's App.Run loaded", offered)
	}
	KeepDispatch(root, "dispatch", true)
	memory.Lock()
	kept := memory.run
	memory.Unlock()
	if kept.dispatch != "dispatch" || !kept.dispatchHeld {
		t.Fatalf("kept %v (held %v), want the dispatch taken", kept.dispatch, kept.dispatchHeld)
	}

	for name, arm := range map[string]func(*runMemory){
		"a run not decided answerable": func(r *runMemory) { r.check = nil },
		"an engine run already taken":  func(r *runMemory) { r.runsTaken = 1 },
		"a plan already taken":         func(r *runMemory) { r.taken = 1 },
		"nothing held":                 func(r *runMemory) { r.offeredDispatch = nil },
	} {
		run := offer()
		arm(&run)
		armMemory(t, w, root, run)
		if offered := TakeDispatch(root); offered != nil {
			t.Errorf("%s: offered %v, want nothing", name, offered)
		}
	}
	armMemory(t, w, root, offer())
	write(t, filepath.Join(root, "c", "g.txt"), "written before the dispatch")
	if offered := TakeDispatch(root); offered != nil {
		t.Errorf("a write after the decision: offered %v, want nothing", offered)
	}

	armMemory(t, w, root, offer())
	DispatchMoved(root, "an extension's manifest moved: /x/putnami.extension.json")
	m := RunMemory{}
	if TakeDispatch(root) != nil || m.PeekRun(root) != nil || m.TakeRun(root) != nil || m.Take(root) != nil {
		t.Error("a moved manifest left something offered")
	}
	memory.Lock()
	refused := memory.run.refused
	memory.Unlock()
	if refused != "an extension's manifest moved: /x/putnami.extension.json" {
		t.Errorf("recorded %q, want the moved manifest", refused)
	}
}

// TestAWriteAfterTheDecisionWithdrawsEveryOffer pins the re-check after the
// decision: once the worktree was written since the
// decision was taken, as a first-use bootstrap or a before-hook can, the first
// re-check, App.Run's, an engine run's or the scheduler's, withdraws
// everything the held run offers the run, and the decision says why. A plan's
// record matches by its jobs alone, so the scheduler checks again itself: an
// engine run the held run did not answer re-checks nothing.
func TestAWriteAfterTheDecisionWithdrawsEveryOffer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	w, root := watchedTree(t, 0)
	m := RunMemory{}
	offer := func() runMemory {
		return runMemory{
			check:           &memoryCheck{},
			offered:         []any{"answered plan"},
			offeredRuns:     []heldEngineRun{{record: "first engine run", plan: 0}},
			offeredDispatch: "dispatch",
		}
	}
	for name, first := range map[string]func() any{
		"App.Run's":            func() any { return TakeDispatch(root) },
		"a version snapshot's": func() any { return m.PeekRun(root) },
		"an engine run's":      func() any { return m.TakeRun(root) },
		"the scheduler's":      func() any { return m.Take(root) },
	} {
		armMemory(t, w, root, offer())
		write(t, filepath.Join(root, "c", "g.txt"), "written by a before-hook before "+name+" re-check")
		if offered := first(); offered != nil {
			t.Errorf("%s re-check after a write: offered %v, want nothing", name, offered)
		}
		if TakeDispatch(root) != nil || m.PeekRun(root) != nil || m.TakeRun(root) != nil || m.Take(root) != nil {
			t.Errorf("%s re-check after a write left something offered", name)
		}
		memory.Lock()
		refused := memory.run.refused
		memory.Unlock()
		if want := "the worktree changed after the decision: " + filepath.Join(root, "c", "g.txt"); refused != want {
			t.Errorf("%s re-check recorded %q, want %q", name, refused, want)
		}
	}

	// A plan of a run whose engine runs the held run did not answer is
	// answered while nothing moved.
	armMemory(t, w, root, runMemory{check: &memoryCheck{}, offered: []any{"answered plan"}})
	if record := m.Take(root); record != "answered plan" {
		t.Errorf("nothing moved: the plan was offered %v, want the held record", record)
	}
}

// heldRecord is a record the worker holds that carries witnesses of its own,
// as the engine's record of an engine run does.
type heldRecord struct {
	witnesses map[string]string
}

func (r heldRecord) Witnesses() map[string]string { return r.witnesses }

// TestAHeldRunIsRefusedOnceAnExtensionItsDiscoveryReadMoved pins the
// witnesses a held record carries of its own: the stats of
// the extension manifests and roots the held run's discovery read, which no
// journal sees outside the worktree or in its .putnami. A request is not
// answerable once one moved, and a run decided answerable is offered nothing
// of the held engine run once one moved after the decision: every offer of
// the run is withdrawn, and the decision says why.
func TestAHeldRunIsRefusedOnceAnExtensionItsDiscoveryReadMoved(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	w, root := watchedTree(t, 0)
	write(t, filepath.Join(root, "putnami.workspace.json"), "{}")
	outside := t.TempDir()
	manifest := filepath.Join(outside, "putnami.extension.json")
	write(t, manifest, `{"name":"@test/outside"}`)
	record := heldRecord{witnesses: map[string]string{
		outside: Witness(outside), manifest: Witness(manifest),
	}}
	m := RunMemory{}
	offer := func() runMemory {
		return runMemory{
			check:           &memoryCheck{},
			offered:         []any{"answered plan"},
			offeredRuns:     []heldEngineRun{{record: record, plan: 0}},
			offeredDispatch: "dispatch",
		}
	}
	armMemory(t, w, root, offer())
	if offered := m.PeekRun(root); offered == nil {
		t.Fatal("an engine run whose extensions hold was offered nothing")
	}

	req := request{Dir: root, Args: []string{"build"}}
	syncPoint(t, w, root)
	held := &heldRun{
		request: requestDigest(req), seq: w.Since(root, ^uint64(0)).Seq, witness: outsideWitness(root),
		runs: []heldEngineRun{{record: record, plan: 0}},
	}
	memory.Lock()
	memory.watched[root] = true
	memory.held[root] = held
	memory.Unlock()
	t.Cleanup(func() {
		memory.Lock()
		delete(memory.watched, root)
		delete(memory.held, root)
		memory.Unlock()
	})
	if _, d := beforeRun(req, false); !d.Answerable {
		t.Fatalf("decided %+v, want answerable while the extension holds", d)
	}

	write(t, manifest, `{"name":"@test/outside","version":"2.0.0"}`)
	want := "a file the held run's discovery read moved: " + manifest
	if _, d := beforeRun(req, false); d.Answerable || d.Reason != want {
		t.Errorf("decided %+v, want refused: %s", d, want)
	}

	armMemory(t, w, root, offer())
	if m.TakeRun(root) != nil || m.Take(root) != nil || TakeDispatch(root) != nil {
		t.Error("a manifest that moved after the decision left something offered")
	}
	memory.Lock()
	refused := memory.run.refused
	memory.Unlock()
	if refused != want {
		t.Errorf("recorded %q, want %q", refused, want)
	}
}

// TestTheWitnessTakesThePutnamiHomesConfiguration pins that the decision
// witnesses the global configuration every load of the workspace's
// configuration merges, which a held dispatch skips reading.
func TestTheWitnessTakesThePutnamiHomesConfiguration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := t.TempDir()
	before := outsideWitness(root)
	path := filepath.Join(home, ".putnami", "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, path, `{"options":{}}`)
	if moved := movedWitness(before, outsideWitness(root)); moved != path && moved != filepath.Dir(path) {
		t.Errorf("moved %q, want the global configuration", moved)
	}
	before = outsideWitness(root)
	write(t, path, `{"options":{"*":{"verbose":true}}}`)
	if moved := movedWitness(before, outsideWitness(root)); moved != path {
		t.Errorf("an edit: moved %q, want %q", moved, path)
	}
}

// TestAWorktreeGitDoesNotManageIsAskedAgain pins the worker's memo of a
// worktree's Git directories: one Git does not manage is asked again, so a
// repository created in it after the worker first saw it is witnessed.
func TestAWorktreeGitDoesNotManageIsAskedAgain(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(root))
	t.Cleanup(func() {
		memory.Lock()
		delete(memory.gitDirs, root)
		delete(memory.gitLayout, root)
		memory.Unlock()
	})
	if dirs := gitDirs(root); len(dirs) != 0 {
		t.Fatalf("a directory Git does not manage has Git directories %v", dirs)
	}
	if out, err := exec.Command(gitread.Executable(), "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(resolved, ".git")
	dirs := gitDirs(root)
	for _, dir := range dirs {
		if dir == want || dir == filepath.Join(root, ".git") {
			return
		}
	}
	t.Errorf("after git init the Git directories are %v, want %s", dirs, want)
}

// TestTheIndexWitnessIsReadInProcess pins the witness of the index's
// entries: on a worktree whose layout the worker read, it is read without a
// git process and is the digest of Git's own listing, at the work tree's root
// and in a workspace below it. It moves when an entry under the worktree
// moves, holds when a status refreshes the index's cached stats, and asks
// Git when the reader steps aside.
func TestTheIndexWitnessIsReadInProcess(t *testing.T) {
	repo := t.TempDir()
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command(gitread.Executable(), append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput() //nolint:gosec // test arguments
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	git(repo, "init", "-q")
	if err := os.Mkdir(filepath.Join(repo, "ws"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repo, "top.txt"), "top\n")
	write(t, filepath.Join(repo, "ws", "a.txt"), "a\n")
	git(repo, "add", "-A")
	git(repo, "commit", "-q", "-m", "files")
	byGit := 0
	previous := stagedListingByGit
	stagedListingByGit = func(root string) ([]byte, error) {
		byGit++
		return previous(root)
	}
	t.Cleanup(func() { stagedListingByGit = previous })
	for _, root := range []string{repo, filepath.Join(repo, "ws")} {
		t.Cleanup(func() {
			memory.Lock()
			delete(memory.gitDirs, root)
			delete(memory.gitLayout, root)
			memory.Unlock()
		})
		gitDirs(root)
		listing, err := previous(root)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(listing)
		if got, want := indexEntries(root), hex.EncodeToString(sum[:]); got != want {
			t.Errorf("%s: the witness is %s, want the digest of Git's listing %s", root, got, want)
		}
	}
	if byGit != 0 {
		t.Fatalf("the witness asked Git %d times, want none", byGit)
	}
	ws := filepath.Join(repo, "ws")
	before := indexEntries(ws)
	// A status refreshes the cached stats of a touched file: no entry moves.
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(filepath.Join(ws, "a.txt"), later, later); err != nil {
		t.Fatal(err)
	}
	git(repo, "status", "--porcelain")
	if after := indexEntries(ws); after != before {
		t.Errorf("a status refresh moved the witness")
	}
	// An entry outside the workspace is not in its listing.
	write(t, filepath.Join(repo, "top.txt"), "top edited\n")
	git(repo, "add", "top.txt")
	if after := indexEntries(ws); after != before {
		t.Errorf("an entry outside the workspace moved its witness")
	}
	write(t, filepath.Join(ws, "a.txt"), "a edited\n")
	git(repo, "add", "ws/a.txt")
	if after := indexEntries(ws); after == before {
		t.Errorf("a staged edit under the workspace did not move its witness")
	}
	if byGit != 0 {
		t.Fatalf("the witness asked Git %d times, want none", byGit)
	}
	// A variable that names another index: the reader steps aside and Git,
	// which reads that index, answers.
	t.Setenv("GIT_INDEX_FILE", filepath.Join(repo, ".git", "other-index"))
	indexEntries(ws)
	if byGit != 1 {
		t.Errorf("with GIT_INDEX_FILE set the witness asked Git %d times, want once", byGit)
	}
}

// TestTheIndexWitnessFollowsWhereGitFindsTheRepository pins the layout the
// in-process witness reads: when what Git discovers the repository from
// moves, a repository created or turned bare above the workspace, a
// core.worktree, a new owner, the main repository of a linked worktree moved
// and repaired, the witness reads the layout again and is Git's digest of
// the listing now; an unchanged layout asks Git nothing.
func TestTheIndexWitnessFollowsWhereGitFindsTheRepository(t *testing.T) {
	git := func(dir string, args ...string) {
		t.Helper()
		out, err := exec.Command(gitread.Executable(), append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput() //nolint:gosec // test arguments
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	forget := func(root string) {
		t.Cleanup(func() {
			memory.Lock()
			delete(memory.gitDirs, root)
			delete(memory.gitLayout, root)
			memory.Unlock()
		})
	}
	gitsDigest := func(root string) string {
		t.Helper()
		listing, err := stagedListingByGit(root)
		if err != nil {
			return "unreadable"
		}
		sum := sha256.Sum256(listing)
		return hex.EncodeToString(sum[:])
	}
	t.Run("a repository created between the workspace and the work tree's root", func(t *testing.T) {
		repo := t.TempDir()
		git(repo, "init", "-q")
		ws := filepath.Join(repo, "b", "c")
		if err := os.MkdirAll(ws, 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(ws, "f.txt"), "f\n")
		git(repo, "add", "-A")
		git(repo, "commit", "-q", "-m", "f")
		forget(ws)
		before := indexEntries(ws)
		git(filepath.Join(repo, "b"), "init", "-q")
		if after := indexEntries(ws); after == before || after != gitsDigest(ws) {
			t.Errorf("after git init above the workspace the witness is %s, want Git's %s (before %s)", after, gitsDigest(ws), before)
		}
	})
	// below is a workspace b/c of a repository, with one committed file.
	below := func(t *testing.T) (string, string) {
		t.Helper()
		repo := t.TempDir()
		git(repo, "init", "-q")
		ws := filepath.Join(repo, "b", "c")
		if err := os.MkdirAll(ws, 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(ws, "f.txt"), "f\n")
		git(repo, "add", "-A")
		git(repo, "commit", "-q", "-m", "f")
		forget(ws)
		return repo, ws
	}
	for _, change := range []struct {
		name string
		move func(t *testing.T, repo string)
	}{
		{"an empty .git above the workspace becomes a repository", nil},
		{"a directory above the workspace becomes a bare repository", func(t *testing.T, repo string) {
			git(filepath.Join(repo, "b"), "init", "-q", "--bare")
		}},
		{"core.worktree moves the work tree's root", func(t *testing.T, repo string) {
			git(repo, "config", "core.worktree", filepath.Join(repo, "b"))
		}},
		{"the work tree's root changes owner", func(t *testing.T, repo string) {
			if os.Geteuid() != 0 {
				t.Skip("changing an owner needs root")
			}
			if err := os.Chown(repo, 4242, 4242); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(change.name, func(t *testing.T) {
			repo, ws := below(t)
			move := change.move
			if move == nil {
				if err := os.Mkdir(filepath.Join(repo, "b", ".git"), 0o755); err != nil {
					t.Fatal(err)
				}
				move = func(t *testing.T, repo string) { git(filepath.Join(repo, "b"), "init", "-q") }
			}
			if before := indexEntries(ws); before != gitsDigest(ws) {
				t.Fatalf("before: the witness is %s, want Git's %s", before, gitsDigest(ws))
			}
			move(t, repo)
			if after := indexEntries(ws); after != gitsDigest(ws) {
				t.Errorf("the witness is %s, want Git's %s", after, gitsDigest(ws))
			}
			// An entry staged alone under the layout Git finds now.
			write(t, filepath.Join(ws, "g.txt"), "g\n")
			if exec.Command(gitread.Executable(), "-C", ws, "add", "g.txt").Run() == nil { //nolint:gosec // test arguments
				if after := indexEntries(ws); after != gitsDigest(ws) {
					t.Errorf("after an entry was staged, the witness is %s, want Git's %s", after, gitsDigest(ws))
				}
			}
		})
	}
	t.Run("an unchanged layout asks Git nothing", func(t *testing.T) {
		_, ws := below(t)
		indexEntries(ws)
		memory.Lock()
		layout := memory.gitLayout[ws]
		memory.Unlock()
		asked := 0
		previous := stagedListingByGit
		stagedListingByGit = func(root string) ([]byte, error) {
			asked++
			return previous(root)
		}
		t.Cleanup(func() { stagedListingByGit = previous })
		for range 5 {
			indexEntries(ws)
		}
		if !layout.holds() || asked != 0 {
			t.Errorf("an unchanged layout: holds %v, Git asked %d times, want it held and Git asked nothing", layout.holds(), asked)
		}
	})
	t.Run("the main repository of a linked worktree moved and repaired", func(t *testing.T) {
		base := t.TempDir()
		m1 := filepath.Join(base, "m1")
		git(base, "init", "-q", "m1")
		write(t, filepath.Join(m1, "f.txt"), "f\n")
		git(m1, "add", "-A")
		git(m1, "commit", "-q", "-m", "f")
		ws := filepath.Join(base, "linked")
		git(m1, "worktree", "add", "-q", ws)
		forget(ws)
		indexEntries(ws)
		m2 := filepath.Join(base, "m2")
		if err := os.Rename(m1, m2); err != nil {
			t.Fatal(err)
		}
		if moved := indexEntries(ws); moved != gitsDigest(ws) {
			t.Errorf("once the main repository moved the witness is %s, want Git's %s", moved, gitsDigest(ws))
		}
		git(m2, "worktree", "repair")
		repaired := indexEntries(ws)
		if repaired != gitsDigest(ws) {
			t.Errorf("once repaired the witness is %s, want Git's %s", repaired, gitsDigest(ws))
		}
		git(ws, "update-index", "--chmod=+x", "f.txt")
		if edited := indexEntries(ws); edited == repaired || edited != gitsDigest(ws) {
			t.Errorf("an entry that moved in the repaired worktree's index: witness %s, want Git's %s", edited, gitsDigest(ws))
		}
	})
}
