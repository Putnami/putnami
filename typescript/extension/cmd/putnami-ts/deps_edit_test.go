package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/exec"
	"go.putnami.dev/sdk/extension/jsonl"
)

const depsEditFeature = "typescript/typescript-project-toolchain"
const depsEditRequirement = "dependency-edits"

// depsEditWorkspace writes the given files under a fresh workspace root and
// returns a context whose params ask for action on the edits.
func depsEditWorkspace(t *testing.T, files map[string]string, action string, edits []depsEditEntry, dryRun bool) (*pctx.Context, string) {
	t.Helper()
	ctx, dir := makeTestCtx(t)
	for name, content := range files {
		writeProbeFile(t, filepath.Join(dir, name), content)
	}
	ctx.Params["action"] = mustJSON(t, action)
	ctx.Params["edits"] = mustJSON(t, edits)
	if dryRun {
		ctx.Params["dry-run"] = []byte("true")
	}
	return ctx, dir
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// stubRegistry answers every dist-tag lookup from versions, keyed by
// name@tag, and records the lookups.
func stubRegistry(t *testing.T, versions map[string]string) *[]string {
	t.Helper()
	orig, origPackument := lookupDepsEditVersion, lookupDepsEditPackument
	t.Cleanup(func() { lookupDepsEditVersion, lookupDepsEditPackument = orig, origPackument })
	// A key name@=version publishes version without a dist-tag naming it.
	lookupDepsEditPackument = func(_ *pctx.Context, name string) (npmPackument, error) {
		packument := npmPackument{DistTags: map[string]string{}, Versions: map[string]bool{}}
		for key, version := range versions {
			pkg, tag := splitPackageSpec(key)
			if pkg != name {
				continue
			}
			if !strings.HasPrefix(tag, "=") {
				packument.DistTags[tag] = version
			}
			packument.Versions[version] = true
		}
		return packument, nil
	}
	var asked []string
	lookupDepsEditVersion = func(_ *pctx.Context, name, tag string) (string, error) {
		asked = append(asked, name+"@"+tag)
		if v, ok := versions[name+"@"+tag]; ok {
			return v, nil
		}
		return "", errors.New("no dist-tag with that name")
	}
	return &asked
}

func stubBun(t *testing.T) {
	t.Helper()
	orig := resolveBunBin
	t.Cleanup(func() { resolveBunBin = orig })
	resolveBunBin = func() (string, error) { return "/usr/bin/bun", nil }
}

func runDepsEditOK(t *testing.T, ctx *pctx.Context) {
	t.Helper()
	if status, _, err := runDepsEdit(ctx, jsonl.New(), nil); err != nil || status != "OK" {
		t.Fatalf("runDepsEdit = %q, %v; want OK", status, err)
	}
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()
	if got := readFile(t, path); got != want {
		t.Fatalf("%s =\n%s\nwant\n%s", filepath.Base(path), got, want)
	}
}

const bunRoot = "{\n  \"name\": \"shop\",\n  \"private\": true,\n  \"workspaces\": [\n    \"apps/*\"\n  ],\n  \"catalog\": {\n    \"react\": \"^19.0.0\"\n  }\n}\n"

// A Bun add puts the package in the root catalog with ^ the version the
// latest dist-tag names, references it with catalog: from the project, and
// installs with bun.
func TestABunAddWritesTheCatalogAndReferencesIt(t *testing.T) {
	spectest.Proves(t, depsEditFeature, depsEditRequirement, "a-bun-add-writes-the-catalog-and-references-it")
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":          bunRoot,
		"bun.lock":              "{}",
		"apps/api/package.json": "{\n  \"name\": \"api\",\n  \"version\": \"0.0.0\",\n  \"dependencies\": {\n    \"react\": \"catalog:\"\n  }\n}\n",
	}, depsEditAdd, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"@putnami/database", "react"}}}, false)
	asked := stubRegistry(t, map[string]string{"@putnami/database@latest": "1.4.2"})
	stubBun(t)
	calls := recordCalls(t)

	runDepsEditOK(t, ctx)

	assertFile(t, filepath.Join(dir, "package.json"), "{\n  \"name\": \"shop\",\n  \"private\": true,\n  \"workspaces\": [\n    \"apps/*\"\n  ],\n  \"catalog\": {\n    \"@putnami/database\": \"^1.4.2\",\n    \"react\": \"^19.0.0\"\n  }\n}\n")
	assertFile(t, filepath.Join(dir, "apps/api/package.json"), "{\n  \"name\": \"api\",\n  \"version\": \"0.0.0\",\n  \"dependencies\": {\n    \"@putnami/database\": \"catalog:\",\n    \"react\": \"catalog:\"\n  }\n}\n")
	if !slices.Equal(*asked, []string{"@putnami/database@latest"}) {
		t.Fatalf("registry lookups = %v; react is in the catalog and needs none", *asked)
	}
	if len(*calls) != 1 || (*calls)[0].bin != "/usr/bin/bun" || !slices.Equal((*calls)[0].args, workspaceInstallArgs(false, false)) {
		t.Fatalf("the add ran %v, want one bun install", *calls)
	}

	// A spec that names a version changes the entry the catalog holds.
	ctx.Params["edits"] = mustJSON(t, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"@putnami/database@1.5.0"}}})
	runDepsEditOK(t, ctx)
	if got := readFile(t, filepath.Join(dir, "package.json")); !strings.Contains(got, `"@putnami/database": "1.5.0"`) {
		t.Fatalf("the catalog kept the old version:\n%s", got)
	}
}

