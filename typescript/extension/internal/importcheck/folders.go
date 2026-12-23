package importcheck

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// FoldersOption is the option that turns the folder check on. A project
// writes it under options["@putnami/typescript"] in its putnami.json.
const FoldersOption = "imports-through-index"

// folderViolation returns the violation of an import, by a file of src/ that is
// no test, of a file inside a folder of src/ that has an index file and does
// not hold the importer. The folder itself and its index are what it may
// import; a folder without an index is open. An import that names no source file,
// such as a stylesheet, passes: an index exports none. Of nested folders that each have
// an index, the outermost one the importer is outside of counts.
func folderViolation(file string, imp Import, selfDir string) (Violation, bool) {
	src := filepath.Join(selfDir, "src")
	specifier, _, _ := strings.Cut(imp.Specifier, "?")
	if !isRelative(specifier) || !within(file, src) || isTest(file, src) {
		return Violation{}, false
	}
	target := filepath.Join(filepath.Dir(file), filepath.FromSlash(specifier))
	rel, err := filepath.Rel(src, target)
	if err != nil || !within(target, src) || !namesSource(target) {
		return Violation{}, false
	}
	folder := src
	for _, name := range strings.Split(filepath.ToSlash(filepath.Dir(rel)), "/") {
		folder = filepath.Join(folder, name)
		if folder == src || within(file, folder) {
			continue
		}
		index := indexOf(folder)
		if index == "" {
			continue
		}
		if filepath.Dir(target) == folder && isIndex(filepath.Base(target)) {
			return Violation{}, false
		}
		entry, err := filepath.Rel(filepath.Dir(file), folder)
		if err != nil {
			return Violation{}, false
		}
		entry = filepath.ToSlash(entry)
		if !strings.HasPrefix(entry, ".") {
			entry = "./" + entry
		}
		shown, _ := filepath.Rel(selfDir, folder)
		return Violation{
			Code: FolderCode, File: file, Line: imp.Line, Specifier: imp.Specifier,
			Message: fmt.Sprintf("%q reaches inside %s, which has an %s; import %q and export there what you need. "+
				"To turn this check off, remove %q from putnami.json", imp.Specifier, filepath.ToSlash(shown), index, entry, FoldersOption),
		}, true
	}
	return Violation{}, false
}

// indexOf returns the name of the index file dir holds, or "".
func indexOf(dir string) string {
	return sourceNamed(filepath.Join(dir, "index"))
}

// sourceNamed returns the base name of the source file that path names without
// its extension, or "". It reads source files alone, which the task's key holds.
func sourceNamed(path string) string {
	for _, extension := range []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"} {
		if info, err := os.Stat(path + extension); err == nil && !info.IsDir() {
			return filepath.Base(path) + extension
		}
	}
	return ""
}

// isIndex reports whether a name, with or without its extension, is an index.
func isIndex(name string) bool {
	return name == "index" || strings.HasPrefix(name, "index.") && isSource(name)
}

// namesSource reports whether the path an import names is a source file,
// written with its extension, with the one of its compiled file (rate.js for
// rate.ts) or without any, or a folder that has an index.
func namesSource(path string) bool {
	if isSource(filepath.Base(path)) {
		path = strings.TrimSuffix(path, filepath.Ext(path))
	}
	return sourceNamed(path) != "" || indexOf(path) != ""
}

// isTest reports whether a file of src/ is a test: *.test.* or *.spec.*, or any
// file under a test, tests or __tests__ folder.
func isTest(file, src string) bool {
	rel, err := filepath.Rel(src, file)
	if err != nil {
		return false
	}
	rel = filepath.ToSlash(rel)
	base := path.Base(rel)
	if strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") {
		return true
	}
	for _, name := range strings.Split(path.Dir(rel), "/") {
		if name == "test" || name == "tests" || name == "__tests__" {
			return true
		}
	}
	return false
}
