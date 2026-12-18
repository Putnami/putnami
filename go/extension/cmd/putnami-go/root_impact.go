package main

import (
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"

	"golang.org/x/mod/modfile"

	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/rootimpact"
)

// The Go answer to the reserved root-impact call: which projects a change of
// go.work or of putnami.workspace.json reaches. The manifest lists the same
// files in workspace.rootImpact.

// goWorkFile is the workspace file of the go command.
const goWorkFile = "go.work"

// handleRootImpact answers core's reserved root-impact call, and reports
// handled=false for every other argv.
func handleRootImpact(args []string, stdin io.Reader, stdout io.Writer) (bool, error) {
	if !wsproto.IsRootImpactInvocation(args) {
		return false, nil
	}
	root, err := os.Getwd()
	if err != nil {
		return true, fmt.Errorf("resolve workspace root: %w", err)
	}
	return rootimpact.Serve(args, stdin, stdout, root, goRootComparers(root))
}

// goRootComparers name the comparer of each root file the manifest lists in
// workspace.rootImpact, reading module files under root.
func goRootComparers(root string) map[string]rootimpact.Comparer {
	return map[string]rootimpact.Comparer{
		goWorkFile:            func(change rootimpact.Change) wsproto.RootImpactAnswer { return compareGoWork(root, change) },
		goWorkspaceConfigFile: rootimpact.WorkspaceDocument(goExtensionName),
	}
}

// compareGoWork attributes a change of go.work. A `use` directive added for a
// module whose go.mod requires, replaces and excludes nothing reaches that
// module and every asked module whose go.mod requires or replaces its path,
// since the go command then resolves it from the workspace. A module that
// requires, replaces or excludes anything takes part in the workspace's
// minimal version selection and replaces, which every module builds with, so
// its use reaches every asked module; so does a removed use, whose go.mod at
// the diff base this comparison cannot read. A change
// of the go version, the toolchain, a godebug setting or a replace reaches
// every asked module, and a change of comments or layout reaches none.
func compareGoWork(root string, change rootimpact.Change) wsproto.RootImpactAnswer {
	if !change.BaseExists || !change.TreeExists {
		return rootimpact.Every(change)
	}
	base, err := modfile.ParseWork(goWorkFile, change.Base, nil)
	if err != nil {
		return rootimpact.Unattributed(change, "go.work at the diff base does not parse: %v", err)
	}
	tree, err := modfile.ParseWork(goWorkFile, change.Tree, nil)
	if err != nil {
		return rootimpact.Unattributed(change, "go.work does not parse: %v", err)
	}
	if goWorkSettings(base) != goWorkSettings(tree) {
		return rootimpact.Every(change)
	}
	reached := map[string]bool{}
	added, removed := changedUses(base, tree)
	if removed {
		return rootimpact.Every(change)
	}
	for _, dir := range added {
		reached[dir] = true
		modulePath, selects, err := moduleAt(root, dir)
		if err != nil {
			return rootimpact.Unattributed(change, "go.work: %s is used, and its go.mod cannot be read: %v", dir, err)
		}
		if selects {
			return rootimpact.Every(change)
		}
		for _, project := range change.Projects {
			if requiresModule(root, project, modulePath) {
				reached[project] = true
			}
		}
	}
	return rootimpact.Some(change, reached)
}

// goWorkSettings renders what of a go.work applies to every module: the go
// version, the toolchain, the godebug settings and the replaces.
func goWorkSettings(work *modfile.WorkFile) string {
	var settings string
	if work.Go != nil {
		settings += "go " + work.Go.Version + "\n"
	}
	if work.Toolchain != nil {
		settings += "toolchain " + work.Toolchain.Name + "\n"
	}
	for _, debug := range work.Godebug {
		settings += "godebug " + debug.Key + "=" + debug.Value + "\n"
	}
	for _, replace := range work.Replace {
		settings += fmt.Sprintf("replace %s %s => %s %s\n", replace.Old.Path, replace.Old.Version, replace.New.Path, replace.New.Version)
	}
	return settings
}

// changedUses lists, sorted, the clean module directories the tree uses and
// the base does not, and reports whether the base uses one the tree does not.
func changedUses(base, tree *modfile.WorkFile) (added []string, removed bool) {
	uses := func(work *modfile.WorkFile) []string {
		dirs := make([]string, 0, len(work.Use))
		for _, use := range work.Use {
			dirs = append(dirs, path.Clean(filepath.ToSlash(use.Path)))
		}
		return dirs
	}
	before, after := uses(base), uses(tree)
	for _, dir := range before {
		if !slices.Contains(after, dir) {
			removed = true
		}
	}
	for _, dir := range after {
		if !slices.Contains(before, dir) {
			added = append(added, dir)
		}
	}
	slices.Sort(added)
	return slices.Compact(added), removed
}

// moduleAt reads the go.mod in dir, relative to root: its module path, and
// whether it requires, replaces or excludes anything, which the workspace's
// version selection then reads.
func moduleAt(root, dir string) (string, bool, error) {
	file := filepath.Join(root, filepath.FromSlash(dir), "go.mod")
	data, err := os.ReadFile(file) //nolint:gosec // a module directory go.work names
	if err != nil {
		return "", false, err
	}
	mod, err := modfile.Parse(file, data, nil)
	if err != nil {
		return "", false, err
	}
	if mod.Module == nil || mod.Module.Mod.Path == "" {
		return "", false, fmt.Errorf("%s/go.mod names no module", dir)
	}
	return mod.Module.Mod.Path, len(mod.Require)+len(mod.Replace)+len(mod.Exclude) > 0, nil
}

// requiresModule reports whether the go.mod of the project directory, relative
// to root, requires or replaces modulePath. A project whose go.mod cannot be
// read or parsed is reached.
func requiresModule(root, project, modulePath string) bool {
	file := filepath.Join(root, filepath.FromSlash(project), "go.mod")
	data, err := os.ReadFile(file) //nolint:gosec // an asked project directory
	if err != nil {
		return true
	}
	mod, err := modfile.ParseLax(file, data, nil)
	if err != nil {
		return true
	}
	for _, require := range mod.Require {
		if require.Mod.Path == modulePath {
			return true
		}
	}
	for _, replace := range mod.Replace {
		if replace.Old.Path == modulePath || replace.New.Path == modulePath {
			return true
		}
	}
	return false
}
