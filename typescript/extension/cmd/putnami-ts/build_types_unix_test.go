//go:build unix

package main

import (
	"encoding/json"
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

// pnpmLayoutFiles is a project laid out as pnpm installs it: `maker` is
// linked at node_modules/maker from the .pnpm store, and its dependency
// `shape`, whose type maker returns, is reached only through .pnpm. The base
// tsconfig the project extends turns declarations on, with a declarationDir,
// so the exported constant, whose inferred type names shape, is not portable
// (TS2742).
var pnpmLayoutFiles = map[string]string{
	"package.json": `{"name":"types-project","private":true,"dependencies":{"maker":"1.0.0"}}` + "\n",
	"tsconfig.base.json": `{"compilerOptions": {"strict": true, "declaration": true, "declarationMap": true,` +
		` "declarationDir": "types", "target": "esnext", "module": "esnext", "moduleResolution": "bundler", "types": []}}` + "\n",
	"tsconfig.json": `{"extends": "./tsconfig.base.json", "include": ["src"]}` + "\n",
	"src/index.ts":  "import { make } from \"maker\";\n\nexport const made = make();\n",
	"node_modules/.pnpm/maker@1.0.0/node_modules/maker/package.json": `{"name":"maker","version":"1.0.0","types":"index.d.ts"}`,
	"node_modules/.pnpm/maker@1.0.0/node_modules/maker/index.d.ts":   "import type { Shape } from \"shape\";\nexport declare function make(): Shape;\n",
	"node_modules/.pnpm/maker@1.0.0/node_modules/shape/package.json": `{"name":"shape","version":"1.0.0","types":"index.d.ts"}`,
	"node_modules/.pnpm/maker@1.0.0/node_modules/shape/index.d.ts":   "export interface Shape {\n  readonly sides: number;\n}\n",
}

// TestBuildTypesReportsNoDeclarationPortabilityErrorForAnApplication runs
// build~types with the real bun and TypeScript on a pnpm layout whose exported
// inferred type names a package reached only through .pnpm: an application,
// which nothing imports, passes; a library, whose declarations others read,
// still fails with TS2742 (TS2883 on later TypeScript releases).
func TestBuildTypesReportsNoDeclarationPortabilityErrorForAnApplication(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "build-output", "an-application-check-reports-no-declaration-portability-error")
	requireBun(t)
	for _, tc := range []struct {
		projectType string
		ok          bool
	}{
		{"application", true},
		{"library", false},
	} {
		t.Run("type="+tc.projectType, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			for name, content := range pnpmLayoutFiles {
				writeProbeFile(t, filepath.Join(root, filepath.FromSlash(name)), content)
			}
			if err := os.Symlink(".pnpm/maker@1.0.0/node_modules/maker", filepath.Join(root, "node_modules", "maker")); err != nil {
				t.Fatal(err)
			}
			linkPackage(t, installedNodeModules(t), filepath.Join(root, "node_modules"), "typescript")
			var status string
			err = nil
			events := captureEvents(t, func() {
				status, _, err = runBuildTypes(typesJob(root, tc.projectType), jsonl.New(), nil)
			})
			if tc.ok {
				expectJobOK(t, "build~types", status, err)
				// test~types emits nothing either, and reports no
				// declaration error, whatever the project's type.
				ctx := typesJob(root, tc.projectType)
				ctx.CacheRoot = t.TempDir()
				status, _, err = runTestTypes(withParams(ctx, map[string]any{"type-checker": "tsc"}), jsonl.New(), nil)
				expectJobOK(t, "test~types", status, err)
				return
			}
			out, _ := json.Marshal(events)
			// TypeScript 5 reports TS2742, later releases TS2883, for the same
			// declaration that cannot be named.
			if status == "OK" || !strings.Contains(string(out), "cannot be named without a reference to") {
				t.Fatalf("a library's build~types = %q, %v; want a declaration portability failure, got:\n%s", status, err, out)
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

// TestBuildTypesSeesADeclarationFileTheTsconfigIncludesAboveTheProject runs
// build~types and test~types with the real bun and TypeScript on an
// application adopted in place: its tsconfig includes a declaration file of
// the repository, above the project, that adds a global to Window. Once the
// project declares it, both programs see it, as tsc run on that tsconfig does.
func TestBuildTypesSeesADeclarationFileTheTsconfigIncludesAboveTheProject(t *testing.T) {
	requireBun(t)
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(repo, "apps", "web")
	files := map[string]string{
		"types/window.d.ts":     "interface Window {\n  umami?: { track(event: string): void };\n}\n",
		"apps/web/package.json": `{"name":"types-project","private":true}` + "\n",
		"apps/web/tsconfig.json": `{"compilerOptions": {"strict": true, "target": "esnext", "module": "esnext",` +
			` "moduleResolution": "bundler", "lib": ["esnext", "dom"], "types": []},` +
			` "include": ["src", "../../types"]}` + "\n",
		"apps/web/src/track.ts": "export function track(event: string): void {\n  window.umami?.track(event);\n}\n",
	}
	for name, content := range files {
		writeProbeFile(t, filepath.Join(repo, filepath.FromSlash(name)), content)
	}
	linkPackage(t, installedNodeModules(t), filepath.Join(root, "node_modules"), "typescript")

	// Undeclared, the file is in no cache key: the step refuses it.
	status, _, err := runBuildTypes(typesJob(root, "application"), jsonl.New(), nil)
	if err == nil && status == "OK" {
		t.Fatalf("build~types read an undeclared declaration file above the project: %s", status)
	}

	writeProbeFile(t, filepath.Join(root, "putnami.json"),
		`{"options": {"@putnami/typescript": {"filePatterns": ["../../types/**"]}}}`+"\n")
	ctx := typesJob(root, "application")
	status, _, err = runBuildTypes(ctx, jsonl.New(), nil)
	expectJobOK(t, "build~types", status, err)

	check := typesJob(root, "application")
	check.CacheRoot = t.TempDir()
	status, _, err = runTestTypes(withParams(check, map[string]any{"type-checker": "tsc"}), jsonl.New(), nil)
	expectJobOK(t, "test~types", status, err)
}
