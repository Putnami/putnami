package git

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"go.putnami.dev/tooling/cli/internal/fileindex"
)

// A run writes its outputs in directories Git ignores, inside directories
// the work tree's answers witness: a cold run's tasks make lib/.gen in lib.
// That write moves lib's stat, which the work tree's answers hold, and adds a
// name to lib, whose names the ignored listing holds. The record cannot hold
// what a run wrote (fileindex.Margin), so the next run reconciles the moved
// directories in process, with no git process:
//
//   - the work tree's answers stand when every part that moved is a
//     directory of the work tree that holds a tracked path, and each name it
//     gained is excluded by the ignore rules, which still hold: Git lists no
//     excluded name in a status, a diff or the untracked listing;
//   - the ignored listing gains one line for each such name: "<path>/" for a
//     directory, whatever it holds, and "<path>" for a file or a link, in
//     byte order with the lines it had.
//
// Git's own status refreshes the index: it writes the file again with the
// same entries and new stats, as the cold run's first status does after a
// checkout. The answers do not depend on the stats the index caches, only on
// its entries and on the work tree's files, whose own stats are parts. So the
// work tree's answers witness the index by the digest of its entries too
// (indexEntriesDigest): an index whose stat moved, or too young to record by
// its stat and so kept by its kind alone, holds while its entries are the
// same.
//
// A name excluded this way is excluded by the rules the in-process walk
// applies (walker.excluded), the walk whose directories the work tree's
// witness already trusts. Any other change, a name the rules do not exclude,
// a rule file, a .git, a directory that holds no tracked path, a removed
// name, or a name that is not ASCII, runs Git as before.

// childRules are the ignore rules of a directory of the work tree that holds
// a tracked path and that no rule excludes: what decides whether a name added
// in it is excluded.
type childRules struct {
	walker *walker
	// rel is the directory, a slash path from the work tree's root ending
	// with a slash, or "" for the root.
	rel   string
	rules []patternList
}

// rulesOf reads the rules a name added in the directory rel (a slash path from
// the root, "" for the root) is checked against, false when the directory
// holds no tracked path, a rule excludes it or one of its ancestors, or a rule
// file cannot be read as the walk reads it.
func (r *localRepo) rulesOf(index *localIndex, rel string) (childRules, bool) {
	w, err := r.newWalker(index)
	if err != nil {
		return childRules{}, false
	}
	var rules []patternList
	dir := ""
	for {
		list, err := readRuleFile(filepath.Join(r.root, filepath.FromSlash(dir), ".gitignore"), dir, true)
		if err != nil {
			return childRules{}, false
		}
		if list != nil {
			rules = append(rules, list)
		}
		if dir == rel {
			return childRules{walker: w, rel: rel, rules: rules}, true
		}
		next := strings.IndexByte(rel[len(dir):], '/')
		if next < 0 {
			return childRules{}, false
		}
		child := rel[:len(dir)+next]
		// A directory that holds no tracked path is listed whole when it
		// holds only ignored entries; an excluded one is not walked.
		if !w.dirs[w.key(child)] || w.excluded(rules, child, true) {
			return childRules{}, false
		}
		dir = child + "/"
	}
}

// excludedAdded reports whether entry, a name the directory gained, is one
// Git does not list but in the ignored listing: an untracked directory, file
// or link the rules exclude. A rule or attributes file, a .git, a name the
// index tracks or a name that is not ASCII is not.
func (c childRules) excludedAdded(entry fs.DirEntry) bool {
	name := entry.Name()
	// Git reads a rule or attributes file whether or not a rule ignores it.
	for _, special := range []string{".git", ".gitignore", ".gitattributes"} {
		if name == special || (c.walker.match.ignoreCase && asciiEqualFold([]byte(name), []byte(special))) {
			return false
		}
	}
	if !isASCII(name) {
		return false
	}
	mode := entry.Type()
	if !mode.IsDir() && !mode.IsRegular() && mode&fs.ModeSymlink == 0 {
		return false
	}
	path := c.rel + name
	key := c.walker.key(path)
	if c.walker.files[key] || c.walker.dirs[key] || c.walker.gitlinks[key] {
		return false
	}
	return c.walker.excluded(c.rules, path, mode.IsDir())
}

