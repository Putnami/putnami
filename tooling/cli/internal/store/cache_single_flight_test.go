package store

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// lookups is how many concurrent lookups of one key the single-flight tests
// run.
const lookups = 8

// stuck is how long a single-flight test waits for lookups to reach a point
// before it fails: they reach it at once unless the memo is broken.
const stuck = 30 * time.Second

// barrier is passed once n callers arrived.
type barrier struct {
	n       int32
	arrived atomic.Int32
	passed  chan struct{}
}

func newBarrier(n int) *barrier {
	return &barrier{n: int32(n), passed: make(chan struct{})}
}

func (b *barrier) arrive() {
	if b.arrived.Add(1) == b.n {
		close(b.passed)
	}
}

// await waits until n callers arrived, and fails the test when they do not.
func (b *barrier) await(t *testing.T, what string) {
	select {
	case <-b.passed:
	case <-time.After(stuck):
		t.Errorf("%s: %d of %d arrived after %s", what, b.arrived.Load(), b.n, stuck)
	}
}

// observeWaits counts the lookups that wait for another one's computation in
// waits, for the length of the test.
func observeWaits(t *testing.T, waits *barrier) {
	t.Helper()
	original := awaitDigest
	t.Cleanup(func() { awaitDigest = original })
	awaitDigest = func(key string, flight <-chan struct{}) {
		waits.arrive()
		original(key, flight)
	}
}

// Concurrent lookups of one digest compute it once: the others wait for that
// computation and answer from the memo, with the value it computed.
func TestConcurrentLookupsOfOneDigestComputeItOnce(t *testing.T) {
	dir := t.TempDir()
	writeRegionFile(t, filepath.Join(dir, "src", "main.txt"), "main")

	cm := NewCacheManager(nil)
	waits := newBarrier(lookups - 1)
	observeWaits(t, waits)
	original := memoizedHashFiles
	t.Cleanup(func() { memoizedHashFiles = original })
	var computations atomic.Int32
	memoizedHashFiles = func(cut CandidateSource, dir string, patterns []string, expander InputExpander, scope ProjectConfigScope) (string, *selectionWitness, error) {
		if computations.Add(1) == 1 {
			waits.await(t, "the lookups waiting for the first computation")
		}
		return original(cut, dir, patterns, expander, scope)
	}

	hashes := make([]string, lookups)
	var wg sync.WaitGroup
	for i := range lookups {
		wg.Go(func() {
			hash, err := cm.HashFiles(dir, []string{"src/**"}, nil, ProjectConfigScope{})
			if err != nil {
				t.Error(err)
			}
			hashes[i] = hash
		})
	}
	wg.Wait()

	if n := computations.Load(); n != 1 {
		t.Errorf("%d concurrent lookups of one digest computed it %d times, want once", lookups, n)
	}
	alone, _, err := original(nil, dir, []string{"src/**"}, nil, ProjectConfigScope{})
	if err != nil {
		t.Fatal(err)
	}
	for i, hash := range hashes {
		if hash != alone {
			t.Errorf("lookup %d answered %q, want %q, the digest a lookup alone computes", i, hash, alone)
		}
	}
}

// Lookups that waited for a computation the memo did not keep, because a write
// landed in its region meanwhile, compute the digest themselves, all at once:
// none answers with the bytes from before the write, and none waits for
// another's computation again.
func TestLookupsThatWaitedForAnUnmemoizedDigestComputeItThemselvesAtOnce(t *testing.T) {
	dir := t.TempDir()
	layer := filepath.Join(dir, ".gen", "base.tar")
	writeRegionFile(t, layer, "old layer")

	cm := NewCacheManager(nil)
	waits := newBarrier(lookups - 1)
	observeWaits(t, waits)
	computing := newBarrier(lookups - 1)
	original := memoizedHashFiles
	t.Cleanup(func() { memoizedHashFiles = original })
	var computations atomic.Int32
	memoizedHashFiles = func(cut CandidateSource, dir string, patterns []string, expander InputExpander, scope ProjectConfigScope) (string, *selectionWitness, error) {
		if computations.Add(1) == 1 {
			hash, witness, err := original(cut, dir, patterns, expander, scope)
			waits.await(t, "the lookups waiting for the first computation")
			// The writer lands its output and invalidates while this digest of
			// the old bytes is still in flight.
			writeRegionFile(t, layer, "new layer")
			cm.InvalidateFileHashesUnder([]string{filepath.Dir(layer)})
			return hash, witness, err
		}
		// Every lookup that waited computes at the same time: one queued
		// behind another never arrives here while that one waits.
		computing.arrive()
		computing.await(t, "the lookups computing after the write")
		return original(cut, dir, patterns, expander, scope)
	}

	hashes := make([]string, lookups)
	var wg sync.WaitGroup
	for i := range lookups {
		wg.Go(func() {
			hash, err := cm.HashFiles(dir, []string{".gen/**"}, nil, ProjectConfigScope{})
			if err != nil {
				t.Error(err)
			}
			hashes[i] = hash
		})
	}
	wg.Wait()

	fresh, _, err := original(nil, dir, []string{".gen/**"}, nil, ProjectConfigScope{})
	if err != nil {
		t.Fatal(err)
	}
	stale := 0
	for _, hash := range hashes {
		if hash != fresh {
			stale++
		}
	}
	if stale != 1 {
		t.Errorf("%d lookups answered a digest other than the one of the bytes the write left, want 1, the lookup that computed before it", stale)
	}
	if n := computations.Load(); n != lookups {
		t.Errorf("the digest was computed %d times, want %d: once before the write, then by each lookup that waited", n, lookups)
	}
}

