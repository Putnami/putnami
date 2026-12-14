package extension

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
)

// Discovery reads a directory's putnami.json only beside a manifest, so a
// project's own configuration is witnessed only where a manifest lies.
func TestDiscoveryWitnessesAPutnamiJSONOnlyBesideAManifest(t *testing.T) {
	root := t.TempDir()
	project, ext := filepath.Join(root, "project"), filepath.Join(root, "ext")
	for _, path := range []string{filepath.Join(project, "putnami.json"), filepath.Join(ext, "putnami.json"), filepath.Join(ext, extensionmodel.ManifestFilename)} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	taken := WitnessProbes(func(path string) string { return "stat of " + path })
	probing(project)
	probing(ext)
	witnessed := taken()
	for path, want := range map[string]bool{
		project: true, filepath.Join(project, extensionmodel.ManifestFilename): true, filepath.Join(project, "putnami.json"): false,
		ext: true, filepath.Join(ext, extensionmodel.ManifestFilename): true, filepath.Join(ext, "putnami.json"): true,
	} {
		if _, ok := witnessed[path]; ok != want {
			t.Errorf("%s witnessed: %v, want %v (witnessed %v)", path, ok, want, slices.Sorted(maps.Keys(witnessed)))
		}
	}
}
