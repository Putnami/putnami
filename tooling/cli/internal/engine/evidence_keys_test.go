package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/gittest"
	"go.putnami.dev/tooling/cli/internal/extension"
	putnamigit "go.putnami.dev/tooling/cli/internal/git"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/inputresolve"
	"go.putnami.dev/tooling/cli/internal/jobs/planner"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/repotest"
	"go.putnami.dev/tooling/cli/internal/store"
)

// The evidence tasks are the tasks of @putnami/sdd: the per-project validate
// steps and the workspace-once validate-workspace steps. Each is keyed on what
// it reads, except three that keep the whole repository in their key:
// specs-validate, whose external-spec port reads every Markdown and Gherkin
// file, and features-validate, keyed on git:**, until the specs read their
// own project and the workspace identities; and architecture-validate, which
// judges a waiver's expiry against today's date, which no input holds.
var keepTheWholeRepository = []string{"specs-validate", "features-validate", "architecture-validate"}

// evidenceFiles is a workspace of two projects with the shipped Go and SDD
// extensions: api declares a feature and a spec, and its README links into
// its doc tree with an anchor; the workspace names its documents by pattern.
func evidenceFiles() map[string]string {
	return map[string]string{
		".gitignore": ".putnami/\n",
		"putnami.workspace.json": `{"name":"ws","options":{"evidence":{"documents":[{"type":"docs","patterns":` +
			`["**/README.md","**/doc/**/*.md","!**/node_modules/**","!**/.*/**/*"]}]}}}`,
		"README.md":          "# ws\n\n[api](api/README.md#api)\n",
		"api/putnami.json":   `{"name":"api","extensions":["@putnami/go","@putnami/sdd"]}`,
		"api/go.mod":         "module example.com/api\n\ngo 1.25\n",
		"api/main.go":        "package main\n\nfunc main() {}\n",
		"api/README.md":      "# api\n\nSee [the guide](doc/guide.md#install).\n",
		"api/doc/guide.md":   "# Guide\n\n## Install\n",
		"api/CHANGELOG.md":   "# Changelog\n",
		"api/specs/api.json": `{"protocolVersion":1,"feature":"demo/api","outcomes":["A caller gets an answer"],"requirements":[]}`,
		"api/putnami.features.json": `{"protocolVersion":1,"namespace":"demo","features":[{"id":"demo/api","type":"feature",` +
			`"name":"API","outcome":"A caller gets an answer","owner":"demo","target":"modeled"}]}`,
		"web/putnami.json": `{"name":"web","extensions":["@putnami/go","@putnami/sdd"]}`,
		"web/go.mod":       "module example.com/web\n\ngo 1.25\n",
		"web/main.go":      "package main\n\nfunc main() {}\n",
		"web/README.md":    "# web\n",
	}
}

// evidenceGit runs git in dir with a fixed identity and no machine config.
func evidenceGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := gittest.Command(dir, append([]string{"-c", "user.name=T", "-c", "user.email=t@t.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = append(gittest.Environ(os.Environ()), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// evidenceRuntime builds the @putnami/sdd runtime of this checkout once: the
// input-resolve exchange starts it as a run does.
func evidenceRuntime(t *testing.T, repoRoot string) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "putnami-sdd")
	cmd := exec.Command("go", "build", "-o", binary, "./cmd/putnami-sdd")
	cmd.Dir = filepath.Join(repoRoot, "tooling", "sdd-extension")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build the sdd runtime: %v\n%s", err, out)
	}
	return binary
}

// evidenceKeys plans validate and validate-workspace over the workspace at
// root and keys every cacheable job as a run does, its selectors answered by
// the shipped sdd runtime. It returns the key of each evidence task, by job,
// and the task each job runs.
func evidenceKeys(t *testing.T, root string, exts []*extensionmodel.ExtensionDescription) (map[string]string, map[string]string) {
	t.Helper()
	var projects []*workspacemodel.Project
	for _, name := range []string{"api", "web"} {
		dir := filepath.Join(root, name)
		projects = append(projects, &workspacemodel.Project{
			ID: "/" + name, Name: name, Path: name, Type: "application",
			Extensions: []string{"@putnami/go", "@putnami/sdd"},
			Config:     wsproto.LoadProjectConfig(dir),
		})
	}
	ws := workspacemodel.NewWorkspace(root, nil, projects)
	ws.Name = "ws"
	data, err := os.ReadFile(filepath.Join(root, wsproto.WorkspaceConfigFilename))
	if err != nil {
		t.Fatal(err)
	}
	config, diags := wsproto.ParseWorkspaceConfig(data)
	if config == nil {
		t.Fatalf("parse the workspace config: %v", diags)
	}
	ws.Config = config
	snapshot, err := putnamigit.TreeState(root)
	if err != nil {
		t.Fatalf("capture the tree state: %v", err)
	}
	versions, err := scheduler.BuildRunVersions(ws, snapshot)
	if err != nil {
		t.Fatalf("run versions: %v", err)
	}
	planned, err := planner.Plan(ws, []string{"validate", "validate-workspace"}, ws.Projects, exts, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(t.TempDir(), "store")))
	cache.SetInputResolver(inputresolve.New(context.Background(), ws, exts, nil))
	keys, err := cachekey.PrecomputeKeys(ws, planned, nil, versions, cache, cachekey.CacheBypass{})
	if err != nil {
		t.Fatalf("precompute keys: %v", err)
	}
	evidence, tasks := map[string]string{}, map[string]string{}
	for _, job := range planned {
		if job.Extension == nil || job.Extension.Name != "@putnami/sdd" {
			continue
		}
		if hash, keyed := keys[job.Key()]; keyed {
			evidence[job.Key()] = hash
			tasks[job.Key()] = job.Step.Task
		}
	}
	return evidence, tasks
}

