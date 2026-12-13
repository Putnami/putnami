package cachekey

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/tooling/cli/internal/fileindex"
)

// Machine files are the files outside the workspace a catalogue names: the
// configuration a tool reads under the user's home, in /etc or in a
// directory above the workspace root. Their content, without the parts an
// exclusion names, is in the key of the extension's cached tasks.

// The digests a machine file folds when it has no content to fold.
const (
	machineFileAbsent     = "absent"
	machineFileUnreadable = "unreadable"
)

// resolveMachineFilePaths returns the absolute paths a catalogued machine
// file names under env, for a workspace at root: one path, one per directory
// above the root for an {ancestors}/ path, and every existing file a path
// with a `*` matches, in path order. An {env:NAME} path whose
// variable is unset or empty uses the declared default; a path whose
// placeholder cannot be resolved names nothing.
func resolveMachineFilePaths(file extensionproto.MachineFile, env []string, root string) []string {
	var resolved []string
	for _, p := range placeMachineFile(file, env, root) {
		if !strings.Contains(p, "*") {
			resolved = append(resolved, p)
			continue
		}
		matches, err := filepath.Glob(p)
		if err != nil {
			continue
		}
		sort.Strings(matches)
		resolved = append(resolved, matches...)
	}
	return resolved
}

// placeMachineFile returns the paths file names under env once its
// placeholder is resolved, globs left as written.
func placeMachineFile(file extensionproto.MachineFile, env []string, root string) []string {
	value := file.Path
	if strings.HasPrefix(value, "{env:") {
		end := strings.Index(value, "}")
		name := value[len("{env:"):end]
		if v := envLookup(env, name); v != "" {
			value = v + value[end+1:]
		} else if file.Default != "" {
			value = file.Default
		} else {
			return nil
		}
	}
	home := envLookup(env, "HOME")
	switch {
	case strings.HasPrefix(value, "{home}"):
		if home == "" {
			return nil
		}
		return []string{filepath.Join(home, value[len("{home}"):])}
	case strings.HasPrefix(value, "{xdgConfig}"):
		config := envLookup(env, "XDG_CONFIG_HOME")
		if config == "" {
			if home == "" {
				return nil
			}
			config = filepath.Join(home, ".config")
		}
		return []string{filepath.Join(config, value[len("{xdgConfig}"):])}
	case strings.HasPrefix(value, "{ancestors}/"):
		if root == "" {
			return nil
		}
		rel := filepath.FromSlash(value[len("{ancestors}/"):])
		var paths []string
		dir := filepath.Dir(filepath.Clean(root))
		for {
			paths = append(paths, filepath.Join(dir, rel))
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
		return paths
	case filepath.IsAbs(value):
		return []string{filepath.Clean(value)}
	}
	return nil
}

// machineFileDigest returns the digest of the file at p once file's
// exclusions are applied, through the file index, or a sentinel for a missing
// or unreadable file.
func machineFileDigest(p string, file extensionproto.MachineFile) string {
	info, err := os.Stat(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return machineFileAbsent
		}
		return machineFileUnreadable
	}
	if info.IsDir() {
		return machineFileUnreadable
	}
	excludes, _ := json.Marshal(file.Exclude)
	digest, err := fileindex.Digest(p, "machine-file/"+string(excludes), func() ([]byte, error) {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		for _, exclude := range file.Exclude {
			data = projectMachineFile(data, exclude)
		}
		sum := sha256.Sum256(data)
		return sum[:], nil
	})
	if err != nil {
		return machineFileUnreadable
	}
	return hex.EncodeToString(digest)
}

// projectMachineFile removes from data the parts exclude names. A file the
// projection cannot parse keeps none of its content: its digest then moves
// only with its parse failure, never with a credential it may hold.
func projectMachineFile(data []byte, exclude extensionproto.MachineFileExclude) []byte {
	switch exclude.Kind {
	case extensionproto.MachineFileExcludeXML:
		return projectXML(data, exclude.Match)
	case extensionproto.MachineFileExcludeJSON:
		return projectJSON(data, exclude.Match)
	case extensionproto.MachineFileExcludeProperties, extensionproto.MachineFileExcludeINI:
		return projectKeyLines(data, exclude.Match)
	case extensionproto.MachineFileExcludeTOML:
		return projectTOML(data, exclude.Match)
	}
	return data
}

