package emit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func requireBun(t *testing.T) string {
	t.Helper()
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("bun is not installed")
	}
	return bun
}

// fixture is a workspace with a library the project depends on.
func fixture(t *testing.T) (string, []Member) {
	t.Helper()
	ws := t.TempDir()
	writeFile(t, filepath.Join(ws, "tsconfig.base.json"), `{
  // the workspace options
  "compilerOptions": { "experimentalDecorators": true, },
}`)
	writeFile(t, filepath.Join(ws, "lib", "tsconfig.json"), `{ "extends": "../tsconfig.base.json" }`)
	writeFile(t, filepath.Join(ws, "lib", "package.json"), `{"name":"lib","main":"src/index.ts"}`)
	writeFile(t, filepath.Join(ws, "lib", "src", "index.ts"), `import type { Shape } from './shape';
// Reads the area.
export function area(s: Shape): number {
  return s.w * s.h;
}
`)
	writeFile(t, filepath.Join(ws, "lib", "src", "shape.ts"), "export interface Shape { w: number; h: number }\n")
	writeFile(t, filepath.Join(ws, "lib", "src", "query.sql"), "select 1;\n")
	writeFile(t, filepath.Join(ws, "lib", "src", "button.module.css"), ".button {\n  color: red;\n}\n")
	writeFile(t, filepath.Join(ws, "app", "package.json"), `{"name":"app"}`)
	// Each member holds the config its modules resolve with, as every project
	// here does: a search that leaves its member reads what the key does not.
	writeFile(t, filepath.Join(ws, "app", "tsconfig.json"), `{ "extends": "../tsconfig.base.json" }`)
	writeFile(t, filepath.Join(ws, "app", "test", "area.test.ts"), "import { area } from 'lib';\n")
	return ws, []Member{{Path: "app", Root: filepath.Join(ws, "app")}, {Path: "lib", Root: filepath.Join(ws, "lib")}}
}

func build(t *testing.T, ws string, members []Member, bun string) Manifest {
	t.Helper()
	m, err := Build(Options{WorkspaceRoot: ws, Members: members, Project: "app", Transpile: BunTranspiler(bun), Runner: RunnerBun})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func encoded(t *testing.T, m Manifest) string {
	t.Helper()
	data, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestManifestHoldsForATypeOrCommentChange(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "task-keys", "a-type-or-comment-change-keeps-the-emit-manifest")
	bun := requireBun(t)
	ws, members := fixture(t)
	before := build(t, ws, members, bun)
	if before.Mode != ModeEmit {
		t.Fatalf("mode = %s (%s), want emit", before.Mode, before.Reason)
	}
	for _, e := range before.Files {
		if e.Path == "src/index.ts" && e.Kind != KindJS {
			t.Fatalf("src/index.ts keyed as %s, want js", e.Kind)
		}
	}
	writeFile(t, filepath.Join(ws, "lib", "src", "shape.ts"), "export interface Shape { w: number; h: number; label?: string }\n")
	writeFile(t, filepath.Join(ws, "lib", "src", "index.ts"), `import type { Shape } from './shape';
// Reads the area of a shape, in square units.

export function area(s: Readonly<Shape>): number {
  return s.w * s.h;
}
`)
	if got, want := encoded(t, build(t, ws, members, bun)), encoded(t, before); got != want {
		t.Fatalf("a type-only and comment-only change moved the manifest:\n%s\nwant\n%s", got, want)
	}
}

func TestManifestMovesWithWhatRuns(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "task-keys", "what-runs-moves-the-emit-manifest")
	bun := requireBun(t)
	cases := map[string]func(ws string){
		"emitted JS": func(ws string) {
			writeFile(t, filepath.Join(ws, "lib", "src", "index.ts"), "export function area(s: { w: number; h: number }): number {\n  return s.h * s.w;\n}\n")
		},
		"a file read at run time": func(ws string) {
			writeFile(t, filepath.Join(ws, "lib", "src", "query.sql"), "select 2;\n")
		},
		"a stylesheet a module imports": func(ws string) {
			writeFile(t, filepath.Join(ws, "lib", "src", "button.module.css"), ".button {\n  color: red;\n}\n\n")
		},
		"the governing config": func(ws string) {
			writeFile(t, filepath.Join(ws, "lib", "tsconfig.json"), `{ "extends": "../tsconfig.base.json", "compilerOptions": { "jsx": "react" } }`)
		},
		"the package manifest": func(ws string) {
			writeFile(t, filepath.Join(ws, "lib", "package.json"), `{"name":"lib","main":"src/shape.ts"}`)
		},
		"a removed module": func(ws string) {
			if err := os.Remove(filepath.Join(ws, "lib", "src", "shape.ts")); err != nil {
				t.Fatal(err)
			}
		},
		"a generated file": func(ws string) {
			writeFile(t, filepath.Join(ws, "lib", ".gen", "routes.ts"), "export const routes = [];\n")
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			ws, members := fixture(t)
			before := encoded(t, build(t, ws, members, bun))
			change(ws)
			if encoded(t, build(t, ws, members, bun)) == before {
				t.Fatalf("a change to %s left the manifest as it was", name)
			}
		})
	}
}

