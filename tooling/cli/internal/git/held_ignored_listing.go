package git

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.putnami.dev/tooling/cli/internal/fileindex"
)

// The listing of the directories Git ignores (`ls-files --others --ignored
// --exclude-standard --directory`) is a function of the names in the
// directories the untracked walk reads, not of their stats: a run that
// writes its outputs again under the same names leaves it as it was. Its
// answer is kept with a witness of three parts (the
// ignored listing):
//
//   - the stats the repository class reads, and the stats of the rule and
//     configuration files the walk reads (each .gitignore, info/exclude, the
//     global ignore file and the configuration that names it);
//   - the paths the index tracks, as a digest, never the index's stat, which
//     every refresh moves;
//   - the names and types of the entries of each directory the walk reads
//     and of each directory a tracked path lies in, which Git enters even
//     where it ignores it, as a digest, never the directories' stats.
//
// An answer is kept only when the directories' stats did not move while Git
// read them and lie outside the record's margin: the names alone cannot tell
// a name removed and written again during the read.
//
// The untracked files the walk lists are no part of it: what a file holds
// does not change which directories Git ignores, and its name is in its
// directory's entries.

// ignoredListing is the content part of the listing's witness: where the
// index is read, the digest of the paths it tracks, the directories the walk
// read and those the tracked paths lie in, and the digest of their entries.
type ignoredListing struct {
	indexPath, gitDir string
	hashSize          int
	linked            bool
	tracked           string
	dirs              []string
	entries           string
}

