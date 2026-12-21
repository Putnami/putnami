package test

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"

	"go.putnami.dev/go/extension/internal/toolchain"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/sdk/extension/scratch"
)

// IdentityManifestFile is the command-output file test-identity-exec writes,
// the artifact test-exec folds in place of the project's dependency closure.
const IdentityManifestFile = "test-identity.json"

// identityManifestVersion is the version of the manifest's shape. A change
// of the shape changes it, so a manifest of one shape never equals a
// manifest of another.
const identityManifestVersion = 2

// IdentityManifest is what test-identity-exec writes: what the project's test
// binaries link from outside the project, as the Go toolchain compiles it.
//
// test-exec keys on the project's own files directly, its Go sources
// included, so the manifest names only what lies outside them:
//
//   - Packages maps each package the project's workspace dependencies hold,
//     and each package those packages import, to its content ID: the part of
//     its build ID after the last "/", the hash of its compiled output. An
//     edit of a dependency that compiles to the same bytes, such as a comment
//     within a line, leaves it unchanged.
//   - Modules maps each module the project's go.mod requires outside the
//     workspace to the version the build selects: a package the project
//     alone imports from it is named by that version.
//
// The listing names packages of the dependencies' whole modules, not only the
// ones the project imports: the import list follows the project's own
// sources, and a key that followed them would list again on every edit of the
// project. A dependency package the project does not import moves the
// manifest only when it compiles to other bytes.
//
// The listing runs with -trimpath, which keeps the checkout path out of every
// content ID: two machines whose workspace roots differ list the same
// identity for the same sources. The run itself builds untrimmed binaries,
// whose only difference is the embedded paths. The listing passes -race when
// the run does, which changes every compile. It passes no coverage flag:
// coverage adds counters to the packages -coverpkg names, a dependency in the
// same batch among them, for the run's report; the counters change no
// behavior, and the project's profile counts its own packages alone.
//
// Unresolved is set when a package could not be resolved, or the listing
// failed: a random value, so the manifest never equals another and the test
// run executes and reports the failure itself. Such a manifest is reported as
// a skip (RunIdentity), which the engine never stores for a task that is not
// deterministic, so no later run replays it.
type IdentityManifest struct {
	Version    int               `json:"version"`
	Go         string            `json:"go"`
	GOOS       string            `json:"goos"`
	GOARCH     string            `json:"goarch"`
	Flags      []string          `json:"flags"`
	Packages   map[string]string `json:"packages"`
	Modules    map[string]string `json:"modules"`
	Unresolved string            `json:"unresolved,omitempty"`

	// cause is why a listing that failed left the manifest unresolved.
	cause error
}

// listedPackage is the part of a `go list -json` entry the identity reads.
// Match and Deps let a batch cut a member's listing from its group's: the
// patterns that matched the package, and every package it imports.
type listedPackage struct {
	ImportPath string
	Match      []string
	Deps       []string
	BuildID    string
	GoFiles    []string
	CgoFiles   []string
	DepOnly    bool
	Standard   bool
	Module     *listedModule
	Error      *listedError
	DepsErrors []*listedError
}

// listedModule is the part of a `go list -m -json` entry, or of a package's
// module, the identity reads.
type listedModule struct {
	Path    string
	Version string
	Main    bool
	Replace *listedModule
	Error   *listedError
}

type listedError struct {
	Err string
}

// identityListFields are the fields RunIdentity asks `go list -json` for.
const identityListFields = "ImportPath,Match,Deps,BuildID,GoFiles,CgoFiles,DepOnly,Standard,Module,Error,DepsErrors"