func TestDeclarationFilesAreNotKeyed(t *testing.T) {
	bun := requireBun(t)
	ws, members := fixture(t)
	writeFile(t, filepath.Join(ws, "lib", "src", "globals.d.ts"), "declare const X: number;\n")
	before := encoded(t, build(t, ws, members, bun))
	writeFile(t, filepath.Join(ws, "lib", "src", "globals.d.ts"), "declare const X: string;\n")
	if encoded(t, build(t, ws, members, bun)) != before {
		t.Fatal("a declaration file moved the manifest")
	}
}

func TestATransformingHookKeysEveryModuleOnItsBytes(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "task-keys", "a-transforming-hook-keys-every-module-on-its-bytes")
	bun := requireBun(t)
	hooks := map[string]func(ws string){
		"a Bun plugin": func(ws string) {
			writeFile(t, filepath.Join(ws, "app", "test", "setup.ts"), "Bun.plugin({ name: 'x', setup() {} });\n")
		},
		"a plugin import": func(ws string) {
			writeFile(t, filepath.Join(ws, "lib", "src", "hook.ts"), "import { plugin } from 'bun';\nplugin({ name: 'x', setup() {} });\n")
		},
		"a project preload": func(ws string) {
			writeFile(t, filepath.Join(ws, "app", "bunfig.toml"), "[test]\npreload = [\"./test/setup.ts\"]\n")
		},
		"decorator metadata": func(ws string) {
			writeFile(t, filepath.Join(ws, "lib", "tsconfig.json"), `{ "extends": "../tsconfig.base.json", "compilerOptions": { "experimentalDecorators": true, "emitDecoratorMetadata": true } }`)
		},
		"a workspace preload": func(ws string) {
			writeFile(t, filepath.Join(ws, "bunfig.toml"), "preload = [\"./setup.ts\"]\n")
		},
		"a JavaScript plugin module": func(ws string) {
			writeFile(t, filepath.Join(ws, "lib", "src", "hook.js"), "Bun.plugin({ name: 'x', setup() {} });\n")
		},
		"an ES module plugin import": func(ws string) {
			writeFile(t, filepath.Join(ws, "lib", "src", "hook.mjs"), "import { plugin } from 'bun';\nplugin({ name: 'x', setup() {} });\n")
		},
		"a CommonJS plugin module": func(ws string) {
			writeFile(t, filepath.Join(ws, "app", "test", "hook.cjs"), "Bun.plugin({ name: 'x', setup() {} });\n")
		},
	}
	for name, hook := range hooks {
		t.Run(name, func(t *testing.T) {
			ws, members := fixture(t)
			hook(ws)
			before := build(t, ws, members, bun)
			if before.Mode != ModeBytes || before.Reason == "" {
				t.Fatalf("mode = %s (%q), want bytes with a reason", before.Mode, before.Reason)
			}
			writeFile(t, filepath.Join(ws, "lib", "src", "shape.ts"), "export interface Shape { w: number; h: number; label?: string }\n")
			if encoded(t, build(t, ws, members, bun)) == encoded(t, before) {
				t.Fatal("a type-only change kept the manifest of a closure a hook can transform")
			}
		})
	}
}

// Bun reads the bunfig.toml of the directory it starts in, the project's, and
// not a dependency's: a dependency's preload never runs in the project's
// tests, so it leaves the manifest in emit mode. A plugin such a preload would
// register is a closure module, and still keys every module on its bytes.
func TestADependencyPreloadKeepsTheEmitMode(t *testing.T) {
	bun := requireBun(t)
	ws, members := fixture(t)
	writeFile(t, filepath.Join(ws, "lib", "bunfig.toml"), "[test]\npreload = [\"./test/setup.ts\"]\n")
	writeFile(t, filepath.Join(ws, "lib", "test", "setup.ts"), "globalThis.ready = true;\n")
	before := build(t, ws, members, bun)
	if before.Mode != ModeEmit {
		t.Fatalf("mode = %s (%q), want emit: no test of app runs lib's preload", before.Mode, before.Reason)
	}
	writeFile(t, filepath.Join(ws, "lib", "src", "shape.ts"), "export interface Shape { w: number; h: number; label?: string }\n")
	if encoded(t, build(t, ws, members, bun)) != encoded(t, before) {
		t.Fatal("a type-only change in lib moved the manifest beside lib's own preload")
	}

	writeFile(t, filepath.Join(ws, "lib", "test", "setup.ts"), "Bun.plugin({ name: 'x', setup() {} });\n")
	if m := build(t, ws, members, bun); m.Mode != ModeBytes {
		t.Fatalf("mode = %s, want bytes once lib's preload registers a plugin", m.Mode)
	}
}

