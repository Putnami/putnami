package test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strings"
	"sync"
	"testing"

	"go.putnami.dev/go/extension/internal/toolchain"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

// These tests pin the batched identity: one listing of each kind per Go
// workspace serves every member, and each member's manifest is the one its
// solo run writes.

// identityWorkspace writes a Go workspace of four modules: a imports strings,
// b imports a, c imports a and b, and d imports nothing. It returns the
// workspace root and the batch context that selects b, c and d, each with
// its own output directory.
func identityWorkspace(t *testing.T) (string, *pctx.Context) {
	t.Helper()
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "go.work"), "go 1.21\n\nuse (\n\t./a\n\t./b\n\t./c\n\t./d\n)\n")
	modules := map[string][2]string{
		"a": {"", "package a\n\nimport \"strings\"\n\nfunc A(s string) string { return strings.ToUpper(s) }\n"},
		"b": {"require example.com/a v0.0.0\n", "package b\n\nimport \"example.com/a\"\n\nfunc B() string { return a.A(\"b\") }\n"},
		"c": {"require (\n\texample.com/a v0.0.0\n\texample.com/b v0.0.0\n)\n", "package c\n\nimport (\n\t\"example.com/a\"\n\t\"example.com/b\"\n)\n\nfunc C() string { return a.A(b.B()) }\n"},
		"d": {"", "package d\n\nfunc D() {}\n"},
	}
	for name, module := range modules {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(root, name, "go.mod"), "module example.com/"+name+"\n\ngo 1.21\n\n"+module[0])
		mustWrite(t, filepath.Join(root, name, name+".go"), module[1])
	}
	dependencies := map[string][]string{"/a": nil, "/b": {"/a"}, "/c": {"/a", "/b"}, "/d": nil}
	ctx := &pctx.Context{WorkspaceRoot: root}
	for _, name := range []string{"a", "b", "c", "d"} {
		ctx.WorkspaceProjects = append(ctx.WorkspaceProjects, pctx.ProjectRef{
			ID: "/" + name, Name: name, Path: name, FullPath: filepath.Join(root, name),
			Dependencies: dependencies["/"+name],
		})
	}
	for _, name := range []string{"b", "c", "d"} {
		ctx.SelectedProjects = append(ctx.SelectedProjects, pctx.ProjectRef{
			ID: "/" + name, Name: name, Path: name, FullPath: filepath.Join(root, name),
			OutputPath: filepath.Join(t.TempDir(), name),
		})
	}
	return root, ctx
}

// countGoCommands counts the go commands the identity runs, by their first
// arguments, and fails the first one fail matches.
func countGoCommands(t *testing.T, fail func(args []string) bool) map[string]int {
	t.Helper()
	original := runGoCommand
	var mu sync.Mutex
	counts := map[string]int{}
	runGoCommand = func(binary string, args []string, dir string, env []string) ([]byte, error) {
		mu.Lock()
		name := strings.Join(args[:2], " ")
		counts[name]++
		failed := fail != nil && fail(args)
		if failed {
			fail = nil
		}
		mu.Unlock()
		if failed {
			return []byte("go: shared listing failed"), errors.New("exit status 1")
		}
		return original(binary, args, dir, env)
	}
	t.Cleanup(func() { runGoCommand = original })
	return counts
}

// soloManifests are the manifests the members of ctx write alone.
func soloManifests(t *testing.T, ctx *pctx.Context) map[string][]byte {
	t.Helper()
	goBinary, err := toolchain.ResolveGo()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, ref := range ctx.SelectedProjects {
		dir := ref.FullPath
		goMod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err != nil {
			t.Fatal(err)
		}
		dependencyDirs, known := memberDependencyDirs(ctx, ref)
		manifest, err := identityOf(goBinary, dir, testCompileEnv(dir, false, goBinary), batchOptions{}, goMod, dependencyDirs, known)
		if err != nil {
			t.Fatal(err)
		}
		if manifest.Unresolved != "" {
			t.Fatalf("%s: solo manifest is unresolved: %v", ref.ID, manifest.cause)
		}
		data, err := encodeIdentityManifest(manifest)
		if err != nil {
			t.Fatal(err)
		}
		out[ref.ID] = data
	}
	return out
}

// batchManifests runs the batched identity of ctx and returns each member's
// manifest, after checking its result.
func batchManifests(t *testing.T, ctx *pctx.Context) map[string][]byte {
	t.Helper()
	status, data, err := RunIdentity(ctx, jsonl.New(), nil)
	if err != nil || status != "OK" {
		t.Fatalf("RunIdentity = %s, %v, want OK", status, err)
	}
	results, _ := data["batchResults"].([]batchProjectResult)
	if len(results) != len(ctx.SelectedProjects) {
		t.Fatalf("batch results = %d, want %d", len(results), len(ctx.SelectedProjects))
	}
	out := map[string][]byte{}
	for i, result := range results {
		ref := ctx.SelectedProjects[i]
		if result.ProjectID != ref.ID || result.Status != "OK" {
			t.Fatalf("result %d = %s %s %v, want %s OK", i, result.ProjectID, result.Status, result.Diagnostics, ref.ID)
		}
		manifest, err := os.ReadFile(filepath.Join(ref.OutputPath, IdentityManifestFile))
		if err != nil {
			t.Fatal(err)
		}
		out[ref.ID] = manifest
	}
	return out
}