// identityNonce returns the random value of an unresolved manifest. Tests
// replace it.
var identityNonce = func() (string, error) {
	var b [16]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// RunIdentity writes the test identity manifest of the project into the
// command output (IdentityManifestFile). It lists the packages of the
// project's direct workspace dependencies, and of the modules its go.mod
// replaces with a local directory, with
// `go list -e -trimpath -buildvcs=false -export -deps`, in the environment
// test-exec runs `go test` with (testCompileEnv) and with -race when the run
// passes it. It reads the version the build selects of every other module the
// go.mod requires with `go list -m`. A project without such a dependency or
// such a module makes no listing.
//
// A project without go.mod skips, as test-exec does. A listing that fails, or
// a package that does not resolve, writes an unresolved manifest and reports a
// skip: test-identity-exec is not deterministic, so the engine stores no entry
// for the skip and replays its manifest to no other run, and it still
// publishes the manifest's digest to test-exec. The test run then executes
// under a key no other run shares and reports the failure itself.
func RunIdentity(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	if len(ctx.SelectedProjects) > 0 {
		return runIdentityBatch(ctx, emit)
	}
	goBinary, err := toolchain.ResolveGo()
	if err != nil {
		return "FAILED", nil, err
	}
	dir := ctx.Project.FullPath
	goMod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		emit.Log("info", "No go.mod found, skipping the test identity")
		return "SKIP", nil, nil
	}
	options := readBatchOptions(ctx)
	env := testCompileEnv(dir, options.race, goBinary)
	if goScratch, err := scratch.New("putnami-go-tmp-"); err != nil {
		emit.Diagnostic("warning", "create Go work directory scratch: "+err.Error(), "", 0)
	} else {
		defer func() { _ = goScratch.Remove() }()
		if env, err = withGoTempDir(env, goScratch.Path()); err != nil {
			emit.Diagnostic("warning", err.Error(), "", 0)
		}
	}

	emit.PhaseStart("list")
	dependencyDirs, known := identityDependencyDirs(ctx)
	manifest, err := identityOf(goBinary, dir, env, options, goMod, dependencyDirs, known)
	if err != nil {
		emit.PhaseEnd("list", "failed")
		emit.Diagnostic("error", err.Error(), "", 0)
		return "FAILED", nil, nil
	}
	if why := manifest.unresolvedReason(); why != "" {
		emit.Log("info", why)
	}
	emit.PhaseEnd("list", "success")

	status, data, err := writeIdentityManifest(ctx.OutputPath, manifest)
	if err == nil {
		emit.Summary(manifest.summary())
	}
	return status, data, err
}

// unresolvedReason says why the manifest is unresolved, or "" when it is
// resolved.
func (m IdentityManifest) unresolvedReason() string {
	switch {
	case m.cause != nil:
		return "The dependencies of the test binaries could not be listed; the test run executes and reports why: " + m.cause.Error()
	case m.Unresolved != "":
		return "A dependency of the test binaries does not compile; the test run executes and reports why"
	}
	return ""
}

// summary counts what the manifest names.
func (m IdentityManifest) summary() string {
	return fmt.Sprintf("%d dependency packages, %d modules", len(m.Packages), len(m.Modules))
}

// writeIdentityManifest writes manifest into the command output at
// outputPath and returns the task's status and data: a skip for an
// unresolved manifest, which the engine stores for no later run.
func writeIdentityManifest(outputPath string, manifest IdentityManifest) (string, map[string]any, error) {
	data, err := encodeIdentityManifest(manifest)
	if err != nil {
		return "FAILED", nil, err
	}
	if err := os.MkdirAll(outputPath, 0o755); err != nil {
		return "FAILED", nil, err
	}
	if err := os.WriteFile(filepath.Join(outputPath, IdentityManifestFile), data, 0o644); err != nil {
		return "FAILED", nil, err
	}
	status := "OK"
	if manifest.Unresolved != "" {
		status = "SKIP"
	}
	return status, map[string]any{
		"packages":   len(manifest.Packages),
		"modules":    len(manifest.Modules),
		"unresolved": manifest.Unresolved != "",
		"manifest":   IdentityManifestFile,
	}, nil
}

