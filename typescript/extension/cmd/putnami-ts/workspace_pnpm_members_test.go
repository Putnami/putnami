package main

import (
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

// chatbotWorkspace is a pnpm repository adopted with `putnami init --from`,
// to which `putnami init --project chatbot --project-path apps/chatbot` added
// a project: a root package with its lockfile and no pnpm-workspace.yaml
// unless file is set, and a new member whose package.json takes @putnami/web
// from the catalog.
func chatbotWorkspace(t *testing.T, file, chatbotManifest string) (*pctx.Context, string) {
	t.Helper()
	files := map[string]string{"pnpm-lock.yaml": "lockfileVersion: '9.0'\n"}
	if file != "" {
		files["pnpm-workspace.yaml"] = file
	}
	ctx, dir := managerWorkspace(t, "{\n  \"name\": \"shop\",\n  \"private\": true\n}\n", files)
	writeAdoptionConfig(t, dir, true)
	writeProbeFile(t, filepath.Join(dir, "apps", "chatbot", "package.json"), chatbotManifest)
	ctx.WorkspaceProjects = []pctx.ProjectRef{
		{ID: "/", Name: "shop", Path: "."},
		{ID: "/apps/chatbot", Name: "chatbot", Path: "apps/chatbot"},
	}
	mockLookPath(t, map[string]string{"pnpm": "/usr/bin/pnpm"})
	return ctx, dir
}

// The install of an adopted pnpm repository lists the new project and seeds
// its catalog: versions in pnpm-workspace.yaml before pnpm install starts,
// keeping every line the file held.
func TestAnAdoptedPNPMInstallListsTheNewProjectAndItsCatalog(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install",
		"an-adopted-pnpm-repository-without-a-list-gains-one")
	for _, tc := range []struct{ name, file, want string }{
		{"no file", "", "packages:\n  - apps/chatbot\ncatalog:\n  '@putnami/web': latest\n"},
		{"no packages", "# build policy\nallowBuilds:\n  esbuild: true\n",
			"packages:\n  - apps/chatbot\n# build policy\nallowBuilds:\n  esbuild: true\ncatalog:\n  '@putnami/web': latest\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, dir := chatbotWorkspace(t, tc.file, `{"name":"chatbot","dependencies":{"@putnami/web":"catalog:"}}`)
			var seen string
			installed := false
			mockAllExec(t, func(_ string, args []string, _ ...exec.Option) (*exec.Result, error) {
				if len(args) > 0 && args[0] == "install" {
					installed = true
					data, _ := os.ReadFile(pnpmWorkspaceFile(dir))
					seen = string(data)
				}
				return &exec.Result{Success: true}, nil
			})
			if status, _, err := runWorkspaceInstall(ctx, jsonl.New(), nil); err != nil || status != "OK" {
				t.Fatalf("runWorkspaceInstall = %q, %v; want OK", status, err)
			}
			if !installed || seen != tc.want {
				t.Fatalf("pnpm-workspace.yaml when pnpm install started =\n%s\nwant\n%s", seen, tc.want)
			}
			// A second install finds the list and the catalog, and changes neither.
			if status, _, err := runWorkspaceInstall(ctx, jsonl.New(), nil); err != nil || status != "OK" {
				t.Fatalf("a second runWorkspaceInstall = %q, %v; want OK", status, err)
			}
			if seen != tc.want {
				t.Fatalf("the second install changed pnpm-workspace.yaml to\n%s", seen)
			}
		})
	}
}

// An install fails before pnpm runs, naming the project and the package, when
// a member's catalog: dependency has no entry or the packages list leaves the
// member out: pnpm would report success and install nothing for it.
func TestAMemberPNPMWouldNotInstallFailsTheInstall(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install",
		"a-member-pnpm-would-not-install-fails-the-install")
	for _, tc := range []struct{ name, file, manifest, want string }{
		{"missing catalog entry", "packages:\n  - apps/*\ncatalog:\n  '@putnami/web': 1.0.0\n",
			`{"name":"chatbot","dependencies":{"@putnami/web":"catalog:","ai":"catalog:"}}`,
			"project chatbot (apps/chatbot) depends on ai through catalog:, and pnpm-workspace.yaml declares no catalog entry"},
		{"missing named catalog", "packages:\n  - apps/*\n",
			`{"name":"chatbot","devDependencies":{"zod":"catalog:schema"}}`,
			"project chatbot (apps/chatbot) depends on zod through catalog:schema, and pnpm-workspace.yaml declares no catalogs.schema entry"},
		{"excluded member", "packages:\n  - apps/*\n  - '!apps/chatbot'\n",
			`{"name":"chatbot"}`,
			"project chatbot (apps/chatbot) is not a package of the pnpm workspace"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _ := chatbotWorkspace(t, tc.file, tc.manifest)
			calls := recordCalls(t)
			status, _, err := runWorkspaceInstall(ctx, jsonl.New(), nil)
			if status != "FAILED" || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("runWorkspaceInstall = %q, %v; want FAILED with %q", status, err, tc.want)
			}
			for _, call := range *calls {
				if len(call.args) > 0 && call.args[0] == "install" {
					t.Fatalf("pnpm install ran: %v", call)
				}
			}
		})
	}
}

