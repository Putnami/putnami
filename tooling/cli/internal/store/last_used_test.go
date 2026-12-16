package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A hit's stamp creates the lastused sidecar once, then rewrites it in place:
// the same file, at its fixed width, holding the latest time and generation,
// whatever an earlier CLI wrote there.
func TestWriteLastUsedRewritesTheSidecarInPlace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, lastUsedFile)
	first := time.Unix(1_700_000_000, 1)
	writeLastUsed(dir, first, 7)
	if got, gen := readLastUsed(dir); !got.Equal(first) || gen != 7 {
		t.Fatalf("first stamp reads (%v, %d), want (%v, 7)", got, gen, first)
	}
	created, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if created.Size() != lastUsedWidth {
		t.Fatalf("sidecar size = %d, want %d", created.Size(), lastUsedWidth)
	}

	second := first.Add(time.Hour)
	writeLastUsed(dir, second, 123456789)
	if got, gen := readLastUsed(dir); !got.Equal(second) || gen != 123456789 {
		t.Fatalf("second stamp reads (%v, %d), want (%v, 123456789)", got, gen, second)
	}
	rewritten, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(created, rewritten) || rewritten.Size() != lastUsedWidth {
		t.Fatalf("the second stamp replaced the sidecar (same file %v, size %d)", os.SameFile(created, rewritten), rewritten.Size())
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("the stamps left %v (%v), want the sidecar alone", entries, err)
	}

	// A record an earlier CLI wrote unpadded is rewritten whole.
	if err := os.WriteFile(path, []byte(`{"usedAt":1700000000000000000,"gen":99999999999}`), 0o644); err != nil {
		t.Fatal(err)
	}
	third := second.Add(time.Hour)
	writeLastUsed(dir, third, 1)
	if got, gen := readLastUsed(dir); !got.Equal(third) || gen != 1 {
		t.Fatalf("stamp over an unpadded record reads (%v, %d), want (%v, 1)", got, gen, third)
	}
}

// A sidecar the in-place rewrite would not cover whole, or that is not a
// regular file, is replaced through the atomic rename instead.
func TestWriteLastUsedReplacesASidecarItCannotRewrite(t *testing.T) {
	stamp := time.Unix(1_700_000_000, 5)
	t.Run("longer", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, lastUsedFile)
		if err := os.WriteFile(path, []byte(strings.Repeat(" ", 2*lastUsedWidth)+`{"usedAt":1,"gen":1}`), 0o644); err != nil {
			t.Fatal(err)
		}
		writeLastUsed(dir, stamp, 3)
		if got, gen := readLastUsed(dir); !got.Equal(stamp) || gen != 3 {
			t.Fatalf("stamp reads (%v, %d), want (%v, 3)", got, gen, stamp)
		}
		if info, err := os.Stat(path); err != nil || info.Size() != lastUsedWidth {
			t.Fatalf("sidecar = (%v, %v), want %d bytes", info, err, lastUsedWidth)
		}
	})
	t.Run("link", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(t.TempDir(), "elsewhere")
		if err := os.WriteFile(target, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, lastUsedFile)); err != nil {
			t.Skipf("symlink: %v", err)
		}
		writeLastUsed(dir, stamp, 4)
		if data, err := os.ReadFile(target); err != nil || string(data) != "{}" {
			t.Fatalf("the stamp wrote through the link: %q (%v)", data, err)
		}
		if info, err := os.Lstat(filepath.Join(dir, lastUsedFile)); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("sidecar = (%v, %v), want a regular file", info, err)
		}
		if got, gen := readLastUsed(dir); !got.Equal(stamp) || gen != 4 {
			t.Fatalf("stamp reads (%v, %d), want (%v, 4)", got, gen, stamp)
		}
	})
}

