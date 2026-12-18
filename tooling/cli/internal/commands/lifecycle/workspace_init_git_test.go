package lifecycle

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/gittest"
)

// A workspace folder below the root of an existing repository keeps that
// repository: a nested .git would hide the workspace from its history.
func TestInitInsideAWorkTreeCreatesNoGit(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "init-reuses-the-enclosing-repository", "init-inside-a-work-tree-creates-no-git-and-names-the-repository")
	repo := t.TempDir()
	gittest.Run(t, repo, "init", "-b", "main")
	dir := filepath.Join(repo, "app")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	stubInitFrom(t, false, "")

	out, err := runInit(t, "--extension", "go")
	if err != nil {
		t.Fatalf("WorkspaceInit: %v\n%s", err, out)
	}
	if _, err := os.Lstat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
		t.Errorf("init created %s/.git inside the work tree of %s (lstat error: %v)", dir, repo, err)
	}
	physical, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Git repository reused ("+physical+")") {
		t.Errorf("init does not name the repository it reuses, %s:\n%s", physical, out)
	}
	if strings.Contains(out, "Git repository initialized") {
		t.Errorf("init reports a new repository inside a work tree:\n%s", out)
	}
}

// Outside any work tree, init starts the repository of the workspace.
func TestInitOutsideAWorkTreeInitializesGit(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "init-reuses-the-enclosing-repository", "init-outside-a-work-tree-initializes-git")
	dir := t.TempDir()
	t.Chdir(dir)
	stubInitFrom(t, false, "")

	out, err := runInit(t, "--extension", "go")
	if err != nil {
		t.Fatalf("WorkspaceInit: %v\n%s", err, out)
	}
	if info, err := os.Stat(filepath.Join(dir, ".git")); err != nil || !info.IsDir() {
		t.Errorf("init created no .git outside a work tree (stat error: %v):\n%s", err, out)
	}
	if !strings.Contains(out, "Git repository initialized") {
		t.Errorf("init does not report the repository it initialized:\n%s", out)
	}
}

// An adoption whose sync records no member names the starter's first
// project, as the sync itself does, not the projects it did not record.
func TestInitAdoptionWithoutMembersNamesProjectsCreate(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeMarkers(t, dir, "package.json")
	stubInitFrom(t, false, "")

	out, err := runInit(t, "--extension", "typescript")
	if err != nil {
		t.Fatalf("WorkspaceInit: %v\n%s", err, out)
	}
	if !strings.Contains(out, "putnami projects create") || strings.Contains(out, "putnami projects list") {
		t.Errorf("init names the projects of a sync that recorded none:\n%s", out)
	}
}
