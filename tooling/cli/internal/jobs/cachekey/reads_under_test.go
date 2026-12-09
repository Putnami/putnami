package cachekey

import (
	"os"
	"path/filepath"
	"testing"

	"go.putnami.dev/tooling/cli/internal/store"
)

// A directory the watcher does not enter counts as read unless the store's
// collection provably skips it for the selection.
func TestReadsUnderFollowsWhatTheStoreCollects(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "p")
	for _, dir := range []string{"src/vendor", "dist", "vendor", "node_modules", ".cache", "out"} {
		if err := os.MkdirAll(filepath.Join(project, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(root, "x", "vendor")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(project, "lib")
	if err := os.Symlink(other, linked); err != nil {
		t.Fatal(err)
	}
	var scanner selectionScanner
	for _, c := range []struct {
		name     string
		dir      string
		patterns []string
		under    string
		want     bool
	}{
		{"a recursive pattern skips below its prefix", project, []string{"src/**"}, "src/vendor", false},
		{"a recursive pattern that names it", project, []string{"vendor/**"}, "vendor", true},
		{"a pattern elsewhere", project, []string{"docs/**"}, "dist", false},
		{"a non-recursive pattern whose segments match", project, []string{"*/x.js"}, "dist", true},
		{"a non-recursive pattern that cannot reach it", project, []string{"src/*.go"}, "dist", false},
		{"an empty set walks dist", project, nil, "dist", true},
		{"an empty set walks vendor", project, nil, "src/vendor", true},
		{"an empty set skips node_modules", project, nil, "node_modules", false},
		{"an empty set skips a dot-name", project, nil, ".cache", false},
		{"the selection's own directory", filepath.Join(project, "dist"), []string{"*.js"}, ".", true},
		{"an empty set skips out", project, nil, "out", false},
		{"a pattern above the selection's directory", filepath.Join(project, "src"), []string{"../vendor/*.go"}, "vendor", true},
		{"a pattern that leaves and comes back", project, []string{"../p/dist/*.js"}, "dist", true},
		{"a pattern up that cannot reach it", filepath.Join(project, "src"), []string{"../*.go"}, "node_modules", false},
		{"a recursive pattern from above skips it", filepath.Join(project, "src"), []string{"../**"}, "dist", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(c.dir, c.under)
			if c.under != "." {
				dir = filepath.Join(project, c.under)
			}
			got := scanner.Select(c.dir, c.patterns, nil).readsUnder(dir, store.PathsRegion([]string{dir}))
			if got != c.want {
				t.Errorf("readsUnder(%s) = %v, want %v", dir, got, c.want)
			}
		})
	}
	// A pattern whose root is a link into the directory reads it.
	if !scanner.Select(project, []string{"lib/*.go"}, nil).readsUnder(other, store.PathsRegion([]string{other})) {
		t.Error("a pattern through a link into the directory does not read it")
	}
	// Named paths are read wherever they lie.
	if !regionSelection(store.PathsRegion([]string{filepath.Join(project, "dist", "a.js")})).readsUnder(filepath.Join(project, "dist"), store.PathsRegion([]string{filepath.Join(project, "dist")})) {
		t.Error("a named path under the directory is not read")
	}
}
