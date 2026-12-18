package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"reflect"
	"slices"
	"sort"
	"strings"

	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/rootimpact"
)

// The TypeScript answer to the reserved root-impact call: which projects a
// change of bun.lock, of the root package.json or of putnami.workspace.json
// reaches. The manifest lists the same three files in workspace.rootImpact.

// bunLockFile is the text lockfile Bun writes.
const bunLockFile = "bun.lock"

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
	return rootimpact.Serve(args, stdin, stdout, root, typeScriptRootComparers)
}

// typeScriptRootComparers name the comparer of each root file the manifest
// lists in workspace.rootImpact.
var typeScriptRootComparers = map[string]rootimpact.Comparer{
	bunLockFile:              compareBunLock,
	workspaceMarkerFile:      compareRootPackageJSON,
	"putnami.workspace.json": rootimpact.WorkspaceDocument(tsExtensionName),
}

// bunLockEveryMembers are the bun.lock members every package installs under:
// a change of one reaches every asked project.
var bunLockEveryMembers = map[string]bool{
	"lockfileVersion": true, "configVersion": true, "overrides": true, "patchedDependencies": true,
	"trustedDependencies": true, "catalog": true, "catalogs": true,
}

// compareBunLock reaches a project when the lock entries it installs moved:
// its own workspace entry, the entries of the packages its dependencies
// resolve to, transitively, and the workspace entries of the workspace
// packages among them. A change of the root workspace, whose dependencies are
// hoisted for every package, or of a member every package installs under,
// reaches every project, and a project the lock does not list as a workspace
// in both versions is reached.
func compareBunLock(change rootimpact.Change) wsproto.RootImpactAnswer {
	if !change.BaseExists || !change.TreeExists {
		return rootimpact.Every(change)
	}
	base, err := parseBunLock(change.Base)
	if err != nil {
		return rootimpact.Unattributed(change, "bun.lock at the diff base does not parse: %v", err)
	}
	tree, err := parseBunLock(change.Tree)
	if err != nil {
		return rootimpact.Unattributed(change, "bun.lock does not parse: %v", err)
	}
	changed := rootimpact.ChangedMembers(base.others, tree.others)
	for _, member := range changed {
		if !bunLockEveryMembers[member] {
			return rootimpact.Unattributed(change, "bun.lock: %q changed, and @putnami/typescript cannot tell which projects read it", member)
		}
	}
	if len(changed) > 0 || !bytes.Equal(base.workspaces[""], tree.workspaces[""]) {
		return rootimpact.Every(change)
	}
	reached := map[string]bool{}
	for _, project := range change.Projects {
		before, okBefore := base.closure(project)
		after, okAfter := tree.closure(project)
		if !okBefore || !okAfter || !reflect.DeepEqual(before, after) {
			reached[project] = true
		}
	}
	return rootimpact.Some(change, reached)
}

// bunLock is the part of a text bun.lock a comparison reads: the raw entry of
// each workspace and of each package, and the other members decoded.
type bunLock struct {
	workspaces map[string]json.RawMessage
	packages   map[string]json.RawMessage
	others     map[string]any
}

// parseBunLock decodes a text bun.lock, which is JSON with trailing commas.
func parseBunLock(data []byte) (*bunLock, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(stripTrailingCommas(data), &members); err != nil {
		return nil, err
	}
	lock := &bunLock{others: map[string]any{}}
	for name, raw := range members {
		switch name {
		case "workspaces":
			if err := json.Unmarshal(raw, &lock.workspaces); err != nil {
				return nil, fmt.Errorf("workspaces: %w", err)
			}
		case "packages":
			if err := json.Unmarshal(raw, &lock.packages); err != nil {
				return nil, fmt.Errorf("packages: %w", err)
			}
		default:
			var value any
			if err := json.Unmarshal(raw, &value); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			lock.others[name] = value
		}
	}
	for key, raw := range lock.workspaces {
		lock.workspaces[key] = compactLockJSON(raw)
	}
	for key, raw := range lock.packages {
		lock.packages[key] = compactLockJSON(raw)
	}
	return lock, nil
}

