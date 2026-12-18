package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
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
// And its answer to the reserved root-share call: the digest of the part of
// bun.lock each project installs, the file the manifest lists in
// workspace.rootShares.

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
// reaches every project, and a project whose closure cannot be read in either
// version, because the lock does not list it as a workspace or an entry it
// installs has a layout the closure does not read, is reached.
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
		before, errBefore := base.closure(project)
		after, errAfter := tree.closure(project)
		if errBefore != nil || errAfter != nil || !maps.Equal(before, after) {
			reached[project] = true
		}
	}
	return rootimpact.Some(change, reached)
}

// handleRootShare answers core's reserved root-share call, and reports
// handled=false for every other argv.
func handleRootShare(args []string, stdin io.Reader, stdout io.Writer) (bool, error) {
	return rootimpact.ServeShares(args, stdin, stdout, typeScriptRootSharers)
}

// typeScriptRootSharers name the sharer of each root file the manifest lists
// in workspace.rootShares.
var typeScriptRootSharers = map[string]rootimpact.Sharer{
	bunLockFile: shareBunLock,
}

// bunLockShareTag opens every bun.lock share digest, so a change of what a
// share covers is a new tag rather than a silent collision.
const bunLockShareTag = "bun.lock/share/v2"

// shareBunLock digests, for each asked project, the bun.lock entries it
// installs: the members every package installs under, the root workspace,
// whose dependencies are hoisted for every package, and the project's
// closure. A digest therefore moves exactly when compareBunLock reaches its
// project, and it reads nothing of the other asked projects. A lock that does
// not parse or holds a member every package does not install under is
// unattributed: core keys every asked project on the whole file. A project
// whose closure cannot be read, because the lock does not list it as a
// workspace or an entry it installs has a layout the closure does not read,
// is unattributed alone: core keys that project on the whole file.
func shareBunLock(share rootimpact.Share) wsproto.RootShareAnswer {
	lock, err := parseBunLock(share.Content)
	if err != nil {
		return rootimpact.UnattributedShare(share, "bun.lock does not parse: %v", err)
	}
	members := slices.Sorted(maps.Keys(lock.others))
	for _, member := range members {
		if !bunLockEveryMembers[member] {
			return rootimpact.UnattributedShare(share, "bun.lock: @putnami/typescript cannot tell which projects read %q", member)
		}
	}
	// Every share opens with what every package installs under: the members,
	// keyed by name with their decoded value re-encoded, which sorts its
	// keys, and the root workspace entry.
	var common bytes.Buffer
	writeShareField(&common, bunLockShareTag)
	for _, member := range members {
		value, _ := json.Marshal(lock.others[member]) // a decoded JSON value always encodes
		writeShareField(&common, "m:"+member)
		writeShareField(&common, string(value))
	}
	writeShareField(&common, "root")
	writeShareField(&common, string(lock.workspaces[""]))
	answer := wsproto.RootShareAnswer{Path: share.Path}
	for _, project := range share.Projects {
		closure, err := lock.closure(project)
		if err != nil {
			answer.Shares = append(answer.Shares, rootimpact.UnattributedProject(project, "%v", err))
			continue
		}
		digest := sha256.New()
		_, _ = digest.Write(common.Bytes())
		for _, key := range slices.Sorted(maps.Keys(closure)) {
			writeShareField(digest, key)
			writeShareField(digest, closure[key])
		}
		answer.Shares = append(answer.Shares, wsproto.RootShare{Project: project, Digest: hex.EncodeToString(digest.Sum(nil))})
	}
	return answer
}

