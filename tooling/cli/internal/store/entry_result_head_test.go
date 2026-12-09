package store

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// previousResult is a result.json as the previous CLI wrote it: a Go test
// task's, with its coverage, its test cases and its replayable events.
func previousResult(t testing.TB) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "result_previous_cli.json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// entryWithResult publishes key's task-owned entry, then puts data in place
// of its result.json, as an entry another CLI wrote would hold it, and
// returns a fresh handle on the store.
func entryWithResult(t *testing.T, key string, data []byte) *LocalStore {
	t.Helper()
	root := t.TempDir()
	s := NewLocalStore(root)
	if _, err := s.IngestTaskEntry(t.TempDir(), taskSpec(key)); err != nil {
		t.Fatalf("IngestTaskEntry: %v", err)
	}
	if err := os.WriteFile(filepath.Join(taskBlobDir(s, key), "result.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return NewLocalStore(root)
}

// TestAnEntryThePreviousCLIWroteReadsAsItDid looks up an entry whose
// result.json the previous CLI wrote: its head is the result's status and
// error, and the result a hit serves is the one the previous CLI decoded at
// lookup.
func TestAnEntryThePreviousCLIWroteReadsAsItDid(t *testing.T) {
	data := previousResult(t)
	key := hashN(1)
	entry, err := entryWithResult(t, key, data).LookupTaskEntry(key)
	if err != nil || entry == nil {
		t.Fatalf("LookupTaskEntry = %v, %v; want the entry", entry, err)
	}
	previous, err := UnmarshalResult(data)
	if err != nil {
		t.Fatal(err)
	}
	want := EntryResultHead{Status: previous.Status, Error: previous.Error}
	if !reflect.DeepEqual(entry.ResultHead, want) {
		t.Errorf("head = %+v, want %+v", entry.ResultHead, want)
	}
	served, err := entry.DecodeResult()
	if err != nil {
		t.Fatalf("DecodeResult: %v", err)
	}
	if !reflect.DeepEqual(served, previous) {
		t.Errorf("served result = %+v, want %+v", served, previous)
	}
	if len(served.Events) == 0 || len(served.Data) == 0 {
		t.Fatalf("the fixture carries no events or data: %+v", served)
	}
}

// TestAResultThatDoesNotDecodeIsAMiss replaces an entry's result.json with
// bytes the result's types do not decode: every one is a miss, as the
// previous CLI read it, and a source-mutation bit that is not a boolean, which
// the previous CLI read as false, is a miss too, never a hit.
func TestAResultThatDoesNotDecodeIsAMiss(t *testing.T) {
	previous := previousResult(t)
	for name, data := range map[string][]byte{
		"torn":                    previous[:len(previous)/2],
		"not an object":           []byte(`["success"]`),
		"status of another type":  []byte(`{"status":1}`),
		"error of another type":   []byte(`{"status":"failed","error":"boom"}`),
		"data of another type":    []byte(`{"status":"success","data":[1]}`),
		"events of another type":  []byte(`{"status":"success","events":{}}`),
		"event of another type":   []byte(`{"status":"success","events":["meta"]}`),
		"event version fraction":  []byte(`{"status":"success","events":[{"v":2.5,"type":"meta"}]}`),
		"event version as string": []byte(`{"status":"success","events":[{"v":"2","type":"meta"}]}`),
		"event type of another":   []byte(`{"status":"success","events":[{"type":3}]}`),
		"event data of another":   []byte(`{"status":"success","events":[{"type":"metric","data":"x"}]}`),
		"mutation bit not a bool": []byte(`{"status":"success","data":{"__putnami_source_mutation_v1":"yes"}}`),
		"data number past range":  []byte(`{"status":"success","data":{"x":[1e400]}}`),
		"event number past range": []byte(`{"status":"success","events":[{"type":"metric","data":{"value":-1e999}}]}`),
	} {
		t.Run(name, func(t *testing.T) {
			key := hashN(2)
			entry, err := entryWithResult(t, key, data).LookupTaskEntry(key)
			if err != nil || entry != nil {
				t.Fatalf("LookupTaskEntry = %+v, %v; want a miss", entry, err)
			}
		})
	}
}

// TestTheSourceMutationBitIsReadAtItsExactKey records the bit next to keys
// that differ from it only by case or by Unicode folding (U+017F, the long
// s): the head reads the bit the served result reads, at its exact key, so a
// rewritten source is never served.
func TestTheSourceMutationBitIsReadAtItsExactKey(t *testing.T) {
	for name, data := range map[string]string{
		"folded key after":     `{"status":"success","data":{"__putnami_source_mutation_v1":true,"__putnami_\u017fource_mutation_v1":false}}`,
		"upper-case key after": `{"status":"success","data":{"__putnami_source_mutation_v1":true,"__PUTNAMI_SOURCE_MUTATION_V1":false}}`,
		"folded key alone":     `{"status":"success","data":{"__putnami_\u017fource_mutation_v1":true}}`,
		"raw folded key after": "{\"status\":\"success\",\"data\":{\"__putnami_source_mutation_v1\":true,\"__putnami_\u017fource_mutation_v1\":false}}",
	} {
		t.Run(name, func(t *testing.T) {
			head, err := decodeResultHead([]byte(data))
			if err != nil {
				t.Fatal(err)
			}
			whole, err := UnmarshalResult([]byte(data))
			if err != nil {
				t.Fatal(err)
			}
			mutated, _ := whole.Data[SourceMutationDataKey].(bool)
			if head.SourceMutated != mutated {
				t.Errorf("head reads the bit %v, the served result %v", head.SourceMutated, mutated)
			}
		})
	}
}

// FuzzAResultHeadThatDecodesDecodesWhole holds the rule a served hit relies
// on: bytes whose head decodes always decode whole, so a lookup never answers
// a hit that the serve cannot decode.
func FuzzAResultHeadThatDecodesDecodesWhole(f *testing.F) {
	f.Add(previousResult(f))
	for _, seed := range []string{
		`{}`, `null`, `{"status":"success","data":null,"events":null}`,
		`{"status":"success","events":[null,{"v":-3,"type":"meta","data":{}}]}`,
		`{"status":"success","events":[{"v":99999999999999999999}]}`,
		`{"status":"success","events":[{"V":1,"TYPE":"meta"}]}`,
		`{"status":"success","data":{"__putnami_source_mutation_v1":true}}`,
		`{"status":"success","data":{"__putnami_source_mutation_v1":true,"__putnami_\u017fource_mutation_v1":false}}`,
		`{"status":"success","data":{"__putnami_source_mutation_v1":true,"__PUTNAMI_SOURCE_MUTATION_V1":false}}`,
		`{"status":"success","data":{"x":1e400,"y":"1e400 \" -1e999"}}`,
		`{"status":"success","events":[{"type":"metric","data":{"v":[-1e999]}}]}`,
		`{"status":"success","data":{"__putnami_source_mutation_v1":true},"data":null}`,
		`{"status":"success","data":{"a":{"__putnami_source_mutation_v1":true}},"data":{"b":1}}`,
		`{"data":{ "x" : [ {"y":"}"} , "]" ] , "__putnami_source_mutation_v1" : true }}`,
		`{"data":{"__putnami_source_mutation_v1":true,"__putnami_source_mutation_v1":false}}`,
		`{"data":{"__putnami_source_mutation_v1":null}}`,
		`{"data":{"\u005f_putnami_source_mutation_v1":true}}`,
		"{\"data\":{\"__putnami_source_mutation_v1\":true,\"__putnami_\u017fource_mutation_v1\":false}}",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		head, err := decodeResultHead(data)
		if err != nil {
			return
		}
		whole, err := UnmarshalResult(data)
		if err != nil {
			t.Fatalf("head decodes (%+v) but the whole result does not: %v\n%s", head, err, data)
		}
		if whole.Status != head.Status || !reflect.DeepEqual(whole.Error, head.Error) {
			t.Fatalf("head %+v differs from the whole result %+v", head, whole)
		}
		mutated, _ := whole.Data[SourceMutationDataKey].(bool)
		if head.SourceMutated != mutated {
			t.Fatalf("head mutation bit %v, whole result %v", head.SourceMutated, mutated)
		}
	})
}

// TestALookupDecodesTheResultHeadWithinItsCeiling holds the allocations of
// decoding the head of one result.json, the previous CLI's Go test result
// (4.8 kB, 11 events), under a ceiling: 10 allocations and 432 bytes when it
// was set. A lookup used to decode the whole result into generic JSON: 421
// allocations and 16 kB for this result. Allocations, not time, so a loaded
// host cannot fail it.
func TestALookupDecodesTheResultHeadWithinItsCeiling(t *testing.T) {
	data := previousResult(t)
	const maxAllocs, maxBytes = 16, 640
	allocs, bytes := measureAllocs(func() {
		if _, err := decodeResultHead(data); err != nil {
			t.Fatal(err)
		}
	})
	if allocs > maxAllocs || bytes > maxBytes {
		t.Errorf("decoding the result head allocates %.0f times and %.0f bytes, over the ceiling of %d and %d", allocs, bytes, maxAllocs, maxBytes)
	}
}
