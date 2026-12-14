package clicore

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestReadCloudLinkIgnoresALeftoverLinkCache pins that the manifest is the only
// source of the link: a workspace holding just the .putnami/cloud-link.json an
// older CLI cached, with a complete workspace_id and control_plane_url, is not
// configured.
func TestReadCloudLinkIgnoresALeftoverLinkCache(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	file := filepath.Join(root, ".putnami", "cloud-link.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(file, []byte(`{"workspace_id":"ws-1","control_plane_url":"https://api.putnami.cloud"}`), 0o644); err != nil {
		t.Fatalf("write leftover cache: %v", err)
	}

	_, err := ReadCloudLink(root)
	if !errors.Is(err, ErrWorkspaceNotConfigured) {
		t.Fatalf("ReadCloudLink = %v, want ErrWorkspaceNotConfigured", err)
	}
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != ExitUsage {
		t.Fatalf("ReadCloudLink error = %#v, want an ExitUsage error", err)
	}
	if _, err := ReadCloudWorkspaceConfig(root); !errors.Is(err, ErrWorkspaceNotConfigured) {
		t.Fatalf("ReadCloudWorkspaceConfig = %v, want ErrWorkspaceNotConfigured", err)
	}
}

func TestReadCloudWorkspaceConfigReturnsLinkAndManifestOptions(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	manifest := map[string]any{
		"options": map[string]any{
			"@putnami/cloud": map[string]any{
				"workspace": map[string]any{"workspace_id": "ws-1"},
				"intelligence": map[string]any{
					"workspace": "cloud",
					"baseUrl":   "https://intelligence.putnami.cloud",
				},
			},
		},
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "putnami.workspace.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	config, err := ReadCloudWorkspaceConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := StringValue(config.Link["workspace_id"]); got != "ws-1" {
		t.Fatalf("workspace_id = %q, want ws-1", got)
	}
	intelligence, _ := config.Options["intelligence"].(map[string]any)
	if got := StringValue(intelligence["workspace"]); got != "cloud" {
		t.Fatalf("intelligence workspace = %q, want cloud", got)
	}
	if got := StringValue(config.Link["control_plane_url"]); got != DefaultControlPlaneURL {
		t.Fatalf("control_plane_url = %q, want %q", got, DefaultControlPlaneURL)
	}
}
