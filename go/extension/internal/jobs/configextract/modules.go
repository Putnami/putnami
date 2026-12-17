package configextract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/build"
	"os"
	"os/exec"
	"strings"

	"go.putnami.dev/go/extension/internal/toolchain"
)

// moduleLocator finds the source directory of a package of another module,
// so the resolver can read a config type declared outside the project's own
// module. It asks the go command, in the environment the extension builds the
// project with (GOWORK forced to the governing go.work), where each package
// is: `go list -find -e -json <import path>` answers the directory the build
// reads it from (a workspace module, a replace, the module cache or the vendor
// directory) and downloads a module the cache lacks. It also says whether the
// package is in the standard library, whatever its path looks like.
//
// The locator runs one go command per package, and only for a package a
// config type names that the project's own tree does not declare.
type moduleLocator struct {
	projectModule string
	// command runs the go command in the project directory and returns its
	// standard output; tests replace it.
	command func(args ...string) ([]byte, error)
}

// listedPackage is the part of `go list -json` the locator reads.
type listedPackage struct {
	ImportPath string
	Dir        string
	Name       string
	Standard   bool
	Module     *struct {
		Path string
		Main bool
	}
	Error *struct{ Err string }
}

func newModuleLocator(projectPath, projectModule string) *moduleLocator {
	return &moduleLocator{
		projectModule: projectModule,
		command: func(args ...string) ([]byte, error) {
			return runGoCommand(projectPath, args...)
		},
	}
}

// runGoCommand runs the go command the extension resolves, with the
// environment goCommandEnv gives a build of the project.
func runGoCommand(projectPath string, args ...string) ([]byte, error) {
	goBinary, err := toolchain.ResolveGo()
	if err != nil {
		return nil, err
	}
	// goBinary is resolved by the toolchain and args are fixed by this
	// package; they are passed as direct argv without a shell.
	cmd := exec.Command(goBinary, args...) //nolint:gosec
	cmd.Dir = projectPath
	cmd.Env = goCommandEnv(projectPath, goBinary)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("go %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// goCommandEnv is the environment of the go commands the locator runs: the one
// WorkspaceBuildEnv gives a build of the project, GOWORK forced to the
// governing go.work. Tests add a module proxy to it.
// The platform is buildContext's, so whether the go command finds files for a
// package does not depend on the host; the extractor selects the files it
// reads with buildContext itself.
var goCommandEnv = func(projectPath, goBinary string) []string {
	return append(toolchain.WorkspaceBuildEnv(os.Environ(), projectPath, goBinary),
		"GOOS="+buildContext.GOOS, "GOARCH="+buildContext.GOARCH, "CGO_ENABLED=0")
}

// packageDir returns the directory that holds the sources of importPath. It
// returns false, with no error, for a standard library package and a package
// of the project's own module that its tree does not hold; it returns an error
// when the go command cannot locate the package, such as a module it cannot
// download.
func (l *moduleLocator) packageDir(importPath string) (string, bool, error) {
	// The sanitizers need cgo, which the pinned platform turns off: a GOFLAGS
	// that enables one would stop go list, so the command line turns them off.
	out, err := l.command("list", "-find", "-e", "-json", "-race=false", "-msan=false", "-asan=false", "--", importPath)
	if err != nil {
		return "", false, err
	}
	var pkg listedPackage
	if err := json.Unmarshal(out, &pkg); err != nil {
		return "", false, fmt.Errorf("go list %s: unreadable answer: %w", importPath, err)
	}
	// A located package can still carry an error, such as no file for the
	// platform: its directory is read all the same, through buildContext.
	switch {
	case pkg.Standard:
		return "", false, nil
	case pkg.Module != nil && pkg.Module.Path == l.projectModule:
		return "", false, nil
	case pkg.Dir != "":
		return pkg.Dir, true, nil
	case pkg.Error != nil:
		return "", false, errors.New(pkg.Error.Err)
	}
	return "", false, fmt.Errorf("go list %s: no directory", importPath)
}

// buildContext decides which files of another module's package the
// extractor reads. It is fixed, not the host's, so the schema does not
// depend on the machine that extracts it: linux/amd64 without cgo, the
// platform of a workload image. A file whose build constraint excludes that
// platform, such as `//go:build ignore` or a _windows.go suffix, is skipped.
var buildContext = func() build.Context {
	ctx := build.Default
	ctx.GOOS = "linux"
	ctx.GOARCH = "amd64"
	ctx.CgoEnabled = false
	ctx.Compiler = "gc"
	ctx.BuildTags = nil
	// The tool tags of a default linux/amd64 build (GOAMD64=v1).
	ctx.ToolTags = []string{"amd64.v1"}
	return ctx
}()
