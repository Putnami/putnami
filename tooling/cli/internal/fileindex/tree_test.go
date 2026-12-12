package fileindex

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// The change since a snapshot is every file whose stat moved, that appeared
// or went away, and every file the snapshot took within its margin; the
// directories a snapshot does not enter and every symbolic link, whose target
// can change behind it, are named apart, and the worktree's own .putnami is
// neither.
func TestATreeNamesTheChangeSinceTheOneBefore(t *testing.T) {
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
	for _, rel := range []string{"a.txt", "b.txt", "src/c.txt", "node_modules/pkg/index.js", ".putnami/state"} {
		write(rel, rel)
	}
	if err := os.Symlink(filepath.Join(root, "src"), filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "a.txt"), filepath.Join(root, "filelink")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(Margin + 100*time.Millisecond)
	before, ok := TakeTree(root)
	if !ok || len(before.Racy) != 0 || len(before.Files) != 3 {
		t.Fatalf("the snapshot of a settled tree is %+v, %v: want its three files, each trusted", before, ok)
	}

	write("a.txt", "a, edited")
	write("src/d.txt", "d")
	write(".putnami/state", "the run's own")
	if err := os.Remove(filepath.Join(root, "b.txt")); err != nil {
		t.Fatal(err)
	}
	now, ok := TakeTree(root)
	if !ok {
		t.Fatal("no snapshot")
	}
	abs := func(rels ...string) []string {
		out := make([]string, len(rels))
		for i, rel := range rels {
			out[i] = filepath.Join(root, filepath.FromSlash(rel))
		}
		return out
	}
	changed, skipped, links := now.ChangedSince(before, root)
	if want := abs("a.txt", "b.txt", "src/d.txt"); !slices.Equal(changed, want) {
		t.Errorf("the change is %v, want %v", changed, want)
	}
	if want := abs("node_modules"); !slices.Equal(skipped, want) {
		t.Errorf("the directories not entered are %v, want %v", skipped, want)
	}
	if want := abs("filelink", "linked"); !slices.Equal(links, want) {
		t.Errorf("the links are %v, want %v", links, want)
	}

	// What the second snapshot took within its margin is a change again,
	// though nothing moved since.
	again, _ := TakeTree(root)
	if changed, _, _ := again.ChangedSince(now, root); !slices.Equal(changed, abs("a.txt", "src/d.txt")) {
		t.Errorf("the change after a snapshot taken within the margin is %v, want the files it took within it", changed)
	}
	if _, ok := TakeTree(filepath.Join(root, "missing")); ok {
		t.Error("a snapshot of a missing worktree was taken")
	}
}
