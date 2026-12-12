package sdd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/docslinks"
)

// The input selector that keys the documentation link check.
//
// The check reads three kinds of facts:
//
//   - bytes: each document it checks, and each Markdown file a link of a
//     document names with an anchor, whose headings decide the anchor. The
//     answer lists these files, read from the disk, never from the Git
//     candidate cut, as the other selectors do (decision_inputs.go): a file
//     that becomes a candidate with unchanged bytes is already keyed.
//   - existence: whether every other link target exists, in the exact case
//     of its name. The task keys it with its candidateFiles port, the listing
//     of the workspace's cut with each path's mode, so an added, deleted or
//     renamed target moves the key and an edited one does not.
//   - configuration: the workspace's docs patterns, which the key holds
//     through the workspace config, and, for a workspace that lists none, the
//     membership and the putnami.json files whose lint option turns a
//     project's check off.
//
// A workspace that lists docs entries in options.evidence.documents names its
// documents by pattern, and the answer lists the files those patterns select.
// One that lists none checks every README.md and doc/ tree, and the answer
// lists every Markdown file outside node_modules, the .git directory and the
// .putnami store, a superset: a project may live in a dot directory or under
// vendor, and the verdict then reads its documents.

// selectorExclusions remove from a basis set the trees no verdict of these
// steps reads: installed packages, the Git directory and the run's store.
var selectorExclusions = []string{"!**/node_modules/**", "!.git/**", "!**/.git/**", "!.putnami/**"}

// DocsWorkspaceSelector lists what the documentation link step of
// validate-workspace reads.
const DocsWorkspaceSelector = "docs:workspace"

// defaultDocumentsSet is the basis of the documents a workspace without docs
// patterns checks: every Markdown file outside the directories no answer
// reads. It selects every README.md and every Markdown file under a doc
// directory, whichever project owns it.
var defaultDocumentsSet = append([]string{"**/*.md"}, selectorExclusions...)

// ResolveDocsInputs answers one input-resolve query for the docs selector,
// for the workspace at root.
func ResolveDocsInputs(root string, query wsproto.InputResolveQuery) wsproto.InputResolveAnswer {
	answer := wsproto.InputResolveAnswer{Project: query.Project, Selector: query.Selector}
	if query.Selector != DocsWorkspaceSelector {
		answer.Error = "@putnami/sdd expands no input selector named " + query.Selector
		return answer
	}
	reads := decisionReads{root: filepath.Clean(root), project: strings.Trim(path.Clean("/"+query.Project), "/")}
	if reads.project != "" {
		answer.Error = "docs:workspace keys the workspace documentation link step, which runs at the workspace root, not in " + query.Project
		return answer
	}
	reads.addSet(true, []string{wsproto.WorkspaceConfigFilename})
	sets, configured, err := ConfiguredDocsPatterns(diskWorkspaceOptions(reads.root))
	var documents []string
	switch {
	case err != nil:
		// The verdict fails on the configuration, which the key holds; it
		// reads no document.
	case configured:
		for _, set := range sets {
			reads.addSet(true, set.Patterns)
			documents = append(documents, diskSelectedFiles(reads.root, set.Patterns)...)
		}
	default:
		reads.addSet(true, defaultDocumentsSet)
		documents = diskSelectedFiles(reads.root, defaultDocumentsSet)
		reads.optOutManifests()
	}
	for _, rel := range documents {
		reads.addFile(rel)
		// The verdict reads every document whole, whatever its size, and
		// through a symbolic link.
		data, err := os.ReadFile(reads.diskPath(rel))
		if err != nil {
			continue
		}
		for _, target := range docslinks.AnchoredTargets(reads.root, reads.diskPath(rel), data) {
			reads.addExisting(target)
		}
	}
	answer.Files, answer.Basis = reads.answer()
	return answer
}

// diskWorkspaceOptions reads the option blocks of the putnami.workspace.json
// at root. A file this answer cannot read or parse names no docs pattern: the
// verdict reads the options the job context carries, and the key holds the
// file either way.
func diskWorkspaceOptions(root string) map[string]map[string]any {
	data, err := readOptionalBoundedRegularFile(filepath.Join(root, wsproto.WorkspaceConfigFilename))
	if err != nil {
		return nil
	}
	var document struct {
		Options map[string]map[string]any `json:"options"`
	}
	if json.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &document) != nil {
		return nil
	}
	return document.Options
}

// optOutManifests lists what decides, for a workspace without docs patterns,
// whether a project turns the check off: every putnami.json outside the
// excluded directories, and the extension manifest each path reference among
// their extensions names, whose name keys an option block.
func (r *decisionReads) optOutManifests() {
	set := append([]string{"**/" + decisionProjectManifest}, selectorExclusions...)
	r.addSet(true, set)
	for _, manifest := range diskSelectedFiles(r.root, set) {
		r.addFile(manifest)
		for _, ref := range manifestExtensionRefs(r.diskPath(manifest)) {
			if target := strings.Trim(ref, "/") + "/" + decisionSelectorExtensionManifest; fs.ValidPath(target) {
				r.addRegular(target)
			}
		}
	}
}

// diskSelectedFiles lists, workspace-relative and sorted, every regular file
// of the disk under root that patterns select, or that is a symbolic link to
// one. It never reads the .git directory, and never walks a tree an exclusion
// removes whole.
func diskSelectedFiles(root string, patterns []string) []string {
	_, excludes := wsproto.SplitFilePatterns(patterns)
	var files []string
	_ = filepath.WalkDir(root, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			if entry != nil && entry.IsDir() && current != root {
				return filepath.SkipDir
			}
			return nil
		}
		if current == root {
			return nil
		}
		rel := workspaceRelative(root, current)
		if entry.IsDir() {
			if entry.Name() == ".git" || wsproto.ExcludesTree(rel, excludes) {
				return filepath.SkipDir
			}
			return nil
		}
		if !wsproto.SelectsPath(rel, patterns) {
			return nil
		}
		info, err := os.Stat(current)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err == nil && info.Mode().IsRegular() {
			files = append(files, rel)
		}
		return nil
	})
	return files
}
