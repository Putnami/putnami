// Package keyclosure checks that a project which runs the CLI's tests over the
// CLI's module keys every Go file those tests compile.
//
// Such a project links only its own runner: the identity of its test binaries
// (go/extension ADR 0017) names none of the packages go test compiles when the
// runner starts it over tooling/cli, nor those of an extension a marked test
// builds from source. ADR 0017, decision 5, keys a source compiled at run time
// only when the project declares it in options.test.filePatterns. Missing
// lists what the declaration does not hold, so a test fails as soon as the
// closure grows past it: any growth edits a file the key already holds (an
// import in a keyed source, a go.mod), so the key moves and the check runs.
//
// It is test support: _test.go files import it, and its command
// (cmd/keyclosure) runs it for a module that cannot require this one (ADR
// 0004). Nothing publishes it.
package keyclosure

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	wsproto "go.putnami.dev/protocol/workspace"
)

// CLIModuleDir is the module whose tests the projects run, from the
// repository root. Its closure is listed with its tests.
const CLIModuleDir = "tooling/cli"

// Root is one Go module the marked tests compile: tooling/cli with its tests,
// or an extension a marked test builds from source.
type Root struct {
	// Dir is the module's directory, from the repository root, or an absolute
	// path for a module outside it: a project a test renders.
	Dir string
	// Tests says the closure holds the module's tests: go test compiles them.
	Tests bool
	// Packages are the package patterns compiled, relative to Dir.
	Packages []string
	// Env is added to the environment the closure is listed in: an extension
	// builds with GOWORK=off, as its prepare script does. Without GOWORK=off
	// the closure is listed in workspace mode, through the repository's
	// go.work or, with GOWORK naming one, a copy of it.
	Env []string
	// Overlay is the package, relative to Dir, that the module's prepare
	// script runs to write a go build overlay of generated sources before it
	// builds; empty when it writes none.
	Overlay string
}

// overlayGenerator matches the step of a prepare script that runs a generator
// writing a go build overlay into the directory its --output names.
var overlayGenerator = regexp.MustCompile(`run (\./\S+) --output `)

// Check fails t for every Go file the marked tests compile that the test key
// of the project in the working directory does not hold: its putnami.json's
// options.test.filePatterns.
func Check(t testing.TB) {
	t.Helper()
	projectDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	// go list reports physical paths: a checkout reached through a symbolic
	// link would otherwise read every closure file as outside the repository.
	if projectDir, err = filepath.EvalSymlinks(projectDir); err != nil {
		t.Fatal(err)
	}
	root, err := RepositoryRoot(projectDir)
	if err != nil {
		t.Fatal(err)
	}
	patterns, err := FilePatterns(filepath.Join(projectDir, "putnami.json"))
	if err != nil {
		t.Fatal(err)
	}
	roots, err := Roots(root, projectDir, patterns)
	if err != nil {
		t.Fatal(err)
	}
	missing, err := Missing(root, projectDir, patterns, roots)
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) > 0 {
		t.Fatalf("options.test.filePatterns of putnami.json holds none of these %d files the marked tests compile, "+
			"so a change to one replays a cached verdict; declare the trees they belong to:\n%s",
			len(missing), strings.Join(missing, "\n"))
	}
}

// RepositoryRoot returns the nearest directory at or above dir that holds the
// workspace configuration.
func RepositoryRoot(dir string) (string, error) {
	for {
		if _, err := os.Stat(filepath.Join(dir, wsproto.WorkspaceConfigFilename)); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no %s above %s", wsproto.WorkspaceConfigFilename, dir)
		}
		dir = parent
	}
}

// Roots lists what a project's marked tests compile: the CLI's module with its
// tests, and the main packages of every other module whose go.mod and main
// package sources the project's patterns select. A marked test that builds an
// extension from source reads its go.mod and its command's sources, so the
// project declares them; declaring them makes the command's build closure part
// of what the key must hold. A module declared without a main package, a
// dependency or a tree read as data, is no root: a root's closure reaches it.
func Roots(repoRoot, projectDir string, patterns []string) ([]Root, error) {
	mods, err := trackedFiles(repoRoot, "*go.mod")
	if err != nil {
		return nil, err
	}
	tracked, err := trackedSet(repoRoot)
	if err != nil {
		return nil, err
	}
	projectRel, err := filepath.Rel(repoRoot, projectDir)
	if err != nil {
		return nil, err
	}
	projectRel = filepath.ToSlash(projectRel)
	roots := []Root{{Dir: CLIModuleDir, Tests: true, Packages: []string{"./..."}}}
	for _, mod := range mods {
		if path.Base(mod) != "go.mod" {
			continue
		}
		dir := path.Dir(mod)
		if dir == CLIModuleDir || dir == projectRel || strings.Contains("/"+dir+"/", "/testdata/") {
			continue
		}
		if !selects(relTo(repoRoot, projectDir, mod), patterns, true) {
			continue
		}
		mains, err := declaredMains(repoRoot, projectDir, dir, patterns, tracked)
		if err != nil {
			return nil, err
		}
		if len(mains) > 0 {
			overlay, err := prepareOverlay(repoRoot, dir)
			if err != nil {
				return nil, err
			}
			roots = append(roots, Root{Dir: dir, Packages: mains, Env: []string{"GOWORK=off"}, Overlay: overlay})
		}
	}
	return roots, nil
}

