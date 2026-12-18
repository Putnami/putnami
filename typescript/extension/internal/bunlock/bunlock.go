// Package bunlock reads, merges and writes the text lockfile of Bun, bun.lock,
// and lists the packages a pnpm, npm or Yarn lockfile resolves.
//
// A workspace install uses it to carry the resolved versions of a project's
// own lockfile into the workspace's bun.lock when the project joins a Bun
// workspace: Bun migrates the project's lockfile on its own (`bun pm migrate`),
// and Merge places the migrated packages in the workspace lock, under the
// member's package name where they differ from what the workspace resolved.
package bunlock

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// File is the name of Bun's text lockfile.
const File = "bun.lock"

// Lock is a parsed bun.lock. Fields keeps every top-level member in its order,
// with workspaces and packages held apart so a merge can edit them.
type Lock struct {
	// Fields are the top-level members other than workspaces and packages,
	// in file order, with the position of those two kept by order.
	Fields []Field
	// Workspaces maps a member path, "" for the root, to its entry.
	Workspaces map[string]json.RawMessage
	// WorkspaceOrder is the order of Workspaces in the file.
	WorkspaceOrder []string
	// Packages maps a package key to its entry.
	Packages map[string]json.RawMessage
	// order is the order of every top-level key, workspaces and packages
	// included.
	order []string
}

// Field is one top-level member of the lock.
type Field struct {
	Key   string
	Value json.RawMessage
}

const (
	keyWorkspaces = "workspaces"
	keyPackages   = "packages"
)

// New returns an empty lock.
func New() *Lock {
	return &Lock{Workspaces: map[string]json.RawMessage{}, Packages: map[string]json.RawMessage{}}
}

// Parse reads a bun.lock, which is JSON with trailing commas.
func Parse(data []byte) (*Lock, error) {
	clean := stripTrailingCommas(data)
	top, err := orderedObject(clean)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", File, err)
	}
	lock := &Lock{Workspaces: map[string]json.RawMessage{}, Packages: map[string]json.RawMessage{}}
	for _, field := range top {
		lock.order = append(lock.order, field.Key)
		switch field.Key {
		case keyWorkspaces:
			members, err := orderedObject(field.Value)
			if err != nil {
				return nil, fmt.Errorf("parse %s workspaces: %w", File, err)
			}
			for _, member := range members {
				lock.Workspaces[member.Key] = member.Value
				lock.WorkspaceOrder = append(lock.WorkspaceOrder, member.Key)
			}
		case keyPackages:
			if err := json.Unmarshal(field.Value, &lock.Packages); err != nil {
				return nil, fmt.Errorf("parse %s packages: %w", File, err)
			}
			if lock.Packages == nil {
				lock.Packages = map[string]json.RawMessage{}
			}
		default:
			lock.Fields = append(lock.Fields, field)
		}
	}
	return lock, nil
}

// Format writes the lock in the layout Bun writes: two-space indentation,
// trailing commas, the workspaces expanded and one line per package, packages
// ordered by depth then key.
func (l *Lock) Format() ([]byte, error) {
	// A member a merge added, such as the header of a new lock, goes
	// before the members the file held.
	var order []string
	for _, field := range l.Fields {
		if !contains(l.order, field.Key) {
			order = append(order, field.Key)
		}
	}
	order = append(order, l.order...)
	for _, key := range []string{keyWorkspaces, keyPackages} {
		if !contains(order, key) {
			order = append(order, key)
		}
	}
	fields := map[string]json.RawMessage{}
	for _, field := range l.Fields {
		fields[field.Key] = field.Value
	}
	var buf bytes.Buffer
	buf.WriteString("{\n")
	for i, key := range order {
		if i > 0 {
			buf.WriteString(",\n")
		}
		buf.WriteString("  " + quote(key) + ": ")
		switch key {
		case keyWorkspaces:
			buf.WriteString("{\n")
			for _, member := range l.workspaceKeys() {
				buf.WriteString("    " + quote(member) + ": ")
				if err := writeIndented(&buf, l.Workspaces[member], "    "); err != nil {
					return nil, fmt.Errorf("format workspace %q: %w", member, err)
				}
				buf.WriteString(",\n")
			}
			buf.WriteString("  }")
		case keyPackages:
			buf.WriteString("{\n")
			for i, pkg := range l.packageKeys() {
				if i > 0 {
					buf.WriteString("\n")
				}
				line, err := inline(l.Packages[pkg])
				if err != nil {
					return nil, fmt.Errorf("format package %q: %w", pkg, err)
				}
				buf.WriteString("    " + quote(pkg) + ": " + line + ",\n")
			}
			buf.WriteString("  }")
		default:
			if err := writeIndented(&buf, fields[key], "  "); err != nil {
				return nil, fmt.Errorf("format %q: %w", key, err)
			}
		}
	}
	buf.WriteString("\n}\n")
	return buf.Bytes(), nil
}