// A lookup that misses the memo claims the computation of its key only while
// no entry is memoized there: the check and the claim are one, so a lookup
// that comes after a computation was memoized answers from the memo.
func TestALookupClaimsAKeyOnlyWhileTheMemoHoldsNoEntryAtIt(t *testing.T) {
	var memo inputHashMemo
	const key = "dir|src/**"
	generation, release, wait, memoized := memo.begin(key, true)
	if release == nil || wait != nil || memoized {
		t.Fatalf("the first lookup of an empty memo: release %v, wait %v, memoized %v; want it to claim the key", release != nil, wait != nil, memoized)
	}
	if _, other, wait, memoized := memo.begin(key, true); other != nil || wait == nil || memoized {
		t.Fatalf("a lookup while the key is claimed: release %v, wait %v, memoized %v; want it to wait", other != nil, wait != nil, memoized)
	}
	if _, other, wait, memoized := memo.begin(key, false); other != nil || wait != nil || memoized {
		t.Fatalf("a lookup that waited once: release %v, wait %v, memoized %v; want it to compute unclaimed", other != nil, wait != nil, memoized)
	}
	memo.memoize(key, generation, "digest", InputRegion{}, nil)
	release()
	if _, other, wait, memoized := memo.begin(key, true); other != nil || wait != nil || !memoized {
		t.Fatalf("a lookup once the digest is memoized: release %v, wait %v, memoized %v; want it to answer from the memo", other != nil, wait != nil, memoized)
	}
	// An entry a write left pending is no answer, as lookup says: the lookup
	// claims the key rather than look it up again for ever.
	memo.mu.Lock()
	pending := memo.entries[key]
	pending.pending, pending.witness = true, &selectionWitness{}
	memo.entries[key] = pending
	memo.mu.Unlock()
	if _, ok := memo.lookup(key); ok {
		t.Fatal("lookup answered a pending entry")
	}
	if _, other, wait, memoized := memo.begin(key, true); other == nil || wait != nil || memoized {
		t.Fatalf("a lookup of a pending entry: release %v, wait %v, memoized %v; want it to claim the key", other != nil, wait != nil, memoized)
	}
}

// Concurrent lookups of one set of extra files hash it once, and answer alike.
func TestConcurrentLookupsOfOneExtraFileSetHashItOnce(t *testing.T) {
	root := t.TempDir()
	asset := filepath.Join(root, "assets", "logo.svg")
	writeRegionFile(t, asset, "<svg/>")

	cm := NewCacheManager(nil)
	waits := newBarrier(lookups - 1)
	observeWaits(t, waits)
	original := memoizedExtraFilesDigest
	t.Cleanup(func() { memoizedExtraFilesDigest = original })
	var computations atomic.Int32
	memoizedExtraFilesDigest = func(workspaceRoot string, paths []string) (string, []string, error) {
		if computations.Add(1) == 1 {
			waits.await(t, "the lookups waiting for the first computation")
		}
		return original(workspaceRoot, paths)
	}

	hashes := make([]string, lookups)
	var wg sync.WaitGroup
	for i := range lookups {
		wg.Go(func() {
			hash, err := cm.lookupExtraFilesHash(root, []string{asset})
			if err != nil {
				t.Error(err)
			}
			hashes[i] = hash
		})
	}
	wg.Wait()

	if n := computations.Load(); n != 1 {
		t.Errorf("%d concurrent lookups of one extra-file set hashed it %d times, want once", lookups, n)
	}
	alone, _, err := original(root, []string{asset})
	if err != nil {
		t.Fatal(err)
	}
	for i, hash := range hashes {
		if hash != alone {
			t.Errorf("lookup %d answered %q, want %q", i, hash, alone)
		}
	}
}

// waitAll waits for wg, and fails the test when the lookups are stuck.
func waitAll(t *testing.T, wg *sync.WaitGroup, what string) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(stuck):
		t.Fatalf("%s: still waiting after %s", what, stuck)
	}
}

