package build

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/typescript/extension/internal/toolchain"
)

// writeTSXLibrary lays out a React component library the way a published
// TSX package looks: a default and a browser export, react as a dependency,
// a bunfig.toml that only configures tests, and a module that reads NODE_ENV.
func writeTSXLibrary(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"package.json": `{
			"name": "tsx-lib",
			"dependencies": {"react": "^19.0.0"},
			"exports": {".": {"browser": "./src/index.browser.tsx", "default": "./src/index.tsx"}}
		}`,
		"tsconfig.json":         `{"compilerOptions": {"jsx": "react-jsx"}}`,
		"bunfig.toml":           "[test]\npreload = [\"./test/setup.ts\"]\n",
		"src/icon.tsx":          "export const Icon = () => <svg width={16}><path d=\"M0 0\" /></svg>;\n",
		"src/mode.ts":           "export const isDevelopment = () => process.env.NODE_ENV !== 'production';\n",
		"src/index.tsx":         "export { Icon } from './icon';\nexport { isDevelopment } from './mode';\n",
		"src/index.browser.tsx": "export { Icon } from './icon';\nexport { isDevelopment } from './mode';\n",
		"test/setup.ts":         "export {};\n",
	}
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestRunTranspile_TSXLibraryEmitsProductionJSXRuntime builds a TSX library
// with the real bun under a development NODE_ENV and a bunfig.toml, the two
// conditions under which bun otherwise emits jsxDEV. Every emitted module
// must import the production automatic runtime and keep NODE_ENV a runtime
// read.
func TestRunTranspile_TSXLibraryEmitsProductionJSXRuntime(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "environment-independent-library-output", "a-tsx-library-built-under-a-development-environment-imports-the-production-jsx-runtime")
	bunBin, err := toolchain.ResolveBun()
	if err != nil {
		t.Skip("bun is not installed")
	}
	t.Setenv("NODE_ENV", "development")

	dir := writeTSXLibrary(t)
	outDir := filepath.Join(dir, "lib")
	files, errors, err := RunTranspile(bunBin, dir, outDir, TranspileParams{Target: "bun", Minify: true, Splitting: true})
	if err != nil {
		t.Fatalf("RunTranspile: %v", err)
	}
	if len(errors) != 0 {
		t.Fatalf("RunTranspile reported errors: %v", errors)
	}

	var entries []string
	for _, file := range files {
		if strings.HasSuffix(file, ".js") {
			entries = append(entries, file)
		}
	}
	if len(entries) == 0 {
		t.Fatalf("no JavaScript emitted: %v", files)
	}

	sawRuntime := false
	sawEnvRead := false
	for _, file := range entries {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		out := string(data)
		rel, _ := filepath.Rel(outDir, file)
		if strings.Contains(out, "jsx-dev-runtime") || strings.Contains(out, "jsxDEV") {
			t.Errorf("%s uses the development JSX runtime:\n%s", rel, out)
		}
		if strings.Contains(out, "react/jsx-runtime") {
			sawRuntime = true
		}
		if strings.Contains(out, "process.env.NODE_ENV") {
			sawEnvRead = true
		}
	}
	if !sawRuntime {
		t.Errorf("no emitted module imports react/jsx-runtime: %v", entries)
	}
	if !sawEnvRead {
		t.Errorf("NODE_ENV was inlined at build time; no emitted module reads process.env.NODE_ENV: %v", entries)
	}
}

func TestBuildTranspileArgs_DisablesBuilderEnvironment(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "environment-independent-library-output", "the-transpile-step-never-inlines-the-builder-environment")
	for _, target := range []string{"bun", "node", "browser"} {
		args := buildTranspileArgs("/proj", "/out", TranspileParams{Target: target}, []string{"src/index.tsx"}, nil)
		if !containsArg(args, "--env=disable") {
			t.Errorf("target %s: expected --env=disable, got %v", target, args)
		}
	}
}

// TestRunTranspile_TsconfigIsConfigurationNotAnEntry builds a library with the
// real bun. The library, a linked dependency it bundles and a nested directory
// each have their own tsconfig.json: the library and the dependency map the
// same "@/*" alias to their own src/, and the nested one sets another JSX
// import source. Each module must build under its own tsconfig, and the output
// must hold no module built from a tsconfig.
func TestRunTranspile_TsconfigIsConfigurationNotAnEntry(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "tsconfig-is-configuration-not-an-entry", "a-transpiled-library-holds-no-module-built-from-its-tsconfig")
	spectest.Proves(t, "typescript/typescript-project-toolchain", "tsconfig-is-configuration-not-an-entry", "each-transpiled-module-builds-under-its-nearest-tsconfig")
	bunBin, err := toolchain.ResolveBun()
	if err != nil {
		t.Skip("bun is not installed")
	}

	root := t.TempDir()
	dir := filepath.Join(root, "lib")
	dep := filepath.Join(root, "dep")
	files := map[string]string{
		"lib/package.json":             `{"name": "paths-lib", "dependencies": {"preact": "^10.0.0", "react": "^19.0.0"}, "devDependencies": {"dep": "workspace:*"}, "exports": {".": {"default": "./src/index.ts"}}}`,
		"lib/tsconfig.json":            `{"compilerOptions": {"jsx": "react-jsx", "baseUrl": ".", "paths": {"@/*": ["./src/*"]}}}`,
		"lib/src/util.ts":              "export const u = 'lib-util';\n",
		"lib/src/widget/tsconfig.json": `{"compilerOptions": {"jsx": "react-jsx", "jsxImportSource": "preact"}}`,
		"lib/src/widget/widget.tsx":    "export const Widget = () => <b>w</b>;\n",
		"lib/src/index.ts":             "export { u } from '@/util';\nexport { depU } from 'dep';\nexport { Widget } from './widget/widget';\n",
		"dep/package.json":             `{"name": "dep", "main": "./src/index.ts"}`,
		"dep/tsconfig.json":            `{"compilerOptions": {"baseUrl": ".", "paths": {"@/*": ["./src/*"]}}}`,
		"dep/src/util.ts":              "export const u = 'dep-util';\n",
		"dep/src/index.ts":             "export { u as depU } from '@/util';\n",
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dep, filepath.Join(dir, "node_modules", "dep")); err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(dir, "out")
	emitted, errors, err := RunTranspile(bunBin, dir, outDir, TranspileParams{Target: "bun", Splitting: true})
	if err != nil {
		t.Fatalf("RunTranspile: %v", err)
	}
	if len(errors) != 0 {
		t.Fatalf("RunTranspile reported errors: %v", errors)
	}

	var written []string
	var code strings.Builder
	if err := filepath.WalkDir(outDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		rel, _ := filepath.Rel(outDir, path)
		written = append(written, filepath.ToSlash(rel))
		if strings.HasSuffix(path, ".js") {
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			code.Write(content)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, file := range append(written, emitted...) {
		if strings.HasPrefix(filepath.Base(file), "tsconfig") {
			t.Errorf("the output holds a module built from a tsconfig: %s (all: %v)", file, written)
		}
	}
	for _, want := range []string{"lib-util", "dep-util", "preact/jsx-runtime"} {
		if !strings.Contains(code.String(), want) {
			t.Errorf("the output lacks %q: a module did not build under its own tsconfig (files: %v)\n%s", want, written, code.String())
		}
	}
}
