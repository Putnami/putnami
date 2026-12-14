package sdd

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	wsproto "go.putnami.dev/protocol/workspace"
)

// The input selector that keys what codeowners-sync reads behind a link.
//
// The step reads every putnami.json above a project through the candidate
// cut, and its `git:` patterns key each one's bytes, or, for a symbolic link,
// its text. The cut's reader follows the link and reads the file it names,
// whose bytes no `git:` pattern on the link's path holds. This selector lists
// those files: the in-workspace file each linked putnami.json resolves to.
// A workspace without such links gets an empty answer, whose basis is the
// existence of every putnami.json and the text of every link on the way.

// OwnersWorkspaceSelector lists the files the linked putnami.json files of
// the workspace resolve to.
const OwnersWorkspaceSelector = "owners:workspace"

// ResolveOwnerInputs answers one input-resolve query for the owners selector,
// for the workspace at root.
func ResolveOwnerInputs(root string, query wsproto.InputResolveQuery) wsproto.InputResolveAnswer {
	answer := wsproto.InputResolveAnswer{Project: query.Project, Selector: query.Selector}
	if query.Selector != OwnersWorkspaceSelector {
		answer.Error = "@putnami/sdd expands no input selector named " + query.Selector
		return answer
	}
	reads := decisionReads{root: filepath.Clean(root), project: strings.Trim(path.Clean("/"+query.Project), "/")}
	if reads.project != "" {
		answer.Error = "owners:workspace keys the workspace CODEOWNERS step, which runs at the workspace root, not in " + query.Project
		return answer
	}
	set := append([]string{"**/" + decisionProjectManifest}, selectorExclusions...)
	reads.addSet(false, set)
	// Every link is followed, a dangling one too: the file it names may
	// appear later, and the basis then states that it was absent.
	for _, manifest := range diskSelectedLinks(reads.root, set) {
		if resolved := reads.linkHops(manifest); resolved != "" {
			if target, err := os.Stat(reads.diskPath(resolved)); err == nil && target.Mode().IsRegular() {
				reads.addFile(resolved)
			}
		}
	}
	answer.Files, answer.Basis = reads.answer()
	return answer
}

// diskSelectedLinks lists, workspace-relative, every symbolic link of the disk
// under root that patterns select, whether or not what it names exists. It
// never reads the .git directory, and never walks a tree an exclusion removes
// whole.
func diskSelectedLinks(root string, patterns []string) []string {
	_, excludes := wsproto.SplitFilePatterns(patterns)
	var links []string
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
		if entry.Type()&fs.ModeSymlink != 0 && wsproto.SelectsPath(rel, patterns) {
			links = append(links, rel)
		}
		return nil
	})
	return links
}