// identityDependencyDirs returns the directory of each direct dependency of
// the project that holds a Go module, from the dependency closure the job
// context gives, sorted, and whether the context names them. The step's key
// folds the keys of these projects' generate steps, which fold their Go
// sources, so the identity lists again when one of them moves, and when the
// project gains or loses one. A closure that does not hold the project, or
// whose other members are no dependency of it, does not say which projects it
// depends on: a missing list means that nobody said, not that there is none.
func identityDependencyDirs(ctx *pctx.Context) ([]string, bool) {
	closure := ctx.Project.DependencyClosure
	var direct []string
	found := false
	for _, member := range closure {
		if member.FullPath == ctx.Project.FullPath || (member.FullPath == "" && member.Path == ctx.Project.Path) {
			direct, found = member.Dependencies, true
			break
		}
	}
	if !found || (len(direct) == 0 && len(closure) > 1) {
		return nil, false
	}
	var dirs []string
	for _, member := range closure {
		if !slices.Contains(direct, member.ID) {
			continue
		}
		dir := member.FullPath
		if dir == "" {
			dir = filepath.Join(ctx.WorkspaceRoot, member.Path)
		}
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			dirs = append(dirs, filepath.Clean(dir))
		}
	}
	slices.Sort(dirs)
	return slices.Compact(dirs), true
}

// identityOf returns the manifest of the project in dir, whose go.mod holds
// goMod and whose workspace dependencies are the modules at dependencyDirs,
// which known reports the job context named. It fails only when the
// toolchain does not answer `go env`; a listing that fails returns an
// unresolved manifest.
func identityOf(goBinary, dir string, env []string, options batchOptions, goMod []byte, dependencyDirs []string, known bool) (IdentityManifest, error) {
	facts, err := identityToolchain(goBinary, dir, env)
	if err != nil {
		return IdentityManifest{}, err
	}
	flags := binaryFlags{race: options.race}
	return identityFrom(facts, flags, goMod, dependencyDirs, known, identityLister{
		modules: func(required []string) ([]listedModule, error) {
			return listRequiredModules(goBinary, dir, env, required)
		},
		packages: func(dependencyDirs, localModules []string) ([]listedPackage, error) {
			patterns := identityPatterns(dir, dependencyDirs, localModules)
			if len(patterns) == 0 {
				return nil, nil
			}
			return listDependencyPackages(goBinary, dir, env, flags, patterns)
		},
	})
}

// identityLister answers the two listings of a manifest: the modules a
// go.mod requires, and the packages of the dependency directories and of the
// locally replaced modules with every package they import. A solo run asks
// the go command in the project; a batch answers from one listing of its
// group (identity_batch.go).
type identityLister struct {
	modules  func(required []string) ([]listedModule, error)
	packages func(dependencyDirs, localModules []string) ([]listedPackage, error)
}

// identityFrom builds the manifest of a project whose toolchain answered
// facts, whose go.mod holds goMod and whose workspace dependencies are the
// modules at dependencyDirs, from the answers of list. A listing that fails,
// or a package that does not resolve, leaves the manifest unresolved.
func identityFrom(facts identityToolchainFacts, flags binaryFlags, goMod []byte, dependencyDirs []string, known bool, list identityLister) (IdentityManifest, error) {
	manifest := IdentityManifest{
		Version:  identityManifestVersion,
		Flags:    append([]string{}, flags.args("")...),
		Packages: map[string]string{},
		Modules:  map[string]string{},
	}
	manifest.Go, manifest.GOOS, manifest.GOARCH = facts.GOVERSION, facts.GOOS, facts.GOARCH

	ownModule, required, err := identityRequirements(goMod)
	resolved := err == nil && known
	var local []string
	if err == nil && len(required) > 0 {
		var modules []listedModule
		modules, err = list.modules(required)
		if err == nil {
			var ok bool
			manifest.Modules, local, ok = selectedVersions(modules)
			resolved = resolved && ok
		}
	}
	if err == nil {
		var listed []listedPackage
		listed, err = list.packages(dependencyDirs, local)
		if err == nil {
			var ok bool
			manifest.Packages, ok = dependencyContentIDs(listed, ownModule)
			resolved = resolved && ok
		}
	}
	if err != nil || !resolved {
		nonce, nonceErr := identityNonce()
		if nonceErr != nil {
			return IdentityManifest{}, fmt.Errorf("draw the identity of unresolved test binaries: %w", nonceErr)
		}
		manifest.Unresolved = nonce
		manifest.cause = err
	}
	return manifest, nil
}

