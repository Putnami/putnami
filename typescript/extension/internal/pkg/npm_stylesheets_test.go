package pkg

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	stdlibexec "os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	sdkexec "go.putnami.dev/sdk/extension/exec"
	"go.putnami.dev/typescript/extension/internal/git"
	"go.putnami.dev/typescript/extension/internal/project"
)

// stageStyledPackage writes a workspace whose library declares sideEffects
// and whose transpiled lib holds what the transpile step writes for entries
// that bundle CSS: each entry beside its stylesheet, importing it, and a split
// chunk.
func stageStyledPackage(t *testing.T, sideEffects string, lib map[string]string) (string, string) {
	t.Helper()
	wsDir := t.TempDir()
	projectPath := "packages/styled"
	manifest := `{"name":"@test/styled","version":"1.0.0","main":"src/index.ts","exports":{".":"./src/index.ts","./extra":"./src/extra.ts"}`
	if sideEffects != "" {
		manifest += `,"sideEffects":` + sideEffects
	}
	manifest += "}"
	files := map[string]string{
		"package.json":                `{"name":"workspace"}`,
		"putnami.workspace.json":      `{"projects":["packages/styled"]}`,
		projectPath + "/package.json": manifest,
	}
	for rel, content := range lib {
		files[filepath.Join(".putnami", "out", projectPath, "~package", "lib", rel)] = content
	}
	for rel, content := range files {
		path := filepath.Join(wsDir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return wsDir, projectPath
}

// styledLib is what the transpile step writes for two entries whose CSS is
// identical: bun emits one stylesheet, named after the first entry, and both
// entries import it.
var styledLib = map[string]string{
	"src/index.js":    "import{a}from\"../index-abc123.js\";export{a};\nimport \"./index.css\";\n",
	"src/index.css":   ".root_x{color:red}\n",
	"src/extra.js":    "import{a}from\"../index-abc123.js\";export{a};\nimport \"./index.css\";\n",
	"index-abc123.js": "export const a=\"root_x\";\n",
}

func publishedSideEffects(t *testing.T, packageDir string) json.RawMessage {
	t.Helper()
	published := project.ReadPackageJSONSafe(filepath.Join(packageDir, "package.json"))
	if published == nil {
		t.Fatal("no staged package.json")
	}
	return published.Raw["sideEffects"]
}

// TestPackageNpm_ASideEffectFreePackageKeepsItsStylesheets stages a package
// that declares sideEffects false and whose lib holds stylesheets. The staged
// package, and the archive npm packs from it, must hold the stylesheets, and
// the published sideEffects must name every stylesheet and every entry that
// imports one, so a consumer's bundler keeps the imports.
func TestPackageNpm_ASideEffectFreePackageKeepsItsStylesheets(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "npm-packages", "a-side-effect-free-package-keeps-its-stylesheet-imports")
	wsDir, projectPath := stageStyledPackage(t, "false", styledLib)
	result, err := PackageNpm(wsDir, projectPath, "@test/styled", false, &git.VersionInfo{SHA: "abc1234", Suffix: "abc1234"}, "1.0.0")
	if err != nil || result == nil {
		t.Fatalf("PackageNpm: result=%v err=%v", result, err)
	}
	for _, rel := range []string{"src/index.css"} {
		if !project.FileExists(filepath.Join(result.PackageDir, rel)) {
			t.Errorf("the staged package lacks %s", rel)
		}
	}
	var got []string
	if err := json.Unmarshal(publishedSideEffects(t, result.PackageDir), &got); err != nil {
		t.Fatalf("published sideEffects is not a list: %v", err)
	}
	if want := []string{"**/*.css", "./src/extra.js", "./src/index.js"}; !reflect.DeepEqual(got, want) {
		t.Errorf("published sideEffects = %v, want %v", got, want)
	}

	if _, err := stdlibexec.LookPath("npm"); err != nil {
		return
	}
	archiveDir := t.TempDir()
	packed, runErr := sdkexec.Run("npm", []string{"pack", ".", "--json", "--ignore-scripts", "--pack-destination", archiveDir}, sdkexec.Dir(result.PackageDir))
	if runErr != nil || packed == nil || !packed.Success {
		t.Fatalf("npm pack failed: err=%v stderr=%s", runErr, execStderrForTest(packed))
	}
	archives, _ := filepath.Glob(filepath.Join(archiveDir, "*.tgz"))
	if len(archives) != 1 {
		t.Fatalf("npm pack produced %d archives", len(archives))
	}
	file, err := os.Open(archives[0])
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	compressed, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]bool{}
	reader := tar.NewReader(compressed)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		entries[header.Name] = true
	}
	for _, rel := range []string{"package/src/index.css", "package/src/index.js", "package/src/extra.js"} {
		if !entries[rel] {
			t.Errorf("the packed archive lacks %s: %v", rel, entries)
		}
	}
}

func TestDeclareStylesheetSideEffects(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "npm-packages", "a-side-effect-free-package-keeps-its-stylesheet-imports")
	for _, tc := range []struct {
		name, declared string
		lib            map[string]string
		want           string
	}{
		{name: "no declaration keeps every import", declared: "", lib: styledLib, want: ""},
		{name: "true keeps every import", declared: "true", lib: styledLib, want: "true"},
		{name: "null keeps every import", declared: "null", lib: styledLib, want: "null"},
		{name: "false without stylesheets stays false", declared: "false", lib: map[string]string{"src/index.js": "export{};\n"}, want: "false"},
		{name: "false with stylesheets lists them", declared: "false", lib: styledLib, want: `["**/*.css","./src/extra.js","./src/index.js"]`},
		{name: "a list keeps its patterns first", declared: `["./src/polyfill.js","./src/index.js"]`, lib: styledLib, want: `["./src/polyfill.js","./src/index.js","**/*.css","./src/extra.js"]`},
		{name: "a stylesheet entry without a script", declared: "false", lib: map[string]string{"src/index.js": "export{};\n", "src/theme.css": "body{}\n"}, want: `["**/*.css"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			libDir := t.TempDir()
			for rel, content := range tc.lib {
				path := filepath.Join(libDir, rel)
				os.MkdirAll(filepath.Dir(path), 0o755)
				os.WriteFile(path, []byte(content), 0o644)
			}
			pkg := &project.PackageJSON{Raw: map[string]json.RawMessage{"name": json.RawMessage(`"x"`)}}
			if tc.declared != "" {
				pkg.Raw["sideEffects"] = json.RawMessage(tc.declared)
			}
			if err := declareStylesheetSideEffects(pkg, libDir); err != nil {
				t.Fatalf("declareStylesheetSideEffects: %v", err)
			}
			if got := string(pkg.Raw["sideEffects"]); got != tc.want {
				t.Errorf("sideEffects = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestDeclareStylesheetSideEffects_RejectsAnInvalidDeclaration(t *testing.T) {
	libDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(libDir, "index.css"), []byte("body{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pkg := &project.PackageJSON{Raw: map[string]json.RawMessage{"sideEffects": json.RawMessage(`"yes"`)}}
	if err := declareStylesheetSideEffects(pkg, libDir); err == nil {
		t.Fatal("expected an error for a sideEffects that is neither a boolean nor a list")
	}
}
