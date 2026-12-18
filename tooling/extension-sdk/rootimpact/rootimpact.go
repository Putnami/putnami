// Package rootimpact answers the reserved root-impact call
// (wsproto.RootImpactRequest) for an extension: for each changed root file,
// which of the asked projects read a changed part of it.
//
// An extension names one Comparer per root file it lists in its workspace
// adapter's rootImpact. Serve reads each asked file as it stands in the
// working directory and hands both sides to the file's comparer. A comparer
// errs wide: when it cannot tell which projects a change reaches, it answers
// Unattributed, and core keeps every project.
package rootimpact

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	wsproto "go.putnami.dev/protocol/workspace"
)

// Change is one changed root file: its bytes at the diff base and in the
// working directory, and the projects the extension watches it for.
type Change struct {
	// Path is the file's name at the workspace root.
	Path string
	// Base is the file at the diff base; BaseExists is false when it did not
	// exist there.
	Base       []byte
	BaseExists bool
	// Tree is the file in the working directory; TreeExists is false when
	// the change deleted it.
	Tree       []byte
	TreeExists bool
	// Projects are the asked project directories, sorted.
	Projects []string
}

// Comparer answers one changed file.
type Comparer func(Change) wsproto.RootImpactAnswer

// Serve handles the reserved root-impact call, and reports handled=false for
// any other argv. root is the workspace root, the working directory core runs
// the extension in. A file no comparer is named for is answered Unattributed.
func Serve(args []string, stdin io.Reader, stdout io.Writer, root string, comparers map[string]Comparer) (bool, error) {
	return wsproto.ServeRootImpact(args, stdin, stdout, func(request wsproto.RootImpactRequest) (wsproto.RootImpactResult, error) {
		return Answer(root, request, comparers)
	})
}

// Answer answers request against the tree at root.
func Answer(root string, request wsproto.RootImpactRequest, comparers map[string]Comparer) (wsproto.RootImpactResult, error) {
	result := wsproto.RootImpactResult{Version: wsproto.RootImpactProtocolVersion, Extension: request.Extension}
	for _, query := range request.Files {
		change := Change{Path: query.Path, Base: query.Base, BaseExists: !query.BaseAbsent, Projects: query.Projects}
		tree, err := os.ReadFile(filepath.Join(root, query.Path)) //nolint:gosec // a validated file name at the workspace root
		switch {
		case err == nil:
			change.Tree, change.TreeExists = tree, true
		case !os.IsNotExist(err):
			return wsproto.RootImpactResult{}, fmt.Errorf("read %s: %w", query.Path, err)
		}
		compare, ok := comparers[query.Path]
		if !ok {
			result.Files = append(result.Files, Unattributed(change, "this extension does not compare %s", query.Path))
			continue
		}
		result.Files = append(result.Files, compare(change))
	}
	return result, nil
}

// Every answers that the change reaches every asked project.
func Every(change Change) wsproto.RootImpactAnswer {
	return wsproto.RootImpactAnswer{Path: change.Path, Projects: slices.Clone(change.Projects)}
}

// None answers that the change reaches no asked project.
func None(change Change) wsproto.RootImpactAnswer {
	return wsproto.RootImpactAnswer{Path: change.Path}
}

// Some answers that the change reaches the asked projects reached names,
// sorted and named once; a project that was not asked is left out.
func Some(change Change, reached map[string]bool) wsproto.RootImpactAnswer {
	answer := wsproto.RootImpactAnswer{Path: change.Path}
	for _, project := range change.Projects {
		if reached[project] {
			answer.Projects = append(answer.Projects, project)
		}
	}
	return answer
}

// Unattributed answers that the extension cannot tell which projects the
// change reaches, and why.
func Unattributed(change Change, format string, args ...any) wsproto.RootImpactAnswer {
	reason := fmt.Sprintf(format, args...)
	if len(reason) > 4096 {
		cut := 4093
		for cut > 0 && !utf8.RuneStart(reason[cut]) {
			cut--
		}
		reason = reason[:cut] + "..."
	}
	return wsproto.RootImpactAnswer{Path: change.Path, Unattributed: reason}
}

// Members decodes a JSON object into its members. A missing file has no
// member.
func Members(data []byte, exists bool) (map[string]any, error) {
	members := map[string]any{}
	if !exists {
		return members, nil
	}
	if err := json.Unmarshal(data, &members); err != nil {
		return nil, err
	}
	if members == nil {
		return map[string]any{}, nil
	}
	return members, nil
}