// repositoryAt opens the repository whose work tree holds dir, and its index.
func repositoryAt(dir string) (*localRepo, *localIndex, bool) {
	top, err := workTreeRootInProcess(dir)
	if err != nil {
		return nil, nil, false
	}
	repo, err := openLocal(top)
	if err != nil {
		return nil, nil, false
	}
	index, err := repo.index()
	if err != nil {
		return nil, nil, false
	}
	return repo, index, true
}

// treeDirectory is the slash path, from the root of repo's work tree, of the
// directory path, "" for the root and else ending with a slash; false for a
// path outside the work tree or inside the git directory.
func treeDirectory(repo *localRepo, path string) (string, bool) {
	if !within(path, repo.root) || within(path, repo.gitDir) || within(path, repo.commonDir) {
		return "", false
	}
	rel, err := filepath.Rel(repo.root, path)
	if err != nil {
		return "", false
	}
	if rel == "." {
		return "", true
	}
	return filepath.ToSlash(rel) + "/", true
}

// workTreeStands is the stats now of parts, the witness of the work tree's
// answers kept in the repository that holds dir, when those answers stand
// though some parts moved: every part that moved is the index, held by its
// entries, or a directory of the work tree, and each entry it holds is a part
// or a name it gained that Git lists in none of those answers.
func workTreeStands(dir string, parts []fileindex.RecordPart) ([]fileindex.RecordPart, bool) {
	now := statParts(parts)
	if len(now) != len(parts) {
		return nil, false
	}
	var moved []int
	for i := range parts {
		if now[i] != parts[i] {
			moved = append(moved, i)
		}
	}
	if len(moved) == 0 {
		return now, true
	}
	repo, index, ok := repositoryAt(dir)
	if !ok {
		return nil, false
	}
	indexPath := filepath.Join(repo.gitDir, "index")
	known := make(map[string]bool, len(parts))
	for _, part := range parts {
		known[part.Path] = true
	}
	for _, i := range moved {
		before, after := parts[i], now[i]
		// The index is held by its entries (answerWorkTree).
		if before.Path == indexPath {
			continue
		}
		if before.Absent() || after.Absent() || before.KindOnly() || after.KindOnly() ||
			before.Stat.Mode&modeTypeMask != modeDirectory || after.Stat.Mode&modeTypeMask != modeDirectory {
			return nil, false
		}
		rel, ok := treeDirectory(repo, before.Path)
		if !ok {
			return nil, false
		}
		rules, ok := repo.rulesOf(index, rel)
		if !ok {
			return nil, false
		}
		entries, err := os.ReadDir(before.Path)
		if err != nil {
			return nil, false
		}
		for _, entry := range entries {
			// The work tree's own .git is the repository, whose files are
			// parts.
			if rel == "" && entry.Name() == ".git" {
				continue
			}
			if !known[filepath.Join(before.Path, entry.Name())] && !rules.excludedAdded(entry) {
				return nil, false
			}
		}
	}
	// A directory read while it moved again is not reconciled.
	if !slices.Equal(now, statParts(parts)) {
		return nil, false
	}
	return now, true
}

// entriesDigest is the digest of the name and type of each of entries, the
// listing of the directory dir, or of its absence when absent: one directory's
// share of the ignored listing's content witness.
func entriesDigest(dir string, entries []fs.DirEntry, absent bool) []byte {
	digest := sha256.New()
	digest.Write([]byte(dir))
	digest.Write([]byte{0})
	if absent {
		digest.Write([]byte{2})
		return digest.Sum(nil)
	}
	for _, entry := range entries {
		var kind [4]byte
		binary.LittleEndian.PutUint32(kind[:], uint32(entry.Type()))
		digest.Write([]byte(entry.Name()))
		digest.Write([]byte{0})
		digest.Write(kind[:])
	}
	digest.Write([]byte{1})
	return digest.Sum(nil)
}

// readEntries lists dir, absent when it is missing or no directory.
func readEntries(dir string) (entries []fs.DirEntry, absent, ok bool) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, true, true
	}
	return entries, false, err == nil
}

