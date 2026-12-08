package repositorychecks

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"
	"testing"
)

// A third-party tool integration lives in integrations/<tool>, and no project
// outside integrations/ depends on one: no putnami.json dependency names a
// project under /integrations/, no go.mod requires or replaces an
// integration's Go module, and no package.json dependency names an
// integration's package or project.

const integrationsRoot = "integrations/"

// integrationNames are the names by which a manifest depends on an
// integration.
type integrationNames struct {
	modules  map[string]bool // Go module paths
	packages map[string]bool // package.json and putnami.json names
}

// manifestKind returns the manifest a repository path is, or "" for none or a
// fixture.
func manifestKind(repoPath string) string {
	switch name := path.Base(repoPath); {
	case isFixturePath(repoPath):
		return ""
	case name == "go.mod" || name == "package.json" || name == "putnami.json":
		return name
	}
	return ""
}

// readIntegrationNames reads the module paths and package names of the
// integrations among paths.
func readIntegrationNames(paths []string, read func(string) (string, error)) (integrationNames, error) {
	names := integrationNames{modules: map[string]bool{}, packages: map[string]bool{}}
	for _, repoPath := range paths {
		kind := manifestKind(repoPath)
		if kind == "" || !strings.HasPrefix(repoPath, integrationsRoot) {
			continue
		}
		content, err := read(repoPath)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return names, err
		}
		if kind == "go.mod" {
			for _, line := range strings.Split(content, "\n") {
				if fields := strings.Fields(line); len(fields) == 2 && fields[0] == "module" {
					names.modules[fields[1]] = true
				}
			}
			continue
		}
		var manifest struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal([]byte(content), &manifest); err != nil {
			return names, fmt.Errorf("%s: %w", repoPath, err)
		}
		if manifest.Name != "" {
			names.packages[manifest.Name] = true
		}
	}
	return names, nil
}

// goModReferences returns the words of the require and replace directives of
// a go.mod: module paths, versions and replacement paths.
func goModReferences(content string) []string {
	var words []string
	block := ""
	for _, line := range strings.Split(content, "\n") {
		line, _, _ = strings.Cut(line, "//")
		fields := strings.Fields(line)
		switch {
		case len(fields) == 0:
			continue
		case block != "":
			if fields[0] == ")" {
				block = ""
				continue
			}
		case fields[0] == "require" || fields[0] == "replace":
			if len(fields) > 1 && fields[1] == "(" {
				block = fields[0]
				continue
			}
			fields = fields[1:]
		default:
			continue
		}
		words = append(words, fields...)
	}
	return words
}

// dependedNames returns what a manifest outside integrations/ depends on.
func dependedNames(kind, content string) ([]string, error) {
	switch kind {
	case "go.mod":
		return goModReferences(content), nil
	case "putnami.json":
		var project struct {
			Dependencies []string `json:"dependencies"`
		}
		err := json.Unmarshal([]byte(content), &project)
		return project.Dependencies, err
	}
	var manifest packageManifest
	err := json.Unmarshal([]byte(content), &manifest)
	names := slices.Concat(keys(manifest.Dependencies), keys(manifest.DevDependencies), keys(manifest.PeerDependencies),
		keys(manifest.OptionalDependencies), manifest.BundleDependencies, manifest.BundledDependencies)
	return names, err
}

func (names integrationNames) names(dependency string) bool {
	if dependency == "/integrations" || strings.HasPrefix(dependency, "/"+integrationsRoot) || names.packages[dependency] {
		return true
	}
	for module := range names.modules {
		if dependency == module || strings.HasPrefix(dependency, module+"/") {
			return true
		}
	}
	return false
}

// integrationDependents returns the manifests outside integrations/ that
// depend on an integration. read returns a file's content, or fs.ErrNotExist
// for a path the work tree deleted.
func integrationDependents(paths []string, read func(string) (string, error), integrations integrationNames) (manifests int, findings []string, err error) {
	for _, repoPath := range paths {
		kind := manifestKind(repoPath)
		if kind == "" || strings.HasPrefix(repoPath, integrationsRoot) {
			continue
		}
		content, readErr := read(repoPath)
		if errors.Is(readErr, fs.ErrNotExist) {
			continue
		}
		if readErr != nil {
			return manifests, findings, readErr
		}
		dependencies, parseErr := dependedNames(kind, content)
		if parseErr != nil {
			return manifests, findings, fmt.Errorf("%s: %w", repoPath, parseErr)
		}
		manifests++
		for _, dependency := range dependencies {
			if integrations.names(dependency) {
				findings = append(findings, repoPath+" depends on the integration "+dependency)
			}
		}
	}
	sort.Strings(findings)
	return manifests, slices.Compact(findings), nil
}

