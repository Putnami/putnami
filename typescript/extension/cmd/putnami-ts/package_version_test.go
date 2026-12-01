package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	job "go.putnami.dev/protocol/job"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/typescript/extension/internal/git"
)

// The CLI runs package~docker in a workspace with no .git above it, such as a
// source archive: it reads no version and writes a context without one. The
// image still packages, as the Go extension's does.
func TestRunPackageDocker_OutsideARepositoryPackagesTheImage(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "image-on-a-fresh-workspace", "an-image-packages-outside-a-repository")
	t.Setenv(git.SourceRevisionEnv, "")
	ctx, dir := makeTestCtx(t)
	ctx.ProtocolVersion = job.ProtocolVersion2
	compileDir := filepath.Join(dir, ".putnami", "out", "project", "~build", "compile")
	os.MkdirAll(compileDir, 0o755)
	os.WriteFile(filepath.Join(compileDir, "serve-linux-x64"), []byte("binary"), 0o755)
	ctx.Params = pctx.Params{"dry-run": json.RawMessage(`true`), "port": json.RawMessage(`3000`)}

	if _, err := git.GetVersionInfo(dir); err == nil {
		t.Fatal("git reads a version in the test workspace; it must be outside every repository")
	}
	status, _, err := runPackageDocker(ctx, jsonl.New(), nil)
	if err != nil || status != "OK" {
		t.Fatalf("runPackageDocker() = %q, %v; want OK", status, err)
	}
}
