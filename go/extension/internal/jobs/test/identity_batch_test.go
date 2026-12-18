package test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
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
	var c IdentityManifest
	c = decodeIdentity(t, got["/c"])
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