func TestNoProjectOutsideIntegrationsDependsOnOne(t *testing.T) {
	t.Parallel()
	root, paths := repositoryPaths(t)
	read := repositoryFileReader(root)
	integrations, err := readIntegrationNames(paths, read)
	if err != nil {
		t.Fatal(err)
	}
	if len(integrations.modules) == 0 || len(integrations.packages) == 0 {
		t.Fatalf("integrations/ declares modules %v and names %v: refusing a vacuous check", integrations.modules, integrations.packages)
	}
	manifests, findings, err := integrationDependents(paths, read, integrations)
	if err != nil {
		t.Fatal(err)
	}
	if manifests == 0 {
		t.Fatal("no manifest outside integrations/: refusing a vacuous check")
	}
	for _, finding := range findings {
		t.Errorf("%s; an integration is a leaf: depend on the protocol it implements", finding)
	}
}

func TestADependencyOnAnIntegrationIsRefused(t *testing.T) {
	t.Parallel()
	contents := map[string]string{
		"integrations/nx/go.mod":          "module go.putnami.dev/integrations/nx\n\ngo 1.25.7\n",
		"integrations/nx/putnami.json":    `{"name": "@putnami/nx"}`,
		"integrations/turbo/package.json": `{"name": "@putnami/turbo-js"}`,
		"integrations/moon/putnami.json":  `{"name": "@putnami/moon", "dependencies": ["/integrations/nx"]}`,
		"integrations/putnami.json":       `{"includes": ["moon", "nx", "turbo"]}`,
		"tooling/a/putnami.json":          `{"name": "@putnami/a", "dependencies": ["/protocols/cli", "/integrations/nx"]}`,
		"tooling/b/go.mod": "module go.putnami.dev/tooling/b\n\nrequire (\n\tgo.putnami.dev/protocol/cli v0.0.0\n" +
			"\tgo.putnami.dev/integrations/nx v0.0.0 // indirect\n)\n\nreplace go.putnami.dev/integrations/nx => ../../integrations/nx\n",
		"tooling/c/go.mod":          "module go.putnami.dev/tooling/c\n\n// go.putnami.dev/integrations/nx is a leaf\nrequire go.putnami.dev/protocol/cli v0.0.0\n",
		"typescript/d/package.json": `{"name": "d", "dependencies": {"@putnami/web": "workspace:*"}, "devDependencies": {"@putnami/nx": "workspace:*"}}`,
		"typescript/e/package.json": `{"name": "e", "peerDependencies": {"@putnami/turbo-js": "^1"}, "bundleDependencies": ["@putnami/turbo-js"]}`,
		"tooling/f/testdata/go.mod": "module f\n\nrequire go.putnami.dev/integrations/nx v0.0.0\n",
		"sites/g/putnami.json":      `{"name": "g", "dependencies": ["/protocols/sitecontent"], "docs": ["/integrations/nx/doc/01-nx.md"]}`,
	}
	paths := make([]string, 0, len(contents))
	for repoPath := range contents {
		paths = append(paths, repoPath)
	}
	read := func(repoPath string) (string, error) { return contents[repoPath], nil }
	integrations, err := readIntegrationNames(paths, read)
	if err != nil {
		t.Fatal(err)
	}
	manifests, findings, err := integrationDependents(paths, read, integrations)
	if err != nil {
		t.Fatal(err)
	}
	if manifests != 6 {
		t.Errorf("checked %d manifests, want 6", manifests)
	}
	assertFindings(t, findings,
		"tooling/a/putnami.json depends on the integration /integrations/nx",
		"tooling/b/go.mod depends on the integration go.putnami.dev/integrations/nx",
		"typescript/d/package.json depends on the integration @putnami/nx",
		"typescript/e/package.json depends on the integration @putnami/turbo-js",
	)
}
