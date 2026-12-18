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
	"path"
	"slices"
	"strings"

	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/rootshare"
)

// The TypeScript answer to the reserved root-share call: the digest of the
// part each project reads of bun.lock, of the root package.json and of
// putnami.workspace.json, the files the manifest lists in
// workspace.rootShares. Core keys a task on its project's share, and
// --impacted selects a project when its share moved.

// bunLockFile is the text lockfile Bun writes.
const bunLockFile = "bun.lock"

// bunLockEveryMembers are the bun.lock members every package installs under:
// a change of one reaches every asked project.
var bunLockEveryMembers = map[string]bool{
	"lockfileVersion": true, "configVersion": true, "overrides": true, "patchedDependencies": true,
	"trustedDependencies": true, "catalog": true, "catalogs": true,
}

// handleRootShare answers core's reserved root-share call, and reports
// handled=false for every other argv.
func handleRootShare(args []string, stdin io.Reader, stdout io.Writer) (bool, error) {
	return rootshare.Serve(args, stdin, stdout, typeScriptRootSharers)
}

// typeScriptRootSharers name the sharer of each root file the manifest lists
// in workspace.rootShares.
var typeScriptRootSharers = map[string]rootshare.Sharer{
	bunLockFile:              shareBunLock,
	workspaceMarkerFile:      shareRootPackageJSON,
	"putnami.workspace.json": rootshare.WorkspaceDocument(tsExtensionName),
}

// bunLockShareTag opens every bun.lock share digest, so a change of what a
// share covers is a new tag rather than a silent collision.
const bunLockShareTag = "bun.lock/share/v2"

// shareBunLock digests, for each asked project, the bun.lock entries it
// installs: the members every package installs under, the root workspace,
// whose dependencies are hoisted for every package, and the project's
// closure. A digest therefore moves when an entry the project installs moved,
// and it reads nothing of the other asked projects. A lock that does
// not parse or holds a member every package does not install under is
// unattributed: core keys every asked project on the whole file. A project
// whose closure cannot be read, because the lock does not list it as a
// workspace or an entry it installs has a layout the closure does not read,
// is unattributed alone: core keys that project on the whole file.
func shareBunLock(share rootshare.Share) wsproto.RootShareAnswer {
	lock, err := parseBunLock(share.Content)
	if err != nil {
		return rootshare.UnattributedShare(share, "bun.lock does not parse: %v", err)
	}
	members := slices.Sorted(maps.Keys(lock.others))
	for _, member := range members {
		if !bunLockEveryMembers[member] {
			return rootshare.UnattributedShare(share, "bun.lock: @putnami/typescript cannot tell which projects read %q", member)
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
			answer.Shares = append(answer.Shares, rootshare.UnattributedProject(project, "%v", err))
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

// rootPackageJSONMetadataMembers are the root package.json members no
// package reads.
var rootPackageJSONMetadataMembers = map[string]bool{
	"name": true, "version": true, "description": true, "license": true, "author": true, "contributors": true,
	"repository": true, "homepage": true, "bugs": true, "keywords": true, "funding": true, "private": true,
}

// rootPackageJSONShareTag opens every root package.json share digest.
const rootPackageJSONShareTag = "package.json/share/v1"

// shareRootPackageJSON digests, for each asked project, what it reads of the
// root package.json: every member but package metadata, among them those
// every package installs or runs under and any member this extension does not
// know, the other members of `workspaces`, and the workspace patterns that
// match the project. A pattern that spans directories or negates, or that
// does not parse, reaches every project. So a pattern added or removed reaches
// the projects it matches, a package leaving the workspace reaches its
// dependents through bun.lock, and any other change reaches every project. A
// manifest that does not parse is unattributed.
func shareRootPackageJSON(share rootshare.Share) wsproto.RootShareAnswer {
	members, err := rootshare.Members(share.Content)
	if err != nil {
		return rootshare.UnattributedShare(share, "package.json does not parse: %v", err)
	}
	common := &rootshare.Digest{}
	common.Field(rootPackageJSONShareTag)
	var patterns []string
	for _, member := range slices.Sorted(maps.Keys(members)) {
		switch {
		case rootPackageJSONMetadataMembers[member]:
		case member == "workspaces":
			list, others := workspacePatterns(members[member])
			common.Member(member, others)
			patterns = slices.Compact(slices.Sorted(slices.Values(list)))
		default:
			common.Member(member, members[member])
		}
	}
	var scoped []string
	for _, pattern := range patterns {
		if strings.Contains(pattern, "**") || strings.HasPrefix(pattern, "!") {
			common.Field("w:" + pattern)
			continue
		}
		scoped = append(scoped, pattern)
	}
	answer := wsproto.RootShareAnswer{Path: share.Path}
	for _, project := range share.Projects {
		digest := common.Clone()
		for _, pattern := range scoped {
			if matched, err := path.Match(strings.TrimPrefix(pattern, "./"), project); err != nil || matched {
				digest.Field("w:" + pattern)
			}
		}
		answer.Shares = append(answer.Shares, wsproto.RootShare{Project: project, Digest: digest.Sum()})
	}
	return answer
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