// TestBunRunsNoPreloadOfADependency holds the premise of
// TestADependencyPreloadKeepsTheEmitMode against the Bun on this host: a test
// run started in a project's directory runs neither the preload of a sibling
// dependency it imports nor that of a dependency whose directory holds the
// project.
func TestBunRunsNoPreloadOfADependency(t *testing.T) {
	bun := requireBun(t)
	layouts := map[string]struct{ dep, app, importPath string }{
		"a sibling dependency":             {dep: "dep", app: "app", importPath: "../../dep/index.ts"},
		"a dependency holding the project": {dep: "dep", app: "dep/app", importPath: "../../index.ts"},
	}
	for name, layout := range layouts {
		t.Run(name, func(t *testing.T) {
			ws := t.TempDir()
			dep, app := filepath.Join(ws, layout.dep), filepath.Join(ws, layout.app)
			writeFile(t, filepath.Join(dep, "bunfig.toml"), "[test]\npreload = [\"./setup.ts\"]\n")
			writeFile(t, filepath.Join(dep, "setup.ts"), "(globalThis as any).dependencyPreload = true;\n")
			writeFile(t, filepath.Join(dep, "index.ts"), "export const x = 1;\n")
			writeFile(t, filepath.Join(app, "test", "a.test.ts"), "import { expect, test } from 'bun:test';\n"+
				"import { x } from '"+layout.importPath+"';\n"+
				"test('preload', () => { expect(x).toBe(1); expect((globalThis as any).dependencyPreload).toBeUndefined(); });\n")
			cmd := exec.Command(bun, "test")
			cmd.Dir = app
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("bun test in %s ran the preload of %s, or failed: %v\n%s", layout.app, layout.dep, err, out)
			}
		})
	}
}

func TestAnUnreadableConfigChainKeysItsModulesOnTheirBytes(t *testing.T) {
	bun := requireBun(t)
	ws, members := fixture(t)
	writeFile(t, filepath.Join(ws, "lib", "tsconfig.json"), `{ "extends": "@tsconfig/bun" }`)
	m := build(t, ws, members, bun)
	for _, e := range m.Files {
		if e.Project == "lib" && e.Path == "src/index.ts" && e.Kind != KindBytes {
			t.Fatalf("src/index.ts keyed as %s under a package extends, want bytes", e.Kind)
		}
	}
}

func TestStripJSONC(t *testing.T) {
	got := string(StripJSONC([]byte(`{ "a": "x // y", /* c */ "b": [1, 2,], }`)))
	if got != `{ "a": "x // y",  "b": [1, 2] }` {
		t.Fatalf("StripJSONC = %q", got)
	}
}

func TestAConfigOutsideTheKeyKeysItsModulesOnTheirBytes(t *testing.T) {
	bun := requireBun(t)
	ws, members := fixture(t)
	writeFile(t, filepath.Join(ws, "shared", "tsconfig.json"), `{ "compilerOptions": {} }`)
	writeFile(t, filepath.Join(ws, "lib", "tsconfig.json"), `{ "extends": "../shared/tsconfig.json" }`)
	for _, e := range build(t, ws, members, bun).Files {
		if e.Project == "lib" && e.Path == "src/index.ts" && e.Kind != KindBytes {
			t.Fatalf("src/index.ts keyed as %s under a config outside the key, want bytes", e.Kind)
		}
	}
}