// writeShareField writes one length-prefixed field of a share digest, so no
// two field sequences write the same bytes. Neither a hash nor a buffer fails
// a write.
func writeShareField(w io.Writer, field string) {
	_, _ = w.Write(binary.BigEndian.AppendUint64(nil, uint64(len(field))))
	_, _ = io.WriteString(w, field)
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

// bunPackageInfo is the dependency part of a package entry's info object.
type bunPackageInfo struct {
	Dependencies         map[string]string `json:"dependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
	PeerDependencies     map[string]string `json:"peerDependencies"`
}

// readBunPackage reads a package entry by the layout Bun writes for its kind:
//
//   - a workspace package: [ident], whose ident is name@workspace:dir;
//   - a registry package: [ident, registry, {info}, integrity];
//   - a root, folder (file:), symlink (link:) or tarball package:
//     [ident, {info}];
//   - a git or github package: [ident, {info}, tag].
//
// It returns the directory of a workspace package, or the dependencies the
// info object of any other names, and an error for an entry of another layout
// or whose info object does not decode.
func readBunPackage(raw json.RawMessage) (dir string, workspace bool, info bunPackageInfo, err error) {
	var fields []json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return "", false, info, fmt.Errorf("not an array: %w", err)
	}
	var ident string
	if len(fields) == 0 || json.Unmarshal(fields[0], &ident) != nil {
		return "", false, info, errors.New("it does not open with its name and resolution")
	}
	if _, dir, ok := strings.Cut(ident, "@workspace:"); ok {
		if len(fields) != 1 {
			return "", false, info, fmt.Errorf("a workspace entry of %d elements", len(fields))
		}
		return dir, true, info, nil
	}
	kinds := make([]byte, len(fields))
	for i, field := range fields {
		if trimmed := bytes.TrimSpace(field); len(trimmed) > 0 {
			kinds[i] = trimmed[0]
		}
	}
	var at int
	switch string(kinds) {
	case `""{"`:
		at = 2
	case `"{`, `"{"`:
		at = 1
	default:
		return "", false, info, fmt.Errorf("a layout of %d elements Bun does not write", len(fields))
	}
	if err := json.Unmarshal(fields[at], &info); err != nil {
		return "", false, info, fmt.Errorf("its info object does not decode: %w", err)
	}
	return "", false, info, nil
}

// closure returns the raw entries a project installs, keyed by "w:" and its
// workspace path or "p:" and its package key. It fails when the lock lists no
// workspace at the project's directory, and when it cannot read an entry the
// project installs, such as a package entry of a layout readBunPackage does
// not know, whose own dependencies it would leave out. It visits dependencies
// in name order, so the same lock fails with the same error.
func (l *bunLock) closure(project string) (map[string]string, error) {
	if _, ok := l.workspaces[project]; !ok || project == "." {
		return nil, fmt.Errorf("bun.lock lists no workspace at %s", project)
	}
	entries := map[string]string{}
	var visitWorkspace func(dir string) error
	var visitPackage func(key string) error
	follow := func(from string, deps ...map[string]string) error {
		var names []string
		for _, set := range deps {
			names = append(names, slices.Collect(maps.Keys(set))...)
		}
		slices.Sort(names)
		for _, name := range slices.Compact(names) {
			if key, ok := l.resolve(from, name); ok {
				if err := visitPackage(key); err != nil {
					return err
				}
			}
		}
		return nil
	}
	visitWorkspace = func(dir string) error {
		if _, seen := entries["w:"+dir]; seen {
			return nil
		}
		raw := l.workspaces[dir]
		entries["w:"+dir] = string(raw)
		var entry bunWorkspaceEntry
		if err := json.Unmarshal(raw, &entry); err != nil {
			return fmt.Errorf("bun.lock: @putnami/typescript cannot read the workspace entry at %s: %w", dir, err)
		}
		return follow(entry.Name, entry.Dependencies, entry.DevDependencies, entry.OptionalDependencies, entry.PeerDependencies)
	}
	visitPackage = func(key string) error {
		if _, seen := entries["p:"+key]; seen {
			return nil
		}
		raw := l.packages[key]
		entries["p:"+key] = string(raw)
		dir, workspace, info, err := readBunPackage(raw)
		if err != nil {
			return fmt.Errorf("bun.lock: @putnami/typescript cannot read the package entry %q: %w", key, err)
		}
		if workspace {
			if _, listed := l.workspaces[dir]; !listed {
				return fmt.Errorf("bun.lock lists no workspace at %s, where the package entry %q resolves", dir, key)
			}
			return visitWorkspace(dir)
		}
		return follow(key, info.Dependencies, info.OptionalDependencies, info.PeerDependencies)
	}
	if err := visitWorkspace(project); err != nil {
		return nil, err
	}
	return entries, nil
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
