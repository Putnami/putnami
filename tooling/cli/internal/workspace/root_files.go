package workspace

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	model "go.putnami.dev/cli/model/workspace"
	wsproto "go.putnami.dev/protocol/workspace"
)

// RootShare is one project's share of a root file, as its extension digests
// it: Digest, or, when the extension cannot digest it, Reason and the project
// reads the whole file.
type RootShare struct {
	Digest string
	Reason string
}

// RootShareSource answers each asked project's share of a root file whose
// bytes are content, as the extension shares it out through the reserved
// root-share call. The run's share resolver is the production one: it answers
// the keys and the selection alike, from one record per file digest.
type RootShareSource interface {
	RootFileShares(extension, path string, content []byte, projects []string) (map[string]RootShare, error)
}

// RootFileSharer is one extension that lists root files in its workspace
// adapter's rootShares.
type RootFileSharer struct {
	// Extension is the extension's name, as its probe answers under it.
	Extension string
	// Files are the root files the adapter lists in rootShares.
	Files []string
}

// RootFileComparison is what one extension's shares say about one changed
// root file.
type RootFileComparison struct {
	// File is the changed root file.
	File string
	// Extension is the extension that watches it.
	Extension string
	// Asked is the number of projects the extension watches the file for.
	Asked int
	// Reached are the IDs of the asked projects whose share moved, or that
	// read the whole file on one side, sorted. Empty when Reason is set.
	Reached []string
	// Whole is the number of Reached projects whose share the extension could
	// not digest on one side, and WholeReason why, for the first of them.
	Whole       int
	WholeReason string
	// Reason says why the extension kept every asked project: it does not
	// share the file, the file is new or removed, it digested no asked share,
	// or it did not answer. Empty when the shares were compared.
	Reason string
}

// RootFileImpact is the outcome of comparing the changed root files: the
// projects each file's root-watched-file claim no longer reaches
// (model.ChangeImpactOptions.UnreachedRootFiles), and what each extension
// said.
type RootFileImpact struct {
	Unreached   map[string]map[string]bool
	Comparisons []RootFileComparison
}

// CompareRootFiles compares, for each sharer and each changed root file it
// lists that its recorded probe answer watches for some project, each such
// project's share of the file at the diff base with its share in the working
// tree, and returns the projects no watcher's share moved for.
//
// A project's claim on a file is dropped only when every extension whose
// recorded probe answer lists the file in the project's watchedFiles digested
// the project's share on both sides, and the digests are equal. An extension
// that does not share the file, a file the base or the tree lacks, a share the
// extension cannot digest and a call that fails keep the project, as the
// task key then reads the whole file; the comparisons say which and why.
//
// recorded are the probe answers the run adopted, by extension. base reads a
// file at the diff base and reports whether it existed there.
func CompareRootFiles(
	ws *model.Workspace,
	recorded []wsproto.ProbeResult,
	sharers []RootFileSharer,
	source RootShareSource,
	files []string,
	base func(path string) ([]byte, bool, error),
) RootFileImpact {
	changed := make(map[string]bool, len(files))
	for _, file := range files {
		if !strings.Contains(file, "/") {
			changed[file] = true
		}
	}
	idByPath := make(map[string]string, len(ws.Projects))
	for _, p := range ws.Projects {
		idByPath[model.ProbePathOf(p.Path)] = p.ID
	}
	// watchers[file][extension] are the probe paths the extension watches the
	// file for.
	watchers := make(map[string]map[string][]string)
	for _, result := range recorded {
		for _, project := range result.Projects {
			path, ok := wsproto.NormalizeProbePath(project.Path)
			if !ok {
				continue
			}
			for _, watched := range project.WatchedFiles {
				file, ok := wsproto.NormalizeProbePath(watched)
				if !ok || !changed[file] {
					continue
				}
				if watchers[file] == nil {
					watchers[file] = make(map[string][]string)
				}
				if !slices.Contains(watchers[file][result.Extension], path) {
					watchers[file][result.Extension] = append(watchers[file][result.Extension], path)
				}
			}
		}
	}

	var impact RootFileImpact
	// compared[file][extension] are the probe paths whose share the
	// extension digested alike on both sides, for an extension whose shares
	// were compared.
	compared := make(map[string]map[string]map[string]bool)
	for _, sharer := range sharers {
		for _, file := range sharer.Files {
			paths := slices.Clone(watchers[file][sharer.Extension])
			if len(paths) == 0 || source == nil {
				continue
			}
			sort.Strings(paths)
			comparison := compareShares(ws.Root, sharer.Extension, file, paths, source, base)
			unchanged := map[string]bool{}
			if comparison.Reason == "" {
				reached := map[string]bool{}
				for _, path := range comparison.Reached {
					reached[path] = true
				}
				ids := make([]string, 0, len(comparison.Reached))
				for _, path := range paths {
					if !reached[path] {
						unchanged[path] = true
						continue
					}
					if id, ok := idByPath[path]; ok {
						ids = append(ids, id)
					}
				}
				sort.Strings(ids)
				comparison.Reached = ids
				if compared[file] == nil {
					compared[file] = make(map[string]map[string]bool)
				}
				compared[file][sharer.Extension] = unchanged
			}
			impact.Comparisons = append(impact.Comparisons, comparison)
		}
	}

	for file, byExtension := range compared {
		// A watcher whose shares were not compared keeps its projects.
		for extension, paths := range watchers[file] {
			if _, ok := byExtension[extension]; ok || listsRootFile(sharers, extension, file) {
				continue
			}
			impact.Comparisons = append(impact.Comparisons, RootFileComparison{
				File: file, Extension: extension, Asked: len(paths),
				Reason: "it does not share this file",
			})
		}
	}
	for file, byExtension := range compared {
		for path, id := range idByPath {
			if !unreachedBy(watchers[file], byExtension, path) {
				continue
			}
			if impact.Unreached == nil {
				impact.Unreached = make(map[string]map[string]bool)
			}
			if impact.Unreached[file] == nil {
				impact.Unreached[file] = make(map[string]bool)
			}
			impact.Unreached[file][id] = true
		}
	}
	sort.SliceStable(impact.Comparisons, func(i, j int) bool {
		a, b := impact.Comparisons[i], impact.Comparisons[j]
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Extension < b.Extension
	})
	return impact
}