// ignoredListingWitness is the witness of the ignored listing asked in dir:
// its stat parts and its content part, false when it has none.
func ignoredListingWitness(dir string) ([]fileindex.RecordPart, ignoredListing, bool) {
	base, ok := readWitness(dir, classRepository, "")
	if !ok {
		return nil, ignoredListing{}, false
	}
	top, err := workTreeRootInProcess(dir)
	if err != nil {
		return nil, ignoredListing{}, false
	}
	repo, err := openLocal(top)
	if err != nil {
		return nil, ignoredListing{}, false
	}
	index, err := repo.index()
	if err != nil {
		return nil, ignoredListing{}, false
	}
	tracked, ok := trackedPathsDigest(index)
	if !ok {
		return nil, ignoredListing{}, false
	}
	indexPath := filepath.Join(repo.gitDir, "index")
	walk, ok := walkWitness(repo, tracked, indexPath)
	if !ok {
		return nil, ignoredListing{}, false
	}
	w := &witness{paths: map[string]bool{}}
	for _, part := range base {
		w.add(part.Path)
	}
	// The files Git reads its rules and configuration from are parts wherever
	// they lie, in the work tree included.
	rules := map[string]bool{}
	if excludes, err := repo.config.excludesFile(); err == nil && excludes != "" {
		rules[filepath.Clean(excludes)] = true
	}
	if files, kept := keptConfigFiles(repo); kept {
		for _, file := range files {
			rules[filepath.Clean(file)] = true
		}
	}
	seen := map[string]bool{}
	var dirs []string
	addDir := func(dir string) {
		if !seen[dir] {
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	for _, part := range walk {
		inTree := within(part.Path, repo.root) && !within(part.Path, repo.gitDir) && !within(part.Path, repo.commonDir)
		switch {
		case inTree && part.Stat.Mode&modeTypeMask == modeDirectory:
			addDir(part.Path)
		case rules[part.Path]:
			// A rule or configuration file is followed through its links.
			if !w.addFile(part.Path) {
				return nil, ignoredListing{}, false
			}
		case inTree && filepath.Base(part.Path) != ".gitignore":
			// An untracked file or a nested repository's entry.
		default:
			w.add(part.Path)
		}
	}
	// Git enters an ignored directory that holds a tracked path, which the
	// untracked walk does not: each directory a tracked path lies in is read.
	for _, entry := range index.Entries {
		for i := strings.IndexByte(entry.Path, '/'); i >= 0; i = nextSlash(entry.Path, i) {
			addDir(filepath.Join(repo.root, filepath.FromSlash(entry.Path[:i])))
		}
	}
	slices.Sort(dirs)
	entries, ok := directoryEntriesDigest(dirs)
	if !ok {
		return nil, ignoredListing{}, false
	}
	listing := ignoredListing{
		indexPath: indexPath, gitDir: repo.gitDir, hashSize: repo.hashSize(), linked: repo.linked,
		tracked: tracked, dirs: dirs, entries: entries,
	}
	return w.parts(), listing, true
}

// The file type bits of a stat's mode, and their value for a directory.
const (
	modeTypeMask  = 0o170000
	modeDirectory = 0o040000
)

// holds reports whether the index still tracks the paths the listing was
// read with, and each of its directories still holds the same entries.
func (l ignoredListing) holds() bool {
	index, err := indexAt(l.indexPath, l.hashSize, l.gitDir, l.linked)
	if err != nil {
		return false
	}
	tracked, ok := trackedPathsDigest(index)
	if !ok || tracked != l.tracked {
		return false
	}
	entries, ok := directoryEntriesDigest(l.dirs)
	return ok && entries == l.entries
}

// trackedPathsDigest is the digest of the paths index tracks, false for an
// index the record does not hold: one with a submodule, whose state is its
// own repository's, or one past maxHeldTrackedPaths.
func trackedPathsDigest(index *localIndex) (string, bool) {
	if len(index.Entries) > maxHeldTrackedPaths {
		return "", false
	}
	paths := sha256.New()
	for _, entry := range index.Entries {
		if entry.Mode == modeGitlink {
			return "", false
		}
		paths.Write([]byte(entry.Path))
		paths.Write([]byte{0})
	}
	return hex.EncodeToString(paths.Sum(nil)), true
}

// directoryEntriesDigest is, for each of dirs in order, the digest of the
// name and type of each of its entries, or of its absence when it is missing
// or no directory (entriesDigest), false when one cannot be read. One digest
// per directory tells the next run which directory changed (reconcile).
func directoryEntriesDigest(dirs []string) (string, bool) {
	digests := make([]byte, 0, len(dirs)*sha256.Size)
	for _, dir := range dirs {
		entries, absent, ok := readEntries(dir)
		if !ok {
			return "", false
		}
		digests = append(digests, entriesDigest(dir, entries, absent)...)
	}
	return string(digests), true
}

// encodeIgnoredListing is the record's value of an ignored listing: its
// content witness, then Git's standard output and standard error, each field
// prefixed by its length.
func encodeIgnoredListing(listing ignoredListing, stdout, stderr string) []byte {
	linked := "0"
	if listing.linked {
		linked = "1"
	}
	return encodeFields(listing.indexPath, listing.gitDir, strconv.Itoa(listing.hashSize), linked,
		listing.tracked, listing.entries, strings.Join(listing.dirs, "\x00"), stdout, stderr)
}

func decodeIgnoredListing(value []byte) (ignoredListing, string, string, bool) {
	fields, ok := decodeFields(value)
	if !ok || len(fields) != 9 {
		return ignoredListing{}, "", "", false
	}
	hashSize, err := strconv.Atoi(fields[2])
	if err != nil {
		return ignoredListing{}, "", "", false
	}
	var dirs []string
	if fields[6] != "" {
		dirs = strings.Split(fields[6], "\x00")
	}
	listing := ignoredListing{
		indexPath: fields[0], gitDir: fields[1], hashSize: hashSize, linked: fields[3] == "1",
		tracked: fields[4], entries: fields[5], dirs: dirs,
	}
	return listing, fields[7], fields[8], true
}

// encodeFields writes each field prefixed by its length.
func encodeFields(fields ...string) []byte {
	var out []byte
	for _, field := range fields {
		out = binary.LittleEndian.AppendUint64(out, uint64(len(field)))
		out = append(out, field...)
	}
	return out
}

func decodeFields(value []byte) ([]string, bool) {
	var fields []string
	for len(value) > 0 {
		if len(value) < 8 {
			return nil, false
		}
		n := binary.LittleEndian.Uint64(value[:8])
		value = value[8:]
		if n > uint64(len(value)) {
			return nil, false
		}
		fields = append(fields, string(value[:n]))
		value = value[n:]
	}
	return fields, true
}

// answerIgnoredListing is the kept answer of an ignored listing asked in dir
// at k, when its stat parts and its content witness hold, or the answer
// reconciled from it when its directories gained only names Git ignores
// (held_reconcile.go), which the record keeps in its place.
func (h heldReads) answerIgnoredListing(dir, k string, nul bool) (string, string, bool) {
	value, parts, ok := h.record.Answer(gitReadTable, k, holdsNow)
	if !ok {
		return "", "", false
	}
	listing, stdout, stderr, ok := decodeIgnoredListing(value)
	if !ok {
		return "", "", false
	}
	if listing.holds() {
		return stdout, stderr, true
	}
	// Only the NUL-ended listing is reconciled.
	if !nul {
		return "", "", false
	}
	reconciled, now, ok := listing.reconcile(dir, stdout)
	if !ok {
		return "", "", false
	}
	if h.record.Writes() {
		h.record.Put(gitReadTable, k, encodeIgnoredListing(now, reconciled, stderr), parts)
	}
	return reconciled, stderr, true
}

// askingIgnoredListing takes the listing's witness before Git answers, and
// keeps the answer when the witness is the same once Git answered. The
// directories it reads are stated before and after too, and the answer is
// kept only when none moved and each changed outside the record's margin: a name removed and written again while Git read the
// directory leaves the same names, not the same stat.
func (h heldReads) askingIgnoredListing(dir, k string) func(stdout, stderr string) {
	before, listing, ok := ignoredListingWitness(dir)
	if !ok {
		return nil
	}
	dirsBefore := statDirectories(listing.dirs)
	return func(stdout, stderr string) {
		after := statParts(before)
		if !slices.Equal(before, after) || !listing.holds() {
			return
		}
		if !slices.Equal(dirsBefore, statDirectories(listing.dirs)) {
			return
		}
		for _, part := range dirsBefore {
			if !part.Absent() && !h.record.Recordable(part.Stat) {
				return
			}
		}
		h.record.Put(gitReadTable, k, encodeIgnoredListing(listing, stdout, stderr), after)
	}
}

// statDirectories is each of dirs with its stat now, a missing one by its
// absence.
func statDirectories(dirs []string) []fileindex.RecordPart {
	w := &witness{paths: map[string]bool{}}
	for _, dir := range dirs {
		w.add(dir)
	}
	return w.parts()
}