// prepareOverlay returns the generator a prepare script of the module in dir
// runs to write the go build overlay its build reads, or "" when no script
// builds with -overlay.
func prepareOverlay(repoRoot, dir string) (string, error) {
	scripts, err := filepath.Glob(filepath.Join(repoRoot, filepath.FromSlash(dir), "bin", "prepare*"))
	if err != nil {
		return "", err
	}
	for _, script := range scripts {
		data, err := os.ReadFile(script)
		if err != nil {
			return "", err
		}
		if !bytes.Contains(data, []byte("-overlay")) {
			continue
		}
		match := overlayGenerator.FindSubmatch(data)
		if match == nil {
			return "", fmt.Errorf("%s builds with -overlay, but runs no generator this check recognizes", script)
		}
		return string(match[1]), nil
	}
	return "", nil
}

// declaredMains lists, as ./-relative package patterns, the main packages of
// the module in dir that hold a Go source the patterns select.
func declaredMains(repoRoot, projectDir, dir string, patterns []string, tracked map[string]bool) ([]string, error) {
	pkgs, err := listPackages(repoRoot, dir, nil, []string{"list", "-e", "-json", "./..."})
	if err != nil {
		return nil, err
	}
	var mains []string
	moduleDir := filepath.Join(repoRoot, filepath.FromSlash(dir))
	for _, pkg := range pkgs {
		if pkg.Name != "main" {
			continue
		}
		for _, name := range append(append([]string(nil), pkg.GoFiles...), pkg.CgoFiles...) {
			fromRoot, err := filepath.Rel(repoRoot, filepath.Join(pkg.Dir, name))
			if err != nil {
				return nil, err
			}
			fromRoot = filepath.ToSlash(fromRoot)
			if selects(relTo(repoRoot, projectDir, fromRoot), patterns, tracked[fromRoot]) {
				rel, err := filepath.Rel(moduleDir, pkg.Dir)
				if err != nil {
					return nil, err
				}
				mains = append(mains, "./"+filepath.ToSlash(rel))
				break
			}
		}
	}
	return mains, nil
}

// Missing returns every file the Go toolchain reads to compile the roots'
// closures inside the repository, from the project's directory, that the
// patterns do not select: each package's compiled and embedded files, its
// module's go.mod and go.sum, and, when a root is listed in workspace mode,
// the workspace's go.work and the go.mod of every module go.work uses, which
// all take part in the workspace's build list. A
// file only a "git:" pattern selects must be one Git lists: tracked, or
// untracked and not ignored. The project's own files are left out: its key
// holds them without a declaration.
func Missing(repoRoot, projectDir string, patterns []string, roots []Root) ([]string, error) {
	return MissingExcept(repoRoot, projectDir, patterns, roots, nil)
}

// MissingExcept is Missing without the files linked holds, absolute paths:
// the files of the packages the project's own test binaries link, which the
// identity of those binaries keys (go/extension ADR 0017). A module's go.mod
// is never exempt: a root listed with GOWORK=off chooses its build list from
// it, which the identity of a workspace build does not name. Its go.sum is
// held with it, a superset of what the build verifies.
func MissingExcept(repoRoot, projectDir string, patterns []string, roots []Root, linked map[string]bool) ([]string, error) {
	repoRoot, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return nil, err
	}
	if projectDir, err = filepath.EvalSymlinks(projectDir); err != nil {
		return nil, err
	}
	tracked, err := trackedSet(repoRoot)
	if err != nil {
		return nil, err
	}
	files := map[string]bool{}
	if slices.ContainsFunc(roots, workspaceMode) {
		for _, name := range []string{"go.work", "go.work.sum"} {
			if _, err := os.Stat(filepath.Join(repoRoot, name)); err == nil {
				files[filepath.Join(repoRoot, name)] = true
			}
		}
		if err := workspaceModules(repoRoot, files); err != nil {
			return nil, err
		}
	}
	for _, root := range roots {
		if err := closureFiles(repoRoot, root, files); err != nil {
			return nil, err
		}
	}
	var missing []string
	for file := range files {
		if linked[file] {
			continue
		}
		fromRoot, err := filepath.Rel(repoRoot, file)
		if err != nil || strings.HasPrefix(fromRoot, "..") {
			continue
		}
		fromRoot = filepath.ToSlash(fromRoot)
		rel := relTo(repoRoot, projectDir, fromRoot)
		if !strings.HasPrefix(rel, "../") {
			continue
		}
		if !selects(rel, patterns, tracked[fromRoot]) {
			missing = append(missing, fromRoot)
		}
	}
	sort.Strings(missing)
	return missing, nil
}

