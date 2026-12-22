package versioncmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// TestVersionUpdateOnAChannelInstallsTheCLIUnderTheChannelName checks that an
// upgrade on a named channel writes the install record putnami init reads:
// the channel in the installed name, as the installer writes it.
func TestVersionUpdateOnAChannelInstallsTheCLIUnderTheChannelName(t *testing.T) {
	spectest.Proves(t, "cli/init-channel", "upgrade-writes-the-install-record", "a-channel-upgrade-installs-the-cli-under-the-channel-name")
	binDir := t.TempDir()
	archivePath := filepath.Join(t.TempDir(), "release.tar.gz")
	writeTarGz(t, archivePath, map[string][]byte{cliArchiveEntry: []byte("fake-binary")})
	archive, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := hashFileSHA256(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Resolved-Version", "0.8.0-20261221082107-f34c32b57")
		w.Header().Set("X-Integrity", "sha256:"+hash)
		_, _ = w.Write(archive)
	}))
	defer srv.Close()
	t.Setenv("PUTNAMI_REGISTRY_URL", srv.URL)

	result, err := VersionUpdateWithOptions(context.Background(), "0.7.2", binDir, VersionUpdateOptions{Channel: "canary"})
	if err != nil {
		t.Fatalf("VersionUpdateWithOptions: %v", err)
	}
	want := filepath.Join(binDir, hostExecutable("putnami-go-canary"))
	if result.BinaryPath != want {
		t.Errorf("installed %s, want %s", result.BinaryPath, want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Errorf("installed binary missing: %v", err)
	}
	if result.Version != "0.8.0-20261221082107-f34c32b57" {
		t.Errorf("version = %q", result.Version)
	}
}

func TestInstallTagNamesAChannelAndElseTheVersion(t *testing.T) {
	spectest.Proves(t, "cli/init-channel", "upgrade-writes-the-install-record", "a-channel-upgrade-installs-the-cli-under-the-channel-name")
	for _, tt := range []struct{ channel, want string }{
		{"canary", "canary"},
		{"rc-1.2", "rc-1.2"},
		{"", "1.2.3"},
		{"latest", "1.2.3"},
		{"stable", "1.2.3"},
		{"1.2.3", "1.2.3"},
		{"v1.2.3-rc.1", "1.2.3"},
		{"../evil", "1.2.3"},
		{"Canary", "1.2.3"},
	} {
		if got := installTag(tt.channel, "1.2.3"); got != tt.want {
			t.Errorf("installTag(%q) = %q, want %q", tt.channel, got, tt.want)
		}
	}
}
