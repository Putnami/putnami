package emit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnreachableClass(t *testing.T) {
	cases := map[string]bool{
		"test/area.test.ts":         true,
		"test/fixtures/data.json":   true,
		"tests/helpers.ts":          true,
		"src/area.test.ts":          true,
		"src/area.spec.tsx":         true,
		"src/__tests__/area.ts":     true,
		"putnami.features.json":     true,
		"features/area.json":        true,
		"specs/area.json":           true,
		"decisions/area.json":       true,
		"README.md":                 true,
		"doc/guide.md":              true,
		"src/index.ts":              false,
		"src/button.module.css":     false,
		"src/test/helpers.ts":       false,
		"src/features/area.ts":      false,
		"package.json":              false,
		"specs.baseline.json":       false,
		".gen/test/area.test.ts":    false,
		".gen/README.md":            false,
		"src/testing.ts":            false,
		"src/area.test-helpers.ts":  false,
		"sub/putnami.features.json": false,
		"templates/page.mdx":        false,
	}
	for rel, want := range cases {
		if got := unreachableClass(rel); got != want {
			t.Errorf("unreachableClass(%q) = %v, want %v", rel, got, want)
		}
	}
}

func TestReferencesNameWhatALiteralResolvesTo(t *testing.T) {
	refs := func(from, literal string) *references {
		r := newReferences(map[string]string{"@x/lib": "lib"}, []string{"app", "lib"}, 8)
		r.add(from, []byte("x('"+literal+"')"))
		return r
	}
	cases := []struct {
		from, literal, file string
		want                bool
	}{
		{"lib/src/index.ts", "../test/helpers", "lib/test/helpers.ts", true},
		{"lib/src/index.ts", "../test/helpers.js", "lib/test/helpers.ts", true},
		{"lib/src/index.ts", "../doc/template.md", "lib/doc/template.md", true},
		{"lib/src/index.ts", "../test/fixtures", "lib/test/fixtures/a.json", true},
		{"lib/src/index.ts", "../test/fixtures/*.json", "lib/test/fixtures/a.json", true},
		{"app/test/a.test.ts", "@x/lib/test/helpers", "lib/test/helpers.ts", true},
		{"app/test/a.test.ts", "lib/specs/area.json", "lib/specs/area.json", true},
		{"app/test/a.test.ts", "/abs/lib/specs", "lib/specs/area.json", true},
		{"app/test/a.test.ts", "README.md", "lib/README.md", true},
		{"app/test/a.test.ts", "specs/*.json", "lib/specs/area.json", true},
		{"app/test/a.test.ts", "*.md", "lib/README.md", true},
		// A test reads from its working directory, and a module may append a
		// path to a computed directory.
		{"app/test/a.test.ts", "../lib/specs/a.json", "lib/specs/a.json", true},
		{"lib/src/index.ts", "/../specs", "lib/specs/a.json", true},
		{"lib/src/index.ts", "/../doc/help.md", "lib/doc/help.md", true},
		// Words, roots and computed trees name no file.
		{"lib/src/index.ts", "test", "lib/test/helpers.ts", false},
		{"lib/src/index.ts", "/test", "lib/test/helpers.ts", false},
		{"lib/src/index.ts", "features/", "lib/features/area.json", false},
		{"lib/src/index.ts", "..", "lib/README.md", false},
		{"lib/src/index.ts", "../..", "lib/README.md", false},
		{"lib/src/index.ts", "**/*.md", "lib/README.md", false},
		{"lib/src/index.ts", "*/*", "lib/test/helpers.ts", false},
		{"app/test/a.test.ts", "../../lib", "lib/README.md", false},
		{"app/test/a.test.ts", "/x/lib", "lib/README.md", false},
		{"lib/src/index.ts", "../test/other", "lib/test/helpers.ts", false},
		{"lib/src/index.ts", "/health", "lib/doc/health.md", false},
	}
	for _, c := range cases {
		if got := refs(c.from, c.literal).names(c.file); got != c.want {
			t.Errorf("%s naming %q: names(%s) = %v, want %v", c.from, c.literal, c.file, got, c.want)
		}
	}
}

// A lone backquote in a comment or a regular expression does not hide the
// quoted literals after it.
func TestLiteralsSurviveALoneBackquote(t *testing.T) {
	src := "// a lone ` in a comment\nconst re = /`/;\nimport t from '../doc/t.md' with { type: 'text' };\nconst u = new URL('../specs/a.json', import.meta.url);\n"
	got := map[string]bool{}
	for _, l := range literals([]byte(src)) {
		got[l] = true
	}
	for _, want := range []string{"../doc/t.md", "../specs/a.json"} {
		if !got[want] {
			t.Errorf("literals missed %q: %v", want, got)
		}
	}
}

