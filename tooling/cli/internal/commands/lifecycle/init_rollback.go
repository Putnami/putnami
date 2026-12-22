package lifecycle

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
)

// initRollbackDirs are the folders a repository may hold before init and into
// which init writes files: the agent content and its ownership records. A
// rollback removes the files init added below them, and keeps the rest.
var initRollbackDirs = []string{".agents", ".claude", ".codex", ".putnami"}

// initWrittenEntries are the root entries init and its installers write. Once
// the adoption task has started, a rollback removes no other new entry: the
// task may have moved the repository's own files into one.
var initWrittenEntries = []string{
	"putnami.workspace.json", "putnami.lock.json", "putnamiw", ".putnami", ".gen", "node_modules",
	".git", ".gitignore", ".gitattributes", "README.md", "AGENTS.md", "CLAUDE.md", ".agents", ".claude", ".codex",
}

// initRollbackFiles are the root files init may change in place when the
// repository holds them already; a rollback writes their bytes back.
var initRollbackFiles = []string{".gitignore", ".gitattributes", "README.md", "AGENTS.md", "CLAUDE.md"}

// initSnapshot is the root of a repository as init --from found it: what a
// failed adoption restores, so a rerun starts from the same repository.
type initSnapshot struct {
	root string
	// entries are the root entries that existed.
	entries map[string]bool
	// files are the bytes of the root files init may change.
	files map[string][]byte
	// below are the files that existed under each of initRollbackDirs.
	below map[string]bool
}

// snapshotInitRoot records the root of the repository at root before init
// writes anything. It reads names and a few small files, never the tree.
func snapshotInitRoot(root string) (*initSnapshot, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	snap := &initSnapshot{root: root, entries: map[string]bool{}, files: map[string][]byte{}, below: map[string]bool{}}
	for _, e := range entries {
		snap.entries[e.Name()] = true
	}
	for _, name := range initRollbackFiles {
		info, err := os.Lstat(filepath.Join(root, name))
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, name)) //nolint:gosec // a root file of the repository init runs in
		if err != nil {
			return nil, err
		}
		snap.files[name] = data
	}
	for _, dir := range initRollbackDirs {
		if !snap.entries[dir] {
			continue
		}
		_ = filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err == nil {
				snap.below[p] = true
			}
			return nil
		})
	}
	return snap, nil
}

// errMoveStarted is a rollback refused because the adoption task moved a
// root entry: removing anything then could remove the repository's files.
var errMoveStarted = errors.New("the adoption task moved files of the repository, so nothing was removed")

// restore puts the root back as the snapshot found it: it removes the root
// entries init created, the files and folders it added under the folders
// that existed, and writes back the root files it changed. adopting reports
// that the adoption task started: then it removes only the entries init
// writes, and nothing at all once a root entry of the snapshot is gone. It
// answers what it removed and restored, sorted, and the first error it met;
// it goes on past an error, so as much as it can is put back.
func (s *initSnapshot) restore(adopting bool) ([]string, error) {
	var changed []string
	var first error
	keep := func(err error) {
		if err != nil && first == nil {
			first = err
		}
	}
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, err
	}
	if adopting {
		present := map[string]bool{}
		for _, e := range entries {
			present[e.Name()] = true
		}
		for name := range s.entries {
			if !present[name] {
				return nil, errMoveStarted
			}
		}
	}
	for _, e := range entries {
		if s.entries[e.Name()] || adopting && !slices.Contains(initWrittenEntries, e.Name()) {
			continue
		}
		keep(os.RemoveAll(filepath.Join(s.root, e.Name())))
		changed = append(changed, e.Name())
	}
	for _, dir := range initRollbackDirs {
		if !s.entries[dir] {
			continue
		}
		var added []string
		_ = filepath.WalkDir(filepath.Join(s.root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil || s.below[p] {
				return nil
			}
			added = append(added, p)
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		})
		for _, p := range added {
			keep(os.RemoveAll(p))
			rel, _ := filepath.Rel(s.root, p)
			changed = append(changed, filepath.ToSlash(rel))
		}
	}
	for _, name := range initRollbackFiles {
		before, held := s.files[name]
		if !held {
			continue
		}
		now, err := os.ReadFile(filepath.Join(s.root, name)) //nolint:gosec // a root file of the repository init runs in
		if err == nil && slices.Equal(now, before) {
			continue
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			keep(err)
			continue
		}
		keep(os.WriteFile(filepath.Join(s.root, name), before, 0o644)) //nolint:gosec // a public repository file
		changed = append(changed, name)
	}
	sort.Strings(changed)
	return changed, first
}