// A computation that fails releases its claim and memoizes nothing: the
// lookups that waited for it compute again, all at once, and fail alike, and
// a later lookup computes the digest anew and memoizes it.
func TestAFailedDigestReleasesItsClaimAndMemoizesNothing(t *testing.T) {
	dir := t.TempDir()
	writeRegionFile(t, filepath.Join(dir, "src", "main.txt"), "main")

	cm := NewCacheManager(nil)
	waits := newBarrier(lookups - 1)
	observeWaits(t, waits)
	original := memoizedHashFiles
	t.Cleanup(func() { memoizedHashFiles = original })
	computing := newBarrier(lookups - 1)
	var failing atomic.Bool
	failing.Store(true)
	var computations atomic.Int32
	memoizedHashFiles = func(cut CandidateSource, dir string, patterns []string, expander InputExpander, scope ProjectConfigScope) (string, *selectionWitness, error) {
		if computations.Add(1) == 1 {
			waits.await(t, "the lookups waiting for the failing computation")
		} else if failing.Load() {
			// Every lookup that waited computes again, at the same time.
			computing.arrive()
			computing.await(t, "the lookups computing after the failure")
		}
		if failing.Load() {
			return "", nil, os.ErrPermission
		}
		return original(cut, dir, patterns, expander, scope)
	}

	var failed atomic.Int32
	var wg sync.WaitGroup
	for range lookups {
		wg.Go(func() {
			if _, err := cm.HashFiles(dir, []string{"src/**"}, nil, ProjectConfigScope{}); err != nil {
				failed.Add(1)
			}
		})
	}
	waitAll(t, &wg, "the lookups of a failing digest")
	if n := failed.Load(); n != lookups {
		t.Errorf("%d of %d lookups of a failing digest failed, want all", n, lookups)
	}
	if n := computations.Load(); n != lookups {
		t.Errorf("a digest that failed was computed %d times, want %d: once by the lookup that claimed it, then by each lookup that waited", n, lookups)
	}
	key := memoKey(dir, []string{"src/**"})
	if _, ok := cm.fileHashes.lookup(key); ok {
		t.Error("a failed digest was memoized")
	}

	failing.Store(false)
	if _, err := cm.HashFiles(dir, []string{"src/**"}, nil, ProjectConfigScope{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := cm.fileHashes.lookup(key); !ok {
		t.Error("the digest computed once the failure ended was not memoized: the failed claim still holds its key")
	}
}

// An extra-file set whose hashing fails releases its claim and memoizes
// nothing, as a project digest does.
func TestAFailedExtraFileSetReleasesItsClaimAndMemoizesNothing(t *testing.T) {
	root := t.TempDir()
	asset := filepath.Join(root, "assets", "logo.svg")
	writeRegionFile(t, asset, "<svg/>")

	cm := NewCacheManager(nil)
	waits := newBarrier(lookups - 1)
	observeWaits(t, waits)
	original := memoizedExtraFilesDigest
	t.Cleanup(func() { memoizedExtraFilesDigest = original })
	computing := newBarrier(lookups - 1)
	var failing atomic.Bool
	failing.Store(true)
	var computations atomic.Int32
	memoizedExtraFilesDigest = func(workspaceRoot string, paths []string) (string, []string, error) {
		if computations.Add(1) == 1 {
			waits.await(t, "the lookups waiting for the failing computation")
		} else if failing.Load() {
			// Every lookup that waited computes again, at the same time.
			computing.arrive()
			computing.await(t, "the lookups computing after the failure")
		}
		if failing.Load() {
			return "", nil, os.ErrPermission
		}
		return original(workspaceRoot, paths)
	}

	var failed atomic.Int32
	var wg sync.WaitGroup
	for range lookups {
		wg.Go(func() {
			if _, err := cm.lookupExtraFilesHash(root, []string{asset}); err != nil {
				failed.Add(1)
			}
		})
	}
	waitAll(t, &wg, "the lookups of a failing extra-file set")
	if n := failed.Load(); n != lookups {
		t.Errorf("%d of %d lookups of a failing extra-file set failed, want all", n, lookups)
	}
	if n := computations.Load(); n != lookups {
		t.Errorf("an extra-file set that failed was computed %d times, want %d: once by the lookup that claimed it, then by each lookup that waited", n, lookups)
	}
	key := root + "\x00" + asset
	if _, ok := cm.extraFileHashes.lookup(key); ok {
		t.Error("a failed extra-file digest was memoized")
	}

	failing.Store(false)
	if _, err := cm.lookupExtraFilesHash(root, []string{asset}); err != nil {
		t.Fatal(err)
	}
	if _, ok := cm.extraFileHashes.lookup(key); !ok {
		t.Error("the digest computed once the failure ended was not memoized: the failed claim still holds its key")
	}
}
