package clientgen

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/gittest"
	"go.putnami.dev/tooling/clientgen/extension/internal/workspaceclient"
)

// The TypeScript emitter runs Biome's format and lint writer phases over every
// file it emits, so the resolved Biome configuration, its overrides, its
// `extends` chain and the EditorConfig beside it decide the emitted bytes as
// directly as the provider contract does. client-generate-ts is cacheable, which
// makes each of those files a cache-key entry: without them, changing a
// formatting rule serves bytes formatted by the previous rule as a HIT.
//
// This test is the ratchet. workspaceclient.FormatterInputs performs the same
// resolution the emitter's canonicalizer performs; every file it resolves for
// the real repository must be matched by a declared key glob, and a
// configuration that starts reaching an undeclarable file (a package specifier,
// a path outside the workspace) fails resolution rather than being skipped.
func TestClientgenTsCacheKeyCoversEveryResolvedFormatterInput(t *testing.T) {
	spectest.Proves(t, clientgenFeature, "formatter-inputs-are-cache-keyed", "every-resolved-formatter-input-is-a-declared-cache-key-entry")
	manifest := loadExtensionManifest(t)
	task := manifest.Tasks["client-generate-ts"]
	if !task.Cache.IsEnabled() {
		t.Fatal("client-generate-ts is not cacheable; the formatter inputs below are only load-bearing for a cache key")
	}
	if task.Cache.Key == nil {
		t.Fatal("client-generate-ts declares no cache key, so its key falls back to a whole-project hash that skips dot files")
	}
	projectGlobs := task.Cache.Key.Files
	workspaceGlobs := task.Cache.Key.WorkspaceFiles

	workspaceRoot := repositoryRoot(t)
	for _, projectRel := range biomeConfiguredDirectories(t, workspaceRoot) {
		inputs, err := workspaceclient.FormatterInputs(workspaceRoot, projectRel)
		if err != nil {
			t.Fatalf("resolve formatter inputs for %q: %v", projectRel, err)
		}
		for _, input := range inputs {
			if !workspaceclient.CoveredByKey(input, projectRel, projectGlobs, workspaceGlobs) {
				t.Errorf("formatter input %q (resolved for project %q) is not covered by the client-generate-ts cache key\n"+
					"  files: %v\n  workspaceFiles: %v", input, projectRel, projectGlobs, workspaceGlobs)
			}
		}
	}
}

// The run-time guard of client-generate-ts (workspaceclient.
// RequireKeyedFormatterInputs) accepts a formatter input only when one of its
// own key globs folds it. Each of those globs must be a declared key entry in
// the same scope, or the guard would pass a file the key never reads.
func TestClientgenTsCacheKeyDeclaresEveryGuardedFormatterGlob(t *testing.T) {
	spectest.Proves(t, clientgenFeature, "formatter-inputs-are-cache-keyed", "every-resolved-formatter-input-is-a-declared-cache-key-entry")
	task := loadExtensionManifest(t).Tasks["client-generate-ts"]
	if task.Cache.Key == nil {
		t.Fatal("client-generate-ts declares no cache key")
	}
	projectFiles, workspaceFiles := workspaceclient.FormatterKeyPatterns()
	for _, glob := range projectFiles {
		if !slices.Contains(task.Cache.Key.Files, glob) {
			t.Errorf("the guarded formatter glob %q is not a client-generate-ts cache.key.files entry\n  files: %v", glob, task.Cache.Key.Files)
		}
	}
	for _, glob := range workspaceFiles {
		if !slices.Contains(task.Cache.Key.WorkspaceFiles, glob) {
			t.Errorf("the guarded formatter glob %q is not a client-generate-ts cache.key.workspaceFiles entry\n  workspaceFiles: %v", glob, task.Cache.Key.WorkspaceFiles)
		}
	}
}

