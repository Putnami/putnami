package test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/go/extension/internal/toolchain"
	pctx "go.putnami.dev/sdk/extension/context"
)

// TestListModulePackagesSortsWhatGoListOwns pins the listing's contract: the
// exact `go list` arguments, run in the module's directory with the caller's
// env, and a sorted result with blank lines dropped, so the -coverpkg built
// from it is deterministic whatever order go prints.
func TestListModulePackagesSortsWhatGoListOwns(t *testing.T) {
	var seen []string
	var seenDir string
	var seenEnv []string
	mockGoCommandRaw(t, func(_ string, args []string, dir string, env []string) ([]byte, error) {
		seen, seenDir, seenEnv = args, dir, env
		return []byte("example.com/a/y\n\nexample.com/a\nexample.com/a/x\n\n"), nil
	})
	packages, err := listModulePackages("go", "/work/a", []string{"GOWORK=/work/go.work"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"example.com/a", "example.com/a/x", "example.com/a/y"}; !slices.Equal(packages, want) {
		t.Fatalf("packages = %q, want sorted %q", packages, want)
	}
	if want := []string{"list", "-e", "-buildvcs=false", "-f", "{{if not .Error}}{{.ImportPath}}{{end}}", "./..."}; !slices.Equal(seen, want) {
		t.Fatalf("go list args = %q, want %q", seen, want)
	}
	if seenDir != "/work/a" || !slices.Equal(seenEnv, []string{"GOWORK=/work/go.work"}) {
		t.Fatalf("go list ran in %q with %q, want the module directory and the caller's env", seenDir, seenEnv)
	}
}

// TestListModulePackagesFailureCarriesWhatGoSaid pins that a listing failure
// reaches the diagnostic with go's own explanation, not a bare exit status.
func TestListModulePackagesFailureCarriesWhatGoSaid(t *testing.T) {
	mockGoCommandRaw(t, func(_ string, _ []string, _ string, _ []string) ([]byte, error) {
		return []byte("go: updates to go.mod needed; to update it:\n\tgo mod tidy\n"), errors.New("exit status 1")
	})
	packages, err := listModulePackages("go", "/work/a", nil)
	if err == nil || packages != nil {
		t.Fatalf("listModulePackages = %q, %v, want a failure", packages, err)
	}
	for _, want := range []string{"/work/a", "exit status 1", "go mod tidy"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q lacks %q", err, want)
		}
	}
}

// TestRunGoCommandListKeepsStderrOutOfTheData pins the seam against the real
// toolchain: `go list ./...` in a module without packages exits 0 with a
// warning on stderr, and that warning must never come back as a package.
// The same seam keeps `go test` transcripts whole, stderr included.
func TestRunGoCommandListKeepsStderrOutOfTheData(t *testing.T) {
	goBinary, err := toolchain.ResolveGo()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "go.mod"), "module example.com/empty\n\ngo 1.21\n")
	env := toolchain.WorkspaceBuildEnv(nil, dir, goBinary)

	packages, err := listModulePackages(goBinary, dir, env)
	if err != nil {
		t.Fatalf("listModulePackages on an empty module: %v", err)
	}
	if len(packages) != 0 {
		t.Fatalf("empty module lists %q, want nothing; a stderr warning read as a package", packages)
	}

	// `go test` on the same selection fails; its explanation is on stderr
	// and the transcript must carry it.
	output, _ := runGoCommand(goBinary, []string{"test", "./..."}, dir, env)
	if !strings.Contains(string(output), "matched no packages") {
		t.Fatalf("go test transcript = %q, want its stderr explanation kept", output)
	}
}

// mockGoCommandRaw replaces the seam without the `go list` answer
// mockGoCommand supplies, for tests of the listing itself.
func mockGoCommandRaw(t *testing.T, mock func(binary string, args []string, dir string, env []string) ([]byte, error)) {
	t.Helper()
	original := runGoCommand
	runGoCommand = mock
	t.Cleanup(func() { runGoCommand = original })
}

