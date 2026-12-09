package store

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	cache "go.putnami.dev/protocol/cache"
)

func TestCacheManagerRemoteFacade(t *testing.T) {
	local := NewLocalStore(t.TempDir())
	cm := NewCacheManager(local)

	hit, f := distHit(t, hashA, map[string]string{"out.txt": "artifact"})
	digest := cache.DigestOf([]byte("artifact"))

	if _, err := cm.MaterializeTaskEntry(hit, f.fetch); err != nil {
		t.Fatalf("MaterializeTaskEntry: %v", err)
	}
	copied, err := cm.LookupTaskEntry(hashA)
	if err != nil {
		t.Fatalf("LookupTaskEntry of the materialized entry: %v", err)
	}
	if copied == nil || copied.ResultHead.Status != "success" {
		t.Fatalf("materialized entry = %#v", copied)
	}

	reader, err := cm.OpenBlob(digest)
	if err != nil {
		t.Fatalf("OpenBlob materialized digest: %v", err)
	}
	reader.Close()
}

func TestCacheTrustAcceptsProviderChannels(t *testing.T) {
	tests := []struct {
		name    string
		trust   CacheTrust
		channel cache.Channel
		want    bool
	}{
		{"any trusted", CacheTrustAny, cache.ChannelTrusted, true},
		{"any hint", CacheTrustAny, cache.ChannelHint, true},
		{"any legacy", CacheTrustAny, "", true},
		{"ci trusted", CacheTrustCI, cache.ChannelTrusted, true},
		{"ci hint", CacheTrustCI, cache.ChannelHint, false},
		{"ci legacy", CacheTrustCI, "", false},
		{"none trusted", CacheTrustNone, cache.ChannelTrusted, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.trust.Accepts(tt.channel); got != tt.want {
				t.Errorf("Accepts(%q) = %t, want %t", tt.channel, got, tt.want)
			}
		})
	}
	for _, trust := range []CacheTrust{CacheTrustAny, CacheTrustCI, CacheTrustNone} {
		if !trust.Valid() {
			t.Errorf("%q should be valid", trust)
		}
	}
	if CacheTrust("unsafe").Valid() {
		t.Error("unknown trust policy should be invalid")
	}
	if !CacheTrustAny.AllowsRemoteRunMarkers() {
		t.Error("any should allow unproven remote run markers")
	}
	for _, trust := range []CacheTrust{CacheTrustCI, CacheTrustNone, CacheTrust("unsafe")} {
		if trust.AllowsRemoteRunMarkers() {
			t.Errorf("%q should reject unproven remote run markers", trust)
		}
	}
}

func TestCacheManagerPrefetchBlobsWarmsCASWithoutActionEntry(t *testing.T) {
	local := NewLocalStore(t.TempDir())
	cm := NewCacheManager(local)
	content := []byte("hint artifact")
	digest := cache.DigestOf(content)
	manifest := &cache.Manifest{Files: []cache.FileEntry{{
		Path: "dist/hint.txt", Digest: digest, Mode: 0o644, Size: int64(len(content)),
	}}}

	if err := cm.PrefetchBlobs(manifest, func(string) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(content)), nil
	}); err != nil {
		t.Fatalf("PrefetchBlobs: %v", err)
	}
	if blobs, err := os.ReadDir(filepath.Join(local.Root(), "blobs")); err == nil && len(blobs) != 0 {
		t.Fatalf("hint prefetch published an action entry: %v", blobs)
	} else if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	r, err := cm.OpenBlob(digest)
	if err != nil {
		t.Fatalf("prefetched blob not present in CAS: %v", err)
	}
	got, _ := io.ReadAll(r)
	_ = r.Close()
	if string(got) != string(content) {
		t.Fatalf("prefetched bytes = %q, want %q", got, content)
	}
}
