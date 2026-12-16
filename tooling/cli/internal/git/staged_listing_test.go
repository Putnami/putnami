package git

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/sdk/extension/gittest"
)

// stagedListingOf is stagedListingAt in dir.
func stagedListingOf(t *testing.T, dir string) ([]byte, error) {
	t.Helper()
	return stagedListingAt(stagedLayout(t, dir))
}

// stagedLayout is the git directory, prefix and layout Git names in dir. A
// main worktree reached through a symbolic link, as /var is on macOS, is not
// linked: Git prints its git directory resolved and its common directory as
// dir names it.
func stagedLayout(t *testing.T, dir string) (string, string, bool) {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(runGit(t, dir, "rev-parse", "--absolute-git-dir", "--git-common-dir", "--show-prefix"), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("rev-parse printed %q", lines)
	}
	common := lines[1]
	if !filepath.IsAbs(common) {
		common = filepath.Join(dir, common)
	}
	gitDir, err := filepath.EvalSymlinks(lines[0])
	if err != nil {
		t.Fatal(err)
	}
	if common, err = filepath.EvalSymlinks(common); err != nil {
		t.Fatal(err)
	}
	return lines[0], lines[2], common != gitDir
}

// assertStagedListingIsGits checks that stagedListingAt in dir prints what
// `git ls-files --stage -z` prints there.
func assertStagedListingIsGits(t *testing.T, dir string) {
	t.Helper()
	got, err := stagedListingOf(t, dir)
	if err != nil {
		t.Fatalf("stagedListingAt in %s: %v", dir, err)
	}
	want := runGit(t, dir, "ls-files", "--stage", "-z")
	if string(got) != want {
		t.Errorf("stagedListingAt in %s:\n%q\ngit ls-files --stage -z:\n%q", dir, got, want)
	}
	gitDir, prefix, linked := stagedLayout(t, dir)
	sum := sha256.Sum256([]byte(want))
	for _, call := range []string{"first", "kept"} {
		digest, err := StagedListingDigest(gitDir, prefix, linked)
		if err != nil || digest != hex.EncodeToString(sum[:]) {
			t.Errorf("StagedListingDigest in %s, %s call: %s, %v, want the digest of Git's listing", dir, call, digest, err)
		}
	}
}

func TestStagedListingIsWhatGitListsAtTheRootAndInASubdirectory(t *testing.T) {
	dir := initGitRepo(t)
	write(t, filepath.Join(dir, "apps", "web", "main.go"), "package main\n")
	write(t, filepath.Join(dir, "apps", "web", "run.sh"), "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(dir, "apps", "web", "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "apps", "webapp.txt"), "a sibling that shares the prefix's letters\n")
	write(t, filepath.Join(dir, "libs", "a b.txt"), "a name with a space\n")
	if runtime.GOOS != "windows" {
		if err := os.Symlink("main.go", filepath.Join(dir, "apps", "web", "link")); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-q", "-m", "files")
	// An entry `git add -N` records, and a conflict's three stages.
	write(t, filepath.Join(dir, "apps", "web", "intent.txt"), "intent\n")
	runGit(t, dir, "add", "-N", "apps/web/intent.txt")
	runGit(t, dir, "checkout", "-q", "-b", "side")
	write(t, filepath.Join(dir, "apps", "web", "main.go"), "package main // side\n")
	runGit(t, dir, "commit", "-q", "-am", "side")
	runGit(t, dir, "checkout", "-q", "main")
	write(t, filepath.Join(dir, "apps", "web", "main.go"), "package main // main\n")
	runGit(t, dir, "commit", "-q", "-am", "main")
	cmd := gittest.Command(dir, "merge", "side")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("the merge did not conflict:\n%s", out)
	}
	if !strings.Contains(runGit(t, dir, "ls-files", "--stage"), " 3\tapps/web/main.go") {
		t.Fatal("the index holds no conflict")
	}
	for _, sub := range []string{"", "apps", filepath.Join("apps", "web"), "libs"} {
		assertStagedListingIsGits(t, filepath.Join(dir, sub))
	}
}

func TestStagedListingIsWhatGitListsForEachIndexFormAndFlag(t *testing.T) {
	// files is a repository with files at the root and under sub.
	files := func(t *testing.T) string {
		t.Helper()
		dir := initGitRepo(t)
		write(t, filepath.Join(dir, "sub", "a.txt"), "a\n")
		write(t, filepath.Join(dir, "sub", "b.txt"), "b\n")
		write(t, filepath.Join(dir, "top.txt"), "top\n")
		runGit(t, dir, "add", "-A")
		runGit(t, dir, "commit", "-q", "-m", "files")
		return dir
	}
	for _, tc := range []struct {
		name  string
		shape func(t *testing.T, dir string)
	}{
		{"index version 4", func(t *testing.T, dir string) { runGit(t, dir, "update-index", "--index-version", "4") }},
		{"skip-worktree without a sparse checkout", func(t *testing.T, dir string) {
			runGit(t, dir, "update-index", "--skip-worktree", "sub/a.txt")
		}},
		{"assume-unchanged", func(t *testing.T, dir string) { runGit(t, dir, "update-index", "--assume-unchanged", "sub/b.txt") }},
		{"a gitlink entry", func(t *testing.T, dir string) {
			head := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))
			runGit(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+head+",sub/module")
		}},
		{"the untracked cache", func(t *testing.T, dir string) {
			runGit(t, dir, "config", "core.untrackedCache", "true")
			runGit(t, dir, "update-index", "--untracked-cache")
			write(t, filepath.Join(dir, "sub", "new.txt"), "new\n")
			runGit(t, dir, "status", "--porcelain")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := files(t)
			tc.shape(t, dir)
			assertStagedListingIsGits(t, dir)
			assertStagedListingIsGits(t, filepath.Join(dir, "sub"))
		})
	}
	t.Run("a split index in a SHA-256 repository", func(t *testing.T) {
		dir := t.TempDir()
		runGit(t, dir, "init", "-q", "--object-format=sha256")
		write(t, filepath.Join(dir, "sub", "a.txt"), "a\n")
		runGit(t, dir, "add", "-A")
		runGit(t, dir, "update-index", "--split-index")
		write(t, filepath.Join(dir, "sub", "b.txt"), "b\n")
		runGit(t, dir, "add", "-A")
		assertStagedListingIsGits(t, dir)
		assertStagedListingIsGits(t, filepath.Join(dir, "sub"))
	})
}