// identityRequirements returns the module path go.mod declares and the
// modules it requires, sorted.
func identityRequirements(goMod []byte) (string, []string, error) {
	file, err := modfile.ParseLax("go.mod", goMod, nil)
	if err != nil {
		return "", nil, fmt.Errorf("read go.mod: %w", err)
	}
	if file.Module == nil {
		return "", nil, errors.New("read go.mod: no module directive")
	}
	var required []string
	for _, requirement := range file.Require {
		required = append(required, requirement.Mod.Path)
	}
	slices.Sort(required)
	return file.Module.Mod.Path, slices.Compact(required), nil
}

// listRequiredModules runs `go list -m -e -json` over the required modules in
// dir and decodes its entries.
func listRequiredModules(goBinary, dir string, env []string, required []string) ([]listedModule, error) {
	args := append([]string{"list", "-m", "-e", "-json=Path,Version,Main,Replace,Error"}, required...)
	output, err := runGoCommand(goBinary, args, dir, env)
	if err != nil {
		return nil, fmt.Errorf("go list -m in %s: %w\n%s", dir, err, strings.TrimSpace(string(output)))
	}
	var modules []listedModule
	decoder := json.NewDecoder(bytes.NewReader(output))
	for {
		var module listedModule
		if err := decoder.Decode(&module); errors.Is(err, io.EOF) {
			return modules, nil
		} else if err != nil {
			return nil, fmt.Errorf("read go list -m in %s: %w", dir, err)
		}
		modules = append(modules, module)
	}
}

// selectedVersions returns the version the build selects of each module that
// is neither a workspace module nor replaced with a local directory, the
// paths of the modules replaced with a local directory, whose packages the
// listing names instead, and whether every module resolved. A workspace
// module is a main module: the project's dependencies name its packages.
func selectedVersions(modules []listedModule) (map[string]string, []string, bool) {
	versions := map[string]string{}
	var local []string
	resolved := true
	for _, module := range modules {
		switch {
		case module.Error != nil:
			resolved = false
		case module.Main:
		case module.Replace != nil && module.Replace.Version == "":
			local = append(local, module.Path)
		case module.Replace != nil:
			versions[module.Path] = module.Replace.Path + "@" + module.Replace.Version
		default:
			versions[module.Path] = module.Version
		}
	}
	slices.Sort(local)
	return versions, local, resolved
}

// identityPatterns are the package patterns of the listing in dir: each
// dependency directory, relative to dir, and each locally replaced module,
// with "/..." appended.
func identityPatterns(dir string, dependencyDirs, localModules []string) []string {
	var patterns []string
	for _, dependency := range dependencyDirs {
		rel, err := filepath.Rel(dir, dependency)
		if err != nil {
			rel = dependency
		}
		rel = filepath.ToSlash(rel)
		switch {
		case rel == ".":
			// The go command cleans "././..." to "./..." and reports that
			// spelling in Match, which a batch cuts its members by.
			patterns = append(patterns, "./...")
			continue
		case !strings.HasPrefix(rel, "../") && !filepath.IsAbs(rel):
			rel = "./" + rel
		}
		patterns = append(patterns, rel+"/...")
	}
	for _, module := range localModules {
		patterns = append(patterns, module+"/...")
	}
	return patterns
}

// identityToolchainFacts are the toolchain facts the manifest names.
type identityToolchainFacts struct {
	GOVERSION string
	GOOS      string
	GOARCH    string
}

