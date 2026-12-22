package next

import (
	"bufio"
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// The root files an app reads from beside its code: the .env files its
// suite loads, the ignore patterns anchored at the root, and the files that
// name a path the move changes.

// dotenvDefault matches a load of dotenv's default file, .env, from the
// working directory.
var dotenvDefault = regexp.MustCompile(`['"]dotenv/config['"]|\bconfig\(\s*\)`)

// suiteEnvFiles answers the root .env files a file of the suite names, such
// as config({ path: ".env.local" }), or loads by default: they stay at the
// root, and the app gets a copy.
func suiteEnvFiles(root string, sources []string, entries []os.DirEntry) []string {
	var env []string
	for _, e := range entries {
		if e.IsDir() || !envFile.MatchString(e.Name()) {
			continue
		}
		env = append(env, e.Name())
	}
	if len(env) == 0 {
		return nil
	}
	named := map[string]bool{}
	for _, source := range sources {
		_ = filepath.WalkDir(filepath.Join(root, filepath.FromSlash(source)), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if !scriptFile.MatchString(d.Name()) {
				return nil
			}
			data, err := os.ReadFile(p) //nolint:gosec // a file of the app's own suite
			if err != nil {
				return nil
			}
			text := string(data)
			for _, name := range env {
				if strings.Contains(text, `"`+name+`"`) || strings.Contains(text, `'`+name+`'`) ||
					strings.Contains(text, `"./`+name+`"`) || strings.Contains(text, `'./`+name+`'`) {
					named[name] = true
				}
			}
			if dotenvDefault.MatchString(text) && slices.Contains(env, ".env") {
				named[".env"] = true
			}
			return nil
		})
	}
	var kept []string
	for _, name := range env {
		if named[name] {
			kept = append(kept, name)
		}
	}
	return kept
}

// copyEnvFiles copies each .env file the suite reads into the app's
// directory, keeping its mode, and answers the copies it wrote.
func copyEnvFiles(root, appDir string, names []string) ([]string, error) {
	var written []string
	for _, name := range names {
		info, err := os.Stat(filepath.Join(root, name))
		if err != nil {
			return written, err
		}
		data, err := os.ReadFile(filepath.Join(root, name)) //nolint:gosec // the app's own .env file
		if err != nil {
			return written, err
		}
		target := filepath.Join(appDir, name)
		if err := os.WriteFile(target, data, info.Mode().Perm()); err != nil {
			return written, err
		}
		written = append(written, target)
	}
	return written, nil
}

// anchoredPattern reports whether a .gitignore line is a pattern anchored at
// the directory of its file: one with a slash before its last character.
func anchoredPattern(line string) bool {
	pattern := strings.TrimPrefix(strings.TrimSpace(line), "!")
	if pattern == "" || strings.HasPrefix(pattern, "#") {
		return false
	}
	return strings.Contains(strings.TrimSuffix(pattern, "/"), "/")
}

// anchoredIgnoreHeader introduces the patterns the app's .gitignore gets.
const anchoredIgnoreHeader = "# Patterns the root .gitignore anchors at the root, which the app's files moved from"

// writeAnchoredIgnore gives the app's .gitignore every pattern the root
// .gitignore anchors at the root, which no longer reaches what moved, such as
// /.next/, /node_modules or the /.env.local the app gets a copy of. A pattern
// of an entry that stays at the root ignores nothing in the app, so copying
// it costs nothing. It answers whether it wrote, and the bytes the file held
// before, nil when it did not exist.
func (m RootMove) writeAnchoredIgnore(root, appDir string) (bool, []byte, error) {
	data, err := os.ReadFile(filepath.Join(root, ".gitignore")) //nolint:gosec // the repository's own .gitignore
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	target := filepath.Join(appDir, ".gitignore")
	before, err := os.ReadFile(target) //nolint:gosec // the app's own .gitignore
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, nil, err
	}
	held := map[string]bool{}
	for _, line := range strings.Split(string(before), "\n") {
		held[strings.TrimSpace(line)] = true
	}
	var patterns []string
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !anchoredPattern(line) || held[line] || slices.Contains(patterns, line) {
			continue
		}
		patterns = append(patterns, line)
	}
	if len(patterns) == 0 {
		return false, before, nil
	}
	out := string(before)
	if out != "" && !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	if out != "" {
		out += "\n"
	}
	out += anchoredIgnoreHeader + "\n" + strings.Join(patterns, "\n") + "\n"
	if err := os.WriteFile(target, []byte(out), 0o644); err != nil { //nolint:gosec // a public repository file
		return false, before, err
	}
	return true, before, nil
}

