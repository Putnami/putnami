package platform

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A declared executable may carry build tags; a tag that is empty or holds a
// comma, a space or a tab is refused, since it would join the -tags list as
// something else.
func TestReadGoExecutablesTags(t *testing.T) {
	write := func(t *testing.T, tags string) string {
		t.Helper()
		root := t.TempDir()
		config := `{"options":{"@putnami/go":{"executables":[{"name":"x","package":"./cmd/x","tags":` + tags + `}]}}}`
		if err := os.WriteFile(filepath.Join(root, "putnami.json"), []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
		return root
	}
	got, err := ReadGoExecutables(write(t, `["putnami_runtime_codegen"]`))
	if err != nil || len(got) != 1 || strings.Join(got[0].Tags, ",") != "putnami_runtime_codegen" {
		t.Fatalf("executables = %+v, %v", got, err)
	}
	for _, bad := range []string{`[""]`, `["a,b"]`, `["a b"]`, `["a\tb"]`} {
		if _, err := ReadGoExecutables(write(t, bad)); err == nil {
			t.Errorf("tags %s were accepted", bad)
		}
	}
}

// The entrypoint may carry build tags of its own, under the same rule as a
// declared executable's; a project that declares none reads nil.
func TestReadGoEntrypointTags(t *testing.T) {
	write := func(t *testing.T, goOptions string) string {
		t.Helper()
		root := t.TempDir()
		config := `{"options":{"@putnami/go":` + goOptions + `}}`
		if err := os.WriteFile(filepath.Join(root, "putnami.json"), []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
		return root
	}
	got, err := ReadGoEntrypointTags(write(t, `{"entrypointTags":["putnami_runtime_main"]}`))
	if err != nil || strings.Join(got, ",") != "putnami_runtime_main" {
		t.Fatalf("entrypoint tags = %v, %v", got, err)
	}
	if got, err := ReadGoEntrypointTags(write(t, `{"entrypoint":"./cmd/x"}`)); err != nil || got != nil {
		t.Errorf("no declared tags = %v, %v, want nil", got, err)
	}
	if got, err := ReadGoEntrypointTags(t.TempDir()); err != nil || got != nil {
		t.Errorf("no project config = %v, %v, want nil", got, err)
	}
	for _, bad := range []string{`[""]`, `["a,b"]`, `["a b"]`, `["a\tb"]`} {
		if _, err := ReadGoEntrypointTags(write(t, `{"entrypointTags":`+bad+`}`)); err == nil {
			t.Errorf("entrypoint tags %s were accepted", bad)
		}
	}
}