// workspaceKeys returns the workspaces in file order, then the new ones by
// path, the root first.
func (l *Lock) workspaceKeys() []string {
	keys := make([]string, 0, len(l.Workspaces))
	seen := map[string]bool{}
	for _, key := range l.WorkspaceOrder {
		if _, ok := l.Workspaces[key]; ok && !seen[key] {
			keys = append(keys, key)
			seen[key] = true
		}
	}
	var added []string
	for key := range l.Workspaces {
		if !seen[key] {
			added = append(added, key)
		}
	}
	sort.Strings(added)
	return append(keys, added...)
}

// packageKeys orders the packages as Bun does: by depth, then by key.
func (l *Lock) packageKeys() []string {
	keys := make([]string, 0, len(l.Packages))
	for key := range l.Packages {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		di, dj := len(Segments(keys[i])), len(Segments(keys[j]))
		if di != dj {
			return di < dj
		}
		return keys[i] < keys[j]
	})
	return keys
}

// Segments splits a package key into the package names of its path: the key
// "@a/b/c" is the package c under @a/b.
func Segments(key string) []string {
	parts := strings.Split(key, "/")
	var out []string
	for i := 0; i < len(parts); i++ {
		if strings.HasPrefix(parts[i], "@") && i+1 < len(parts) {
			out = append(out, parts[i]+"/"+parts[i+1])
			i++
			continue
		}
		out = append(out, parts[i])
	}
	return out
}

// Resolution is the first element of a package entry, such as
// "is-odd@3.0.0" or "a@workspace:apps/a".
func Resolution(entry json.RawMessage) string {
	var items []json.RawMessage
	if json.Unmarshal(entry, &items) != nil || len(items) == 0 {
		return ""
	}
	var resolution string
	if json.Unmarshal(items[0], &resolution) != nil {
		return ""
	}
	return resolution
}

// SplitSpec splits "name@version" into its name and version; a scoped name
// keeps its leading @.
func SplitSpec(spec string) (name, version string) {
	at := strings.Index(spec[min(1, len(spec)):], "@")
	if at < 0 {
		return spec, ""
	}
	at++
	return spec[:at], spec[at+1:]
}

// dependencyNames returns the names a package entry depends on: its
// dependencies, optional dependencies and peer dependencies.
func dependencyNames(entry json.RawMessage) []string {
	var items []json.RawMessage
	if json.Unmarshal(entry, &items) != nil {
		return nil
	}
	var names []string
	for _, item := range items {
		var meta map[string]json.RawMessage
		if json.Unmarshal(item, &meta) != nil {
			continue
		}
		for _, field := range []string{"dependencies", "optionalDependencies", "peerDependencies"} {
			var deps map[string]json.RawMessage
			if json.Unmarshal(meta[field], &deps) != nil {
				continue
			}
			for name := range deps {
				names = append(names, name)
			}
		}
	}
	sort.Strings(names)
	return names
}

// resolveFrom returns the key a dependency of the package at key resolves to
// in packages, as Bun looks it up: under the key, then under each ancestor,
// then at the top level. ok is false when no key holds it.
func resolveFrom(packages map[string]json.RawMessage, key, dep string) (string, bool) {
	segments := Segments(key)
	for depth := len(segments); depth >= 0; depth-- {
		candidate := strings.Join(append(append([]string{}, segments[:depth]...), dep), "/")
		if _, ok := packages[candidate]; ok {
			return candidate, true
		}
	}
	return "", false
}

// ErrNotStandalone is the error of a member lock that describes a workspace
// of several members.
var ErrNotStandalone = errors.New("the lockfile describes several workspace members")

// Merge adds a project's lock, migrated on its own, to the workspace lock as
// the member at path. It writes the project's root workspace entry as the
// member's, the member's own package entry, and every package of the project:
// at its own key when the workspace has none there or the same resolution,
// and under the member's package name when the workspace resolves it
// differently, or when a dependency would otherwise resolve to another
// version than the project's lock names. It returns the project's package
// keys whose dependencies still resolve differently, which the merge could
// not place.
func Merge(workspace, project *Lock, path string) (unplaced []string, err error) {
	root, ok := project.Workspaces[""]
	if !ok {
		return nil, fmt.Errorf("the project lock has no root workspace")
	}
	if len(project.Workspaces) > 1 {
		return nil, ErrNotStandalone
	}
	var member struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(root, &member); err != nil {
		return nil, fmt.Errorf("read the project workspace: %w", err)
	}
	if member.Name == "" {
		return nil, fmt.Errorf("the project at %s has no package name", path)
	}
	self, err := json.Marshal([]string{member.Name + "@workspace:" + path})
	if err != nil {
		return nil, err
	}
	direct := dependencyNames(root)

	// moved holds the top-level names placed under the member: first those
	// the workspace resolves differently, at their key or below it, then
	// those whose dependencies would resolve to another version.
	moved := map[string]bool{}
	for key, entry := range project.Packages {
		if existing, ok := workspace.Packages[key]; ok && Resolution(existing) != Resolution(entry) {
			moved[Segments(key)[0]] = true
		}
	}
	placed := func(key string) string {
		if moved[Segments(key)[0]] {
			return member.Name + "/" + key
		}
		return key
	}
	var merged map[string]json.RawMessage
	for {
		merged = make(map[string]json.RawMessage, len(workspace.Packages)+len(project.Packages)+1)
		for key, entry := range workspace.Packages {
			merged[key] = entry
		}
		for key, entry := range project.Packages {
			if _, ok := merged[placed(key)]; !ok || moved[Segments(key)[0]] {
				merged[placed(key)] = entry
			}
		}
		if _, ok := merged[member.Name]; !ok {
			merged[member.Name] = self
		}
		mismatched := mismatches(project.Packages, merged, member.Name, direct, placed)
		grew := false
		for _, key := range mismatched {
			if top := Segments(key)[0]; !moved[top] {
				moved[top] = true
				grew = true
			}
		}
		if !grew {
			unplaced = mismatched
			break
		}
	}
	workspace.Packages = merged
	workspace.Workspaces[path] = root
	sort.Strings(unplaced)
	return unplaced, nil
}

