package machineproc

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// holdRunOf makes the worker hold a run of req in the watched worktree root,
// with plans and runs, taken now, and returns it.
func holdRunOf(t *testing.T, w *Watcher, root string, req request, plans []any, runs []heldEngineRun) *heldRun {
	t.Helper()
	syncPoint(t, w, root)
	held := &heldRun{
		request: requestDigest(req), seq: w.Since(root, ^uint64(0)).Seq, witness: outsideWitness(root),
		plans: plans, runs: runs,
	}
	memory.Lock()
	previous := memory.watcher
	memory.watcher, memory.watched[root], memory.held[root] = w, true, held
	memory.Unlock()
	t.Cleanup(func() {
		memory.Lock()
		memory.watcher, memory.run = previous, runMemory{}
		delete(memory.watched, root)
		delete(memory.held, root)
		delete(memory.gitDirs, root)
		delete(memory.gitLayout, root)
		delete(memory.gitConfig, root)
		memory.Unlock()
	})
	return held
}

// TestAHeldRunWithoutAPlanOffersNoChangedTree pins the decision on a held
// run that kept no plan record, as when an entry a task was served from was
// younger than the file index's margin: a write in the worktree makes the
// next request unanswerable for the worktree's change, and its plans and its
// App.Run are offered nothing of the held run.
func TestAHeldRunWithoutAPlanOffersNoChangedTree(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	w, root := watchedTree(t, 0)
	write(t, filepath.Join(root, "putnami.workspace.json"), "{}")
	req := request{Dir: root, Args: []string{"build"}}
	holdRunOf(t, w, root, req, nil, nil)
	m := RunMemory{}

	changed := filepath.Join(root, "a", "b", "f.txt")
	write(t, changed, "edited")
	_, d := beforeRun(req, false)
	if d.Answerable || d.ChangedTree || d.Reason != "the worktree changed: "+changed {
		t.Fatalf("decided %+v, want unanswerable for the worktree's change, with no changed tree", d)
	}
	if record := m.Take(root); record != nil {
		t.Errorf("a plan was offered %v to answer whole", record)
	}
	if record, paths, _ := m.TakeChanged(root); record != nil || paths != nil {
		t.Errorf("a plan was offered %v and %v on a changed tree", record, paths)
	}
	if record, paths := TakeChangedDispatch(root); record != nil || paths != nil {
		t.Errorf("App.Run was offered %v and %v on a changed tree", record, paths)
	}
}

