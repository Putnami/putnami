package build

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/go/extension/internal/workspacejob/jobtest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

// A declared executable's tags join the build's own tags, whichever spelling
// the -tags flag uses, and the shared flags are never modified.
func TestWithTargetTags(t *testing.T) {
	cases := []struct {
		flags, tags []string
		want        string
	}{
		{nil, nil, ""},
		{[]string{"-trimpath"}, nil, "-trimpath"},
		{[]string{"-trimpath"}, []string{"a", "b"}, "-trimpath -tags a,b"},
		{[]string{"-tags", "x"}, []string{"a"}, "-tags x,a"},
		{[]string{"-tags", ""}, []string{"a"}, "-tags a"},
		{[]string{"-tags=x"}, []string{"a"}, "-tags=x,a"},
		{[]string{"--tags=x"}, []string{"a"}, "--tags=x,a"},
	}
	for _, tc := range cases {
		shared := append([]string(nil), tc.flags...)
		if got := strings.Join(withTargetTags(tc.flags, tc.tags), " "); got != tc.want {
			t.Errorf("withTargetTags(%q, %q) = %q, want %q", tc.flags, tc.tags, got, tc.want)
		}
		if strings.Join(shared, " ") != strings.Join(tc.flags, " ") {
			t.Errorf("withTargetTags modified its flags %q", tc.flags)
		}
	}
}

// The declared entrypoint tags join the entrypoint's target and no other, and
// no target is tagged without an explicit entrypoint.
func TestWithEntrypointTags(t *testing.T) {
	ctx := &pctx.Context{Project: pctx.Project{FullPath: t.TempDir()}}
	config := `{"name":"svc","options":{"@putnami/go":{"entrypoint":"./cmd/svc","entrypointTags":["svc_main"]}}}`
	if err := os.WriteFile(filepath.Join(ctx.Project.FullPath, "putnami.json"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	targets := []compileTarget{
		{pkg: "./cmd/svc", binaryPath: "svc"},
		{pkg: "./cmd/other", binaryPath: "other", tags: []string{"other"}},
	}
	got, err := withEntrypointTags(ctx, targets, "./cmd/svc")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got[0].tags, ",") != "svc_main" || strings.Join(got[1].tags, ",") != "other" {
		t.Errorf("tags = %v and %v, want [svc_main] and [other]", got[0].tags, got[1].tags)
	}
	untouched, err := withEntrypointTags(ctx, []compileTarget{{pkg: "./cmd/svc"}}, "")
	if err != nil || len(untouched[0].tags) != 0 {
		t.Errorf("without an entrypoint, tags = %v, %v", untouched[0].tags, err)
	}
}

// A host build compiles the entrypoint with its declared tags: the binary it
// writes runs the file only that tag admits.
func TestHostBuildCompilesTheEntrypointWithItsTags(t *testing.T) {
	goBinary := jobtest.RequireGo(t)
	t.Setenv("PATH", filepath.Dir(goBinary)+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx := newOrdinaryBuildProject(t, "application", "package main\n\nfunc main() { println(half) }\n")
	mustWriteBuildFile(t, filepath.Join(ctx.Project.FullPath, "main_on.go"), "//go:build probe_main\n\npackage main\n\nconst half = \"main\"\n")
	mustWriteBuildFile(t, filepath.Join(ctx.Project.FullPath, "main_off.go"), "//go:build !probe_main\n\npackage main\n\nconst half = \"all\"\n")
	mustWriteBuildFile(t, filepath.Join(ctx.Project.FullPath, "putnami.json"),
		`{"name":"@putnami/ordinary","options":{"@putnami/go":{"entrypoint":".","entrypointTags":["probe_main"]}}}`)

	status, data, err := Run(ctx, jsonl.New(), []string{"--phase", "compile", "--skip-deps", "--entrypoint", "."})
	if err != nil || status != "OK" {
		t.Fatalf("Run compile = %q, %v", status, err)
	}
	binaries, _ := data["binaryPaths"].([]string)
	if len(binaries) != 1 {
		t.Fatalf("binaryPaths = %v, want one", binaries)
	}
	out, err := exec.Command(binaries[0]).CombinedOutput()
	if err != nil {
		t.Fatalf("run %s: %v\n%s", binaries[0], err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "main" {
		t.Errorf("the entrypoint ran the %q half, want the one probe_main admits", got)
	}
}