// workspaceMode reports whether root is listed in workspace mode: its build
// list is chosen by go.work, the repository's or a copy of it.
func workspaceMode(root Root) bool {
	return !slices.Contains(root.Env, "GOWORK=off")
}

// Linked returns, as absolute paths, the compiled and embedded files of every
// package the test binaries of the project in projectDir link, listed in
// workspace mode as the Go extension builds them. The identity of those
// binaries keys these files, so a project need not declare them.
func Linked(projectDir string) (map[string]bool, error) {
	pkgs, err := listPackages(projectDir, ".", []string{"GOWORK="}, []string{"list", "-e", "-deps", "-test", "-json", "./..."})
	if err != nil {
		return nil, err
	}
	linked := map[string]bool{}
	for _, pkg := range pkgs {
		if pkg.Error != nil {
			return nil, fmt.Errorf("the test binaries of %s do not load: %s", projectDir, pkg.Error.Err)
		}
		if pkg.Standard || pkg.Dir == "" {
			continue
		}
		for _, list := range [][]string{pkg.GoFiles, pkg.CgoFiles, pkg.CFiles, pkg.CXXFiles, pkg.HFiles, pkg.SFiles, pkg.SysoFiles, pkg.EmbedFiles} {
			for _, name := range list {
				if !filepath.IsAbs(name) {
					name = filepath.Join(pkg.Dir, filepath.FromSlash(name))
				}
				linked[name] = true
			}
		}
	}
	return linked, nil
}

// workspaceModules adds the go.mod and go.sum of every module go.work uses: in
// workspace mode, the requirements of each one choose the versions the build
// list holds, of modules outside the repository too, and each go.sum verifies
// them.
func workspaceModules(repoRoot string, files map[string]bool) error {
	if _, err := os.Stat(filepath.Join(repoRoot, "go.work")); err != nil {
		return nil
	}
	cmd := exec.Command("go", "work", "edit", "-json")
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("go work edit -json: %w", err)
	}
	var work struct {
		Use []struct{ DiskPath string }
	}
	if err := json.Unmarshal(out, &work); err != nil {
		return fmt.Errorf("decode go.work: %w", err)
	}
	for _, use := range work.Use {
		dir := filepath.Join(repoRoot, filepath.FromSlash(use.DiskPath))
		files[filepath.Join(dir, "go.mod")] = true
		// Workspace mode verifies sums against every used module's go.sum.
		if _, err := os.Stat(filepath.Join(dir, "go.sum")); err == nil {
			files[filepath.Join(dir, "go.sum")] = true
		}
	}
	return nil
}

// listedPackage is what go list -json reports of a package that Missing reads.
type listedPackage struct {
	Name            string
	Dir             string
	Standard        bool
	Module          *struct{ Dir, GoMod string }
	Error           *struct{ Err string }
	DepsErrors      []*struct{ Err string }
	GoFiles         []string
	CgoFiles        []string
	CFiles          []string
	CXXFiles        []string
	HFiles          []string
	SFiles          []string
	SysoFiles       []string
	EmbedFiles      []string
	TestGoFiles     []string
	XTestGoFiles    []string
	TestEmbedFiles  []string
	XTestEmbedFiles []string
}

