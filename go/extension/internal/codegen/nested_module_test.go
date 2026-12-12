package codegen

import (
	"os"
	"path/filepath"
	"testing"
)

// The generator parses the module's own sources only: a module nested in the
// project, such as a generated client, is another module, and its sources
// neither feed the visitors nor move the generation hash. The generate task's
// key stops at the nested project's root by the same rule (class B2 of the go.work unchanged-run ADR).
func TestParseProjectStopsAtANestedModule(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/svc\n")
	write("main.go", "package main\n")
	write("clients/go/go.mod", "module example.com/svc/clients/go\n")
	write("clients/go/client.go", "package client\n")
	_, files, before, err := parseProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	for path := range files {
		if filepath.Base(path) == "client.go" {
			t.Fatalf("parseProject parsed %s, a source of the nested module", path)
		}
	}
	write("clients/go/client.go", "package client\n\nfunc Changed() {}\n")
	if _, _, after, err := parseProject(dir); err != nil || after != before {
		t.Fatalf("an edit in the nested module moved the hash (%v)", err)
	}
}
