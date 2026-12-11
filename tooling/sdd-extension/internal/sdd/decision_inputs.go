package sdd

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	featureproto "go.putnami.dev/protocol/features"
	wsproto "go.putnami.dev/protocol/workspace"
)

// The input selectors that key the decision tasks.
//
// A decision check reads the files its own `files` globs name, and a
// repository authors those globs, so no pattern in the manifest can name them.
// The two selectors below list them instead, through the input-resolve call the
// core makes before it keys a task: the core hashes the exact bytes of every
// file an answer lists, and asks again only when the answer's basis moves.
//
// An answer lists every file the verdict COULD read, read from the disk with
// the walk's exclusions (node_modules, vendor and every dot directory), never
// from the Git candidate cut: whether a file is a candidate is not a fact of
// the basis, so an answer that left an ignored file out would go stale when
// the file became a candidate with unchanged bytes. The verdict still reads
// the candidate cut; the tasks key which files are candidates with the
// candidateFiles port, the listing of the cut at or below their directory,
// which the job also reads from its context instead of asking Git.
//
// The basis states what an answer read: the bytes of the registries and of the
// putnami.json files it parses (content), and the existence of every path a
// glob, an ADR link or a putnami.json lookup may name (listing). A glob's
// listing set is the directory its literal segments name, not the glob itself,
// so the basis never depends on two glob dialects agreeing.

const (
	// DecisionsProjectSelector lists what a project's own decision checks
	// read: its registry and the files its checks' globs name inside the
	// project directory.
	DecisionsProjectSelector = "decisions:project"
	// DecisionsWorkspaceSelector lists what the workspace decision step reads:
	// every registry, with the ADRs it links and the putnami.json files that
	// say whether its project runs validate, and the files the root checks'
	// globs name.
	DecisionsWorkspaceSelector = "decisions:workspace"
)

// decisionBasisExclusions remove from a basis set the directories the walk
// never descends into (excludedDecisionDirectory).
var decisionBasisExclusions = []string{"!**/node_modules/**", "!**/vendor/**", "!**/.*/**"}

// decisionSelectorExtensionManifest is the file a path extension reference
// names, whose `name` says which extension the reference is.
const decisionSelectorExtensionManifest = "putnami.extension.json"

// decisionProjectManifest is a project's (or a group folder's) putnami.json,
// whose `extensions` say which extensions its projects run.
const decisionProjectManifest = "putnami.json"

// ResolveDecisionInputs answers one input-resolve query for a decision
// selector, for the workspace at root.
func ResolveDecisionInputs(root string, query wsproto.InputResolveQuery) wsproto.InputResolveAnswer {
	answer := wsproto.InputResolveAnswer{Project: query.Project, Selector: query.Selector}
	reads := decisionReads{root: filepath.Clean(root), project: strings.Trim(path.Clean("/"+query.Project), "/")}
	switch query.Selector {
	case DecisionsProjectSelector:
		reads.resolveProject()
	case DecisionsWorkspaceSelector:
		if reads.project != "" {
			answer.Error = "decisions:workspace keys the workspace decision step, which runs at the workspace root, not in " + query.Project
			return answer
		}
		reads.resolveWorkspace()
	default:
		answer.Error = "@putnami/sdd expands no input selector named " + query.Selector
		return answer
	}
	answer.Files, answer.Basis = reads.answer()
	return answer
}

// decisionReads accumulates one answer. Every path it holds is relative to the
// asked project directory.
type decisionReads struct {
	root    string
	project string
	files   map[string]bool
	content [][]string
	listing [][]string
	seen    map[string]bool
}

func (r *decisionReads) workspacePath(rel string) string {
	return path.Join(r.project, rel)
}

func (r *decisionReads) diskPath(rel string) string {
	return filepath.Join(r.root, filepath.FromSlash(r.workspacePath(rel)))
}

func (r *decisionReads) addSet(content bool, set []string) {
	if r.seen == nil {
		r.seen = map[string]bool{}
	}
	kind := "l"
	if content {
		kind = "c"
	}
	key := kind + strings.Join(set, "\x00")
	if r.seen[key] {
		return
	}
	r.seen[key] = true
	if content {
		r.content = append(r.content, set)
	} else {
		r.listing = append(r.listing, set)
	}
}

