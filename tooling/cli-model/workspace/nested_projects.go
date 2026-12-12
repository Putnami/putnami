package workspace

import (
	"path"
	"slices"
	"strings"

	extproto "go.putnami.dev/protocol/extension"
	wsproto "go.putnami.dev/protocol/workspace"
)

// NestedProjectRoots returns, relative to project's directory and
// slash-separated, the root of every workspace project nested in it that no
// other nested project encloses, sorted. A project at the workspace root
// encloses every other project. A nil workspace or project has none, and so
// has a project the workspace does not hold, such as the synthetic project a
// workspace-once job runs under: it stands for the workspace, in which no
// project is nested.
//
// The outermost roots are enough: a pattern that stops at a root stops at
// every project below it.
func NestedProjectRoots(ws *Workspace, project *Project) []string {
	if ws == nil || project == nil {
		return nil
	}
	if !slices.ContainsFunc(ws.Projects, func(p *Project) bool {
		return p == project || p != nil && p.ID == project.ID && p.Path == project.Path
	}) {
		return nil
	}
	base := nestedRootBase(project.Path)
	var nested []string
	for _, other := range ws.Projects {
		if other == nil || other == project {
			continue
		}
		dir := nestedRootBase(other.Path)
		if dir == base {
			continue
		}
		rel, ok := strings.CutPrefix(dir, base+"/")
		if base == "" {
			rel, ok = dir, dir != ""
		}
		if ok && rel != "" {
			nested = append(nested, rel)
		}
	}
	slices.Sort(nested)
	nested = slices.Compact(nested)
	var outermost []string
	for _, root := range nested {
		if _, enclosed := UnderNestedRoot(outermost, root); !enclosed {
			outermost = append(outermost, root)
		}
	}
	return outermost
}

// nestedRootBase is a project path as a clean workspace-relative slash path,
// "" for the workspace root.
func nestedRootBase(p string) string {
	cleaned := wsproto.CleanWorkspacePath(p)
	if cleaned == "." {
		return ""
	}
	return cleaned
}

// NestedProjectStops returns the exclusions that stop patterns at the nested
// project roots of a project (NestedProjectRoots) that none of them names: one
// "!<root>/**" for each, sorted. A pattern names a root when its literal
// prefix, the segments before the first one that holds a glob, lies at or
// below that root; an input selector and an exclusion name none. An empty
// pattern set gets no stop: the hasher reads it as the whole project tree, and
// an exclusion alone would turn it into a set that selects nothing.
//
// The stops apply to the whole set, so a set that names one root reads below
// it through each of its patterns: the wider key, never a narrower one.
func NestedProjectStops(roots, patterns []string) []string {
	if len(roots) == 0 || len(patterns) == 0 {
		return nil
	}
	var stops []string
	for _, root := range roots {
		if !namesNestedRoot(patterns, root) {
			stops = append(stops, "!"+root+"/**")
		}
	}
	return stops
}

// StopAtNestedRoots returns patterns as a project reads them: with one stop
// at each root of a project nested in project that none of them names
// (NestedProjectStops), unless nested says the task declares that it reads
// below those roots. The key, the closure digest of each member, the
// write-reach scan, the portable inputs and an input selector's query all read
// a project's patterns through it, so they stop at the same roots.
func StopAtNestedRoots(ws *Workspace, project *Project, patterns []string, nested bool) []string {
	if nested {
		return patterns
	}
	stops := NestedProjectStops(NestedProjectRoots(ws, project), patterns)
	if len(stops) == 0 {
		return patterns
	}
	return append(slices.Clip(patterns), stops...)
}

// namesNestedRoot reports whether an include of patterns names root
// (NestedProjectStops).
func namesNestedRoot(patterns []string, root string) bool {
	for _, pattern := range patterns {
		if strings.HasPrefix(pattern, "!") {
			continue
		}
		if stripped, ok := wsproto.GitFilePattern(pattern); ok {
			pattern = stripped
		} else if extproto.NamesInputSelector(pattern) {
			continue
		}
		prefix := literalPrefix(pattern)
		if prefix == root || strings.HasPrefix(prefix, root+"/") {
			return true
		}
	}
	return false
}

// UnderNestedRoot returns the root of roots at or below which rel, a
// project-relative slash path, lies, and whether there is one.
func UnderNestedRoot(roots []string, rel string) (string, bool) {
	rel = path.Clean(rel)
	for _, root := range roots {
		if rel == root || strings.HasPrefix(rel, root+"/") {
			return root, true
		}
	}
	return "", false
}

// literalPrefix is the clean slash path a pattern's segments before its first
// glob segment spell, "" when the first segment holds one.
func literalPrefix(pattern string) string {
	segments := strings.Split(strings.ReplaceAll(pattern, "\\", "/"), "/")
	var literal []string
	for _, segment := range segments {
		if strings.ContainsAny(segment, "*?[{") {
			break
		}
		literal = append(literal, segment)
	}
	if len(literal) == 0 {
		return ""
	}
	cleaned := path.Clean(strings.Join(literal, "/"))
	if cleaned == "." {
		return ""
	}
	return cleaned
}
