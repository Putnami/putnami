package store

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

// treeState is the size and modification time of every path under root.
func treeState(t *testing.T, root string) map[string]string {
	t.Helper()
	state := map[string]string{}
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		state[path] = fmt.Sprintf("%d %d", info.Size(), info.ModTime().UnixNano())
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return state
}

// A read-only handle answers the lookups a store written by another handle
// answers, and writes nothing: no generation, no recency stamp, no lock file,
// and no store root where there is none.
func TestReadOnlyLocalStore_LooksUpWithoutWriting(t *testing.T) {
	root := filepath.Join(t.TempDir(), "store")
	reader := NewReadOnlyLocalStore(root)
	if entry, err := reader.LookupTaskEntry(hashA); entry != nil || err != nil {
		t.Fatalf("LookupTaskEntry on no store = %v, %v, want a miss", entry, err)
	}
	if failure := reader.LookupTaskFailure(failureKeyA); failure != nil {
		t.Fatalf("LookupTaskFailure on no store = %v, want none", failure)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("a read-only lookup created the store root: %v", err)
	}

	writer := NewLocalStore(root)
	staging := t.TempDir()
	out := fileOutput("out", "out.txt")
	stage(t, staging, out, "", "built")
	if _, err := writer.IngestTaskEntry(staging, taskSpec(hashA, out)); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.RecordTaskFailure(failureKeyA, TaskFailure{Result: failedResult("boom")}); err != nil {
		t.Fatal(err)
	}
	before := treeState(t, root)

	reader = NewReadOnlyLocalStore(root)
	entry, err := reader.LookupTaskEntry(hashA)
	if err != nil || entry == nil || entry.Key != hashA {
		t.Fatalf("LookupTaskEntry = %v, %v, want the entry the writer ingested", entry, err)
	}
	if missing, _ := reader.LookupTaskEntry(hashB); missing != nil {
		t.Fatalf("LookupTaskEntry(%s) = %v, want a miss", hashB, missing)
	}
	if failure := reader.LookupTaskFailure(failureKeyA); failure == nil {
		t.Fatal("LookupTaskFailure found no failure, want the recorded one")
	}
	if failure := reader.LookupTaskFailure(failureKeyB); failure != nil {
		t.Fatalf("LookupTaskFailure(%s) = %v, want none", failureKeyB, failure)
	}
	if after := treeState(t, root); !maps.Equal(before, after) {
		t.Fatal("a read-only lookup wrote in the store")
	}
}

// OutputHeld answers whether a restore would leave its destination as it
// stands, without writing it.
func TestOutputHeld(t *testing.T) {
	root := filepath.Join(t.TempDir(), "store")
	cache := NewCacheManager(NewLocalStore(root))
	staging := t.TempDir()
	out := fileOutput("out", "out.txt")
	stage(t, staging, out, "", "built")
	entry, err := cache.IngestTaskEntry(staging, taskSpec(hashA, out))
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "out.txt")
	if cache.OutputHeld(entry, "out", dest) {
		t.Fatal("OutputHeld = true for an absent destination")
	}
	if err := os.WriteFile(dest, []byte("other"), 0o644); err != nil {
		t.Fatal(err)
	}
	if cache.OutputHeld(entry, "out", dest) {
		t.Fatal("OutputHeld = true for a destination holding other bytes")
	}
	if _, err := cache.MaterializeTaskOutput(entry, "out", dest, ""); err != nil {
		t.Fatal(err)
	}
	if !cache.OutputHeld(entry, "out", dest) {
		t.Fatal("OutputHeld = false for the destination the restore wrote")
	}
	if cache.OutputHeld(entry, "undeclared", dest) || cache.OutputHeld(nil, "out", dest) {
		t.Fatal("OutputHeld = true for an output the entry does not record")
	}
}
