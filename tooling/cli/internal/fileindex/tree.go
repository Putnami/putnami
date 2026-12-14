package fileindex

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// UnenteredDirs are the directories a walk of a worktree does not enter, by
// name: no input is selected below them by default. The machine process
// watches none of them, and a tree snapshot takes no stat below them.
var UnenteredDirs = map[string]bool{"node_modules": true, ".git": true, ".putnami": true, "out": true, "dist": true, "vendor": true}

// Tree is the stat of each file of a worktree, by slash path relative to its
// root, taken under the filesystem's clock read before the walk, and the
// directories the walk did not enter.
type Tree struct {
	Clock int64
	Files map[string]Stat
	// Racy are the files whose times lie within Margin of Clock: a write in
	// the same tick could leave their stat as it is, so a later snapshot
	// takes them as changed.
	Racy map[string]bool
	// Skipped are the directories not entered: UnenteredDirs, but the
	// worktree's own .putnami.
	Skipped []string
	// Links are the symbolic links, whose target can change while the
	// link's stat stays: a later snapshot takes each as changed, with all
	// it leads to.
	Links []string
}

// TakeTree takes the snapshot of the worktree at root; ok is false when a
// stat could not be taken or decoded, or the clock could not be read. A file
// on another device than the clock is taken as racy: its filesystem keeps
// its own clock.
func TakeTree(root string) (*Tree, bool) {
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return nil, false
	}
	dev, clock, err := readClock(filepath.Join(root, ".putnami"))
	if err != nil {
		return nil, false
	}
	limit := clock - int64(Margin)
	tree := &Tree{Clock: clock, Files: map[string]Stat{}, Racy: map[string]bool{}}
	walked := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		// A path removed while the walk read it is not in the snapshot: the
		// next one sees it gone, or back, and takes it as changed.
		if err != nil {
			if path != root && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch {
			case path == root:
				return nil
			case rel == ".putnami":
				// The runs' own state, which no snapshot weighs.
				return filepath.SkipDir
			case UnenteredDirs[d.Name()]:
				tree.Skipped = append(tree.Skipped, rel)
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			tree.Links = append(tree.Links, rel)
			return nil
		}
		st, ok := statFile(info)
		if !ok {
			return fs.ErrInvalid
		}
		tree.Files[rel] = st
		if st.Dev != dev || st.ModNano > limit || st.ChangeNano > limit {
			tree.Racy[rel] = true
		}
		return nil
	})
	return tree, walked == nil
}

// ChangedSince returns the paths of the worktree at root, absolute and
// sorted, that may have changed between before and t: those whose stat moved,
// that appeared or went away, and those before took within its margin; the
// directories either did not enter; and the symbolic links either holds,
// which may have changed with everything they lead to.
func (t *Tree) ChangedSince(before *Tree, root string) (changed, skipped, links []string) {
	abs := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	for rel, st := range t.Files {
		if held, found := before.Files[rel]; !found || held != st || before.Racy[rel] {
			changed = append(changed, abs(rel))
		}
	}
	for rel := range before.Files {
		if _, found := t.Files[rel]; !found {
			changed = append(changed, abs(rel))
		}
	}
	for _, rel := range slices.Concat(t.Skipped, before.Skipped) {
		skipped = append(skipped, abs(rel))
	}
	for _, rel := range slices.Concat(t.Links, before.Links) {
		links = append(links, abs(rel))
	}
	slices.Sort(changed)
	slices.Sort(skipped)
	slices.Sort(links)
	return changed, slices.Compact(skipped), slices.Compact(links)
}
