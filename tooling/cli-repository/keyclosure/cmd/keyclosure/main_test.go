package main

import (
	"os"
	"path/filepath"
	"testing"

	"go.putnami.dev/tooling/cli/repository/keyclosure"
)

// The command passes on a project whose key holds what its roots compile, the
// command's own closure included, and fails on one whose key does not.
func TestTheCommandFailsOnAKeyThatDoesNotHoldTheClosure(t *testing.T) {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := keyclosure.RepositoryRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	// The probe project sits in .putnami, which Git ignores and no project
	// scan reads, two levels below the root, so one pattern can select every
	// file of the repository.
	if dir = filepath.Join(root, ".putnami"); os.MkdirAll(dir, 0o755) != nil {
		t.Fatal("create .putnami")
	}
	const roots = `[{"Dir":"go/framework/client","Packages":["./..."],"Env":["GOWORK=off"]}]`
	for _, tc := range []struct {
		name     string
		patterns string
		want     int
	}{
		{"a key that holds the whole repository", `["../../**"]`, 0},
		{"a key that holds the client alone", `["../../go/framework/client/**"]`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project, err := os.MkdirTemp(dir, ".keyclosure-probe-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(project) })
			manifest := `{"options":{"test":{"filePatterns":` + tc.patterns + `}}}`
			if err := os.WriteFile(filepath.Join(project, "putnami.json"), []byte(manifest), 0o600); err != nil {
				t.Fatal(err)
			}
			if code := run([]string{"-project", project, "-roots", roots}); code != tc.want {
				t.Fatalf("exit %d, want %d", code, tc.want)
			}
		})
	}
	if code := run([]string{"-roots", "{"}); code != 2 {
		t.Fatalf("malformed roots: exit %d, want 2", code)
	}
}
