package configextract

import (
	"os"
	"path/filepath"
	"testing"
)

// Config extraction reads the module's own sources only: a module nested in
// the project declares its own config blocks, and the task's key stops at
// the nested project's root (class B2 of the go.work unchanged-run ADR).
func TestCollectGoFilesStopsAtANestedModule(t *testing.T) {
	dir := t.TempDir()
	for rel, content := range map[string]string{
		"go.mod":               "module example.com/svc\n",
		"main.go":              "package main\n",
		"clients/go/go.mod":    "module example.com/svc/clients/go\n",
		"clients/go/client.go": "package client\n",
	} {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, err := collectGoFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || filepath.Base(files[0]) != "main.go" {
		t.Fatalf("collectGoFiles = %v, want main.go alone", files)
	}
}