// closureFiles adds to files the absolute path of every file go reads to
// compile root's packages and their dependencies.
func closureFiles(repoRoot string, root Root, files map[string]bool) error {
	args := []string{"list", "-e", "-deps", "-json"}
	if root.Tests {
		args = append(args, "-test")
	}
	if root.Overlay != "" {
		generated, err := os.MkdirTemp("", "keyclosure-overlay-")
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(generated) }()
		if _, err := runGo(repoRoot, root.Dir, root.Env, []string{"run", root.Overlay, "--output", generated}); err != nil {
			return err
		}
		overlayFile := filepath.Join(generated, "overlay.json")
		replaced, err := overlayReplacements(overlayFile)
		if err != nil {
			return err
		}
		// The build reads the generated copy, not the file it stands for:
		// the generator's inputs are what the key holds for it.
		defer func() {
			for path := range replaced {
				delete(files, path)
			}
		}()
		args = append(args, "-overlay", overlayFile)
	}
	pkgs, err := listPackages(repoRoot, root.Dir, root.Env, append(args, root.Packages...))
	if err != nil {
		return err
	}
	moduleDir := resolveDir(repoRoot, root.Dir)
	var loadErrors []string
	for _, pkg := range pkgs {
		if pkg.Error != nil {
			loadErrors = append(loadErrors, pkg.Error.Err)
		}
		for _, depErr := range pkg.DepsErrors {
			loadErrors = append(loadErrors, depErr.Err)
		}
		if pkg.Standard || pkg.Dir == "" {
			continue
		}
		lists := [][]string{pkg.GoFiles, pkg.CgoFiles, pkg.CFiles, pkg.CXXFiles, pkg.HFiles, pkg.SFiles, pkg.SysoFiles, pkg.EmbedFiles}
		if root.Tests && pkg.Module != nil && filepath.Clean(pkg.Module.Dir) == moduleDir {
			lists = append(lists, pkg.TestGoFiles, pkg.XTestGoFiles, pkg.TestEmbedFiles, pkg.XTestEmbedFiles)
		}
		for _, list := range lists {
			for _, name := range list {
				// A test main's generated source lives in the build cache,
				// named by an absolute path: it is outside the repository.
				if !filepath.IsAbs(name) {
					name = filepath.Join(pkg.Dir, filepath.FromSlash(name))
				}
				files[name] = true
			}
		}
		if pkg.Module != nil && pkg.Module.GoMod != "" {
			files[pkg.Module.GoMod] = true
			sum := filepath.Join(filepath.Dir(pkg.Module.GoMod), "go.sum")
			if _, err := os.Stat(sum); err == nil {
				files[sum] = true
			}
		}
	}
	if len(loadErrors) > 0 {
		// A package that does not load names none of its files: the closure
		// read would be partial, and a pass on it would prove nothing.
		sort.Strings(loadErrors)
		return fmt.Errorf("the closure of %s %s does not load:\n%s",
			root.Dir, strings.Join(root.Packages, " "), strings.Join(slices.Compact(loadErrors), "\n"))
	}
	return nil
}

// overlayReplacements returns the source paths a go build overlay replaces.
func overlayReplacements(overlayFile string) (map[string]bool, error) {
	data, err := os.ReadFile(overlayFile)
	if err != nil {
		return nil, err
	}
	var overlay struct{ Replace map[string]string }
	if err := json.Unmarshal(data, &overlay); err != nil {
		return nil, fmt.Errorf("decode %s: %w", overlayFile, err)
	}
	replaced := make(map[string]bool, len(overlay.Replace))
	for path := range overlay.Replace {
		replaced[filepath.Clean(path)] = true
	}
	return replaced, nil
}

// resolveDir returns dir, a slash path from repoRoot or an absolute path, as
// an absolute path.
func resolveDir(repoRoot, dir string) string {
	if filepath.IsAbs(dir) {
		// go list reports physical paths: a root reached through a symbolic
		// link would otherwise read every file it compiles as outside the
		// repository, and pass on nothing.
		if physical, err := filepath.EvalSymlinks(dir); err == nil {
			return physical
		}
		return dir
	}
	return filepath.Join(repoRoot, filepath.FromSlash(dir))
}

// runGo runs go with args in dir, a slash path from repoRoot or an absolute
// path, with env added to the environment, and returns its standard output.
func runGo(repoRoot, dir string, env, args []string) ([]byte, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = resolveDir(repoRoot, dir)
	cmd.Env = append(os.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go %s in %s: %w\n%s", strings.Join(args, " "), dir, err, stderr.String())
	}
	return out, nil
}

// listPackages runs go with args in dir, a slash path from repoRoot, with env
// added to the environment, and decodes the packages it lists as JSON.
func listPackages(repoRoot, dir string, env, args []string) ([]listedPackage, error) {
	out, err := runGo(repoRoot, dir, env, args)
	if err != nil {
		return nil, err
	}
	var pkgs []listedPackage
	decoder := json.NewDecoder(bytes.NewReader(out))
	for {
		var pkg listedPackage
		if err := decoder.Decode(&pkg); errors.Is(err, io.EOF) {
			return pkgs, nil
		} else if err != nil {
			return nil, fmt.Errorf("decode go list of %s: %w", dir, err)
		}
		pkgs = append(pkgs, pkg)
	}
}