// A workspace configuration may extend the Biome configuration an installed
// extension ships, as Putnami/cloud's root biome.json extends
// @putnami/typescript's. That file lives under .putnami/, outside the tracked
// tree, and an extension upgrade rewrites it, so the key folds it: the chain
// below resolves to it, and a declared key glob matches every file it reaches.
func TestClientgenTsCacheKeyFoldsAnInstalledExtensionBiomeConfiguration(t *testing.T) {
	spectest.Proves(t, clientgenFeature, "formatter-inputs-are-cache-keyed", "an-installed-extension-configuration-keys-the-typescript-target")
	task := loadExtensionManifest(t).Tasks["client-generate-ts"]
	if task.Cache.Key == nil {
		t.Fatal("client-generate-ts declares no cache key")
	}
	const installed = ".putnami/bin/extensions/putnami-typescript/config/biome.json"
	root := t.TempDir()
	writeWorkspaceFile(t, root, installed, `{"formatter":{"lineWidth":120}}`)
	writeWorkspaceFile(t, root, "biome.json", `{"extends":["./`+installed+`"]}`)
	writeWorkspaceFile(t, root, "clients/web/biome.json", `{"extends":["../../biome.json"]}`)

	for _, projectRel := range []string{".", "clients/catalog-ts", "clients/web"} {
		inputs, err := workspaceclient.FormatterInputs(root, projectRel)
		if err != nil {
			t.Fatalf("resolve formatter inputs for %q: %v", projectRel, err)
		}
		if !slices.Contains(inputs, installed) {
			t.Fatalf("formatter inputs of %q = %v, want the installed extension configuration %q", projectRel, inputs, installed)
		}
		for _, input := range inputs {
			if !workspaceclient.CoveredByKey(input, projectRel, task.Cache.Key.Files, task.Cache.Key.WorkspaceFiles) {
				t.Errorf("formatter input %q (resolved for project %q) is not covered by the client-generate-ts cache key\n"+
					"  files: %v\n  workspaceFiles: %v", input, projectRel, task.Cache.Key.Files, task.Cache.Key.WorkspaceFiles)
			}
		}
		if err := workspaceclient.RequireKeyedFormatterInputs(root, projectRel); err != nil {
			t.Errorf("the generation guard refuses the keyed chain of %q: %v", projectRel, err)
		}
	}
}

