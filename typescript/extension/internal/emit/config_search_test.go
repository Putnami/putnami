package emit

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// kindOf returns the kind the manifest gives a member's file.
func kindOf(t *testing.T, m Manifest, project, path string) string {
	t.Helper()
	for _, e := range m.Files {
		if e.Project == project && e.Path == path {
			return e.Kind
		}
	}
	t.Fatalf("the manifest holds no %s/%s: %+v", project, path, m.Files)
	return ""
}

// The task's key reads the files of each closure member and the workspace
// root's tsconfig*.json, not the directories between them. A module whose
// search for its tsconfig leaves its member below the workspace root keys on
// its bytes, whether such a directory holds a tsconfig.json or not: adding
// one there would change what Bun emits without moving the key. A module that
// a config of its member governs, or whose member sits at the workspace root,
// keeps its emitted JavaScript.
func TestASearchThatLeavesItsMemberBelowTheRootKeysOnBytes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name: "no config between the member and the root",
			files: map[string]string{
				"tsconfig.json": `{}`,
			},
			want: KindBytes,
		},
		{
			name: "a config between the member and the root",
			files: map[string]string{
				"tsconfig.json":          `{}`,
				"packages/tsconfig.json": `{ "extends": "../tsconfig.json" }`,
			},
			want: KindBytes,
		},
		{
			name: "a config of the member",
			files: map[string]string{
				"tsconfig.json":                 `{}`,
				"packages/nested/tsconfig.json": `{ "extends": "../../tsconfig.json" }`,
			},
			want: KindJS,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			for rel, content := range tc.files {
				writeFile(t, filepath.Join(ws, filepath.FromSlash(rel)), content)
			}
			writeFile(t, filepath.Join(ws, "packages", "nested", "src", "index.ts"), "export const a: number = 1\n")
			writeFile(t, filepath.Join(ws, "app", "src", "index.ts"), "export const b: number = 2\n")
			members := []Member{
				{Path: "packages/nested", Root: filepath.Join(ws, "packages", "nested")},
				{Path: "app", Root: filepath.Join(ws, "app")},
			}
			m, err := Build(Options{WorkspaceRoot: ws, Members: members, Transpile: sameEmit, Runner: RunnerBun})
			if err != nil {
				t.Fatal(err)
			}
			if got := kindOf(t, m, "packages/nested", "src/index.ts"); got != tc.want {
				t.Errorf("packages/nested/src/index.ts keyed as %s, want %s", got, tc.want)
			}
			// app sits at the workspace root: the root's config governs it.
			if got := kindOf(t, m, "app", "src/index.ts"); got != KindJS {
				t.Errorf("app/src/index.ts keyed as %s, want %s", got, KindJS)
			}
		})
	}
}

// A case-insensitive file system opens TSConfig.json at the workspace root
// under tsconfig.json, which the key reads by exact name only: such a config
// is not one the key holds.
func TestARootConfigIsKeyedUnderItsExactName(t *testing.T) {
	ws := t.TempDir()
	writeFile(t, filepath.Join(ws, "TSConfig.json"), "{}")
	writeFile(t, filepath.Join(ws, "tsconfig.base.json"), "{}")
	r := newConfigResolver(ws, []Member{{Path: "lib", Root: filepath.Join(ws, "lib")}})
	if r.namedAsKeyed(filepath.Join(ws, "tsconfig.json")) {
		t.Error("tsconfig.json is keyed although the root spells it TSConfig.json")
	}
	if !r.namedAsKeyed(filepath.Join(ws, "tsconfig.base.json")) {
		t.Error("tsconfig.base.json is not keyed under its exact name")
	}
	if !r.namedAsKeyed(filepath.Join(ws, "lib", "TSConfig.json")) {
		t.Error("a closure member's config is keyed whatever its spelling")
	}
}