// TestListModulePackagesStartsNoGitForAnApplication pins, against the real
// toolchain, that listing an application module's packages starts no git
// process: without -buildvcs=false the go command stamps the main package
// with the repository's state, through git status and git log. A git on PATH
// that records each call and fails stands in for the real one.
func TestListModulePackagesStartsNoGitForAnApplication(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the recording git is a shell script")
	}
	goBinary, err := toolchain.ResolveGo()
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(repo, "app")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(dir, "go.mod"), "module example.com/app\n\ngo 1.21\n")
	mustWrite(t, filepath.Join(dir, "main.go"), "package main\n\nfunc main() {}\n")
	bin := t.TempDir()
	calls := filepath.Join(t.TempDir(), "git-calls")
	mustWrite(t, filepath.Join(bin, "git"), "#!/bin/sh\necho \"$*\" >> '"+calls+"'\nexit 1\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := toolchain.WorkspaceBuildEnv(nil, dir, goBinary)
	env = append(env, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	packages, err := listModulePackages(goBinary, dir, env)
	if err != nil {
		t.Fatalf("listModulePackages: %v", err)
	}
	if want := []string{"example.com/app"}; !slices.Equal(packages, want) {
		t.Fatalf("packages = %q, want %q", packages, want)
	}
	if data, err := os.ReadFile(calls); err == nil {
		t.Fatalf("listing an application started git: %q", data)
	}
}

// Without coverage a member lists no package: a package is charged to the
// workspace module whose path is the longest prefix of its import path, so a
// module nested under a member, member or not, stays its own.
func TestPackageOwnersWithoutCoverageFollowTheModulePaths(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.work", "go 1.26\n\nuse (\n\t./a\n\t./a/nested\n\t./b\n)\n")
	write("a/go.mod", "module example.com/a\n\ngo 1.26\n")
	write("a/nested/go.mod", "module example.com/a/nested\n\ngo 1.26\n")
	write("b/go.mod", "module example.com/b\n\ngo 1.26\n")
	member := func(id, module string) *batchProject {
		return &batchProject{ref: pctx.ProjectRef{ID: id}, modulePath: module, groupRoot: root}
	}
	owners := packageOwners([]*batchProject{member("a", "example.com/a"), member("b", "example.com/b")})
	for importPath, want := range map[string]string{
		"example.com/a":           "a",
		"example.com/a/x/y":       "a",
		"example.com/a/nested":    "",
		"example.com/a/nested/z":  "",
		"example.com/b":           "b",
		"example.com/bb":          "",
		"example.com/other/thing": "",
		"command-line-arguments":  "",
	} {
		if got := owners.of(importPath); got != want {
			t.Errorf("owner of %s = %q, want %q", importPath, got, want)
		}
	}
}

// A member under coverage owns exactly the packages it listed.
func TestPackageOwnersUnderCoverageAreTheListedPackages(t *testing.T) {
	owners := packageOwners([]*batchProject{
		{ref: pctx.ProjectRef{ID: "a"}, modulePath: "example.com/a", listed: true, packages: []string{"example.com/a", "example.com/a/x"}},
	})
	if got := owners.of("example.com/a/x"); got != "a" {
		t.Errorf("owner of a listed package = %q, want a", got)
	}
	if got := owners.of("example.com/a/unlisted"); got != "" {
		t.Errorf("owner of an unlisted package = %q, want none", got)
	}
}

// A batch member without coverage starts no go command to prepare: nothing
// names its packages, and its output is charged by its module path.
func TestABatchMemberWithoutCoverageListsNoPackage(t *testing.T) {
	t.Setenv(envDatabaseTestBindings, "")
	mockGoCommandRaw(t, func(_ string, args []string, _ string, _ []string) ([]byte, error) {
		t.Errorf("unexpected go %v", args)
		return nil, errors.New("unexpected go command")
	})
	root := t.TempDir()
	dir := filepath.Join(root, "a")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(dir, "go.mod"), "module example.com/a\n\ngo 1.25.7\n")
	ref := pctx.ProjectRef{ID: "a", Name: "a", Path: "a", FullPath: dir, OutputPath: filepath.Join(root, "out", "a")}
	ctx := &pctx.Context{WorkspaceRoot: root, Params: pctx.Params{}}
	project, diagnostic := prepareBatchProject(ctx, ref, batchOptions{useJSON: true}, "go")
	if diagnostic != nil {
		t.Fatalf("prepareBatchProject: %+v", diagnostic)
	}
	if project.listed || project.packages != nil {
		t.Fatalf("member listed=%t packages=%q, want no listing", project.listed, project.packages)
	}
	if got := packageOwners([]*batchProject{project}).of("example.com/a/x"); got != "a" {
		t.Fatalf("owner of example.com/a/x = %q, want a", got)
	}
}