// A preload BUN_OPTIONS names runs before every test module and can register
// a plugin, as a bunfig.toml preload can, and a --tsconfig-override or a
// --config changes what runs beyond what the transpiler emits: the manifest
// keys every module on its bytes. A BUN_OPTIONS that holds only kept flags
// keeps the emit.
func TestABunOptionsThatCanTransformKeysEveryModuleOnItsBytes(t *testing.T) {
	bun := requireBun(t)
	manifest := func(ws string, members []Member, options string) Manifest {
		m, err := Build(Options{WorkspaceRoot: ws, Members: members, Project: "app", Transpile: BunTranspiler(bun), Runner: RunnerBun, BunOptions: options})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	ws, members := fixture(t)
	if m := manifest(ws, members, "--smol --define=process.env.X=1"); m.Mode != ModeEmit {
		t.Fatalf("BUN_OPTIONS --smol --define=process.env.X=1: mode = %s (%q), want emit", m.Mode, m.Reason)
	}
	for _, options := range []string{"--smol --preload ./test/setup.ts", "--tsconfig-override=./tsconfig.test.json", "-c ./bunfig.test.toml"} {
		t.Run(options, func(t *testing.T) {
			ws, members := fixture(t)
			before := manifest(ws, members, options)
			if before.Mode != ModeBytes || !strings.HasPrefix(before.Reason, "BUN_OPTIONS holds ") {
				t.Fatalf("mode = %s (%q), want bytes because of BUN_OPTIONS", before.Mode, before.Reason)
			}
			writeFile(t, filepath.Join(ws, "lib", "src", "shape.ts"), "export interface Shape { w: number; h: number; label?: string }\n")
			if encoded(t, manifest(ws, members, options)) == encoded(t, before) {
				t.Fatal("a type-only change kept the manifest of a closure BUN_OPTIONS can transform")
			}
		})
	}
}

// A BUN_OPTIONS argument other than a kept flag can make a test run a
// dependency file no literal names: a preload, an alias of a tsconfig
// override, or a declaration file a condition resolves to. Every file of the
// closure is then held, declaration files included. Kept flags keep the
// narrowing.
func TestABunOptionsThatCanResolveHoldsTheClosure(t *testing.T) {
	bun := requireBun(t)
	moves := func(t *testing.T, options, file string) bool {
		t.Helper()
		ws, members := fixture(t)
		manifest := func() string {
			m, err := Build(Options{WorkspaceRoot: ws, Members: members, Project: "app", Transpile: BunTranspiler(bun), Runner: RunnerBun, BunOptions: options})
			if err != nil {
				t.Fatal(err)
			}
			return encoded(t, m)
		}
		target := filepath.Join(ws, filepath.FromSlash(file))
		writeFile(t, target, "export const v = 1;\n")
		before := manifest()
		writeFile(t, target, "export const v = 2;\n")
		return manifest() != before
	}
	for _, options := range []string{"--tsconfig-override=../lib/test/tsconfig.json", "--conditions=test", "--preload=../lib/test/setup.ts"} {
		t.Run(options, func(t *testing.T) {
			for _, file := range []string{"lib/test/setup.ts", "lib/src/area.d.ts"} {
				if !moves(t, options, file) {
					t.Errorf("an edit to %s left the manifest as it was", file)
				}
			}
		})
	}
	if moves(t, "--smol --define=process.env.X=1", "lib/test/setup.ts") {
		t.Error("under kept flags alone, an edit to a dependency's test file moved the manifest")
	}
}

func TestBunOptionsReason(t *testing.T) {
	for options, bytes := range map[string]bool{
		"":                                false,
		"--smol":                          false,
		"  --smol   --silent ":            false,
		"--define=process.env.X=1 -d=Y=2": false,
		"--define process.env.X=1":        true,
		"--define":                        true,
		"--conditions=test":               true,
		"--conditions test":               true,
		`"--smol"`:                        false,
		"--smol=1":                        true,
		"--preload ./setup.ts":            true,
		"--preload=./setup.ts":            true,
		"-r ./setup.ts":                   true,
		"--require ./setup.ts":            true,
		"--import=./setup.ts":             true,
		"--config ./bunfig.test.toml":     true,
		"-c=./bunfig.test.toml":           true,
		"--tsconfig-override ./tsc.json":  true,
		"--smol --hot":                    true,
	} {
		if got := bunOptionsReason(options) != ""; got != bytes {
			t.Errorf("bunOptionsReason(%q) keys on bytes = %v, want %v", options, got, bytes)
		}
	}
}

// The transpiler reproduces Bun's transform alone: the BUN_OPTIONS of the
// tests does not reach it.
func TestTheTranspilerRunsWithoutBunOptions(t *testing.T) {
	got := withoutBunOptions([]string{"PATH=/bin", "BUN_OPTIONS=--preload ./x.ts", "BUN_OPTIONS_X=1"})
	if strings.Join(got, "\n") != "PATH=/bin\nBUN_OPTIONS_X=1" {
		t.Fatalf("withoutBunOptions = %q", got)
	}
}
