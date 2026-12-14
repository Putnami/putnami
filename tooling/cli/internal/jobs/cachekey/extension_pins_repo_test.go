package cachekey

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	model "go.putnami.dev/cli/model/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/repotest"
	"go.putnami.dev/tooling/cli/internal/store"
)

// emptySelectors answers every input selector with no file: the probe
// workspace holds no decision, recipe or embed a selector would list.
type emptySelectors struct{}

func (emptySelectors) ExpandInput(string, string) (store.InputExpansion, error) {
	return store.InputExpansion{}, nil
}

func (emptySelectors) Identity() string { return "empty" }

// TestAPinMoveReKeysOnlyTheFirstPartyTasksThatReadIt moves the pin of
// @putnami/sdd, then of @putnami/cloud, in a probe workspace that pins both,
// and keys every cached task of the first-party manifests before and after:
// only the tasks that read a pin re-key, and every declaring task re-keys when
// its files are read whole, as they were before extensionPins.
func TestAPinMoveReKeysOnlyTheFirstPartyTasksThatReadIt(t *testing.T) {
	repotest.Require(t)
	spectest.Proves(t, "extension/manifest-contract", "a-task-may-read-no-extension-pin", "a-pin-move-re-keys-only-the-first-party-tasks-that-read-it")
	spectest.Proves(t, "extension/manifest-contract", "a-task-may-read-no-extension-pin", "a-first-party-task-that-reads-the-graph-keys-the-membership")
	repo := findJobsRepoRoot(t)

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const (
		before = "0.6.3-20261208183955-f51578bc2"
		after  = "0.7.0-20261211120000-0123456789a"
	)
	workspaceConfig := func(sdd, cloud string) string {
		return `{"name":"probe","extensions":{"@putnami/sdd":"` + sdd + `","@putnami/cloud":"` + cloud + `"},"options":{"sdd":{"owners":["@team"]}}}` + "\n"
	}
	lock := func(sdd, cloud string) string {
		return `{"version":5,"extensions":{"@putnami/sdd":{"version":"` + sdd + `","integrity":"sha256-` + sdd + `"},"@putnami/cloud":{"version":"` + cloud + `","integrity":"sha256-` + cloud + `"}},"templates":{}}` + "\n"
	}
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("putnami.workspace.json", workspaceConfig(before, before))
	write("putnami.lock.json", lock(before, before))
	write("app/putnami.json", `{"name":"app","extensions":["@putnami/sdd","@putnami/cloud"]}`)
	write("app/putnami.features.json", `{}`)
	write("app/conf/env.yaml", "a: 1\n")
	write("app/image-layers.json", `{}`)
	write("README.md", "# probe\n")
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	type task struct {
		name, project    string
		files, workspace []string
		unpinned         bool
		verbatim         bool
	}
	var tasks []task
	// Every first-party manifest: a pin move of one extension reaches the
	// key of any task whose inputs hold the root files, whoever declares it.
	var manifestPaths []string
	if err := filepath.WalkDir(repo, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			name := entry.Name()
			if path != repo && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "dist" || name == "out" || name == "testdata" || name == "fixtures") {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Name() == "putnami.extension.json" {
			rel, _ := filepath.Rel(repo, path)
			manifestPaths = append(manifestPaths, filepath.ToSlash(rel))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sort.Strings(manifestPaths)
	for _, manifestPath := range manifestPaths {
		manifest, err := model.LoadManifest(filepath.Join(repo, manifestPath))
		if err != nil {
			t.Fatalf("load %s: %v", manifestPath, err)
		}
		workspaceOnce := map[string]bool{}
		for _, command := range manifest.Commands {
			if command.Activation == "workspace-once" {
				for _, step := range command.Run {
					workspaceOnce[step.Task] = true
				}
			}
		}
		for name, definition := range manifest.Tasks {
			if definition.Cache != nil && !definition.Cache.IsEnabled() {
				continue
			}
			var key model.TaskCacheKey
			switch {
			case len(definition.Inputs) > 0:
				key = model.DeriveTaskCacheKey(definition.Inputs)
			case definition.Cache != nil && definition.Cache.Key != nil:
				key = *definition.Cache.Key
			}
			project := "app"
			if workspaceOnce[name] {
				project = "."
			}
			tasks = append(tasks, task{
				name: manifest.Name + ":" + name, project: project,
				files: key.Files, workspace: key.WorkspaceFiles,
				unpinned: definition.ReadsNoExtensionPin(),
				verbatim: definition.Declares != nil && definition.Declares.MutatesSources,
			})
		}
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].name < tasks[j].name })

	// A task that reads no pin no longer keys the pin's bytes, which stood for
	// the graph the other extensions' builds report. A task that reads that
	// graph from its job context keys the membership through a git: input;
	// the others read none of it.
	readsNoGraph := map[string]string{
		"@putnami/sdd:agent-attribution-validate":        "it reads the squash message and the workspace options",
		"@putnami/sdd:breaking-marker-validate":          "it reads the squash message and the change history its key holds",
		"@putnami/sdd:feature-coverage-ratchet-validate": "it reads the debt lists and the change history its key holds",
		"@putnami/cloud:cloud-validate-config-project":   "it reads its own project's files, never a workspace walk",
	}
	for _, task := range tasks {
		if !task.unpinned {
			continue
		}
		keysMembership := slices.ContainsFunc(append(append([]string(nil), task.files...), task.workspace...), func(pattern string) bool {
			return strings.HasPrefix(pattern, "git:")
		})
		if _, exempt := readsNoGraph[task.name]; !keysMembership && !exempt {
			t.Errorf("%s reads no pin and keys no membership: a pin move that changes the graph would replay it", task.name)
		}
		if _, exempt := readsNoGraph[task.name]; keysMembership && exempt {
			t.Errorf("%s keys the membership, so it needs no exemption", task.name)
		}
	}

	keys := func(wholeFiles bool) map[string]string {
		t.Helper()
		cm := store.NewCacheManager(nil)
		out := make(map[string]string, len(tasks))
		for _, task := range tasks {
			scope := store.ProjectConfigScope{Verbatim: task.verbatim}
			if task.unpinned && !wholeFiles {
				scope.UnpinnedRoot = root
			}
			key := &store.CacheKey{
				ProjectRoot: filepath.Join(root, task.project), WorkspaceRoot: root,
				FilePatterns: task.files, WorkspaceFilePatterns: task.workspace,
				ConfigScope: scope, InputExpander: emptySelectors{},
			}
			digest, err := key.ComputeHashUsing(cm)
			if err != nil {
				t.Fatalf("key %s: %v", task.name, err)
			}
			out[task.name] = digest
		}
		return out
	}
	rekeyed := func(from, to map[string]string) []string {
		var moved []string
		for name, key := range from {
			if to[name] != key {
				moved = append(moved, name)
			}
		}
		sort.Strings(moved)
		return moved
	}

	for _, move := range []struct {
		extension   string
		sdd, cloud  string
		wantReKeyed []string
	}{
		// The three tasks that read a pin: features-validate binds evidence
		// sources that may hold the workspace root's files, the image layer
		// check verifies the warm store the lock's extensions pin, and the
		// version pin check, which @putnami/dev runs in every workspace that
		// loads a language extension, compares the pins themselves.
		{"@putnami/sdd", after, before, []string{"@putnami/cloud:cloud-image-layers-check", "@putnami/dev:version-pins-validate", "@putnami/sdd:features-validate"}},
		{"@putnami/cloud", after, after, []string{"@putnami/cloud:cloud-image-layers-check", "@putnami/dev:version-pins-validate", "@putnami/sdd:features-validate"}},
	} {
		previous, previousWhole := keys(false), keys(true)
		write("putnami.workspace.json", workspaceConfig(move.sdd, move.cloud))
		write("putnami.lock.json", lock(move.sdd, move.cloud))
		got, gotWhole := keys(false), keys(true)
		moved, movedWhole := rekeyed(previous, got), rekeyed(previousWhole, gotWhole)
		t.Logf("moving the pin of %s re-keys %d of %d cached tasks (%s), against %d read whole",
			move.extension, len(moved), len(tasks), strings.Join(moved, ", "), len(movedWhole))
		if strings.Join(moved, ",") != strings.Join(move.wantReKeyed, ",") {
			t.Errorf("moving the pin of %s re-keyed %v, want only the tasks that read a pin %v", move.extension, moved, move.wantReKeyed)
		}
		// Every task that declares it reads no pin re-keys when read whole:
		// the declaration is what keeps its key, not a pattern that missed
		// the file.
		for _, task := range tasks {
			if task.unpinned && previousWhole[task.name] == gotWhole[task.name] {
				t.Errorf("%s declares extensionPins none, but its inputs select neither pinned file: the declaration keeps nothing", task.name)
			}
		}
	}
}