// A pnpm add writes the entry to the pnpm-workspace.yaml catalog, keeping its
// other lines, and installs with pnpm.
func TestAPNPMAddWritesThePNPMWorkspaceCatalog(t *testing.T) {
	spectest.Proves(t, depsEditFeature, depsEditRequirement, "a-pnpm-add-writes-the-pnpm-workspace-catalog")
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":          `{"name":"shop","private":true,"packageManager":"pnpm@10.26.1"}`,
		"pnpm-workspace.yaml":   "packages:\n  - apps/*\n\n# shared versions\ncatalog:\n  react: ^19.0.0\n",
		"pnpm-lock.yaml":        "lockfileVersion: '9.0'\n",
		"apps/api/package.json": `{"name":"api"}`,
	}, depsEditAdd, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"zod@^3.23.0"}}}, false)
	asked := stubRegistry(t, nil)
	mockLookPath(t, map[string]string{"pnpm": "/usr/bin/pnpm"})
	calls := recordCalls(t)

	runDepsEditOK(t, ctx)

	assertFile(t, filepath.Join(dir, "pnpm-workspace.yaml"), "packages:\n  - apps/*\n\n# shared versions\ncatalog:\n  react: ^19.0.0\n  zod: ^3.23.0\n")
	assertFile(t, filepath.Join(dir, "apps/api/package.json"), "{\n  \"name\": \"api\",\n  \"dependencies\": {\n    \"zod\": \"catalog:\"\n  }\n}\n")
	if len(*asked) != 0 {
		t.Fatalf("a range needs no registry lookup, got %v", *asked)
	}
	if len(*calls) != 1 || (*calls)[0].bin != "/usr/bin/pnpm" || !slices.Equal((*calls)[0].args, []string{"install"}) {
		t.Fatalf("the add ran %v, want one pnpm install", *calls)
	}
}