func (r *decisionReads) addFile(rel string) {
	if r.files == nil {
		r.files = map[string]bool{}
	}
	r.files[rel] = true
}

// addRegular lists rel when the disk holds a regular file there, and states
// that its existence was read.
func (r *decisionReads) addRegular(rel string) bool {
	set := []string{literalBasisPattern(rel)}
	if strings.HasPrefix(set[0], "**/") {
		// A root path with a metacharacter: keep the walk out of the
		// directories no answer reads, unless an exclusion would deselect
		// rel itself, as "!**/.*/**" does a root dot file.
		if pruned := append(slices.Clone(set), decisionBasisExclusions...); wsproto.SelectsPath(rel, pruned) {
			set = pruned
		}
	}
	r.addSet(false, set)
	info, err := os.Lstat(r.diskPath(rel))
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	r.addFile(rel)
	return true
}

// literalBasisPattern is a basis pattern that selects the path rel: each glob
// metacharacter is written as a one-character class, so a path such as
// app/tasks/[id]/page.tsx is not read as a pattern, and a leading "!" or
// "git:" is guarded, since a basis reads the first as an exclusion and refuses
// the second. A path the exchange carries holds no backslash.
//
// A pattern that holds a class and no "**" is matched against the whole path,
// where a class may match "/", so the basis digest cannot prune its walk and
// would read every directory of the workspace. Such a pattern gets "**/"
// before its last segment instead: it is matched segment by segment, so the
// walk stays under the literal directories, and it selects rel and the paths
// of the same name below its directory, a superset that costs a re-asked
// answer, never a missed read.
func literalBasisPattern(rel string) string {
	var b strings.Builder
	escaped := false
	for i := 0; i < len(rel); i++ {
		switch c := rel[i]; c {
		case '*', '?', '[':
			b.Write([]byte{'[', c, ']'})
			escaped = true
		default:
			b.WriteByte(c)
		}
	}
	pattern := b.String()
	if rest, ok := strings.CutPrefix(pattern, "!"); ok {
		pattern, escaped = "[!]"+rest, true
	} else if rest, ok := strings.CutPrefix(pattern, "g"); ok && strings.HasPrefix(rest, "it:") {
		pattern, escaped = "[g]"+rest, true
	}
	if !escaped {
		return pattern
	}
	if slash := strings.LastIndex(pattern, "/"); slash >= 0 {
		return pattern[:slash] + "/**" + pattern[slash:]
	}
	return "**/" + pattern
}

func (r *decisionReads) answer() ([]string, wsproto.InputBasis) {
	files := make([]string, 0, len(r.files))
	for rel := range r.files {
		files = append(files, rel)
	}
	sort.Strings(files)
	return files, wsproto.InputBasis{Content: r.content, Listing: r.listing}
}

// registry lists the registry of the scope dir (project-relative, "" for the
// project itself) and returns its decisions.
func (r *decisionReads) registry(dir string) []featureproto.Decision {
	single := path.Join(dir, featureproto.DecisionsFilename)
	directory := path.Join(dir, featureproto.DecisionsDirname)
	r.addSet(true, []string{single})
	r.addSet(true, []string{directory + "/*.json"})
	r.addRegular(single)
	if entries, err := os.ReadDir(r.diskPath(directory)); err == nil {
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".json") && entry.Type().IsRegular() {
				r.addFile(directory + "/" + entry.Name())
			}
		}
	}
	return r.parsedDecisions(single, directory)
}

// parsedDecisions is every decision of a scope that parses on its own, in
// either form, so one unusable or ignored file never hides the globs of the
// others: the verdict may still prove them, and their files must stay keyed.
func (r *decisionReads) parsedDecisions(single, directory string) []featureproto.Decision {
	var decisions []featureproto.Decision
	if data, err := readOptionalBoundedRegularFile(r.diskPath(single)); err == nil {
		if registry, _ := featureproto.ParseAndValidateDecisionRegistry(data); registry != nil {
			decisions = append(decisions, registry.Decisions...)
		}
	}
	entries, _ := os.ReadDir(r.diskPath(directory))
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") || !entry.Type().IsRegular() {
			continue
		}
		data, err := readOptionalBoundedRegularFile(r.diskPath(directory + "/" + entry.Name()))
		if err != nil {
			continue
		}
		if decision, _ := featureproto.ParseAndValidateDecisionFile(entry.Name(), data); decision != nil {
			decisions = append(decisions, *decision)
		}
	}
	return decisions
}