func writeWorkspaceFile(t *testing.T, root, rel, content string) {
	t.Helper()
	target := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestGenerationTasksKeyOnTheCommittedContractAndFoldTheBuiltOne pins the other
// half of the same hazard. With no declared key the file hash walks the project
// tree and skips every dot directory, so each generator names the committed
// files it reads.
//
// The in-module target reads the provider's committed clientgen.json and
// schema/openapi.json, so its key names both. A client project reads its own
// putnami.json, whose generatedFrom carries the generation options, and its
// provider's committed contract, which lies in another project: the core
// folds that contract's digest and the options into the client's identity,
// which every key of the client's tasks holds.
//
// No key names a file under .gen. A build of the run writes there, so a key
// that hashed it would differ between the value the run computes before any
// task starts and the value the job computes when it starts, and the job would
// miss the entry the run looked up.
func TestGenerationTasksKeyOnTheCommittedContractAndFoldTheBuiltOne(t *testing.T) {
	spectest.Proves(t, clientgenFeature, "formatter-inputs-are-cache-keyed", "a-cacheable-generator-keys-on-the-committed-contract-and-folds-the-built-one")
	manifest := loadExtensionManifest(t)
	wantInputs := map[string][]string{
		"client-generate-go":     {"go.mod", "putnami.json"},
		"client-generate-module": {"clientgen.json", "go.mod", "putnami.json", "schema/openapi.json"},
		"client-generate-ts":     {"package.json", "putnami.json"},
	}
	for name, inputs := range wantInputs {
		task := manifest.Tasks[name]
		if !task.Cache.IsEnabled() || !task.Cache.Deterministic {
			t.Errorf("task %q cache = %+v; generation from an unchanged contract must be reusable and deterministic", name, task.Cache)
			continue
		}
		if task.Cache.Key == nil {
			t.Errorf("task %q declares no cache key, so its key cannot see the committed files it reads", name)
			continue
		}
		declared := map[string]bool{}
		for _, glob := range task.Cache.Key.Files {
			declared[glob] = true
			if strings.Contains(glob, ".gen") {
				t.Errorf("task %q cache key names %q, which a build of the run writes", name, glob)
			}
		}
		for _, want := range inputs {
			if !declared[want] {
				t.Errorf("task %q cache key does not include %q", name, want)
			}
		}
	}
}

// The install check compares the installed @putnami/client with the lockfile
// of the workspace's package manager, and the key holds no node_modules. So
// every lockfile the check may read keys client-generate-ts: an upgrade that
// moves any of them moves the key.
func TestClientgenTsCacheKeyFoldsTheLockfileOfEveryPackageManager(t *testing.T) {
	spectest.Proves(t, clientgenFeature, "an-install-that-differs-from-the-lock-fails", "the-key-folds-the-lockfile-of-every-package-manager")
	task := loadExtensionManifest(t).Tasks["client-generate-ts"]
	if task.Cache.Key == nil {
		t.Fatal("client-generate-ts declares no cache key")
	}
	lockfiles := workspaceclient.Lockfiles()
	for _, want := range []string{"bun.lock", "bun.lockb", "package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock"} {
		if !slices.Contains(lockfiles, want) {
			t.Errorf("the install check does not know the lockfile %q", want)
		}
	}
	for _, lockfile := range lockfiles {
		if !workspaceclient.CoveredByKey(lockfile, "services/provider", task.Cache.Key.Files, task.Cache.Key.WorkspaceFiles) {
			t.Errorf("the lockfile %q is not a client-generate-ts cache key entry\n  workspaceFiles: %v", lockfile, task.Cache.Key.WorkspaceFiles)
		}
	}
}

// The TypeScript emitter reads the workspace root package.json to decide how a
// client depends on @putnami/client (`catalog:`, a pinned version, or
// `workspace:*`). That choice is an emitted byte, so the file keys client-generate-ts.
func TestClientgenTsCacheKeyCoversTheWorkspaceRootPackageJSON(t *testing.T) {
	spectest.Proves(t, clientgenFeature, "formatter-inputs-are-cache-keyed", "the-workspace-root-package-json-keys-the-typescript-target")
	task := loadExtensionManifest(t).Tasks["client-generate-ts"]
	if task.Cache.Key == nil {
		t.Fatal("client-generate-ts declares no cache key")
	}
	if !workspaceclient.CoveredByKey("package.json", "services/provider", task.Cache.Key.Files, task.Cache.Key.WorkspaceFiles) {
		t.Fatalf("the workspace root package.json is not a client-generate-ts cache key entry\n  workspaceFiles: %v", task.Cache.Key.WorkspaceFiles)
	}
}

// biomeConfiguredDirectories returns the root and every directory with a
// Biome configuration in Git's tracked or non-ignored untracked candidate set.
// That is the same source surface the CLI uses for Git-backed cache inputs.
func biomeConfiguredDirectories(t *testing.T, workspaceRoot string) []string {
	t.Helper()
	seen := map[string]bool{".": true}
	paths, err := gittest.Command(workspaceRoot, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		t.Fatalf("list Git candidate files for Biome configurations: %v", err)
	}
	if len(paths) > 0 && paths[len(paths)-1] != 0 {
		t.Fatal("Git candidate paths are not NUL-terminated")
	}
	for _, candidate := range bytes.Split(paths, []byte{0}) {
		if len(candidate) == 0 {
			continue
		}
		rel := filepath.FromSlash(string(candidate))
		if filepath.Base(rel) != "biome.json" {
			continue
		}
		info, statErr := os.Stat(filepath.Join(workspaceRoot, rel))
		if os.IsNotExist(statErr) {
			continue // Git also lists tracked files deleted from the worktree.
		}
		if statErr != nil {
			t.Fatalf("inspect Biome configuration %q: %v", rel, statErr)
		}
		if info.Mode().IsRegular() {
			seen[filepath.ToSlash(filepath.Dir(rel))] = true
		}
	}
	directories := make([]string, 0, len(seen))
	for directory := range seen {
		directories = append(directories, directory)
	}
	sort.Strings(directories)
	return directories
}

// biomeRepository is a repository that ignores ignored/, with a Biome
// configuration tracked under tracked/, another untracked under untracked/ and
// a third under the ignored directory.
func biomeRepository(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(rel, contents string) {
		t.Helper()
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGit := func(args ...string) {
		t.Helper()
		gittest.Run(t, root, args...)
	}
	runGit("init", "--quiet")
	write(".gitignore", "ignored/\n")
	write("tracked/biome.json", "{}")
	write("untracked/biome.json", "{}")
	write("ignored/nested/biome.json", "{}")
	runGit("add", ".gitignore", "tracked/biome.json")
	return root
}

func TestBiomeRepositoryIsTheSameOnAForeignMachine(t *testing.T) {
	gittest.AssertMachineIndependent(t, func() string { return biomeRepository(t) })
}

func TestBiomeConfiguredDirectoriesFollowGitCandidates(t *testing.T) {
	root := biomeRepository(t)
	if got, want := biomeConfiguredDirectories(t, root), []string{".", "tracked", "untracked"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Biome configuration directories = %v, want %v", got, want)
	}
}

// repositoryRoot resolves the workspace this project lives in, so the test
// reads the real configuration rather than a fixture of it.
func repositoryRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "putnami.workspace.json")); err != nil {
		t.Fatalf("resolve repository root from %s: %v", root, err)
	}
	return root
}