// listsRootFile reports whether a sharer of extension lists file.
func listsRootFile(sharers []RootFileSharer, extension, file string) bool {
	for _, sharer := range sharers {
		if sharer.Extension == extension && slices.Contains(sharer.Files, file) {
			return true
		}
	}
	return false
}

// compareShares compares the shares of paths, sorted probe paths, in file at
// the diff base and in the working tree under root. Its Reached holds the
// probe paths whose share moved or is unknown on one side; Reason is set
// instead when no share could be compared.
func compareShares(root, extension, file string, paths []string, source RootShareSource, base func(string) ([]byte, bool, error)) RootFileComparison {
	comparison := RootFileComparison{File: file, Extension: extension, Asked: len(paths)}
	before, existed, err := base(file)
	switch {
	case err != nil:
		comparison.Reason = fmt.Sprintf("its version at the diff base cannot be read: %v", err)
		return comparison
	case !existed:
		comparison.Reason = "the diff base has no such file"
		return comparison
	}
	after, err := os.ReadFile(filepath.Join(root, file)) //nolint:gosec // a root file the extension lists
	switch {
	case errors.Is(err, fs.ErrNotExist):
		comparison.Reason = "the working tree has no such file"
		return comparison
	case err != nil:
		comparison.Reason = fmt.Sprintf("it cannot be read: %v", err)
		return comparison
	}
	// Core owns putnami.workspace.json: an include removed takes a project
	// out of the graph its dependents read, which no share of a project in
	// the tree records.
	if file == wsproto.WorkspaceConfigFilename && removesInclude(before, after) {
		comparison.Reason = "an include was removed, and a project it held leaves the graph its dependents read"
		return comparison
	}
	// The workspace root project reads the whole file: no share is asked for
	// it, and it is reached.
	const rootReason = "the workspace root project reads the whole file"
	asked := slices.DeleteFunc(slices.Clone(paths), func(path string) bool { return path == wsproto.ProbeRootPath })
	withRoot := len(asked) < len(paths)
	if len(asked) == 0 {
		comparison.Reason = rootReason
		return comparison
	}
	baseShares, err := source.RootFileShares(extension, file, before, asked)
	if err != nil {
		return failed(comparison, err)
	}
	treeShares, err := source.RootFileShares(extension, file, after, asked)
	if err != nil {
		return failed(comparison, err)
	}
	for _, path := range asked {
		was, is := baseShares[path], treeShares[path]
		switch {
		case was.Digest == "" || is.Digest == "":
			comparison.Reached = append(comparison.Reached, path)
			if comparison.Whole == 0 {
				comparison.WholeReason = cmpReason(was, is)
			}
			comparison.Whole++
		case was.Digest != is.Digest:
			comparison.Reached = append(comparison.Reached, path)
		}
	}
	// No share digested on either side for any asked project: the extension
	// keeps them all, for one reason.
	if comparison.Whole == len(asked) {
		comparison.Reason = comparison.WholeReason
		comparison.Reached, comparison.Whole, comparison.WholeReason = nil, 0, ""
		return comparison
	}
	if withRoot {
		comparison.Reached = append([]string{wsproto.ProbeRootPath}, comparison.Reached...)
		comparison.WholeReason = cmp.Or(comparison.WholeReason, rootReason)
		comparison.Whole++
	}
	return comparison
}

