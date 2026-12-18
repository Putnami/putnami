//go:build unix

package main

import (
	"os"
	"path/filepath"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/jsonl"
)

// A lint with the workspace configuration, fixing as it does outside CI,
// neither reports nor rewrites the files a project serves as they are under
// public/: a stylesheet with duplicate properties and an SVG with stray
// indentation stay byte for byte.
func TestLintLeavesThePublicFolderAlone(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "lint", "a-default-lint-leaves-the-public-folder-alone")
	requireBun(t)
	installed := installedNodeModules(t)
	ctx := writeStarter(t)
	nodeModules := filepath.Join(ctx.WorkspaceRoot, "node_modules")
	linkPackage(t, installed, nodeModules, "@biomejs/biome")
	linkBin(t, nodeModules, "biome", "@biomejs/biome/bin/biome")
	files := map[string]string{
		"public/styles.css":         "a{color:red;color:blue}\n.b   {   margin : 0 }\n",
		"public/default-avatar.svg": "<svg xmlns=\"http://www.w3.org/2000/svg\">\n        <circle r=\"1\"/>\n</svg>\n",
	}
	for name, content := range files {
		writeProbeFile(t, filepath.Join(ctx.WorkspaceRoot, "webapp", filepath.FromSlash(name)), content)
	}

	for _, job := range []struct {
		name string
		run  func() (string, map[string]any, error)
	}{
		{"lint", func() (string, map[string]any, error) { return runLint(ctx, jsonl.New(), nil) }},
		{"lint~check", func() (string, map[string]any, error) {
			return runLintCheck(withParams(ctx, map[string]any{"fix": false}), jsonl.New(), nil)
		}},
	} {
		status, _, err := job.run()
		expectJobOK(t, job.name, status, err)
	}
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(ctx.WorkspaceRoot, "webapp", filepath.FromSlash(name)))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q (%v), want it untouched", name, got, err)
		}
	}
}
