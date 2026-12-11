package machineproc

// The paths Git's discovery reads in files, a .git file's gitdir line and
// core.worktree, may resolve through chained symbolic links or a .. after
// a link: retargeting any of them moves a witness of the layout, or the
// witness is Git's digest of the listing now.

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"go.putnami.dev/sdk/extension/gitread"
)

// linkGit runs git in dir, with an identity for commits.
func linkGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command(gitread.Executable(), append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// gitsListingDigest is the digest of Git's own listing of the index in root.
func gitsListingDigest(root string) string {
	listing, err := stagedListingByGit(root)
	if err != nil {
		return "unreadable"
	}
	sum := sha256.Sum256(listing)
	return hex.EncodeToString(sum[:])
}

// forgetLayout forgets what the worker read of ws once the test ends.
func forgetLayout(t *testing.T, ws string) {
	t.Cleanup(func() {
		memory.Lock()
		delete(memory.gitDirs, ws)
		delete(memory.gitLayout, ws)
		delete(memory.gitConfig, ws)
		memory.Unlock()
	})
}

func mkdirAll(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func rename(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

// retargetLink points link at target.
func retargetLink(t *testing.T, link, target string) {
	t.Helper()
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// assertWitnessFollows checks that a witness of ws moved since held, or that
// the witness of the index's entries is Git's digest now.
func assertWitnessFollows(t *testing.T, ws string, held map[string]string) {
	t.Helper()
	now := outsideWitness(ws)
	if now["git index entries"] != gitsListingDigest(ws) && movedWitness(held, now) == "" {
		t.Errorf("the layout stayed: the witness is not Git's digest and no witness moved")
	}
}

// TestTheIndexWitnessFollowsAGitfileThroughChainedLinks: the gitdir line
// names a link (gd) whose target passes through another link, retargeted.
func TestTheIndexWitnessFollowsAGitfileThroughChainedLinks(t *testing.T) {
	base := t.TempDir()
	mk := func(name, content string) string {
		m := filepath.Join(base, name)
		mkdirAll(t, filepath.Join(m, "b", "c"))
		linkGit(t, m, "init", "-q")
		write(t, filepath.Join(m, "b", "c", "f.txt"), content)
		linkGit(t, m, "add", "-A")
		linkGit(t, m, "commit", "-q", "-m", "f")
		return m
	}
	m1, m2 := mk("m1", "one\n"), mk("m2", "two\n")
	link := filepath.Join(base, "link")
	if err := os.Symlink(m1, link); err != nil {
		t.Fatal(err)
	}
	w := filepath.Join(base, "w")
	linkGit(t, m1, "worktree", "add", "-q", "--detach", w)
	linkGit(t, m2, "worktree", "add", "-q", "--detach", filepath.Join(base, "w2"))
	if err := os.Rename(filepath.Join(m2, ".git", "worktrees", "w2"), filepath.Join(m2, ".git", "worktrees", "w")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(m2, ".git", "worktrees", "w", "gitdir"), filepath.Join(w, ".git")+"\n")
	gd := filepath.Join(base, "gd")
	if err := os.Symlink(filepath.Join(link, ".git", "worktrees", "w"), gd); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(w, ".git"), "gitdir: "+gd+"\n")
	ws := filepath.Join(w, "b", "c")
	forgetLayout(t, ws)
	held := outsideWitness(ws)
	outsideWitness(ws)
	retargetLink(t, link, m2)
	write(t, filepath.Join(m2, "b", "c", "f.txt"), "two edited\n")
	linkGit(t, m2, "add", "-A")
	assertWitnessFollows(t, ws, held)
}

// TestTheIndexWitnessFollowsCoreWorktreeThroughChainedLinks: core.worktree
// names a link (wt) whose target passes through another link, retargeted.
func TestTheIndexWitnessFollowsCoreWorktreeThroughChainedLinks(t *testing.T) {
	base := t.TempDir()
	r, other := filepath.Join(base, "r"), filepath.Join(base, "other")
	mkdirAll(t, filepath.Join(r, "b", "c"))
	mkdirAll(t, filepath.Join(other, "b", "c"))
	linkGit(t, r, "init", "-q")
	link := filepath.Join(base, "link")
	symlink(t, r, link)
	wt := filepath.Join(base, "wt")
	symlink(t, filepath.Join(link, "b"), wt)
	linkGit(t, r, "config", "core.worktree", wt)
	write(t, filepath.Join(r, "b", "c", "f.txt"), "f\n")
	linkGit(t, filepath.Join(r, "b"), "add", "-A")
	linkGit(t, filepath.Join(r, "b"), "commit", "-q", "-m", "f")
	ws := filepath.Join(r, "b", "c")
	forgetLayout(t, ws)
	held := outsideWitness(ws)
	outsideWitness(ws)
	retargetLink(t, link, other)
	assertWitnessFollows(t, ws, held)
}

// TestTheIndexWitnessFollowsCoreWorktreeWithADotDotAfterALink: core.worktree
// is written link/.., which a lexical clean would drop.
func TestTheIndexWitnessFollowsCoreWorktreeWithADotDotAfterALink(t *testing.T) {
	base := t.TempDir()
	r := filepath.Join(base, "x", "r")
	mkdirAll(t, filepath.Join(r, "b", "c"))
	mkdirAll(t, filepath.Join(base, "y", "r", "b", "c"))
	mkdirAll(t, filepath.Join(base, "x", "sub"))
	mkdirAll(t, filepath.Join(base, "y", "sub"))
	linkGit(t, r, "init", "-q")
	link := filepath.Join(base, "link")
	symlink(t, filepath.Join(base, "x", "sub"), link)
	// physically base/x/sub/../r/b = base/x/r/b; lexically base/r/b.
	linkGit(t, r, "config", "core.worktree", filepath.Join(base, "link")+"/../r/b")
	write(t, filepath.Join(r, "b", "c", "f.txt"), "f\n")
	linkGit(t, filepath.Join(r, "b"), "add", "-A")
	linkGit(t, filepath.Join(r, "b"), "commit", "-q", "-m", "f")
	ws := filepath.Join(r, "b", "c")
	forgetLayout(t, ws)
	held := outsideWitness(ws)
	outsideWitness(ws)
	retargetLink(t, link, filepath.Join(base, "y", "sub"))
	assertWitnessFollows(t, ws, held)
}

// TestTheIndexWitnessFollowsARelativeGitfileThroughALink: a relative gitdir
// line, as worktree.useRelativePaths writes it, through a retargeted link.
func TestTheIndexWitnessFollowsARelativeGitfileThroughALink(t *testing.T) {
	base := t.TempDir()
	mk := func(name, content string) string {
		m := filepath.Join(base, name)
		mkdirAll(t, filepath.Join(m, "b", "c"))
		linkGit(t, m, "init", "-q")
		write(t, filepath.Join(m, "b", "c", "f.txt"), content)
		linkGit(t, m, "add", "-A")
		linkGit(t, m, "commit", "-q", "-m", "f")
		return m
	}
	m1, m2 := mk("m1", "one\n"), mk("m2", "two\n")
	link := filepath.Join(base, "link")
	symlink(t, m1, link)
	w := filepath.Join(base, "w")
	linkGit(t, m1, "worktree", "add", "-q", "--detach", w)
	linkGit(t, m2, "worktree", "add", "-q", "--detach", filepath.Join(base, "w2"))
	rename(t, filepath.Join(m2, ".git", "worktrees", "w2"), filepath.Join(m2, ".git", "worktrees", "w"))
	write(t, filepath.Join(m2, ".git", "worktrees", "w", "gitdir"), filepath.Join(w, ".git")+"\n")
	write(t, filepath.Join(w, ".git"), "gitdir: ../link/.git/worktrees/w\n")
	ws := filepath.Join(w, "b", "c")
	forgetLayout(t, ws)
	held := outsideWitness(ws)
	outsideWitness(ws)
	retargetLink(t, link, m2)
	write(t, filepath.Join(m2, "b", "c", "f.txt"), "two edited\n")
	linkGit(t, m2, "add", "-A")
	assertWitnessFollows(t, ws, held)
}

// TestAnUnchangedLayoutWithCoreWorktreeAsksGitNothing counts the Git calls
// of the witness on an unchanged layout whose core.worktree is set: none.
func TestAnUnchangedLayoutWithCoreWorktreeAsksGitNothing(t *testing.T) {
	base := t.TempDir()
	r := filepath.Join(base, "r")
	mkdirAll(t, filepath.Join(r, "b", "c"))
	linkGit(t, r, "init", "-q")
	linkGit(t, r, "config", "core.worktree", filepath.Join(r, "b"))
	write(t, filepath.Join(r, "b", "c", "f.txt"), "f\n")
	linkGit(t, filepath.Join(r, "b"), "add", "-A")
	linkGit(t, filepath.Join(r, "b"), "commit", "-q", "-m", "f")
	ws := filepath.Join(r, "b", "c")
	forgetLayout(t, ws)
	outsideWitness(ws)
	calls := 0
	orig, origLS := gitCoreWorktree, stagedListingByGit
	gitCoreWorktree = func(root string) (string, bool) { calls++; return orig(root) }
	stagedListingByGit = func(root string) ([]byte, error) { calls++; return origLS(root) }
	t.Cleanup(func() { gitCoreWorktree, stagedListingByGit = orig, origLS })
	for range 5 {
		outsideWitness(ws)
	}
	memory.Lock()
	l := memory.gitLayout[ws]
	memory.Unlock()
	if calls != 0 || !l.holds() {
		t.Errorf("an unchanged layout asked Git %d times, holds %v; want none, held", calls, l.holds())
	}
}

// TestTheIndexWitnessFollowsTheRequestsEnvironment pins the layout to the
// environment Git read it under: a request whose GIT_DIR and GIT_WORK_TREE
// name another repository leaves no layout that a later request without
// them reads.
func TestTheIndexWitnessFollowsTheRequestsEnvironment(t *testing.T) {
	base := t.TempDir()
	repository := func(name string) string {
		m := filepath.Join(base, name)
		mkdirAll(t, m)
		linkGit(t, m, "init", "-q")
		write(t, filepath.Join(m, "f.txt"), name+"\n")
		linkGit(t, m, "add", "-A")
		linkGit(t, m, "commit", "-q", "-m", "f")
		return m
	}
	ws, other := repository("ws"), repository("other")
	forgetLayout(t, ws)
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	indexEntries(ws)
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE"} {
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	before := indexEntries(ws)
	if before != gitsListingDigest(ws) {
		t.Fatalf("without the variables the witness is %s, want Git's %s", before, gitsListingDigest(ws))
	}
	linkGit(t, ws, "update-index", "--chmod=+x", "f.txt")
	if after := indexEntries(ws); after == before || after != gitsListingDigest(ws) {
		t.Errorf("an entry moved in the index alone: the witness is %s, want Git's %s (before %s)", after, gitsListingDigest(ws), before)
	}
}

// TestTheIndexWitnessFollowsALinkInTheWorkspacesPath pins the workspace's
// own path as the request names it: a link on it, retargeted to another
// clone, takes Git to that clone, and the witness follows.
func TestTheIndexWitnessFollowsALinkInTheWorkspacesPath(t *testing.T) {
	base := t.TempDir()
	clone := func(name, content string) string {
		m := filepath.Join(base, name)
		mkdirAll(t, m)
		linkGit(t, m, "init", "-q")
		write(t, filepath.Join(m, "f.txt"), content)
		linkGit(t, m, "add", "-A")
		linkGit(t, m, "commit", "-q", "-m", "f")
		return m
	}
	one, two := clone("one", "one\n"), clone("two", "two\n")
	link := filepath.Join(base, "link")
	symlink(t, one, link)
	forgetLayout(t, link)
	held := outsideWitness(link)
	outsideWitness(link)
	memory.Lock()
	layout := memory.gitLayout[link]
	memory.Unlock()
	retargetLink(t, link, two)
	// The layout itself does not hold, whatever other witness moves.
	if layout.holds() {
		t.Errorf("the layout read through the link still holds once the link moved")
	}
	assertWitnessFollows(t, link, held)
	if now := indexEntries(link); now != gitsListingDigest(link) {
		t.Errorf("after the link moved the witness is %s, want Git's %s", now, gitsListingDigest(link))
	}
}

// TestAWitnessReadsTheLayoutOnceAfterAConfigurationEditOrACheckout pins the
// cost of a moved layout: a witness after an edit of the repository's
// configuration, or after a checkout that rewrites HEAD, reads the layout
// from Git once, and the next witness not at all.
func TestAWitnessReadsTheLayoutOnceAfterAConfigurationEditOrACheckout(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "r")
	mkdirAll(t, ws)
	linkGit(t, ws, "init", "-q")
	write(t, filepath.Join(ws, "f.txt"), "f\n")
	linkGit(t, ws, "add", "-A")
	linkGit(t, ws, "commit", "-q", "-m", "f")
	forgetLayout(t, ws)
	outsideWitness(ws)
	outsideWitness(ws)
	reads := 0
	previous := gitCoreWorktree
	gitCoreWorktree = func(root string) (string, bool) {
		reads++
		return previous(root)
	}
	t.Cleanup(func() { gitCoreWorktree = previous })
	for _, change := range []struct {
		name string
		move func()
	}{
		{"a configuration edit", func() { linkGit(t, ws, "config", "user.extra", "x") }},
		{"a checkout", func() { linkGit(t, ws, "checkout", "-q", "-b", "other") }},
	} {
		change.move()
		reads = 0
		outsideWitness(ws)
		if reads != 1 {
			t.Errorf("after %s a witness read the layout %d times, want once", change.name, reads)
		}
		reads = 0
		outsideWitness(ws)
		if reads != 0 {
			t.Errorf("the witness after %s read the layout %d times, want none", change.name, reads)
		}
	}
}
