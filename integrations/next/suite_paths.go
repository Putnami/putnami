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

// FileEdit is a file a move rewrites: its workspace-relative path once moved,
// and its new bytes.
type FileEdit struct {
	Path string
	Data []byte
}

// importSpecifier matches the relative specifier of an import, an export
// from, a require or a dynamic import, with its quotes.
var importSpecifier = regexp.MustCompile(`((?:\bfrom|\bimport|\brequire\s*\(|\bimport\s*\()\s*)(['"])(\.{1,2}/[^'"]*)(['"])`)

// quotedRelative matches a quoted relative path, which a config names for
// its testDir, its setup files or its reporters.
var quotedRelative = regexp.MustCompile("(['\"`])(\\.{1,2}/[^'\"`$]*)(['\"`])")

// scriptFile matches a JavaScript or TypeScript source.
var scriptFile = regexp.MustCompile(`\.[cm]?[jt]sx?$`)

// finalPath is where the workspace-relative path p lies once the move ran: a
// suite that left a shared folder is in its own, an entry the app takes is
// under the app's directory, and the rest stays.
func (m RootMove) finalPath(p string) string {
	for _, mv := range m.E2EMoves {
		if p == mv.From || strings.HasPrefix(p, mv.From+"/") {
			return mv.To + strings.TrimPrefix(p, mv.From)
		}
	}
	first, _, _ := strings.Cut(p, "/")
	for _, mv := range m.Moves {
		if mv.From == first {
			return path.Join(m.Dir, p)
		}
	}
	return p
}

// suiteEdits answers the files of the suite whose relative paths name a
// place the move changes, with their rewritten bytes: an import of the app's
// code from a suite file, which now reaches into the app's directory, and a
// path a config names, such as the testDir of a suite that left a shared
// folder. Files are read where they lie before the move, and named where they
// lie after it.
func (m RootMove) suiteEdits(root string) ([]FileEdit, error) {
	if len(m.E2ESuite) == 0 {
		return nil, nil
	}
	var edits []FileEdit
	for _, source := range m.suiteSources() {
		err := filepath.WalkDir(filepath.Join(root, filepath.FromSlash(source)), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if !scriptFile.MatchString(d.Name()) || !d.Type().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			data, err := os.ReadFile(p) //nolint:gosec // a file of the app's own suite
			if err != nil {
				return err
			}
			if out := m.rewriteSuiteFile(rel, data); !bytes.Equal(out, data) {
				edits = append(edits, FileEdit{Path: m.finalPath(rel), Data: out})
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

// rewriteSuiteFile answers the bytes of the suite file at rel with each
// relative path that changes place rewritten. A config at the root also gets
// its testDir, which may name a folder without ./, and every quoted relative
// path rewritten; any other file gets its import specifiers rewritten.
func (m RootMove) rewriteSuiteFile(rel string, data []byte) []byte {
	text := string(data)
	if e2eConfig.MatchString(rel) {
		text = m.rewriteTestDir(text)
		text = quotedRelative.ReplaceAllStringFunc(text, func(found string) string {
			parts := quotedRelative.FindStringSubmatch(found)
			return parts[1] + m.movedSpecifier(rel, parts[2]) + parts[3]
		})
		return []byte(text)
	}
	text = importSpecifier.ReplaceAllStringFunc(text, func(found string) string {
		parts := importSpecifier.FindStringSubmatch(found)
		return parts[1] + parts[2] + m.movedSpecifier(rel, parts[3]) + parts[4]
	})
	return []byte(text)
}

// rewriteTestDir points the testDir of a Playwright config at the folder its
// suite left for, when it left a shared one.
func (m RootMove) rewriteTestDir(text string) string {
	dir := playwrightDir(text)
	if dir == "" {
		return text
	}
	moved := m.finalPath(dir)
	if moved == dir || !slices.ContainsFunc(m.E2EMoves, func(mv Move) bool { return mv.To == moved }) {
		return text
	}
	loc := playwrightTestDir.FindStringSubmatchIndex(text)
	return text[:loc[2]] + "./" + moved + text[loc[3]:]
}

// movedSpecifier answers the relative path spec, written in the file at rel,
// as the file must write it once the move ran, or spec unchanged when what it
// names and the file keep their relative place.
func (m RootMove) movedSpecifier(rel, spec string) string {
	target := path.Join(path.Dir(rel), spec)
	if strings.HasPrefix(target, "..") {
		return spec
	}
	from, to := path.Dir(m.finalPath(rel)), m.finalPath(target)
	if path.Dir(rel) == from && target == to {
		return spec
	}
	out, err := filepath.Rel(filepath.FromSlash(from), filepath.FromSlash(to))
	if err != nil {
		return spec
	}
	out = filepath.ToSlash(out)
	if !strings.HasPrefix(out, "../") {
		out = "./" + out
	}
	if strings.HasSuffix(spec, "/") && !strings.HasSuffix(out, "/") {
		out += "/"
	}
	if path.Clean(out) == path.Clean(spec) {
		return spec
	}
	return out
}