// bunWorkspaceEntry is the part of a workspace entry the closure follows.
type bunWorkspaceEntry struct {
	Name                 string            `json:"name"`
	Dependencies         map[string]string `json:"dependencies"`
	DevDependencies      map[string]string `json:"devDependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
	PeerDependencies     map[string]string `json:"peerDependencies"`
}

// bunPackageInfo is the dependency part of a package entry's third element.
type bunPackageInfo struct {
	Dependencies         map[string]string `json:"dependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
	PeerDependencies     map[string]string `json:"peerDependencies"`
}

// closure returns the raw entries a project installs, keyed by "w:" and its
// workspace path or "p:" and its package key, and false when the lock lists
// no workspace at the project's directory.
func (l *bunLock) closure(project string) (map[string]string, bool) {
	if _, ok := l.workspaces[project]; !ok || project == "." {
		return nil, false
	}
	entries := map[string]string{}
	var visitWorkspace func(dir string)
	var visitPackage func(key string)
	follow := func(from string, deps ...map[string]string) {
		for _, set := range deps {
			for name := range set {
				if key, ok := l.resolve(from, name); ok {
					visitPackage(key)
				}
			}
		}
	}
	visitWorkspace = func(dir string) {
		if _, seen := entries["w:"+dir]; seen {
			return
		}
		raw := l.workspaces[dir]
		entries["w:"+dir] = string(raw)
		var entry bunWorkspaceEntry
		_ = json.Unmarshal(raw, &entry)
		follow(entry.Name, entry.Dependencies, entry.DevDependencies, entry.OptionalDependencies, entry.PeerDependencies)
	}
	visitPackage = func(key string) {
		if _, seen := entries["p:"+key]; seen {
			return
		}
		raw := l.packages[key]
		entries["p:"+key] = string(raw)
		var fields []json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || len(fields) == 0 {
			return
		}
		var ident string
		_ = json.Unmarshal(fields[0], &ident)
		if _, dir, ok := strings.Cut(ident, "@workspace:"); ok {
			if _, listed := l.workspaces[dir]; listed {
				visitWorkspace(dir)
			}
			return
		}
		if len(fields) > 2 {
			var info bunPackageInfo
			if json.Unmarshal(fields[2], &info) == nil {
				follow(key, info.Dependencies, info.OptionalDependencies, info.PeerDependencies)
			}
		}
	}
	visitWorkspace(project)
	return entries, true
}

// resolve finds the package key a dependency name resolves to from the
// package key from: the entry nested under from or under one of its
// ancestors, else the hoisted one.
func (l *bunLock) resolve(from, name string) (string, bool) {
	parts := packageKeyParts(from)
	for i := len(parts); i > 0; i-- {
		key := strings.Join(parts[:i], "/") + "/" + name
		if _, ok := l.packages[key]; ok {
			return key, true
		}
	}
	_, ok := l.packages[name]
	return name, ok
}

// packageKeyParts splits a package key into its package names: a scoped name
// is one part.
func packageKeyParts(key string) []string {
	if key == "" {
		return nil
	}
	segments := strings.Split(key, "/")
	var parts []string
	for i := 0; i < len(segments); i++ {
		if strings.HasPrefix(segments[i], "@") && i+1 < len(segments) {
			parts = append(parts, segments[i]+"/"+segments[i+1])
			i++
			continue
		}
		parts = append(parts, segments[i])
	}
	return parts
}

// rootPackageJSONEveryMembers are the root package.json members every package
// installs or runs under.
var rootPackageJSONEveryMembers = map[string]bool{
	"dependencies": true, "devDependencies": true, "optionalDependencies": true, "peerDependencies": true,
	"overrides": true, "resolutions": true, "packageManager": true, "engines": true, "trustedDependencies": true,
	"patchedDependencies": true, "type": true, "catalog": true, "catalogs": true,
}

// rootPackageJSONMetadataMembers are the root package.json members no
// package reads.
var rootPackageJSONMetadataMembers = map[string]bool{
	"name": true, "version": true, "description": true, "license": true, "author": true, "contributors": true,
	"repository": true, "homepage": true, "bugs": true, "keywords": true, "funding": true, "private": true,
}

