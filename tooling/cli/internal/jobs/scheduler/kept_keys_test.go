package scheduler

import (
	"path/filepath"
	"slices"
	"testing"

	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
)

// A run keeps the key of each task the change since the kept snapshot does
// not reach, and of no task whose key folds a reached task's key; a changed
// Putnami configuration, or a changed path no key reads, keeps none.
func TestARunKeepsTheKeysItsChangeDoesNotReach(t *testing.T) {
	planned := partialTestPlan()
	f := newCaptureFixture(t, planned...)
	s := f.sched
	lint, docs := planned[0], planned[2]
	held := map[string]cachekey.KeptKey{}
	for _, job := range planned {
		held[job.Key()] = cachekey.KeptKey{Context: "context " + job.Key(), Key: "key " + job.Key()}
	}
	decide := func(rels ...string) []string {
		changed := make([]string, len(rels))
		for i, rel := range rels {
			changed[i] = filepath.Join(f.ws.Root, captureTestProject, rel)
		}
		s.kept = nil
		s.keptRun = &cachekey.KeptRun{Root: f.ws.Root, Held: held, Changed: changed}
		s.decideKept()
		return slices.Sorted(func(yield func(string) bool) {
			for key := range s.kept {
				if !yield(key) {
					return
				}
			}
		})
	}
	if got, want := decide("src/main.go"), []string{docs.Key()}; !slices.Equal(got, want) {
		t.Errorf("a source change keeps %v, want %v: lint reads it and test folds lint's key", got, want)
	}
	if got, want := decide("test/main_test.go"), []string{docs.Key(), lint.Key()}; !slices.Equal(got, want) {
		t.Errorf("a test change keeps %v, want %v", got, want)
	}
	if got := decide("unread.txt"); len(got) != 0 {
		t.Errorf("a change no key reads keeps %v, want none: it may move what the run loaded", got)
	}
	if got := decide("putnami.json"); len(got) != 0 {
		t.Errorf("a configuration change keeps %v, want none", got)
	}
	if got := decide(".gen/version.json"); len(got) != 3 {
		t.Errorf("a rewritten build stamp keeps %v, want every task: the run weighs what it rewrote", got)
	}

	// keyOf looks a kept task up at its kept key while its context holds,
	// and keys it otherwise; it records what it used for the run after.
	s.kept = map[string]cachekey.KeptKey{docs.Key(): {Context: "moved", Key: "kept"}}
	s.keptNext = map[string]cachekey.KeptKey{}
	before := cachekey.KeysComputed()
	key, err := s.keyOf(docs, map[string]string{})
	if err != nil || key == "kept" || cachekey.KeysComputed() != before+1 {
		t.Fatalf("a task whose context moved got the key %q (%v), with %d keys computed: want it keyed", key, err, cachekey.KeysComputed()-before)
	}
	next := s.keptNext[docs.Key()]
	if next.Key != key || next.Context == "" {
		t.Fatalf("the run kept %+v for the run after, want the key it computed and its context", next)
	}
	s.kept = map[string]cachekey.KeptKey{docs.Key(): next}
	before = cachekey.KeysComputed()
	if again, err := s.keyOf(docs, map[string]string{}); err != nil || again != key || cachekey.KeysComputed() != before {
		t.Errorf("a task whose context holds got %q (%v) with %d keys computed, want its kept key and none", again, err, cachekey.KeysComputed()-before)
	}
}
