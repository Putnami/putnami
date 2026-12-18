//go:build unix

package main

import (
	"os"
	"path/filepath"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

// With the pnpm on PATH, an adopted pnpm repository whose pnpm-workspace.yaml
// holds a catalog and no packages installs the catalog: dependency of a new
// project: the install lists the project, and pnpm installs it.
func TestARealPNPMInstallsTheNewProjectOfAnAdoptedRepository(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install",
		"an-adopted-pnpm-repository-without-a-list-gains-one")
	requireManager(t, "pnpm")
	fakeRegistry := startFakeNPMRegistry(t, fetchTestBearer,
		fakeNPMPackage{name: "@fake/plain", version: "2.0.0", files: map[string]string{"index.js": "module.exports = 2\n"}})

	root := t.TempDir()
	writeProbeFile(t, filepath.Join(root, "package.json"), `{"name":"shop","private":true}`)
	writeProbeFile(t, filepath.Join(root, "pnpm-workspace.yaml"), "catalog:\n  '@fake/plain': 2.0.0\n")
	writeProbeFile(t, filepath.Join(root, ".npmrc"), "@fake:registry="+fakeRegistry.URL()+"\n")
	writeProbeFile(t, filepath.Join(root, "apps", "chatbot", "package.json"), `{"name":"chatbot","dependencies":{"@fake/plain":"catalog:"}}`)
	writeAdoptionConfig(t, root, true)

	home := t.TempDir()
	for _, name := range managerLocationVariables {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", t.TempDir())
	userConfig := filepath.Join(home, ".npmrc")
	writeProbeFile(t, userConfig, "//"+fakeRegistry.Host()+"/:_authToken="+fetchTestBearer+"\n")
	t.Setenv("NPM_CONFIG_USERCONFIG", userConfig)

	ctx := &pctx.Context{WorkspaceRoot: root, Extension: pctx.Extension{Name: "@putnami/typescript", Root: t.TempDir()}, Params: pctx.Params{}}
	writeProbeFile(t, filepath.Join(ctx.Extension.Root, "putnami.extension.json"), `{}`)
	writeExtensionConfigDefaults(t, ctx.Extension.Root)
	withRegistries(t, ctx, `{"npm":{"scopes":{"@fake":"`+fakeRegistry.URL()+`"}}}`)
	ctx.WorkspaceProjects = []pctx.ProjectRef{
		{ID: "/", Name: "shop", Path: "."},
		{ID: "/apps/chatbot", Name: "chatbot", Path: "apps/chatbot"},
	}

	if status, _, err := runWorkspaceInstall(ctx, jsonl.New(), nil); err != nil || status != "OK" {
		t.Fatalf("runWorkspaceInstall = %q, %v; want OK", status, err)
	}
	if !isRegularFile(filepath.Join(root, "apps", "chatbot", "node_modules", "@fake", "plain", "index.js")) {
		t.Fatalf("pnpm did not install @fake/plain for apps/chatbot; pnpm-workspace.yaml:\n%s", readTextFile(t, pnpmWorkspaceFile(root)))
	}
}