// unparsable is what a projection returns for content it cannot read.
var unparsable = []byte("\x00unparsable")

// projectXML drops every element whose path from the root, its local names
// joined by slashes, equals a match.
func projectXML(data []byte, match []string) []byte {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var out bytes.Buffer
	encoder := xml.NewEncoder(&out)
	var stack []string
	skipDepth := 0
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return unparsable
		}
		switch t := token.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name.Local)
			if skipDepth == 0 && matchesPath(strings.Join(stack, "/"), match) {
				skipDepth = len(stack)
			}
		case xml.EndElement:
			if skipDepth > 0 && len(stack) == skipDepth {
				skipDepth = 0
				stack = stack[:len(stack)-1]
				continue
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
		if skipDepth > 0 {
			continue
		}
		if err := encoder.EncodeToken(xml.CopyToken(token)); err != nil {
			return unparsable
		}
	}
	if err := encoder.Flush(); err != nil {
		return unparsable
	}
	return out.Bytes()
}

// projectJSON drops every member whose slash-joined key path equals a match,
// and returns the canonical encoding of the rest.
func projectJSON(data []byte, match []string) []byte {
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return unparsable
	}
	value = dropJSONPaths(value, "", match)
	out, err := json.Marshal(value)
	if err != nil {
		return unparsable
	}
	return out
}

func dropJSONPaths(value any, prefix string, match []string) any {
	object, ok := value.(map[string]any)
	if !ok {
		return value
	}
	for key, member := range object {
		p := key
		if prefix != "" {
			p = prefix + "/" + key
		}
		if matchesPath(p, match) {
			delete(object, key)
			continue
		}
		object[key] = dropJSONPaths(member, p, match)
	}
	return object
}

// projectKeyLines drops every `key=value`, `key: value` or `key value` line
// whose key matches a glob, case-insensitively, as properties and ini files
// spell credentials in any case.
func projectKeyLines(data []byte, match []string) []byte {
	var out bytes.Buffer
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		key := trimmed
		if i := strings.IndexAny(trimmed, "=: \t"); i >= 0 {
			key = trimmed[:i]
		}
		if key != "" && matchesKeyGlob(strings.ToLower(key), match) {
			continue
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	if scanner.Err() != nil {
		return unparsable
	}
	return out.Bytes()
}

// projectTOML drops, line by line, every key whose table path joined with
// its key by slashes equals a match, every table whose path equals one, and
// every line that assigns a match's last segment inside an inline table: it
// may drop more than the match names, never less.
func projectTOML(data []byte, match []string) []byte {
	var out bytes.Buffer
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	table := ""
	skipping := false
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			header := strings.Trim(trimmed, "[] \t")
			table = strings.ReplaceAll(unquoteTOMLKey(header), ".", "/")
			skipping = matchesPath(table, match)
			if skipping {
				continue
			}
			out.WriteString(line)
			out.WriteByte('\n')
			continue
		}
		if skipping {
			continue
		}
		if key, _, ok := strings.Cut(trimmed, "="); ok && !strings.HasPrefix(trimmed, "#") {
			p := strings.ReplaceAll(unquoteTOMLKey(strings.TrimSpace(key)), ".", "/")
			if table != "" {
				p = table + "/" + p
			}
			if matchesPath(p, match) || assignsInlineLeaf(trimmed, match) {
				continue
			}
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	if scanner.Err() != nil {
		return unparsable
	}
	return out.Bytes()
}

func unquoteTOMLKey(key string) string {
	return strings.NewReplacer(`"`, "", `'`, "").Replace(key)
}

// assignsInlineLeaf reports whether line assigns, inside an inline table,
// the last segment of a match.
func assignsInlineLeaf(line string, match []string) bool {
	if !strings.Contains(line, "{") {
		return false
	}
	for _, m := range match {
		leaf := path.Base(m)
		for _, form := range []string{leaf + " =", leaf + "=", `"` + leaf + `"`} {
			if strings.Contains(line, form) {
				return true
			}
		}
	}
	return false
}

func matchesPath(p string, match []string) bool {
	for _, m := range match {
		if p == m {
			return true
		}
	}
	return false
}

func matchesKeyGlob(key string, match []string) bool {
	for _, m := range match {
		if ok, err := path.Match(strings.ToLower(m), key); err == nil && ok {
			return true
		}
	}
	return false
}
