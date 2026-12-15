package build

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/exec"
)

// rootDirWorkspace writes an application and a library beside it, linked into
// the application's node_modules under its name as a workspace install does,
// and returns the application, the library and a route file of the library.
func rootDirWorkspace(t *testing.T, libraryManifest string) (app, library, route string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app = filepath.Join(root, "apps", "app")
	library = filepath.Join(root, "libs", "shared")
	route = filepath.Join(library, "src", "api", "items", "get.ts")
	for path, content := range map[string]string{
		filepath.Join(app, "package.json"):     `{"name":"app"}`,
		filepath.Join(app, "src", "main.ts"):   "export {};\n",
		filepath.Join(library, "package.json"): libraryManifest,
		route:                                  "export default 1;\n",
		filepath.Join(root, "loose", "get.ts"): "export default 1;\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(app, "node_modules", "@acme"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(library, filepath.Join(app, "node_modules", "@acme", "shared")); err != nil {
		t.Fatal(err)
	}
	return app, library, route
}

func ts6059(file, rootDir string) string {
	return "File '" + filepath.ToSlash(file) + "' is not under 'rootDir' '" + filepath.ToSlash(rootDir) +
		"'. 'rootDir' is expected to contain all source files."
}

// TestATS6059OnALinkedWorkspacePackageNamesTheImportOrExportThatResolves maps
// a TS6059 on a file of a linked workspace package to the hint the build
// prints with it: with an exports map, the entry that exposes the file, worded
// as the generate warning; without one, the package import to write.
func TestATS6059OnALinkedWorkspacePackageNamesTheImportOrExportThatResolves(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "build-output", "a-ts6059-on-a-linked-workspace-package-names-the-import-or-export-that-resolves")

	app, _, route := rootDirWorkspace(t, `{"name":"@acme/shared","exports":{".":"./src/index.ts"}}`)
	hint := rootDirHint(app, ts6059(route, app))
	want := `It belongs to the workspace package @acme/shared, whose exports map does not expose it, so a generated loader ` +
		`imports it by a relative path, which a tsconfig that sets rootDir refuses. Expose it, for example with ` +
		`"./api/items/*": "./src/api/items/*.ts", or remove the exports map of the package.`
	if hint != want {
		t.Errorf("hint with an exports map =\n%s\nwant\n%s", hint, want)
	}

	app, _, route = rootDirWorkspace(t, `{"name":"@acme/shared"}`)
	if got, want := rootDirHint(app, ts6059(route, app)),
		"It belongs to the workspace package @acme/shared: import it as @acme/shared/src/api/items/get instead of by a relative path."; got != want {
		t.Errorf("hint without an exports map = %q, want %q", got, want)
	}

	// A path relative to the project, as tsc may print it.
	rel, err := filepath.Rel(app, route)
	if err != nil {
		t.Fatal(err)
	}
	if got := rootDirHint(app, ts6059(rel, app)); !strings.Contains(got, "@acme/shared") {
		t.Errorf("hint of a project-relative path = %q, want one naming @acme/shared", got)
	}
}

// TestATS6059OnAFileOfNoLinkedWorkspacePackageGetsNoHint leaves the message as
// tsc wrote it when the file belongs to no package, to a package the project
// does not resolve to that folder, to an installed package, or to the project.
func TestATS6059OnAFileOfNoLinkedWorkspacePackageGetsNoHint(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "build-output", "a-ts6059-on-a-linked-workspace-package-names-the-import-or-export-that-resolves")

	app, _, route := rootDirWorkspace(t, `{"name":"@acme/shared"}`)
	loose := filepath.Join(filepath.Dir(filepath.Dir(app)), "loose", "get.ts")
	cases := map[string]string{
		"a file of no package":         ts6059(filepath.Clean(loose), app),
		"a file of the project itself": ts6059(filepath.Join(app, "src", "main.ts"), app),
		"another message":              "Type 'string' is not assignable to type 'number'.",
	}
	for name, message := range cases {
		if got := rootDirHint(app, message); got != "" {
			t.Errorf("%s: hint = %q, want none", name, got)
		}
	}

	// The name resolves to another folder.
	if err := os.Remove(filepath.Join(app, "node_modules", "@acme", "shared")); err != nil {
		t.Fatal(err)
	}
	if got := rootDirHint(app, ts6059(route, app)); got != "" {
		t.Errorf("unlinked package: hint = %q, want none", got)
	}

	// An installed package: its real folder lies under node_modules.
	installed := filepath.Join(app, "node_modules", "@acme", "shared")
	if err := os.MkdirAll(filepath.Join(installed, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installed, "package.json"), []byte(`{"name":"@acme/shared"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := rootDirHint(app, ts6059(filepath.Join(installed, "dist", "get.ts"), app)); got != "" {
		t.Errorf("installed package: hint = %q, want none", got)
	}
}

// TestRunTypesHintsATS6059OnALinkedWorkspacePackage reads the hint in the
// diagnostics RunTypes returns, which every types step prints on failure.
func TestRunTypesHintsATS6059OnALinkedWorkspacePackage(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "build-output", "a-ts6059-on-a-linked-workspace-package-names-the-import-or-export-that-resolves")

	app, _, route := rootDirWorkspace(t, `{"name":"@acme/shared","exports":{".":"./src/index.ts"}}`)
	withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		return &exec.Result{
			Success:  false,
			ExitCode: 2,
			Stdout:   ".gen/x/loader.ts(1,20): error TS6059: " + ts6059(route, app) + "\n",
		}, nil
	})
	result, err := RunTypes("bun", app, filepath.Join(app, "types"), "")
	if err != nil {
		t.Fatalf("RunTypes: %v", err)
	}
	if result.Success || len(result.Diagnostics) != 1 {
		t.Fatalf("result = %+v, want one failing diagnostic", result)
	}
	if d := result.Diagnostics[0]; d.Code != "TS6059" || !strings.Contains(d.Message, `Expose it, for example with "./api/items/*": "./src/api/items/*.ts"`) {
		t.Errorf("diagnostic = %+v, want the TS6059 with the exports hint", d)
	}
}