func TestStagedListingReadsASplitIndexALinkedWorktreeAndASHA256Repository(t *testing.T) {
	t.Run("split index", func(t *testing.T) {
		dir := initGitRepo(t)
		runGit(t, dir, "update-index", "--split-index")
		write(t, filepath.Join(dir, "added.txt"), "added\n")
		runGit(t, dir, "add", "added.txt")
		runGit(t, dir, "rm", "-q", "--cached", "README.md")
		assertStagedListingIsGits(t, dir)
	})
	t.Run("linked worktree", func(t *testing.T) {
		dir := initGitRepo(t)
		linked := filepath.Join(t.TempDir(), "linked")
		runGit(t, dir, "worktree", "add", "-q", linked)
		write(t, filepath.Join(linked, "sub", "linked.txt"), "linked\n")
		runGit(t, linked, "add", "-A")
		assertStagedListingIsGits(t, linked)
		assertStagedListingIsGits(t, filepath.Join(linked, "sub"))
	})
	t.Run("sha256", func(t *testing.T) {
		dir := t.TempDir()
		runGit(t, dir, "init", "-q", "--object-format=sha256")
		write(t, filepath.Join(dir, "file.txt"), "file\n")
		runGit(t, dir, "add", "file.txt")
		assertStagedListingIsGits(t, dir)
	})
	t.Run("no index yet", func(t *testing.T) {
		dir := t.TempDir()
		runGit(t, dir, "init", "-q")
		assertStagedListingIsGits(t, dir)
	})
}

func TestStagedListingLeavesToGitWhatItDoesNotRead(t *testing.T) {
	dir := initGitRepo(t)
	t.Run("a variable that names another index", func(t *testing.T) {
		t.Setenv("GIT_INDEX_FILE", filepath.Join(dir, ".git", "other-index"))
		if _, err := stagedListingOf(t, dir); !inProcessUnsupported(err) {
			t.Fatalf("stagedListingAt with GIT_INDEX_FILE set: %v, want unsupported", err)
		}
	})
	t.Run("a sparse index", func(t *testing.T) {
		write(t, filepath.Join(dir, "kept", "a.txt"), "a\n")
		write(t, filepath.Join(dir, "dropped", "b.txt"), "b\n")
		runGit(t, dir, "add", "-A")
		runGit(t, dir, "commit", "-q", "-m", "dirs")
		runGit(t, dir, "sparse-checkout", "set", "--cone", "--sparse-index", "kept")
		if _, err := stagedListingOf(t, dir); !inProcessUnsupported(err) {
			t.Fatalf("stagedListingAt of a sparse index: %v, want unsupported", err)
		}
	})
	t.Run("an index whose checksum does not match", func(t *testing.T) {
		dir := initGitRepo(t)
		path := filepath.Join(dir, ".git", "index")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		data[len(data)-1] ^= 0xff
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := stagedListingOf(t, dir); !inProcessUnsupported(err) {
			t.Fatalf("stagedListingAt of a corrupt index: %v, want unsupported", err)
		}
	})
}

func TestStagedListingDigestMovesWithAnEntryAndHoldsThroughARefresh(t *testing.T) {
	dir := initGitRepo(t)
	gitDir, prefix, linked := stagedLayout(t, dir)
	digest := func() string {
		t.Helper()
		d, err := StagedListingDigest(gitDir, prefix, linked)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	before := digest()
	index := filepath.Join(gitDir, "index")
	stat := func() os.FileInfo {
		t.Helper()
		info, err := os.Stat(index)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	// A status that refreshes a touched file's cached stats writes the index
	// anew without moving an entry.
	written := stat()
	later := written.ModTime().Add(2 * time.Second)
	if err := os.Chtimes(filepath.Join(dir, "README.md"), later, later); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "update-index", "--refresh")
	if os.SameFile(written, stat()) && written.ModTime().Equal(stat().ModTime()) {
		t.Fatal("the refresh did not write the index")
	}
	if after := digest(); after != before {
		t.Errorf("a refresh moved the digest")
	}
	runGit(t, dir, "update-index", "--chmod=+x", "README.md")
	if after := digest(); after == before {
		t.Errorf("an entry whose mode moved left the digest")
	}
}
