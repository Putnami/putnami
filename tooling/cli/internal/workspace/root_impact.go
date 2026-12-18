package workspace

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	model "go.putnami.dev/cli/model/workspace"
	wsproto "go.putnami.dev/protocol/workspace"
)

// RootImpactProvider asks one extension which projects a changed root file
// reaches (wsproto.RootImpactRequest). ExecProbeProvider is the production
// one.
type RootImpactProvider interface {
	CompareRootFiles(wsproto.RootImpactRequest) (wsproto.RootImpactResult, error)
}

// RootImpactComparer is one extension that lists root files in its workspace
// adapter's rootImpact.
type RootImpactComparer struct {
	// Extension is the extension's name, as its probe answers under it.
	Extension string
	// Files are the root files the adapter lists in rootImpact.
	Files []string
	// Provider answers the comparison.
	Provider RootImpactProvider
}

// RootFileComparison is what one extension said about one changed root file.
type RootFileComparison struct {
	// File is the changed root file.
	File string
	// Extension is the extension that watches it.
	Extension string
	// Asked is the number of projects the extension watches the file for.
	Asked int
	// Reached are the IDs of the asked projects the change reaches, sorted.
	// Empty when Reason is set.
	Reached []string
	// Reason says why the extension kept every asked project: it does not
	// compare the file, it could not attribute the change, or it did not
	// answer. Empty when the extension attributed the change.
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

// CompareRootFiles asks each comparer about the changed root files it lists
// and that its recorded probe answer watches for some project, and returns
// the projects no watcher attributes the change to.
//
// A project's claim on a file is dropped only when every extension whose
// recorded probe answer lists the file in the project's watchedFiles
// attributed the change, and none to the project. An extension that does not
// compare the file, that answers it unattributed, or that fails, keeps every
// project it watches the file for; the comparisons say which and why.
//
// recorded are the probe answers the run adopted, by extension. base reads a
// file at the diff base and reports whether it existed there; a file it
// cannot read is asked of no extension, and every project stays.
func CompareRootFiles(
	ws *model.Workspace,
	recorded []wsproto.ProbeResult,
	comparers []RootImpactComparer,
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
	// attributed[file][extension] are the probe paths the extension
	// attributed the change to, for an extension that attributed it.
	attributed := make(map[string]map[string]map[string]bool)
	for _, comparer := range comparers {
		var queries []wsproto.RootImpactQuery
		for _, file := range comparer.Files {
			paths := slices.Clone(watchers[file][comparer.Extension])
			if len(paths) == 0 {
				continue
			}
			sort.Strings(paths)
			content, existed, err := base(file)
			if err != nil {
				impact.Comparisons = append(impact.Comparisons, RootFileComparison{
					File: file, Extension: comparer.Extension, Asked: len(paths),
					Reason: fmt.Sprintf("its version at the diff base cannot be read: %v", err),
				})
				continue
			}
			queries = append(queries, wsproto.RootImpactQuery{Path: file, Base: content, BaseAbsent: !existed, Projects: paths})
		}
		if len(queries) == 0 {
			continue
		}
		sort.Slice(queries, func(i, j int) bool { return queries[i].Path < queries[j].Path })
		result, err := comparer.Provider.CompareRootFiles(wsproto.RootImpactRequest{
			Version: wsproto.RootImpactProtocolVersion, Extension: comparer.Extension, Files: queries,
		})
		if err == nil && len(result.Files) != len(queries) {
			err = fmt.Errorf("it answered %d of %d files", len(result.Files), len(queries))
		}
		for i, query := range queries {
			comparison := RootFileComparison{File: query.Path, Extension: comparer.Extension, Asked: len(query.Projects)}
			switch {
			case err != nil:
				comparison.Reason = fmt.Sprintf("it did not answer: %v", err)
			case result.Files[i].Unattributed != "":
				comparison.Reason = result.Files[i].Unattributed
			default:
				reached := make(map[string]bool, len(result.Files[i].Projects))
				for _, path := range result.Files[i].Projects {
					reached[path] = true
					if id, ok := idByPath[path]; ok {
						comparison.Reached = append(comparison.Reached, id)
					}
				}
				sort.Strings(comparison.Reached)
				if attributed[query.Path] == nil {
					attributed[query.Path] = make(map[string]map[string]bool)
				}
				attributed[query.Path][comparer.Extension] = reached
			}
			impact.Comparisons = append(impact.Comparisons, comparison)
		}
	}

	for file, byExtension := range attributed {
		// A watcher that did not attribute the change keeps its projects.
		for extension, paths := range watchers[file] {
			if _, ok := byExtension[extension]; ok {
				continue
			}
			impact.Comparisons = append(impact.Comparisons, RootFileComparison{
				File: file, Extension: extension, Asked: len(paths),
				Reason: "it does not compare this file",
			})
		}
	}
	for file, byExtension := range attributed {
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

// unreachedBy reports whether the change of a file reaches nothing the
// project at path reads: at least one extension watches the file for it, and
// each one that does attributed the change, to other projects.
func unreachedBy(watchers map[string][]string, attributed map[string]map[string]bool, path string) bool {
	watched := false
	for extension, paths := range watchers {
		if !slices.Contains(paths, path) {
			continue
		}
		watched = true
		reached, ok := attributed[extension]
		if !ok || reached[path] {
			return false
		}
	}
	return watched
}

// RootFileComparisonsExplanation names, in one line per file, what the
// comparing extensions attributed each changed root file to, and which
// extensions kept every project they watch it for, with the reason. Empty
// when no extension was asked.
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
			parts = append(parts, fmt.Sprintf("%s attributes the change to %d of the %d project(s) it watches it for", c.Extension, len(c.Reached), c.Asked))
		}
		lines = append(lines, "  --impacted: "+file+" changed: "+strings.Join(parts, "; ")+".")
	}
	return lines
}