// Bun takes paths from the nearest tsconfig.json or jsconfig.json above a
// module, up to the file system's root. The search reads the members and the
// workspace root, which the key holds. When it would look anywhere else, a
// directory between a member and the root or above a root that holds neither
// config, a config created there would change what Bun resolves without
// moving the key: the alias may reach the module.
func TestAnAliasSearchReadsOnlyWhatTheKeyHolds(t *testing.T) {
	ws := t.TempDir()
	member := filepath.Join(ws, "lib")
	writeFile(t, filepath.Join(member, "src", "index.ts"), "export {};\n")
	writeFile(t, filepath.Join(ws, "tsconfig.json"), "{}")
	members := []Member{{Path: "lib", Root: member}}
	if newConfigResolver(ws, members).aliasesReach(filepath.Join(member, "src")) {
		t.Fatal("a root config with no alias reaches the member's modules")
	}
	writeFile(t, filepath.Join(ws, "tsconfig.json"), `{ "compilerOptions": { "baseUrl": "." } }`)
	if !newConfigResolver(ws, members).aliasesReach(filepath.Join(member, "src")) {
		t.Fatal("a root baseUrl does not reach the member's modules")
	}
	writeFile(t, filepath.Join(ws, "tsconfig.json"), "{}")
	nested := filepath.Join(ws, "pkgs", "lib")
	writeFile(t, filepath.Join(nested, "src", "index.ts"), "export {};\n")
	if !newConfigResolver(ws, []Member{{Path: "pkgs/lib", Root: nested}}).aliasesReach(filepath.Join(nested, "src")) {
		t.Fatal("the search for a member under pkgs/ passes pkgs/, which the key does not read, and no alias reaches its modules")
	}
	writeFile(t, filepath.Join(nested, "jsconfig.json"), "{}")
	if newConfigResolver(ws, []Member{{Path: "pkgs/lib", Root: nested}}).aliasesReach(filepath.Join(nested, "src")) {
		t.Fatal("a member's own config with no alias does not stop the search")
	}
	if err := os.Remove(filepath.Join(ws, "tsconfig.json")); err != nil {
		t.Fatal(err)
	}
	if !newConfigResolver(ws, members).aliasesReach(filepath.Join(member, "src")) {
		t.Fatal("the search goes above a root that holds no config, which the key does not read, and no alias reaches the member's modules")
	}
	writeFile(t, filepath.Join(member, "jsconfig.json"), `{ "compilerOptions": { "paths": { "x": ["./x.ts"] } } }`)
	writeFile(t, filepath.Join(ws, "tsconfig.json"), "{}")
	if !newConfigResolver(ws, members).aliasesReach(filepath.Join(member, "src")) {
		t.Fatal("the member's jsconfig.json declares paths, and does not reach its modules")
	}
}

// A dependency's test file a held module can import through a config the key
// does not read stays in the manifest: every file of the closure is held.
func TestAConfigTheKeyDoesNotReadHoldsTheClosure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		lib    string
		files  map[string]string
		narrow bool
	}{
		{
			name:   "a dependency with its own config",
			lib:    "pkgs/lib",
			files:  map[string]string{"tsconfig.json": "{}", "pkgs/lib/tsconfig.json": "{}"},
			narrow: true,
		},
		{
			name:  "a dependency whose search passes a directory below the root",
			lib:   "pkgs/lib",
			files: map[string]string{"tsconfig.json": "{}"},
		},
		{
			name:  "a dependency whose search goes above the root",
			lib:   "lib",
			files: map[string]string{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			for rel, content := range tc.files {
				writeFile(t, filepath.Join(ws, filepath.FromSlash(rel)), content)
			}
			lib := filepath.Join(ws, filepath.FromSlash(tc.lib))
			writeFile(t, filepath.Join(lib, "src", "index.ts"), "export const a = 1;\n")
			writeFile(t, filepath.Join(lib, "package.json"), `{"name":"lib","main":"src/index.ts"}`)
			writeFile(t, filepath.Join(ws, "app", "package.json"), `{"name":"app"}`)
			writeFile(t, filepath.Join(ws, "app", "tsconfig.json"), "{}")
			writeFile(t, filepath.Join(ws, "app", "test", "a.test.ts"), "import 'lib';\n")
			members := []Member{{Path: "app", Root: filepath.Join(ws, "app")}, {Path: tc.lib, Root: lib}}
			writeFile(t, filepath.Join(lib, "test", "helpers.ts"), "export const v = 1;\n")
			m, err := Build(Options{WorkspaceRoot: ws, Members: members, Project: "app", Transpile: sameEmit, Runner: RunnerBun})
			if err != nil {
				t.Fatal(err)
			}
			held := false
			for _, e := range m.Files {
				held = held || (e.Project == tc.lib && e.Path == "test/helpers.ts")
			}
			if held == tc.narrow {
				t.Fatalf("%s/test/helpers.ts held = %v, want %v", tc.lib, held, !tc.narrow)
			}
		})
	}
}

// A missing extends target reads as empty only where creating it would move
// the key: a file Git ignores, or one under node_modules, would not.
func TestAMissingExtendsTargetCountsOnlyWhereTheKeyListsIt(t *testing.T) {
	ws := t.TempDir()
	if err := exec.Command("git", "-C", ws, "init", "-q").Run(); err != nil {
		t.Skip("git is not available")
	}
	writeFile(t, filepath.Join(ws, ".gitignore"), "ignored/\n")
	member := filepath.Join(ws, "lib")
	members := []Member{{Path: "lib", Root: member}}
	writeFile(t, filepath.Join(member, "tsconfig.json"), `{ "extends": "./absent.json" }`)
	if newConfigResolver(ws, members).namesAliases(filepath.Join(member, "tsconfig.json")) {
		t.Fatal("a missing target Git would list made the chain unreadable")
	}
	for _, target := range []string{"./ignored/base.json", "./node_modules/base/tsconfig.json"} {
		writeFile(t, filepath.Join(member, "tsconfig.json"), `{ "extends": "`+target+`" }`)
		if !newConfigResolver(ws, members).namesAliases(filepath.Join(member, "tsconfig.json")) {
			t.Fatalf("a missing target at %s, which the key does not list, read as empty", target)
		}
	}
}