// reconcile is the listing's answer stdout once the directories that hold the
// names Git lists gained only excluded names (see above): the new answer and
// the listing's content witness now, false when another change happened.
func (l ignoredListing) reconcile(dir, stdout string) (string, ignoredListing, bool) {
	index, err := indexAt(l.indexPath, l.hashSize, l.gitDir, l.linked)
	if err != nil {
		return "", l, false
	}
	if tracked, ok := trackedPathsDigest(index); !ok || tracked != l.tracked {
		return "", l, false
	}
	if len(l.entries) != len(l.dirs)*sha256.Size {
		return "", l, false
	}
	repo, _, ok := repositoryAt(dir)
	if !ok || repo.gitDir != l.gitDir {
		return "", l, false
	}
	// Git lists the paths below the directory it is asked in, relative to
	// it: only a listing asked at the work tree's root is reconciled.
	at, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", l, false
	}
	if rel, ok := treeDirectory(repo, at); !ok || rel != "" {
		return "", l, false
	}
	lines, ok := listingLines(stdout)
	if !ok {
		return "", l, false
	}
	listed := make(map[string]bool, len(lines))
	for _, line := range lines {
		listed[line] = true
	}
	entries := make([]byte, 0, len(l.entries))
	changed := false
	for i, path := range l.dirs {
		kept := l.entries[i*sha256.Size : (i+1)*sha256.Size]
		listing, absent, ok := readEntries(path)
		if !ok {
			return "", l, false
		}
		now := entriesDigest(path, listing, absent)
		entries = append(entries, now...)
		if string(now) == kept {
			continue
		}
		rel, ok := treeDirectory(repo, path)
		if absent || !ok {
			return "", l, false
		}
		rules, ok := repo.rulesOf(index, rel)
		if !ok {
			return "", l, false
		}
		// The names Git does not list yet that the rules exclude are those
		// the directory gained: the others it held, as the content witness
		// it kept tells.
		var held []fs.DirEntry
		var added []string
		for _, entry := range listing {
			line := rel + entry.Name()
			if entry.IsDir() {
				line += "/"
			}
			if !listed[line] && rules.excludedAdded(entry) {
				added = append(added, line)
				continue
			}
			held = append(held, entry)
		}
		if len(added) == 0 || string(entriesDigest(path, held, false)) != kept {
			return "", l, false
		}
		lines = append(lines, added...)
		changed = true
	}
	if !changed {
		return "", l, false
	}
	slices.Sort(lines)
	reconciled := l
	reconciled.entries = string(entries)
	return joinListingLines(lines), reconciled, true
}

// listingLines splits an ignored listing, each line ended by a NUL, false when
// its lines are not in byte order, as Git sorts them.
func listingLines(stdout string) ([]string, bool) {
	if stdout == "" {
		return nil, true
	}
	body, ok := strings.CutSuffix(stdout, "\x00")
	if !ok {
		return nil, false
	}
	lines := strings.Split(body, "\x00")
	for i := 1; i < len(lines); i++ {
		if lines[i-1] >= lines[i] {
			return nil, false
		}
	}
	return lines, true
}

func joinListingLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\x00") + "\x00"
}

// workTreeIndexCall is the entry, among the work tree's answers, that holds
// the path of the index and the digest of its entries.
var workTreeIndexCall = []string{"", "index"}

