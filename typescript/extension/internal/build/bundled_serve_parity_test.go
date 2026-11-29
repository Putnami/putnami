package build

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// bundledServeParityCorpus is the corpus putnami-build of @putnami/application
// replays too (test/build/bundled-serve.test.ts): both writers must write its
// bytes. Its description gives the schema.
const bundledServeParityCorpus = "../../../framework/application/test/fixtures/bundled-serve-parity.json"

type bundledServeParityCase struct {
	Name    string                     `json:"name"`
	Files   map[string]json.RawMessage `json:"files"`
	Loaders []struct {
		Key  string `json:"key"`
		Path string `json:"path"`
	} `json:"loaders"`
	ConfigPaths []string          `json:"configPaths"`
	Expect      map[string]string `json:"expect"`
}

// parityFileContent is a corpus file's bytes: a JSON string, or an object
// whose base64 member holds bytes a JSON string cannot, such as invalid UTF-8.
func parityFileContent(raw json.RawMessage) ([]byte, error) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return []byte(text), nil
	}
	var encoded struct {
		Base64 string `json:"base64"`
	}
	if err := json.Unmarshal(raw, &encoded); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(encoded.Base64)
}

// appEntryPath mirrors GenerateBundledServe: package.json's main, else
// src/main.ts, and "" when that file does not exist.
func parityAppEntryPath(t *testing.T, project string) string {
	t.Helper()
	appEntry := "src/main.ts"
	data, err := os.ReadFile(filepath.Join(project, "package.json"))
	if err == nil {
		var pkg struct {
			Main string `json:"main"`
		}
		if json.Unmarshal(data, &pkg) == nil && pkg.Main != "" {
			appEntry = pkg.Main
		}
	}
	path := filepath.Join(project, appEntry)
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return path
}

func TestWriteBundledServeMatchesTheSharedCorpus(t *testing.T) {
	data, err := os.ReadFile(bundledServeParityCorpus)
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Cases []bundledServeParityCase `json:"cases"`
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	if len(corpus.Cases) == 0 {
		t.Fatal("the corpus holds no case")
	}
	for _, c := range corpus.Cases {
		t.Run(c.Name, func(t *testing.T) {
			project := t.TempDir()
			for rel, content := range c.Files {
				path := filepath.Join(project, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				data, err := parityFileContent(content)
				if err != nil {
					t.Fatalf("%s: %v", rel, err)
				}
				if err := os.WriteFile(path, data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			appEntry := parityAppEntryPath(t, project)
			if appEntry == "" {
				if c.Expect != nil {
					t.Fatalf("the corpus expects files, but the project has no app entrypoint")
				}
				return
			}
			loaders := make([]BundledLoader, 0, len(c.Loaders))
			for _, loader := range c.Loaders {
				loaders = append(loaders, BundledLoader{Key: loader.Key, Path: filepath.Join(project, filepath.FromSlash(loader.Path))})
			}
			if _, err := WriteBundledServe(project, appEntry, loaders, c.ConfigPaths); err != nil {
				t.Fatal(err)
			}
			if c.Expect == nil {
				t.Fatal("the Go writer wrote an entry the corpus does not expect")
			}
			for name, want := range c.Expect {
				got, err := os.ReadFile(filepath.Join(project, ".gen", "src", name))
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != want {
					t.Errorf("%s differs from the corpus\n--- got\n%s\n--- want\n%s", name, got, want)
				}
			}
		})
	}
}
