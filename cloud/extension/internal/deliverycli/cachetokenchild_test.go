package deliverycli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	clicore "go.putnami.dev/cloud/extension/internal/clicore"
	cache "go.putnami.dev/protocol/cache"
)

// signedInTokenRecipe stands in for `putnami cloud token --for cache` of a
// signed-in developer: a `putnami` on PATH that records each run in the file
// it returns and prints a bearer.
func signedInTokenRecipe(t *testing.T, cacheURL string) (workspaceRoot, runs string) {
	t.Helper()
	bin := t.TempDir()
	runs = filepath.Join(t.TempDir(), "token-runs")
	script := "#!/bin/sh\necho \"$*\" >> '" + runs + "'\necho developer-cache-token\n"
	if err := os.WriteFile(filepath.Join(bin, "putnami"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("PUTNAMI_CACHE_URL", "")
	t.Setenv("PUTNAMI_CACHE_TOKEN", "")
	t.Setenv(cloudTokenEnv, "")
	t.Setenv(SessionReporterIngestURLEnv, "")
	home := t.TempDir()
	t.Setenv("PUTNAMI_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte(`{"access_token":"developer-session"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	workspaceRoot = t.TempDir()
	recipe := &clicore.TokenSource{Command: cacheTokenCommand()}
	if err := WriteCacheConfig(workspaceRoot, &CacheConfig{Enabled: true, URL: cacheURL, Mode: "full", Token: recipe}); err != nil {
		t.Fatal(err)
	}
	return workspaceRoot, runs
}

func tokenRuns(t *testing.T, runs string) int {
	t.Helper()
	data, err := os.ReadFile(runs)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "\n")
}

// A session that serves no job, the one core starts to settle an unchanged
// run's marker, starts no token child: nothing it does reaches the cache
// server. The first operation that does reach it runs the recipe once, and
// sends the bearer it printed.
func TestASessionThatServesNoJobStartsNoTokenChild(t *testing.T) {
	var bearers atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer developer-cache-token" {
			bearers.Add(1)
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	workspaceRoot, runs := signedInTokenRecipe(t, srv.URL)

	s := newProviderSession(workspaceRoot, io.Discard)
	t.Cleanup(s.close)
	result := mustInit(t, s, &cache.InitializeParams{
		ProtocolVersion: cache.ProviderProtocolVersion,
		BlobExchangeDir: t.TempDir(),
		Capabilities:    []string{cache.CapabilityReadOnly, cache.CapabilityMarkerScope, cache.CapabilityProviderConfiguration},
	})
	if !result.Ready {
		t.Fatal("a signed-in session is not ready")
	}
	if result.MarkerScope == nil || !s.readOnly {
		t.Fatalf("precondition: a signed-in developer's session is read-only and names its marker scope: scope %+v, read-only %v", result.MarkerScope, s.readOnly)
	}
	if n := tokenRuns(t, runs); n != 0 {
		t.Fatalf("initialize started %d token children, want none", n)
	}
	mustSummary(t, s)
	if n := tokenRuns(t, runs); n != 0 {
		t.Fatalf("the session started %d token children, want none", n)
	}

	s.markerLookup(
		&cache.ProviderRequest{ProtocolVersion: cache.ProviderProtocolVersion, ID: 3, Op: cache.OpMarkerLookup},
		&cache.MarkerLookupParams{Workspace: "workspace", Branch: "main", Commands: []string{"build"}},
	)
	if n := tokenRuns(t, runs); n != 1 {
		t.Fatalf("a marker lookup started %d token children, want 1", n)
	}
	if bearers.Load() == 0 {
		t.Fatal("the marker lookup did not send the bearer the recipe printed")
	}
}

// A session a job may reach still negotiates the object cache, and so still
// resolves its bearer at initialize.
func TestASessionJobsReachProbesWithItsBearer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	workspaceRoot, runs := signedInTokenRecipe(t, srv.URL)

	s := newProviderSession(workspaceRoot, io.Discard)
	t.Cleanup(s.close)
	mustInit(t, s, &cache.InitializeParams{
		ProtocolVersion: cache.ProviderProtocolVersion,
		BlobExchangeDir: shortExchangeDir(t),
		Capabilities:    []string{cache.CapabilityObjectCache, cache.CapabilityReadOnly},
	})
	if n := tokenRuns(t, runs); n != 1 {
		t.Fatalf("an object-cache negotiation started %d token children, want 1", n)
	}
}

// A signed-out developer's session answers ready: false without running the
// recipe, whether or not a job may reach it: no stored session means the
// recipe cannot mint a bearer. It says why once, with the fix.
func TestASignedOutSessionIsNotReadyAndStartsNoTokenChild(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a signed-out session reached the cache server: %s", r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	for _, capabilities := range [][]string{
		{cache.CapabilityReadOnly, cache.CapabilityMarkerScope},
		{cache.CapabilityObjectCache, cache.CapabilityReadOnly, cache.CapabilityMarkerScope},
	} {
		workspaceRoot, runs := signedInTokenRecipe(t, srv.URL)
		if err := os.Remove(filepath.Join(os.Getenv("PUTNAMI_HOME"), "auth.json")); err != nil {
			t.Fatal(err)
		}
		var logw strings.Builder
		s := newProviderSession(workspaceRoot, &logw)
		result := mustInit(t, s, &cache.InitializeParams{
			ProtocolVersion: cache.ProviderProtocolVersion,
			BlobExchangeDir: shortExchangeDir(t),
			Capabilities:    capabilities,
		})
		s.close()
		if result.Ready || result.MarkerScope != nil {
			t.Fatalf("%v: a signed-out session answered ready %v, scope %+v; want not ready and no scope", capabilities, result.Ready, result.MarkerScope)
		}
		if n := tokenRuns(t, runs); n != 0 {
			t.Fatalf("%v: a signed-out session started %d token children, want none", capabilities, n)
		}
		if got := logw.String(); strings.Count(got, "putnami cloud login") != 1 {
			t.Fatalf("%v: the session did not say once to sign in: %q", capabilities, got)
		}
	}
}