// compareRootPackageJSON attributes a change of the root package.json: a
// workspace pattern added to `workspaces` reaches the projects it matches,
// and one removed, or one that spans directories or negates, every project,
// since a package that leaves the workspace leaves the graph its dependents
// read; a member every package installs or runs under reaches
// every project, package metadata reaches none, and the root project, when it
// is asked, reads its whole manifest.
func compareRootPackageJSON(change rootimpact.Change) wsproto.RootImpactAnswer {
	if !change.BaseExists || !change.TreeExists {
		return rootimpact.Every(change)
	}
	base, err := rootimpact.Members(change.Base, true)
	if err != nil {
		return rootimpact.Unattributed(change, "package.json at the diff base does not parse: %v", err)
	}
	tree, err := rootimpact.Members(change.Tree, true)
	if err != nil {
		return rootimpact.Unattributed(change, "package.json does not parse: %v", err)
	}
	changed := rootimpact.ChangedMembers(base, tree)
	reached := map[string]bool{}
	if len(changed) > 0 {
		reached["."] = true
	}
	for _, member := range changed {
		switch {
		case rootPackageJSONMetadataMembers[member]:
		case rootPackageJSONEveryMembers[member]:
			return rootimpact.Every(change)
		case member == "workspaces":
			basePatterns, baseOthers := workspacePatterns(base[member])
			treePatterns, treeOthers := workspacePatterns(tree[member])
			if !reflect.DeepEqual(baseOthers, treeOthers) {
				return rootimpact.Every(change)
			}
			for _, pattern := range symmetricDifference(basePatterns, treePatterns) {
				if !slices.Contains(treePatterns, pattern) || strings.Contains(pattern, "**") || strings.HasPrefix(pattern, "!") {
					return rootimpact.Every(change)
				}
				for _, project := range change.Projects {
					if matched, err := path.Match(strings.TrimPrefix(pattern, "./"), project); err != nil || matched {
						reached[project] = true
					}
				}
			}
		default:
			return rootimpact.Unattributed(change, "package.json: %q changed, and @putnami/typescript cannot tell which projects read it", member)
		}
	}
	return rootimpact.Some(change, reached)
}

// workspacePatterns reads `workspaces`: a list of patterns, or an object
// whose `packages` is that list. The other members of the object come back
// apart.
func workspacePatterns(value any) ([]string, map[string]any) {
	others := map[string]any{}
	if object, ok := value.(map[string]any); ok {
		for key, member := range object {
			if key != "packages" {
				others[key] = member
			}
		}
		value = object["packages"]
	}
	list, _ := value.([]any)
	patterns := make([]string, 0, len(list))
	for _, item := range list {
		if text, ok := item.(string); ok {
			patterns = append(patterns, text)
		} else {
			others["packages"] = list
		}
	}
	return patterns, others
}

// symmetricDifference lists, sorted, the entries only one of two lists holds.
func symmetricDifference(a, b []string) []string {
	count := map[string]int{}
	for _, entry := range a {
		count[entry] |= 1
	}
	for _, entry := range b {
		count[entry] |= 2
	}
	var out []string
	for entry, sides := range count {
		if sides != 3 {
			out = append(out, entry)
		}
	}
	sort.Strings(out)
	return out
}

// stripTrailingCommas removes each comma that closes an object or an array,
// outside strings, so a text bun.lock decodes as JSON.
func stripTrailingCommas(data []byte) []byte {
	out := make([]byte, 0, len(data))
	inString, escaped := false, false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inString {
			out = append(out, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
		}
		if c == ',' {
			j := i + 1
			for j < len(data) && (data[j] == ' ' || data[j] == '\n' || data[j] == '\r' || data[j] == '\t') {
				j++
			}
			if j < len(data) && (data[j] == '}' || data[j] == ']') {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

// compactLockJSON drops the insignificant whitespace of a raw value, so two
// entries that differ only in layout compare equal.
func compactLockJSON(raw json.RawMessage) json.RawMessage {
	var buffer bytes.Buffer
	if json.Compact(&buffer, raw) != nil {
		return raw
	}
	return buffer.Bytes()
}
