package repositorychecks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tooling/cli/doc is published nowhere and shipped nowhere, so it holds only
// what has no better home: the contributor internals page, the compatibility
// budget its tests read, the telemetry Legitimate Interests Assessment the
// published telemetry page links, the ADRs and the generated rehearsal report.
// A user fact belongs in tooling/doc, a command or flag list in the catalog,
// and a behavior in the spec and test that hold it.
const cliDocDir = "tooling/cli/doc/"

var cliDocFiles = map[string]bool{
	"01-internals.md":                   true,
	"02-compatibility-and-migration.md": true,
	"cli-telemetry-lia.md":              true,
}

var cliDocDirs = map[string]bool{
	"adr":     true,
	"reports": true,
}

// strayCLIDocs returns the paths under tooling/cli/doc that the layout does
// not allow. exists reports whether the work tree still holds a path.
func strayCLIDocs(paths []string, exists func(string) bool) (seen int, stray []string) {
	for _, path := range paths {
		rest, ok := strings.CutPrefix(path, cliDocDir)
		if !ok || !exists(path) {
			continue
		}
		seen++
		if first, _, nested := strings.Cut(rest, "/"); nested {
			if !cliDocDirs[first] {
				stray = append(stray, path)
			}
			continue
		}
		if !cliDocFiles[rest] {
			stray = append(stray, path)
		}
	}
	return seen, stray
}

func TestTheCLIDocFolderHoldsOnlyItsAllowedPages(t *testing.T) {
	t.Parallel()
	root, paths := repositoryPaths(t)
	seen, stray := strayCLIDocs(paths, func(path string) bool {
		_, err := os.Stat(filepath.Join(root, filepath.FromSlash(path)))
		return err == nil
	})
	if seen == 0 {
		t.Fatalf("no file under %s: refusing a vacuous check", cliDocDir)
	}
	for _, path := range stray {
		t.Errorf("%s: tooling/cli/doc holds only 01-internals.md, 02-compatibility-and-migration.md, cli-telemetry-lia.md, adr/ and reports/; write a user fact in tooling/doc, a command or flag in the catalog, a behavior in its spec and test", path)
	}
}

func TestAStrayCLIDocIsRefused(t *testing.T) {
	t.Parallel()
	present := map[string]bool{
		"tooling/cli/doc/01-internals.md":                   true,
		"tooling/cli/doc/adr/a-decision.md":                 true,
		"tooling/cli/doc/reports/release-rehearsal.md":      true,
		"tooling/cli/doc/03-commands.md":                    true,
		"tooling/cli/doc/notes/a-note.md":                   true,
		"tooling/cli/doc/10-caching.md":                     false,
		"tooling/doc/02-cli.md":                             true,
		"tooling/cli/doc/cli-telemetry-lia.md":              true,
		"tooling/cli/doc/02-compatibility-and-migration.md": true,
	}
	paths := make([]string, 0, len(present))
	for path := range present {
		paths = append(paths, path)
	}
	seen, stray := strayCLIDocs(paths, func(path string) bool { return present[path] })
	if seen != 7 {
		t.Errorf("seen = %d, want 7 (a deleted path and a path outside the folder are not counted)", seen)
	}
	assertFindings(t, stray, "tooling/cli/doc/03-commands.md", "tooling/cli/doc/notes/a-note.md")
}