// catalog: and catalog:default read the top-level catalog, else
// catalogs.default, as pnpm reads them, and a workspace that references no
// catalog has its catalogs left unread.
func TestTheDefaultCatalogIsReadAsPNPMReadsIt(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install",
		"a-member-pnpm-would-not-install-fails-the-install")
	for _, tc := range []struct{ file, deps string }{
		{"packages:\n  - web\ncatalog:\n  react: ^19.0.0\n", `{"react":"catalog:default"}`},
		{"packages:\n  - web\ncatalogs:\n  default:\n    react: ^19.0.0\n", `{"react":"catalog:"}`},
		{"packages:\n  - web\ncatalog: {\n  react: ^19.0.0 }\n", `{"react":"^19.0.0"}`},
	} {
		root := t.TempDir()
		writeProbeFile(t, filepath.Join(root, "pnpm-workspace.yaml"), tc.file)
		writeProbeFile(t, filepath.Join(root, "web", "package.json"), `{"name":"web","dependencies":`+tc.deps+`}`)
		if err := checkPNPMMembersInstallable(root, []typeScriptMember{{Path: "web", Name: "web"}}); err != nil {
			t.Errorf("%q with %s: %v", tc.file, tc.deps, err)
		}
	}
}

// putnami install leaves pnpm-lock.yaml to pnpm: it runs a plain pnpm install
// and writes the lockfile itself neither before nor after it, so an importer
// pnpm wrote, peer suffix included, reaches pnpm as it was.
func TestAPNPMInstallLeavesTheLockfileToPNPM(t *testing.T) {
	lock := "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      use-intl:\n        specifier: ^4.16.2\n        version: 4.16.2(react@19.1.0)\n"
	ctx, dir := chatbotWorkspace(t, "packages:\n  - apps/*\ncatalog:\n  '@putnami/web': 1.0.0\n", `{"name":"chatbot","dependencies":{"@putnami/web":"catalog:"}}`)
	writeProbeFile(t, filepath.Join(dir, "pnpm-lock.yaml"), lock)
	var installs [][]string
	var seen string
	mockAllExec(t, func(_ string, args []string, _ ...exec.Option) (*exec.Result, error) {
		if len(args) > 0 && args[0] == "install" {
			installs = append(installs, args)
			data, _ := os.ReadFile(filepath.Join(dir, "pnpm-lock.yaml"))
			seen = string(data)
		}
		return &exec.Result{Success: true}, nil
	})
	if status, _, err := runWorkspaceInstall(ctx, jsonl.New(), nil); err != nil || status != "OK" {
		t.Fatalf("runWorkspaceInstall = %q, %v; want OK", status, err)
	}
	if len(installs) != 1 || strings.Join(installs[0], " ") != "install" {
		t.Fatalf("pnpm ran %v, want one plain install", installs)
	}
	if seen != lock {
		t.Fatalf("pnpm-lock.yaml when pnpm install started =\n%s\nwant\n%s", seen, lock)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "pnpm-lock.yaml")); string(data) != lock {
		t.Fatalf("pnpm-lock.yaml after the install =\n%s", data)
	}
}

// umamiWorkspace is a pnpm repository whose packages list is pnpm's "**" with
// exclusions, and whose new member apps/web, two levels down, takes the
// @putnami packages from the default catalog. A package under dist and one
// under node_modules are no members.
func umamiWorkspace(t *testing.T, file string) string {
	t.Helper()
	dir := t.TempDir()
	writeProbeFile(t, filepath.Join(dir, "package.json"), `{"name":"umami","private":true}`)
	writeProbeFile(t, filepath.Join(dir, "pnpm-lock.yaml"), "lockfileVersion: '9.0'\n")
	writeProbeFile(t, filepath.Join(dir, "pnpm-workspace.yaml"), file)
	writeProbeFile(t, filepath.Join(dir, "apps", "web", "package.json"),
		`{"name":"web","dependencies":{"@putnami/web":"catalog:","@putnami/runtime":"catalog:default"}}`)
	writeProbeFile(t, filepath.Join(dir, "packages", "api-client", "package.json"), `{"name":"@umami/api-client"}`)
	writeProbeFile(t, filepath.Join(dir, "packages", "api-client", "dist", "package.json"),
		`{"name":"dist","dependencies":{"@putnami/dist":"catalog:"}}`)
	writeProbeFile(t, filepath.Join(dir, "node_modules", "dep", "package.json"),
		`{"name":"dep","dependencies":{"@putnami/dep":"catalog:"}}`)
	return dir
}

