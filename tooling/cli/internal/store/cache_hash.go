package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"

	extensionproto "go.putnami.dev/protocol/extension"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/dirlink"
	"go.putnami.dev/sdk/extension/gitread"
	"go.putnami.dev/sdk/extension/sourcebinding"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	gitutil "go.putnami.dev/tooling/cli/internal/git"
)

// --- hash helpers ---

// writeField writes a string field to a hash, separated by a null byte.
func writeField(h hash.Hash, s string) {
	h.Write([]byte(s))
	h.Write([]byte{0})
}

// hashParams computes a deterministic hash of the task parameters its caller
// already projected from the task contract and owning command. Selection policy
// does not belong in the content-addressed store: every value the jobs layer
// admits is semantic even when its name resembles an operational flag.
func hashParams(params map[string]any) string {
	if len(params) == 0 {
		return ""
	}

	// Sort keys for determinism
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte{0})
		v, _ := json.Marshal(params[k])
		h.Write(v)
		h.Write([]byte{0})
	}

	return hex.EncodeToString(h.Sum(nil))
}

// fileEntry pairs a path with its stat info to avoid double-stat.
type fileEntry struct {
	path         string
	info         os.FileInfo
	gitCandidate bool
	// indexMode is the mode the index records for a tracked Git candidate, and
	// empty for an untracked one. A host that does not store the executable
	// bit reads it from here (gitCandidateDigest).
	indexMode string
	// exact is set on a file an input selector expanded to. The key hashes
	// its exact bytes, and a file that cannot be read is an invalid selection.
	exact bool
	// sweptByGlob is set when a pattern whose last segment is a glob selected
	// the file (`**/*.json`, `*.json`, `doc/**`). Such a pattern selects files by
	// type or by directory, so the task reads what it selects as text, and a
	// project config it selects is hashed as raw bytes. A pattern that names
	// the file (`putnami.json`, `**/putnami.json`) keeps the decoded view.
	sweptByGlob bool
	// vanished is set on a path a walk listed that was gone when it read it:
	// it keys as unreadable and is never read (unreadFiles).
	vanished bool
}

// globDoubleStar expands a pattern containing "**" by walking the tree under
// dir. The segment before "**" is treated as a literal directory prefix.
// Heavy non-project directories are skipped for performance.
//
// It also reports whether a match is a symbolic link, and the directories
// the walk listed, its search root first (absent when the root does not
// exist), for the input record's witness.
//
// A path the walk cannot read fails it, with the path; one it listed that
// vanished before it was read is returned in vanished, to key as unreadable
// (unreadFiles).
func globDoubleStar(dir, pattern string, excludes []string) (matches []string, linked bool, listed, vanished []string, err error) {
	pattern = filepath.ToSlash(pattern)
	parts := strings.SplitN(pattern, "**", 2)
	prefix := strings.Trim(strings.TrimSuffix(parts[0], "/"), "/")

	searchRoot := dir
	if prefix != "" {
		searchRoot = filepath.Join(dir, filepath.FromSlash(prefix))
	}

	listed = []string{searchRoot}
	if _, err := os.Lstat(searchRoot); err != nil {
		// The search root is absent: what the record witnesses is that it
		// stays absent (missingPrefix marks it).
		listed[0] = missingPrefix + searchRoot
	}
	err = filepath.WalkDir(searchRoot, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return walkError(searchRoot, p, err, &vanished)
		}
		if d.IsDir() {
			// The skip applies below the search root: a project whose own
			// directory is named dist or vendor still keys on its files.
			if p == searchRoot {
				return nil
			}
			switch d.Name() {
			case "node_modules", ".git", ".putnami", "out", "dist", "vendor":
				return filepath.SkipDir
			}
			// A directory an exclusion removes whole holds no match, and its
			// listing is no part of the selection: the walk does not enter
			// it, so a write below a nested project root a stop excludes
			// leaves the selection's witness unmoved.
			if len(excludes) > 0 {
				if rel, relErr := filepath.Rel(dir, p); relErr == nil && wsproto.ExcludesTree(filepath.ToSlash(rel), excludes) {
					return filepath.SkipDir
				}
			}
			listed = append(listed, p)
			return nil
		}
		rel, relErr := filepath.Rel(dir, p)
		if relErr != nil {
			return nil
		}
		if wsproto.MatchFilePattern(filepath.ToSlash(rel), pattern) {
			matches = append(matches, p)
			linked = linked || d.Type()&os.ModeSymlink != 0
		}
		return nil
	})
	return matches, linked, listed, vanished, err
}

// collectFiles returns a sorted, deduplicated list of files matching
// the given glob patterns under dir. If patterns is empty, all
// non-hidden, non-ignored files are returned. FileInfo is captured
// during collection to avoid redundant stat calls.
//
// Pattern semantics:
//   - "**" matches any number of path segments (recursive). Go's
//     filepath.Glob stops at a single segment, so patterns such as
//     "**/*.go" are expanded by walking the tree.
//   - A pattern prefixed with "!" excludes files that match the remainder,
//     e.g. ["**/*.go", "!**/*_test.go"] hashes every Go source except tests.
//   - Patterns without "**" keep their previous filepath.Glob behavior, so
//     cache keys that do not use "**" or "!" are unchanged.
//   - A pattern whose last segment is a glob marks the files it selects as
//     sweptByGlob. A file two patterns select keeps the mark if either sets it.
//   - A pattern with a scheme other than "git:" names an input selector
//     (extensionproto.NamesInputSelector). It selects the files expander lists
//     for it in dir and marks them exact: the key hashes their exact bytes. A
//     file a pattern selects too keeps the mark.
//   - A file wsproto.IsNamedOnlyInput reports, putnami.verdict-policy.json, is
//     selected only by a pattern whose last segment names it, as
//     wsproto.SelectsPath states. The empty pattern set never selects one. An
//     input selector that lists one selects it: the extension read it.
func collectFiles(dir string, patterns []string, expander InputExpander) ([]fileEntry, error) {
	files, _, err := collectFilesWith(nil, dir, patterns, expander)
	return files, err
}

// collectFilesWith is collectFiles, listing a whole work tree's candidate cut
// from cut when it reads one (collectGitFilesWith).
//
// It also returns what the collection learned beside its files
// (collectionFacts).
func collectFilesWith(cut CandidateSource, dir string, patterns []string, expander InputExpander) ([]fileEntry, collectionFacts, error) {
	dir, err := gitInputDirectory(dir, patterns)
	if err != nil {
		return nil, collectionFacts{}, err
	}
	if len(patterns) == 0 {
		files, err := collectDefaultFiles(dir)
		if err != nil {
			return nil, collectionFacts{}, err
		}
		return sortedUniqueFileEntries(files), collectionFacts{}, nil
	}
	selectors, others, err := splitInputSelectors(patterns)
	if err != nil {
		return nil, collectionFacts{}, err
	}
	files, facts, err := collectPatternFilesWith(cut, dir, others)
	if err != nil {
		if len(selectors) > 0 {
			return nil, collectionFacts{}, fmt.Errorf("%w: input selection unavailable: %w", ErrInputSelector, err)
		}
		return nil, collectionFacts{}, err
	}
	for _, selector := range selectors {
		var basis wsproto.InputBasis
		files, basis, err = appendSelectorFiles(dir, files, expander, selector)
		if err != nil {
			return nil, collectionFacts{}, err
		}
		facts.bases = append(facts.bases, basis)
	}
	return sortedUniqueFileEntries(files), facts, nil
}

// namesInputSelector reports whether a pattern of patterns names an input
// selector.
func namesInputSelector(patterns []string) bool {
	for _, pattern := range patterns {
		if extensionproto.NamesInputSelector(pattern) {
			return true
		}
	}
	return false
}

// splitInputSelectors separates the input selectors patterns name, each once,
// from the other patterns, includes and exclusions, both in declaration order.
// An exclusion that names a selector is an invalid selection: a selector
// names files to read.
func splitInputSelectors(patterns []string) (selectors, others []string, err error) {
	for _, pattern := range patterns {
		switch {
		case !extensionproto.NamesInputSelector(pattern):
			others = append(others, pattern)
		case strings.HasPrefix(pattern, "!"):
			return nil, nil, fmt.Errorf("%w: exclusion %q names a selector", ErrInputSelector, pattern)
		case !slices.Contains(selectors, pattern):
			selectors = append(selectors, pattern)
		}
	}
	return selectors, others, nil
}

// collectPatternFilesWith returns, unsorted, the files the ordinary and Git
// candidate includes of patterns select under dir, less the exclusions,
// listing a whole work tree's candidate cut from cut when it reads one
// (collectGitFilesWith).
func collectPatternFilesWith(cut CandidateSource, dir string, patterns []string) ([]fileEntry, collectionFacts, error) {
	includes, excludes := wsproto.SplitFilePatterns(patterns)
	var ordinaryPatterns, gitPatterns []string
	for _, pattern := range includes {
		if _, ok := wsproto.GitFilePattern(pattern); ok {
			gitPatterns = append(gitPatterns, pattern)
		} else {
			ordinaryPatterns = append(ordinaryPatterns, pattern)
		}
	}
	var facts collectionFacts
	files, linked, listed, err := collectOrdinaryFiles(dir, ordinaryPatterns, excludes)
	if err != nil {
		return nil, collectionFacts{}, err
	}
	facts.matchedLink, facts.listed, facts.unlisted = linked, listed, listed == nil && len(ordinaryPatterns) > 0
	if len(gitPatterns) > 0 {
		candidates, fromCut, absent, witness, err := collectGitFilesWith(cut, dir, gitPatterns, excludes)
		if err != nil {
			return nil, collectionFacts{}, err
		}
		files, facts.cut, facts.absent, facts.cutWitness = append(files, candidates...), fromCut, absent, witness
	}
	return files, facts, nil
}

// collectionFacts is what a collection learned beside the files it selected:
// the read of the cut its Git candidates were listed from, nil when Git listed
// them or patterns name none, and whether an ordinary pattern matched a
// symbolic link (collectOrdinaryFiles).
type collectionFacts struct {
	// absent holds the selected Git candidates the listing names that are
	// absent from the work tree, relative to the collection's directory.
	absent      []string
	cut         *CandidateCut
	matchedLink bool
	// unlisted says a pattern's listing could not be named (listedGlob).
	unlisted bool
	// cutWitness holds the paths whose stats witness the listing the Git
	// candidates came from, nil when Git listed it.
	cutWitness []string
	// bases holds the basis of each input selector's answer, relative to
	// the collection's directory: what the extension read to list its files.
	bases []wsproto.InputBasis
	// listed holds the paths an ordinary pattern's selection depends on
	// besides the files it selected: each directory a walk or a glob
	// listed, and each path a pattern without a glob looked up. A missing
	// one is witnessed by its nearest existing directory.
	listed []string
}

// selectorExpansionAttempts bounds how many times one selector is expanded
// for one collection, and how many times one digest collects its files, while
// a listed file is gone.
const selectorExpansionAttempts = 3

// appendSelectorFiles appends the files expander lists for selector in dir,
// each marked exact. A missing expander, a failed expansion and a listed file
// that cannot be stated are each an invalid selection.
//
// A listed file that no longer exists makes the list stale, not the selection
// invalid: a concurrent writer removed it after the expander listed it, as a
// write through a temporary file and a rename does. The selector is then
// expanded again, so the files are those of a list every file of which was
// there, never a list less the file that vanished. A file the last expansion
// still lists and that is still gone is an invalid selection.
func appendSelectorFiles(dir string, files []fileEntry, expander InputExpander, selector string) ([]fileEntry, wsproto.InputBasis, error) {
	if expander == nil {
		return nil, wsproto.InputBasis{}, fmt.Errorf("%w: no expander for selector %q", ErrInputSelector, selector)
	}
	for attempt := 1; ; attempt++ {
		listed, basis, err := statSelectorFiles(dir, expander, selector)
		if err == nil {
			return append(files, listed...), basis, nil
		}
		if attempt == selectorExpansionAttempts || !errors.Is(err, errListedFileGone) {
			return nil, wsproto.InputBasis{}, err
		}
	}
}