// failed keeps every asked project of comparison: the extension did not
// answer.
func failed(comparison RootFileComparison, err error) RootFileComparison {
	comparison.Reason = fmt.Sprintf("it did not answer: %v", err)
	comparison.Reached, comparison.Whole, comparison.WholeReason = nil, 0, ""
	return comparison
}

// removesInclude reports whether the workspace document after drops an
// entry of before's includes. A document that does not parse, or includes
// that are not a list of strings, on either side, count as a removal unless
// both sides hold the same value.
func removesInclude(before, after []byte) bool {
	var was, is struct {
		Includes json.RawMessage `json:"includes"`
	}
	if json.Unmarshal(before, &was) != nil || json.Unmarshal(after, &is) != nil {
		return true
	}
	wasList, okWas := includeList(was.Includes)
	isList, okIs := includeList(is.Includes)
	if !okWas || !okIs {
		return string(was.Includes) != string(is.Includes)
	}
	for _, entry := range wasList {
		if !slices.Contains(isList, entry) {
			return true
		}
	}
	return false
}

// includeList decodes includes, absent as none, and reports whether it is a
// list of strings.
func includeList(raw json.RawMessage) ([]string, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	var list []string
	return list, json.Unmarshal(raw, &list) == nil
}

// cmpReason is the reason of the first side whose share is unknown.
func cmpReason(was, is RootShare) string {
	reason := was.Reason
	if was.Digest != "" || reason == "" {
		reason = is.Reason
	}
	if reason == "" {
		reason = "it cannot digest this share"
	}
	return reason
}

// unreachedBy reports whether the change of a file reaches nothing the
// project at path reads: at least one extension watches the file for it, and
// each one that does compared its share, unchanged.
func unreachedBy(watchers map[string][]string, unchanged map[string]map[string]bool, path string) bool {
	watched := false
	for extension, paths := range watchers {
		if !slices.Contains(paths, path) {
			continue
		}
		watched = true
		same, ok := unchanged[extension]
		if !ok || !same[path] {
			return false
		}
	}
	return watched
}

// RootFileComparisonsExplanation names, in one line per file, which projects
// each sharing extension found its share of the changed root file moved for,
// and which extensions kept every project they watch it for, with the reason.
// Empty when no extension was asked.
func (s ImpactedSelection) RootFileComparisonsExplanation() []string {
	var lines []string
	for i := 0; i < len(s.RootFileComparisons); {
		file := s.RootFileComparisons[i].File
		var parts []string
		for ; i < len(s.RootFileComparisons) && s.RootFileComparisons[i].File == file; i++ {
			c := s.RootFileComparisons[i]
			if c.Reason != "" {
				parts = append(parts, fmt.Sprintf("%s keeps the %d project(s) it watches it for (%s)", c.Extension, c.Asked, c.Reason))
				continue
			}
			part := fmt.Sprintf("%s finds the share of %d of the %d project(s) it watches it for moved", c.Extension, len(c.Reached), c.Asked)
			if c.Whole > 0 {
				part += fmt.Sprintf(", %d of them read the whole file (%s)", c.Whole, c.WholeReason)
			}
			parts = append(parts, part)
		}
		lines = append(lines, "  --impacted: "+file+" changed: "+strings.Join(parts, "; ")+".")
	}
	return lines
}