// npm reads no catalog: the version goes in the project's own manifest.
func TestAnNPMAddWritesTheVersionInTheProject(t *testing.T) {
	spectest.Proves(t, depsEditFeature, depsEditRequirement, "an-npm-add-writes-the-version-in-the-project")
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":          `{"name":"shop","private":true,"workspaces":["apps/*"]}`,
		"package-lock.json":     "{}",
		"apps/api/package.json": `{"name":"api","devDependencies":{"typescript":"^5.9.0"}}`,
	}, depsEditAdd, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"zod", "typescript@next"}}}, false)
	stubRegistry(t, map[string]string{"zod@latest": "3.24.1", "typescript@next": "6.0.0-dev.1"})
	mockLookPath(t, map[string]string{"npm": "/usr/bin/npm"})
	calls := recordCalls(t)

	runDepsEditOK(t, ctx)

	assertFile(t, filepath.Join(dir, "apps/api/package.json"), "{\n  \"name\": \"api\",\n  \"devDependencies\": {\n    \"typescript\": \"^6.0.0-dev.1\"\n  },\n  \"dependencies\": {\n    \"zod\": \"^3.24.1\"\n  }\n}\n")
	assertFile(t, filepath.Join(dir, "package.json"), `{"name":"shop","private":true,"workspaces":["apps/*"]}`)
	if len(*calls) != 1 || (*calls)[0].bin != "/usr/bin/npm" {
		t.Fatalf("the add ran %v, want one npm install", *calls)
	}
}

// A dev add (deps add --dev) writes a new package in devDependencies, and
// moves there a package dependencies already lists, keeping its version.
func TestADevAddWritesDevDependencies(t *testing.T) {
	spectest.Proves(t, depsEditFeature, depsEditRequirement, "a-dev-add-writes-dev-dependencies")
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":          `{"name":"shop","private":true,"workspaces":["apps/*"]}`,
		"package-lock.json":     "{}",
		"apps/api/package.json": `{"name":"api","dependencies":{"vitest":"^3.0.0","zod":"^3.24.1"}}`,
	}, depsEditAdd, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"@types/node", "vitest"}}}, false)
	ctx.Params[depsEditDevParam] = []byte("true")
	asked := stubRegistry(t, map[string]string{"@types/node@latest": "24.1.0"})
	mockLookPath(t, map[string]string{"npm": "/usr/bin/npm"})
	calls := recordCalls(t)

	runDepsEditOK(t, ctx)

	assertFile(t, filepath.Join(dir, "apps/api/package.json"), "{\n  \"name\": \"api\",\n  \"dependencies\": {\n    \"zod\": \"^3.24.1\"\n  },\n  \"devDependencies\": {\n    \"@types/node\": \"^24.1.0\",\n    \"vitest\": \"^3.0.0\"\n  }\n}\n")
	if !slices.Equal(*asked, []string{"@types/node@latest"}) {
		t.Errorf("the add looked up %v, want only @types/node: vitest keeps its version", *asked)
	}
	if len(*calls) != 1 || (*calls)[0].bin != "/usr/bin/npm" {
		t.Fatalf("the add ran %v, want one npm install", *calls)
	}
}

// A package another workspace member publishes is written as workspace:*,
// with no registry lookup and no catalog entry.
func TestAnAddOfAMemberPackageWritesWorkspace(t *testing.T) {
	spectest.Proves(t, depsEditFeature, depsEditRequirement, "an-add-of-a-member-package-writes-workspace")
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":           bunRoot,
		"bun.lock":               "{}",
		"apps/api/package.json":  `{"name":"api"}`,
		"apps/core/package.json": `{"name":"@shop/core"}`,
	}, depsEditAdd, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"@shop/core"}}}, false)
	asked := stubRegistry(t, nil)
	stubBun(t)
	recordCalls(t)

	runDepsEditOK(t, ctx)

	assertFile(t, filepath.Join(dir, "apps/api/package.json"), "{\n  \"name\": \"api\",\n  \"dependencies\": {\n    \"@shop/core\": \"workspace:*\"\n  }\n}\n")
	assertFile(t, filepath.Join(dir, "package.json"), bunRoot)
	if len(*asked) != 0 {
		t.Fatalf("a workspace package needs no registry lookup, got %v", *asked)
	}

	// A project does not depend on its own package.
	ctx.Params["edits"] = mustJSON(t, []depsEditEntry{{Project: "core", Path: "apps/core", Modules: []string{"@shop/core"}}})
	if status, _, _ := runDepsEdit(ctx, jsonl.New(), nil); status != "FAILED" {
		t.Fatalf("an add of the project's own package = %q, want FAILED", status)
	}
}

// A workspace project that the package manager does not list yet, such as the
// one `projects create` just added, is still a member: an add of its package
// writes workspace:*, never asks the registry for a package of the same name,
// and lists the project where the package manager reads the members before
// it installs.
func TestAnAddOfAProjectThePackageManagerDoesNotListWritesWorkspaceAndListsIt(t *testing.T) {
	spectest.Proves(t, depsEditFeature, depsEditRequirement, "an-add-of-a-project-the-package-manager-does-not-list-writes-workspace-and-lists-it")
	projects := []pctx.ProjectRef{{Name: "conduit", Path: "apps/conduit"}, {Name: "domain", Path: "libs/domain"}}
	edits := []depsEditEntry{{Project: "conduit", Path: "apps/conduit", Modules: []string{"domain"}}}

	t.Run("bun", func(t *testing.T) {
		ctx, dir := depsEditWorkspace(t, map[string]string{
			"package.json":              "{\n  \"name\": \"conduit-ws\",\n  \"workspaces\": [\n    \"apps/conduit\"\n  ]\n}\n",
			"bun.lock":                  "{}",
			"apps/conduit/package.json": `{"name":"conduit"}`,
			"libs/domain/package.json":  `{"name":"domain","version":"0.0.1"}`,
		}, depsEditAdd, edits, false)
		ctx.WorkspaceProjects = projects
		asked := stubRegistry(t, map[string]string{"domain@latest": "0.0.1"})
		stubBun(t)
		calls := recordCalls(t)

		runDepsEditOK(t, ctx)

		assertFile(t, filepath.Join(dir, "apps/conduit/package.json"), "{\n  \"name\": \"conduit\",\n  \"dependencies\": {\n    \"domain\": \"workspace:*\"\n  }\n}\n")
		if got := readFile(t, filepath.Join(dir, "package.json")); !strings.Contains(got, `"libs/domain"`) || strings.Contains(got, "catalog") {
			t.Fatalf("the root package.json does not list libs/domain, or holds a catalog entry:\n%s", got)
		}
		if len(*asked) != 0 {
			t.Fatalf("the package of a workspace project needs no registry lookup, got %v", *asked)
		}
		if len(*calls) != 1 {
			t.Fatalf("the add ran %v, want one bun install", *calls)
		}
	})

	t.Run("pnpm", func(t *testing.T) {
		ctx, dir := depsEditWorkspace(t, map[string]string{
			"package.json":              `{"name":"conduit-ws","private":true,"packageManager":"pnpm@10.26.1"}`,
			"pnpm-workspace.yaml":       "packages:\n  - apps/conduit\n",
			"pnpm-lock.yaml":            "lockfileVersion: '9.0'\n",
			"apps/conduit/package.json": `{"name":"conduit"}`,
			"libs/domain/package.json":  `{"name":"domain","version":"0.0.1"}`,
		}, depsEditAdd, edits, false)
		ctx.WorkspaceProjects = projects
		asked := stubRegistry(t, nil)
		mockLookPath(t, map[string]string{"pnpm": "/usr/bin/pnpm"})
		recordCalls(t)

		runDepsEditOK(t, ctx)

		assertFile(t, filepath.Join(dir, "pnpm-workspace.yaml"), "packages:\n  - apps/conduit\n  - libs/domain\n")
		assertFile(t, filepath.Join(dir, "apps/conduit/package.json"), "{\n  \"name\": \"conduit\",\n  \"dependencies\": {\n    \"domain\": \"workspace:*\"\n  }\n}\n")
		if len(*asked) != 0 {
			t.Fatalf("the package of a workspace project needs no registry lookup, got %v", *asked)
		}
	})

	t.Run("a nested project a ** entry lists is listed", func(t *testing.T) {
		ctx, dir := depsEditWorkspace(t, map[string]string{
			"package.json":                   `{"name":"conduit-ws","private":true,"packageManager":"pnpm@10.26.1"}`,
			"pnpm-workspace.yaml":            "packages:\n  - apps/*\n  - libs/**\n",
			"pnpm-lock.yaml":                 "lockfileVersion: '9.0'\n",
			"apps/conduit/package.json":      `{"name":"conduit"}`,
			"libs/group/domain/package.json": `{"name":"domain","version":"0.0.1"}`,
		}, depsEditAdd, edits, false)
		ctx.WorkspaceProjects = []pctx.ProjectRef{{Name: "conduit", Path: "apps/conduit"}, {Name: "domain", Path: "libs/group/domain"}}
		asked := stubRegistry(t, nil)
		mockLookPath(t, map[string]string{"pnpm": "/usr/bin/pnpm"})
		recordCalls(t)

		runDepsEditOK(t, ctx)

		assertFile(t, filepath.Join(dir, "pnpm-workspace.yaml"), "packages:\n  - apps/*\n  - libs/**\n")
		assertFile(t, filepath.Join(dir, "apps/conduit/package.json"), "{\n  \"name\": \"conduit\",\n  \"dependencies\": {\n    \"domain\": \"workspace:*\"\n  }\n}\n")
		if len(*asked) != 0 {
			t.Fatalf("the package of a workspace project needs no registry lookup, got %v", *asked)
		}
	})

	t.Run("a project name that is not its package name is refused", func(t *testing.T) {
		root := "{\n  \"name\": \"conduit-ws\",\n  \"workspaces\": [\n    \"apps/conduit\"\n  ]\n}\n"
		ctx, dir := depsEditWorkspace(t, map[string]string{
			"package.json":              root,
			"bun.lock":                  "{}",
			"apps/conduit/package.json": `{"name":"conduit"}`,
			"libs/domain/package.json":  `{"name":"@acme/domain","version":"0.0.1"}`,
		}, depsEditAdd, edits, false)
		ctx.WorkspaceProjects = projects
		asked := stubRegistry(t, map[string]string{"domain@latest": "0.0.1"})
		stubBun(t)
		calls := recordCalls(t)

		if status, _, _ := runDepsEdit(ctx, jsonl.New(), nil); status != "FAILED" {
			t.Fatalf("an add of a project name whose package is @acme/domain = %q, want FAILED", status)
		}
		if len(*asked) != 0 || len(*calls) != 0 {
			t.Fatalf("the refused add asked the registry %v and ran %v, want neither", *asked, *calls)
		}
		assertFile(t, filepath.Join(dir, "package.json"), root)
		assertFile(t, filepath.Join(dir, "apps/conduit/package.json"), `{"name":"conduit"}`)
	})

	t.Run("an npm workspace ignores a stale pnpm list", func(t *testing.T) {
		ctx, dir := depsEditWorkspace(t, map[string]string{
			"package.json":              `{"name":"conduit-ws","packageManager":"npm@10.9.0"}`,
			"package-lock.json":         "{}",
			"pnpm-workspace.yaml":       "packages:\n  - apps/*\n  - libs/*\n",
			"apps/conduit/package.json": `{"name":"conduit"}`,
			"libs/domain/package.json":  `{"name":"domain","version":"0.0.1"}`,
		}, depsEditAdd, edits, false)
		ctx.WorkspaceProjects = projects
		asked := stubRegistry(t, nil)
		mockLookPath(t, map[string]string{"npm": "/usr/bin/npm"})
		recordCalls(t)

		runDepsEditOK(t, ctx)

		if got := readFile(t, filepath.Join(dir, "package.json")); !strings.Contains(got, `"libs/domain"`) {
			t.Fatalf("the root package.json does not list libs/domain for npm:\n%s", got)
		}
		if len(*asked) != 0 {
			t.Fatalf("the package of a workspace project needs no registry lookup, got %v", *asked)
		}
	})

	t.Run("a pnpm file without packages gains the projects", func(t *testing.T) {
		ctx, dir := depsEditWorkspace(t, map[string]string{
			"package.json":              `{"name":"conduit-ws","private":true,"packageManager":"pnpm@10.26.1"}`,
			"pnpm-workspace.yaml":       "catalog:\n  react: ^19.0.0\n",
			"pnpm-lock.yaml":            "lockfileVersion: '9.0'\n",
			"apps/conduit/package.json": `{"name":"conduit"}`,
			"libs/domain/package.json":  `{"name":"domain","version":"0.0.1"}`,
		}, depsEditAdd, edits, false)
		ctx.WorkspaceProjects = projects
		stubRegistry(t, nil)
		mockLookPath(t, map[string]string{"pnpm": "/usr/bin/pnpm"})
		recordCalls(t)

		runDepsEditOK(t, ctx)

		assertFile(t, filepath.Join(dir, "pnpm-workspace.yaml"), "packages:\n  - apps/conduit\n  - libs/domain\ncatalog:\n  react: ^19.0.0\n")
		assertFile(t, filepath.Join(dir, "apps/conduit/package.json"), "{\n  \"name\": \"conduit\",\n  \"dependencies\": {\n    \"domain\": \"workspace:*\"\n  }\n}\n")
	})

	t.Run("a member list the sync does not write fails the add", func(t *testing.T) {
		// An adopted npm repository whose root manifest lists no workspaces:
		// the sync writes nothing, and an install would resolve ^0.0.1 on a
		// registry.
		root := `{"name":"conduit-ws","private":true}`
		ctx, dir := depsEditWorkspace(t, map[string]string{
			"package.json":              root,
			"package-lock.json":         "{}",
			"putnami.workspace.json":    `{"options":{"@putnami/typescript":{"mode":"import"}}}`,
			"apps/conduit/package.json": `{"name":"conduit"}`,
			"libs/domain/package.json":  `{"name":"domain","version":"0.0.1"}`,
		}, depsEditAdd, edits, false)
		ctx.WorkspaceProjects = projects
		stubRegistry(t, nil)
		mockLookPath(t, map[string]string{"npm": "/usr/bin/npm"})
		calls := recordCalls(t)

		if status, _, _ := runDepsEdit(ctx, jsonl.New(), nil); status != "FAILED" {
			t.Fatalf("an add whose member stays unlisted = %q, want FAILED", status)
		}
		if len(*calls) != 0 {
			t.Fatalf("the add ran %v, want no install", *calls)
		}
		assertFile(t, filepath.Join(dir, "apps/conduit/package.json"), `{"name":"conduit"}`)
	})

	t.Run("a failed install unlists it again", func(t *testing.T) {
		root := "{\n  \"name\": \"conduit-ws\",\n  \"workspaces\": [\n    \"apps/conduit\"\n  ]\n}\n"
		ctx, dir := depsEditWorkspace(t, map[string]string{
			"package.json":              root,
			"bun.lock":                  "{}",
			"apps/conduit/package.json": `{"name":"conduit"}`,
			"libs/domain/package.json":  `{"name":"domain","version":"0.0.1"}`,
		}, depsEditAdd, edits, false)
		ctx.WorkspaceProjects = projects
		stubRegistry(t, nil)
		stubBun(t)
		mockAllExec(t, func(string, []string, ...exec.Option) (*exec.Result, error) {
			return &exec.Result{Success: false, ExitCode: 1, Stderr: "error: install failed"}, nil
		})

		if status, _, _ := runDepsEdit(ctx, jsonl.New(), nil); status != "FAILED" {
			t.Fatalf("an add whose install fails = %q, want FAILED", status)
		}
		assertFile(t, filepath.Join(dir, "package.json"), root)
		assertFile(t, filepath.Join(dir, "apps/conduit/package.json"), `{"name":"conduit"}`)
	})
}

// A remove drops the package from the project and the catalog entry no other
// member references; an entry another member still references stays. A
// package the project does not list fails the remove.
func TestARemoveDropsAnEntryNoMemberReferences(t *testing.T) {
	spectest.Proves(t, depsEditFeature, depsEditRequirement, "a-remove-drops-an-entry-no-member-references")
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":          "{\n  \"name\": \"shop\",\n  \"workspaces\": [\n    \"apps/*\"\n  ],\n  \"catalog\": {\n    \"react\": \"^19.0.0\",\n    \"zod\": \"^3.0.0\"\n  }\n}\n",
		"bun.lock":              "{}",
		"apps/api/package.json": "{\n  \"name\": \"api\",\n  \"dependencies\": {\n    \"react\": \"catalog:\",\n    \"zod\": \"catalog:\"\n  }\n}\n",
		"apps/web/package.json": "{\n  \"name\": \"web\",\n  \"dependencies\": {\n    \"react\": \"catalog:\"\n  }\n}\n",
	}, depsEditRemove, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"zod", "react"}}}, false)
	stubBun(t)
	recordCalls(t)

	runDepsEditOK(t, ctx)

	assertFile(t, filepath.Join(dir, "package.json"), "{\n  \"name\": \"shop\",\n  \"workspaces\": [\n    \"apps/*\"\n  ],\n  \"catalog\": {\n    \"react\": \"^19.0.0\"\n  }\n}\n")
	assertFile(t, filepath.Join(dir, "apps/api/package.json"), "{\n  \"name\": \"api\"\n}\n")

	before := readFile(t, filepath.Join(dir, "apps/web/package.json"))
	ctx.Params["edits"] = mustJSON(t, []depsEditEntry{{Project: "web", Path: "apps/web", Modules: []string{"zod"}}})
	if status, _, _ := runDepsEdit(ctx, jsonl.New(), nil); status != "FAILED" {
		t.Fatalf("a remove of an absent package = %q, want FAILED", status)
	}
	assertFile(t, filepath.Join(dir, "apps/web/package.json"), before)
}

// A prune names the target project by its directory; the job drops the
// package that project publishes.
func TestAPruneDropsTheTargetPackage(t *testing.T) {
	spectest.Proves(t, depsEditFeature, depsEditRequirement, "a-prune-drops-the-target-package")
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":           bunRoot,
		"bun.lock":               "{}",
		"apps/api/package.json":  `{"name":"api","dependencies":{"@shop/core":"workspace:*","react":"catalog:"}}`,
		"apps/core/package.json": `{"name":"@shop/core"}`,
	}, depsEditPrune, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"apps/core"}}}, false)
	stubBun(t)
	recordCalls(t)

	runDepsEditOK(t, ctx)

	assertFile(t, filepath.Join(dir, "apps/api/package.json"), "{\n  \"name\": \"api\",\n  \"dependencies\": {\n    \"react\": \"catalog:\"\n  }\n}\n")
}

// A failed install restores the project manifest, the root manifest and the
// lockfile it changed.
func TestAFailedInstallRestoresTheEditedFiles(t *testing.T) {
	spectest.Proves(t, depsEditFeature, depsEditRequirement, "a-failed-install-restores-the-edited-files")
	files := map[string]string{
		"package.json":          bunRoot,
		"bun.lock":              "{\"lockfileVersion\": 1}",
		"apps/api/package.json": `{"name":"api"}`,
	}
	ctx, dir := depsEditWorkspace(t, files, depsEditAdd, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"zod@^3.0.0"}}}, false)
	stubBun(t)
	mockAllExec(t, func(_ string, _ []string, _ ...exec.Option) (*exec.Result, error) {
		_ = os.WriteFile(filepath.Join(dir, "bun.lock"), []byte("{\"broken\": true}"), 0o644)
		return &exec.Result{Success: false, ExitCode: 1, Stderr: "error: zod@^3.0.0 failed to resolve"}, nil
	})

	if status, _, _ := runDepsEdit(ctx, jsonl.New(), nil); status != "FAILED" {
		t.Fatalf("runDepsEdit = %q, want FAILED", status)
	}
	for name, content := range files {
		assertFile(t, filepath.Join(dir, name), content)
	}
}

// The first deps add after `putnami init --extension typescript` and
// `projects create` finds no root package.json and no lockfile: the edit
// creates the manifest `deps install` would, lists the workspace projects in
// it and installs with bun. A failed install removes the manifest again, and a
// dry run writes none.
func TestAnEditCreatesAMissingRootManifestAndListsTheMembers(t *testing.T) {
	spectest.Proves(t, depsEditFeature, depsEditRequirement, "an-edit-creates-a-missing-root-manifest-and-lists-the-members")
	initialized := func(t *testing.T, dryRun bool) (*pctx.Context, string) {
		t.Helper()
		ctx, dir := depsEditWorkspace(t, map[string]string{
			"putnami.workspace.json": `{"name":"shop"}`,
			"lib1/package.json":      `{"name":"lib1","version":"0.0.1"}`,
		}, depsEditAdd, []depsEditEntry{{Project: "lib1", Path: "lib1", Modules: []string{"zod"}}}, dryRun)
		ctx.Workspace.Name = "shop"
		ctx.WorkspaceProjects = []pctx.ProjectRef{{Name: "lib1", Path: "lib1"}}
		stubRegistry(t, map[string]string{"zod@latest": "3.25.0"})
		stubBun(t)
		return ctx, dir
	}

	t.Run("the add creates the manifest and installs", func(t *testing.T) {
		ctx, dir := initialized(t, false)
		calls := recordCalls(t)

		runDepsEditOK(t, ctx)

		root := readFile(t, filepath.Join(dir, "package.json"))
		for _, want := range []string{`"name": "shop"`, `"private": true`, `"lib1"`, `"zod": "^3.25.0"`} {
			if !strings.Contains(root, want) {
				t.Fatalf("the created root package.json lacks %s:\n%s", want, root)
			}
		}
		if got := readFile(t, filepath.Join(dir, "lib1/package.json")); !strings.Contains(got, `"zod": "catalog:"`) {
			t.Fatalf("lib1 does not reference zod from the catalog:\n%s", got)
		}
		if len(*calls) != 1 || !slices.Equal((*calls)[0].args, workspaceInstallArgs(false, false)) {
			t.Fatalf("the add ran %v, want one bun install", *calls)
		}
	})

	t.Run("a failed install removes the created manifest", func(t *testing.T) {
		ctx, dir := initialized(t, false)
		mockAllExec(t, func(_ string, _ []string, _ ...exec.Option) (*exec.Result, error) {
			return &exec.Result{Success: false, ExitCode: 1, Stderr: "error: zod failed to resolve"}, nil
		})

		if status, _, _ := runDepsEdit(ctx, jsonl.New(), nil); status != "FAILED" {
			t.Fatalf("runDepsEdit = %q, want FAILED", status)
		}
		if _, err := os.Stat(filepath.Join(dir, "package.json")); !os.IsNotExist(err) {
			t.Fatalf("the failed add left a root package.json: %v", err)
		}
		assertFile(t, filepath.Join(dir, "lib1/package.json"), `{"name":"lib1","version":"0.0.1"}`)
	})

	t.Run("a dry run writes no manifest", func(t *testing.T) {
		ctx, dir := initialized(t, true)
		calls := recordCalls(t)

		runDepsEditOK(t, ctx)

		if _, err := os.Stat(filepath.Join(dir, "package.json")); !os.IsNotExist(err) {
			t.Fatalf("the dry run wrote a root package.json: %v", err)
		}
		if len(*calls) != 0 {
			t.Fatalf("a dry run ran %v", *calls)
		}
	})

	t.Run("an edited project the created manifest cannot list fails the add", func(t *testing.T) {
		ctx, dir := initialized(t, false)
		ctx.WorkspaceProjects = nil
		recordCalls(t)

		if status, _, _ := runDepsEdit(ctx, jsonl.New(), nil); status != "FAILED" {
			t.Fatalf("runDepsEdit = %q, want FAILED", status)
		}
		if _, err := os.Stat(filepath.Join(dir, "package.json")); !os.IsNotExist(err) {
			t.Fatalf("the failed add left a root package.json: %v", err)
		}
	})

	t.Run("a project at the root still needs its own package.json", func(t *testing.T) {
		ctx, dir := initialized(t, false)
		ctx.Params["edits"] = mustJSON(t, []depsEditEntry{{Project: "shop", Path: ".", Modules: []string{"zod"}}})
		calls := recordCalls(t)

		if status, _, _ := runDepsEdit(ctx, jsonl.New(), nil); status != "FAILED" {
			t.Fatalf("runDepsEdit = %q, want FAILED", status)
		}
		if _, err := os.Stat(filepath.Join(dir, "package.json")); !os.IsNotExist(err) {
			t.Fatalf("the refused add wrote a root package.json: %v", err)
		}
		if len(*calls) != 0 {
			t.Fatalf("the refused add ran %v", *calls)
		}
	})
}

// A dry run reports the edit and writes no file, runs no install.
func TestADryRunWritesNoFile(t *testing.T) {
	spectest.Proves(t, depsEditFeature, depsEditRequirement, "a-dry-run-writes-no-file")
	files := map[string]string{
		"package.json":          bunRoot,
		"bun.lock":              "{}",
		"apps/api/package.json": `{"name":"api","dependencies":{"react":"catalog:"}}`,
	}
	ctx, dir := depsEditWorkspace(t, files, depsEditAdd, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"zod@^3.0.0"}}}, true)
	stubBun(t)
	calls := recordCalls(t)
	var lines []string
	emit := jsonl.New()
	emit.Observe(func(message string) { lines = append(lines, message) })

	if status, _, err := runDepsEdit(ctx, emit, nil); err != nil || status != "OK" {
		t.Fatalf("runDepsEdit = %q, %v; want OK", status, err)
	}
	for name, content := range files {
		assertFile(t, filepath.Join(dir, name), content)
	}
	if len(*calls) != 0 {
		t.Fatalf("a dry run ran %v", *calls)
	}
	if !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, "zod") && strings.Contains(l, "^3.0.0") }) {
		t.Fatalf("the dry run did not report the planned entry: %v", lines)
	}
}

// The job refuses what it cannot do before it writes anything: a version
// none, a hosted run, a directory without package.json and a bad name.
func TestDepsEditRefusals(t *testing.T) {
	files := map[string]string{"package.json": bunRoot, "bun.lock": "{}", "apps/api/package.json": `{"name":"api"}`}
	cases := map[string]struct {
		action string
		edit   depsEditEntry
		env    string
	}{
		"none":         {depsEditAdd, depsEditEntry{Project: "api", Path: "apps/api", Modules: []string{"zod@none"}}, ""},
		"hosted":       {depsEditAdd, depsEditEntry{Project: "api", Path: "apps/api", Modules: []string{"zod"}}, "1"},
		"no manifest":  {depsEditAdd, depsEditEntry{Project: "go", Path: "apps/go", Modules: []string{"zod"}}, ""},
		"bad name":     {depsEditAdd, depsEditEntry{Project: "api", Path: "apps/api", Modules: []string{"Not A Name"}}, ""},
		"outside root": {depsEditRemove, depsEditEntry{Project: "api", Path: "../x", Modules: []string{"zod"}}, ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, dir := depsEditWorkspace(t, files, c.action, []depsEditEntry{c.edit}, false)
			t.Setenv("PUTNAMI_OFFLINE_DEPENDENCIES", c.env)
			stubRegistry(t, map[string]string{"zod@latest": "3.0.0"})
			stubBun(t)
			calls := recordCalls(t)
			if status, _, _ := runDepsEdit(ctx, jsonl.New(), nil); status != "FAILED" {
				t.Fatalf("runDepsEdit = %q, want FAILED", status)
			}
			for name, content := range files {
				assertFile(t, filepath.Join(dir, name), content)
			}
			if len(*calls) != 0 {
				t.Fatalf("a refused edit ran %v", *calls)
			}
		})
	}
}

func TestSplitPackageSpec(t *testing.T) {
	for spec, want := range map[string][2]string{
		"zod":                 {"zod", ""},
		"zod@^3":              {"zod", "^3"},
		"@putnami/database":   {"@putnami/database", ""},
		"@putnami/database@1": {"@putnami/database", "1"},
		"@scope/pkg@next":     {"@scope/pkg", "next"},
	} {
		if name, version := splitPackageSpec(spec); name != want[0] || version != want[1] {
			t.Errorf("splitPackageSpec(%q) = %q, %q; want %q, %q", spec, name, version, want[0], want[1])
		}
	}
}

// A pnpm remove drops the catalog entry from pnpm-workspace.yaml, keeping its
// other lines.
func TestAPNPMRemoveDropsThePNPMWorkspaceEntry(t *testing.T) {
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":          `{"name":"shop","private":true,"packageManager":"pnpm@10.26.1"}`,
		"pnpm-workspace.yaml":   "packages:\n  - apps/*\ncatalogs:\n  tools:\n    zod: ^3.0.0 # validation\n    react: ^19.0.0\n",
		"apps/api/package.json": `{"name":"api","dependencies":{"zod":"catalog:tools"},"peerDependencies":{"react":"catalog:tools"}}`,
	}, depsEditRemove, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"zod@^3"}}}, false)
	mockLookPath(t, map[string]string{"pnpm": "/usr/bin/pnpm"})
	recordCalls(t)

	runDepsEditOK(t, ctx)

	assertFile(t, filepath.Join(dir, "pnpm-workspace.yaml"), "packages:\n  - apps/*\ncatalogs:\n  tools:\n    react: ^19.0.0\n")
	assertFile(t, filepath.Join(dir, "apps/api/package.json"), "{\n  \"name\": \"api\",\n  \"peerDependencies\": {\n    \"react\": \"catalog:tools\"\n  }\n}\n")
}

// npm reads no workspace: protocol: a member package gets its own version.
func TestAnNPMAddOfAMemberPackageWritesItsVersion(t *testing.T) {
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":           `{"name":"shop","private":true,"workspaces":["apps/*"]}`,
		"package-lock.json":      "{}",
		"apps/api/package.json":  `{"name":"api"}`,
		"apps/core/package.json": `{"name":"@shop/core","version":"1.2.0"}`,
	}, depsEditAdd, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"@shop/core"}}}, false)
	mockLookPath(t, map[string]string{"npm": "/usr/bin/npm"})
	recordCalls(t)

	runDepsEditOK(t, ctx)

	assertFile(t, filepath.Join(dir, "apps/api/package.json"), "{\n  \"name\": \"api\",\n  \"dependencies\": {\n    \"@shop/core\": \"^1.2.0\"\n  }\n}\n")
}

// An add with no version keeps the version the project already pins, with
// no registry lookup and no install.
func TestAnAddKeepsAVersionTheProjectPins(t *testing.T) {
	files := map[string]string{
		"package.json":          bunRoot,
		"bun.lock":              "{}",
		"apps/api/package.json": `{"name":"api","dependencies":{"zod":"^3.22.0"}}`,
	}
	ctx, dir := depsEditWorkspace(t, files, depsEditAdd, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"zod"}}}, false)
	asked := stubRegistry(t, map[string]string{"zod@latest": "4.0.0"})
	stubBun(t)
	calls := recordCalls(t)

	runDepsEditOK(t, ctx)

	for name, content := range files {
		assertFile(t, filepath.Join(dir, name), content)
	}
	if len(*asked) != 0 || len(*calls) != 0 {
		t.Fatalf("a kept version looked up %v and ran %v", *asked, *calls)
	}
}

// A prune drops the target from the putnami section's dependencies too, and
// fails when the project lists it nowhere.
func TestAPruneDropsThePutnamiSectionEntry(t *testing.T) {
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":           bunRoot,
		"bun.lock":               "{}",
		"apps/api/package.json":  `{"name":"api","putnami":{"type":"service","dependencies":["@shop/core","other"]}}`,
		"apps/core/package.json": `{"name":"@shop/core"}`,
	}, depsEditPrune, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"apps/core"}}}, false)
	stubBun(t)
	recordCalls(t)

	runDepsEditOK(t, ctx)

	var got struct {
		Putnami struct {
			Type         string   `json:"type"`
			Dependencies []string `json:"dependencies"`
		} `json:"putnami"`
	}
	if err := json.Unmarshal([]byte(readFile(t, filepath.Join(dir, "apps/api/package.json"))), &got); err != nil {
		t.Fatal(err)
	}
	if got.Putnami.Type != "service" || !slices.Equal(got.Putnami.Dependencies, []string{"other"}) {
		t.Fatalf("putnami section = %+v, want type service and dependencies [other]", got.Putnami)
	}
	if status, _, _ := runDepsEdit(ctx, jsonl.New(), nil); status != "FAILED" {
		t.Fatalf("a prune of a target the project no longer lists = %q, want FAILED", status)
	}
	ctx.Params["edits"] = mustJSON(t, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"../outside"}}})
	if status, _, _ := runDepsEdit(ctx, jsonl.New(), nil); status != "FAILED" {
		t.Fatalf("a prune of a target outside the workspace = %q, want FAILED", status)
	}
}

// A catalog entry the root's overrides reference stays when the last project
// stops referencing it.
func TestARemoveKeepsAnEntryAnOverrideReferences(t *testing.T) {
	root := "{\n  \"name\": \"shop\",\n  \"workspaces\": [\n    \"apps/*\"\n  ],\n  \"catalog\": {\n    \"zod\": \"^3.0.0\"\n  },\n  \"overrides\": {\n    \"lib\": {\n      \"zod\": \"catalog:\"\n    }\n  }\n}\n"
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":          root,
		"bun.lock":              "{}",
		"apps/api/package.json": `{"name":"api","dependencies":{"zod":"catalog:"}}`,
	}, depsEditRemove, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"zod"}}}, false)
	stubBun(t)
	recordCalls(t)

	runDepsEditOK(t, ctx)

	assertFile(t, filepath.Join(dir, "package.json"), root)
	for key, want := range map[string]string{"a>b@^2": "b", "**/zod": "zod", "lib/zod": "zod", "@s/lib/@t/zod": "@t/zod"} {
		if got := overrideTargets(key); !slices.Contains(got, want) {
			t.Fatalf("overrideTargets(%q) = %v, want %s among them", key, got, want)
		}
	}
}

