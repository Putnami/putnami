package sdd

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	featureproto "go.putnami.dev/protocol/features"
	wsproto "go.putnami.dev/protocol/workspace"
)

// The input selector that keys the workspace steps that read the authored
// intent of every project: feature-coverage-validate and
// specs-ratchet-validate.
//
// Both read, at the workspace root and at each project root, the feature
// manifest (putnami.features.json or features/*.json), the native specs
// (specs/*.json) and, for the ratchet, the committed specs.baseline.json; and
// each external spec a manifest names (a feature's spec.path, a file or a
// directory). No pattern in the manifest can name the external specs, which
// a repository authors anywhere, so the old key read every Markdown and
// Gherkin file of the cut, and a README edit re-ran both steps.
//
// The answer lists these files from the disk, outside node_modules, the .git
// directory and the .putnami store, a superset of the project roots the steps
// read: a directory that is no project is not read, and keying it is
// harmless. A dot directory is read, since a project or a spec may live in
// one: Kiro keeps its specs under .kiro/specs. As the
// other selectors do (decision_inputs.go), it never reads the candidate cut;
// the tasks key which paths are candidates with their candidateFiles port.
//
// The basis states what the answer read: the bytes of every manifest, which
// name the external specs (content), and the existence of every native spec,
// baseline and external spec path (listing).

// SpecsWorkspaceSelector lists the authored intent of every project: the
// feature manifests, the native specs, the specs baselines and the external
// specs the manifests name.
const SpecsWorkspaceSelector = "specs:workspace"

// ResolveSpecInputs answers one input-resolve query for the specs selector,
// for the workspace at root.
func ResolveSpecInputs(root string, query wsproto.InputResolveQuery) wsproto.InputResolveAnswer {
	answer := wsproto.InputResolveAnswer{Project: query.Project, Selector: query.Selector}
	if query.Selector != SpecsWorkspaceSelector {
		answer.Error = "@putnami/sdd expands no input selector named " + query.Selector
		return answer
	}
	reads := decisionReads{root: filepath.Clean(root), project: strings.Trim(path.Clean("/"+query.Project), "/")}
	if reads.project != "" {
		answer.Error = "specs:workspace keys a workspace step, which runs at the workspace root, not in " + query.Project
		return answer
	}
	manifests := append([]string{"**/" + featureproto.ManifestFilename}, selectorExclusions...)
	documents := append([]string{"**/" + featureproto.FeatureDirectory + "/*.json"}, selectorExclusions...)
	reads.addSet(true, manifests)
	reads.addSet(true, documents)
	for _, set := range [][]string{
		append([]string{"**/" + featureproto.SpecDirectory + "/*.json"}, selectorExclusions...),
		append([]string{"**/" + featureproto.SpecsBaselineFilename}, selectorExclusions...),
	} {
		reads.addSet(false, set)
		for _, rel := range diskSelectedFiles(reads.root, set) {
			reads.addFile(rel)
		}
	}
	for _, set := range [][]string{manifests, documents} {
		for _, rel := range diskSelectedFiles(reads.root, set) {
			reads.addFile(rel)
			for _, spec := range externalSpecPaths(reads.diskPath(rel)) {
				reads.externalSpec(spec)
			}
		}
	}
	answer.Files, answer.Basis = reads.answer()
	return answer
}

// externalSpec lists the files of the external spec at the workspace-relative
// path spec: the file itself, or every regular file below the directory, so
// that a file the format reads is never missed. A symbolic link, to the file
// or to the directory, is followed as the verdict's reader follows it, and
// the content set on the path holds the link's target.
func (r *decisionReads) externalSpec(spec string) {
	if !fs.ValidPath(spec) || spec == "." {
		return
	}
	r.addSet(true, []string{literalBasisPattern(spec)})
	if r.addExisting(spec) {
		return
	}
	set := []string{literalBasisPattern(spec) + "/**"}
	r.addSet(false, set)
	if resolved := r.linkHops(spec); resolved != "" {
		r.addSet(false, []string{literalBasisPattern(resolved) + "/**"})
	}
	directory := r.diskPath(spec)
	if info, err := os.Stat(directory); err != nil || !info.IsDir() {
		return
	}
	_ = filepath.WalkDir(directory+string(filepath.Separator), func(current string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		if info, err := os.Stat(current); err == nil && info.Mode().IsRegular() {
			if rel, err := filepath.Rel(directory, current); err == nil {
				r.addFile(path.Join(spec, filepath.ToSlash(rel)))
			}
		}
		return nil
	})
}

// addExisting lists rel when the disk holds a regular file there, or a
// symbolic link to one, and states that its existence was read, through every
// hop of a link (linkHops).
func (r *decisionReads) addExisting(rel string) bool {
	r.addSet(false, []string{literalBasisPattern(rel)})
	r.linkHops(rel)
	info, err := os.Stat(r.diskPath(rel))
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	r.addFile(rel)
	return true
}

// externalSpecPaths returns the spec paths a feature manifest or feature
// document names: the path of every `spec` object it holds, at any depth, so
// both forms of the manifest are read alike. A file that does not decode
// names none: the steps' own reads report it, and its bytes are keyed.
func externalSpecPaths(file string) []string {
	data, err := readOptionalBoundedRegularFile(file)
	if err != nil {
		return nil
	}
	var document any
	if json.Unmarshal(data, &document) != nil {
		return nil
	}
	var paths []string
	var walk func(value any)
	walk = func(value any) {
		switch typed := value.(type) {
		case map[string]any:
			if spec, ok := typed["spec"].(map[string]any); ok {
				if specPath, ok := spec["path"].(string); ok && specPath != "" {
					paths = append(paths, path.Clean(strings.TrimPrefix(specPath, "./")))
				}
			}
			for _, child := range typed {
				walk(child)
			}
		case []any:
			for _, child := range typed {
				walk(child)
			}
		}
	}
	walk(document)
	return paths
}

// linkHops states what following the links on the path rel read, segment by
// segment as the verdict's reader resolves a path: for each link, on the last
// segment or on a parent directory, its text (content) and the existence of
// the path it names (listing), and, for a parent, every path below what it
// names (listing). Retargeting a link, or creating, deleting or replacing
// what it names, then moves the basis, although a walk of the basis follows
// no link. It returns the path rel resolves to inside the workspace, or ""
// when no link is on it. A link that leaves the workspace stops the walk:
// the verdict's reader refuses it, and its text is held.
func (r *decisionReads) linkHops(rel string) string {
	segments := strings.Split(rel, "/")
	current := ""
	linked := false
	hops := 0
	for i := 0; i < len(segments); i++ {
		candidate := path.Join(current, segments[i])
		info, err := os.Lstat(r.diskPath(candidate))
		if err != nil || info.Mode()&fs.ModeSymlink == 0 {
			current = candidate
			continue
		}
		hops++
		if hops > 8 {
			return ""
		}
		r.addSet(true, []string{literalBasisPattern(candidate)})
		target, err := os.Readlink(r.diskPath(candidate))
		if err != nil || filepath.IsAbs(target) {
			return ""
		}
		next := path.Join(path.Dir(candidate), filepath.ToSlash(target))
		if !fs.ValidPath(next) || next == "." {
			return ""
		}
		linked = true
		r.addSet(false, []string{literalBasisPattern(next)})
		if i < len(segments)-1 {
			r.addSet(false, []string{literalBasisPattern(next) + "/**"})
		}
		// The link's target may itself hold links: resolve it again.
		segments = append(strings.Split(next, "/"), segments[i+1:]...)
		current, i = "", -1
	}
	if !linked {
		return ""
	}
	return current
}
