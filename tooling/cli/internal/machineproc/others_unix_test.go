//go:build linux || darwin

package machineproc

import (
	"slices"
	"testing"
	"time"
)

// TestASupervisorTellsEachWorkerHowManyOthersServeARun pins the count a
// supervisor sends its workers as their runs start and end: each worker is
// sent the number of other workers serving a run, only when it changed, and
// the worker's control reader records it.
func TestASupervisorTellsEachWorkerHowManyOthersServeARun(t *testing.T) {
	s := &supervisor{workers: map[string]*worker{}}
	ends := map[string]*conn{}
	for _, key := range []string{"a", "b", "c"} {
		supervisorEnd, workerEnd := connPair(t)
		s.workers[key] = &worker{key: key, ctrl: supervisorEnd}
		ends[key] = workerEnd
	}
	// received reads the counts sent to key's worker until none comes.
	received := func(key string) []int {
		t.Helper()
		var counts []int
		for {
			_ = ends[key].c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			var req request
			if _, err := ends[key].receive(&req); err != nil {
				return counts
			}
			if req.Op != "others" {
				t.Fatalf("%s: op %q, want others", key, req.Op)
			}
			counts = append(counts, req.Others)
		}
	}
	busy := func(key string, b bool) {
		s.mu.Lock()
		s.workers[key].busy = b
		s.mu.Unlock()
		s.tellOthers()
	}
	busy("a", true)
	for key, want := range map[string][]int{"a": nil, "b": {1}, "c": {1}} {
		if got := received(key); !slices.Equal(got, want) {
			t.Errorf("a serves a run: %s was sent %v, want %v", key, got, want)
		}
	}
	busy("b", true)
	for key, want := range map[string][]int{"a": {1}, "b": nil, "c": {2}} {
		if got := received(key); !slices.Equal(got, want) {
			t.Errorf("a and b serve a run: %s was sent %v, want %v", key, got, want)
		}
	}
	busy("a", false)
	for key, want := range map[string][]int{"a": nil, "b": {0}, "c": {1}} {
		if got := received(key); !slices.Equal(got, want) {
			t.Errorf("b serves a run: %s was sent %v, want %v", key, got, want)
		}
	}
	s.mu.Lock()
	delete(s.workers, "b") // b ends during its run
	s.mu.Unlock()
	s.tellOthers()
	for key, want := range map[string][]int{"a": {0}, "c": {0}} {
		if got := received(key); !slices.Equal(got, want) {
			t.Errorf("no run served: %s was sent %v, want %v", key, got, want)
		}
	}
}

func TestTheWorkersControlReaderRecordsTheCountOfOtherRuns(t *testing.T) {
	supervisorEnd, workerEnd := connPair(t)
	t.Cleanup(func() { others.set(0) })
	_, moved := others.quiet()
	runs := readControl(workerEnd, newCPUAdmitter(func(control) error { return nil }))
	if err := supervisorEnd.send(request{Protocol: ProtocolVersion, Op: "others", Others: 2}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-moved:
	case <-time.After(10 * time.Second):
		t.Fatal("the count was not recorded")
	}
	if quiet, _ := others.quiet(); quiet {
		t.Fatal("quiet after a count of 2 other runs")
	}
	if err := supervisorEnd.send(request{Protocol: ProtocolVersion, Op: "run", Args: []string{"build"}}); err != nil {
		t.Fatal(err)
	}
	if next := <-runs; next.req.Op != "run" {
		t.Fatalf("the run after the count reads as %+v", next.req)
	}
}

// TestTellingAWorkerThatIsGoneBlocksNoOther pins that a count sent to a worker
// whose channel closed, such as one that ended or failed to start, is dropped
// and the other workers are still told.
func TestTellingAWorkerThatIsGoneBlocksNoOther(t *testing.T) {
	s := &supervisor{workers: map[string]*worker{}}
	gone, goneEnd := connPair(t)
	_ = goneEnd.c.Close()
	_ = gone.c.Close()
	live, liveEnd := connPair(t)
	s.workers["gone"] = &worker{key: "gone", ctrl: gone, busy: true}
	s.workers["live"] = &worker{key: "live", ctrl: live}
	s.tellOthers()
	_ = liveEnd.c.SetReadDeadline(time.Now().Add(10 * time.Second))
	var req request
	if _, err := liveEnd.receive(&req); err != nil || req.Op != "others" || req.Others != 1 {
		t.Fatalf("the live worker received %+v (%v), want a count of 1", req, err)
	}
}