// mismatches returns the keys of the project packages, and the member's
// direct dependencies by name, whose dependencies resolve in merged to
// another resolution than in the project lock. A key in the result names the
// package that has to move: the dependent, or for a direct dependency the
// dependency itself.
func mismatches(project, merged map[string]json.RawMessage, member string, direct []string, placed func(string) string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(key string) {
		if !seen[key] {
			seen[key] = true
			out = append(out, key)
		}
	}
	for _, dep := range direct {
		want, ok := project[dep]
		if !ok {
			continue
		}
		got, ok := resolveFrom(merged, member, dep)
		if !ok || Resolution(merged[got]) != Resolution(want) {
			add(dep)
		}
	}
	for key, entry := range project {
		for _, dep := range dependencyNames(entry) {
			wantKey, ok := resolveFrom(project, key, dep)
			if !ok {
				continue
			}
			got, ok := resolveFrom(merged, placed(key), dep)
			if !ok || Resolution(merged[got]) != Resolution(project[wantKey]) {
				add(key)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// Resolved returns the "name@version" of every package the lock resolves,
// the names of all of them, and the names of those it resolves from
// elsewhere than a registry: a Git repository, a tarball or a path.
func (l *Lock) Resolved() (versions, names, elsewhere map[string]bool) {
	versions, names, elsewhere = map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, entry := range l.Packages {
		pkg := Package{}
		pkg.Name, pkg.Version = SplitSpec(Resolution(entry))
		if pkg.Name == "" {
			continue
		}
		names[pkg.Name] = true
		versions[pkg.String()] = true
		if !pkg.Registry() {
			elsewhere[pkg.Name] = true
		}
	}
	return versions, names, elsewhere
}

// inline writes a JSON value on one line as Bun writes a package entry:
// `[a, b]`, `{ "k": v, "l": w }` and `{}`, keys in their order.
func inline(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return "", fmt.Errorf("empty value")
	}
	switch raw[0] {
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return "", err
		}
		parts := make([]string, len(items))
		for i, item := range items {
			part, err := inline(item)
			if err != nil {
				return "", err
			}
			parts[i] = part
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	case '{':
		fields, err := orderedObject(raw)
		if err != nil {
			return "", err
		}
		if len(fields) == 0 {
			return "{}", nil
		}
		parts := make([]string, len(fields))
		for i, field := range fields {
			value, err := inline(field.Value)
			if err != nil {
				return "", err
			}
			parts[i] = quote(field.Key) + ": " + value
		}
		return "{ " + strings.Join(parts, ", ") + " }", nil
	default:
		var compact bytes.Buffer
		if err := json.Compact(&compact, raw); err != nil {
			return "", err
		}
		return compact.String(), nil
	}
}

func writeIndented(buf *bytes.Buffer, raw json.RawMessage, prefix string) error {
	var out bytes.Buffer
	if err := json.Indent(&out, raw, prefix, "  "); err != nil {
		return err
	}
	buf.Write(addTrailingCommas(out.Bytes()))
	return nil
}

// addTrailingCommas adds a comma after the last member of each multi-line
// object and array, as Bun writes them.
func addTrailingCommas(data []byte) []byte {
	lines := strings.Split(string(data), "\n")
	for i := 1; i < len(lines); i++ {
		closing := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(closing, "}") && !strings.HasPrefix(closing, "]") {
			continue
		}
		prev := strings.TrimRight(lines[i-1], " ")
		if strings.HasSuffix(prev, "{") || strings.HasSuffix(prev, "[") || strings.HasSuffix(prev, ",") {
			continue
		}
		lines[i-1] = prev + ","
	}
	return []byte(strings.Join(lines, "\n"))
}

// stripTrailingCommas drops each comma that only whitespace separates from a
// closing brace or bracket, outside strings.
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
			out = append(out, c)
			continue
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

// orderedObject decodes a JSON object into its members, in order.
func orderedObject(data []byte) ([]Field, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, fmt.Errorf("not an object")
	}
	var fields []Field
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := tok.(string)
		if !ok {
			return nil, fmt.Errorf("object key is not a string")
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		fields = append(fields, Field{Key: key, Value: value})
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return fields, nil
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}
