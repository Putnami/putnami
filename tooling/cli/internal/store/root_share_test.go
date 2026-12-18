package store

import (
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"go.putnami.dev/tooling/cli/internal/fileindex"
)

// fixedShares answers every query with share and counts the queries.
type fixedShares struct {
	share string
	calls atomic.Int32
}

func (f *fixedShares) ShareRootFile(RootShareQuery, []byte) string {
	f.calls.Add(1)
	return f.share
}

func (f *fixedShares) PrimeRootShares([]RootShareQuery) {}

// A workspace digest that reads a root file by share folds the share in place
// of the file's bytes, is memoized for the run apart from the digest that
// reads the file whole, and is never answered by the input record: a later
// run asks the resolver again, while the whole digest is recorded.
func TestADigestThatReadsAShareIsNeverRecorded(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	writeRecordTree(t, root, map[string]string{"bun.lock": "lock", "package.json": "{}"})
	patterns := []string{"bun.lock", "package.json"}
	resolver := &fixedShares{share: strings.Repeat("a", 64)}
	shares := RootShareScope{Extension: "@test/lock", Project: "apps/web", Files: []string{"bun.lock"}, Resolver: resolver}
	record := useRecordAt(t, root)

	cm := NewCacheManager(nil)
	shared, err := cm.lookupFileHash(root, patterns, nil, ProjectConfigScope{}, shares)
	must(t, err)
	whole, err := cm.lookupFileHash(root, patterns, nil, ProjectConfigScope{}, RootShareScope{})
	must(t, err)
	if shared == whole {
		t.Fatal("the share folded the file's bytes")
	}
	if again, err := cm.lookupFileHash(root, patterns, nil, ProjectConfigScope{}, shares); err != nil || again != shared {
		t.Fatalf("the memoized share digest = %q, %v; want %q", again, err, shared)
	}
	if got := resolver.calls.Load(); got != 1 {
		t.Fatalf("the run asked %d shares, want 1: the digest is memoized", got)
	}
	other := shares
	other.Project = "packages/ui"
	if _, err := cm.lookupFileHash(root, patterns, nil, ProjectConfigScope{}, other); err != nil {
		t.Fatal(err)
	}
	if got := resolver.calls.Load(); got != 2 {
		t.Fatalf("another project asked %d shares in all, want 2: it keeps no other project's entry", got)
	}

	memo := root + "|" + strings.Join(patterns, ",") + "||"
	if key, ok := recordKey(memo, patterns, nil); !ok || !answered(record, key) {
		t.Fatal("the whole digest was not recorded")
	}
	sharedKey, _ := recordKey(memo+"|rootShares\x00@test/lock\x00apps/web\x00bun.lock", patterns, nil)
	if answered(record, sharedKey) {
		t.Fatal("the share digest was recorded")
	}
	if got, err := NewCacheManager(nil).lookupFileHash(root, patterns, nil, ProjectConfigScope{}, shares); err != nil || got != shared {
		t.Fatalf("a later run's share digest = %q, %v; want %q", got, err, shared)
	}
	if got := resolver.calls.Load(); got != 3 {
		t.Fatalf("a later run asked %d shares in all, want 3: the record answers none", got)
	}

	// A resolver that answers none keys the file whole.
	resolver.share = ""
	if got, err := NewCacheManager(nil).lookupFileHash(root, patterns, nil, ProjectConfigScope{}, shares); err != nil || got != whole {
		t.Fatalf("an unanswered share digest = %q, %v; want the whole digest %q", got, err, whole)
	}
	var none *CacheManager
	none.SetRootShareResolver(resolver)
	if none.RootShareResolver() != nil {
		t.Fatal("a nil manager holds a resolver")
	}
}

func answered(record *fileindex.Record, key string) bool {
	_, _, ok := record.Answer(inputDigestTable, key, record.Hold)
	return ok
}
