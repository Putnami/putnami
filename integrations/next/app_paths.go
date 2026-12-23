package next

import (
	"bytes"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// The app's files that name a folder of a workspace package, which stays at
// the root: their paths are rewritten to reach it from the app's directory.

// appRoot is the workspace root as the app's directory, apps/<name>, names
// it.
const appRoot = "../../"

// stayingFolders are the root folders of the workspace packages that stay.
func (m RootMove) stayingFolders() []string {
	var folders []string
	for _, member := range m.Members {
		first, _, _ := strings.Cut(member, "/")
		if !slices.Contains(folders, first) {
			folders = append(folders, first)
		}
	}
	return folders
}

// appPaths rewrites paths into the folders that stay.
type appPaths struct {
	move    RootMove
	root    string
	folders []string
	// command matches a path in a package.json script or a tsconfig value,
	// literal a quoted path of a script file, and segment the folder's name
	// alone in quotes, an argument of path.join or path.resolve.
	command, literal, segment *regexp.Regexp
}

// appEdits answers the files of the app whose paths into a folder that stays
// are rewritten, with their new bytes, at their place once moved.
func (m RootMove) appEdits(root string) ([]FileEdit, error) {
	folders := m.stayingFolders()
	if len(folders) == 0 {
		return nil, nil
	}
	quoted := make([]string, len(folders))
	for i, folder := range folders {
		quoted[i] = regexp.QuoteMeta(folder)
	}
	names := "(?:" + strings.Join(quoted, "|") + ")"
	paths := appPaths{
		move: m, root: root, folders: folders,
		command: regexp.MustCompile(`(^|[\s'"=(,])(?:\./)?(` + names + `/)`),
		literal: regexp.MustCompile(`(['"` + "`" + `])((?:\.{1,2}/)*` + names + `/[^'"` + "`" + `\s]*)(['"` + "`" + `])`),
		segment: regexp.MustCompile(`([(,]\s*)(['"])(` + names + `)['"](\s*,\s*['"]([^'"]+)['"])?`),
	}
	var edits []FileEdit
	for _, mv := range m.Moves {
		err := filepath.WalkDir(filepath.Join(root, mv.From), func(p string, d fs.DirEntry, err error) error {
			// a folder that cannot be read, such as a container's data, holds
			// no code
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if d.Name() == "node_modules" || d.Name() == ".next" {
					return filepath.SkipDir
				}
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			manifest := rel == "package.json" || rel == path.Base(rel) && strings.HasPrefix(rel, "tsconfig") && strings.HasSuffix(rel, ".json")
			// the suite's own edits cover a file that leaves for the root
			if !strings.HasPrefix(m.finalPath(rel), m.Dir+"/") || !d.Type().IsRegular() || !manifest && !scriptFile.MatchString(rel) {
				return nil
			}
			data, err := os.ReadFile(p) //nolint:gosec // a file of the app
			if err != nil {
				return nil
			}
			var out string
			if manifest {
				out = paths.manifest(string(data))
			} else {
				out = paths.script(rel, string(data))
			}
			if !bytes.Equal([]byte(out), data) {
				edits = append(edits, FileEdit{Path: m.finalPath(rel), Data: []byte(out)})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].Path < edits[j].Path })
	return edits, nil
}

// jsonValue matches a string of a JSON file, with the key before it when it
// has one.
var jsonValue = regexp.MustCompile(`("((?:[^"\\]|\\.)*)"\s*:\s*)?"((?:[^"\\]|\\.)*)"`)

// manifest rewrites the paths of the values of a package.json or a tsconfig,
// but the scripts of the end-to-end suite, which stay at the root.
func (a appPaths) manifest(text string) string {
	var out strings.Builder
	last := 0
	for _, loc := range jsonValue.FindAllStringSubmatchIndex(text, -1) {
		if loc[4] >= 0 && slices.Contains(a.move.E2EScripts, text[loc[4]:loc[5]]) {
			continue
		}
		out.WriteString(text[last:loc[6]])
		out.WriteString(a.command.ReplaceAllString(text[loc[6]:loc[7]], "${1}"+appRoot+"${2}"))
		last = loc[7]
	}
	out.WriteString(text[last:])
	return out.String()
}

// script rewrites the quoted paths of the script file at rel. A path that
// climbs is relative to the file. In a config at the app's root or a script
// of its script folders, which run in the app's directory, any other path is
// relative to that directory, and so is the folder's name among the arguments of path.join
// or path.resolve, when the segment after it names what the folder holds. A
// comment stays as it is.
func (a appPaths) script(rel, text string) string {
	first, _, nested := strings.Cut(rel, "/")
	runs := !nested || slices.Contains(appScriptFiles, first)
	lines := strings.SplitAfter(text, "\n")
	for i, line := range lines {
		if commentLine(line) {
			continue
		}
		line = a.literal.ReplaceAllStringFunc(line, func(found string) string {
			parts := a.literal.FindStringSubmatch(found)
			if parts[1] != parts[3] || !runs && !strings.HasPrefix(path.Clean(parts[2]), "..") {
				return found
			}
			return parts[1] + a.path(rel, parts[2]) + parts[3]
		})
		if !runs {
			lines[i] = line
			continue
		}
		lines[i] = a.segment.ReplaceAllStringFunc(line, func(found string) string {
			parts := a.segment.FindStringSubmatch(found)
			if parts[5] == "" || !exists(a.root, parts[3]+"/"+parts[5]) {
				return found
			}
			up := parts[2] + ".." + parts[2] + ", "
			return parts[1] + up + up + strings.TrimPrefix(found, parts[1])
		})
	}
	return strings.Join(lines, "")
}

// path answers the path spec of the file at rel once both moved.
func (a appPaths) path(rel, spec string) string {
	if strings.HasPrefix(path.Clean(spec), "..") {
		first, _, _ := strings.Cut(path.Join(path.Dir(rel), spec), "/")
		if !slices.Contains(a.folders, first) {
			return spec
		}
		return a.move.movedSpecifier(rel, spec)
	}
	// a folder of that name beside the file, which moves with it
	name, _, _ := strings.Cut(path.Clean(spec), "/")
	if dir := path.Dir(rel); dir != "." && exists(a.root, path.Join(dir, name)) {
		return spec
	}
	return appRoot + strings.TrimPrefix(spec, "./")
}

// commentLine reports whether a line of a script holds a comment alone.
func commentLine(line string) bool {
	line = strings.TrimSpace(line)
	return strings.HasPrefix(line, "//") || strings.HasPrefix(line, "/*") || strings.HasPrefix(line, "*")
}

func exists(root, rel string) bool {
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

// stillNaming answers the files of the app that name a folder that stays
// once the edits ran, for a person to read: a Dockerfile, a compose file or a
// text no rule rewrites. Paths are where the files lie once moved, sorted.
func (m RootMove) stillNaming(root string) []string {
	pattern := folderPattern(m.stayingFolders())
	if pattern == nil {
		return nil
	}
	var sources []string
	for _, mv := range m.Moves {
		info, err := os.Stat(filepath.Join(root, mv.From))
		if err == nil && (info.Mode().IsRegular() || slices.Contains(appScriptFiles, mv.From)) {
			sources = append(sources, mv.From)
		}
	}
	edited := map[string][]byte{}
	for _, edit := range m.AppEdits {
		edited[edit.Path] = edit.Data
	}
	var files []string
	for _, file := range searchFiles(root, sources, pattern) {
		final := path.Join(m.Dir, file)
		data, ok := edited[final]
		if !ok {
			data, _ = os.ReadFile(filepath.Join(root, filepath.FromSlash(file))) //nolint:gosec // a file of the app
		}
		if slices.ContainsFunc(strings.Split(string(data), "\n"), func(line string) bool {
			// a script of the suite moves to the root package.json
			moves := file == "package.json" && slices.ContainsFunc(m.E2EScripts, func(name string) bool {
				return strings.HasPrefix(strings.TrimSpace(line), `"`+name+`":`)
			})
			return !moves && !commentLine(line) && pattern.MatchString(line)
		}) {
			files = append(files, final)
		}
	}
	return files
}