// A Rush repository is refused before any file is read.
func TestDepsEditRefusesRush(t *testing.T) {
	ctx, _ := depsEditWorkspace(t, map[string]string{
		"rush.json":             "{}",
		"apps/api/package.json": `{"name":"api"}`,
	}, depsEditAdd, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"zod"}}}, false)
	calls := recordCalls(t)
	if status, _, _ := runDepsEdit(ctx, jsonl.New(), nil); status != "FAILED" || len(*calls) != 0 {
		t.Fatalf("runDepsEdit = %q after %v, want FAILED and no process", status, *calls)
	}
}

// A remove that empties the Bun catalog drops its key.
func TestARemoveDropsAnEmptiedCatalog(t *testing.T) {
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":          "{\n  \"name\": \"shop\",\n  \"workspaces\": [\n    \"apps/*\"\n  ],\n  \"catalog\": {\n    \"zod\": \"^3.0.0\"\n  }\n}\n",
		"bun.lock":              "{}",
		"apps/api/package.json": `{"name":"api","dependencies":{"zod":"catalog:"}}`,
	}, depsEditRemove, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"zod"}}}, false)
	stubBun(t)
	recordCalls(t)

	runDepsEditOK(t, ctx)

	assertFile(t, filepath.Join(dir, "package.json"), "{\n  \"name\": \"shop\",\n  \"workspaces\": [\n    \"apps/*\"\n  ]\n}\n")
}

