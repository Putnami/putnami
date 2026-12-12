package machineproc

import (
	"path/filepath"
	"sort"
	"strings"

	"go.putnami.dev/tooling/cli/internal/fileindex"
)

// skippedDirs are the directories the default walk never enters: no input is
// selected below them, so they are not watched. A run without the machine
// process takes no stat below them either (fileindex.TakeTree).
var skippedDirs = fileindex.UnenteredDirs

// Journal is what changed in one worktree since a reader's sequence number. A path the journal names was written, created, removed
// or renamed; a broken subtree may have changed in any way, and every path
// below it is taken by stat. A path neither named nor below a broken subtree
// has held since the sequence the reader gave, on a watch that never broke.
type Journal struct {
	// Seq is the sequence number to read from next time.
	Seq uint64
	// Changed are the paths that changed, sorted, absolute.
	Changed []string
	// Broken are the subtrees whose events may have been lost, sorted,
	// absolute. The worktree's root among them breaks every path.
	Broken []string
}

// Holds reports whether path held since the journal's start: no change named
// it and no broken subtree holds it.
func (j Journal) Holds(path string) bool {
	path = filepath.Clean(path)
	for _, b := range j.Broken {
		if within(path, b) {
			return false
		}
	}
	i := sort.SearchStrings(j.Changed, path)
	return i >= len(j.Changed) || j.Changed[i] != path
}

// within reports whether path is dir or lies below it.
func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}
