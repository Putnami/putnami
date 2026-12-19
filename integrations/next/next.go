// Package next is @putnami/next: it adopts a Next.js app as a Putnami project
// whose build, lint and test run the app's own scripts through its package
// manager, with the stack core of go.putnami.dev/tooling/stacks. Next.js keeps
// its own cache: the manifest disables Putnami's. The app keeps working while
// its routes move to a Putnami TypeScript project, one at a time.
package next

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	diag "go.putnami.dev/protocol/diagnostic"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/observe/detect/nodeworkspace"
	"go.putnami.dev/tooling/stacks"
)

// ExtensionName is the extension's name.
const ExtensionName = "@putnami/next"

// Tasks are the profile tasks, each run by the app's script of the same name.
var Tasks = []string{"build", "lint", "test"}

// ConfigFiles are the names of a Next.js config, any one of which marks an
// app directory.
var ConfigFiles = []string{"next.config.js", "next.config.mjs", "next.config.cjs", "next.config.ts", "next.config.mts"}

//go:embed profile.json
var profileJSON []byte

// Stack returns the Next.js stack: the embedded profile, Detect and the
// run-script command its steps run.
func Stack() (stacks.Stack, error) {
	profile, err := stacks.Decode(profileJSON)
	if err != nil {
		return stacks.Stack{}, fmt.Errorf("profile.json: %w", err)
	}
	return stacks.Stack{
		Extension: ExtensionName,
		Profile:   profile,
		Detect:    Detect,
		Commands:  map[string]stacks.Command{RunScriptCommand: RunScript},
	}, nil
}

// App is a Next.js app directory: it holds a Next.js config and a
// package.json that depends on next.
type App struct {
	// Dir is the workspace-relative directory, "." for the root.
	Dir string
	// Name is the package name, empty when package.json names none.
	Name string
	// Scripts are the profile tasks the package.json has a script for, in
	// the order of Tasks.
	Scripts []string
}

// ReadApp reads the app at the workspace-relative dir under root; ok is false
// when dir is no Next.js app. A directory with a Next.js config whose
// package.json cannot be read is an error, so a broken manifest never reads as
// an app that went away.
func ReadApp(root, dir string) (App, bool, error) {
	if configFile(root, dir) == "" {
		return App{}, false, nil
	}
	manifest, err := readManifest(root, dir)
	if err != nil {
		return App{}, false, fmt.Errorf("%s: %w", path.Join(dir, nodeworkspace.PackageJSON), err)
	}
	if manifest == nil {
		return App{}, false, nil
	}
	if _, ok := manifest.Dependencies["next"]; !ok {
		if _, ok := manifest.DevDependencies["next"]; !ok {
			return App{}, false, nil
		}
	}
	app := App{Dir: dir, Name: manifest.Name}
	for _, task := range Tasks {
		if manifest.Scripts[task] != "" {
			app.Scripts = append(app.Scripts, task)
		}
	}
	return app, true, nil
}

// CodeManifestInvalid is an app directory whose package.json cannot be read.
const CodeManifestInvalid = "next.manifest_invalid"

// Detect names the Next.js apps among the candidate paths. Each is its own
// stack root and an application, named by its package name, and runs the
// profile tasks it has a script for; an app with none of the scripts is no
// project. A directory whose putnami.json names
// extensions without this one is left to them: a route moved to a Putnami
// project is that project's. A directory under testdata, node_modules or
// another directory the sync skips is no app.
func Detect(root string, request wsproto.ProbeRequest) ([]stacks.Component, []diag.Diagnostic) {
	var out []stacks.Component
	var diags []diag.Diagnostic
	for _, candidate := range request.Paths {
		dir, ok := wsproto.NormalizeProbePath(candidate)
		if !ok {
			continue
		}
		// The workspace root is never a project: init moves a root app first.
		if dir == wsproto.ProbeRootPath || inSkippedDir(dir) {
			continue
		}
		app, ok, err := ReadApp(root, dir)
		if err != nil {
			diags = append(diags, diag.Warningf(CodeManifestInvalid, path.Join(dir, nodeworkspace.PackageJSON), "%v", err))
			continue
		}
		if !ok || len(app.Scripts) == 0 {
			continue
		}
		if extensions := declaredExtensions(root, dir); len(extensions) > 0 && !slices.Contains(extensions, ExtensionName) {
			continue
		}
		watched := []string{path.Join(dir, wsproto.ConfigFilename)}
		for _, name := range append(slices.Clone(ConfigFiles), lockfiles...) {
			watched = append(watched, path.Join(dir, name))
		}
		out = append(out, stacks.Component{
			Path:       dir,
			Name:       app.Name,
			SourceFile: path.Join(dir, nodeworkspace.PackageJSON),
			Root:       dir,
			Type:       "application",
			Tasks:      app.Scripts,
			Watched:    watched,
		})
	}
	return out, diags
}

// inSkippedDir reports whether a workspace-relative directory lies in one the
// walk for apps never enters, such as a test fixture under testdata.
func inSkippedDir(dir string) bool {
	for _, segment := range strings.Split(dir, "/") {
		if slices.Contains(skippedDirs, segment) || (segment != "." && strings.HasPrefix(segment, ".")) {
			return true
		}
	}
	return false
}

// lockfiles are the lockfiles of the package managers run-script knows.
var lockfiles = []string{"pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb", "package-lock.json", "npm-shrinkwrap.json"}

// manifest is the subset of a package.json the extension reads.
type manifest struct {
	Name            string            `json:"name"`
	PackageManager  string            `json:"packageManager"`
	Scripts         map[string]string `json:"scripts"`
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
}

// readManifest reads the package.json of the workspace-relative dir; nil
// when there is none.
func readManifest(root, dir string) (*manifest, error) {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dir), nodeworkspace.PackageJSON)) //nolint:gosec // a workspace-relative path under the workspace root
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// configFile is the Next.js config of dir, or "" when it holds none.
func configFile(root, dir string) string {
	for _, name := range ConfigFiles {
		if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(dir), name)); err == nil && info.Mode().IsRegular() {
			return name
		}
	}
	return ""
}

// declaredExtensions reads the extensions the putnami.json of dir names.
func declaredExtensions(root, dir string) []string {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dir), wsproto.ConfigFilename)) //nolint:gosec // a workspace-relative path under the workspace root
	if err != nil {
		return nil
	}
	var doc struct {
		Extensions []string `json:"extensions"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return nil
	}
	return doc.Extensions
}