// TestAChangedTreeIsOfferedTheHeldRecordsAndTheChangedPaths pins the worker's
// half of a run on a changed tree: when only the worktree changed since the
// held run, the decision says so, and each plan of the run is offered the
// held run's record at its position with the paths that changed outside
// .putnami, but none of what the held run's engine runs computed. A write
// after the decision withdraws the offer; a settling run is offered nothing.
func TestAChangedTreeIsOfferedTheHeldRecordsAndTheChangedPaths(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	w, root := watchedTree(t, 0)
	write(t, filepath.Join(root, "putnami.workspace.json"), "{}")
	req := request{Dir: root, Args: []string{"build"}}
	holdRunOf(t, w, root, req, []any{"plan record"}, []heldEngineRun{{record: "engine run", plan: 0}})
	m := RunMemory{}

	changed := filepath.Join(root, "a", "b", "f.txt")
	write(t, changed, "edited")
	write(t, filepath.Join(root, ".putnami", "state"), "the run's own state")
	_, d := beforeRun(req, false)
	if d.Answerable || !d.ChangedTree || !strings.Contains(d.Reason, changed) {
		t.Fatalf("decided %+v, want a changed tree naming %s", d, changed)
	}
	if m.TakeRun(root) != nil || TakeDispatch(root) != nil {
		t.Error("a run on a changed tree was offered what the held run loaded and planned")
	}
	if record := m.Take(root); record != nil {
		t.Errorf("a plan on a changed tree was offered %v to answer whole", record)
	}
	record, paths, skipped := m.TakeChanged(root)
	if record != "plan record" || !slices.Equal(paths, []string{changed}) {
		t.Fatalf("a plan on a changed tree was offered %v and %v, want the held record and %s", record, paths, changed)
	}
	// The watcher does not enter node_modules: the plan weighs it as changed.
	if !slices.Equal(skipped, []string{filepath.Join(root, "node_modules")}) {
		t.Errorf("the directories the watcher skips are %v, want node_modules", skipped)
	}
	m.Partial(root, 4, 2, "")
	m.Partial(root, 0, 3, "the plan differs from the held one")
	m.FileReads(root, 10, 2)
	memory.Lock()
	run := memory.run
	memory.Unlock()
	if run.answeredTasks != 4 || run.keyedTasks != 5 || run.digests != 10 || run.reads != 2 ||
		run.refused != "the changed tree was computed whole: the plan differs from the held one" {
		t.Errorf("the run recorded %+v", run)
	}

	// A second plan after one that computed is offered nothing.
	m.Keep(root, nil, false)
	m.Take(root)
	if record, _, _ := m.TakeChanged(root); record != nil {
		t.Errorf("a plan after a computed one was offered %v", record)
	}

	// A write after the decision withdraws the offer.
	if _, d := beforeRun(req, false); !d.ChangedTree {
		t.Fatalf("decided %+v, want a changed tree", d)
	}
	write(t, filepath.Join(root, "c", "g.txt"), "written after the decision")
	m.Take(root)
	if record, _, _ := m.TakeChanged(root); record != nil {
		t.Errorf("a write after the decision left %v offered", record)
	}

	// A settling run keys every task.
	if _, d := beforeRun(req, true); d.ChangedTree {
		t.Errorf("a settling run decided %+v, want no changed-tree offer", d)
	}
	m.Take(root)
	if record, _, _ := m.TakeChanged(root); record != nil {
		t.Errorf("a settling run was offered %v", record)
	}
}

// TestAChangedTreeIsComputedWholeWhenAWitnessMoved pins the fallback to the
// held run's witnesses: a change the journal does not name, such as a moved
// file of the held run's discovery outside the worktree, makes the run
// compute every task, though the worktree changed too.
func TestAChangedTreeIsComputedWholeWhenAWitnessMoved(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	w, root := watchedTree(t, 0)
	write(t, filepath.Join(root, "putnami.workspace.json"), "{}")
	outside := t.TempDir()
	manifest := filepath.Join(outside, "putnami.extension.json")
	write(t, manifest, `{"name":"@test/outside"}`)
	inside := filepath.Join(root, "c")
	record := heldRecord{witnesses: map[string]string{manifest: Witness(manifest), inside: Witness(inside)}}
	req := request{Dir: root, Args: []string{"build"}}
	holdRunOf(t, w, root, req, []any{"plan record"}, []heldEngineRun{{record: record, plan: 0}})

	// A directory of the worktree the discovery probed moves with any entry
	// written in it, which the journal names.
	write(t, filepath.Join(inside, "new.txt"), "a new file")
	if _, d := beforeRun(req, false); !d.ChangedTree {
		t.Fatalf("decided %+v, want a changed tree: the journal names what moved the directory", d)
	}

	write(t, manifest, `{"name":"@test/outside","version":"2.0.0"}`)
	if _, d := beforeRun(req, false); d.ChangedTree {
		t.Errorf("decided %+v, want the tree computed whole: a witness outside the worktree moved", d)
	}
}