// An idle victim is evicted only if the sidecar, read again under the
// exclusive lock, still names a generation idle reclaim would take: an entry
// hit since the scan, or one the scan read mid-rewrite, is spared even with
// no grace window.
func TestEvictStoreSparesAnIdleVictimWhoseGenerationMoved(t *testing.T) {
	root := t.TempDir()
	s := NewLocalStore(root)
	now := time.Now()
	putSized(t, s, hashN(1), 1000)
	putSized(t, s, hashN(2), 1000)
	stale, hit := taskBlobDir(s, hashN(1)), taskBlobDir(s, hashN(2))
	writeLastUsed(stale, now.Add(-2*time.Hour), 50)
	writeLastUsed(hit, now.Add(-2*time.Hour), 150) // the scan saw 50
	scan, _ := scanStore(root, false)
	victim := func(dir string) gcEntry {
		return gcEntry{storeRoot: root, blobDir: dir, blobs: readManifestBlobs(dir), gen: 50, idle: true, idleThrough: 100}
	}
	out := evictStore(root, []gcEntry{victim(stale), victim(hit)}, scan, now,
		func(time.Time) bool { return false }, false, time.Time{})
	if out.evicted != 1 || out.idleEvicted != 1 {
		t.Fatalf("evicted=%d idle=%d, want the one entry still idle", out.evicted, out.idleEvicted)
	}
	if publishedEntry(s, hashN(1)) != nil {
		t.Error("the entry still idle survived")
	}
	if publishedEntry(s, hashN(2)) == nil {
		t.Error("the entry whose generation moved was evicted")
	}
}

// Idle reclaim takes an entry last hit maxIdle generations ago or earlier,
// and keeps one hit since, with no grace window to spare either.
func TestRunGCIdleReclaimEvictsThroughItsGeneration(t *testing.T) {
	root := t.TempDir()
	s := NewLocalStore(root)
	now := time.Now()
	putSized(t, s, hashN(1), 1000)
	putSized(t, s, hashN(2), 1000)
	writeGenerationFile(root, 200)
	writeLastUsed(taskBlobDir(s, hashN(1)), now.Add(-2*time.Hour), 100)
	writeLastUsed(taskBlobDir(s, hashN(2)), now.Add(-2*time.Hour), 101)
	res, err := RunGC([]string{root}, GCOptions{MaxBytes: 1 << 30, Grace: 0, Now: now, MaxIdleGenerations: 100})
	if err != nil {
		t.Fatalf("RunGC: %v", err)
	}
	if res.IdleEvicted != 1 || publishedEntry(s, hashN(1)) != nil {
		t.Errorf("the entry last hit at generation 100 survived (idle evictions %d)", res.IdleEvicted)
	}
	if publishedEntry(s, hashN(2)) == nil {
		t.Error("the entry last hit at generation 101 was evicted")
	}
}

