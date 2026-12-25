package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

func TestCompileSummaryNamesTheExecutableAndTheDirectoryToStartItFrom(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "compile", "a-compile-names-the-executable-and-the-directory-to-start-it-from")
	root := t.TempDir()
	project := filepath.Join(root, "apps", "conduit")
	executables := []string{
		filepath.Join(root, ".putnami", "out", "apps", "conduit", "~build", "compile", "serve.bundled-linux-x64"),
		filepath.Join(root, ".putnami", "out", "apps", "conduit", "~build", "compile", "serve.bundled-linux-arm64"),
	}

	got := compileSummary(root, project, executables)
	want := "Compiled .putnami/out/apps/conduit/~build/compile/serve.bundled-linux-x64\n" +
		"Compiled .putnami/out/apps/conduit/~build/compile/serve.bundled-linux-arm64\n" +
		"Start it from apps/conduit, its project root, where it finds its public files, or set PUTNAMI_PROJECT_ROOT to that directory."
	if got != want {
		t.Fatalf("summary\n%s\nwant\n%s", got, want)
	}
	if got := compileSummary(root, root, executables[:1]); got != "Compiled .putnami/out/apps/conduit/~build/compile/serve.bundled-linux-x64\n"+
		"Start it from ., its project root, where it finds its public files, or set PUTNAMI_PROJECT_ROOT to that directory." {
		t.Fatalf("summary of a project at the workspace root = %q", got)
	}
	staged := filepath.Join(filepath.Dir(executables[0]), ".gen", "public")
	if err := os.MkdirAll(staged, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := compileSummary(root, project, executables[:1]); !strings.HasSuffix(got, "Start it from apps/conduit, its project root. "+
		"It serves the copy of its public files beside it, in .gen/public: move them together.") {
		t.Fatalf("summary of an executable with its public files = %q", got)
	}
	if got := compileSummary(root, project, nil); got != "" {
		t.Fatalf("summary of a compile that wrote nothing = %q, want none", got)
	}
}
