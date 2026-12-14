package cloudcli

import (
	"os"
	"path/filepath"
	"testing"

	extproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
)

// TestManifestDeclaresItsEnvironmentCatalog holds the catalog of the
// extension's cached tasks: every name they read is in the machine base, so
// the catalog is empty, and declaring it raises the manifest to the
// environment contract, under which the CLI closes those tasks.
func TestManifestDeclaresItsEnvironmentCatalog(t *testing.T) {
	spectest.Proves(t, "cloud/task-environment", "the-manifest-classes-what-its-cached-tasks-read", "the-catalog-validates-at-contract-40")

	data, err := os.ReadFile(filepath.Join("..", "..", "putnami.extension.json"))
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := extproto.NegotiateManifest("putnami.extension.json", data)
	if err != nil {
		t.Fatalf("the manifest does not load: %v", err)
	}
	if manifest.Environment == nil {
		t.Fatal("the manifest declares no environment catalog")
	}
	if diags := extproto.ValidateEnvironment(manifest); len(diags) > 0 {
		t.Fatalf("environment catalog: %v", diags)
	}
	if !extproto.DeclaresEnvironment(manifest) || manifest.CLIContract != extproto.RequiredCLIContract(manifest) {
		t.Fatalf("cliContract = %d, want the environment contract %d", manifest.CLIContract, extproto.RequiredCLIContract(manifest))
	}
	if len(manifest.Environment.Variables) != 0 || len(manifest.Environment.MachineFiles) != 0 || len(manifest.Environment.PathTools) != 0 {
		t.Fatalf("catalog = %+v, want none: the cached tasks read only the machine base", manifest.Environment)
	}
}
