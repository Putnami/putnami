//go:build unix

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

// typesProjectFiles is a project whose tsconfig relaxes what the extension's
// Bun defaults require: strict is off, so an untyped parameter is valid, and
// noEmit is on, as in a tsconfig written for a bundler.
var typesProjectFiles = map[string]string{
	"package.json": `{"name":"types-project","private":true}` + "\n",
	"tsconfig.json": `{"compilerOptions": {"strict": false, "noEmit": true, "target": "esnext",` +
		` "module": "esnext", "moduleResolution": "bundler", "types": []}}` + "\n",
	"src/index.ts": "export function identity(value) {\n  return value;\n}\n",
}

func writeTypesProject(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range typesProjectFiles {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	linkPackage(t, installedNodeModules(t), filepath.Join(root, "node_modules"), "typescript")
	return root
}

func typesJob(root, projectType string) *pctx.Context {
	return &pctx.Context{
		WorkspaceRoot: root,
		OutputPath:    filepath.Join(root, ".putnami", "out", "~build-types"),
		Project:       pctx.Project{Name: "types-project", Path: ".", Type: projectType},
		Extension:     pctx.Extension{Name: "@putnami/typescript"},
		Params:        pctx.Params{},
	}
}

// declarations returns the .d.ts files under dir.
func declarations(t *testing.T, dir string) []string {
	t.Helper()
	var found []string
	filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".d.ts") {
			found = append(found, path)
		}
		return nil
	})
	return found
}

// TestBuildTypesKeepsTheProjectTsconfigAndEmitsNoDeclarationsForAnApplication
// runs build~types with the real bun and TypeScript on a project whose
// tsconfig turns strict off and sets noEmit. The step judges the code as that
// tsconfig does, so the untyped parameter passes; a library still gets its
// declarations, and an application gets none.
func TestBuildTypesKeepsTheProjectTsconfigAndEmitsNoDeclarationsForAnApplication(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "build-output", "the-types-step-keeps-the-project-tsconfig-compiler-options")
	spectest.Proves(t, "typescript/typescript-project-toolchain", "build-output", "an-application-type-checks-without-emitting-declarations")
	requireBun(t)

	for _, tc := range []struct {
		projectType  string
		declarations bool
	}{
		{"library", true},
		{"", true},
		{"application", false},
	} {
		t.Run("type="+tc.projectType, func(t *testing.T) {
			root := writeTypesProject(t)
			ctx := typesJob(root, tc.projectType)
			status, _, err := runBuildTypes(ctx, jsonl.New(), nil)
			expectJobOK(t, "build~types", status, err)
			got := declarations(t, filepath.Join(ctx.OutputPath, "types"))
			if tc.declarations && len(got) == 0 {
				t.Errorf("a %q project emitted no declaration", tc.projectType)
			}
			if !tc.declarations && len(got) != 0 {
				t.Errorf("an application emitted declarations %v", got)
			}
		})
	}
}

// TestBuildTypesKeyReadsWhatTheStepReads pins that every file that decides
// how build~types judges a project is in its key: each tsconfig the step can
// resolve, now that its options apply as written, and the project manifests
// that give the type deciding whether declarations are emitted.
func TestBuildTypesKeyReadsWhatTheStepReads(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "build-output", "the-types-step-keeps-the-project-tsconfig-compiler-options")
	inputs := readTscManifest(t).Tasks["build-types"].Inputs
	var files []string
	for _, input := range inputs {
		if input.From == "project" {
			files = append(files, input.Files...)
		}
	}
	for _, want := range []string{"tsconfig.app.json", "tsconfig.lib.json", "tsconfig.json", "package.json", "putnami.json"} {
		if !slices.Contains(files, want) {
			t.Errorf("build-types project inputs %v lack %s", files, want)
		}
	}
}
