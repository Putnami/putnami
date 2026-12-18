package workspaceclient

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"go.putnami.dev/sdk/extension/tscscript"
)

// The TypeScript emitter formats every file it writes with Biome, from the
// client project's biome.json or biome.jsonc, or else the workspace root's,
// with the EditorConfig beside that file. So the configuration, every file its
// `extends` chain reaches and that EditorConfig decide the emitted bytes, and
// the cache key of client-generate-ts must fold each of them.
const (
	biomeConfigFile  = "biome.json"
	biomeConfigCFile = "biome.jsonc"
	editorConfigFile = ".editorconfig"
	// maxExtendsDepth bounds an `extends` chain, so a cycle through distinct
	// spellings of one path ends.
	maxExtendsDepth = 16
)

// formatterKeyProjectFiles are the client-generate-ts key globs relative to the
// client project that fold a formatter input.
var formatterKeyProjectFiles = []string{editorConfigFile, biomeConfigFile, biomeConfigCFile}

// biomeConfigNames are the names of a Biome configuration in one directory, in
// the order Biome, the emitter and the TypeScript lint prefer them.
var biomeConfigNames = []string{biomeConfigFile, biomeConfigCFile}

// formatterKeyWorkspaceFiles are the client-generate-ts key globs relative to
// the workspace root that fold a formatter input. An installed extension lives
// under .putnami/bin/extensions/<name>, and a workspace configuration may
// extend the Biome configuration it ships in its config folder, as
// @putnami/typescript's config/biome.json.
var formatterKeyWorkspaceFiles = []string{
	editorConfigFile,
	biomeConfigFile,
	biomeConfigCFile,
	".putnami/bin/extensions/*/config/" + biomeConfigFile,
}

// FormatterKeyPatterns returns the key globs that fold the formatter inputs:
// project-relative ones and workspace-relative ones. The cache key of
// client-generate-ts declares each of them, in the same scope.
func FormatterKeyPatterns() (projectFiles, workspaceFiles []string) {
	return append([]string(nil), formatterKeyProjectFiles...), append([]string(nil), formatterKeyWorkspaceFiles...)
}

// FormatterInputs returns every workspace-relative file the emitter's
// canonicalizer reads to format a client in projectRel, sorted. Only files that
// exist are returned: a candidate the resolution would use if present is not
// an input of the run that did not read it, and the key's globs make its later
// appearance a miss.
//
// An `extends` entry that names no workspace file fails the resolution: a
// package specifier, a path outside the workspace, or a file that does not
// exist. A silently unhashed formatter input is the cache lie the key exists
// to prevent.
func FormatterInputs(workspaceRoot, projectRel string) ([]string, error) {
	configRel := ""
	for _, dir := range []string{projectRel, "."} {
		for _, name := range biomeConfigNames {
			if candidate := path.Join(dir, name); configRel == "" && regularWorkspaceFile(workspaceRoot, candidate) {
				configRel = candidate
			}
		}
	}
	if configRel == "" {
		return nil, nil
	}
	inputs := map[string]bool{}
	if err := collectBiomeConfigChain(workspaceRoot, configRel, inputs, 0); err != nil {
		return nil, err
	}
	if editorConfig := path.Join(path.Dir(configRel), editorConfigFile); regularWorkspaceFile(workspaceRoot, editorConfig) {
		inputs[editorConfig] = true
	}
	resolved := make([]string, 0, len(inputs))
	for input := range inputs {
		resolved = append(resolved, input)
	}
	sort.Strings(resolved)
	return resolved, nil
}

// RequireKeyedFormatterInputs fails when a formatter input of the client in
// projectRel is not folded by a key glob of FormatterKeyPatterns, or cannot be
// resolved. It runs before the emitter, so no cache entry is ever stored for a
// client whose bytes depend on a file the key does not read.
func RequireKeyedFormatterInputs(workspaceRoot, projectRel string) error {
	inputs, err := FormatterInputs(workspaceRoot, projectRel)
	if err != nil {
		return fmt.Errorf("resolve the Biome configuration of %s: %w", projectRel, err)
	}
	for _, input := range inputs {
		if !formatterInputKeyed(input, projectRel) {
			return fmt.Errorf("the Biome configuration of %s reads %s, which the client-generate-ts cache key does not fold; "+
				"extend the workspace root biome.json or a configuration an installed extension ships in its config folder", projectRel, input)
		}
	}
	return nil
}