// TestABatchedIdentityWritesEachMembersSoloManifest: one go env, one module
// listing and one package listing serve three members, and each member's
// manifest is byte for byte the one its solo run writes.
func TestABatchedIdentityWritesEachMembersSoloManifest(t *testing.T) {
	_, ctx := identityWorkspace(t)
	want := soloManifests(t, ctx)
	counts := countGoCommands(t, nil)
	got := batchManifests(t, ctx)
	for id, manifest := range want {
		if !bytes.Equal(got[id], manifest) {
			t.Errorf("%s: batched manifest\n%s\nwant the solo one\n%s", id, got[id], manifest)
		}
	}
	if counts["env -json"] != 1 || counts["list -m"] != 1 || counts["list -e"] != 1 {
		t.Errorf("go commands = %v, want one go env, one go list -m and one go list -e for the batch", counts)
	}
	c := decodeIdentity(t, got["/c"])
	for _, pkg := range []string{"example.com/a", "example.com/b", "strings"} {
		if _, ok := c.Packages[pkg]; !ok {
			t.Errorf("c's manifest names no %s: %v", pkg, c.Packages)
		}
	}
	if _, ok := decodeIdentity(t, got["/b"]).Packages["example.com/b"]; ok {
		t.Error("b's manifest names its own package, which only c's pattern matches")
	}
}

// TestAFailedSharedListingRunsEachMemberAlone: when the group's package
// listing fails, each member lists alone and still writes its solo manifest.
func TestAFailedSharedListingRunsEachMemberAlone(t *testing.T) {
	_, ctx := identityWorkspace(t)
	want := soloManifests(t, ctx)
	counts := countGoCommands(t, func(args []string) bool { return args[1] == "-e" })
	got := batchManifests(t, ctx)
	for id, manifest := range want {
		if !bytes.Equal(got[id], manifest) {
			t.Errorf("%s: manifest after a failed shared listing\n%s\nwant the solo one\n%s", id, got[id], manifest)
		}
	}
	// b and c list their dependencies alone; d has none.
	if counts["list -e"] != 3 {
		t.Errorf("go list -e = %d, want the failed shared one and one per member with dependencies", counts["list -e"])
	}
}

// TestACutListingMarksWhatItsOwnPatternsMatch: a member's cut holds the
// packages its patterns match and their imports, and a package another
// member's pattern matched counts as a dependency only.
func TestACutListingMarksWhatItsOwnPatternsMatch(t *testing.T) {
	listed := []listedPackage{
		{ImportPath: "strings", Standard: true, DepOnly: true},
		{ImportPath: "example.com/a", Match: []string{"./a/..."}, Deps: []string{"strings"}},
		{ImportPath: "example.com/b", Match: []string{"./b/..."}, Deps: []string{"example.com/a", "strings"}},
		{ImportPath: "example.com/x", Match: []string{"./x/..."}},
	}
	cut := packagesOf(listed, []string{"./b/..."})
	var names []string
	for _, entry := range cut {
		names = append(names, entry.ImportPath)
		if entry.DepOnly != (entry.ImportPath != "example.com/b") {
			t.Errorf("%s DepOnly = %v", entry.ImportPath, entry.DepOnly)
		}
	}
	if !slices.Equal(names, []string{"strings", "example.com/a", "example.com/b"}) {
		t.Errorf("cut = %v, want strings, a and b in listing order", names)
	}
	if packagesOf(listed, nil) != nil {
		t.Error("a member with nothing to list cuts a listing")
	}
}

// writeProfile writes a CPU profile at path, which -pgo=auto reads as a
// main package's default.pgo.
func writeProfile(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		t.Fatal(err)
	}
	pprof.StopCPUProfile()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestABatchedIdentityHoldsAtTheWorkspaceRootAndUnderAProfile: a dependency
