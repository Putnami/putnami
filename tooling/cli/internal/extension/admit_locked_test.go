package extension

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/tooling/cli/internal/layout"
	"go.putnami.dev/tooling/cli/internal/lockfile"
)

// AdmitLocked downloads the pinned archive, verifies it against the lock's
// digest for this platform, admits it to the store and leaves the workspace's
// link to the extension alone; a second call reads the store.
func TestAdmitLocked_AdmitsTheVerifiedArchiveWithoutLinkingIt(t *testing.T) {
	t.Setenv(UnsafeInstallEnv, "")
	t.Setenv("PUTNAMI_ARTIFACT_DIR", t.TempDir())
	archiveBytes := buildExtensionArchive(t, "@putnami/test", "1.2.3")
	archiveHash := sha256Bytes(archiveBytes)
	downloads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		downloads++
		w.Header().Set("X-Resolved-Version", "1.2.3")
		w.Write(archiveBytes)
	}))
	defer srv.Close()
	ws := t.TempDir()
	inst := &Installer{WorkspaceRoot: ws, ResolverURL: srv.URL, HTTPClient: srv.Client()}
	entry := lockfile.LockEntry{Version: "1.2.3", Integrities: map[string]string{currentPlatform(): archiveHash}}

	for range 2 {
		dir, err := inst.AdmitLocked(context.Background(), "@putnami/test", entry)
		if err != nil {
			t.Fatalf("AdmitLocked: %v", err)
		}
		if !strings.Contains(dir, filepath.Join("sha256", archiveHash[:2], archiveHash)) {
			t.Errorf("admitted to %q, want the store entry of the archive digest", dir)
		}
		if _, err := os.Stat(filepath.Join(dir, "putnami.extension.json")); err != nil {
			t.Errorf("the admitted tree has no manifest: %v", err)
		}
	}
	if downloads != 1 {
		t.Errorf("downloaded %d times, want once", downloads)
	}
	if _, err := os.Lstat(layout.StableDir(ws, layout.Extensions, "@putnami/test")); !os.IsNotExist(err) {
		t.Errorf("admitting linked the workspace's install: %v", err)
	}
}

// AdmitLocked refuses a pin with no digest for this platform, and bytes that
// do not match the pinned digest.
func TestAdmitLocked_RefusesUnverifiedBytes(t *testing.T) {
	t.Setenv(UnsafeInstallEnv, "")
	t.Setenv("PUTNAMI_ARTIFACT_DIR", t.TempDir())
	archiveBytes := buildExtensionArchive(t, "@putnami/test", "1.2.3")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Resolved-Version", "1.2.3")
		w.Write(archiveBytes)
	}))
	defer srv.Close()
	inst := &Installer{WorkspaceRoot: t.TempDir(), ResolverURL: srv.URL, HTTPClient: srv.Client()}
	if _, err := inst.AdmitLocked(context.Background(), "@putnami/test", lockfile.LockEntry{Version: "1.2.3"}); err == nil {
		t.Error("a pin without this platform's digest was admitted")
	}
	wrong := lockfile.LockEntry{Version: "1.2.3", Integrities: map[string]string{currentPlatform(): strings.Repeat("a", 64)}}
	if _, err := inst.AdmitLocked(context.Background(), "@putnami/test", wrong); err == nil {
		t.Error("bytes that do not match the pinned digest were admitted")
	}
}