// requireKeyedProjectFormatterInputs is RequireKeyedFormatterInputs for the
// client project at the absolute path project.
func requireKeyedProjectFormatterInputs(workspaceRoot, project string) error {
	projectRel, err := filepath.Rel(workspaceRoot, project)
	if err != nil {
		return fmt.Errorf("locate the client project %s in the workspace: %w", project, err)
	}
	projectRel = filepath.ToSlash(projectRel)
	if projectRel == ".." || strings.HasPrefix(projectRel, "../") {
		return fmt.Errorf("the client project %s is outside the workspace %s", project, workspaceRoot)
	}
	return RequireKeyedFormatterInputs(workspaceRoot, projectRel)
}

// formatterInputKeyed reports whether a key glob of FormatterKeyPatterns folds
// the workspace-relative input of the client in projectRel. It applies the
// CLI's two scopes: project globs match below the project, workspace globs
// below the root.
func formatterInputKeyed(input, projectRel string) bool {
	return CoveredByKey(input, projectRel, formatterKeyProjectFiles, formatterKeyWorkspaceFiles)
}

// CoveredByKey reports whether a project glob or a workspace glob matches the
// workspace-relative input of the project in projectRel.
func CoveredByKey(input, projectRel string, projectGlobs, workspaceGlobs []string) bool {
	for _, glob := range workspaceGlobs {
		if matched, err := path.Match(glob, input); err == nil && matched {
			return true
		}
	}
	prefix := ""
	if projectRel != "." {
		prefix = strings.TrimSuffix(projectRel, "/") + "/"
	}
	if !strings.HasPrefix(input, prefix) {
		return false
	}
	relative := strings.TrimPrefix(input, prefix)
	for _, glob := range projectGlobs {
		if matched, err := path.Match(glob, relative); err == nil && matched {
			return true
		}
	}
	return false
}

type biomeExtends struct {
	Extends []string `json:"extends"`
}

// collectBiomeConfigChain follows `extends` the way Biome does: each entry is
// resolved against the directory of the file that declares it. The path stays
// lexical, so a file reached through an installed extension's link keeps the
// workspace path the key globs match.
func collectBiomeConfigChain(workspaceRoot, configRel string, inputs map[string]bool, depth int) error {
	if depth > maxExtendsDepth {
		return fmt.Errorf("biome configuration %q extends more than %d levels deep", configRel, maxExtendsDepth)
	}
	if inputs[configRel] {
		return nil
	}
	inputs[configRel] = true
	data, err := os.ReadFile(filepath.Join(workspaceRoot, filepath.FromSlash(configRel))) //nolint:gosec // workspace-relative configuration
	if err != nil {
		return fmt.Errorf("read biome configuration %q: %w", configRel, err)
	}
	var config biomeExtends
	if err := json.Unmarshal(tscscript.StripJSONC(data), &config); err != nil {
		return fmt.Errorf("parse biome configuration %q: %w", configRel, err)
	}
	base := path.Dir(configRel)
	for _, extended := range config.Extends {
		if strings.TrimSpace(extended) == "" {
			continue
		}
		// A bare specifier resolves through node module resolution, which is no
		// workspace path a key glob can name.
		if !strings.HasPrefix(extended, ".") && !strings.HasPrefix(extended, "/") {
			return fmt.Errorf("biome configuration %q extends the package specifier %q, "+
				"which is not a declarable workspace cache-key path", configRel, extended)
		}
		next, err := workspaceLocalPath(path.Join(base, extended), extended)
		if err != nil {
			return fmt.Errorf("resolve biome extends %q from %q: %w", extended, configRel, err)
		}
		if !regularWorkspaceFile(workspaceRoot, next) {
			return fmt.Errorf("biome configuration %q extends %q, which is not a workspace file", configRel, extended)
		}
		if err := collectBiomeConfigChain(workspaceRoot, next, inputs, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func regularWorkspaceFile(workspaceRoot, rel string) bool {
	info, err := os.Stat(filepath.Join(workspaceRoot, filepath.FromSlash(rel))) //nolint:gosec // workspace-relative path
	return err == nil && info.Mode().IsRegular()
}

// workspaceLocalPath cleans joined, the declared entry resolved against its
// file's directory, and refuses a path that leaves the workspace or an entry
// that is absolute.
func workspaceLocalPath(joined, declared string) (string, error) {
	clean := path.Clean(joined)
	if clean == "." || clean == ".." || path.IsAbs(declared) || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("path %q is outside the workspace", declared)
	}
	return clean, nil
}