// A literal over maxLiteral is text, and a long path records a bounded number
// of tails.
func TestLongLiteralsAreBounded(t *testing.T) {
	long := strings.Repeat("a/", maxLiteral)
	if got := literals([]byte("x('" + long + "')")); len(got) != 0 {
		t.Fatalf("a %d-byte literal was read as a path", len(long))
	}
	r := newReferences(nil, nil, 4)
	r.addLiteral("lib/src", strings.Repeat("s/", 1000)+"lib/s/x.json")
	if len(r.tails) > 4 {
		t.Fatalf("recorded %d tails, want at most the depth, 4", len(r.tails))
	}
	if !r.names("lib/s/x.json") {
		t.Fatal("a long absolute path no longer names the file it ends with")
	}
}

func TestLiteralsSkipPartsThatSpanLines(t *testing.T) {
	got := literals([]byte("const a = `./x/${name}/y.md`; // `not\n a path`\nimport b from \"./b.md\" with { type: 'text' };"))
	want := []string{"./x/", "/y.md", "./b.md", "text"}
	if len(got) != len(want) {
		t.Fatalf("literals = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("literals = %q, want %q", got, want)
		}
	}
}

// A dependency's file that no test reaches leaves the manifest: editing it
// leaves the dependent's key as it was. The project's own files all stay.
func TestAnUnreachableDependencyFileLeavesTheManifest(t *testing.T) {
	bun := requireBun(t)
	edits := map[string]string{
		"a test file":       "lib/test/area.test.ts",
		"a colocated test":  "lib/src/area.spec.ts",
		"a __tests__ file":  "lib/src/__tests__/area.ts",
		"a test fixture":    "lib/test/fixtures/data.json",
		"the features file": "lib/putnami.features.json",
		"a feature":         "lib/features/area.json",
		"a spec":            "lib/specs/area.json",
		"a decision":        "lib/decisions/area.json",
		"the README":        "lib/README.md",
		"a doc page":        "lib/doc/guide.md",
		"a fixture package": "lib/test/fixtures/pkg/package.json",
	}
	for name, file := range edits {
		t.Run(name, func(t *testing.T) {
			ws, members := fixture(t)
			writeFile(t, filepath.Join(ws, filepath.FromSlash(file)), "// one\n")
			before := build(t, ws, members, bun)
			writeFile(t, filepath.Join(ws, filepath.FromSlash(file)), "// two\n")
			after := build(t, ws, members, bun)
			if encoded(t, after) != encoded(t, before) {
				t.Fatalf("an edit to %s moved the dependent's manifest", file)
			}
			if after.Excluded == 0 {
				t.Fatal("the manifest reports no excluded file")
			}
		})
	}
}

