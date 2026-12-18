package gitread_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"go.putnami.dev/sdk/extension/gitread"
	"go.putnami.dev/sdk/extension/gittest"
)

func TestCurrentBranch_UnbornRepo(t *testing.T) {
	t.Parallel()
	dir := initGitRepo(t)
	runGit(t, dir, "checkout", "-q", "--orphan", "unborn")

	branch, err := gitread.CurrentBranch(dir)
	if err != nil {
		t.Fatalf("CurrentBranch: %v", err)
	}
	if branch != "unborn" {
		t.Errorf("CurrentBranch = %q, want %q", branch, "unborn")
	}
}

// A detached HEAD has no branch to exclude, so a tier that excludes the branch
// itself must not treat the literal "HEAD" as one.
func TestCurrentBranchNameReportsNoBranchOnDetachedHEAD(t *testing.T) {
	t.Parallel()
	repo := initGitRepo(t)
	if got := gitread.CurrentBranchName(repo); got != "main" {
		t.Fatalf("CurrentBranchName = %q, want main", got)
	}
	runGit(t, repo, "checkout", "-q", "--detach", "HEAD")
	if got := gitread.CurrentBranchName(repo); got != "" {
		t.Fatalf("CurrentBranchName on a detached HEAD = %q, want empty", got)
	}
}

func TestRefNamesBranchStripsOnlyTheRemoteSegment(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		ref    string
		branch string
		want   bool
	}{
		{"origin/fix/3214", "fix/3214", true},
		{"origin/main", "other", false},
		{"main", "main", false},
		{"origin/main", "", false},
	} {
		if got := gitread.RefNamesBranch(test.ref, test.branch); got != test.want {
			t.Errorf("RefNamesBranch(%q, %q) = %t, want %t", test.ref, test.branch, got, test.want)
		}
	}
}

