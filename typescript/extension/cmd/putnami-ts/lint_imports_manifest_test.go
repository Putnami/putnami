package main

import (
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// Lint runs the import-boundary check validate runs, behind a flag that is on
// by default, so lint,test,build fails a deep or undeclared import.
func TestLintRunsTheImportBoundaries(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "import-boundaries", "lint-runs-the-import-boundaries")
	manifest := readTscManifest(t)
	lint, ok := manifest.Commands["lint"]
	if !ok {
		t.Fatal("the manifest declares no lint command")
	}
	if flag := lint.Flags["imports"]; flag.Default != true {
		t.Fatalf("lint imports flag default = %v, want true", flag.Default)
	}
	for _, step := range lint.Run {
		if step.Task == "validate-imports" {
			if step.If != "params.imports" {
				t.Fatalf("lint runs validate-imports under %q, want params.imports", step.If)
			}
			return
		}
	}
	t.Fatal("lint runs no validate-imports step")
}