// rekeyed lists, sorted, the jobs of before whose key after changed.
func rekeyed(before, after map[string]string) []string {
	var moved []string
	for key, hash := range before {
		if after[key] != hash {
			moved = append(moved, key)
		}
	}
	sort.Strings(moved)
	return moved
}

// A README edit, a spec edit and a code edit each re-key only the evidence
// tasks whose inputs they touch: the link check for the README, the steps
// that read the authored intent for the spec, and none for the code. The two
// tasks slice 2b leaves on the whole repository re-key on every edit they
// reach, and nothing else does.
func TestEachEditReKeysOnlyTheEvidenceTasksThatReadIt(t *testing.T) {
	repotest.Require(t)
	spectest.Proves(t, "cli/hot-path-budgets", "an-edit-re-keys-only-the-evidence-that-reads-it",
		"each-edit-re-keys-only-the-evidence-tasks-that-read-it")
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repoRoot := evidenceRepoRoot(t)
	var exts []*extensionmodel.ExtensionDescription
	for _, entry := range []struct{ name, dir string }{{"@putnami/go", "go/extension"}, {"@putnami/sdd", "tooling/sdd-extension"}} {
		ext := extension.LoadExtensionFromDir(filepath.Join(repoRoot, filepath.FromSlash(entry.dir)), entry.name)
		if ext == nil {
			t.Fatalf("load the %s extension", entry.name)
		}
		ext.RuntimeDigest = "prepared " + entry.name
		exts = append(exts, ext)
	}
	sdd := exts[1]
	sdd.RuntimeExecutable = evidenceRuntime(t, repoRoot)

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for rel, content := range evidenceFiles() {
		writeEvidenceFile(t, root, rel, content)
	}
	evidenceGit(t, root, "init", "-q", "-b", "main")
	evidenceGit(t, root, "add", "-A")
	evidenceGit(t, root, "commit", "-q", "-m", "chore: start")

	clean, taskOf := evidenceKeys(t, root, exts)
	// The control: a second keying of the unchanged tree moves no key, so a
	// key an edit moves is the edit's doing.
	if again, _ := evidenceKeys(t, root, exts); len(rekeyed(clean, again)) > 0 {
		t.Fatalf("an unchanged tree re-keyed %v; the comparison would prove nothing", rekeyed(clean, again))
	}
	if len(clean) < 10 {
		t.Fatalf("keyed %d evidence tasks (%v); the fixture plans too few for the comparison to prove anything", len(clean), sortedEvidenceKeys(clean))
	}
	for _, edit := range []struct {
		name string
		rel  string
		text string
		want []string
	}{
		{"a README edit", "api/README.md", "# api\n\nSee [the guide](doc/guide.md#install), edited.\n",
			[]string{"docs-links-validate"}},
		{"a spec edit", "api/specs/api.json",
			`{"protocolVersion":1,"feature":"demo/api","outcomes":["A caller gets an answer, edited"],"requirements":[]}`,
			[]string{"feature-coverage-validate", "specs-ratchet-validate"}},
		// Only the steps that keep the whole repository re-key on a code
		// edit; asserting it keeps their list honest once one is narrowed.
		{"a code edit", "api/main.go", "package main\n\nfunc main() { _ = 1 }\n",
			[]string{"architecture-validate", "features-validate"}},
	} {
		t.Run(edit.name, func(t *testing.T) {
			original, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(edit.rel)))
			if err != nil {
				t.Fatal(err)
			}
			writeEvidenceFile(t, root, edit.rel, edit.text)
			defer writeEvidenceFile(t, root, edit.rel, string(original))
			edited, _ := evidenceKeys(t, root, exts)
			moved := rekeyed(clean, edited)
			var unexpected, kept []string
			for _, key := range moved {
				task := taskOf[key]
				if !slices.Contains(edit.want, task) && !slices.Contains(keepTheWholeRepository, task) {
					unexpected = append(unexpected, key)
				}
			}
			for _, task := range edit.want {
				if !slices.ContainsFunc(moved, func(key string) bool { return taskOf[key] == task }) {
					kept = append(kept, task)
				}
			}
			if len(unexpected) > 0 {
				t.Errorf("%s re-keyed evidence tasks whose inputs it does not touch: %v (re-keyed %v)", edit.name, unexpected, moved)
			}
			if len(kept) > 0 {
				t.Errorf("%s kept the key of evidence tasks that read it: %v (re-keyed %v)", edit.name, kept, moved)
			}
			t.Logf("%s re-keyed %d of %d evidence tasks: %v", edit.name, len(moved), len(clean), moved)
		})
	}
}

// evidenceRepoRoot is the root of this checkout, whose shipped extensions
// the test plans.
func evidenceRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "putnami.workspace.json")); err == nil {
			if _, err := os.Stat(filepath.Join(dir, "tooling", "sdd-extension")); err == nil {
				return dir
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Skip("not inside the Putnami repository")
		}
		dir = parent
	}
}

func sortedEvidenceKeys(keys map[string]string) []string {
	names := make([]string, 0, len(keys))
	for name := range keys {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func writeEvidenceFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
