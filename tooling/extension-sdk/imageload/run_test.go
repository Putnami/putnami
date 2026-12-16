package imageload

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/random"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/sdk/extension/pkgmeta"
)

// stubDocker puts a docker on PATH that records each call in the returned log.
func stubDocker(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stub docker is a shell script")
	}
	stubs := t.TempDir()
	log := filepath.Join(stubs, "docker.log")
	script := "#!/bin/sh\necho \"$*\" >> \"" + log + "\"\n"
	if err := os.WriteFile(filepath.Join(stubs, "docker"), []byte(script), 0o755); err != nil { //nolint:gosec // a test script
		t.Fatal(err)
	}
	t.Setenv("PATH", stubs+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

// recordCandidate writes what a package-docker step leaves in its output, or
// what a cache hit of that step restores: an OCI layout and its manifest.
func recordCandidate(t *testing.T, root, projectPath string, tags []string) {
	t.Helper()
	dir := pkgmeta.PackageOutputDir(root, projectPath, "docker")
	img, err := random.Image(256, 1)
	if err != nil {
		t.Fatal(err)
	}
	lp, err := layout.Write(filepath.Join(dir, "oci"), empty.Index)
	if err != nil {
		t.Fatal(err)
	}
	if err := lp.AppendImage(img); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(pkgmeta.DockerManifest{Image: "api", Tags: tags, Layout: "oci"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o644); err != nil { //nolint:gosec // a test file
		t.Fatal(err)
	}
}

func TestRunLoadsTheRecordedCandidateUnderEachTag(t *testing.T) {
	spectest.Proves(t, "tooling/extension-authoring", "local-image-publication-boundary", "docker-load-loads-the-recorded-candidate-on-every-run")
	log := stubDocker(t)
	root := t.TempDir()
	recordCandidate(t, root, "apps/api", []string{"api:c-0123456789ab", "api:bench"})
	ctx := &pctx.Context{WorkspaceRoot: root, Project: pctx.Project{Name: "api", Path: "apps/api"}}

	// The job reads only the restored output, so every run loads, the first
	// one and each one the cache serves the docker step to.
	for run := 1; run <= 2; run++ {
		status, _, err := Run(ctx, jsonl.New(), []string{"--docker-load"})
		if err != nil || status != "OK" {
			t.Fatalf("run %d: status %s, error %v", run, status, err)
		}
	}
	got, err := os.ReadFile(log) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	calls := strings.Split(strings.TrimSpace(string(got)), "\n")
	if len(calls) != 4 || !strings.HasPrefix(calls[0], "load -i ") || calls[1] != "tag api:c-0123456789ab api:bench" ||
		!strings.HasPrefix(calls[2], "load -i ") || calls[3] != "tag api:c-0123456789ab api:bench" {
		t.Errorf("docker ran %q, want a load and a tag on each run", calls)
	}
}

func TestRunLoadsNothingWithoutTheFlagOnADryRunOrWithoutAnImage(t *testing.T) {
	log := stubDocker(t)
	ctx := &pctx.Context{WorkspaceRoot: t.TempDir(), Project: pctx.Project{Name: "api", Path: "apps/api"}}
	load := []string{"--docker-load"}

	// The step runs on every image package, and --docker-load is off.
	recordCandidate(t, ctx.WorkspaceRoot, "apps/api", []string{"api:c-1"})
	if status, _, err := Run(ctx, jsonl.New(), nil); err != nil || status != "SKIP" {
		t.Errorf("--docker-load off: status %s, error %v", status, err)
	}
	if status, _, err := Run(ctx, jsonl.New(), []string{"--docker-load=false"}); err != nil || status != "SKIP" {
		t.Errorf("--docker-load=false: status %s, error %v", status, err)
	}
	if status, _, err := Run(ctx, jsonl.New(), []string{"--docker-load", "--dry-run"}); err != nil || status != "OK" {
		t.Errorf("a dry run: status %s, error %v", status, err)
	}
	// A library, or a step that packaged nothing, leaves its docker output
	// empty.
	if err := os.RemoveAll(pkgmeta.PackageOutputDir(ctx.WorkspaceRoot, "apps/api", "docker")); err != nil {
		t.Fatal(err)
	}
	if status, _, err := Run(ctx, jsonl.New(), load); err != nil || status != "SKIP" {
		t.Errorf("no image packaged: status %s, error %v", status, err)
	}
	// A manifest that names no layout is a broken candidate.
	recordCandidate(t, ctx.WorkspaceRoot, "apps/api", []string{"api:c-1"})
	manifest := filepath.Join(pkgmeta.PackageOutputDir(ctx.WorkspaceRoot, "apps/api", "docker"), "manifest.json")
	if err := os.WriteFile(manifest, []byte(`{"image":"api","tags":["api:c-1"]}`), 0o644); err != nil { //nolint:gosec // a test file
		t.Fatal(err)
	}
	if status, _, err := Run(ctx, jsonl.New(), load); err == nil || status != "FAILED" || !strings.Contains(err.Error(), "no layout") {
		t.Errorf("no layout: status %s, error %v", status, err)
	}
	// A layout outside the docker output is a broken candidate too.
	for _, outside := range []string{"../oci", "/tmp/oci", "."} {
		if err := os.WriteFile(manifest, []byte(`{"image":"api","tags":["api:c-1"],"layout":"`+outside+`"}`), 0o644); err != nil { //nolint:gosec // a test file
			t.Fatal(err)
		}
		if status, _, err := Run(ctx, jsonl.New(), load); err == nil || status != "FAILED" || !strings.Contains(err.Error(), "outside its docker output") {
			t.Errorf("layout %q: status %s, error %v", outside, status, err)
		}
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Errorf("docker ran without an image to load: %v", err)
	}
}