// checkFiles lists the files a decision's globs name inside the scope dir
// (project-relative), read from the disk as decisionCheckFiles reads them.
func (r *decisionReads) checkFiles(dir string, decision featureproto.Decision) {
	if decision.IsReviewOnly() || decision.Check == nil {
		return
	}
	for _, glob := range decision.Check.Files {
		r.addSet(false, append([]string{path.Join(dir, decisionGlobBase(glob))}, decisionBasisExclusions...))
	}
	matched := decisionCheckFiles(r.root, r.workspacePath(dir), decision.Check.Files)
	for _, rel := range matched {
		if inProject, ok := featureproto.DecisionScopeRelative(r.project, rel); ok {
			r.addFile(inProject)
		}
	}
}

// resolveProject is decisions:project. The root's registry belongs to the
// workspace step, so a project at the workspace root lists nothing.
func (r *decisionReads) resolveProject() {
	if r.project == "" {
		return
	}
	for _, decision := range r.registry("") {
		r.checkFiles("", decision)
	}
}

// resolveWorkspace is decisions:workspace: every registry of the workspace,
// the project manifests that decide whether each runs validate, the ADRs they
// link, and the files the root's checks name. The workspace config, whose
// disable list also decides it, is the task's membership input instead: a
// file this answer lists keys every byte, extension pins included, and the
// step reads no pin. A root check that names the workspace config lists it.
func (r *decisionReads) resolveWorkspace() {
	r.addSet(true, append([]string{"**/" + featureproto.DecisionsFilename}, decisionBasisExclusions...))
	r.addSet(true, append([]string{"**/" + featureproto.DecisionsDirname + "/*.json"}, decisionBasisExclusions...))
	for _, dir := range registryDirectories(r.root) {
		for _, decision := range r.registry(dir) {
			if adr := decision.ADR; adr != "" {
				if link := path.Join(dir, adr); fs.ValidPath(link) {
					r.addRegular(link)
				}
			}
			if dir == "" {
				r.checkFiles("", decision)
			}
		}
		if dir != "" {
			r.projectManifests(dir)
		}
	}
}

// projectManifests lists every putnami.json from dir up to the workspace
// root, and the extension manifest each path reference among their
// extensions names: what decides whether the project at dir runs validate.
func (r *decisionReads) projectManifests(dir string) {
	for current := dir; ; current = path.Dir(current) {
		if current == "." {
			current = ""
		}
		manifest := path.Join(current, decisionProjectManifest)
		r.addSet(true, []string{manifest})
		if r.addRegular(manifest) {
			for _, ref := range manifestExtensionRefs(r.diskPath(manifest)) {
				if target := strings.Trim(ref, "/") + "/" + decisionSelectorExtensionManifest; fs.ValidPath(target) {
					r.addRegular(target)
				}
			}
		}
		if current == "" {
			return
		}
	}
}

// manifestExtensionRefs reads the path references of a putnami.json's
// `extensions`. A file that does not parse names none: the task's own read
// of the project graph fails on it.
func manifestExtensionRefs(file string) []string {
	data, err := readOptionalBoundedRegularFile(file)
	if err != nil {
		return nil
	}
	var manifest struct {
		Extensions []json.RawMessage `json:"extensions"`
	}
	if json.Unmarshal(data, &manifest) != nil {
		return nil
	}
	var refs []string
	for _, raw := range manifest.Extensions {
		var ref string
		if json.Unmarshal(raw, &ref) == nil && strings.HasPrefix(ref, "/") {
			refs = append(refs, ref)
		}
	}
	return refs
}