// A file the closure names keeps its entry, and so does every file of the
// project itself.
func TestAReferencedOrOwnFileStaysInTheManifest(t *testing.T) {
	bun := requireBun(t)
	cases := map[string]struct {
		setup func(ws string)
		edit  string
	}{
		"the project's own test": {edit: "app/test/area.test.ts"},
		"the project's own README": {
			setup: func(ws string) { writeFile(t, filepath.Join(ws, "app", "README.md"), "app\n") },
			edit:  "app/README.md",
		},
		"a text import": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "lib", "src", "help.ts"), "import help from '../doc/help.md' with { type: 'text' };\nexport { help };\n")
			},
			edit: "lib/doc/help.md",
		},
		"a URL read": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "lib", "src", "spec.ts"), "export const spec = Bun.file(new URL('../specs/area.json', import.meta.url));\n")
			},
			edit: "lib/specs/area.json",
		},
		"a test helper the code imports, and the fixture it reads": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "lib", "src", "testing.ts"), "export * from '../test/helpers';\n")
				writeFile(t, filepath.Join(ws, "lib", "test", "helpers.ts"), "export const data = await Bun.file(new URL('./fixtures/data.json', import.meta.url)).json();\n")
			},
			edit: "lib/test/fixtures/data.json",
		},
		"a subpath the package exports": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "lib", "package.json"), `{"name":"lib","main":"src/index.ts","exports":{".":"./src/index.ts","./testing":"./test/helpers.ts"}}`)
			},
			edit: "lib/test/helpers.ts",
		},
		"a tsconfig paths alias": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "app", "tsconfig.json"), `{ "compilerOptions": { "paths": { "#lt/*": ["../lib/test/*"] } } }`)
				writeFile(t, filepath.Join(ws, "app", "test", "area.test.ts"), "import { data } from '#lt/helpers';\n")
			},
			edit: "lib/test/helpers.ts",
		},
		"a tsconfig paths alias to a nested file": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "app", "tsconfig.json"), `{ "compilerOptions": { "paths": { "#lt/*": ["../lib/test/*"] } } }`)
				writeFile(t, filepath.Join(ws, "app", "test", "area.test.ts"), "import { data } from '#lt/fixtures/data';\n")
			},
			edit: "lib/test/fixtures/data.ts",
		},
		"a tsconfig paths alias to the parent directory": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "app", "tsconfig.json"), `{ "compilerOptions": { "paths": { "#pk/*": ["../*"] } } }`)
				writeFile(t, filepath.Join(ws, "app", "test", "area.test.ts"), "import { data } from '#pk/lib/test/helpers';\n")
			},
			edit: "lib/test/helpers.ts",
		},
		"a wildcard export": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "lib", "package.json"), `{"name":"lib","main":"src/index.ts","exports":{".":"./src/index.ts","./testing/*":"./test/*.ts"}}`)
			},
			edit: "lib/test/fixtures/data.ts",
		},
		"a template literal after a lone backquote": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "lib", "src", "spec.ts"), "// a lone ` here\nexport const spec = Bun.file(`${import.meta.dir}/../specs/area.json`);\n")
			},
			edit: "lib/specs/area.json",
		},
		"a workspace bunfig preload": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "bunfig.toml"), "[test]\npreload = [\"./lib/test/setup.ts\"]\n")
			},
			edit: "lib/test/setup.ts",
		},
		"a project bunfig preload": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "app", "bunfig.toml"), "[test]\npreload = [\"../lib/test/setup.ts\"]\n")
			},
			edit: "lib/test/setup.ts",
		},
		"a cwd-relative read": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "app", "test", "area.test.ts"), "const spec = Bun.file('../lib/specs/area.json');\n")
			},
			edit: "lib/specs/area.json",
		},
		"a path appended to a computed directory": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "lib", "src", "spec.ts"), "export const dir = import.meta.dir + '/../specs';\n")
			},
			edit: "lib/specs/area.json",
		},
		// A paths alias declared in a config the key does not read can name
		// the file: every file of the closure stays.
		"a dependency config extending one outside the closure": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "shared", "tsconfig.json"), `{ "compilerOptions": { "paths": { "h": ["../lib/test/helpers.ts"] } } }`)
				writeFile(t, filepath.Join(ws, "lib", "tsconfig.json"), `{ "extends": "../shared/tsconfig.json" }`)
			},
			edit: "lib/test/helpers.ts",
		},
		"a root config extending one that declares paths": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "configs", "paths.json"), `{ "compilerOptions": { "paths": { "#hh": ["../lib/test/helpers.ts"] } } }`)
				writeFile(t, filepath.Join(ws, "tsconfig.json"), `{ "extends": "./configs/paths.json" }`)
				writeFile(t, filepath.Join(ws, "app", "tsconfig.json"), `{ "extends": "../tsconfig.json" }`)
			},
			edit: "lib/test/helpers.ts",
		},
		"a test directory config extending one outside the closure": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "shared", "tsconfig.json"), `{ "compilerOptions": { "paths": { "h": ["../lib/test/helpers.ts"] } } }`)
				writeFile(t, filepath.Join(ws, "lib", "test", "tsconfig.json"), `{ "extends": "../../shared/tsconfig.json" }`)
				// A held module of lib/test imports through the alias.
				writeFile(t, filepath.Join(ws, "lib", "src", "use.ts"), "import '../test/setup';\n")
				writeFile(t, filepath.Join(ws, "lib", "test", "setup.ts"), "import 'h';\n")
			},
			edit: "lib/test/helpers.ts",
		},
		"paths resolved from an inherited baseUrl": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "lib", "tsconfig.base.json"), `{ "compilerOptions": { "baseUrl": "./test" } }`)
				writeFile(t, filepath.Join(ws, "lib", "tsconfig.json"), `{ "extends": "./tsconfig.base.json", "compilerOptions": { "paths": { "#hh": ["./helpers.ts"] } } }`)
			},
			edit: "lib/test/helpers.ts",
		},
		"a jsconfig in a test directory": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "lib", "test", "jsconfig.json"), `{ "compilerOptions": { "paths": { "#hh": ["./helpers.ts"] } } }`)
				writeFile(t, filepath.Join(ws, "lib", "src", "use.ts"), "import '../test/setup';\n")
				writeFile(t, filepath.Join(ws, "lib", "test", "setup.ts"), "import '#hh';\n")
			},
			edit: "lib/test/helpers.ts",
		},
		"an imports map of a package.json in a test directory": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "lib", "src", "use.ts"), "import '../test/setup';\n")
				writeFile(t, filepath.Join(ws, "lib", "test", "package.json"), `{ "imports": { "#h": "./support/h.ts" } }`)
				writeFile(t, filepath.Join(ws, "lib", "test", "setup.ts"), "import '#h';\n")
			},
			edit: "lib/test/support/h.ts",
		},
		"a dependency subpath the project imports": {
			setup: func(ws string) {
				writeFile(t, filepath.Join(ws, "app", "test", "area.test.ts"), "import { data } from 'lib/test/helpers';\n")
			},
			edit: "lib/test/helpers.ts",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			ws, members := fixture(t)
			if c.setup != nil {
				c.setup(ws)
			}
			target := filepath.Join(ws, filepath.FromSlash(c.edit))
			writeFile(t, target, "export const v = 1;\n")
			before := encoded(t, build(t, ws, members, bun))
			writeFile(t, target, "export const v = 2;\n")
			if encoded(t, build(t, ws, members, bun)) == before {
				t.Fatalf("an edit to %s left the manifest as it was", c.edit)
			}
		})
	}
}