// selects reports whether patterns select rel, a slash path from the
// project's directory. A "git:" include selects only a file Git lists.
func selects(rel string, patterns []string, listed bool) bool {
	if listed {
		return wsproto.SelectsPath(rel, patterns)
	}
	var ordinary []string
	for _, pattern := range patterns {
		if _, git := wsproto.GitFilePattern(strings.TrimPrefix(pattern, "!")); git && !strings.HasPrefix(pattern, "!") {
			continue
		}
		ordinary = append(ordinary, pattern)
	}
	return wsproto.SelectsPath(rel, ordinary)
}

// relTo returns fromRoot, a slash path from the repository root, as a slash
// path from projectDir.
func relTo(repoRoot, projectDir, fromRoot string) string {
	rel, err := filepath.Rel(projectDir, filepath.Join(repoRoot, filepath.FromSlash(fromRoot)))
	if err != nil {
		return fromRoot
	}
	return filepath.ToSlash(rel)
}

// trackedFiles lists the files Git tracks under repoRoot, as slash paths from
// it, restricted to pathspecs when any is given.
func trackedFiles(repoRoot string, pathspecs ...string) ([]string, error) {
	cmd := exec.Command("git", append([]string{"ls-files", "-z", "--"}, pathspecs...)...)
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files in %s: %w", repoRoot, err)
	}
	var files []string
	for _, file := range strings.Split(string(out), "\x00") {
		if file != "" {
			files = append(files, file)
		}
	}
	return files, nil
}

// trackedSet is the set of files a "git:" pattern can select under repoRoot,
// as slash paths from it: the files Git tracks, and the untracked files it
// does not ignore, as the CLI's Git candidates are.
func trackedSet(repoRoot string) (map[string]bool, error) {
	files, err := trackedFiles(repoRoot)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("git", "ls-files", "-z", "--others", "--exclude-standard")
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files --others in %s: %w", repoRoot, err)
	}
	set := make(map[string]bool, len(files))
	for _, file := range append(files, strings.Split(string(out), "\x00")...) {
		if file != "" {
			set[file] = true
		}
	}
	return set, nil
}

// FilePatterns reads options.test.filePatterns from a project manifest.
func FilePatterns(manifest string) ([]string, error) {
	data, err := os.ReadFile(manifest)
	if err != nil {
		return nil, err
	}
	var decoded struct {
		Options struct {
			Test struct {
				FilePatterns []string `json:"filePatterns"`
			} `json:"test"`
		} `json:"options"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return nil, fmt.Errorf("parse %s: %w", manifest, err)
	}
	return decoded.Options.Test.FilePatterns, nil
}

// The command a project runs with go run when its module cannot require this
// one: a published module requires no module of the repository's tooling.
const (
	// CommandModuleDir is the module that holds the command, from the
	// repository root.
	CommandModuleDir = "tooling/cli-repository"
	// CommandPackage is the command's package, relative to CommandModuleDir.
	CommandPackage = "./keyclosure/cmd/keyclosure"
)

// CommandRoot is what go run compiles to run the command, with GOWORK=off as
// the caller runs it: a project that runs it compiles it at run time, so its
// key holds the command's closure too.
func CommandRoot() Root {
	return Root{Dir: CommandModuleDir, Packages: []string{CommandPackage}, Env: []string{"GOWORK=off"}}
}

// ProjectMissing returns every file of the roots' closures that the test key
// of the project in projectDir does not hold: its putnami.json's
// options.test.filePatterns, and, with exemptLinked, the files of the
// packages its own test binaries link.
func ProjectMissing(projectDir string, roots []Root, exemptLinked bool) ([]string, error) {
	projectDir, err := filepath.EvalSymlinks(projectDir)
	if err != nil {
		return nil, err
	}
	repoRoot, err := RepositoryRoot(projectDir)
	if err != nil {
		return nil, err
	}
	patterns, err := FilePatterns(filepath.Join(projectDir, "putnami.json"))
	if err != nil {
		return nil, err
	}
	var linked map[string]bool
	if exemptLinked {
		if linked, err = Linked(projectDir); err != nil {
			return nil, err
		}
	}
	return MissingExcept(repoRoot, projectDir, patterns, roots, linked)
}
