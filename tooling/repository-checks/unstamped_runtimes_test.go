package repositorychecks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Every extension runtime this repository builds with the Go extension reads
// its version from the manifest it is installed under, and links neither a
// version (`version-var`) nor the commit (`buildvcs`), so its bytes move only
// when its code does and a release that leaves it unchanged keeps the cache
// keys of its tasks (CLI ADR 0139).
func TestExtensionRuntimesLinkNoVersion(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	checked := 0
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", ".putnami", "dist", "node_modules", "out", "vendor", "testdata", "fixtures":
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Name() != "putnami.extension.json" {
			return nil
		}
		project := filepath.Join(filepath.Dir(path), "putnami.json")
		data, err := os.ReadFile(project)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		var config struct {
			Options map[string]json.RawMessage `json:"options"`
		}
		if err := json.Unmarshal(data, &config); err != nil {
			t.Errorf("%s: %v", project, err)
			return nil
		}
		raw, ok := config.Options["@putnami/go"]
		if !ok {
			return nil
		}
		var goOptions map[string]any
		if err := json.Unmarshal(raw, &goOptions); err != nil {
			t.Errorf("%s: options[\"@putnami/go\"]: %v", project, err)
			return nil
		}
		if _, builds := goOptions["entrypoint"]; !builds {
			return nil
		}
		checked++
		rel, _ := filepath.Rel(root, project)
		if versionVar, ok := goOptions["version-var"]; ok {
			t.Errorf("%s links its version through version-var %v; read it with runtimeinfo.ExecutableVersion instead", filepath.ToSlash(rel), versionVar)
		}
		if goOptions["buildvcs"] != false {
			t.Errorf("%s does not set buildvcs to false, so its runtime links the commit", filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no extension runtime built by the Go extension was found")
	}
}