// registryDirectories lists, workspace-relative and sorted, every directory
// on the disk that holds a decisions.json or a decisions/*.json, outside the
// excluded directories. It is a superset of the scopes the step reads: a
// directory that is no project governs nothing, and keying it is harmless.
func registryDirectories(root string) []string {
	dirs := map[string]bool{}
	_ = filepath.WalkDir(root, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			if entry != nil && entry.IsDir() && current != root {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if current != root && excludedDecisionDirectory(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		rel := workspaceRelative(root, current)
		parent := path.Dir(rel)
		switch {
		case entry.Name() == featureproto.DecisionsFilename:
			dirs[scopeOf(parent)] = true
		case strings.HasSuffix(entry.Name(), ".json") && path.Base(parent) == featureproto.DecisionsDirname:
			dirs[scopeOf(path.Dir(parent))] = true
		}
		return nil
	})
	sorted := make([]string, 0, len(dirs))
	for dir := range dirs {
		sorted = append(sorted, dir)
	}
	sort.Strings(sorted)
	return sorted
}

func scopeOf(dir string) string {
	if dir == "." {
		return ""
	}
	return dir
}

// decisionGlobBase is the directory a glob's literal leading segments name,
// followed by "**", or the glob itself when it has no wildcard: a basis set
// that selects every path the glob can match, whatever the matcher.
func decisionGlobBase(glob string) string {
	segments := strings.Split(strings.TrimPrefix(glob, "./"), "/")
	literal := make([]string, 0, len(segments))
	for i, segment := range segments {
		// A leading "!" would read as an exclusion in a basis set.
		if segment == "" || segment == "." || strings.ContainsAny(segment, `*?[\`) || (i == 0 && strings.HasPrefix(segment, "!")) {
			literal = append(literal, "**")
			return strings.Join(literal, "/")
		}
		literal = append(literal, segment)
	}
	return strings.Join(literal, "/")
}

// decisionCheckFiles lists, workspace-relative and sorted, the regular files
// of the disk that a check's globs name inside scope, walking only the
// directories their literal segments name and never an excluded directory.
// It is the read set both the selectors and the verdict start from; the
// verdict then keeps the candidates (matchDecisionFiles).
func decisionCheckFiles(root, scope string, globs []string) []string {
	matched := map[string]bool{}
	for _, glob := range globs {
		base := decisionGlobBase(glob)
		if !strings.HasSuffix(base, "**") {
			// A glob with no wildcard names one file.
			rel := path.Join(scope, base)
			if withinExcluded(path.Dir(rel)) {
				continue
			}
			info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
			if inScope, ok := featureproto.DecisionScopeRelative(scope, rel); ok && err == nil &&
				info.Mode().IsRegular() && featureproto.MatchDecisionFileGlob(inScope, glob) {
				matched[rel] = true
			}
			continue
		}
		start := strings.TrimSuffix(strings.TrimSuffix(base, "**"), "/")
		walkRoot := filepath.Join(root, filepath.FromSlash(path.Join(scope, start)))
		if !withinExcluded(path.Join(scope, start)) {
			_ = filepath.WalkDir(walkRoot, func(current string, entry fs.DirEntry, err error) error {
				if err != nil {
					if entry != nil && entry.IsDir() && current != walkRoot {
						return filepath.SkipDir
					}
					return nil
				}
				if entry.IsDir() {
					if current != walkRoot && excludedDecisionDirectory(entry.Name()) {
						return filepath.SkipDir
					}
					return nil
				}
				if !entry.Type().IsRegular() {
					return nil
				}
				rel := workspaceRelative(root, current)
				if inScope, ok := featureproto.DecisionScopeRelative(scope, rel); ok && featureproto.MatchDecisionFileGlob(inScope, glob) {
					matched[rel] = true
				}
				return nil
			})
		}
	}
	files := make([]string, 0, len(matched))
	for rel := range matched {
		files = append(files, rel)
	}
	sort.Strings(files)
	return files
}

// withinExcluded reports whether a workspace-relative directory lies in an
// excluded directory, which the walk never reads.
func withinExcluded(dir string) bool {
	for _, segment := range strings.Split(dir, "/") {
		if segment != "" && segment != "." && excludedDecisionDirectory(segment) {
			return true
		}
	}
	return false
}
