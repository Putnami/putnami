package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/exec"
	"go.putnami.dev/sdk/extension/jsonl"
)

// A pnpm dev add of bun-plugin-tailwind records `bun: false` in allowBuilds,
// keeping every other line, so a strict pnpm install does not stop on the
// install script of the `bun` npm package the plugin depends on.
func TestAPNPMAddOfBunPluginTailwindSkipsTheBunBuild(t *testing.T) {
	spectest.Proves(t, depsEditFeature, depsEditRequirement, "a-pnpm-add-of-bun-plugin-tailwind-skips-the-bun-build")
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":          `{"name":"shop","private":true,"packageManager":"pnpm@10.26.1"}`,
		"pnpm-workspace.yaml":   "packages:\n  - apps/*\n\nallowBuilds:\n  esbuild: true\n",
		"pnpm-lock.yaml":        "lockfileVersion: '9.0'\n",
		"apps/web/package.json": `{"name":"web"}`,
	}, depsEditAdd, []depsEditEntry{{Project: "web", Path: "apps/web", Modules: []string{"tailwindcss@^4.1.0", "bun-plugin-tailwind@^0.1.2"}}}, false)
	ctx.Params[depsEditDevParam] = []byte("true")
	stubRegistry(t, nil)
	mockLookPath(t, map[string]string{"pnpm": "/usr/bin/pnpm"})
	var seen string
	mockAllExec(t, func(_ string, args []string, _ ...exec.Option) (*exec.Result, error) {
		if slices.Equal(args, []string{"install"}) {
			data, _ := os.ReadFile(pnpmWorkspaceFile(dir))
			seen = string(data)
		}
		return &exec.Result{Success: true}, nil
	})

	runDepsEditOK(t, ctx)

	want := "packages:\n  - apps/*\n\nallowBuilds:\n  esbuild: true\n  bun: false\ncatalog:\n  tailwindcss: ^4.1.0\n  bun-plugin-tailwind: ^0.1.2\n"
	if seen != want {
		t.Fatalf("pnpm-workspace.yaml when pnpm install started =\n%s\nwant\n%s", seen, want)
	}
}

// The install of a pnpm workspace whose member declares bun-plugin-tailwind
// records `bun: false` in allowBuilds before pnpm install starts, and keeps an
// entry the repository wrote.
func TestAPNPMInstallSkipsTheBunBuildOfBunPluginTailwind(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install", "a-pnpm-install-skips-the-bun-build-of-bun-plugin-tailwind")
	for _, tc := range []struct{ name, file, want string }{
		{"no entry", "packages:\n  - web\n", "packages:\n  - web\nallowBuilds:\n  bun: false\n"},
		{"the repository's entry", "packages:\n  - web\nallowBuilds: { bun: true }\n", "packages:\n  - web\nallowBuilds: { bun: true }\n"},
		{"a flow mapping", "packages:\n  - web\nallowBuilds: { esbuild: true }\n", "packages:\n  - web\nallowBuilds: { esbuild: true, bun: false }\n"},
		{"an older list", "packages:\n  - web\nonlyBuiltDependencies:\n  - bun\n", "packages:\n  - web\nonlyBuiltDependencies:\n  - bun\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, dir := managerWorkspace(t, "{\n  \"name\": \"shop\",\n  \"private\": true\n}\n", map[string]string{
				"pnpm-lock.yaml":      "lockfileVersion: '9.0'\n",
				"pnpm-workspace.yaml": tc.file,
			})
			writeProbeFile(t, filepath.Join(dir, "web", "package.json"), `{"name":"web","devDependencies":{"bun-plugin-tailwind":"^0.1.2"}}`)
			ctx.WorkspaceProjects = []pctx.ProjectRef{{ID: "/web", Name: "web", Path: "web"}}
			mockLookPath(t, map[string]string{"pnpm": "/usr/bin/pnpm"})
			var seen string
			mockAllExec(t, func(_ string, args []string, _ ...exec.Option) (*exec.Result, error) {
				if slices.Equal(args, []string{"install"}) {
					data, _ := os.ReadFile(pnpmWorkspaceFile(dir))
					seen = string(data)
				}
				return &exec.Result{Success: true}, nil
			})
			if status, _, err := runWorkspaceInstall(ctx, jsonl.New(), nil); err != nil || status != "OK" {
				t.Fatalf("runWorkspaceInstall = %q, %v; want OK", status, err)
			}
			if seen != tc.want {
				t.Fatalf("pnpm-workspace.yaml when pnpm install started =\n%s\nwant\n%s", seen, tc.want)
			}
		})
	}
}

// A workspace that declares no such package gains no allowBuilds.
func TestWithSkippedBuildsAddsNothingForOtherPackages(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install", "a-pnpm-install-skips-the-bun-build-of-bun-plugin-tailwind")
	text, added, err := withSkippedBuilds("packages:\n  - web\n", []string{"react", "tailwindcss"})
	if err != nil || len(added) != 0 || text != "packages:\n  - web\n" {
		t.Fatalf("withSkippedBuilds = %q, %v, %v; want the text unchanged", text, added, err)
	}
}
