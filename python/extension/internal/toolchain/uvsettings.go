package toolchain

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// uvProjectKeys are the members of a pyproject.toml's [tool.uv] table that
// define the project, which uv reads whatever UV_NO_CONFIG says, and
// required-version, which pins the uv release the extension resolves itself.
// Every other member is a uv setting: under UV_NO_CONFIG uv reads it from the
// workspace uv.toml alone.
var uvProjectKeys = map[string]bool{
	"build-backend":                 true,
	"build-constraint-dependencies": true,
	"conflicts":                     true,
	"constraint-dependencies":       true,
	"default-groups":                true,
	"dependency-groups":             true,
	"dev-dependencies":              true,
	"environments":                  true,
	"exclude-dependencies":          true,
	"index":                         true,
	"managed":                       true,
	"override-dependencies":         true,
	"package":                       true,
	"required-environments":         true,
	"required-version":              true,
	"sources":                       true,
	"workspace":                     true,
}

var (
	tomlHeader = regexp.MustCompile(`^\s*\[\[?\s*([^\]]+?)\s*\]\]?\s*(#.*)?$`)
	tomlKey    = regexp.MustCompile(`^\s*([A-Za-z0-9_-]+)\s*(\.|=)`)
)

// UVSetting is one uv setting a pyproject.toml holds in its [tool.uv] table.
type UVSetting struct {
	// File is the pyproject.toml that holds it.
	File string
	// Line is its 1-based line.
	Line int
	// Key is the setting's name, as uv.toml spells it.
	Key string
	// Text is the line, trimmed.
	Text string
}

// ToolUVSettings returns the uv settings of the [tool.uv] table of the
// pyproject.toml at path, in file order; none when the file is absent.
func ToolUVSettings(path string) ([]UVSetting, error) {
	data, err := os.ReadFile(path) //nolint:gosec // a pyproject.toml of the workspace
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var settings []UVSetting
	table := ""
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for line := 1; scanner.Scan(); line++ {
		text := scanner.Text()
		if m := tomlHeader.FindStringSubmatch(text); m != nil {
			table = strings.ReplaceAll(m[1], " ", "")
			if key, ok := strings.CutPrefix(table, "tool.uv."); ok {
				key, _, _ = strings.Cut(key, ".")
				if !uvProjectKeys[key] {
					settings = append(settings, UVSetting{File: path, Line: line, Key: key, Text: strings.TrimSpace(text)})
				}
			}
			continue
		}
		if table != "tool.uv" {
			continue
		}
		if m := tomlKey.FindStringSubmatch(text); m != nil && !uvProjectKeys[m[1]] {
			settings = append(settings, UVSetting{File: path, Line: line, Key: m[1], Text: strings.TrimSpace(text)})
		}
	}
	return settings, scanner.Err()
}

// CheckToolUVSettings refuses the uv settings the pyproject.toml of the
// workspace root, or of the project directory, holds in [tool.uv]: the jobs
// run uv under UV_NO_CONFIG, which reads them from the workspace uv.toml
// alone. The error names each setting and the uv.toml to write it in.
func CheckToolUVSettings(workspaceRoot, projectDir string) error {
	files := []string{filepath.Join(workspaceRoot, "pyproject.toml")}
	if project := filepath.Join(projectDir, "pyproject.toml"); project != files[0] {
		files = append(files, project)
	}
	var lines []string
	for _, file := range files {
		settings, err := ToolUVSettings(file)
		if err != nil {
			return err
		}
		for _, s := range settings {
			lines = append(lines, fmt.Sprintf("%s:%d: %s", s.File, s.Line, s.Text))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	sort.Strings(lines)
	return fmt.Errorf("uv reads its settings from %s alone, not from the [tool.uv] table of pyproject.toml: move each of these lines there, as a top-level key of uv.toml (a [tool.uv.<key>] table becomes [<key>]):\n  %s",
		filepath.Join(workspaceRoot, "uv.toml"), strings.Join(lines, "\n  "))
}
