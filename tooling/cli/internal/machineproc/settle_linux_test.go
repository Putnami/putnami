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

// otherRunsServed makes the worker's count of other workers serving a run n
// until the test ends.
func otherRunsServed(t *testing.T, n int) {
	t.Helper()
	others.set(n)
	t.Cleanup(func() { others.set(0) })
}

// TestASettlingRunWaitsWhileAnotherWorktreesRunIsServed pins that a worker
// settles only once no other worker serves a run: while one does, no
// settling run starts, and the one the worker owes starts once the count
// falls to none. It counts settling runs, never time.
func TestASettlingRunWaitsWhileAnotherWorktreesRunIsServed(t *testing.T) {
	_, _, p := settleTree(t)
	otherRunsServed(t, 1)
	var ran atomic.Int32
	settled := make(chan struct{})
	counting := func(context.Context, []string) int {
		ran.Add(1)
		close(settled)
		return 1
	}
	returned := make(chan *pendingSettle, 1)
	go func() {
		_, arrived, ok, follow := settleUntilRequest(counting, p, make(chan forwarded))
		if arrived || !ok {
			t.Errorf("arrived=%v ok=%v, want the settling run's return", arrived, ok)
		}
		returned <- follow
	}()
	// The worker's control reader moves the count; a later count of other
	// runs that are still served keeps it waiting.
	others.set(2)
	others.set(1)
	select {
	case <-settled:
		t.Fatal("a settling run started while another worker serves a run")
	case <-time.After(300 * time.Millisecond):
	}
	if ran.Load() != 0 {
		t.Fatalf("%d settling runs while another worker serves a run, want none", ran.Load())
	}
	others.set(0)
	select {
	case follow := <-returned:
		if follow != nil {
			t.Errorf("a failed settling run is followed by %v", follow)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no settling run once no other run is served")
	}
	if ran.Load() != 1 {
		t.Fatalf("%d settling runs once no other run is served, want 1", ran.Load())
	}
}

// TestAnotherWorktreesRunStopsTheSettlingRun pins that a run another worker
// starts stops the settling run, which holds nothing, and that the worker
// still owes it: settleUntilRequest returns the same settling, which waits
// until no other run is served.
func TestAnotherWorktreesRunStopsTheSettlingRun(t *testing.T) {
	_, root, p := settleTree(t)
	otherRunsServed(t, 0)
	// What the worker held before the settling run stays held, whatever
	// point the stop reached.
	before := &heldRun{request: "held before the settling run"}
	memory.Lock()
	memory.held[root] = before
	memory.Unlock()
	started := make(chan struct{})
	var canceled atomic.Bool
	blocking := func(ctx context.Context, _ []string) int {
		close(started)
		<-ctx.Done()
		canceled.Store(true)
		return 0
	}
	go func() {
		<-started
		others.set(1)
	}()
	_, arrived, ok, follow := settleUntilRequest(blocking, p, make(chan forwarded))
	if arrived || !ok || follow != p || !canceled.Load() {
		t.Fatalf("another worker's run while the worker settles: arrived=%v ok=%v follow=%v canceled=%v, want the canceled settling owed again", arrived, ok, follow, canceled.Load())
	}
	memory.Lock()
	held, unsettled := memory.held[root], memory.unsettled[root]
	memory.Unlock()
	if held != before || unsettled != "" {
		t.Errorf("a settling run another worker's run stopped left held=%v unsettled=%q, want what was held before and nothing unsettled", held, unsettled)
	}
	// Owed again, it waits for the other run like a first settling does.
	var ran atomic.Int32
	runs := make(chan forwarded, 1)
	runs <- forwarded{req: request{Op: "run", Args: []string{"test"}}}
	if _, arrived, _, _ := settleUntilRequest(func(context.Context, []string) int { ran.Add(1); return 0 }, follow, runs); !arrived || ran.Load() != 0 {
		t.Fatalf("a request while the owed settling waits: arrived=%v ran=%d, want it served with no settling run", arrived, ran.Load())
	}
}

// TestASettlingRunStopsForOtherRunsABoundedNumberOfTimes pins that the runs of
// another worktree cannot keep a worker from settling: past maxYields stops,
// the settling run still waits for no other run to be served, then runs to
// its end even when another worker's run starts.
func TestASettlingRunStopsForOtherRunsABoundedNumberOfTimes(t *testing.T) {
	_, _, p := settleTree(t)
	otherRunsServed(t, 0)
	p.yields = maxYields
	started := make(chan struct{})
	finish := make(chan struct{})
	var canceled atomic.Bool
	blocking := func(ctx context.Context, _ []string) int {
		close(started)
		select {
		case <-ctx.Done():
			canceled.Store(true)
		case <-finish:
		}
		return 1
	}
	go func() {
		<-started
		others.set(1)
		// The count has moved: the settling run goes on until it ends.
		close(finish)
	}()
	_, arrived, ok, follow := settleUntilRequest(blocking, p, make(chan forwarded))
	if arrived || !ok || follow != nil || canceled.Load() {
		t.Fatalf("a settling run past its stops: arrived=%v ok=%v follow=%v canceled=%v, want it run to its end", arrived, ok, follow, canceled.Load())
	}
}

// TestAStoppedSettlingRunWaitsAQuietPeriodAfterTheLastOtherRun pins that a
// settling run another worker's run stopped starts again only settleAfter
// after the count of other runs fell to none, however long that run lasted.
func TestAStoppedSettlingRunWaitsAQuietPeriodAfterTheLastOtherRun(t *testing.T) {
	_, _, p := settleTree(t)
	otherRunsServed(t, 1)
	p.yields = 1
	p.after = time.Now()
	var ranAt atomic.Int64
	returned := make(chan struct{})
	go func() {
		settleUntilRequest(func(context.Context, []string) int { ranAt.Store(time.Now().UnixNano()); return 1 }, p, make(chan forwarded))
		close(returned)
	}()
	time.Sleep(settleAfter + 250*time.Millisecond)
	quietAt := time.Now()
	others.set(0)
	select {
	case <-returned:
	case <-time.After(30 * time.Second):
		t.Fatal("no settling run once no other run is served")
	}
	if gap := time.Duration(ranAt.Load() - quietAt.UnixNano()); gap < settleAfter {
		t.Fatalf("the settling run started %v after the other run ended, want at least %v", gap, settleAfter)
	}
}