// TestChangedPathsLeaveOutTheRunsStateAndRefuseALostEvent pins the paths a
// changed tree is weighed with: those the journal names outside .putnami,
// none when a subtree outside .putnami broke.
func TestChangedPathsLeaveOutTheRunsStateAndRefuseALostEvent(t *testing.T) {
	root := "/w"
	j := Journal{Changed: []string{"/w/.putnami/index", "/w/a.txt", "/w/b/c.txt"}, Broken: []string{"/w/.putnami/sessions"}}
	if got := changedPaths(j, root); !slices.Equal(got, []string{"/w/a.txt", "/w/b/c.txt"}) {
		t.Errorf("changedPaths = %v", got)
	}
	j.Broken = append(j.Broken, "/w/b")
	if got := changedPaths(j, root); got != nil {
		t.Errorf("with a broken subtree changedPaths = %v, want none", got)
	}
	for path, want := range map[string]bool{
		"/w/a.txt": true, "/w/src/node_modules/x/putnami.json": false, "/w/dist": false, "/elsewhere/a": false, "/w": true,
	} {
		if got := watchedPath(path, root); got != want {
			t.Errorf("watchedPath(%s) = %v, want %v", path, got, want)
		}
	}
	if moved := movedUnwatched("not witnessed", root); moved != "" {
		t.Errorf("a record with no witness moved %q", moved)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "m.json")
	write(t, path, "{}")
	record := heldRecord{witnesses: map[string]string{path: Witness(path)}}
	if err := os.WriteFile(path, []byte(`{"moved":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if moved := heldMovedUnwatched(&heldRun{dispatch: record}, root); moved != path {
		t.Errorf("a moved dispatch witness outside the worktree: %q, want %s", moved, path)
	}
	if moved := heldMovedUnwatched(&heldRun{runs: []heldEngineRun{{record: record}}}, root); moved != path {
		t.Errorf("a moved engine run witness outside the worktree: %q, want %s", moved, path)
	}
	if moved := heldMovedUnwatched(&heldRun{dispatch: record}, dir); moved != "" {
		t.Errorf("a moved witness the journal sees: %q, want none", moved)
	}
}

// TestTheWatcherListsTheDirectoriesItDoesNotEnter pins Skipped: the
// directories the walk skipped, and one of a skipped name created later,
// which no journal names a write below.
func TestTheWatcherListsTheDirectoriesItDoesNotEnter(t *testing.T) {
	w, root := watchedTree(t, 0)
	if got := w.Skipped(root); !slices.Equal(got, []string{filepath.Join(root, "node_modules")}) {
		t.Fatalf("Skipped = %v, want node_modules alone, not the run's state", got)
	}
	if err := os.MkdirAll(filepath.Join(root, "c", "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	syncPoint(t, w, root)
	if got := w.Skipped(root); !slices.Contains(got, filepath.Join(root, "c", "dist")) {
		t.Errorf("Skipped = %v, want the dist directory created after the walk", got)
	}
}

// TestAChangedTreeIsOfferedTheHeldPhasesWithTheChangedPaths pins the offer of
// what the held run's App.Run and engine runs computed on a changed tree:
// App.Run is offered its dispatch before any engine run, and each engine run
// the held one at its position, with the changed paths; the engine's reason
// to plan again, and the lookups of the run's plans, reach the decision. A
// write after the decision withdraws the offers, and a settling run is offered
// none.
func TestAChangedTreeIsOfferedTheHeldPhasesWithTheChangedPaths(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	w, root := watchedTree(t, 0)
	write(t, filepath.Join(root, "putnami.workspace.json"), "{}")
	req := request{Dir: root, Args: []string{"build"}}
	held := holdRunOf(t, w, root, req, []any{"plan record"}, []heldEngineRun{{record: "engine run", plan: 0}})
	memory.Lock()
	held.dispatch = "dispatch"
	memory.Unlock()
	m := RunMemory{}

	changed := filepath.Join(root, "a", "f.txt")
	write(t, changed, "edited")
	if _, d := beforeRun(req, false); !d.ChangedTree {
		t.Fatalf("decided %+v, want a changed tree", d)
	}
	if record, paths := TakeChangedDispatch(root); record != "dispatch" || !slices.Equal(paths, []string{changed}) {
		t.Fatalf("App.Run was offered %v and %v, want the held dispatch and %s", record, paths, changed)
	}
	KeepDispatch(root, "dispatch", true)
	if m.TakeRun(root) != nil {
		t.Error("an engine run on a changed tree was offered the held run whole")
	}
	if record, paths := m.TakeChangedRun(root); record != "engine run" || !slices.Equal(paths, []string{changed}) {
		t.Fatalf("the engine run was offered %v and %v, want the held one and %s", record, paths, changed)
	}
	if record, _ := TakeChangedDispatch(root); record != nil {
		t.Errorf("App.Run was offered %v after an engine run took its position", record)
	}
	m.Replanned(root, "first reason")
	m.Replanned(root, "second reason")
	m.KeepRun(root, nil, true)
	m.Take(root)
	m.Looked(root, 3)
	memory.Lock()
	run := memory.run
	memory.Unlock()
	if run.replanned != "first reason" || run.lookups != 3 || run.planned != 0 || run.skipped != 1 || !run.dispatchHeld || !run.dispatchKept {
		t.Errorf("the run recorded %+v", run)
	}

	// A write after the decision withdraws the offers.
	holdRunOf(t, w, root, req, []any{"plan record"}, []heldEngineRun{{record: "engine run", plan: 0}})
	write(t, changed, "edited again")
	if _, d := beforeRun(req, false); !d.ChangedTree {
		t.Fatalf("decided %+v, want a changed tree", d)
	}
	write(t, filepath.Join(root, "a", "g.txt"), "written after the decision")
	m.TakeRun(root)
	if record, _ := m.TakeChangedRun(root); record != nil {
		t.Errorf("a write after the decision left %v offered", record)
	}

	// A settling run is offered nothing.
	holdRunOf(t, w, root, req, []any{"plan record"}, []heldEngineRun{{record: "engine run", plan: 0}})
	write(t, changed, "edited a third time")
	beforeRun(req, true)
	m.TakeRun(root)
	if record, _ := m.TakeChangedRun(root); record != nil {
		t.Errorf("a settling run was offered %v", record)
	}
}

// TestASettlingRunThatPlansOtherJobsThanAReusedPlanWithdrawsEverything pins
// the check of a plan taken from the held run on a changed tree: the worker
// keeps its fingerprint until the next request, whether or not it keeps the
// run, and the settling run that follows plans the tree itself; a fingerprint
// of its plan that differs withdraws everything the worker holds. The same
// fingerprint, a request that is no settling run, and a settling run after a
// run that planned the tree itself withdraw nothing.
func TestASettlingRunThatPlansOtherJobsThanAReusedPlanWithdrawsEverything(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	w, root := watchedTree(t, 0)
	write(t, filepath.Join(root, "putnami.workspace.json"), "{}")
	req := request{Dir: root, Args: []string{"build"}}
	m := RunMemory{}
	settle := func(reused, settled string) string {
		t.Helper()
		holdRunOf(t, w, root, req, []any{"plan record"}, nil)
		check, d := beforeRun(req, false)
		if reused != "" {
			m.Planned(root, reused, true)
		}
		afterRun(check, d, 1)
		holdRunOf(t, w, root, req, []any{"plan record"}, nil)
		check, d = beforeRun(req, true)
		m.Planned(root, settled, false)
		afterRun(check, d, 0)
		memory.Lock()
		defer memory.Unlock()
		withdrawn := memory.withdrawn
		memory.withdrawn = ""
		return withdrawn
	}
	if withdrawn := settle("plan A", "plan B"); !strings.Contains(withdrawn, "differs from the plan of the tree") {
		t.Errorf("a settling run planning other jobs than a reused plan withdrew %q, want everything", withdrawn)
	}
	if withdrawn := settle("plan A", "plan A"); withdrawn != "" {
		t.Errorf("a settling run planning the reused plan withdrew %q", withdrawn)
	}
	if withdrawn := settle("", "plan B"); withdrawn != "" {
		t.Errorf("a settling run after a run that planned the tree itself withdrew %q", withdrawn)
	}
	// A request that is no settling run forgets the fingerprint.
	holdRunOf(t, w, root, req, []any{"plan record"}, nil)
	check, d := beforeRun(req, false)
	m.Planned(root, "plan A", true)
	afterRun(check, d, 1)
	check, d = beforeRun(req, false)
	m.Planned(root, "plan B", false)
	afterRun(check, d, 1)
	memory.Lock()
	_, kept := memory.reusedPlans[root]
	memory.Unlock()
	if kept {
		t.Error("a request after the reused plan left its fingerprint for a later settling run")
	}
}
