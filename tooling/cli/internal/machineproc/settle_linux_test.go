package machineproc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestOnlyAJobRunTheWorkerCouldNotHoldIsSettled pins which runs a worker
// settles: a job command that ended with code 0, whose every engine run had
// the shape of a held run with no hook, and that the worker could not hold. A
// settling run is settled once more only when it was kept and its engine runs
// computed.
func TestOnlyAJobRunTheWorkerCouldNotHoldIsSettled(t *testing.T) {
	check := &memoryCheck{}
	settleable := runMemory{jobCommand: true, shaped: 1}
	notKept := MemoryDecision{Kept: "not kept: 3 tasks executed, first /a:build"}
	cases := []struct {
		name     string
		check    *memoryCheck
		decision MemoryDecision
		code     int
		run      func(runMemory) runMemory
		want     bool
	}{
		{"a run that executed tasks", check, notKept, 0, func(r runMemory) runMemory { return r }, true},
		{"a run on a changed tree that wrote it", check, MemoryDecision{Kept: "not kept: the run changed the worktree: /a/x"}, 0, func(r runMemory) runMemory { return r }, true},
		{"a run the worker holds", check, MemoryDecision{Kept: "kept"}, 0, func(r runMemory) runMemory { return r }, false},
		{"a failed run", check, notKept, 1, func(r runMemory) runMemory { return r }, false},
		{"a run in a worktree the worker does not watch", nil, notKept, 0, func(r runMemory) runMemory { return r }, false},
		{"a structured or extension command", check, notKept, 0, func(r runMemory) runMemory { r.jobCommand = false; return r }, false},
		{"a run with no engine run", check, notKept, 0, func(r runMemory) runMemory { r.shaped = 0; return r }, false},
		{"a run with an engine run a held run cannot be, or a hook", check, notKept, 0, func(r runMemory) runMemory { r.unshaped = 1; return r }, false},
		{"a run whose sampled answer differed", check, notKept, 0, func(r runMemory) runMemory { r.withdrawn = "a sample differed"; return r }, false},
		{"a settling run kept with its engine runs computed", check, MemoryDecision{Kept: "kept", Settle: true}, 0,
			func(r runMemory) runMemory { r.settling = true; return r }, true},
		{"a settling run kept with its engine runs held", check, MemoryDecision{Kept: "kept", Settle: true, PlanSkipped: true}, 0,
			func(r runMemory) runMemory { r.settling = true; return r }, false},
		{"a settling run not kept", check, MemoryDecision{Kept: "not kept: the run exited 1", Settle: true}, 1,
			func(r runMemory) runMemory { r.settling = true; return r }, false},
	}
	for _, c := range cases {
		if got := settles(c.check, c.decision, c.code, c.run(settleable)); got != c.want {
			t.Errorf("%s: settles = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestTheCommandsEnvironmentCanTurnSettlingOff(t *testing.T) {
	for env, want := range map[string]bool{"": true, SettleEnv + "=on": true, SettleEnv + "=off": false} {
		if got := settleWanted(strings.Fields(env)); got != want {
			t.Errorf("settleWanted(%q) = %v, want %v", env, got, want)
		}
	}
}

// settleTree is a watched worktree the worker's memory watches, with the
// decisions under a Putnami home of the test's own, and the settling of a
// request run in it.
func settleTree(t *testing.T) (*Watcher, string, *pendingSettle) {
	t.Helper()
	// A short home keeps the machine directory's socket path within the
	// platform's limit.
	home, err := os.MkdirTemp("", "pm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", home)
	t.Setenv("PUTNAMI_HOME", filepath.Join(home, ".putnami"))
	if _, err := Dir(os.Getenv, true); err != nil {
		t.Fatal(err)
	}
	w, root := watchedTree(t, 0)
	write(t, filepath.Join(root, "putnami.workspace.json"), "{}")
	memory.Lock()
	previous, watched := memory.watcher, memory.watched[root]
	memory.watcher, memory.watched[root] = w, true
	memory.Unlock()
	t.Cleanup(func() {
		memory.Lock()
		memory.watcher, memory.run = previous, runMemory{}
		if !watched {
			delete(memory.watched, root)
		}
		delete(memory.held, root)
		memory.Unlock()
	})
	syncPoint(t, w, root)
	req := request{Op: "run", Dir: root, Args: []string{"build", "--all"}, Env: []string{"HOME=" + home, "PUTNAMI_HOME=" + filepath.Join(home, ".putnami")}, Umask: 0o22}
	return w, root, &pendingSettle{req: req, root: root, seq: w.Since(root, ^uint64(0)).Seq, after: time.Now()}
}

// TestARequestStopsTheSettlingRunAndIsServedOnceItReturned pins that a
// settling run never delays a request: one that arrives while the worker
// waits to settle is served at once, with no settling run; one that arrives
// while it settles cancels the settling run, which holds nothing and is not
// settled again, and is returned once that run returned.
func TestARequestStopsTheSettlingRunAndIsServedOnceItReturned(t *testing.T) {
	_, _, p := settleTree(t)
	next := forwarded{req: request{Op: "run", Args: []string{"test"}}}

	var ran atomic.Int32
	waiting := *p
	waiting.after = time.Now().Add(time.Hour)
	runs := make(chan forwarded, 1)
	runs <- next
	got, arrived, ok, follow := settleUntilRequest(func(context.Context, []string) int { ran.Add(1); return 0 }, &waiting, runs)
	if !arrived || !ok || follow != nil || got.req.Args[0] != "test" || ran.Load() != 0 {
		t.Fatalf("a request while the worker waits: arrived=%v ok=%v follow=%v ran=%d, want it served with no settling run", arrived, ok, follow, ran.Load())
	}

	started := make(chan struct{})
	var canceled atomic.Bool
	blocking := func(ctx context.Context, _ []string) int {
		if !Settling() {
			t.Error("the settling run did not run as one")
		}
		close(started)
		<-ctx.Done()
		canceled.Store(true)
		return 0
	}
	runs = make(chan forwarded)
	go func() {
		<-started
		runs <- next
	}()
	got, arrived, ok, follow = settleUntilRequest(blocking, p, runs)
	if !arrived || !ok || follow != nil || got.req.Args[0] != "test" || !canceled.Load() {
		t.Fatalf("a request while the worker settles: arrived=%v ok=%v follow=%v canceled=%v, want it returned once the canceled run returned", arrived, ok, follow, canceled.Load())
	}
	d := ReadLastSettle()
	if d == nil || !d.Settle || d.Kept == "kept" {
		t.Fatalf("the canceled settling run's decision: %+v, want a settling run not kept", d)
	}
	if ReadLastMemory() != nil {
		t.Error("the settling run recorded its decision as the last request's")
	}
	memory.Lock()
	held := memory.held[p.root]
	memory.Unlock()
	if held != nil {
		t.Error("a canceled settling run is held")
	}
}

// TestNoSettlingRunsOnATreeThatChangedSinceTheRunReturned pins that the
// worker settles only the tree the run it settles left: a write after that
// run returned means the user moved on, and no settling run starts.
func TestNoSettlingRunsOnATreeThatChangedSinceTheRunReturned(t *testing.T) {
	w, root, p := settleTree(t)
	write(t, filepath.Join(root, "a", "b", "f.txt"), "edited after the run returned")
	syncPoint(t, w, root)
	var ran atomic.Int32
	if follow := settleOnce(context.Background(), func(context.Context, []string) int { ran.Add(1); return 0 }, p); follow != nil || ran.Load() != 0 {
		t.Fatalf("follow=%v, ran %d times, want no settling run", follow, ran.Load())
	}
	if _, err := os.Stat(filepath.Join(root, "a", "b", "f.txt")); err != nil {
		t.Fatal(err)
	}
}

// TestAStoppedSettlingRunLeavesWhatTheWorkerHolds pins that a settling run a
// request stops, such as the second one, which holds the engine runs, leaves
// the run the first one held: the request it gave way to is still decided on
// it.
func TestAStoppedSettlingRunLeavesWhatTheWorkerHolds(t *testing.T) {
	_, root, p := settleTree(t)
	held := &heldRun{request: "the first settling run"}
	memory.Lock()
	memory.held[root] = held
	memory.Unlock()
	second := *p
	second.count = 1
	started := make(chan struct{})
	runs := make(chan forwarded)
	go func() {
		<-started
		runs <- forwarded{req: request{Op: "run", Args: []string{"build"}}}
	}()
	blocking := func(ctx context.Context, _ []string) int {
		close(started)
		<-ctx.Done()
		return 0
	}
	if _, arrived, _, _ := settleUntilRequest(blocking, &second, runs); !arrived {
		t.Fatal("the request did not stop the settling run")
	}
	memory.Lock()
	after, unsettled := memory.held[root], memory.unsettled[root]
	memory.Unlock()
	if after != held {
		t.Fatalf("the stopped settling run left %v held, want the first one's", after)
	}
	if unsettled != "" {
		t.Fatalf("a stopped settling run marked its request unsettled: %q", unsettled)
	}
}

// TestARequestWhoseSettlingFailedIsNotSettledAgain pins that a request whose
// settling run ended not kept, a task it could not serve for one, is not
// settled again until the worker holds a run of the worktree.
func TestARequestWhoseSettlingFailedIsNotSettledAgain(t *testing.T) {
	_, root, p := settleTree(t)
	failing := func(context.Context, []string) int { return 1 }
	if follow := settleOnce(context.Background(), failing, p); follow != nil {
		t.Fatalf("a failed settling run is followed by %v", follow)
	}
	check := &memoryCheck{root: root, request: requestDigest(p.req)}
	run := runMemory{jobCommand: true, shaped: 1}
	notKept := MemoryDecision{Kept: "not kept: 3 tasks executed, first /a:build"}
	if settles(check, notKept, 0, run) {
		t.Fatal("the request whose settling failed is settled again")
	}
	other := &memoryCheck{root: root, request: "another request"}
	if !settles(other, notKept, 0, run) {
		t.Fatal("another request is not settled")
	}
	memory.Lock()
	delete(memory.unsettled, root)
	memory.Unlock()
}