// A "**" packages list reaches members at any depth, less its exclusions and
// node_modules, as pnpm reads it.
func TestWorkspaceMemberDirsExpandsAPNPMDoubleStar(t *testing.T) {
	dir := umamiWorkspace(t, "packages:\n  - '**'\n  - '!dist'\n  - '!**/dist/**'\n")
	got := workspaceMemberDirs(dir)
	want := []string{filepath.Join(dir, "apps", "web"), filepath.Join(dir, "packages", "api-client")}
	if !slices.Equal(got, want) {
		t.Fatalf("workspaceMemberDirs = %v, want %v", got, want)
	}

	nested := umamiWorkspace(t, "packages:\n  - 'packages/**'\n")
	if got, want := workspaceMemberDirs(nested), []string{filepath.Join(nested, "packages", "api-client"), filepath.Join(nested, "packages", "api-client", "dist")}; !slices.Equal(got, want) {
		t.Fatalf("workspaceMemberDirs of packages/** = %v, want %v", got, want)
	}
}

// The install seeds the catalog entries of a member a "**" list reaches, in
// the default catalog where the file keeps it, and on a channel other than
// latest excludes @putnami/* from the minimum release age the file sets.
func TestAPNPMSeedReachesNestedMembersAndTheReleaseAgeGate(t *testing.T) {
	for _, tc := range []struct{ name, file, want string }{
		{"top-level catalog",
			"packages:\n  - '**'\n  - '!**/dist/**'\nminimumReleaseAgeExclude:\n  - cn@0.2.6\n",
			"packages:\n  - '**'\n  - '!**/dist/**'\nminimumReleaseAgeExclude:\n  - cn@0.2.6\n  - '@putnami/*'\ncatalog:\n  '@putnami/web': 1.0.0-canary\n  '@putnami/runtime': 1.0.0-canary\n"},
		{"catalogs.default",
			"packages:\n  - '**'\n  - '!**/dist/**'\nminimumReleaseAge: 1440\ncatalogs:\n  default:\n    react: ^19.0.0\n",
			"packages:\n  - '**'\n  - '!**/dist/**'\nminimumReleaseAge: 1440\ncatalogs:\n  default:\n    react: ^19.0.0\n    '@putnami/web': 1.0.0-canary\n    '@putnami/runtime': 1.0.0-canary\nminimumReleaseAgeExclude:\n  - '@putnami/*'\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := umamiWorkspace(t, tc.file)
			registry := newChannelRegistry(t, map[string]map[string]string{
				"@putnami/web":     {"canary": "1.0.0-canary"},
				"@putnami/runtime": {"canary": "1.0.0-canary"},
			})
			ctx := channelSeedContext(t, dir, "canary", registry.URL)
			if err := ensureWorkspaceCatalog(ctx, jsonl.New(), packageManager{Name: managerPNPM}); err != nil {
				t.Fatalf("ensureWorkspaceCatalog: %v", err)
			}
			if got := readFile(t, pnpmWorkspaceFile(dir)); got != tc.want {
				t.Fatalf("pnpm-workspace.yaml =\n%s\nwant\n%s", got, tc.want)
			}
			if err := checkPNPMMembersInstallable(dir, []typeScriptMember{{Name: "web", Path: "apps/web"}}); err != nil {
				t.Fatalf("the seeded file leaves the member uninstallable: %v", err)
			}
		})
	}
}

// On latest, the seed writes the dist-tag and leaves the release-age gate as
// the file sets it.
func TestAPNPMLatestSeedLeavesTheReleaseAgeGate(t *testing.T) {
	dir := umamiWorkspace(t, "packages:\n  - '**'\n  - '!**/dist/**'\nminimumReleaseAge: 1440\n")
	refuseNPMMetadataRequests(t)
	ctx := channelSeedContext(t, dir, "", "")
	if err := ensureWorkspaceCatalog(ctx, jsonl.New(), packageManager{Name: managerPNPM}); err != nil {
		t.Fatalf("ensureWorkspaceCatalog: %v", err)
	}
	want := "packages:\n  - '**'\n  - '!**/dist/**'\nminimumReleaseAge: 1440\ncatalog:\n  '@putnami/web': latest\n  '@putnami/runtime': latest\n"
	if got := readFile(t, pnpmWorkspaceFile(dir)); got != want {
		t.Fatalf("pnpm-workspace.yaml =\n%s\nwant\n%s", got, want)
	}
}
