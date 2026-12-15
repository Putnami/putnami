package build

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.putnami.dev/typescript/extension/internal/parse"
)

// notUnderRootDir matches the TS6059 message tsc gives a source file outside
// the rootDir of the program.
var notUnderRootDir = regexp.MustCompile(`^File '([^']+)' is not under 'rootDir' '[^']+'`)

// workspacePackage is a package.json that names a package, read from its folder.
type workspacePackage struct {
	dir        string
	name       string
	hasExports bool
}

// addRootDirHints appends, to each TS6059 diagnostic on a file of a workspace
// package linked into the project's node_modules, the hint that names the
// package and the import that resolves. A generated loader of a scan root in
// such a package imports its files by a relative path only when the package's
// exports map hides them, and the generate step warns then; that warning
// shows under serve, run and --verbose, and this hint in every failing build.
func addRootDirHints(projectPath string, diagnostics []parse.TscDiagnostic) {
	for i := range diagnostics {
		if diagnostics[i].Code != "TS6059" {
			continue
		}
		if hint := rootDirHint(projectPath, diagnostics[i].Message); hint != "" {
			diagnostics[i].Message += " " + hint
		}
	}
}

// rootDirHint returns the hint for one TS6059 message, or "" when its file
// belongs to no workspace package the project resolves by name.
func rootDirHint(projectPath, message string) string {
	m := notUnderRootDir.FindStringSubmatch(message)
	if m == nil {
		return ""
	}
	file := filepath.FromSlash(m[1])
	if !filepath.IsAbs(file) {
		file = filepath.Join(projectPath, file)
	}
	pkg, ok := owningPackage(filepath.Dir(file))
	if !ok || realPath(pkg.dir) == realPath(projectPath) || isInstalled(pkg.dir) || !resolvesFrom(projectPath, pkg) {
		return ""
	}
	rel, err := filepath.Rel(pkg.dir, file)
	if err != nil || strings.HasPrefix(rel, "..") {
		return ""
	}
	inPackage := "./" + filepath.ToSlash(rel)
	if !pkg.hasExports {
		return fmt.Sprintf("It belongs to the workspace package %s: import it as %s/%s instead of by a relative path.",
			pkg.name, pkg.name, strings.TrimSuffix(inPackage[2:], filepath.Ext(inPackage)))
	}
	return fmt.Sprintf("It belongs to the workspace package %s, whose exports map does not expose it, so a generated "+
		"loader imports it by a relative path, which a tsconfig that sets rootDir refuses. Expose it, for example with "+
		"%s, or remove the exports map of the package.", pkg.name, exportsEntry(inPackage))
}

// exportsEntry is an exports entry that exposes the file at inPackage (a
// "./"-relative path with its extension): its folder under a subpath of the
// same name, src/ left out, mapped with its extension. The generate warning
// derives the same entry (GeneratorHelper of @putnami/utils).
func exportsEntry(inPackage string) string {
	folder := inPackage[:strings.LastIndex(inPackage, "/")]
	subpath := folder
	if folder == "./src" || strings.HasPrefix(folder, "./src/") {
		subpath = "." + strings.TrimPrefix(folder, "./src")
	}
	key := subpath + "/*"
	if subpath == "." {
		key = "./*"
	}
	return fmt.Sprintf("%q: %q", key, folder+"/*"+filepath.Ext(inPackage))
}

// owningPackage returns the nearest package.json with a name at or above dir.
func owningPackage(dir string) (workspacePackage, bool) {
	for {
		data, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err == nil {
			var manifest map[string]json.RawMessage
			var name string
			if json.Unmarshal(data, &manifest) == nil && json.Unmarshal(manifest["name"], &name) == nil && name != "" {
				_, hasExports := manifest["exports"]
				return workspacePackage{dir: dir, name: name, hasExports: hasExports}, true
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return workspacePackage{}, false
		}
		dir = parent
	}
}

// isInstalled reports whether the package's real folder lies under a
// node_modules: a package a registry installed, not one of the workspace.
func isInstalled(dir string) bool {
	return slices.Contains(strings.Split(filepath.ToSlash(realPath(dir)), "/"), "node_modules")
}

// resolvesFrom reports whether the package's name, looked up from dir as the
// module resolution does, is the package's folder itself.
func resolvesFrom(dir string, pkg workspacePackage) bool {
	want := realPath(pkg.dir)
	for {
		candidate := filepath.Join(append([]string{dir, "node_modules"}, strings.Split(pkg.name, "/")...)...)
		if _, err := os.Stat(candidate); err == nil {
			return realPath(candidate) == want
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}