// A dependency's code change still moves the manifest when the dependency
// also holds files the manifest leaves out.
func TestACodeChangeStillMovesANarrowedManifest(t *testing.T) {
	bun := requireBun(t)
	ws, members := fixture(t)
	writeFile(t, filepath.Join(ws, "lib", "test", "area.test.ts"), "import { area } from '../src';\n")
	before := build(t, ws, members, bun)
	if before.Excluded == 0 {
		t.Fatal("the fixture excludes nothing; the check proves nothing")
	}
	writeFile(t, filepath.Join(ws, "lib", "src", "index.ts"), "export function area(s: { w: number; h: number }): number {\n  return s.w + s.h;\n}\n")
	if encoded(t, build(t, ws, members, bun)) == encoded(t, before) {
		t.Fatal("a code change in a dependency left the manifest as it was")
	}
}

// A file the manifest leaves out names nothing: its literals keep no file.
func TestAnExcludedFileNamesNothing(t *testing.T) {
	bun := requireBun(t)
	ws, members := fixture(t)
	writeFile(t, filepath.Join(ws, "lib", "test", "area.test.ts"), "const spec = new URL('../specs/area.json', import.meta.url);\n")
	writeFile(t, filepath.Join(ws, "lib", "specs", "area.json"), "{}\n")
	before := encoded(t, build(t, ws, members, bun))
	writeFile(t, filepath.Join(ws, "lib", "specs", "area.json"), "{\"v\":2}\n")
	if encoded(t, build(t, ws, members, bun)) != before {
		t.Fatal("a spec named only by an excluded test moved the manifest")
	}
}

// The members' order does not change the manifest's bytes.
func TestTheManifestDoesNotDependOnTheMembersOrder(t *testing.T) {
	bun := requireBun(t)
	ws, members := fixture(t)
	writeFile(t, filepath.Join(ws, "lib", "src", "help.ts"), "import help from '../doc/help.md' with { type: 'text' };\n")
	writeFile(t, filepath.Join(ws, "lib", "doc", "help.md"), "help\n")
	writeFile(t, filepath.Join(ws, "lib", "README.md"), "lib\n")
	reversed := []Member{members[1], members[0]}
	if encoded(t, build(t, ws, members, bun)) != encoded(t, build(t, ws, reversed, bun)) {
		t.Fatal("reversing the members changed the manifest")
	}
}

// Without a project, every member is the project: nothing is left out.
func TestWithoutAProjectEveryFileStays(t *testing.T) {
	ws, members := fixture(t)
	writeFile(t, filepath.Join(ws, "lib", "README.md"), "lib\n")
	m, err := Build(Options{WorkspaceRoot: ws, Members: members, Runner: "vitest"})
	if err != nil {
		t.Fatal(err)
	}
	if m.Excluded != 0 {
		t.Fatalf("excluded %d files without a project", m.Excluded)
	}
	if _, err := os.Stat(filepath.Join(ws, "lib", "README.md")); err != nil {
		t.Fatal(err)
	}
}

