package pkg

import (
	"archive/tar"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/oci"
)

const cacheFolderRequirement = "image-cache-folder"

// cacheFolderEntries answers the tar entries of each prebuilt layer of the
// spec, and the index of the first such layer.
func cacheFolderEntries(t *testing.T, spec oci.Spec) ([]*tar.Header, int) {
	t.Helper()
	var entries []*tar.Header
	index := -1
	for i, layer := range spec.Layers {
		if layer.Tarball == "" {
			continue
		}
		if index < 0 {
			index = i
		}
		file, err := os.Open(layer.Tarball)
		if err != nil {
			t.Fatal(err)
		}
		reader := tar.NewReader(file)
		for {
			header, err := reader.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				file.Close()
				t.Fatal(err)
			}
			entries = append(entries, header)
		}
		file.Close()
	}
	return entries, index
}

// assertTheUserOwnsTheCacheFolder checks that the image gives its user the
// folder the disk cache writes under the working folder, and that the folder
// is a layer below the content stamp.
func assertTheUserOwnsTheCacheFolder(t *testing.T, spec oci.Spec) {
	t.Helper()
	entries, index := cacheFolderEntries(t, spec)
	if len(entries) != 1 {
		t.Fatalf("the image holds %d prebuilt entries, want the cache folder only", len(entries))
	}
	folder := entries[0]
	if folder.Typeflag != tar.TypeDir || folder.Name != "app/.putnami/" {
		t.Errorf("entry %q of type %c, want the directory app/.putnami/", folder.Name, folder.Typeflag)
	}
	if folder.Uid != 65532 || folder.Gid != 65532 || folder.Mode != 0o755 {
		t.Errorf("the cache folder is %d:%d mode %o, want 65532:65532 mode 755", folder.Uid, folder.Gid, folder.Mode)
	}
	if !folder.ModTime.Equal(time.Unix(0, 0)) {
		t.Errorf("the cache folder time is %v, want the fixed layer time", folder.ModTime)
	}
	last := spec.Layers[len(spec.Layers)-1]
	if index != len(spec.Layers)-2 || len(last.Files) != 1 || last.Files[0].Path != stampImagePath {
		t.Errorf("the cache folder is layer %d of %d, want the layer below the stamp", index, len(spec.Layers))
	}
}

func TestTheImageUserOwnsTheCacheFolder(t *testing.T) {
	spectest.Proves(t, toolchainFeature, cacheFolderRequirement, "the-image-user-owns-the-cache-folder")
	ws := t.TempDir()
	dir := stageCompileOutput(t, ws, "web", "package", "serve.bundled-linux-arm64")
	if err := writeCacheFolderLayer(dir); err != nil {
		t.Fatal(err)
	}
	spec, err := dockerSpec("base@sha256:"+strings.Repeat("0", 64), "linux/arm64", dir, "serve.bundled-linux-arm64", "web", filepath.Join(dir, contentStampFile), 3000, false)
	if err != nil {
		t.Fatal(err)
	}
	assertTheUserOwnsTheCacheFolder(t, spec)

	// The folder's layer is the same bytes for every image, so its blob is shared.
	other := t.TempDir()
	if err := writeCacheFolderLayer(other); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(spec.Layers[1].Tarball)
	second, _ := os.ReadFile(filepath.Join(other, cacheFolderLayerFile))
	if len(first) == 0 || string(first) != string(second) {
		t.Error("the cache folder layer differs between two images")
	}

	// A Node image runs the same disk cache, so it gets the same folder.
	root := nodeFixture(t)
	compile := filepath.Join(root, "out", "compile")
	writeNodeTree(t, compile, map[string]string{
		"src/main.js":       "import express from \"express\";\n",
		"package.json":      `{"type":"module"}`,
		"putnami-node.json": `{"entrypoint":"src/main.js"}`,
		contentStampFile:    `{}`,
	})
	if err := writeCacheFolderLayer(compile); err != nil {
		t.Fatal(err)
	}
	node, err := nodeDockerSpec(nodeBaseImages[22], "linux/amd64", filepath.Join(root, "app"), compile, filepath.Join(compile, contentStampFile), 8080, false)
	if err != nil {
		t.Fatal(err)
	}
	assertTheUserOwnsTheCacheFolder(t, node)

	// The staged layer sits in the compile output, and the image does not ship it as a bundle file.
	for _, layer := range node.Layers {
		for _, file := range layer.Files {
			if file.Path == "/app/"+cacheFolderLayerFile {
				t.Errorf("the image ships the staged cache folder layer as %s", file.Path)
			}
		}
	}
}
