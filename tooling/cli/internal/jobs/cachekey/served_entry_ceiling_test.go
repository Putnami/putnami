package cachekey

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"go.putnami.dev/tooling/cli/internal/store"
)

// servedFixture is the task entry of the previous CLI's Go test result (4.8
// kB, 11 events), the fixture of the store's result-head tests.
func servedFixture(t *testing.T) (*store.TaskEntry, *store.EntryResult) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "store", "testdata", "result_previous_cli.json"))
	if err != nil {
		t.Fatal(err)
	}
	result, err := store.UnmarshalResult(data)
	if err != nil {
		t.Fatal(err)
	}
	return (&store.TaskEntry{}).WithResult(result), result
}

// TestAServedEntryIsTheResultItRecorded serves an entry: the run gets the
// result the entry recorded, as the copy JobResultFromEntryResult makes, and
// two serves of one entry share no data.
func TestAServedEntryIsTheResultItRecorded(t *testing.T) {
	entry, recorded := servedFixture(t)
	first, err := JobResultFromServedEntry(entry)
	if err != nil {
		t.Fatal(err)
	}
	if want := JobResultFromEntryResult(recorded); !reflect.DeepEqual(first, want) {
		t.Fatalf("served = %+v, want %+v", first, want)
	}
	first.Data["testSummary"] = "changed"
	first.Events[0].Data["job"] = "changed"
	second, err := JobResultFromServedEntry(entry)
	if err != nil {
		t.Fatal(err)
	}
	if second.Data["testSummary"] == "changed" || second.Events[0].Data["job"] == "changed" {
		t.Fatal("a serve shares its data with another serve of the same entry")
	}
}

// TestServingAnEntryStaysUnderItsAllocationCeiling holds the allocations of
// serving one entry, the fixture's, under a ceiling: 423 allocations and 17.4
// kB when it was set. The entry used to be decoded whole at lookup and its
// events' data copied again when served: 445 allocations and 21.1 kB for this
// result. Allocations, not time, so a loaded host cannot fail it.
func TestServingAnEntryStaysUnderItsAllocationCeiling(t *testing.T) {
	entry, _ := servedFixture(t)
	const maxAllocs, maxBytes = 440, 20_500
	allocs, bytes := servedAllocs(func() {
		if _, err := JobResultFromServedEntry(entry); err != nil {
			t.Fatal(err)
		}
	})
	if allocs > maxAllocs || bytes > maxBytes {
		t.Errorf("serving an entry allocates %.0f times and %.0f bytes, over the ceiling of %d and %d", allocs, bytes, maxAllocs, maxBytes)
	}
}

// servedAllocs returns the allocations and bytes one call of fn makes, on
// average over a fixed number of calls.
func servedAllocs(fn func()) (allocs, bytes float64) {
	const runs = 100
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	fn()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := 0; i < runs; i++ {
		fn()
	}
	runtime.ReadMemStats(&after)
	return float64(after.Mallocs-before.Mallocs) / runs, float64(after.TotalAlloc-before.TotalAlloc) / runs
}
