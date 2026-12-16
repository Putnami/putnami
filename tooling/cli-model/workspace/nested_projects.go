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
	ws.nestedMu.Lock()
	defer ws.nestedMu.Unlock()
	memo := ws.nestedRootsMemo()
	key := nestedRootsKey{id: project.ID, path: project.Path}
	roots, ok := memo.roots[key]
	if !ok {
		var member bool
		roots, member = memo.nestedRoots(project)
		if !member {
			// A project the workspace does not hold, such as the synthetic
			// project of a workspace-once job a plan makes anew, has none and
			// is not remembered.
			return nil
		}
		memo.roots[key] = roots
	}
	return slices.Clone(roots)
}

// nestedRoots is the memo every NestedProjectRoots call of one workspace
// reads: a run asks for the roots of a project once per key it computes and
// per pattern set it reads, so recomputing them cleaned every project's path
// for each task. It holds while the workspace's projects, their IDs and their
// paths are those it was computed from (Workspace.nestedRootsMemo).
type nestedRoots struct {
	projects []*Project
	ids      []string
	paths    []string
	// bases are the clean paths of projects, in order (nestedRootBase).
	bases []string
	roots map[nestedRootsKey][]string
}

// nestedRootsKey is a project the workspace holds, as NestedProjectRoots
// reads it: its roots follow from its ID and path, whichever pointer asks.
type nestedRootsKey struct {
	id, path string
}

// nestedRootsMemo returns the workspace's memo, computed again when a
// project, an ID or a path changed since. The caller holds ws.nestedMu.
func (ws *Workspace) nestedRootsMemo() *nestedRoots {
	if memo := ws.nested; memo != nil && memo.holds(ws.Projects) {
		return memo
	}
	memo := &nestedRoots{
		projects: slices.Clone(ws.Projects),
		ids:      make([]string, len(ws.Projects)),
		paths:    make([]string, len(ws.Projects)),
		bases:    make([]string, len(ws.Projects)),
		roots:    map[nestedRootsKey][]string{},
	}
	for i, p := range ws.Projects {
		if p != nil {
			memo.ids[i], memo.paths[i], memo.bases[i] = p.ID, p.Path, nestedRootBase(p.Path)
		}
	}
	ws.nested = memo
	return memo
}

// holds reports whether projects are those the memo was computed from, with
// the same IDs and paths.
func (m *nestedRoots) holds(projects []*Project) bool {
	if len(projects) != len(m.projects) {
		return false
	}
	for i, p := range projects {
		if p != m.projects[i] || p != nil && (p.ID != m.ids[i] || p.Path != m.paths[i]) {
			return false
		}
	}
	return true
}

// nestedRoots computes NestedProjectRoots for project over the memo's
// projects, and reports whether the workspace holds it.
func (m *nestedRoots) nestedRoots(project *Project) ([]string, bool) {
	member := false
	for i, p := range m.projects {
		if p == project || p != nil && m.ids[i] == project.ID && m.paths[i] == project.Path {
			member = true
			break
		}
	}
	if !member {
		return nil, false
	}
	base := nestedRootBase(project.Path)
	var nested []string
	for i, other := range m.projects {
		if other == nil || other == project {
			continue
		}
		dir := m.bases[i]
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
	return outermost, true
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
