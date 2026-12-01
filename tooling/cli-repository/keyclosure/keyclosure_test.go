package keyclosure

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	wsproto "go.putnami.dev/protocol/workspace"
)

func repositoryRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root, err := RepositoryRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// A module declared with the sources of its command is a root, built from
// that command; a module declared by its go.mod alone, a dependency or a tree
// read as data, is none.
func TestARootIsADeclaredModuleWithADeclaredCommand(t *testing.T) {
	root := repositoryRoot(t)
	project := filepath.Join(root, "tooling", "cli-repository")
	roots, err := Roots(root, project, []string{"../dev/go.mod", "../dev/cmd/**", "../observe/go.mod", "../observe/detect/**"})
	if err != nil {
		t.Fatal(err)
	}
	want := []Root{
		{Dir: CLIModuleDir, Tests: true, Packages: []string{"./..."}},
		{Dir: "tooling/dev", Packages: []string{"./cmd/putnami-dev"}},
	}
	if !slices.EqualFunc(roots, want, func(a, b Root) bool {
		return a.Dir == b.Dir && a.Tests == b.Tests && slices.Equal(a.Packages, b.Packages)
	}) {
		t.Fatalf("roots = %+v, want %+v", roots, want)
	}
}

// The check fails when a closure reaches past what the key holds: without the
// protocols, the CLI's own closure names their go.mod and sources, and the
// workspace's go.work.
func TestMissingNamesWhatTheClosureReachesPastThePatterns(t *testing.T) {
	root := repositoryRoot(t)
	project := filepath.Join(root, "tooling", "cli-repository")
	patterns := []string{"git:../cli/**", "git:../cli-model/**", "git:../extension-sdk/**"}
	roots := []Root{{Dir: CLIModuleDir, Tests: true, Packages: []string{"./..."}}}
	missing, err := Missing(root, project, patterns, roots)
	if err != nil {
		t.Fatal(err)
	}
	// go/samples/library is in no closure of the CLI, but go.work uses it, so
	// its requirements take part in the build list the CLI's tests compile.
	for _, file := range []string{"go.work", "protocols/agentcontext/go.mod", "protocols/workspace/filepatterns.go", "go/samples/library/go.mod"} {
		if !slices.Contains(missing, file) {
			t.Errorf("missing does not name %s: %v", file, missing)
		}
	}
	for _, file := range missing {
		if wsproto.SelectsPath("../../"+file, []string{"../cli/**", "../cli-model/**", "../extension-sdk/**"}) {
			t.Errorf("missing names %s, which the patterns hold", file)
		}
	}

	missing, err = Missing(root, project, append(patterns, "../../go.work", "../../go.work.sum", "git:../../protocols/**", "git:../../**/go.mod", "git:../*/go.mod", "git:../../**/go.sum", "git:../*/go.sum"), roots)
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) > 0 {
		t.Fatalf("the CLI's closure reaches past the protocols, the CLI model and the SDK: %v", missing)
	}
}

// A file only a "git:" pattern selects is held only when Git lists it, tracked
// or untracked and not ignored, as the CLI's Git candidates are: the key
// collects no ignored file through such a pattern.
func TestAGitPatternHoldsOnlyAFileGitLists(t *testing.T) {
	patterns := []string{"git:../../protocols/**"}
	if !selects("../../protocols/x/a.go", patterns, true) {
		t.Fatal("a listed file is not held")
	}
	if selects("../../protocols/x/a.go", patterns, false) {
		t.Fatal("an ignored file is held by a git: pattern")
	}
	if !selects("../../protocols/x/a.go", append(patterns, "../../protocols/x/*.go"), false) {
		t.Fatal("an ignored file an ordinary pattern selects is not held")
	}
	if selects("../../protocols/x/a.go", append(patterns, "../../protocols/x/*.go", "!../../protocols/x/a.go"), false) {
		t.Fatal("an excluded file is held")
	}
}

// Git lists an untracked file it does not ignore, and no ignored one.
func TestGitListsUntrackedFilesItDoesNotIgnore(t *testing.T) {
	root := repositoryRoot(t)
	dir := filepath.Join(root, "tooling", "cli-repository", "keyclosure")
	probe := filepath.Join(dir, "zz_untracked_probe.txt")
	if err := os.WriteFile(probe, []byte("probe\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(probe) })
	listed, err := trackedSet(root)
	if err != nil {
		t.Fatal(err)
	}
	if !listed["tooling/cli-repository/keyclosure/zz_untracked_probe.txt"] {
		t.Fatal("an untracked file Git does not ignore is not listed")
	}
	if !listed["tooling/cli-repository/keyclosure/keyclosure.go"] {
		t.Fatal("a tracked file is not listed")
	}
}

// A module whose prepare script builds through an overlay is listed through
// the overlay its generator writes, as the build reads it.
func TestAPrepareScriptThatBuildsWithAnOverlayNamesItsGenerator(t *testing.T) {
	root := repositoryRoot(t)
	generator, err := prepareOverlay(root, "cloud/extension")
	if err != nil {
		t.Fatal(err)
	}
	if generator != "./internal/cmd/runtime-clients" {
		t.Fatalf("generator = %q, want ./internal/cmd/runtime-clients", generator)
	}
	if generator, err := prepareOverlay(root, "tooling/dev"); err != nil || generator != "" {
		t.Fatalf("tooling/dev: generator = %q, %v; want none", generator, err)
	}
}

// A closure that does not load fails the check: a package that does not load
// names none of its files, so a pass would prove nothing.
func TestAClosureThatDoesNotLoadFails(t *testing.T) {
	root := repositoryRoot(t)
	project := filepath.Join(root, "tooling", "cli-repository")
	roots := []Root{{Dir: "tooling/dev", Packages: []string{"./no-such-package"}, Env: []string{"GOWORK=off"}}}
	if _, err := Missing(root, project, []string{"git:../../**"}, roots); err == nil {
		t.Fatal("a closure that does not load passed")
	}
}
