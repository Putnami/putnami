package deliverycli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	clicore "go.putnami.dev/cloud/extension/internal/clicore"
	registry "go.putnami.dev/protocol/registry"
)

// imageLayersNoCredential runs ImageLayers without a read credential source.
func imageLayersNoCredential(params map[string]any, args []string, workspaceRoot string, env map[string]string, ioctx clicore.IO) error {
	return ImageLayers(params, args, workspaceRoot, env, ioctx, nil)
}

// readCredentialFor is a read source whose credential serves rawURL's host.
func readCredentialFor(t *testing.T, bearer, rawURL string) ReadCredentialSource {
	t.Helper()
	origin, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	return func(context.Context) (*registry.Credential, error) {
		return &registry.Credential{Bearer: bearer, ExpiresAt: "2099-01-01T00:00:00Z", Hosts: []string{origin.Host}}, nil
	}
}

func TestImageLayersPrivateCLIRequiresThePinnedBytes(t *testing.T) {
	const token = "pkt_private_layer"
	payload := []byte("private-pinned-linux-cli")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "private CLI", http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("channel") != "1.2.3" || r.URL.Query().Get("arch") != "x64" {
			t.Error("image producer did not request the pinned platform and version")
		}
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	previousSource := imageLayersCLIDistFor
	t.Cleanup(func() { imageLayersCLIDistFor = previousSource })
	imageLayersCLIDistFor = func(*http.Client) imageLayersCLIDist {
		return putServerDist{client: server.Client(), base: server.URL}
	}
	read := readCredentialFor(t, token, server.URL)
	workspace := imageLayersToolWorkspace(t)
	imageLayersLock(t, workspace, "1.2.3", map[string]string{"linux/amd64": sha256Hex(payload)})
	project := imageLayersProject(t, `{"layers":[`+imageLayersCLILayer+`]}`)
	if err := ImageLayers(map[string]any{"project": project}, nil, workspace, nil, imageLayersIO(new([]string)), read); err != nil {
		t.Fatal(err)
	}
	installed, err := os.ReadFile(filepath.Join(project, ".gen", "layers", "bin", "putnami"))
	if err != nil || string(installed) != string(payload) {
		t.Fatalf("private CLI bytes were not installed exactly: %v", err)
	}
	otherHost := readCredentialFor(t, token, "https://other.example")
	anonymous := imageLayersProject(t, `{"layers":[`+imageLayersCLILayer+`]}`)
	if err := ImageLayers(map[string]any{"project": anonymous}, nil, workspace, nil, imageLayersIO(new([]string)), otherHost); err == nil {
		t.Fatal("a credential scoped to another host reached the download")
	}
	badProject := imageLayersProject(t, `{"layers":[`+imageLayersCLILayer+`]}`)
	imageLayersLock(t, workspace, "1.2.3", map[string]string{"linux/amd64": strings.Repeat("0", 64)})
	if err := ImageLayers(map[string]any{"project": badProject}, nil, workspace, nil, imageLayersIO(new([]string)), read); err == nil || !strings.Contains(err.Error(), "integrity mismatch") {
		t.Fatalf("private credential bypassed the lock integrity: %v", err)
	}
	if _, err := os.Stat(filepath.Join(badProject, ".gen", "layers", "bin", "putnami")); !os.IsNotExist(err) {
		t.Fatal("unverified private bytes became an image layer")
	}
}

func TestPrivateCLIImageDownloadRefusesRedirectWithoutChangingCallerClient(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("image download followed a redirect")
		_, _ = w.Write([]byte("unexpected"))
	}))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer pkt_origin_only" {
			t.Error("native origin did not receive its credential")
		}
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()
	client := origin.Client()
	dist := putServerDist{client: client, base: origin.URL}
	ctx := context.WithValue(context.Background(), imageLayersReadKey{}, readCredentialFor(t, "pkt_origin_only", origin.URL))
	if body, err := dist.Open(ctx, "1.2.3"); err == nil {
		_ = body.Close()
		t.Fatal("redirect was accepted as a pinned CLI")
	}
	if client.CheckRedirect != nil || client.Timeout != 0 {
		t.Fatal("image download changed the shared caller client")
	}
}

func TestImageLayersReusesVerifiedCLIStoreWithoutCredentials(t *testing.T) {
	payload := []byte("pinned-runner-cli")
	integrity := sha256Hex(payload)
	store := t.TempDir()
	t.Setenv("PUTNAMI_ARTIFACT_DIR", store)
	cached := filepath.Join(store, "cli", integrity, "putnami")
	if err := os.MkdirAll(filepath.Dir(cached), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cached, payload, 0o755); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("warm verified CLI unexpectedly required registry access")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	previous := imageLayersCLIDistFor
	t.Cleanup(func() { imageLayersCLIDistFor = previous })
	imageLayersCLIDistFor = func(*http.Client) imageLayersCLIDist {
		return putServerDist{client: server.Client(), base: server.URL}
	}
	workspace := imageLayersToolWorkspace(t)
	imageLayersLock(t, workspace, "1.2.3", map[string]string{"linux/amd64": integrity})
	project := imageLayersProject(t, `{"layers":[`+imageLayersCLILayer+`]}`)
	if err := imageLayersNoCredential(map[string]any{"project": project}, nil, workspace, nil, imageLayersIO(new([]string))); err != nil {
		t.Fatal(err)
	}
	installed, err := os.ReadFile(filepath.Join(project, ".gen", "layers", "bin", "putnami"))
	if err != nil || string(installed) != string(payload) {
		t.Fatalf("cached CLI installation = %q, %v", installed, err)
	}
	if err := os.WriteFile(cached, []byte("tampered-cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	badProject := imageLayersProject(t, `{"layers":[`+imageLayersCLILayer+`]}`)
	if err := imageLayersNoCredential(map[string]any{"project": badProject}, nil, workspace, nil, imageLayersIO(new([]string))); err == nil || !strings.Contains(err.Error(), "integrity mismatch") {
		t.Fatalf("tampered cached CLI was accepted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(badProject, ".gen", "layers", "bin", "putnami")); !os.IsNotExist(err) {
		t.Fatal("tampered cached bytes became an image layer")
	}
}