// errListedFileGone marks, inside an invalid selection, a file an expansion
// listed that no longer exists.
var errListedFileGone = errors.New("the listed file is gone")

// statSelectorFiles expands selector in dir once and stats each file it
// lists. A listed file that does not exist is an error errListedFileGone
// marks.
func statSelectorFiles(dir string, expander InputExpander, selector string) ([]fileEntry, wsproto.InputBasis, error) {
	expansion, err := expander.ExpandInput(dir, selector)
	if err != nil {
		if !errors.Is(err, ErrInputSelector) {
			err = fmt.Errorf("%w: expand %s: %w", ErrInputSelector, selector, err)
		}
		return nil, wsproto.InputBasis{}, err
	}
	files := make([]fileEntry, 0, len(expansion.Files))
	for _, rel := range expansion.Files {
		target := filepath.Join(dir, filepath.FromSlash(rel))
		info, err := os.Lstat(target)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, wsproto.InputBasis{}, fmt.Errorf("%w: stat resolved input %s: %w (%w)", ErrInputSelector, target, err, errListedFileGone)
			}
			return nil, wsproto.InputBasis{}, fmt.Errorf("%w: stat resolved input %s: %w", ErrInputSelector, target, err)
		}
		files = append(files, fileEntry{path: target, info: info, exact: true})
	}
	return files, expansion.Basis, nil
}

// DefaultCollectionSkips are the directory names an empty pattern set's walk
// skips below its directory, besides every dot-name (collectDefaultFiles).
var DefaultCollectionSkips = []string{"node_modules", "out"}

// walkError judges an error a key's walk met at path below root: an absent
// root selects nothing, a path that vanished during the walk is added to
// vanished, so it keys as unreadable rather than absent, and any other error
// fails the walk, naming the path. A path a component of which is no longer a
// directory counts as vanished.
func walkError(root, path string, err error, vanished *[]string) error {
	if !absent(err) {
		return fmt.Errorf("read the key input %s: %w", path, err)
	}
	if path != root {
		*vanished = append(*vanished, path)
	}
	return nil
}

// absent reports whether err says a path is not there: it does not exist, a
// component of it is no longer a directory, or it is a link that leads
// nowhere, here a loop of links (ELOOP, or ERROR_CANT_RESOLVE_FILENAME on
// Windows).
func absent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ELOOP) ||
		(runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1921)))
}

// holdsContent reports whether the file at path, whose own mode info gives,
// holds bytes a key reads: a socket, a pipe or a device holds none, and
// opening a pipe would block, so a collection leaves them out, as a machine
// file's digest does. A link holds what its target holds. Any other file,
// such as the reparse point of a cloud or compressed file on Windows, holds
// its bytes.
func holdsContent(path string, info os.FileInfo) bool {
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Stat(path)
		if err != nil {
			return true
		}
		info = target
	}
	return info.Mode()&(os.ModeSocket|os.ModeNamedPipe|os.ModeDevice|os.ModeCharDevice) == 0
}

// walkKeyTree is the walk of an empty pattern set: a test replays an error
// there, as a concurrent writer causes one.
var walkKeyTree = filepath.Walk

func collectDefaultFiles(dir string) ([]fileEntry, error) {
	var files []fileEntry
	err := walkKeyTree(dir, func(path string, info os.FileInfo, err error) error {
		// The skip applies below the project root, as in globDoubleStar, and
		// before an error: the walk reads nothing a skipped name holds.
		name := filepath.Base(path)
		if path != dir && (strings.HasPrefix(name, ".") || slices.Contains(DefaultCollectionSkips, name)) {
			if err == nil && info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		// An empty pattern set names no file, so it leaves out a file only a
		// pattern that names it selects, whatever its read says.
		if (info == nil || !info.IsDir()) && wsproto.IsNamedOnlyInput(path) {
			return nil
		}
		if err != nil {
			var vanished []string
			if err := walkError(dir, path, err, &vanished); err != nil {
				return err
			}
			for _, p := range vanished {
				files = append(files, fileEntry{path: p, vanished: true})
			}
			return nil
		}
		if !info.IsDir() && holdsContent(path, info) {
			files = append(files, fileEntry{path: path, info: info})
		}
		return nil
	})
	return files, err
}

// collectOrdinaryFiles returns the files the ordinary patterns select under
// dir, less the exclusions, and whether a pattern matched a symbolic link,
// selected or not, or a file a link leads to: a write where the link leads,
// which may lie outside the digest's region, changes what the digest reads or
// adds a file the names of the selection do not show.
//
// A directory a pattern reads that cannot be listed, and a match that cannot
// be stated for another reason than its absence, fail the collection with the
// path.
func collectOrdinaryFiles(dir string, patterns, excludes []string) ([]fileEntry, bool, []string, error) {
	var files []fileEntry
	var listed []string
	unlisted := false
	matchedLink := false
	// throughLink reports whether a match below root, a pattern's static
	// prefix, is a symbolic link or lies under a directory below root that is
	// one; linkFree memoizes the directories. A link at or above root is in
	// the digest's region (FileInputRegion follows it).
	linkFree := map[string]bool{}
	throughLink := func(root, path string) bool {
		if path == root {
			return false
		}
		if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink != 0 {
			return err == nil
		}
		for current := filepath.Dir(path); current != root && strings.HasPrefix(current, root+string(filepath.Separator)); current = filepath.Dir(current) {
			free, known := linkFree[current]
			if !known {
				info, err := os.Lstat(current)
				free = err == nil && info.Mode()&os.ModeSymlink == 0
				linkFree[current] = free
			}
			if !free {
				return true
			}
		}
		return false
	}
	for _, pattern := range patterns {
		slashed := filepath.ToSlash(pattern)
		sweptByGlob := strings.ContainsAny(slashed[strings.LastIndex(slashed, "/")+1:], "*?[")
		var matches []string
		if strings.Contains(pattern, "**") {
			var linked bool
			var walked []string
			var vanished []string
			var err error
			matches, linked, walked, vanished, err = globDoubleStar(dir, pattern, excludes)
			if err != nil {
				return nil, false, nil, err
			}
			for _, p := range vanished {
				files = append(files, fileEntry{path: p, sweptByGlob: sweptByGlob, vanished: true})
			}
			matchedLink = matchedLink || linked
			listed = append(listed, walked...)
		} else {
			full := filepath.Join(dir, pattern)
			matches, _ = filepath.Glob(full)
			// What Glob read, for the input record's witness: a listing that
			// does not select what Glob selected leaves the digest
			// unrecorded.
			seen, read, err := listedGlob(full)
			if err != nil {
				return nil, false, nil, err
			}
			if slices.Equal(seen, matches) {
				listed = append(listed, read...)
			} else {
				unlisted = true
			}
			// A glob before the last segment can reach a directory link
			// whose target holds no match yet: no name says where a later
			// write adds one.
			if before, _, nested := strings.Cut(filepath.ToSlash(pattern), "/"); nested && before != "" {
				if segments := strings.Split(filepath.ToSlash(pattern), "/"); slices.ContainsFunc(segments[:len(segments)-1], func(segment string) bool {
					return strings.ContainsAny(segment, globMetacharacters)
				}) {
					matchedLink = true
				}
			}
			root, _ := patternRoot(dir, pattern)
			for _, match := range matches {
				// Glob follows a directory link on the way, too.
				if throughLink(root, match) {
					matchedLink = true
				}
			}
		}
		for _, match := range matches {
			if wsproto.IsNamedOnlyInput(match) && !wsproto.PatternNamesFile(pattern, match) {
				continue
			}
			file, ok, err := ordinaryFileEntry(dir, match, excludes, sweptByGlob)
			if err != nil {
				return nil, false, nil, err
			}
			if ok {
				files = append(files, file)
			}
		}
	}
	if unlisted {
		listed = nil
	}
	return files, matchedLink, listed, nil
}

// missingPrefix marks, in a collection's listed paths, a path it found
// absent when it read it: the input record witnesses that it stays absent
// (fileindex.AbsentPart). NUL cannot occur in a path.
const missingPrefix = "\x00missing\x00"

// listedGlob is filepath.Glob that also returns the paths it read: each
// directory it listed and each path without a glob it looked up. Their
// stats witness its selection in the input record. Its matches
// are Glob's for every pattern Glob accepts; a caller records nothing when
// they differ.
//
// A directory it cannot state or list for another reason than its absence is
// its error, naming the directory: filepath.Glob leaves it out silently.
func listedGlob(pattern string) (matches, read []string, err error) {
	if !strings.ContainsAny(pattern, globMetacharacters) {
		if _, err := os.Lstat(pattern); err != nil {
			return nil, append(read, missingPrefix+pattern), nil
		}
		return []string{pattern}, append(read, pattern), nil
	}
	parent, file := filepath.Split(pattern)
	switch parent {
	case "":
		parent = "."
	case string(filepath.Separator):
	default:
		parent = parent[:len(parent)-1]
	}
	parents := []string{parent}
	if strings.ContainsAny(parent, globMetacharacters) {
		if parent == pattern {
			return nil, read, nil
		}
		if parents, read, err = listedGlob(parent); err != nil {
			return nil, nil, err
		}
	}
	for _, d := range parents {
		info, err := os.Stat(d)
		if _, missing := os.Lstat(d); missing != nil {
			read = append(read, missingPrefix+d)
			continue
		}
		read = append(read, d)
		if err != nil {
			if absent(err) {
				continue
			}
			return nil, nil, fmt.Errorf("read the key input %s: %w", d, err)
		}
		if !info.IsDir() {
			continue
		}
		entries, err := os.ReadDir(d)
		if err != nil {
			if absent(err) {
				continue
			}
			return nil, nil, fmt.Errorf("read the key input %s: %w", d, err)
		}
		for _, entry := range entries {
			if matched, err := filepath.Match(file, entry.Name()); err == nil && matched {
				matches = append(matches, filepath.Join(d, entry.Name()))
			}
		}
	}
	return matches, read, nil
}

// ordinaryFileEntry stats one match of an ordinary pattern, following links.
// An absent match, such as a link to nothing, a directory, a socket, pipe or
// device, which holds no content (holdsContent), and a match an exclusion
// names are not selected. A match that cannot be stated for another reason is
// the error, naming it.
func ordinaryFileEntry(dir, path string, excludes []string, sweptByGlob bool) (fileEntry, bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if absent(err) {
			return fileEntry{}, false, nil
		}
		return fileEntry{}, false, fmt.Errorf("read the key input %s: %w", path, err)
	}
	if info.IsDir() || !holdsContent(path, info) {
		return fileEntry{}, false, nil
	}
	if len(excludes) > 0 {
		rel, _ := filepath.Rel(dir, path)
		if wsproto.MatchesAnyFilePattern(filepath.ToSlash(rel), excludes) {
			return fileEntry{}, false, nil
		}
	}
	return fileEntry{path: path, info: info, sweptByGlob: sweptByGlob}, true, nil
}

