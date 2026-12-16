package cachekey

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"

	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/tooling/cli/internal/fileindex"
)

// Machine files are the files outside the workspace a catalog names: the
// configuration a tool reads under the user's home, in /etc or in a
// directory above the workspace root. Their content, without the parts an
// exclusion names, is in the key of the extension's cached tasks.

// machineFileAbsent is the digest a machine file folds when it has no
// content to fold.
const machineFileAbsent = "absent"

// resolveMachineFilePaths returns the absolute paths a cataloged machine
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

// ExistingMachineFiles returns the absolute paths of the machine files of
// catalog that exist under env, for a workspace at root, in catalog order.
func ExistingMachineFiles(catalog *extensionproto.EnvironmentCatalog, env []string, root string) []string {
	if catalog == nil {
		return nil
	}
	var existing []string
	for _, file := range catalog.MachineFiles {
		for _, p := range resolveMachineFilePaths(file, env, root) {
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				existing = append(existing, p)
			}
		}
	}
	return existing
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
// exclusions are applied, through the file index, or machineFileAbsent for a
// missing file or one that holds no configuration, such as a device. A file
// that is there and cannot be read, or a directory where a file is named, is
// the key's error, naming p: the tool reads it too, and a key that folded a
// guess in its place would key bytes nobody read.
func machineFileDigest(p string, file extensionproto.MachineFile) (string, error) {
	info, err := os.Stat(p)
	if err != nil {
		// A path a component of which is a file, or a loop of links, is
		// absent, as the tools that read it find it.
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ELOOP) ||
			(runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1921))) {
			return machineFileAbsent, nil
		}
		return "", fmt.Errorf("read the machine file %s: %w", p, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("read the machine file %s: it is a directory", p)
	}
	if !info.Mode().IsRegular() {
		// A device, such as the /dev/null a variable names to turn a tool's
		// configuration off, a pipe or a socket holds no configuration: it
		// keys as absent and is not read.
		return machineFileAbsent, nil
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
	if errors.Is(err, fs.ErrNotExist) {
		// A catalog names a machine file; nothing listed it. Absent when it
		// is read, it keys as absent, as a run that read it a moment later
		// would.
		return machineFileAbsent, nil
	}
	if err != nil {
		return "", fmt.Errorf("read the machine file %s: %w", p, err)
	}
	return hex.EncodeToString(digest), nil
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
	case extensionproto.MachineFileExcludeProperties:
		return projectKeyLines(data, exclude.Match, exclude.Keep)
	case extensionproto.MachineFileExcludeINI:
		return projectINI(data, exclude.Match)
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

// projectJSON drops every member whose slash-joined key path matches a
// glob, and returns the canonical encoding of the rest: object members in
// key order, every value compacted.
func projectJSON(data []byte, match []string) []byte {
	out, err := dropJSONPaths(json.RawMessage(data), "", match)
	if err != nil {
		return unparsable
	}
	return out
}

func dropJSONPaths(raw json.RawMessage, prefix string, match []string) (json.RawMessage, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		var compact bytes.Buffer
		if err := json.Compact(&compact, raw); err != nil {
			return nil, err
		}
		return compact.Bytes(), nil
	}
	kept := make(map[string]json.RawMessage, len(object))
	for key, member := range object {
		p := key
		if prefix != "" {
			p = prefix + "/" + key
		}
		if matchesPath(p, match) {
			continue
		}
		projected, err := dropJSONPaths(member, p, match)
		if err != nil {
			return nil, err
		}
		kept[key] = projected
	}
	return json.Marshal(kept)
}

// projectKeyLines drops every `key=value`, `key: value` or `key value` line
// whose key matches a glob, case-insensitively, as properties files spell
// credentials in any case, unless a keep glob with more literal characters
// than every matching glob names the key.
func projectKeyLines(data []byte, match, keep []string) []byte {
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
		if key != "" && droppedKey(strings.ToLower(key), match, keep) {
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

// droppedKey reports whether a lowercase key is matched by a match glob and
// named by no keep glob more specific than every match glob that matches it.
func droppedKey(key string, match, keep []string) bool {
	matched := -1
	for _, m := range match {
		if globMatch(strings.ToLower(m), key) {
			matched = max(matched, globSpecificity(m))
		}
	}
	if matched < 0 {
		return false
	}
	for _, k := range keep {
		if globMatch(strings.ToLower(k), key) && globSpecificity(k) > matched {
			return false
		}
	}
	return true
}

// globSpecificity is the number of literal characters of a glob.
func globSpecificity(glob string) int {
	return len(glob) - strings.Count(glob, "*")
}

// projectINI drops, case-insensitively, every section whose name matches a
// glob and every key whose name, or section and name joined by a dot,
// matches one. A section named with a subsection, `[http "https://host"]`,
// is named `http.https://host`.
func projectINI(data []byte, match []string) []byte {
	var out bytes.Buffer
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	section := ""
	skipping := false
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			header := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			name, sub, quoted := strings.Cut(header, " ")
			section = strings.ToLower(name)
			if quoted {
				section += "." + strings.Trim(strings.TrimSpace(sub), `"`)
			}
			skipping = matchesKeyGlob(section, match) || matchesKeyGlob(strings.ToLower(name), match)
			if skipping {
				continue
			}
		} else if skipping {
			continue
		} else if key := iniKey(trimmed); key != "" {
			if matchesKeyGlob(key, match) || (section != "" && matchesKeyGlob(section+"."+key, match)) {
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

// iniKey returns the lowercase key an ini line assigns, or "".
func iniKey(trimmed string) string {
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
		return ""
	}
	key := trimmed
	if i := strings.IndexAny(trimmed, "=: \t"); i >= 0 {
		key = trimmed[:i]
	}
	return strings.ToLower(key)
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

// matchesPath reports whether an element or key path matches one of match,
// whose `*` matches any run of characters.
func matchesPath(p string, match []string) bool {
	for _, m := range match {
		if globMatch(m, p) {
			return true
		}
	}
	return false
}

func matchesKeyGlob(key string, match []string) bool {
	for _, m := range match {
		if globMatch(strings.ToLower(m), key) {
			return true
		}
	}
	return false
}

// globMatch reports whether s matches pattern, whose `*` matches any run of
// characters, separators included, and whose other characters match
// themselves.
func globMatch(pattern, s string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(s, part)
		if i < 0 {
			return false
		}
		s = s[i+len(part):]
	}
	return strings.HasSuffix(s, parts[len(parts)-1])
}