// Two bases that extend one config form no cycle: the chain is read, and a
// closure whose configs declare no alias keeps its narrowing.
func TestADiamondExtendsKeepsTheNarrowing(t *testing.T) {
	bun := requireBun(t)
	ws, members := fixture(t)
	writeFile(t, filepath.Join(ws, "lib", "tsconfig.common.json"), `{ "compilerOptions": { "strict": true } }`)
	writeFile(t, filepath.Join(ws, "lib", "tsconfig.a.json"), `{ "extends": "./tsconfig.common.json" }`)
	writeFile(t, filepath.Join(ws, "lib", "tsconfig.b.json"), `{ "extends": "./tsconfig.common.json" }`)
	writeFile(t, filepath.Join(ws, "lib", "tsconfig.json"), `{ "extends": ["./tsconfig.a.json", "./tsconfig.b.json"] }`)
	writeFile(t, filepath.Join(ws, "lib", "test", "area.test.ts"), "// one\n")
	if m := build(t, ws, members, bun); m.Excluded == 0 {
		t.Fatal("a diamond extends turned the narrowing off")
	}
}

// Bun ignores an extends whose file does not exist, and the key reads whether
// it does: such a chain is read, and keeps the narrowing.
func TestAMissingExtendsKeepsTheNarrowing(t *testing.T) {
	bun := requireBun(t)
	ws, members := fixture(t)
	writeFile(t, filepath.Join(ws, "lib", "tsconfig.json"), `{ "extends": "./missing.json" }`)
	writeFile(t, filepath.Join(ws, "lib", "test", "area.test.ts"), "// one\n")
	if m := build(t, ws, members, bun); m.Excluded == 0 {
		t.Fatal("a missing extends turned the narrowing off")
	}
}

// Bun finds a module's package scope in the nearest package.json that exists,
// in its directory or above it. One that Git lists but the disk lacks, as
// after an uncommitted deletion, is passed: the one above stays held, and so
// does what its imports map names. A member with no package.json on the
// module's path leaves Bun to read one the key does not, and every file of
// the closure is held.
func TestThePackageScopeOfAHeldModuleStaysInTheManifest(t *testing.T) {
	bun := requireBun(t)
	scoped := func(ws string) {
		writeFile(t, filepath.Join(ws, "lib", "src", "use.ts"), "import '../test/sub/deep/setup';\n")
		writeFile(t, filepath.Join(ws, "lib", "test", "package.json"), `{ "imports": { "#h": "./support/h.ts" } }`)
		writeFile(t, filepath.Join(ws, "lib", "test", "sub", "deep", "setup.ts"), "import '#h';\n")
	}
	moves := func(t *testing.T, ws string, members []Member, list func(string) ([]string, error), edit string) bool {
		t.Helper()
		manifest := func() string {
			m, err := Build(Options{WorkspaceRoot: ws, Members: members, Project: "app", Transpile: BunTranspiler(bun), Runner: RunnerBun, ListFiles: list})
			if err != nil {
				t.Fatal(err)
			}
			return encoded(t, m)
		}
		target := filepath.Join(ws, filepath.FromSlash(edit))
		writeFile(t, target, "export const v = 1;\n")
		before := manifest()
		writeFile(t, target, "export const v = 2;\n")
		return manifest() != before
	}
	t.Run("a module two directories below its package.json", func(t *testing.T) {
		ws, members := fixture(t)
		scoped(ws)
		if !moves(t, ws, members, nil, "lib/test/support/h.ts") {
			t.Fatal("an edit to lib/test/support/h.ts left the manifest as it was")
		}
	})
	t.Run("a listed package.json the disk lacks", func(t *testing.T) {
		ws, members := fixture(t)
		scoped(ws)
		list := func(root string) ([]string, error) {
			files, err := WalkFiles(root)
			if filepath.Base(root) == "lib" {
				files = append(files, "test/sub/package.json")
			}
			return files, err
		}
		if !moves(t, ws, members, list, "lib/test/support/h.ts") {
			t.Fatal("an absent test/sub/package.json hid lib/test/package.json, and an edit to what its imports map names left the manifest as it was")
		}
	})
	t.Run("a member with no package.json", func(t *testing.T) {
		ws, members := fixture(t)
		if err := os.Remove(filepath.Join(ws, "lib", "package.json")); err != nil {
			t.Fatal(err)
		}
		if !moves(t, ws, members, nil, "lib/test/helpers.ts") {
			t.Fatal("lib has no package.json, so Bun reads one the key does not, and an edit to lib/test/helpers.ts left the manifest as it was")
		}
	})
}
