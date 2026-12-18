package git

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// subfolderWorkspaceRepo returns a repository whose workspace is its app/
// subfolder, and that workspace's root. On the branch feature, a commit
// changes app/libs/articles/a.ts and other/outside.txt, which lies outside the
// workspace; then the working tree stages app/libs/articles/staged.ts,
// modifies app/libs/articles/b.ts and adds the untracked
// app/libs/articles/untracked.ts and other/untracked.txt.
func subfolderWorkspaceRepo(t *testing.T) (repo, ws string) {
	t.Helper()
	repo = initGitRepo(t)
	ws = filepath.Join(repo, "app")
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("app/libs/articles/a.ts", "a\n")
	write("app/libs/articles/b.ts", "b\n")
	write("other/outside.txt", "outside\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "layout")
	runGit(t, repo, "checkout", "-b", "feature")
	write("app/libs/articles/a.ts", "a2\n")
	write("other/outside.txt", "outside2\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "change")
	write("app/libs/articles/staged.ts", "staged\n")
	runGit(t, repo, "add", "app/libs/articles/staged.ts")
	write("app/libs/articles/b.ts", "b2\n")
	write("app/libs/articles/untracked.ts", "untracked\n")
	write("other/untracked.txt", "untracked\n")
	return repo, ws
}

// A workspace in a subfolder of its repository reads every changed path
// relative to its own root, and none outside it: git prints diff paths
// relative to the repository's top level unless told otherwise.
func TestDiffPathsAreRelativeToASubfolderWorkspace(t *testing.T) {
	t.Parallel()
	_, ws := subfolderWorkspaceRepo(t)

	diff, err := DiffWorkingTree(ws, "main")
	if err != nil {
		t.Fatalf("DiffWorkingTree: %v", err)
	}
	wantFiles := []string{
		"libs/articles/a.ts", "libs/articles/b.ts", "libs/articles/staged.ts", "libs/articles/untracked.ts",
	}
	files := slices.Sorted(slices.Values(diff.Files))
	if !reflect.DeepEqual(files, wantFiles) {
		t.Errorf("DiffWorkingTree files = %q, want %q", files, wantFiles)
	}
	wantUncommitted := []string{"libs/articles/b.ts", "libs/articles/staged.ts", "libs/articles/untracked.ts"}
	if got := slices.Sorted(slices.Values(diff.Uncommitted)); !reflect.DeepEqual(got, wantUncommitted) {
		t.Errorf("DiffWorkingTree uncommitted = %q, want %q", got, wantUncommitted)
	}

	uncommitted, err := UncommittedPaths(ws)
	if err != nil {
		t.Fatalf("UncommittedPaths: %v", err)
	}
	if got := slices.Sorted(slices.Values(uncommitted)); !reflect.DeepEqual(got, wantUncommitted) {
		t.Errorf("UncommittedPaths = %q, want %q", got, wantUncommitted)
	}

	committed, err := DiffCommitFiles(ws, "main", "HEAD")
	if err != nil {
		t.Fatalf("DiffCommitFiles: %v", err)
	}
	if want := []string{"libs/articles/a.ts"}; !reflect.DeepEqual(committed, want) {
		t.Errorf("DiffCommitFiles = %q, want %q", committed, want)
	}

	counts, err := DiffLineCounts(ws, "main")
	if err != nil {
		t.Fatalf("DiffLineCounts: %v", err)
	}
	countPaths := make([]string, 0, len(counts))
	for path := range counts {
		countPaths = append(countPaths, path)
	}
	slices.Sort(countPaths)
	if !reflect.DeepEqual(countPaths, wantFiles) {
		t.Errorf("DiffLineCounts paths = %q, want %q", countPaths, wantFiles)
	}

	digests, err := TrackedDirtyDigests(ws)
	if err != nil {
		t.Fatalf("TrackedDirtyDigests: %v", err)
	}
	for _, path := range []string{"libs/articles/b.ts", "libs/articles/staged.ts"} {
		if digest, ok := digests[path]; !ok || digest == deletedTrackedDigest {
			t.Errorf("TrackedDirtyDigests[%q] = %q (listed %v), want the digest of the file", path, digest, ok)
		}
	}
	if len(digests) != 2 {
		t.Errorf("TrackedDirtyDigests = %v, want the two dirty tracked files of the workspace", digests)
	}
}
