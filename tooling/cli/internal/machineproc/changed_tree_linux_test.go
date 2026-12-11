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
