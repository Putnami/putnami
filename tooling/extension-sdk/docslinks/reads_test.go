package docslinks

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The targets a document's anchored links name are the files whose headings
// the check reads: a link without an anchor, to the document itself, to a
// file that is not Markdown, out of the workspace or not relative names none.
func TestAnchoredTargetsListTheFilesWhoseHeadingsTheCheckReads(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "pkg", "README.md")
	source := []byte("# Pkg\n\n" +
		"[guide](doc/guide.md#install) and [again](./doc/guide.md#usage)\n" +
		"[spaced](doc/a%20b.md#x) [query](../CHANGELOG.md?plain=1#v1)\n" +
		"[plain](doc/other.md) [self](README.md#pkg) [here](#pkg)\n" +
		"[code](main.go#L3) [out](../../outside.md#x) [web](https://example.com/a.md#x)\n" +
		"`[span](doc/span.md#x)`\n")
	got := AnchoredTargets(root, file, source)
	want := []string{"CHANGELOG.md", "pkg/doc/a b.md", "pkg/doc/guide.md"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("AnchoredTargets = %v, want %v", got, want)
	}
}

// The listed targets are exactly the files the check reads headings from: a
// heading renamed in a listed target breaks the link, and an edit to a file
// that is not listed changes no finding.
func TestAnchoredTargetsCoverTheHeadingsTheCheckReads(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("README.md", "# Root\n\n[guide](doc/guide.md#install) [plain](doc/plain.md)\n")
	write("doc/guide.md", "# Install\n")
	write("doc/plain.md", "# Plain\n")
	readme := filepath.Join(root, "README.md")
	source, err := os.ReadFile(readme)
	if err != nil {
		t.Fatal(err)
	}
	if got := AnchoredTargets(root, readme, source); !reflect.DeepEqual(got, []string{"doc/guide.md"}) {
		t.Fatalf("AnchoredTargets = %v, want [doc/guide.md]", got)
	}
	check := func() int {
		t.Helper()
		findings, err := Check(root, []string{readme})
		if err != nil {
			t.Fatal(err)
		}
		return len(findings)
	}
	if n := check(); n != 0 {
		t.Fatalf("findings = %d, want 0", n)
	}
	write("doc/plain.md", "# Renamed\n")
	if n := check(); n != 0 {
		t.Errorf("an edit to a target no anchor names changed the verdict: %d finding(s)", n)
	}
	write("doc/guide.md", "# Setup\n")
	if n := check(); n != 1 {
		t.Errorf("a renamed heading of a listed target gave %d finding(s), want 1", n)
	}
}