// The trunk is origin/HEAD, then origin/main, then origin/master, then a local
// main or master.
func TestTrunkRefPrefersTheRemoteDefaultBranch(t *testing.T) {
	t.Parallel()
	repo := initGitRepo(t)
	if got := gitread.TrunkRef(repo); got != "main" {
		t.Fatalf("TrunkRef(local main only) = %q, want main", got)
	}
	runGit(t, repo, "update-ref", "refs/remotes/origin/master", "HEAD")
	if got := gitread.TrunkRef(repo); got != "origin/master" {
		t.Fatalf("TrunkRef(origin/master) = %q, want origin/master", got)
	}
	runGit(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	if got := gitread.TrunkRef(repo); got != "origin/main" {
		t.Fatalf("TrunkRef(origin/main) = %q, want origin/main", got)
	}
	runGit(t, repo, "update-ref", "refs/remotes/origin/trunk", "HEAD")
	runGit(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	if got := gitread.TrunkRef(repo); got != "origin/trunk" {
		t.Fatalf("TrunkRef(origin/HEAD) = %q, want origin/trunk", got)
	}

	bare := t.TempDir()
	runGit(t, bare, "init", "-q")
	if got := gitread.TrunkRef(bare); got != "" {
		t.Fatalf("TrunkRef(no commit) = %q, want none", got)
	}
}

// An upstream that names the branch, or that already contains HEAD, is the
// branch's own counterpart; a base the branch moved past is not.
func TestUpstreamIsSelfCounterpart(t *testing.T) {
	t.Parallel()
	repo := initGitRepo(t)
	runGit(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	runGit(t, repo, "checkout", "-q", "-b", "feature")
	runGit(t, repo, "commit", "-q", "--allow-empty", "-m", "work")

	if !gitread.UpstreamIsSelfCounterpart(repo, "origin/feature", "feature") {
		t.Error("origin/feature is not the counterpart of feature")
	}
	if gitread.UpstreamIsSelfCounterpart(repo, "origin/main", "feature") {
		t.Error("origin/main, which HEAD moved past, read as the counterpart of feature")
	}
	runGit(t, repo, "update-ref", "refs/remotes/origin/published", "HEAD")
	if !gitread.UpstreamIsSelfCounterpart(repo, "origin/published", "feature") {
		t.Error("a ref that already contains HEAD is not read as the counterpart")
	}
	if got := gitread.UpstreamRef(repo); got != "" {
		t.Errorf("UpstreamRef without a tracking branch = %q, want none", got)
	}
}

// A clone that recorded no origin/HEAD, of a repository whose default branch
// is neither main nor master, asks the remote for its default branch: the
// trunk is that branch's remote-tracking ref. A clone without that ref gets
// the fetch that adds it.
func TestTrunkRefAsksTheRemoteForItsDefaultBranch(t *testing.T) {
	t.Parallel()
	upstream := initGitRepo(t)
	runGit(t, upstream, "commit", "-q", "--allow-empty", "-m", "base")
	runGit(t, upstream, "branch", "-M", "trunk")
	runGit(t, upstream, "branch", "work")

	clone := filepath.Join(t.TempDir(), "clone")
	runGit(t, upstream, "clone", "-q", "--single-branch", "--branch", "trunk", upstream, clone)
	if gittest.Command(clone, "symbolic-ref", "-q", "refs/remotes/origin/HEAD").Run() == nil {
		runGit(t, clone, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
	}
	runGit(t, clone, "checkout", "-q", "-b", "feature")
	runGit(t, clone, "branch", "-D", "trunk")
	if got := gitread.RemoteDefaultBranch(clone); got != "trunk" {
		t.Fatalf("RemoteDefaultBranch = %q, want trunk", got)
	}
	if got := gitread.TrunkRef(clone); got != "origin/trunk" {
		t.Fatalf("TrunkRef(no origin/HEAD, default trunk) = %q, want origin/trunk", got)
	}
	if got := gitread.TrunkFetchCommand(clone); got != "" {
		t.Fatalf("TrunkFetchCommand with origin/trunk = %q, want none", got)
	}
	// The branch's own remote counterpart is never its trunk.
	runGit(t, clone, "checkout", "-q", "-b", "trunk", "origin/trunk")
	if got := gitread.TrunkRef(clone); got != "" {
		t.Fatalf("TrunkRef on the default branch itself = %q, want none", got)
	}
	runGit(t, clone, "checkout", "-q", "feature")
	runGit(t, clone, "branch", "-q", "-D", "trunk")
	// A stale origin/main, as a git-flow repository keeps beside its default
	// branch, does not displace the branch the remote names.
	runGit(t, clone, "update-ref", "refs/remotes/origin/main", "HEAD")
	if got := gitread.TrunkRef(clone); got != "origin/trunk" {
		t.Fatalf("TrunkRef with origin/main beside the default trunk = %q, want origin/trunk", got)
	}
	runGit(t, clone, "update-ref", "-d", "refs/remotes/origin/main")

	work := filepath.Join(t.TempDir(), "work")
	runGit(t, upstream, "clone", "-q", "--single-branch", "--branch", "work", upstream, work)
	if got := gitread.TrunkRef(work); got != "" {
		t.Fatalf("TrunkRef(a clone of work alone) = %q, want none", got)
	}
	if got, want := gitread.TrunkFetchCommand(work), "git fetch origin trunk:refs/remotes/origin/trunk"; got != want {
		t.Fatalf("TrunkFetchCommand = %q, want %q", got, want)
	}
	runGit(t, work, "fetch", "-q", "origin", "trunk:refs/remotes/origin/trunk")
	if got := gitread.TrunkRef(work); got != "origin/trunk" {
		t.Fatalf("TrunkRef after the fetch = %q, want origin/trunk", got)
	}
}

// A remote whose transport never answers costs a command a bounded wait: git
// is killed after RemoteDefaultTimeout, and the call does not wait for a
// transport that still holds its output.
func TestRemoteDefaultBranchIsBoundedWhenTheRemoteNeverAnswers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in transport is a shell script")
	}
	repo := initGitRepo(t)
	runGit(t, repo, "remote", "add", "origin", "ssh://git@example.invalid/acme/widgets.git")
	transport := filepath.Join(t.TempDir(), "ssh")
	if err := os.WriteFile(transport, []byte("#!/bin/sh\nsleep 40\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSH_COMMAND", transport)
	start := time.Now()
	if got := gitread.RemoteDefaultBranch(repo); got != "" {
		t.Fatalf("RemoteDefaultBranch = %q, want none", got)
	}
	if elapsed, bound := time.Since(start), gitread.RemoteDefaultTimeout+5*time.Second; elapsed > bound {
		t.Fatalf("RemoteDefaultBranch took %s, want at most %s", elapsed, bound)
	}
}
