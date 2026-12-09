package remotecache

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	cache "go.putnami.dev/protocol/cache"
	"go.putnami.dev/protocol/features/spectest"
)

// A provider's settled answer carries the scope it named; an answer it did not
// settle, or a provider that names no scope, carries none, so the next run
// publishes again.
func TestAPublishedMarkerCarriesTheScopeTheProviderNamed(t *testing.T) {
	spectest.Proves(t, "cache/remote-cache-contract", "a-settled-marker-is-kept-under-its-scope", "the-cli-carries-the-scope-of-a-settled-answer")
	for _, tc := range []struct {
		name  string
		env   map[string]string
		scope string
	}{
		{"published", map[string]string{"FAKE_MARKER_SCOPE": "sha256:k"}, "sha256:k"},
		{"read-only", map[string]string{"FAKE_MARKER_SCOPE": "sha256:k", "FAKE_READ_ONLY_ECHO": "1"}, "sha256:k"},
		{"kept, in effect", map[string]string{"FAKE_MARKER_SCOPE": "sha256:k", "FAKE_MARKER_IN_EFFECT": "cafef00d"}, "sha256:k"},
		{"another marker in effect", map[string]string{"FAKE_MARKER_SCOPE": "sha256:k", "FAKE_MARKER_IN_EFFECT": "0ther"}, ""},
		{"no marker in the answer", map[string]string{"FAKE_MARKER_SCOPE": "sha256:k", "FAKE_MARKER_IN_EFFECT": "none"}, ""},
		{"no scope", nil, ""},
		{"not ready", map[string]string{"FAKE_MARKER_SCOPE": "sha256:k", "FAKE_NOT_READY": "1"}, ""},
		{"initialize failed", map[string]string{"FAKE_MARKER_SCOPE": "sha256:k", "FAKE_INITIALIZE_FAIL": "1"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useInProcessFakeProvider(t)
			remote, _ := loadFakeProvider(t, t.TempDir(), tc.env)
			if remote.ProviderIdentity() == "" {
				t.Fatal("a provider-backed cache names no provider")
			}
			got := ""
			if witness := remote.PublishRunMarker(context.Background(), "ws-id", "main", []string{"build"}, "", "cafef00d", ""); witness != nil {
				got = witness.ScopeKey
			}
			if got != tc.scope {
				t.Fatalf("scope %q, want %q", got, tc.scope)
			}
		})
	}
	var none *RemoteCache
	if none.PublishRunMarker(context.Background(), "ws-id", "main", []string{"build"}, "", "cafef00d", "") != nil || none.ProviderIdentity() != "" {
		t.Fatal("a run with no remote cache named a scope or a provider")
	}
}

// The run-end marker publish is the one start no job follows, so the session
// it starts asks for no object cache: negotiating one can cost the provider a
// credential. A session a job may reach still asks for it.
func TestAMarkerOnlySessionAsksForNoObjectCache(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start func(*RemoteCache)
		want  bool
	}{
		{"run-end marker publish", func(r *RemoteCache) {
			r.PublishRunMarker(context.Background(), "ws-id", "main", []string{"build"}, "", "cafef00d", "")
		}, false},
		{"a start jobs may follow", func(r *RemoteCache) {
			if err := r.StartProvider(context.Background(), nil, nil); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"a marker lookup", func(r *RemoteCache) {
			r.LookupRunMarker(context.Background(), "ws-id", "main", []string{"build"}, "")
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useInProcessFakeProvider(t)
			wsRoot := t.TempDir()
			capabilitiesOut := filepath.Join(wsRoot, "capabilities.txt")
			remote, _ := loadFakeProvider(t, wsRoot, map[string]string{"FAKE_CAPABILITIES_OUT": capabilitiesOut, "FAKE_MARKER_SCOPE": "sha256:k"})
			tc.start(remote)
			got, err := os.ReadFile(capabilitiesOut)
			if err != nil {
				t.Fatalf("the provider was not initialized: %v", err)
			}
			if listed := slices.Contains(strings.Split(string(got), ","), cache.CapabilityObjectCache); listed != tc.want {
				t.Fatalf("initialize capabilities = %s; object cache listed %v, want %v", got, listed, tc.want)
			}
		})
	}
}