// identityToolchain reads the version and the target platform of the
// toolchain `go test` builds with, in its environment.
func identityToolchain(goBinary, dir string, env []string) (identityToolchainFacts, error) {
	output, err := runGoCommand(goBinary, []string{"env", "-json", "GOVERSION", "GOOS", "GOARCH"}, dir, env)
	if err != nil {
		return identityToolchainFacts{}, fmt.Errorf("go env in %s: %w\n%s", dir, err, strings.TrimSpace(string(output)))
	}
	var facts identityToolchainFacts
	if err := json.Unmarshal(output, &facts); err != nil {
		return identityToolchainFacts{}, fmt.Errorf("read go env in %s: %w", dir, err)
	}
	return facts, nil
}

// identityListArgs are the `go list` arguments of the listing of patterns
// under flags: the packages they match and every package those import,
// compiled trimmed so their content IDs name no checkout path. -pgo=off:
// under -pgo=auto, a main package with a default.pgo among the patterns
// gives its dependencies profiled copies, which another project's test
// binaries never link, and which a listing of several roots names
// "pkg [main]"; their content IDs would follow what else the listing names.
// It also overrides -pgo in GOFLAGS: a profile changes how the compiler
// optimizes, never what the code does, so the identity names no profile.
func identityListArgs(flags binaryFlags, patterns []string) []string {
	args := []string{"list", "-e", "-trimpath", "-buildvcs=false", "-pgo=off", "-export", "-deps",
		"-json=" + identityListFields}
	args = append(args, flags.args("")...)
	return append(args, patterns...)
}

// listDependencyPackages runs the identity listing in dir and decodes its
// entries.
func listDependencyPackages(goBinary, dir string, env []string, flags binaryFlags, patterns []string) ([]listedPackage, error) {
	output, err := runGoCommand(goBinary, identityListArgs(flags, patterns), dir, env)
	if err != nil {
		return nil, fmt.Errorf("go list in %s: %w\n%s", dir, err, strings.TrimSpace(string(output)))
	}
	var listed []listedPackage
	decoder := json.NewDecoder(bytes.NewReader(output))
	for {
		var entry listedPackage
		if err := decoder.Decode(&entry); errors.Is(err, io.EOF) {
			return listed, nil
		} else if err != nil {
			return nil, fmt.Errorf("read go list in %s: %w", dir, err)
		}
		listed = append(listed, entry)
	}
}

// dependencyContentIDs returns the content ID of each listed package, and
// whether every one resolved. A package that did not load or compile has
// none, and a package of the project's own module, ownModule, does not
// resolve either: a dependency that imports the project compiles against the
// project's sources, which the identity's key does not fold. A package of
// the project's module that a module pattern matched, and that no listed
// package imports, is no dependency: the pattern of a replaced module whose
// path is a prefix of the project's module path also matches the project. A
// standard pseudo-package such as unsafe compiles to nothing and has an empty one. A
// matched package without a Go file to compile, one that holds tests alone,
// builds nothing and no package imports it: it has no entry.
func dependencyContentIDs(listed []listedPackage, ownModule string) (map[string]string, bool) {
	ids := make(map[string]string, len(listed))
	resolved := true
	for _, entry := range listed {
		if !entry.DepOnly && !entry.Standard && len(entry.GoFiles) == 0 && len(entry.CgoFiles) == 0 {
			continue
		}
		if entry.Module != nil && entry.Module.Path == ownModule {
			if entry.DepOnly {
				resolved = false
			}
			continue
		}
		id, ok := contentID(entry)
		if !ok {
			resolved = false
			continue
		}
		ids[entry.ImportPath] = id
	}
	return ids, resolved
}

// contentID returns the content ID of a listed package: the part of its
// build ID after the last "/".
func contentID(entry listedPackage) (string, bool) {
	if entry.Error != nil || len(entry.DepsErrors) > 0 {
		return "", false
	}
	if entry.BuildID == "" {
		return "", entry.Standard
	}
	return entry.BuildID[strings.LastIndex(entry.BuildID, "/")+1:], true
}

// encodeIdentityManifest renders the manifest as indented JSON with its maps
// sorted, followed by a newline: the same bytes for the same identity.
func encodeIdentityManifest(manifest IdentityManifest) ([]byte, error) {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