// ChangedMembers lists, sorted, the names of the members whose decoded value
// differs between base and tree, added and removed members included.
func ChangedMembers(base, tree map[string]any) []string {
	var changed []string
	for name, value := range base {
		if other, ok := tree[name]; !ok || !reflect.DeepEqual(value, other) {
			changed = append(changed, name)
		}
	}
	for name := range tree {
		if _, ok := base[name]; !ok {
			changed = append(changed, name)
		}
	}
	sort.Strings(changed)
	return changed
}

// WorkspaceDocument compares putnami.workspace.json for the extension named
// extension, whose projects read the workspace's name and registries and the
// extension's own options:
//
//   - a change of `name`, `registries` or `options[extension]` reaches every
//     asked project;
//   - an entry added to `includes` reaches the asked projects it names, the
//     entry being the project's directory or one above it, or a glob that
//     matches one of them, and the asked projects whose directory holds it;
//     an entry removed reaches every asked project, since a project it held
//     leaves the graph its dependents read;
//   - a change of `$schema`, or one that changes no decoded value, reaches
//     none;
//   - any other change, another extension's options included, is
//     unattributed: core reads them, and this extension cannot tell which of
//     its projects they reach.
func WorkspaceDocument(extension string) Comparer {
	return func(change Change) wsproto.RootImpactAnswer {
		if !change.BaseExists || !change.TreeExists {
			return Every(change)
		}
		base, err := Members(change.Base, change.BaseExists)
		if err != nil {
			return Unattributed(change, "%s at the diff base does not parse: %v", change.Path, err)
		}
		tree, err := Members(change.Tree, change.TreeExists)
		if err != nil {
			return Unattributed(change, "%s does not parse: %v", change.Path, err)
		}
		reached := map[string]bool{}
		for _, member := range ChangedMembers(base, tree) {
			switch member {
			case "$schema":
			case "name", "registries":
				return Every(change)
			case "includes":
				added, removed := changedEntries(base[member], tree[member])
				if removed {
					return Every(change)
				}
				for _, entry := range added {
					for _, project := range change.Projects {
						if entryNames(entry, project) || entryUnder(entry, project) {
							reached[project] = true
						}
					}
				}
			case "options":
				baseOptions, _ := base[member].(map[string]any)
				treeOptions, _ := tree[member].(map[string]any)
				for _, key := range ChangedMembers(baseOptions, treeOptions) {
					if key != extension {
						return Unattributed(change, "%s: options[%q] changed, and %s cannot tell which of its projects read it", change.Path, key, extension)
					}
				}
				if !reflect.DeepEqual(baseOptions[extension], treeOptions[extension]) {
					return Every(change)
				}
			default:
				return Unattributed(change, "%s: %q changed, and %s cannot tell which of its projects read it", change.Path, member, extension)
			}
		}
		return Some(change, reached)
	}
}

// changedEntries lists the string entries the tree's list adds to the
// base's, and reports whether it removes one. A value that is not a list of
// strings removes every entry.
func changedEntries(base, tree any) (added []string, removed bool) {
	baseEntries, okBase := stringList(base)
	treeEntries, okTree := stringList(tree)
	if !okBase || !okTree {
		return nil, true
	}
	for _, entry := range baseEntries {
		if !slices.Contains(treeEntries, entry) {
			removed = true
		}
	}
	for _, entry := range treeEntries {
		if !slices.Contains(baseEntries, entry) {
			added = append(added, entry)
		}
	}
	return added, removed
}

// entryUnder reports whether a directory entry lies below the project
// directory, which then holds the entry's projects.
func entryUnder(entry, project string) bool {
	entry = strings.TrimPrefix(path.Clean(strings.TrimSpace(entry)), "./")
	return project == "." || strings.HasPrefix(entry, project+"/")
}

func stringList(value any) ([]string, bool) {
	if value == nil {
		return nil, true
	}
	items, ok := value.([]any)
	if !ok {
		return nil, false
	}
	list := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			return nil, false
		}
		list = append(list, text)
	}
	return list, true
}

// entryNames reports whether a directory entry, a path or a glob relative to
// the workspace root, names the project directory or one of its ancestors.
// "**" anywhere names every project.
func entryNames(entry, project string) bool {
	entry = strings.TrimSuffix(strings.TrimPrefix(path.Clean(strings.TrimSpace(entry)), "./"), "/")
	if entry == "." || strings.Contains(entry, "**") {
		return true
	}
	for dir := project; dir != "." && dir != "" && dir != "/"; dir = path.Dir(dir) {
		if dir == entry {
			return true
		}
		if matched, err := path.Match(entry, dir); err == nil && matched {
			return true
		}
	}
	return false
}
