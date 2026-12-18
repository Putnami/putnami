package main

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"golang.org/x/mod/modfile"

	pctx "go.putnami.dev/sdk/extension/context"
)

// resolvedEmptySelection reports whether the job context carries a resolved
// selection that holds no project: the run selected every project of a
// workspace that has none, such as one whose last project `projects sync
// --prune` removed. A context without a Selection is not one: core passed no
// membership, and the task cannot tell an empty workspace from a forgotten
// selection.
func resolvedEmptySelection(ctx *pctx.Context) bool {
	return ctx.Selection != nil && !ctx.Selection.Scoped && len(ctx.Selection.ProjectIDs) == 0 && len(ctx.SelectedProjects) == 0
}

// wholeWorkspaceSelection reports whether the selection of the job context is
// the whole workspace: only then does it say which directories are members,
// and a sync may drop a member from go.work.
func wholeWorkspaceSelection(ctx *pctx.Context) bool {
	return ctx.Selection != nil && !ctx.Selection.Scoped
}

// syncGoWorkUses keeps the `use` directives of an existing go.work in step
// with the workspace, as the TypeScript sync keeps its member list: a selected
// project that holds a go.mod and that go.work does not use yet is added, and
// a use whose directory holds no go.mod any more, such as a pruned project,
// is dropped. Every other use is kept, a module outside the workspace root
// included, and so is every other directive and comment. A use is dropped only
// when the selection is the whole workspace (drop). A workspace without go.work
// is left alone: `putnami deps install` creates it with the go release the
// workspace pins. A go.work already in step is not rewritten.
func syncGoWorkUses(root string, selected []pctx.ProjectRef, drop, dryRun bool) (*workspaceSyncChange, error) {
	goWork := filepath.Join(root, "go.work")
	data, err := os.ReadFile(goWork)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read go.work: %w", err)
	}
	work, err := modfile.ParseWork(goWork, data, nil)
	if err != nil {
		return nil, fmt.Errorf("parse go.work: %w", err)
	}
	used := map[string]bool{}
	change := &workspaceSyncChange{Path: "go.work", Field: "use"}
	var gone []string
	for _, use := range work.Use {
		rel := path.Clean(filepath.ToSlash(use.Path))
		used[rel] = true
		// A use outside the workspace root, absolute or above it, is no
		// workspace project: the sync never drops it.
		inside := !filepath.IsAbs(use.Path) && !path.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, "../")
		if drop && inside && !holdsGoMod(root, rel) {
			gone = append(gone, use.Path)
			change.Removed = append(change.Removed, rel)
		}
	}
	for _, usePath := range gone {
		if err := work.DropUse(usePath); err != nil {
			return nil, fmt.Errorf("drop go.work use %s: %w", usePath, err)
		}
	}
	for _, rel := range goWorkMembers(root, selected) {
		if used[rel] {
			continue
		}
		usePath := "./" + rel
		if rel == "." {
			usePath = "."
		}
		if err := work.AddUse(usePath, ""); err != nil {
			return nil, fmt.Errorf("add go.work use %s: %w", usePath, err)
		}
		change.Added = append(change.Added, rel)
	}
	if len(change.Added) == 0 && len(change.Removed) == 0 {
		return nil, nil
	}
	sort.Strings(change.Added)
	sort.Strings(change.Removed)
	if dryRun {
		return change, nil
	}
	work.Cleanup()
	formatted := modfile.Format(work.Syntax)
	if strings.Contains(string(data), "\r\n") {
		formatted = []byte(strings.ReplaceAll(string(formatted), "\n", "\r\n"))
	}
	if err := os.WriteFile(goWork, formatted, 0o644); err != nil {
		return nil, fmt.Errorf("write go.work: %w", err)
	}
	return change, nil
}

// holdsGoMod reports whether the workspace-relative directory rel holds a
// go.mod.
func holdsGoMod(root, rel string) bool {
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel), goWorkspaceMarker))
	return err == nil
}

// goWorkMembers is the sorted, slash-form directories of the selected projects
// that hold a go.mod, the workspace root included.
func goWorkMembers(root string, selected []pctx.ProjectRef) []string {
	var members []string
	for _, ref := range selected {
		rel := path.Clean(filepath.ToSlash(ref.Path))
		if rel == "" || rel == "/" || slices.Contains(members, rel) || !holdsGoMod(root, rel) {
			continue
		}
		members = append(members, rel)
	}
	sort.Strings(members)
	return members
}
