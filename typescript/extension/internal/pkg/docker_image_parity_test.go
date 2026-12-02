package pkg

import (
	"archive/tar"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// imageParityCorpus describes the image putnami-build of @putnami/application
// stages a Dockerfile for (test/build/image.test.ts): dockerSpec must assemble
// the same one. Its description gives the schema.
const imageParityCorpus = "../../../framework/application/test/fixtures/image-parity.json"

type imageParityLayer struct {
	Path  string `json:"path"`
	Mode  string `json:"mode"`
	Owner string `json:"owner,omitempty"`
}

type imageParityCase struct {
	Name        string `json:"name"`
	ProjectName string `json:"projectName"`
	Binary      string `json:"binary"`
	Port        int    `json:"port"`
	Platform    string `json:"platform"`
	HasAssets   bool   `json:"hasAssets"`
	Expect      struct {
		Layers       []imageParityLayer `json:"layers"`
		Env          []string           `json:"env"`
		Entrypoint   []string           `json:"entrypoint"`
		WorkingDir   string             `json:"workingDir"`
		ExposedPorts []string           `json:"exposedPorts"`
	} `json:"expect"`
}

func TestDockerSpecMatchesTheImageCorpus(t *testing.T) {
	data, err := os.ReadFile(imageParityCorpus)
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Base  string            `json:"base"`
		Cases []imageParityCase `json:"cases"`
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	if corpus.Base != dockerBaseImagePinned {
		t.Fatalf("the corpus base %q is not the pinned base %q", corpus.Base, dockerBaseImagePinned)
	}
	for _, c := range corpus.Cases {
		t.Run(c.Name, func(t *testing.T) {
			compileOutput := t.TempDir()
			if err := os.WriteFile(filepath.Join(compileOutput, c.Binary), []byte("binary"), 0o755); err != nil {
				t.Fatal(err)
			}
			if c.HasAssets {
				for _, rel := range []string{"public/react/main.js", "public/analytics/tracker.js"} {
					path := filepath.Join(compileOutput, ".gen", filepath.FromSlash(rel))
					if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, []byte(rel), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			stamp := filepath.Join(compileOutput, contentStampFile)
			if err := writeCacheFolderLayer(compileOutput); err != nil {
				t.Fatal(err)
			}
			spec, err := dockerSpec(corpus.Base, c.Platform, compileOutput, c.Binary, c.ProjectName, stamp, c.Port, c.HasAssets)
			if err != nil {
				t.Fatal(err)
			}
			if spec.BaseRef != corpus.Base || spec.Platform != c.Platform {
				t.Errorf("base %s for %s, want %s for %s", spec.BaseRef, spec.Platform, corpus.Base, c.Platform)
			}
			var layers []imageParityLayer
			for _, layer := range spec.Layers {
				if layer.Tarball != "" {
					layers = append(layers, prebuiltParityLayer(t, layer.Tarball))
					continue
				}
				if len(layer.Files) == 0 {
					t.Fatal("a layer holds no file")
				}
				first := layer.Files[0]
				path := first.Path
				if len(layer.Files) > 1 || strings.HasPrefix(path, "/app/.gen/public/") {
					path = "/app/.gen/public/"
					for _, file := range layer.Files {
						if !strings.HasPrefix(file.Path, path) || file.Mode != first.Mode {
							t.Errorf("asset layer file %s mode %o", file.Path, file.Mode)
						}
					}
				}
				layers = append(layers, imageParityLayer{Path: path, Mode: fmt.Sprintf("%04o", first.Mode)})
			}
			if !reflect.DeepEqual(layers, c.Expect.Layers) {
				t.Errorf("layers %v, want %v", layers, c.Expect.Layers)
			}
			if !reflect.DeepEqual(spec.Env, c.Expect.Env) {
				t.Errorf("env %v, want %v", spec.Env, c.Expect.Env)
			}
			if !reflect.DeepEqual(spec.Entrypoint, c.Expect.Entrypoint) {
				t.Errorf("entrypoint %v, want %v", spec.Entrypoint, c.Expect.Entrypoint)
			}
			if spec.WorkingDir != c.Expect.WorkingDir {
				t.Errorf("working directory %s, want %s", spec.WorkingDir, c.Expect.WorkingDir)
			}
			if !reflect.DeepEqual(spec.ExposedPorts, c.Expect.ExposedPorts) {
				t.Errorf("exposed ports %v, want %v", spec.ExposedPorts, c.Expect.ExposedPorts)
			}
			if want := "/app/" + c.ProjectName; c.Expect.Entrypoint[0] != want || strconv.Itoa(c.Port)+"/tcp" != c.Expect.ExposedPorts[0] {
				t.Errorf("the corpus case contradicts itself: entrypoint %s, port %d", c.Expect.Entrypoint[0], c.Port)
			}
		})
	}
}

// prebuiltParityLayer describes a prebuilt layer of one empty directory: its
// image path, its mode and its owner.
func prebuiltParityLayer(t *testing.T, tarball string) imageParityLayer {
	t.Helper()
	file, err := os.Open(tarball)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	reader := tar.NewReader(file)
	header, err := reader.Next()
	if err != nil {
		t.Fatal(err)
	}
	if header.Typeflag != tar.TypeDir {
		t.Fatalf("prebuilt layer entry %s is not a directory", header.Name)
	}
	if _, err := reader.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("prebuilt layer %s holds more than one entry", tarball)
	}
	return imageParityLayer{
		Path:  "/" + header.Name,
		Mode:  fmt.Sprintf("%04o", header.Mode),
		Owner: fmt.Sprintf("%d:%d", header.Uid, header.Gid),
	}
}