// SelectsThroughLink reports whether a file patterns select under dir is read
// through a symbolic link: the file itself, or a directory on its path below
// dir. A write to the link's target changes what the digest reads without
// matching the patterns. A selection this store cannot list reports true.
// expander expands the input selectors patterns name.
func SelectsThroughLink(dir string, patterns []string, expander InputExpander) bool {
	files, err := collectFiles(dir, patterns, expander)
	if err != nil {
		return true
	}
	if len(files) == 0 {
		return false
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return true
	}
	for _, file := range files {
		rel, err := filepath.Rel(dir, file.path)
		if err != nil {
			return true
		}
		target, err := filepath.EvalSymlinks(file.path)
		if err != nil || target != filepath.Join(resolved, rel) {
			return true
		}
	}
	return false
}

func sortedUniqueFileEntries(files []fileEntry) []fileEntry {
	sort.Slice(files, func(i, j int) bool { return slashPathLess(files[i].path, files[j].path, filepath.Separator) })
	if len(files) > 1 {
		j := 0
		for i := 1; i < len(files); i++ {
			if files[i].path != files[j].path {
				j++
				files[j] = files[i]
			} else {
				exact := files[j].exact || files[i].exact
				// A path is vanished only when every listing found it gone:
				// one that stated it keeps the read.
				vanished := files[j].vanished && files[i].vanished
				if files[i].gitCandidate {
					// Raw Git bytes win over a normal pattern's semantic digest,
					// independent of declaration and sort order.
					files[j] = files[i]
				} else if files[i].sweptByGlob {
					// A raw reading wins over a decoded one the same way.
					files[j].sweptByGlob = true
				}
				files[j].exact = exact
				files[j].vanished = vanished
			}
		}
		files = files[:j+1]
	}
	return files
}

// slashPathLess orders two paths as their slash forms compare, reading
// separator as '/'. The key folds files in this order, so one tree folds in one
// order whatever the host separator. It compares whole absolute paths, never
// paths relative to the hashed directory: a "../" input outside that directory
// sorts where its absolute path does. Two spellings of one slash form order by
// their raw bytes, so the order stays total and equal paths stay adjacent. With
// separator '/' it is plain string order.
func slashPathLess(a, b string, separator byte) bool {
	if separator == '/' {
		return a < b
	}
	for i := 0; i < len(a) && i < len(b); i++ {
		x, y := a[i], b[i]
		if x == separator {
			x = '/'
		}
		if y == separator {
			y = '/'
		}
		if x != y {
			return x < y
		}
	}
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}

// Git reports physical repository paths. Collection and hashing must use the
// same physical project directory too: cleaning alias/../../file before
// resolving alias would point outside the repository. The directory resolves
// through dirlink, because Git for Windows follows a junction in
// --show-toplevel and filepath.EvalSymlinks does not. Ordinary inputs retain
// their existing directory semantics when no Git source is declared.
func gitInputDirectory(dir string, patterns []string) (string, error) {
	for _, pattern := range patterns {
		if _, ok := wsproto.GitFilePattern(pattern); !ok {
			continue
		}
		absolute, err := filepath.Abs(dir)
		if err != nil {
			return "", err
		}
		resolved, err := dirlink.Resolve(absolute)
		if err != nil {
			if namesInputSelector(patterns) {
				return "", fmt.Errorf("%w: input selection unavailable: %w", ErrInputSelector, err)
			}
		}
		return resolved, err
	}
	return dir, nil
}

// collectGitFilesWith enumerates only candidate names, never walks ignored local
// directories, and uses Lstat so a link's target text is the input. The scanner
// reads exactly this candidate surface, including tracked ignored files.
//
// It also reads the index once, as a source binding reads it, for two answers
// a binding gives (go.putnami.dev/sdk/extension/sourcebinding): a host that
// does not store the executable bit takes a tracked file's bit from the index
// mode, and an unmerged path has no single mode, so a selected one produces no
// key.
//
// Both listings are bounded to the literal prefixes of the include patterns
// (gitInputPrefixes) when every pattern has one, so a key that reads one file
// does not list the whole repository. The bounded listing holds every path the
// whole one would select, so the key reads the same files and hashes the same
// bytes; a pattern such as `git:**` has no prefix and lists the whole cut.
//
// When every include lists the whole
// cut, as `git:**` does, and cut reads the cut of dir, it lists the paths and
// their index modes from that read, which starts no Git: the run's one read of
// the workspace's cut, read again after a write of the run. The paths are
// then relative to
// dir; the selection, the refusals and the digest are the ones the Git
// listing gives.
//
// It also returns the read of the cut it listed from, nil when it asked Git,
// and the selected candidates the listing names that are absent from the work
// tree, relative to dir: a write that restores one moves the digest.
func collectGitFilesWith(cut CandidateSource, dir string, includes, excludes []string) ([]fileEntry, *CandidateCut, []string, []string, error) {
	var root string
	var paths []string
	var index gitutil.IndexModes
	var witness []string
	read, fromCut := CandidateCut{}, false
	if cut != nil && wholeCut(includes) {
		read, fromCut = cut(dir)
	}
	if fromCut {
		root, paths, witness = dir, read.Paths, read.Witness
		index = gitutil.IndexModes{Modes: read.Modes, Unmerged: read.Unmerged}
	} else {
		var err error
		root, err = gitutil.WorkTreeRoot(dir)
		if err != nil {
			if gitread.Unmanaged(dir) != nil {
				return nil, nil, nil, nil, fmt.Errorf("%w: %s: %w", ErrUnmanagedGitInput, dir, err)
			}
			return nil, nil, nil, nil, fmt.Errorf("resolve Git input repository of %s: %w", dir, err)
		}
		prefixes := gitInputPrefixes(root, dir, includes)
		paths, witness, err = candidatePaths(root, prefixes...)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		index, err = gitutil.ReadIndexModes(root, prefixes...)
		if err != nil {
			return nil, nil, nil, nil, err
		}
	}
	var files []fileEntry
	var absent []string
	for _, path := range paths {
		rel, err := filepath.Rel(dir, filepath.Join(root, filepath.FromSlash(path)))
		if err != nil {
			return nil, nil, nil, nil, err
		}
		// The includes are all "git:" patterns, which SelectsPath matches as
		// MatchFilePattern does, less a file only a naming pattern selects.
		if !wsproto.SelectsPath(rel, includes) || wsproto.MatchesAnyFilePattern(rel, excludes) {
			continue
		}
		if index.Unmerged[path] {
			return nil, nil, nil, nil, fmt.Errorf("git candidate %q has an unmerged index entry", path)
		}
		full := filepath.Join(dir, rel)
		info, err := os.Lstat(full)
		if os.IsNotExist(err) {
			absent = append(absent, filepath.ToSlash(rel))
			continue // An unstaged tracked deletion is absent from the cut.
		}
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("git candidate %q: %w", path, err)
		}
		if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			return nil, nil, nil, nil, fmt.Errorf("git candidate %q is not a regular file or symlink", path)
		}
		files = append(files, fileEntry{path: full, info: info, gitCandidate: true, indexMode: index.Modes[path]})
	}
	if fromCut {
		return files, &read, absent, witness, nil
	}
	return files, nil, absent, witness, nil
}

// CandidateCut is one read of the candidate cut of a work tree's directory:
// its paths relative to that directory in slash form, as `git ls-files
// --cached --others --exclude-standard` lists them, and the index modes of the
// tracked ones, as gitutil.ReadIndexModes reads them.
type CandidateCut struct {
	Paths    []string
	Modes    map[string]string
	Unmerged map[string]bool
	// Witness holds the absolute paths whose stats witness the listing when
	// it was read in-process, nil when Git listed it.
	Witness []string
}

// CandidateSource answers the candidate cut of dir from a read the run
// already holds, and false when it holds none for dir: a key then lists the
// cut with Git.
type CandidateSource func(dir string) (CandidateCut, bool)

// wholeCut reports whether every include lists the whole cut: `git:**`, which
// gitInputPrefixes bounds by no prefix.
func wholeCut(includes []string) bool {
	for _, include := range includes {
		if pattern, _ := wsproto.GitFilePattern(include); pattern != "**" {
			return false
		}
	}
	return len(includes) > 0
}

// candidatePaths is gitutil.CandidatePaths. It is a variable only so a test
// can read the bound a key lists its candidates under.
var candidatePaths = gitutil.CandidatePathsWitnessed

// gitInputPrefixes returns, as slash paths relative to the repository root,
// the directory or file every candidate each include pattern selects lies at
// or below: its bound from gitPatternRoot, the one FileInputRegion reads. It
// returns nil, for a listing of the whole cut, when a pattern is unbounded, as
// `**` is, or when a bound is the root or lies outside it.
func gitInputPrefixes(root, dir string, includes []string) []string {
	prefixes := make([]string, 0, len(includes))
	for _, include := range includes {
		pattern, _ := wsproto.GitFilePattern(include)
		bound, bounded := gitPatternRoot(dir, pattern)
		if !bounded {
			return nil
		}
		rel, err := filepath.Rel(root, bound)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil
		}
		prefixes = append(prefixes, filepath.ToSlash(rel))
	}
	return prefixes
}

// Candidate readers inspect raw bytes: project-config task tuning and every
// field of the version stamp are visible too. Domain-separate types so replacing
// a file with a symlink holding the same bytes also invalidates its verdict.
//
// A regular file's digest also holds its source-v1 mode, regular or
// executable, read as a source binding reads it (sourcebinding.FileMode): a
// task that compares a recorded binding reads the executable bit, so a chmod +x
// must move its key. statsExecBit says whether the host stores the bit
// (sourcebinding.HostStatsExecBit). The mode marker differs from the bare
// "git-file" marker earlier keys used, so every key over a regular candidate
// moved to an address no earlier entry occupies, and no cacheKeyVersion bump
// was needed.
func gitCandidateDigest(file fileEntry, buf []byte, statsExecBit bool) []byte {
	h := sha256.New()
	if file.info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(file.path)
		if err != nil {
			return nil
		}
		writeField(h, "git-symlink")
		writeField(h, target)
		return h.Sum(nil)
	}
	mode := string(sourcebinding.FileMode(file.info.Mode(), file.indexMode, statsExecBit))
	return indexedDigest(file.path, gitFileVariantPrefix+mode, func() []byte {
		input, err := os.Open(file.path)
		if err != nil {
			return nil
		}
		defer input.Close() //nolint:errcheck // read-only handle
		writeField(h, "git-file-mode")
		writeField(h, mode)
		if _, err := io.CopyBuffer(h, input, buf); err != nil {
			return nil
		}
		return h.Sum(nil)
	})
}

// KeyFileSelection carries the collector's input selector provenance into
// portable admission without expanding a selector under a second policy.
type KeyFileSelection struct {
	Files []string
	// Selected is the subset of Files an input selector expanded to, whose
	// exact bytes the key hashes.
	Selected []string
}

// CollectKeyFileSelection returns the key's paths and the subset an input
// selector expanded to. expander expands the input selectors patterns name.
func CollectKeyFileSelection(dir string, patterns []string, expander InputExpander) (KeyFileSelection, error) {
	files, err := collectFiles(dir, patterns, expander)
	if err != nil {
		return KeyFileSelection{}, err
	}
	selection := KeyFileSelection{Files: make([]string, 0, len(files))}
	for _, file := range files {
		selection.Files = append(selection.Files, file.path)
		if file.exact {
			selection.Selected = append(selection.Selected, file.path)
		}
	}
	return selection, nil
}

// CollectKeyFiles returns the sorted absolute paths of every file the
// project-side input patterns select under dir — exactly the set hashFiles
// folds into a cache key, through the same collector, so a caller that needs
// to know WHICH files a key reads (the portable admission binding required
// ignored inputs) cannot disagree with the key about it. An empty pattern set
// keeps its key meaning: the whole non-hidden project tree.
func CollectKeyFiles(dir string, patterns []string, expander InputExpander) ([]string, error) {
	selection, err := CollectKeyFileSelection(dir, patterns, expander)
	return selection.Files, err
}