// stayingTextFiles are the root entries that stay and may name a path of the
// app: the CI and hook folders, whose commands run from the root.
var stayingTextFiles = []string{".github", ".gitlab-ci.yml", ".gitlab", ".circleci", ".buildkite", ".husky", "Jenkinsfile", "azure-pipelines.yml", "bitbucket-pipelines.yml", ".travis.yml", "lefthook.yml", "lefthook.yaml", ".lefthook.yml", ".lefthook.yaml"}

// appScriptFiles are the entries of the app whose commands may name a path of
// the root: its package.json and its script folder.
var appScriptFiles = []string{"package.json", "scripts", "bin", "tools"}

// textFile matches a file a reference search reads.
var textFile = regexp.MustCompile(`(\.([cm]?[jt]sx?|json|ya?ml|toml|sh|mjs|cjs)|^[^.]+)$`)

// namingFiles answers the files that name a path the move changes: those
// that stay at the root and name a folder the app takes, and the app's own
// files that name a folder of a workspace package that stays, such as
// packages/. Paths are where the files lie once moved, sorted.
func (m RootMove) namingFiles(root string) (stay, app []string) {
	var moved []string
	for _, mv := range m.Moves {
		if info, err := os.Stat(filepath.Join(root, mv.From)); err == nil && info.IsDir() {
			moved = append(moved, mv.From)
		}
	}
	var staying []string
	for _, member := range m.Members {
		first, _, _ := strings.Cut(member, "/")
		if !slices.Contains(staying, first) {
			staying = append(staying, first)
		}
	}
	stayingSources := append(slices.Clone(stayingTextFiles), m.suiteSources()...)
	if pattern := folderPattern(moved); pattern != nil {
		rewritten := m.suiteEditPaths()
		for _, file := range searchFiles(root, stayingSources, pattern) {
			if final := m.finalPath(file); !rewritten[final] {
				stay = append(stay, final)
			}
		}
		sort.Strings(stay)
	}
	if pattern := folderPattern(staying); pattern != nil {
		var sources []string
		for _, mv := range m.Moves {
			if slices.Contains(appScriptFiles, mv.From) {
				sources = append(sources, mv.From)
			}
		}
		for _, file := range searchFiles(root, sources, pattern) {
			app = append(app, path.Join(m.Dir, file))
		}
	}
	return stay, app
}

// suiteEditPaths are the suite files the move rewrites, at their place once
// moved, which a reference search leaves out.
func (m RootMove) suiteEditPaths() map[string]bool {
	paths := map[string]bool{}
	for _, edit := range m.E2EEdits {
		paths[edit.Path] = true
	}
	return paths
}

// folderPattern matches a path that starts with one of folders and a slash,
// as a command or a config writes it, or nil for no folder.
func folderPattern(folders []string) *regexp.Regexp {
	if len(folders) == 0 {
		return nil
	}
	quoted := make([]string, len(folders))
	for i, folder := range folders {
		quoted[i] = regexp.QuoteMeta(folder)
	}
	return regexp.MustCompile(`(?:^|[\s'"` + "`" + `(=:,])(?:\./)?(?:` + strings.Join(quoted, "|") + `)/`)
}

// searchFiles answers the files under the workspace-relative sources whose
// text the pattern matches, sorted.
func searchFiles(root string, sources []string, pattern *regexp.Regexp) []string {
	var found []string
	for _, source := range sources {
		_ = filepath.WalkDir(filepath.Join(root, filepath.FromSlash(source)), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if d.Name() == "node_modules" || d.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			info, err := d.Info()
			if err != nil || !info.Mode().IsRegular() || info.Size() > 512<<10 || !textFile.MatchString(d.Name()) {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			if slices.Contains(found, rel) {
				return nil
			}
			data, err := os.ReadFile(p) //nolint:gosec // a file of the repository
			if err == nil && pattern.Match(data) {
				found = append(found, rel)
			}
			return nil
		})
	}
	sort.Strings(found)
	return found
}