// at the go.work directory, and a main package with a default.pgo, leave
// each member's batched manifest the one its solo run writes. x depends on
// the root module and on cmd1, a main package with a profile, y on cmd2, a
// main package without one, and z on lib, which cmd1 and cmd2 import.
func TestABatchedIdentityHoldsAtTheWorkspaceRootAndUnderAProfile(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "go.work"), "go 1.21\n\nuse (\n\t.\n\t./lib\n\t./cmd1\n\t./cmd2\n\t./x\n\t./y\n\t./z\n)\n")
	mustWrite(t, filepath.Join(root, "go.mod"), "module example.com/root\n\ngo 1.21\n")
	mustWrite(t, filepath.Join(root, "root.go"), "package root\n\nimport \"strings\"\n\nfunc Root() string { return strings.ToLower(\"R\") }\n")
	modules := map[string][2]string{
		"lib":  {"", "package lib\n\nimport \"strings\"\n\nfunc Lib() string { return strings.Repeat(\"l\", 2) }\n"},
		"cmd1": {"require example.com/lib v0.0.0\n", "package main\n\nimport \"example.com/lib\"\n\nfunc main() { println(lib.Lib()) }\n"},
		"cmd2": {"require example.com/lib v0.0.0\n", "package main\n\nimport \"example.com/lib\"\n\nfunc main() { println(lib.Lib()) }\n"},
		"x":    {"require example.com/root v0.0.0\n", "package x\n\nimport \"example.com/root\"\n\nfunc X() string { return root.Root() }\n"},
		"y":    {"", "package y\n\nfunc Y() {}\n"},
		"z":    {"require example.com/lib v0.0.0\n", "package z\n\nimport \"example.com/lib\"\n\nfunc Z() string { return lib.Lib() }\n"},
	}
	for name, module := range modules {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(root, name, "go.mod"), "module example.com/"+name+"\n\ngo 1.21\n\n"+module[0])
		mustWrite(t, filepath.Join(root, name, name+".go"), module[1])
	}
	writeProfile(t, filepath.Join(root, "cmd1", "default.pgo"))
	dependencies := map[string][]string{"/": nil, "/lib": nil, "/cmd1": {"/lib"}, "/cmd2": {"/lib"},
		"/x": {"/", "/cmd1"}, "/y": {"/cmd2"}, "/z": {"/lib"}}
	ctx := &pctx.Context{WorkspaceRoot: root}
	for _, id := range []string{"/", "/cmd1", "/cmd2", "/lib", "/x", "/y", "/z"} {
		rel := strings.TrimPrefix(id, "/")
		ctx.WorkspaceProjects = append(ctx.WorkspaceProjects, pctx.ProjectRef{
			ID: id, Path: rel, FullPath: filepath.Join(root, rel), Dependencies: dependencies[id],
		})
	}
	for _, name := range []string{"x", "y", "z"} {
		ctx.SelectedProjects = append(ctx.SelectedProjects, pctx.ProjectRef{
			ID: "/" + name, Name: name, Path: name, FullPath: filepath.Join(root, name),
			OutputPath: filepath.Join(t.TempDir(), name),
		})
	}
	want := soloManifests(t, ctx)
	got := batchManifests(t, ctx)
	for id, manifest := range want {
		if !bytes.Equal(got[id], manifest) {
			t.Errorf("%s: batched manifest\n%s\nwant the solo one\n%s", id, got[id], manifest)
		}
	}
	if _, ok := decodeIdentity(t, got["/x"]).Packages["example.com/root"]; !ok {
		t.Errorf("x's manifest names no root package: %s", got["/x"])
	}
	for id, manifest := range got {
		for pkg := range decodeIdentity(t, manifest).Packages {
			if strings.Contains(pkg, " [") {
				t.Errorf("%s's manifest names the profiled copy %s", id, pkg)
			}
		}
	}
}

// TestAPatternTheSharedListingSpellsOtherwiseListsAlone: a member pattern
// that matches no package of the group's listing, as when the go command
// reports another spelling in Match, runs that member alone, never a cut
// without the dependency.
func TestAPatternTheSharedListingSpellsOtherwiseListsAlone(t *testing.T) {
	_, ctx := identityWorkspace(t)
	want := soloManifests(t, ctx)
	original := runGoCommand
	var mu sync.Mutex
	alone := 0
	runGoCommand = func(binary string, args []string, dir string, env []string) ([]byte, error) {
		output, err := original(binary, args, dir, env)
		if len(args) > 1 && args[0] == "list" && args[1] == "-e" {
			mu.Lock()
			defer mu.Unlock()
			if !strings.Contains(strings.Join(args, " "), "../") {
				// The shared listing, in the workspace root: respell a's
				// Match as the go command might on another platform.
				return []byte(strings.ReplaceAll(string(output), `"./a/..."`, `".\\a\\..."`)), err
			}
			alone++
		}
		return output, err
	}
	t.Cleanup(func() { runGoCommand = original })
	got := batchManifests(t, ctx)
	for id, manifest := range want {
		if !bytes.Equal(got[id], manifest) {
			t.Errorf("%s: manifest after a respelled Match\n%s\nwant the solo one\n%s", id, got[id], manifest)
		}
	}
	// b and c depend on a, so both list alone; d lists nothing.
	if alone != 2 {
		t.Errorf("members listed alone = %d, want b and c", alone)
	}
}