// ExtraKeyFiles returns the sorted absolute paths of every regular file an
// extra-file declaration (a cross-project generate asset) folds into a cache
// key: the path itself when it is a file, every file beneath it when it is a
// directory, nothing when it is absent — the walk hashPathContent performs,
// so the two cannot drift apart. Beneath a directory, a file
// wsproto.IsNamedOnlyInput reports is left out: the declaration names the
// directory, not that file. workspaceRoot bounds the links it follows, as it
// bounds the digest's (extraTreeFiles); a link it does not follow lists no
// file.
func ExtraKeyFiles(workspaceRoot string, paths []string) []string {
	var files []string
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			if holdsContent(p, info) {
				files = append(files, p)
			}
			continue
		}
		// A directory this cannot walk fails the key that reads it
		// (extraFilesDigest); the files listed are those it read.
		tree, _ := extraTreeFiles(p, workspaceRoot)
		for _, f := range tree.files {
			if _, marked := tree.unread[f]; !marked {
				files = append(files, f)
			}
		}
	}
	sort.Strings(files)
	return files
}

// extraTree is what extraTreeFiles read beneath a directory.
type extraTree struct {
	// files are the paths it lists, under the directory as named.
	files []string
	// unread maps a listed path the key folds a marker for instead of its
	// bytes to that marker: unreadableSentinel for a path that vanished, the
	// link marker for a link it does not follow.
	unread map[string]string
	// reached are the real directories a followed link led to, outside the
	// directory as named: a write there moves what the digest reads.
	reached []string
}

// linkMarker is what a link to a directory the key does not follow folds:
// one that leads back to a directory the walk is inside, or outside the
// workspace, keys by where it leads.
const linkMarker = "__link__"