// An idle victim whose sidecar no longer reads, with generation -1, is
// spared; a budget victim in the same state is evicted, as before.
func TestEvictStoreSparesAnIdleVictimWithNoGeneration(t *testing.T) {
	root := t.TempDir()
	s := NewLocalStore(root)
	now := time.Now()
	putSized(t, s, hashN(1), 1000)
	putSized(t, s, hashN(2), 1000)
	idle, budget := taskBlobDir(s, hashN(1)), taskBlobDir(s, hashN(2))
	for _, dir := range []string{idle, budget} {
		if err := os.Remove(filepath.Join(dir, lastUsedFile)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	scan, _ := scanStore(root, false)
	out := evictStore(root, []gcEntry{
		{storeRoot: root, blobDir: idle, blobs: readManifestBlobs(idle), gen: 50, idle: true, idleThrough: 100},
		{storeRoot: root, blobDir: budget, blobs: readManifestBlobs(budget)},
	}, scan, now, func(time.Time) bool { return false }, false, time.Time{})
	if out.evicted != 1 || out.idleEvicted != 0 {
		t.Fatalf("evicted=%d idle=%d, want the budget victim alone", out.evicted, out.idleEvicted)
	}
	if publishedEntry(s, hashN(1)) == nil {
		t.Error("the idle victim with no generation was evicted")
	}
	if publishedEntry(s, hashN(2)) != nil {
		t.Error("the budget victim survived")
	}
}

// A stamp a crash left torn, empty or unreadable reads as a hit at the time
// it was written, with no generation, never as the entry's creation: an
// entry created long ago whose stamp is torn is neither evicted within the
// grace window nor taken as idle, while an entry stamped long ago goes first.
func TestAnUnreadableStampReadsAsARecentHit(t *testing.T) {
	root := t.TempDir()
	s := NewLocalStore(root)
	now := time.Now()
	putSized(t, s, hashN(1), 1000)
	putSized(t, s, hashN(2), 1000)
	torn, old := taskBlobDir(s, hashN(1)), taskBlobDir(s, hashN(2))
	writeLastUsed(old, now.Add(-2*time.Hour), 199)
	writeGenerationFile(root, 200)
	// The torn entry was created two days ago: the old fallback read it so.
	meta := filepath.Join(torn, "meta.json")
	data, err := os.ReadFile(meta)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	fields["createdAt"], _ = json.Marshal(now.Add(-48 * time.Hour).UTC())
	if data, err = json.Marshal(fields); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(meta, data, 0o644); err != nil {
		t.Fatal(err)
	}
	sidecar := filepath.Join(torn, lastUsedFile)
	stamp := func(at time.Time) {
		t.Helper()
		if err := os.Chtimes(sidecar, at, at); err != nil {
			t.Fatal(err)
		}
	}
	for _, record := range []string{"", `{"usedAt":17000`, "\x00\x00\x00\x00"} {
		if err := os.WriteFile(sidecar, []byte(record), 0o644); err != nil {
			t.Fatal(err)
		}
		written := now.Add(-10 * time.Minute).Truncate(time.Second)
		stamp(written)
		if got, gen := readLastUsed(torn); !got.Equal(written) || gen != -1 {
			t.Fatalf("stamp %q reads (%v, %d), want its write time %v and no generation", record, got, gen, written)
		}
	}

	// Within the grace window, over budget: the entry stamped long ago goes.
	res, err := RunGC([]string{root}, GCOptions{MaxBytes: 1500, Grace: time.Hour, Now: now})
	if err != nil {
		t.Fatalf("RunGC: %v", err)
	}
	if publishedEntry(s, hashN(1)) == nil {
		t.Error("the entry with a torn stamp was evicted within the grace window")
	}
	if publishedEntry(s, hashN(2)) != nil || res.EvictedEntries != 1 {
		t.Errorf("the entry stamped two hours ago survived (evicted %d)", res.EvictedEntries)
	}

	// Past the grace window, under budget: idle reclaim leaves the entry
	// whose generation is unknown.
	stamp(now.Add(-90 * time.Minute))
	res, err = RunGC([]string{root}, GCOptions{MaxBytes: 1 << 30, Grace: time.Hour, Now: now, MaxIdleGenerations: 1})
	if err != nil {
		t.Fatalf("RunGC: %v", err)
	}
	if publishedEntry(s, hashN(1)) == nil || res.IdleEvicted != 0 {
		t.Errorf("idle reclaim took the entry with a torn stamp (idle evictions %d)", res.IdleEvicted)
	}
}

// A sidecar that exists but cannot be read gives its write time too.
func TestASidecarThatCannotBeReadReadsAsItsWriteTime(t *testing.T) {
	dir := t.TempDir()
	sidecar := filepath.Join(dir, lastUsedFile)
	if err := os.Mkdir(sidecar, 0o755); err != nil {
		t.Fatal(err)
	}
	written := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	if err := os.Chtimes(sidecar, written, written); err != nil {
		t.Fatal(err)
	}
	if got, gen := readLastUsed(dir); !got.Equal(written) || gen != -1 {
		t.Fatalf("unreadable sidecar reads (%v, %d), want (%v, -1)", got, gen, written)
	}
}