// Yarn 1 reads no workspace: protocol: a member without a version gets *.
func TestAYarnClassicAddOfAMemberWithoutVersionWritesStar(t *testing.T) {
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":           `{"name":"shop","private":true,"workspaces":["apps/*"]}`,
		"yarn.lock":              "",
		"apps/api/package.json":  `{"name":"api"}`,
		"apps/core/package.json": `{"name":"@shop/core"}`,
	}, depsEditAdd, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"@shop/core"}}}, false)
	mockLookPath(t, map[string]string{"yarn": "/usr/bin/yarn"})
	recordCalls(t)

	runDepsEditOK(t, ctx)

	assertFile(t, filepath.Join(dir, "apps/api/package.json"), "{\n  \"name\": \"api\",\n  \"dependencies\": {\n    \"@shop/core\": \"*\"\n  }\n}\n")
}

// A remove that empties a named Bun catalog under the workspaces object drops
// the catalogs key there, and drops the package from the putnami section.
func TestARemoveDropsAnEmptiedNamedCatalogUnderWorkspaces(t *testing.T) {
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":          `{"name":"shop","workspaces":{"packages":["apps/*"],"catalogs":{"tools":{"zod":"^3.0.0"}}}}`,
		"bun.lock":              "{}",
		"apps/api/package.json": `{"name":"api","dependencies":{"zod":"catalog:tools"},"putnami":{"dependencies":["zod"]}}`,
	}, depsEditRemove, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"zod"}}}, false)
	stubBun(t)
	recordCalls(t)

	runDepsEditOK(t, ctx)

	var root struct {
		Workspaces map[string]json.RawMessage `json:"workspaces"`
	}
	if err := json.Unmarshal([]byte(readFile(t, filepath.Join(dir, "package.json"))), &root); err != nil {
		t.Fatal(err)
	}
	if _, ok := root.Workspaces["catalogs"]; ok || root.Workspaces["packages"] == nil {
		t.Fatalf("workspaces = %v, want packages and no catalogs", root.Workspaces)
	}
	if got := readFile(t, filepath.Join(dir, "apps/api/package.json")); strings.Contains(got, "zod") {
		t.Fatalf("api still names zod:\n%s", got)
	}
}

// Unreadable pnpm overrides keep every catalog entry.
func TestUnreadablePNPMOverridesKeepTheCatalog(t *testing.T) {
	yaml := "packages:\n  - apps/*\ncatalog:\n  zod: ^3.0.0\noverrides:\n  zod:\n    nested: catalog:\n"
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":          `{"name":"shop","private":true,"packageManager":"pnpm@10.26.1"}`,
		"pnpm-workspace.yaml":   yaml,
		"apps/api/package.json": `{"name":"api","dependencies":{"zod":"catalog:"}}`,
	}, depsEditRemove, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"zod"}}}, false)
	mockLookPath(t, map[string]string{"pnpm": "/usr/bin/pnpm"})
	recordCalls(t)

	runDepsEditOK(t, ctx)

	assertFile(t, filepath.Join(dir, "pnpm-workspace.yaml"), yaml)
}