// extraTreeFiles returns the files beneath the directory dir an extra-file
// declaration reads, in walk order: every file but one wsproto.IsNamedOnlyInput
// reports.
//
// A link to a directory holds what the directory holds: its files are listed
// under the link's path, each link walked on its own, so two links to one
// directory both key its files. A link to a directory that holds the link or
// a directory the walk is inside, to one outside workspaceRoot when it is
// set, or past maxFollowed links, keys by where it leads (linkMarker). A path that vanished during the walk, the
// directory itself included, keys as unreadable without a read. A socket,
// pipe or device holds no content and is left out (holdsContent). Any other
// error reading the tree is returned with the path.
func extraTreeFiles(dir, workspaceRoot string) (extraTree, error) {
	var tree extraTree
	mark := func(path, marker string) {
		if tree.unread == nil {
			tree.unread = map[string]string{}
		}
		tree.unread[path] = marker
		tree.files = append(tree.files, path)
	}
	within := func(parent, child string) bool {
		rel, err := filepath.Rel(parent, child)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	root := workspaceRoot
	if real, err := filepath.EvalSymlinks(workspaceRoot); err == nil {
		root = real
	}
	// followed bounds the links one digest follows: directories that link to
	// one another would otherwise be walked once per path through them.
	const maxFollowed = 256
	followed := 0
	var walk func(shown string, ancestors []string) error
	walk = func(shown string, ancestors []string) error {
		real, err := filepath.EvalSymlinks(shown)
		if err != nil {
			if absent(err) {
				mark(shown, unreadableSentinel)
				return nil
			}
			// A host that cannot resolve the path walks it as named, and
			// the walk reports what it cannot read.
			real = filepath.Clean(shown)
		}
		if real != filepath.Clean(shown) {
			tree.reached = append(tree.reached, real)
		}
		ancestors = append(slices.Clip(ancestors), real)
		return filepath.WalkDir(real, func(path string, d os.DirEntry, walkErr error) error {
			rel, err := filepath.Rel(real, path)
			if err != nil {
				rel = path
			}
			listed := filepath.Join(shown, rel)
			if walkErr != nil {
				if absent(walkErr) {
					mark(listed, unreadableSentinel)
					return nil
				}
				return fmt.Errorf("read the key input %s: %w", listed, walkErr)
			}
			if d.IsDir() || wsproto.IsNamedOnlyInput(path) {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				if target, err := filepath.EvalSymlinks(path); err == nil {
					if info, err := os.Stat(target); err == nil && info.IsDir() {
						// A link that leads to a directory the walk is inside, or
						// that holds one, or out of the workspace, keys by where
						// it leads, relative to the workspace and in slash form
						// when inside it, so one checkout keys as another.
						loops := within(target, filepath.Dir(path)) || slices.ContainsFunc(ancestors, func(a string) bool { return within(target, a) })
						if loops || (workspaceRoot != "" && !within(root, target)) || followed >= maxFollowed {
							where := target
							if workspaceRoot != "" && within(root, target) {
								where, _ = filepath.Rel(root, target)
							} else if link, err := os.Readlink(path); err == nil {
								where = link
							}
							mark(listed, linkMarker+filepath.ToSlash(where))
							return nil
						}
						followed++
						return walk(listed, ancestors)
					}
				}
			}
			if info, err := d.Info(); err == nil && !holdsContent(path, info) {
				return nil
			}
			tree.files = append(tree.files, listed)
			return nil
		})
	}
	err := walk(dir, nil)
	return tree, err
}

// SelectsPath reports whether the project-side input patterns select one named
// path, without touching the filesystem. rel is the path in the form
// filepath.Rel produces against the project root, so a keyed file OUTSIDE that
// root keeps its "../" prefix exactly as collectFiles sees it.
//
// It answers "is this file a cache-key input?" for a caller that owns a file
// whose content must never be answered from cache — a recorded verdict, a
// committed baseline — and wants to assert that in a test rather than trust a
// hand-maintained pattern list. It shares the protocol's file-pattern grammar
// with collectFiles so the answer cannot drift from the selection it describes,
// and all three now delegate to the protocol's one pattern grammar, which
// --impacted reads the same declaration through.
func SelectsPath(rel string, patterns []string) bool {
	return wsproto.SelectsPath(rel, patterns)
}

// HasMatchingFiles reports whether the project-side input patterns select at
// least one input. Batch dispatch uses this as a conservative guard:
// many tools report an unmatched project only when it runs alone, so folding
// an empty root into a non-empty group could hide that project's failure.
// expander expands the input selectors patterns name.
func HasMatchingFiles(dir string, patterns []string, expander InputExpander) (bool, error) {
	for _, pattern := range patterns {
		if _, gitCandidate := wsproto.GitFilePattern(pattern); gitCandidate {
			files, err := collectFiles(dir, patterns, expander)
			return len(files) > 0, err
		}
	}
	hasSelector := namesInputSelector(patterns)
	includes, excludes := wsproto.SplitFilePatterns(patterns)
	if hasSelector {
		ordinary := includes[:0:0]
		for _, pattern := range includes {
			if !extensionproto.NamesInputSelector(pattern) {
				ordinary = append(ordinary, pattern)
			}
		}
		includes = ordinary
		if len(includes) == 0 {
			files, err := collectFiles(dir, patterns, expander)
			return len(files) > 0, err
		}
	}
	matched := false
	err := filepath.WalkDir(dir, func(filePath string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() {
			if filePath == dir {
				return nil
			}
			switch entry.Name() {
			case "node_modules", ".git", ".putnami", "out", "dist", "vendor":
				return filepath.SkipDir
			}
			if strings.HasPrefix(entry.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(entry.Name(), ".") {
			return nil
		}
		rel, relErr := filepath.Rel(dir, filePath)
		if relErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		// SelectsPath matches these includes as collectOrdinaryFiles does,
		// and leaves out a file only a pattern that names it selects, as
		// collectDefaultFiles does when there is no include.
		if len(includes) > 0 && !wsproto.SelectsPath(rel, includes) {
			return nil
		}
		if len(includes) == 0 && wsproto.IsNamedOnlyInput(rel) {
			return nil
		}
		if wsproto.MatchesAnyFilePattern(rel, excludes) {
			return nil
		}
		matched = true
		return filepath.SkipAll
	})
	if err != nil {
		return false, err
	}
	if hasSelector && !matched {
		files, collectErr := collectFiles(dir, patterns, expander)
		return len(files) > 0, collectErr
	}
	return matched, nil
}

// InputRegion bounds where the files one input digest reads can lie: every
// file is at or under one of its roots, or the region is unbounded and reaches
// every path. It is what lets a write drop exactly the memoized digests it can
// move (CacheManager.InvalidateFileHashesUnder).
//
// Regions are compared lexically on absolute, cleaned, slash-separated paths
// with case folded, the way declared-output ownership is compared: two
// spellings that alias on a case-insensitive filesystem overlap, and on a
// case-sensitive one the comparison only reports an overlap too many. A bound
// that cannot be decided from the patterns alone is unbounded, so between
// paths as written an overlap can be reported too often but is never missed.
//
// A root that reaches another path through a symbolic link on it also bounds
// the region at the path the link leads to (linkTarget), so a read through a
// link and a write to its target overlap, and so do a write through a link and
// a read of its target. The link is followed as the region is built: a link a
// task adds, retargets or removes later is seen by the regions built after it.
// A link below a root, which only a listing of the files finds, is not
// followed.
type InputRegion struct {
	// roots holds the comparison form of each root as written, then of each
	// root's link target that differs from it; spelled counts the former.
	roots     []string
	spelled   int
	unbounded bool
	// nonCandidates, when set, is the part of the region where the digest
	// reads files that are not Git candidates: the region of its includes
	// other than "git:" patterns, empty when every include is one. The rest
	// of the region holds Git candidates only, which a write under a
	// directory Git excludes as a whole neither adds, removes nor changes
	// (CacheManager.SetCandidateExclusion). Nil, the whole region may hold
	// files that are not candidates.
	nonCandidates *InputRegion
}

// globMetacharacters make a path segment a glob for path.Match and
// filepath.Match. A backslash escapes one on a POSIX host, so a segment holding
// one is not static either.
const globMetacharacters = `*?[\`

// FileInputRegion is the region of the files collectFiles selects under dir
// with patterns, decided from the patterns and the links on their roots, so it
// also covers a file a write may add there later:
//   - no pattern selects the whole tree under dir;
//   - an exclusion only removes files, so it narrows nothing;
//   - an input selector lists files inside dir, which an extension's answer
//     cannot leave;
//   - an ordinary pattern selects under its static prefix, the leading
//     segments that hold no glob metacharacter, resolved the way the collector
//     joins it to dir: before its first "**" for a recursive pattern, and as a
//     whole for any other, ".." segments included;
//   - a "git:" pattern matches candidate paths relative to dir, where "*" and
//     "**" also match ".." segments, so it is bounded only when its static
//     prefix names a segment other than ".." or ".".
//
// When an include is a "git:" pattern, the region also records the part its
// other includes bound (InputRegion.nonCandidates): every file outside that
// part is a Git candidate.
func FileInputRegion(dir string, patterns []string) InputRegion {
	if len(patterns) == 0 {
		return PathsRegion([]string{dir})
	}
	includes, _ := wsproto.SplitFilePatterns(patterns)
	var all, others []string
	allBounded, othersBounded, git := true, true, false
	for _, pattern := range includes {
		_, candidates := wsproto.GitFilePattern(pattern)
		git = git || candidates
		root, bounded := patternRoot(dir, pattern)
		allBounded = allBounded && bounded
		if !candidates {
			othersBounded = othersBounded && bounded
			others = append(others, root)
		}
		all = append(all, root)
	}
	region := InputRegion{unbounded: true}
	if allBounded {
		region = PathsRegion(all)
	}
	if git {
		nonCandidates := InputRegion{unbounded: true}
		if othersBounded {
			nonCandidates = PathsRegion(others)
		}
		region.nonCandidates = &nonCandidates
	}
	return region
}

// PathsRegion is the region of the named paths and everything beneath them: the
// files an extra-file declaration hashes, or the outputs a task writes. A path
// that leads elsewhere through a link also bounds it at its link target.
func PathsRegion(paths []string) InputRegion {
	region := InputRegion{roots: make([]string, 0, len(paths))}
	var linked []string
	for _, p := range paths {
		root := regionPath(p)
		region.roots = append(region.roots, root)
		absolute, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		if target := regionPath(linkTarget(absolute)); target != root {
			linked = append(linked, target)
		}
	}
	region.spelled = len(region.roots)
	region.roots = append(region.roots, linked...)
	return region
}

// Overlaps reports whether a file can lie in both regions: one is unbounded and
// the other holds a path, or a root or link target of one is at or under a
// root or link target of the other.
func (r InputRegion) Overlaps(other InputRegion) bool {
	if r.unbounded || other.unbounded {
		return (r.unbounded || len(r.roots) > 0) && (other.unbounded || len(other.roots) > 0)
	}
	for _, a := range r.roots {
		for _, b := range other.roots {
			if rootsOverlap(a, b) {
				return true
			}
		}
	}
	return false
}

// Within reports whether every file the region holds lies at or under dir,
// through any link on its roots: it is bounded, and each root and link target
// is dir or below it, or below the path a link on dir leads to, as /var leads
// to /private/var on macOS.
func (r InputRegion) Within(dir string) bool {
	if r.unbounded {
		return false
	}
	under := func(root, d string) bool {
		return strings.HasPrefix(root, d) && (len(root) == len(d) || strings.HasSuffix(d, "/") || root[len(d)] == '/')
	}
	d, target := regionPath(dir), ""
	for _, root := range r.roots {
		if under(root, d) {
			continue
		}
		if target == "" {
			target = d
			if absolute, err := filepath.Abs(dir); err == nil {
				target = regionPath(linkTarget(absolute))
			}
		}
		if target == d || !under(root, target) {
			return false
		}
	}
	return true
}

// OverlapsAsSpelled is Overlaps between the roots as written, before any link
// on them is followed. Where Overlaps holds and OverlapsAsSpelled does not, a
// file lies in both regions only under two names, one of them through a link.
func (r InputRegion) OverlapsAsSpelled(other InputRegion) bool {
	if r.unbounded || other.unbounded {
		return r.Overlaps(other)
	}
	return InputRegion{roots: r.roots[:r.spelled]}.Overlaps(InputRegion{roots: other.roots[:other.spelled]})
}

// RegionIndex names, among many owned regions, the owners whose region
// overlaps a given one without comparing it against every owner: the ancestors
// of a root are looked up by name, and its descendants by a range of the sorted
// roots. The zero value is an empty index. An index sorts itself on its first
// query, so one index is queried from one goroutine.
type RegionIndex struct {
	owners     map[string][]string
	roots      []string
	everywhere []string
	sorted     bool
}

// Add records that owner's region includes region.
func (x *RegionIndex) Add(owner string, region InputRegion) {
	if region.unbounded {
		x.everywhere = append(x.everywhere, owner)
		return
	}
	if x.owners == nil {
		x.owners = make(map[string][]string)
	}
	for _, root := range region.roots {
		if _, known := x.owners[root]; !known {
			x.roots = append(x.roots, root)
			x.sorted = false
		}
		x.owners[root] = append(x.owners[root], owner)
	}
}

// Overlapping returns, sorted and once each, every owner whose region overlaps
// one of regions.
func (x *RegionIndex) Overlapping(regions ...InputRegion) []string {
	if !x.sorted {
		sort.Strings(x.roots)
		x.sorted = true
	}
	found := make(map[string]bool)
	add := func(owners []string) {
		for _, owner := range owners {
			found[owner] = true
		}
	}
	for _, region := range regions {
		if !region.unbounded && len(region.roots) == 0 {
			continue
		}
		add(x.everywhere)
		if region.unbounded {
			for _, owners := range x.owners {
				add(owners)
			}
			continue
		}
		for _, root := range region.roots {
			// The root and every path it lies under. Each separator boundary is
			// named without and with its separator, so a filesystem or drive root
			// ("/", "c:/") is named too.
			add(x.owners[root])
			for i := len(root) - 1; i >= 0; i-- {
				if root[i] == '/' {
					add(x.owners[root[:i]])
					add(x.owners[root[:i+1]])
				}
			}
			// Every root strictly beneath it.
			prefix := strings.TrimSuffix(root, "/") + "/"
			for i := sort.SearchStrings(x.roots, prefix); i < len(x.roots) && strings.HasPrefix(x.roots[i], prefix); i++ {
				add(x.owners[x.roots[i]])
			}
		}
	}
	if len(found) == 0 {
		return nil
	}
	owners := make([]string, 0, len(found))
	for owner := range found {
		owners = append(owners, owner)
	}
	sort.Strings(owners)
	return owners
}

// patternRoot returns the directory or file under which every file one include
// pattern selects lies, and false when no such bound follows from the pattern.
func patternRoot(dir, pattern string) (string, bool) {
	if inner, git := wsproto.GitFilePattern(pattern); git {
		return gitPatternRoot(dir, inner)
	}
	if extensionproto.NamesInputSelector(pattern) {
		return dir, true
	}
	if before, _, recursive := strings.Cut(filepath.ToSlash(pattern), "**"); recursive {
		// globDoubleStar walks the directory named before the first "**".
		prefix := strings.Trim(strings.TrimSuffix(before, "/"), "/")
		return staticPrefix(filepath.Join(dir, filepath.FromSlash(prefix))), true
	}
	// filepath.Glob receives the joined, cleaned pattern.
	return staticPrefix(filepath.Join(dir, pattern)), true
}

// gitPatternRoot bounds a Git candidate pattern. A candidate path is relative
// to dir and clean, so its only ".." segments lead it; a static segment other
// than ".." anchors every match beneath the static prefix.
func gitPatternRoot(dir, pattern string) (string, bool) {
	slashed := strings.TrimPrefix(filepath.ToSlash(pattern), "./")
	segments := strings.Split(slashed, "/")
	anchored := false
	for i, segment := range segments {
		if strings.ContainsAny(segment, globMetacharacters) {
			if !anchored {
				return "", false
			}
			return filepath.Join(dir, filepath.FromSlash(strings.Join(segments[:i], "/"))), true
		}
		if segment != ".." && segment != "." && segment != "" {
			anchored = true
		}
	}
	return filepath.Join(dir, filepath.FromSlash(slashed)), true
}

// staticPrefix returns the leading segments of p that hold no glob
// metacharacter: the directory every match of the glob p lies under, or p
// itself when p names one path.
func staticPrefix(p string) string {
	segments := strings.Split(filepath.ToSlash(p), "/")
	for i, segment := range segments {
		if strings.ContainsAny(segment, globMetacharacters) {
			prefix := filepath.FromSlash(strings.Join(segments[:i], "/"))
			if prefix == filepath.VolumeName(prefix) {
				// Only the filesystem root, or a drive's, is left.
				prefix += string(filepath.Separator)
			}
			return prefix
		}
	}
	return p
}

// maxLinkHops bounds how many symbolic links linkTarget follows on one path.
const maxLinkHops = 255

// linkTarget returns the path the absolute, clean path p leads to once every
// symbolic link on it is followed, the way the operating system resolves it:
// an existing segment that is a link, a dangling one included, is replaced by
// its target, and the segments from the first one that does not exist or
// cannot be read are kept as written. It returns p when a link cannot be read
// or the links loop.
func linkTarget(p string) string {
	isSeparator := func(r rune) bool { return r < 0x80 && os.IsPathSeparator(uint8(r)) }
	volume := filepath.VolumeName(p)
	current := volume + string(filepath.Separator)
	pending := strings.FieldsFunc(p[len(volume):], isSeparator)
	for hops := 0; len(pending) > 0; {
		segment := pending[0]
		pending = pending[1:]
		if segment == "." {
			continue
		}
		if segment == ".." {
			current = filepath.Dir(current)
			continue
		}
		next := filepath.Join(current, segment)
		info, err := os.Lstat(next)
		if err != nil {
			return filepath.Join(append([]string{next}, pending...)...)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			current = next
			continue
		}
		hops++
		link, err := os.Readlink(next)
		if err != nil || hops > maxLinkHops {
			return p
		}
		if filepath.IsAbs(link) {
			volume = filepath.VolumeName(link)
			current = volume + string(filepath.Separator)
			link = link[len(volume):]
		}
		pending = append(strings.FieldsFunc(link, isSeparator), pending...)
	}
	return current
}

// regionPath is the comparison form of a path: absolute, cleaned, in slash
// form, with case folded.
func regionPath(p string) string {
	if absolute, err := filepath.Abs(p); err == nil {
		p = absolute
	}
	return strings.ToLower(filepath.ToSlash(filepath.Clean(p)))
}

// rootsOverlap reports whether one comparison-form root is at or under the
// other.
func rootsOverlap(a, b string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	if !strings.HasPrefix(b, a) {
		return false
	}
	return len(b) == len(a) || strings.HasSuffix(a, "/") || b[len(a)] == '/'
}

// unreadableSentinel is the byte string a selected file that vanished before
// its read contributes to a hash in place of its content digest. Both hashing
// entry points (hashFiles for keyed project inputs, hashFileBytes for
// extra-file assets) share it so they cannot drift apart: such a file must
// hash differently from one that is absent and from any real content,
// whichever path folded it in.
const unreadableSentinel = "__unreadable__"

// hashFiles computes a SHA-256 hash of file contents matching glob patterns.
//
// Reading the file bytes off disk dominates the cost, so the per-file content
// digests are computed concurrently with a bounded worker pool and then folded
// into the final hash in sorted-path order. collectFiles already returns files
// sorted by path, so the fold order — and therefore the resulting hash — stays
// deterministic regardless of the order workers finish in.
//
// A file that collectFiles selected and that vanished before a worker read
// it contributes its relative path plus unreadableSentinel: a concurrent
// writer removed it, as an editor's atomic-save rename does, and the key
// differs from both the tree with the file and the tree without it, so an
// entry built without the file is never served for a tree that has it. A file
// whose read fails for any other reason, such as a permission or an I/O
// error, fails the hash with its path and the error (unreadFiles): a key that
// folded a sentinel for it would key bytes nobody read, forever for a
// permission that never changes. A file an input selector expanded to must be
// read: one that vanished makes its list stale, and one that cannot be read
// is an invalid selection.
//
// expander expands the input selectors patterns name.
func hashFiles(dir string, patterns []string, expander InputExpander, scope ProjectConfigScope) (string, error) {
	return hashFilesWith(nil, dir, patterns, expander, scope)
}

// hashFilesWith is hashFiles, listing a whole work tree's candidate cut from
// cut when it reads one (collectGitFilesWith).
func hashFilesWith(cut CandidateSource, dir string, patterns []string, expander InputExpander, scope ProjectConfigScope) (string, error) {
	hash, _, err := collectAndHashFiles(cut, dir, patterns, expander, scope, RootShareScope{})
	return hash, err
}

// witnessedHashFiles is hashFilesWith with the witness of what the digest read
// (newSelectionWitness), nil when the names of its files alone do not decide
// its selection.
func witnessedHashFiles(cut CandidateSource, dir string, patterns []string, expander InputExpander, scope ProjectConfigScope) (string, *selectionWitness, error) {
	return witnessedSharedHashFiles(cut, dir, patterns, expander, scope, RootShareScope{})
}

// witnessedSharedHashFiles is witnessedHashFiles with the root files shares
// names read by its project's share (RootShareScope).
func witnessedSharedHashFiles(cut CandidateSource, dir string, patterns []string, expander InputExpander, scope ProjectConfigScope, shares RootShareScope) (string, *selectionWitness, error) {
	hash, collected, err := collectAndHashFiles(cut, dir, patterns, expander, scope, shares)
	if err != nil {
		return "", nil, err
	}
	// What the input record witnesses: every file the collection selected
	// and every path it read to select them. An input selector
	// leaves none: its files come from an answer.
	record := &recordWitness{
		dir: collected.dir, listed: collected.facts.listed, unlisted: collected.facts.unlisted,
		absent: collected.facts.absent,
	}
	// The collection may read the directory the digest is keyed by through
	// a link; the links of both are witnessed (recordInputDigest).
	if absolute, err := filepath.Abs(dir); err == nil {
		record.keyDir = filepath.Clean(absolute)
	} else {
		record = nil
	}
	if record != nil {
		record.cutWitness = collected.facts.cutWitness
		includes, excludes := wsproto.SplitFilePatterns(patterns)
		record.excludes = excludes
		for _, include := range includes {
			_, git := wsproto.GitFilePattern(include)
			record.candidates = record.candidates || git
			record.ordinary = record.ordinary || !git
		}
		record.bases = collected.facts.bases
		for _, file := range collected.files {
			record.selected = append(record.selected, file.path)
		}
	}
	if collected.facts.matchedLink {
		// A write where the link leads, which may lie outside the digest's
		// region, can move it unseen: the digest is not memoized.
		return hash, &selectionWitness{unmemoized: true, record: record}, nil
	}
	witness := newSelectionWitness(collected.dir, patterns, collected.files, collected.facts)
	if witness == nil {
		return hash, &selectionWitness{recordOnly: true, record: record}, nil
	}
	witness.record = record
	return hash, witness, nil
}

// recordWitness is what the input record keeps beside a collected digest:
// the files it selected and the paths it read to select them.
type recordWitness struct {
	// dir is the directory the collection read; keyDir the one the digest
	// is keyed by, the same but where a link leads elsewhere.
	dir      string
	keyDir   string
	selected []string
	// listed holds each directory the collection listed and each path it
	// looked up; unlisted says the collection could not name them.
	listed   []string
	unlisted bool
	// absent holds the selected Git candidates absent from the work tree,
	// relative to dir; cutWitness the witness of the cut they were listed
	// from, nil when Git listed it.
	absent     []string
	cutWitness []string
	// candidates and ordinary say whether a Git candidate pattern and an
	// ordinary one select files.
	candidates, ordinary bool
	// bases holds the basis of each input selector's answer.
	bases []wsproto.InputBasis
	// excludes are the exclusions of the patterns: a directory one excludes
	// as a whole holds nothing the digest selects.
	excludes []string
}

// collectedFiles is the directory a digest collected its files under and the
// files it selected.
type collectedFiles struct {
	dir   string
	files []fileEntry
	facts collectionFacts
}

// collectAndHashFiles is hashFilesWith, also returning what it collected,
// with the root files shares names read by its project's share.
func collectAndHashFiles(cut CandidateSource, dir string, patterns []string, expander InputExpander, scope ProjectConfigScope, shares RootShareScope) (string, collectedFiles, error) {
	projectDir := dir
	dir, err := gitInputDirectory(dir, patterns)
	if err != nil {
		return "", collectedFiles{}, err
	}
	var reading *rootShareReading
	if shares.Active() {
		reading = &rootShareReading{scope: shares, dir: dir}
	}
	var files []fileEntry
	var facts collectionFacts
	var digests [][]byte
	for attempt := 1; ; attempt++ {
		files, facts, err = collectFilesWith(cut, dir, patterns, expander)
		if err != nil {
			return "", collectedFiles{}, err
		}
		beforeKeyRead(files)
		digests = hashFileContents(files, scope, projectDir, reading)
		again, err := unreadFiles(files, digests, attempt == selectorExpansionAttempts)
		if err != nil {
			return "", collectedFiles{}, err
		}
		if !again {
			break
		}
	}

	h := sha256.New()
	for i, f := range files {
		rel, _ := filepath.Rel(dir, f.path)
		writeField(h, filepath.ToSlash(rel))
		if digests[i] == nil {
			// Unreadable, per fileContentDigest — including the .gen stamp path,
			// whose versionStampDigest returns nil on the same failures and
			// reaches this same fold, so it needs no sentinel of its own.
			h.Write([]byte(unreadableSentinel))
		} else {
			h.Write(digests[i])
		}
		h.Write([]byte{0})
	}

	return hex.EncodeToString(h.Sum(nil)), collectedFiles{dir: dir, files: files, facts: facts}, nil
}

// beforeKeyRead runs between a collection and the read of its files: a test
// removes a listed file there, as a concurrent writer does.
var beforeKeyRead = func([]fileEntry) {}

// unreadFiles judges the files of a collection whose digest is nil, those
// hashFileContents could not read, and reports whether to collect again.
//
// A file an ordinary or Git pattern selected that vanished between its
// listing and its read keys as unreadable (unreadableSentinel): a concurrent
// writer removed it, as an editor's save through a rename does. A file an input
// selector listed must be read: its vanishing makes the list stale, so the
// collection runs again, and one still gone at the last attempt is an invalid
// selection. A file whose read fails for any other reason fails the digest
// with its path and the error, and so does a read that failed once and then
// succeeded, at the last attempt: the bytes the digest saw are unknown.
func unreadFiles(files []fileEntry, digests [][]byte, last bool) (bool, error) {
	for i, file := range files {
		if digests[i] != nil {
			continue
		}
		if file.vanished {
			continue
		}
		err := readError(file)
		// A listed file replaced by a directory before its read vanished too.
		vanished := absent(err) || errors.Is(err, syscall.EISDIR)
		if vanished && !file.exact {
			continue
		}
		if (vanished || err == nil) && !last {
			return true, nil
		}
		if err == nil {
			err = errors.New("a read failed and then succeeded, so the bytes the key read are unknown")
		}
		if file.exact {
			return false, fmt.Errorf("%w: cannot read %s: %w", ErrInputSelector, file.path, err)
		}
		return false, fmt.Errorf("read the key input %s: %w", file.path, err)
	}
	return false, nil
}

// readError reads file as its digest does, and returns why it cannot, or nil
// when it now can: a Git candidate link reads its target text, any other
// file its bytes.
func readError(file fileEntry) error {
	if file.gitCandidate && file.info != nil && file.info.Mode()&os.ModeSymlink != 0 {
		_, err := os.Readlink(file.path)
		return err
	}
	input, err := os.Open(file.path) //nolint:gosec // an input path the collector selected
	if err != nil {
		return err
	}
	defer input.Close() //nolint:errcheck // read-only handle
	// Opening a directory succeeds; a listed file that became one, or a link
	// to one, reads as a directory, on every host.
	if info, err := input.Stat(); err == nil && info.IsDir() {
		return syscall.EISDIR
	}
	_, err = io.Copy(io.Discard, input)
	return err
}

// hashFileContents returns the SHA-256 digest of each file's bytes, indexed to
// line up with files. An unreadable file yields a nil digest so the caller can
// fold in the unreadable sentinel for it. The work is spread over a bounded
// pool of workers, each reusing a copy buffer to keep syscall count and
// allocations down. A root file shares names, selected by an ordinary
// pattern, yields what its project's share folds instead (rootShareReading);
// nil shares read every file as before.
func hashFileContents(files []fileEntry, scope ProjectConfigScope, projectDir string, shares *rootShareReading) [][]byte {
	// The scope says which option blocks THIS job's extension reads in its own
	// project's config and in a closure member's. A config a project declares
	// ACROSS its root — `options.test.filePatterns: ["../../**/putnami.json"]`
	// — is read by the job as a whole document, typically by a test asserting
	// over every block of it, so it is hashed whole. A relative path is inside
	// by construction. A config a glob swept up is read as text wherever it
	// lives, so it is hashed verbatim.
	scopeFor := func(file fileEntry) ProjectConfigScope {
		path := file.path
		if file.sweptByGlob {
			return ProjectConfigScope{Verbatim: true}
		}
		if projectDir == "" || !filepath.IsAbs(path) {
			return scope
		}
		rel, err := filepath.Rel(projectDir, path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return scope.WholeDocuments()
		}
		return scope
	}
	digests := make([][]byte, len(files))
	if len(files) == 0 {
		return digests
	}

	workers := runtime.GOMAXPROCS(0)
	if workers > len(files) {
		workers = len(files)
	}

	indexes := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 128*1024)
			for i := range indexes {
				if files[i].vanished {
					continue
				}
				pinned, lock := pinnedFile(scope.UnpinnedRoot, files[i].path)
				if files[i].exact {
					digests[i] = indexedDigest(files[i].path, rawContentVariant, func() []byte {
						return rawContentDigest(files[i].path, buf)
					})
				} else if pinned && files[i].gitCandidate && files[i].info != nil && files[i].info.Mode().IsRegular() {
					mode := string(sourcebinding.FileMode(files[i].info.Mode(), files[i].indexMode, sourcebinding.HostStatsExecBit))
					digests[i] = unpinnedDigest(files[i], mode, lock)
				} else if pinned && !files[i].gitCandidate {
					digests[i] = unpinnedDigest(files[i], "", lock)
				} else if files[i].gitCandidate {
					digests[i] = gitCandidateDigest(files[i], buf, sourcebinding.HostStatsExecBit)
				} else if digest, shared := shares.digest(files[i].path, buf); shared {
					digests[i] = digest
				} else {
					digests[i] = fileContentDigest(files[i].path, buf, scopeFor(files[i]))
				}
			}
		}()
	}
	for i := range files {
		indexes <- i
	}
	close(indexes)
	wg.Wait()

	return digests
}

// fileContentDigest returns the SHA-256 digest of the file at path, or nil if
// it cannot be opened or read. buf is reused across files within a worker to
// cut the syscall count relative to io.Copy's default chunking.
func fileContentDigest(path string, buf []byte, scope ProjectConfigScope) []byte {
	if isVersionStamp(path) {
		return indexedDigest(path, versionStampTreeVariant, func() []byte {
			return VersionStampDigest(path, VersionStampNonTreeFields)
		})
	}
	if isProjectConfig(path) {
		return indexedDigest(path, projectConfigVariant(scope), func() []byte {
			return projectConfigDigest(path, scope)
		})
	}
	return indexedDigest(path, rawContentVariant, func() []byte {
		return rawContentDigest(path, buf)
	})
}

// versionStampTreeVariant is the fileindex variant of a build stamp's digest
// without the fields that do not describe the tree.
const versionStampTreeVariant = "version-stamp\x00tree"

// gitFileVariantPrefix opens the fileindex variant of a Git candidate's
// digest; the file mode Git records for it follows.
const gitFileVariantPrefix = "git-file\x00"

// rawContentVariant is the fileindex variant of a file's raw SHA-256, which
// the workspace snapshot shares.
const rawContentVariant = fileindex.RawContent

// errUnreadable is what indexedDigest hands the index for a file its reading
// could not digest: an unreadable file records nothing.
var errUnreadable = errors.New("store: unreadable input")

// indexedDigest answers the digest compute reads from path through the
// machine-local file index (internal/fileindex): a file whose stat is the one
// recorded with its digest under variant is not read again. variant names how
// compute reads the file. A nil answer, an unreadable file, is never recorded.
func indexedDigest(path, variant string, compute func() []byte) []byte {
	digest, _ := fileindex.Digest(path, variant, func() ([]byte, error) {
		if digest := compute(); digest != nil {
			return digest, nil
		}
		return nil, errUnreadable
	})
	return digest
}

// projectConfigVariant is the fileindex variant of a project config read
// under scope: the decoded projection depends on every field of the scope.
func projectConfigVariant(scope ProjectConfigScope) string {
	var b strings.Builder
	b.WriteString("project-config\x00")
	if scope.Verbatim {
		b.WriteString("verbatim")
	}
	for _, layer := range scope.ExtensionLayers {
		b.WriteString("\x00layer\x00")
		b.WriteString(layer)
	}
	for _, namespace := range scope.ForeignNamespaces {
		b.WriteString("\x00foreign\x00")
		b.WriteString(namespace)
	}
	return b.String()
}

// rawContentDigest is the SHA-256 of the bytes of the file at path, or nil
// when it cannot be opened or read.
func rawContentDigest(path string, buf []byte) []byte {
	file, err := os.Open(path) //nolint:gosec // an input path the collector selected
	if err != nil {
		return nil
	}
	defer file.Close() //nolint:errcheck // read-only handle

	h := sha256.New()
	if _, err := io.CopyBuffer(h, file, buf); err != nil {
		return nil
	}
	return h.Sum(nil)
}

// versionStampFieldBuildTime is the field of the .gen/version.json stamp that
// describes the invocation rather than the tree it was taken from.
const versionStampFieldBuildTime = "buildTime"

// versionStampInvocationFields are the stamp fields that change between two
// invocations over one commit. Both stamp digests leave them out.
var versionStampInvocationFields = []string{versionStampFieldBuildTime}

// VersionStampInvocationFields are the stamp fields a generate asset's digest
// leaves out (VersionStampDigest): those that change between two invocations
// over one commit.
var VersionStampInvocationFields = slices.Clone(versionStampInvocationFields)

// VersionStampNonTreeFields are every top-level stamp field a file-pattern input
// leaves out of its digest, because none of them describes the tree:
//   - buildTime names the invocation that first stamped the identity.
//   - sha, suffix, version, branch and isDirty name the commit.
//   - image, image_digest and publish name a publication of that commit. A
//     publish merges them into the stamp, and the scheduler carries them into
//     the stamp of the next commit.
var VersionStampNonTreeFields = []string{
	versionStampFieldBuildTime,
	"sha", "suffix", "version", "branch", "isDirty",
	"image", "image_digest", "publish",
}

// VersionStampRestampedFields are the stamp fields the scheduler owns and
// writes again after a restore that replaces the project's stamp: its whole
// half of the document, the commit identity, the build time and the
// capability inventory, whose source bindings move with the project's files
// while a key that does not read them stays put. A restore whose destination
// holds the entry's stamp but for them is held (destinationFileDigest): the
// re-stamp settles them either way, and the fields other writers merged are
// still compared. The scheduler's versionStampOwnedFields must name the same
// set (TestVersionStampOwnedFieldsMatchVersionInfo).
var VersionStampRestampedFields = []string{
	versionStampFieldBuildTime, "sha", "suffix", "version", "branch", "isDirty",
	"name", "capabilityRoot", "capabilityPackages",
}

// versionStampRestampedVariant is the fileindex variant of a build stamp's
// digest without VersionStampRestampedFields.
const versionStampRestampedVariant = "version-stamp\x00restamped"

// isVersionStamp reports whether path is a project's .gen/version.json — the
// build stamp the CLI writes for every planned project before jobs run.
func isVersionStamp(p string) bool {
	dir, file := filepath.Split(p)
	if file != "version.json" {
		return false
	}
	return filepath.Base(filepath.Clean(dir)) == ".gen"
}

// VersionStampDigest hashes the .gen/version.json stamp at path without its
// top-level fields named in dropped. Two stamps that differ only in those fields
// contribute the same digest.
//
// A file-pattern input drops VersionStampNonTreeFields (fileContentDigest), so a
// task whose input globs reach the stamp keys the same at two commits that share
// one tree, and at two invocations over one commit. The commit reaches such a
// key only through CacheKey.EmbeddedVersion, which a task opts into with
// cache.versionAware or a version-var parameter. Every other field stays hashed,
// whoever wrote it: name, capabilityRoot, capabilityPackages, contentHash, and
// any field another writer merges into the document.
//
// A generate asset drops versionStampInvocationFields only (hashFileBytes). The
// asset copies the stamp into the task's output, so its key keeps the commit and
// publication fields that copy carries.
func VersionStampDigest(path string, dropped []string) []byte {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	// A stamp that is not the JSON object we write is hashed verbatim: better a
	// spurious miss than silently ignoring a file we do not understand.
	var stamp map[string]any
	if json.Unmarshal(data, &stamp) != nil {
		return sum256(data)
	}
	for _, field := range dropped {
		delete(stamp, field)
	}
	// json.Marshal sorts map keys, so the normalized form is deterministic.
	normalized, err := json.Marshal(stamp)
	if err != nil {
		return sum256(data)
	}
	return sum256(normalized)
}

// isProjectConfig recognizes the project-config filename extension manifests
// declare as a config input. Per-task tuning is execution-only, so its JSON
// block needs a semantic digest instead of raw byte hashing whenever the file
// reaches a cache key.
func isProjectConfig(path string) bool {
	return filepath.Base(path) == wsproto.ConfigFilename
}

// ProjectConfigScope names the extension whose option layers a project config
// contributes to one task's cache key.
//
// A project config is a shared file: `options` holds one block per addressee,
// and the CLI's layer contract spells an extension's blocks `options.<ext>` and
// `options.<ext>:<command>`, where `<ext>` is the extension's canonical name
// (`@putnami/go`) or the workspace path reference a project declares it by
// (`/go/extension`). Those blocks are that extension's input and nobody else's,
// so hashing them into another extension's task key re-runs work for bytes the
// task cannot read.
//
// ExtensionLayers holds the hashing task's OWN spellings, and ForeignNamespaces
// the bare namespaces another extension declared. The digest keeps every other
// key — identity fields, command layers (`options.publish`), and any namespace
// it cannot positively attribute to a different extension. An empty scope keeps
// the whole file, so a caller that has no task in hand pays a wider key rather
// than a wrong one.
type ProjectConfigScope struct {
	ExtensionLayers []string
	// ForeignNamespaces are the bare `options.<name>` blocks another extension
	// DECLARED as its own (manifest `optionNamespaces`) and this one did not.
	// A namespace nobody declares, and one this extension declares too, is
	// absent from this list and stays in the key: the hasher drops a block only
	// when a manifest says who reads it and the answer is somebody else.
	ForeignNamespaces []string
	// Verbatim hashes every byte of a project config, as for any other file,
	// and ignores the two lists above. A task that rewrites its sources reads a
	// config as text: its edits depend on layout, on the tasks block, and on
	// every other extension's options, and a decoded projection hides exactly
	// the edits a formatter makes. The .gen/version.json build stamp keeps its
	// tree-only digest (versionStampDigest) in this mode too: the CLI writes
	// that file, not a task. A config read as a whole document — across the
	// project root, or through a workspace-relative pattern — drops the two
	// lists and keeps this field. A config a glob pattern selects is read
	// verbatim whatever the scope says (fileEntry.sweptByGlob).
	Verbatim bool
	// UnpinnedRoot is the workspace root of a task that declares
	// extensionPins none. Its putnami.workspace.json and putnami.lock.json are
	// read without their extension pins (withoutExtensionPins), whatever
	// pattern selects them, except a file an input selector lists, which keeps
	// its exact bytes. Empty keeps every byte. It holds in a Verbatim scope
	// too: the projection drops the pin values and keeps every other byte,
	// layout included, so a source-rewriting task that reads no pin still
	// keys every edit it could make to the text it reads.
	UnpinnedRoot string
}

// WholeDocuments is the scope of a config read as a whole document, through a
// workspace-relative pattern or across a project root: it keeps no option
// layer, and keeps how the task reads text and extension pins.
func (s ProjectConfigScope) WholeDocuments() ProjectConfigScope {
	return ProjectConfigScope{Verbatim: s.Verbatim, UnpinnedRoot: s.UnpinnedRoot}
}

// projectConfigDigest canonicalizes a project config after dropping its tasks
// block and the option layers that address a DIFFERENT extension. Every
// ProjectTaskTuning field is explicitly execution-only; hashing raw
// putnami.json bytes would otherwise re-key a task when an operator only
// changes CPU scheduling or a deadline, or when they change a deploy option
// belonging to an extension that never runs this task. A Verbatim scope hashes
// the raw bytes instead.
//
// Two shapes are left exactly as they are: JSON the decoder rejects is hashed
// raw, and an `options` member that is not an object keeps every byte. The
// hasher never reinterprets a shape it does not recognize, because dropping
// bytes on a guess is how a stale result gets served.
func projectConfigDigest(path string, scope ProjectConfigScope) []byte {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	if scope.Verbatim {
		// The tag keeps the two readings apart: a file whose bytes equal the
		// decoded view's canonical JSON still has a different verbatim digest.
		return sum256(append([]byte("project-config-bytes\x00"), data...))
	}

	var config map[string]any
	if json.Unmarshal(data, &config) != nil {
		return sum256(data)
	}
	delete(config, "tasks")
	scoped := len(scope.ExtensionLayers) > 0 || len(scope.ForeignNamespaces) > 0
	if options, ok := config["options"].(map[string]any); ok && scoped {
		for key := range options {
			// An extension layer is spelled as a package name (`@scope/name`) or
			// a workspace path reference (`/path/to/extension`), bare or with a
			// `:<command>` suffix. A bare name matches neither and is dropped
			// only when a manifest declared it for somebody else; a command
			// layer and an undeclared namespace stay in every key.
			if !strings.HasPrefix(key, "@") && !strings.HasPrefix(key, "/") {
				for _, foreign := range scope.ForeignNamespaces {
					if key == foreign {
						delete(options, key)
						break
					}
				}
				continue
			}
			owned := false
			for _, layer := range scope.ExtensionLayers {
				if key == layer || strings.HasPrefix(key, layer+":") {
					owned = true
					break
				}
			}
			if !owned {
				delete(options, key)
			}
		}
		// An options block emptied by the scope is dropped, so a project whose
		// only options address other extensions keys identically to one that
		// declares none: for this task the two configs say the same thing.
		if len(options) == 0 {
			delete(config, "options")
		}
	}
	normalized, err := json.Marshal(config)
	if err != nil {
		return sum256(data)
	}
	return sum256(normalized)
}

func sum256(data []byte) []byte {
	digest := sha256.Sum256(data)
	return digest[:]
}

// hashEnvVars computes a hash from the values of specified environment
// variables, read from env (the last entry of a name wins), or from this
// process's environment when env is nil.
func hashEnvVars(names []string, env []string) string {
	lookup := os.Getenv
	if env != nil {
		values := make(map[string]string, len(env))
		for _, kv := range env {
			if name, value, ok := strings.Cut(kv, "="); ok {
				values[name] = value
			}
		}
		lookup = func(name string) string { return values[name] }
	}
	sorted := make([]string, len(names))
	copy(sorted, names)
	sort.Strings(sorted)

	h := sha256.New()
	for _, name := range sorted {
		h.Write([]byte(name))
		h.Write([]byte("="))
		h.Write([]byte(lookup(name)))
		h.Write([]byte{0})
	}

	return hex.EncodeToString(h.Sum(nil))
}

// extraFilesDigest computes a hash from the contents of individual paths
// outside the project root (e.g., cross-project generate assets). A path may
// name a file or a directory: a directory is walked recursively so every file
// beneath it contributes its tree-relative path and content, and a missing path
// contributes a sentinel (hashPathContent).
//
// Each path is written under a name, then its content. A path under
// workspaceRoot is named by its workspace-relative slash form, so one asset
// tree hashes the same in every checkout directory and on every host
// separator. A path outside workspaceRoot, and every path when workspaceRoot is
// empty, is named as given. Paths fold in name order, then in path order, so
// the result does not depend on the order of paths.
//
// A path that cannot be read for another reason than its absence is the
// digest's error, naming the path: a key never folds a guess for bytes it
// could not read.
//
// It also returns the real directories a followed link led to, which the
// memo of the digest watches (lookupExtraFilesHash).
func extraFilesDigest(workspaceRoot string, paths []string) (string, []string, error) {
	type namedPath struct{ name, path string }
	named := make([]namedPath, len(paths))
	for i, p := range paths {
		named[i] = namedPath{name: p, path: p}
		if workspaceRoot == "" {
			continue
		}
		rel, err := filepath.Rel(workspaceRoot, p)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		named[i].name = filepath.ToSlash(rel)
	}
	sort.Slice(named, func(i, j int) bool {
		if named[i].name != named[j].name {
			return named[i].name < named[j].name
		}
		return named[i].path < named[j].path
	})

	h := sha256.New()
	var reached []string
	for _, entry := range named {
		h.Write([]byte(entry.name))
		h.Write([]byte{0})

		linked, err := hashPathContent(h, entry.path, workspaceRoot)
		if err != nil {
			return "", nil, err
		}
		reached = append(reached, linked...)

		h.Write([]byte{0})
	}

	return hex.EncodeToString(h.Sum(nil)), reached, nil
}

// hashPathContent folds the content of a single path into h. A regular file
// contributes its raw bytes; a directory contributes every file beneath it,
// each keyed by its directory-relative (forward-slash) path so additions,
// removals, and renames are all observed, folded in slash-form lexical order
// (slashPathLess) so the result does not depend on the host separator. Beneath
// a directory, a file wsproto.IsNamedOnlyInput reports contributes nothing
// (extraTreeFiles). A path that does not exist contributes the stable
// "__missing__" sentinel, so its absence stays distinguishable from an empty
// file. A path that cannot be read otherwise is the error, naming it. It
// returns the real directories a followed link led to (extraTreeFiles).
func hashPathContent(h hash.Hash, p, workspaceRoot string) ([]string, error) {
	info, err := os.Stat(p)
	if absent(err) {
		h.Write([]byte("__missing__"))
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the key input %s: %w", p, err)
	}
	if !info.IsDir() && !holdsContent(p, info) {
		// A socket, pipe or device holds no content: it keys as absent and
		// is not opened, which for a pipe would block.
		h.Write([]byte("__missing__"))
		return nil, nil
	}
	if !info.IsDir() {
		return nil, hashFileBytes(h, p)
	}

	tree, err := extraTreeFiles(p, workspaceRoot)
	if err != nil {
		return nil, err
	}
	files := tree.files
	sort.Slice(files, func(i, j int) bool { return slashPathLess(files[i], files[j], filepath.Separator) })
	for _, f := range files {
		rel, relErr := filepath.Rel(p, f)
		if relErr != nil {
			rel = f
		}
		writeField(h, filepath.ToSlash(rel))
		if marker, ok := tree.unread[f]; ok {
			h.Write([]byte(marker))
		} else if err := hashFileBytes(h, f); err != nil {
			return nil, err
		}
		h.Write([]byte{0})
	}
	return tree.reached, nil
}

// hashFileBytes folds a file's bytes into h. A file that a prior stat or walk
// listed and that vanished before its read contributes the stable
// unreadableSentinel, so the hash stays defined rather than silently treating
// it as empty or absent. Any other read error is returned, naming the file.
func hashFileBytes(h hash.Hash, p string) error {
	// foldVanished folds the sentinel when err says p no longer exists, and
	// returns err naming p otherwise. A nil err is a read that failed once
	// and succeeded when asked again: the bytes the digest saw are unknown.
	foldVanished := func(err error) error {
		if absent(err) || errors.Is(err, syscall.EISDIR) {
			h.Write([]byte(unreadableSentinel))
			return nil
		}
		if err == nil {
			err = errors.New("a read failed and then succeeded, so the bytes the key read are unknown")
		}
		return fmt.Errorf("read the key input %s: %w", p, err)
	}
	// A declared asset directory can carry another project's build stamp. The
	// asset copies it into the task's output, so it contributes everything but
	// the fields that change between invocations over one commit.
	if isVersionStamp(p) {
		digest := VersionStampDigest(p, versionStampInvocationFields)
		if digest == nil {
			_, err := os.ReadFile(p)
			return foldVanished(err)
		}
		h.Write(digest)
		return nil
	}

	file, err := os.Open(p)
	if err != nil {
		return foldVanished(err)
	}
	defer file.Close()
	// Opening a directory succeeds: a listed file that became one, or a link
	// to one, keys as unreadable before any byte is hashed.
	if info, err := file.Stat(); err == nil && info.IsDir() {
		return foldVanished(syscall.EISDIR)
	}
	// A read that fails midway leaves part of the file in h, which the
	// error discards with the digest.
	if _, err := io.Copy(h, file); err != nil {
		return fmt.Errorf("read the key input %s: %w", p, err)
	}
	return nil
}

// Extension pins in a task key.
//
// The workspace root's putnami.workspace.json pins an extension with the
// version constraint of its `extensions` entry, and putnami.lock.json pins the
// build with its `extensions` entry. Moving one pin rewrites one member of each
// file. A task whose input selects either file, by name, by a glob or through
// a git: cut, would key every byte of it, so a pin move re-keyed tasks that
// never read a pin.
//
// A task that declares extensionPins none reads no pin: what the build it runs
// is reaches its key through the extension's implementation digest. Its key
// reads the two files with those members projected away
// (ProjectConfigScope.UnpinnedRoot):
//
//	putnami.workspace.json  every byte, but each `extensions` object entry's
//	                        constraint: the names stay, an array form stays
//	putnami.lock.json       every byte, but each `extensions` entry: the names
//	                        stay
//
// Every other byte, layout included, stays in the key. A file whose top level
// is not a JSON object, or whose `extensions` member has a shape the reader
// does not know, keeps every byte: the hasher never drops bytes on a guess. A
// file an input selector lists keeps every byte too, since the extension that
// answers the selector said it reads that file (fileEntry.exact).

// lockFilename is the workspace root's lock file.
const lockFilename = "putnami.lock.json"

// unpinnedVariant is the fileindex variant of a pinned file's digest without
// its extension pins.
const unpinnedVariant = "unpinned"

// unpinnedTag opens the digest of a file read without its extension pins, so
// it never equals the raw digest of the same bytes.
const unpinnedTag = "unpinned-workspace-file\x00"

// pinnedFile reports whether path is one of the two files of the workspace
// root that hold extension pins, and whether it is the lock.
//
// A git: input names its files under the physical directory Git lists, while
// the root is the workspace's own spelling, so a root reached through a
// symbolic link is compared by the directory it resolves to.
func pinnedFile(root, path string) (pinned, lock bool) {
	if root == "" {
		return false, false
	}
	switch filepath.Base(path) {
	case wsproto.WorkspaceConfigFilename:
	case lockFilename:
		lock = true
	default:
		return false, false
	}
	dir, root := filepath.Dir(filepath.Clean(path)), filepath.Clean(root)
	if dir != root {
		physicalDir, dirErr := filepath.EvalSymlinks(dir)
		physicalRoot, rootErr := filepath.EvalSymlinks(root)
		if dirErr != nil || rootErr != nil || physicalDir != physicalRoot {
			return false, false
		}
	}
	return true, lock
}

// unpinnedDigest is the digest of the pinned file read without its extension
// pins, or nil when it cannot be read. mode is the Git mode of a regular
// candidate, which its digest holds as gitCandidateDigest does, and empty for
// a file an ordinary pattern selects. Each reading has its own tag, so it never
// equals the raw digest of the same bytes.
func unpinnedDigest(file fileEntry, mode string, lock bool) []byte {
	variant := unpinnedVariant
	if mode != "" {
		variant = gitFileVariantPrefix + mode + "\x00" + unpinnedVariant
	}
	return indexedDigest(file.path, variant, func() []byte {
		data, err := os.ReadFile(file.path)
		if err != nil {
			return nil
		}
		h := sha256.New()
		if mode == "" {
			h.Write([]byte(unpinnedTag))
		} else {
			writeField(h, "git-file-mode-unpinned")
			writeField(h, mode)
		}
		h.Write(withoutExtensionPins(data, lock))
		return h.Sum(nil)
	})
}

// withoutExtensionPins returns data with the value of each top-level
// `extensions` member replaced by its projection without pins: an object keeps
// its names, each with an empty value, and an array, workspace-config form,
// keeps every byte. Every byte outside those values is kept as written. Data
// that is not a JSON object, or whose member has a shape the projection does
// not know, is returned unchanged.
func withoutExtensionPins(data []byte, lock bool) []byte {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return data
	}
	type span struct {
		start, end int64
		value      []byte
	}
	var spans []span
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return data
		}
		key, ok := tok.(string)
		if !ok {
			return data
		}
		start := dec.InputOffset()
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return data
		}
		// encoding/json matches a member name to a field without case, so a
		// reader decodes `Extensions` as the pins too.
		if !strings.EqualFold(key, "extensions") {
			continue
		}
		projected, ok := extensionsWithoutPins(raw, lock)
		if !ok {
			return data
		}
		spans = append(spans, span{start: start, end: dec.InputOffset(), value: projected})
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return data
	}
	// A second document after the object is no workspace file a reader parses.
	if _, err := dec.Token(); err != io.EOF {
		return data
	}
	if len(spans) == 0 {
		return data
	}
	out := make([]byte, 0, len(data))
	at := int64(0)
	for _, s := range spans {
		out = append(out, data[at:s.start]...)
		out = append(out, ':')
		out = append(out, s.value...)
		at = s.end
	}
	return append(out, data[at:]...)
}

// extensionsWithoutPins projects one `extensions` value. The workspace config
// spells it as an array of names, which holds no pin, or an object of name to
// constraint; the lock spells it as an object of name to entry. An object keeps
// its names, sorted, each with an empty string. null keeps its bytes.
func extensionsWithoutPins(raw json.RawMessage, lock bool) ([]byte, bool) {
	trimmed := bytes.TrimSpace(raw)
	switch {
	case bytes.Equal(trimmed, []byte("null")):
		return trimmed, true
	case len(trimmed) > 0 && trimmed[0] == '[':
		if lock {
			return nil, false
		}
		var names []string
		if json.Unmarshal(trimmed, &names) != nil {
			return nil, false
		}
		return trimmed, true
	case len(trimmed) > 0 && trimmed[0] == '{':
		var entries map[string]json.RawMessage
		if json.Unmarshal(trimmed, &entries) != nil {
			return nil, false
		}
		names := make([]string, 0, len(entries))
		for name, value := range entries {
			if !lock {
				// A workspace pin is a constraint string; another shape is
				// not a pin this projection knows.
				var constraint string
				if json.Unmarshal(value, &constraint) != nil {
					return nil, false
				}
			}
			names = append(names, name)
		}
		sort.Strings(names)
		unpinned := make(map[string]string, len(names))
		for _, name := range names {
			unpinned[name] = ""
		}
		projected, err := json.Marshal(unpinned)
		if err != nil {
			return nil, false
		}
		return projected, true
	}
	return nil, false
}
