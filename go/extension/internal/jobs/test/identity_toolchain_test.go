package test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

// identityLib is the dependency of the measured project: app's test links it.
const identityLib = "package lib\n\n// Add returns a plus b.\nfunc Add(a, b int) int {\n\treturn a + b\n}\n"

// identityApp is the measured project's package, which calls lib.Add.
const identityApp = "package app\n\nimport \"example.com/lib\"\n\n// Three returns three.\nfunc Three() int { return lib.Add(1, 2) }\n"

// writeIdentityWorkspace lays out, under root, a go.work workspace of two
// modules: example.com/lib, and example.com/app, which calls lib.Add. Each
// has a test.
func writeIdentityWorkspace(t *testing.T, root string) string {
	t.Helper()
	for _, sub := range []string{"lib", "app"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(t, filepath.Join(root, "go.work"), "go 1.22\n\nuse (\n\t./app\n\t./lib\n)\n")
	mustWrite(t, filepath.Join(root, "lib", "go.mod"), "module example.com/lib\n\ngo 1.22\n")
	mustWrite(t, filepath.Join(root, "lib", "lib.go"), identityLib)
	mustWrite(t, filepath.Join(root, "lib", "lib_test.go"),
		"package lib\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"1 + 2 != 3\")\n\t}\n}\n")
	mustWrite(t, filepath.Join(root, "app", "go.mod"), "module example.com/app\n\ngo 1.22\n\nrequire example.com/lib v0.0.0\n")
	mustWrite(t, filepath.Join(root, "app", "app.go"), identityApp)
	mustWrite(t, filepath.Join(root, "app", "app_test.go"),
		"package app\n\nimport \"testing\"\n\nfunc TestThree(t *testing.T) {\n\tif Three() != 3 {\n\t\tt.Fatal(\"not three\")\n\t}\n}\n")
	return root
}

// realIdentity runs the identity job of app with the real toolchain in the
// workspace at root, with the default parameters of a test run.
func realIdentity(t *testing.T, root string) (IdentityManifest, string) {
	t.Helper()
	app, lib := filepath.Join(root, "app"), filepath.Join(root, "lib")
	ctx := &pctx.Context{
		WorkspaceRoot: root,
		OutputPath:    t.TempDir(),
		Project: pctx.Project{Name: "app", Path: "app", FullPath: app, DependencyClosure: []pctx.ProjectRef{
			{ID: "app", Name: "app", Path: "app", FullPath: app, Dependencies: []string{"lib"}},
			{ID: "lib", Name: "lib", Path: "lib", FullPath: lib},
		}},
		Params: pctx.Params{},
	}
	status, _, err := RunIdentity(ctx, jsonl.New(), nil)
	if err != nil || status != "OK" {
		t.Fatalf("RunIdentity(%s) status=%q err=%v", root, status, err)
	}
	data, err := os.ReadFile(filepath.Join(ctx.OutputPath, IdentityManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	return decodeIdentity(t, data), string(data)
}

// edit rewrites the file rel of the workspace at root with edit applied to
// original.
func edit(t *testing.T, root, rel, original string, edit func(string) string) {
	t.Helper()
	mustWrite(t, filepath.Join(root, rel), edit(original))
}

// TestIdentityFollowsTheCompiledBytesNotTheSourceText measures the test
// identity in miniature, against the real toolchain: the identity of app,
// which links lib, is the same at two checkout paths, after an end-of-line
// comment in lib and after any edit of app's own sources, which test-exec
// keys on as files. It moves with a line-shifting comment in lib (lib's line
// table moves) and with a body edit of lib.
func TestIdentityFollowsTheCompiledBytesNotTheSourceText(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "task-inputs", "an-edit-of-the-project-leaves-its-identity")
	t.Setenv(envDatabaseTestBindings, "")
	root := t.TempDir()
	first := writeIdentityWorkspace(t, filepath.Join(root, "first"))
	second := writeIdentityWorkspace(t, filepath.Join(root, "elsewhere", "second"))
	const lib = "example.com/lib"

	base, baseBytes := realIdentity(t, first)
	if base.Unresolved != "" || base.Packages[lib] == "" {
		t.Fatalf("identity = %s, want lib resolved and named", baseBytes)
	}
	if _, own := base.Packages["example.com/app"]; own || len(base.Flags) != 0 {
		t.Fatalf("identity = %s, want app's own package and coverage flags left out", baseBytes)
	}

	if _, elsewhere := realIdentity(t, second); elsewhere != baseBytes {
		t.Fatalf("the same sources at another checkout path name other binaries:\n%s\nvs\n%s", elsewhere, baseBytes)
	}

	edit(t, first, "app/app.go", identityApp, func(src string) string {
		return "// A line before the package clause.\n" + strings.Replace(src, "lib.Add(1, 2)", "lib.Add(2, 1)", 1)
	})
	if _, own := realIdentity(t, first); own != baseBytes {
		t.Fatalf("an edit of the project's own source moved its identity:\n%s\nvs\n%s", own, baseBytes)
	}

	edit(t, first, "lib/lib.go", identityLib, func(src string) string {
		return strings.Replace(src, "return a + b\n", "return a + b // the sum\n", 1)
	})
	if _, eol := realIdentity(t, first); eol != baseBytes {
		t.Fatalf("an end-of-line comment, which compiles to the same bytes, moved the identity:\n%s\nvs\n%s", eol, baseBytes)
	}

	edit(t, first, "lib/lib.go", identityLib, func(src string) string { return "// A line before the package clause.\n" + src })
	if shifted, _ := realIdentity(t, first); shifted.Packages[lib] == base.Packages[lib] {
		t.Fatalf("a line-shifting comment in lib left its content ID unchanged: %s", shifted.Packages[lib])
	}

	edit(t, first, "lib/lib.go", identityLib, func(src string) string { return strings.Replace(src, "return a + b\n", "return a + b + 1\n", 1) })
	if body, _ := realIdentity(t, first); body.Packages[lib] == base.Packages[lib] {
		t.Fatalf("a body edit in lib left the identity unchanged: %+v", body)
	}
}
