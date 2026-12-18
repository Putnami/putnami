package test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

// runIdentityAs runs the identity job, requires status, and returns its
// manifest's bytes.
func runIdentityAs(t *testing.T, ctx *pctx.Context, status string) []byte {
	t.Helper()
	got, data, err := RunIdentity(ctx, jsonl.New(), nil)
	if err != nil || got != status {
		t.Fatalf("RunIdentity status=%q err=%v, want %s", got, err, status)
	}
	if data["manifest"] != IdentityManifestFile || data["unresolved"] != (status == "SKIP") {
		t.Fatalf("RunIdentity data = %v, want the manifest port %q and unresolved %v", data, IdentityManifestFile, status == "SKIP")
	}
	manifest, err := os.ReadFile(filepath.Join(ctx.OutputPath, IdentityManifestFile))
	if err != nil {
		t.Fatalf("RunIdentity wrote no manifest: %v", err)
	}
	return manifest
}

// An unresolved identity is reported as a skip, a result the engine never
// stores for test-identity-exec, which is not deterministic: no later run
// replays its random value, so its test run's key is shared by no other run.
// It still writes the manifest whose digest the test step folds. A resolved
// identity succeeds.
func TestAnUnresolvedIdentityIsReportedAsASkip(t *testing.T) {
	broken := identityFixture()
	for i := range broken {
		if broken[i].ImportPath == "example.com/dep" {
			broken[i].BuildID = ""
			broken[i].Error = &listedError{Err: "dep.go:3:9: undefined: x"}
		}
	}
	unresolved := &identityGo{listing: encodeListing(t, broken)}
	unresolved.install(t)
	if manifest := decodeIdentity(t, runIdentityAs(t, identityProject(t, nil), "SKIP")); manifest.Unresolved == "" {
		t.Fatalf("manifest = %+v, want it unresolved", manifest)
	}

	failing := &identityGo{listing: "go: go.mod:3: unknown directive: bogus\n", listingErr: errors.New("exit status 1")}
	failing.install(t)
	if manifest := decodeIdentity(t, runIdentityAs(t, identityProject(t, nil), "SKIP")); manifest.Unresolved == "" {
		t.Fatalf("manifest of a failed listing = %+v, want it unresolved", manifest)
	}

	resolved := &identityGo{listing: encodeListing(t, identityFixture())}
	resolved.install(t)
	if manifest := decodeIdentity(t, runIdentityAs(t, identityProject(t, nil), "OK")); manifest.Unresolved != "" {
		t.Fatalf("manifest = %+v, want it resolved", manifest)
	}
}
