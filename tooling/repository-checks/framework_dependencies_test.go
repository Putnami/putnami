package repositorychecks

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// A TypeScript framework package carries no third-party runtime dependency:
// its dependencies, peer, optional and bundled dependencies name only
// @putnami/ packages, except react and react-dom in
// @putnami/web and @putnami/ui, and optional
// peer dependencies in @putnami/document. Development dependencies are free.

var frameworkPackageManifest = regexp.MustCompile(`^typescript/framework/[^/]+/package\.json$`)

// frameworkThirdPartyRuntime names the third-party packages a framework
// package may depend on at run time; a name ending in /* allows its scope.
var frameworkThirdPartyRuntime = map[string][]string{
	"@putnami/web": {"react", "react-dom"},
	"@putnami/ui":  {"react", "react-dom"},
}

// optionalPeersOnly names the framework packages whose third-party runtime
// dependencies are optional peer dependencies only.
var optionalPeersOnly = map[string]bool{"@putnami/document": true}

func allowedThirdParty(allowed []string, name string) bool {
	for _, pattern := range allowed {
		if pattern == name || (strings.HasSuffix(pattern, "/*") && strings.HasPrefix(name, strings.TrimSuffix(pattern, "*"))) {
			return true
		}
	}
	return false
}

// thirdPartyRuntimeDependencies returns the third-party runtime dependencies
// a framework package declares outside what it is allowed.
func thirdPartyRuntimeDependencies(repoPath string, manifest packageManifest) []string {
	fields := map[string][]string{
		"dependencies":         keys(manifest.Dependencies),
		"peerDependencies":     keys(manifest.PeerDependencies),
		"optionalDependencies": keys(manifest.OptionalDependencies),
		"bundleDependencies":   manifest.BundleDependencies,
		"bundledDependencies":  manifest.BundledDependencies,
	}
	var findings []string
	for field, names := range fields {
		for _, name := range names {
			switch {
			case strings.HasPrefix(name, "@putnami/"):
			case field == "peerDependencies" && optionalPeersOnly[manifest.Name]:
				if !manifest.PeerDependenciesMeta[name].Optional {
					findings = append(findings, fmt.Sprintf("%s: the peer dependency %s is not optional in peerDependenciesMeta", repoPath, name))
				}
			case !allowedThirdParty(frameworkThirdPartyRuntime[manifest.Name], name):
				findings = append(findings, fmt.Sprintf("%s: %s names the third-party package %s", repoPath, field, name))
			}
		}
	}
	sort.Strings(findings)
	return findings
}

func keys(values map[string]string) []string {
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	return names
}

// frameworkDependencyFindings checks every framework package.json among
// paths. read returns a file's content, or fs.ErrNotExist for a path the work
// tree deleted.
func frameworkDependencyFindings(paths []string, read func(string) (string, error)) (packages int, findings []string, err error) {
	for _, repoPath := range paths {
		if !frameworkPackageManifest.MatchString(repoPath) {
			continue
		}
		content, readErr := read(repoPath)
		if errors.Is(readErr, fs.ErrNotExist) {
			continue
		}
		if readErr != nil {
			return packages, findings, readErr
		}
		var manifest packageManifest
		if err := json.Unmarshal([]byte(content), &manifest); err != nil {
			return packages, findings, fmt.Errorf("%s: %w", repoPath, err)
		}
		packages++
		findings = append(findings, thirdPartyRuntimeDependencies(repoPath, manifest)...)
	}
	return packages, findings, nil
}

func TestFrameworkPackagesCarryNoThirdPartyRuntimeDependency(t *testing.T) {
	t.Parallel()
	root, paths := repositoryPaths(t)
	packages, findings, err := frameworkDependencyFindings(paths, repositoryFileReader(root))
	if err != nil {
		t.Fatal(err)
	}
	if packages == 0 {
		t.Fatal("no typescript/framework/*/package.json: refusing a vacuous check")
	}
	for _, finding := range findings {
		t.Errorf("%s; implement it in the framework or keep it a development dependency", finding)
	}
}

func TestAThirdPartyRuntimeDependencyIsRefused(t *testing.T) {
	t.Parallel()
	contents := map[string]string{
		"typescript/framework/web/package.json": `{"name": "@putnami/web",
			"dependencies": {"@putnami/runtime": "workspace:*", "react": "^19", "react-router": "^7", "lodash": "^4"},
			"devDependencies": {"happy-dom": "^20"}}`,
		"typescript/framework/ui/package.json": `{"name": "@putnami/ui",
			"dependencies": {"@emotion/react": "^11", "react-dom": "^19"},
			"peerDependencies": {"@emotion-fork/react": "^1"}}`,
		"typescript/framework/document/package.json": `{"name": "@putnami/document",
			"dependencies": {"@google-cloud/firestore": "^7"},
			"peerDependencies": {"@google-cloud/firestore": "^7", "mongodb": "^6"},
			"peerDependenciesMeta": {"@google-cloud/firestore": {"optional": true}}}`,
		"typescript/framework/utils/package.json": `{"name": "@putnami/utils",
			"optionalDependencies": {"react": "^19"}, "bundleDependencies": ["chalk"]}`,
		"typescript/framework/events/package.json": `{"name": "@putnami/events", "bundledDependencies": true}`,
		"typescript/samples/app/package.json":      `{"name": "app", "dependencies": {"lodash": "^4"}}`,
	}
	paths := make([]string, 0, len(contents))
	for repoPath := range contents {
		paths = append(paths, repoPath)
	}
	packages, findings, err := frameworkDependencyFindings(paths, func(repoPath string) (string, error) {
		return contents[repoPath], nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if packages != 5 {
		t.Errorf("counted %d packages, want 5", packages)
	}
	assertFindings(t, findings,
		"typescript/framework/web/package.json: dependencies names the third-party package react-router",
		"typescript/framework/web/package.json: dependencies names the third-party package lodash",
		"typescript/framework/ui/package.json: dependencies names the third-party package @emotion/react",
		"typescript/framework/ui/package.json: peerDependencies names the third-party package @emotion-fork/react",
		"typescript/framework/document/package.json: dependencies names the third-party package @google-cloud/firestore",
		"typescript/framework/document/package.json: the peer dependency mongodb is not optional in peerDependenciesMeta",
		"typescript/framework/utils/package.json: optionalDependencies names the third-party package react",
		"typescript/framework/utils/package.json: bundleDependencies names the third-party package chalk",
	)
}