// indexEntriesDigest is the digest of what the work tree's answers read of the
// index: each entry's path, mode, object, stage and flags, not the stats it
// caches.
func indexEntriesDigest(index *localIndex) string {
	digest := sha256.New()
	for _, entry := range index.Entries {
		var mode [4]byte
		binary.LittleEndian.PutUint32(mode[:], entry.Mode)
		flags := byte(entry.Stage)
		for bit, set := range []bool{entry.SkipWorktree, entry.IntentToAdd, entry.AssumeValid} {
			if set {
				flags |= 4 << bit
			}
		}
		digest.Write([]byte(entry.Path))
		digest.Write([]byte{0})
		digest.Write(mode[:])
		digest.Write([]byte(entry.Object))
		digest.Write([]byte{0, flags})
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// indexWitness is what a class of answers reads of the index, as a digest,
// false when it cannot say.
type indexWitness func(index *localIndex) (string, bool)

// indexEntries is what the work tree's answers read of the index.
func indexEntries(index *localIndex) (string, bool) { return indexEntriesDigest(index), true }

// indexOf is the path of the index of the repository whose work tree holds
// dir, and what read reads of it.
func indexOf(dir string, read indexWitness) (string, string, bool) {
	repo, index, ok := repositoryAt(dir)
	if !ok {
		return "", "", false
	}
	digest, ok := read(index)
	return filepath.Join(repo.gitDir, "index"), digest, ok
}

// indexPart is the part of the index at path for the record: its whole stat,
// or its kind alone when that stat is too young to record (the entries'
// digest holds it then).
func indexPart(record *fileindex.Record, path string) fileindex.RecordPart {
	w := &witness{paths: map[string]bool{}}
	w.add(path)
	part := w.parts()[0]
	if !part.Absent() && !record.Recordable(part.Stat) {
		return fileindex.KindPart(part.Path, part.Stat)
	}
	return part
}

// answerByIndex is the kept answer of the call args in dir, at k, whose
// index is held by what read reads of it: its parts hold, or, with
// reconcile, the moved ones reconcile (workTreeStands), and the index has
// what it had. An answer whose directories reconciled is kept again under
// the stats it stands on now.
func (h heldReads) answerByIndex(dir, k string, args []string, read indexWitness, reconcile bool) (string, string, bool) {
	reconciled := false
	var checked []fileindex.RecordPart
	value, parts, ok := h.record.Answer(gitReadTable, k, func(parts []fileindex.RecordPart) bool {
		if holdsNow(parts) {
			reconciled = false
			return true
		}
		reconciled = true
		if !reconcile {
			return false
		}
		now, stands := workTreeStands(dir, parts)
		checked = now
		return stands
	})
	if !ok {
		return "", "", false
	}
	stdout, stderr, ok := workTreeAnswer(value, args)
	if !ok {
		return "", "", false
	}
	indexPath, digest, indexed := workTreeAnswer(value, workTreeIndexCall)
	byKind := false
	for _, part := range parts {
		byKind = byKind || part.KindOnly() && indexed && part.Path == indexPath
	}
	if !reconciled && !byKind {
		return stdout, stderr, true
	}
	if !indexed {
		return "", "", false
	}
	if nowPath, now, ok := indexOf(dir, read); !ok || nowPath != indexPath || now != digest {
		return "", "", false
	}
	// The stats checked are the ones kept: a part that moved since, while
	// the index was read, keeps nothing and answers nothing.
	if reconciled && !slices.Equal(statParts(parts), checked) {
		return "", "", false
	}
	// Kept again only after a reconcile: an index held by its kind stays so,
	// held by its digest, and an unchanged run writes nothing.
	if reconciled && h.record.Writes() {
		now := slices.Clone(checked)
		for i := range now {
			if now[i].Path == indexPath {
				now[i] = indexPart(h.record, indexPath)
			}
		}
		h.record.Put(gitReadTable, k, value, now)
	}
	return stdout, stderr, true
}

// askingByIndex keeps Git's answer to the call args in dir, at k, with the
// witness before, taken before Git runs, and the index held by what read
// reads of it: when no part moved while Git read, but the index, whose read
// did not change. The answers already kept under the same parts stay beside
// this one.
func (h heldReads) askingByIndex(dir, k string, args []string, before []fileindex.RecordPart, read indexWitness) func(stdout, stderr string) {
	indexPath, digest, indexed := indexOf(dir, read)
	// A part witnessed by kind alone is held by its kind, but Git must read
	// it whole: its full stat is taken before Git runs and again after, so an
	// entry removed and made again during the call keeps no answer.
	during := fullStats(before)
	return func(stdout, stderr string) {
		after := statParts(before)
		if !slices.Equal(during, fullStats(before)) {
			return
		}
		parts := slices.Clone(after)
		for i := range before {
			if !indexed || before[i].Path != indexPath {
				if before[i] != after[i] {
					return
				}
				continue
			}
			// Git's own refresh of the index moves its stat, not what read
			// reads of it.
			if before[i] != after[i] {
				if nowPath, now, ok := indexOf(dir, read); !ok || nowPath != indexPath || now != digest {
					return
				}
			}
			parts[i] = indexPart(h.record, indexPath)
		}
		var kept []byte
		// An index held by its kind has the same part whatever its
		// entries: the earlier answers stay only when they read the same.
		if earlier, earlierParts, found := h.record.Answer(gitReadTable, k, holdsNow); found && slices.Equal(earlierParts, parts) {
			earlierPath, earlierDigest, earlierIndexed := workTreeAnswer(earlier, workTreeIndexCall)
			if earlierIndexed == indexed && earlierPath == indexPath && earlierDigest == digest {
				kept = earlier
			}
		}
		value := withWorkTreeAnswer(kept, args, stdout, stderr)
		if indexed {
			value = withWorkTreeAnswer(value, workTreeIndexCall, indexPath, digest)
		}
		h.record.Put(gitReadTable, k, value, parts)
	}
}
