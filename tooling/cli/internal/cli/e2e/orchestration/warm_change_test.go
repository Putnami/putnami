//go:build linux

package orchestration

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/machineproc"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// warmProvidersFiles is a workspace of two Go modules that go.work uses,
// core and app, and one TypeScript package, web, each a project of its
// language's extension, whose probe declares its sources as metadata inputs.
var warmProvidersFiles = map[string]string{
	".gitignore":   ".putnami\n.gen\nnode_modules\ndist\n*.tsbuildinfo\n",
	"package.json": `{"name": "counts", "private": true, "packageManager": "bun@1.5.0", "workspaces": ["web"]}` + "\n",
	"putnami.workspace.json": `{"name": "counts", "extensions": ["/go/extension", "/typescript/extension"],` +
		` "includes": ["core", "app", "web"], "registries": ` + registries + `}` + "\n",
	"go.work":           "go 1.26\n\nuse (\n\t./app\n\t./core\n)\n",
	"core/putnami.json": `{"name": "core", "extensions": ["@putnami/go"]}` + "\n",
	"core/go.mod":       "module example.com/core\n\ngo 1.26\n",
	"core/core.go":      "// Package core adds.\npackage core\n\n// Add returns a plus b.\nfunc Add(a, b int) int { return a + b }\n",
	"core/core_test.go": "package core\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n" +
		"\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"1 + 2 != 3\")\n\t}\n}\n",
	"app/putnami.json": `{"name": "app", "extensions": ["@putnami/go"]}` + "\n",
	"app/go.mod":       "module example.com/app\n\ngo 1.26\n",
	"app/app.go":       "// Package app greets.\npackage app\n\n// Greeting is a greeting.\nfunc Greeting() string { return \"hello\" }\n",
	"web/putnami.json": `{ "name": "web", "extensions": ["@putnami/typescript"] }` + "\n",
	"web/package.json": "{\n\t\"name\": \"web\",\n\t\"type\": \"module\",\n\t\"main\": \"dist/index.js\",\n" +
		"\t\"types\": \"dist/index.d.ts\",\n\t\"scripts\": {\n\t\t\"build\": \"tsc -b\"\n\t}\n}\n",
	"web/tsconfig.json": "{\n\t\"compilerOptions\": {\n\t\t\"composite\": true,\n\t\t\"rootDir\": \"src\",\n" +
		"\t\t\"outDir\": \"dist\",\n\t\t\"module\": \"nodenext\",\n\t\t\"target\": \"es2022\",\n" +
		"\t\t\"strict\": true,\n\t\t\"types\": []\n\t},\n\t\"include\": [\"src\"]\n}\n",
	"web/src/index.ts": "export const add = (a: number, b: number): number => a + b;\n",
}

// TestAWarmChangeOfAGoOrTypeScriptSourceWorksOnlyOnWhatItReaches counts, phase
// by phase, the work of a run a warm worker serves after one source file of a
// Go module or of a TypeScript package changed, through the Go and TypeScript
// extensions, whose probes declare their sources as metadata inputs:
//
//   - probe: only the provider whose inputs moved is asked again, and it
//     answers what it answered;
//   - load and plan: no workspace is loaded and nothing is planned;
//   - keys and cache: only the tasks of the changed project are keyed and
//     looked up, and the fixed part: the tasks whose key reads the
//     repository's Git candidates, which any change reaches.
//
// An edit of a project's configuration reads it again alone, plans again only
// the units of the projects it reaches, and keys and looks up only their
// tasks and the fixed part; every task whose key moved is keyed. An edit of
// the workspace's configuration, and a source edit that moves the provider's
// answer (an import of the other workspace module that go.work resolves),
// load and plan again. Each run gives the tasks, keys and exit code a run in
// its own process gives.
//
// A run that executes the TypeScript build removes and recreates its output
// directory, which no watch enters; the unchanged run after it writes nothing
// in the worktree, so the worker holds it and answers the run after.
func TestAWarmChangeOfAGoOrTypeScriptSourceWorksOnlyOnWhatItReaches(t *testing.T) {
	repotest.Require(t)
	clitest.RequireShell(t)
	spectest.Proves(t, "cli/job-planning-execution", "single-engine", "a-warm-provider-source-change-works-only-on-what-it-reaches")
	spectest.Proves(t, "cli/job-planning-execution", "single-engine", "a-warm-project-configuration-change-keys-only-what-it-reaches")
	// The subtests share one Putnami home, so the extension runtimes are
	// prepared once.
	home := t.TempDir()
	// candidateKeyed are the tasks whose key reads the repository's Git
	// candidates, of which any changed path may be one: any change reaches
	// them, and they are the fixed part of every changed run's keys.
	candidateKeyed := []string{"/web:build~infra", "/web:build~tsc-auto"}

	t.Run("sources", func(t *testing.T) {
		w := newWarmProviders(t, home)
		// changedSource holds what a run after an edit of a source of project
		// does: the probe asks its provider again, which answers the same, no
		// workspace is loaded and nothing is planned, and only the project's
		// tasks and the fixed part are keyed and looked up.
		changedSource := func(rel, content, provider, project string) {
			t.Helper()
			d := w.edited(rel, content)
			bound := projectTasks(t, w.root, project)
			for _, key := range candidateKeyed {
				if !strings.HasPrefix(key, "/"+project+":") {
					bound++
				}
			}
			switch {
			case !d.ChangedTree:
				t.Errorf("after an edit of %s: the change was not weighed: %+v", rel, d)
			case !slices.Equal(d.Reprobed, []string{provider}):
				t.Errorf("after an edit of %s: the probe asked %v again, want %s alone", rel, d.Reprobed, provider)
			case d.WorkspaceLoads != 0 || d.PlansComputed != 0 || d.Replanned != "":
				t.Errorf("after an edit of %s: %d workspace loads and %d plans (replanned: %q), want none",
					rel, d.WorkspaceLoads, d.PlansComputed, d.Replanned)
			case d.TasksKeyed == 0 || d.TasksKeyed > bound || d.CacheLookups != d.TasksKeyed:
				t.Errorf("after an edit of %s: %d tasks keyed and %d looked up, want them within the %d of %s and the fixed part",
					rel, d.TasksKeyed, d.CacheLookups, bound, project)
			}
		}
		changedSource("core/core.go", "// Package core adds.\npackage core\n\n// Add returns b plus a.\nfunc Add(a, b int) int { return b + a }\n",
			"@putnami/go", "core")
		w.warm("an unchanged run after an edit of core/core.go")
		changedSource("web/src/index.ts", "export const add = (a: number, b: number): number => b + a;\n", "@putnami/typescript", "web")
		w.warm("an unchanged run after an edit of web/src/index.ts")
	})

	t.Run("an unchanged run after a TypeScript build", func(t *testing.T) {
		spectest.Proves(t, "cli/job-planning-execution", "single-engine", "an-unchanged-run-after-a-typescript-build-is-answered-from-memory")
		w := newWarmProviders(t, home)
		// The edit executes the TypeScript build under the worker's watch.
		w.edited("web/src/index.ts", "export const add = (a: number, b: number): number => b + a;\n")
		if _, d := w.served("the first unchanged run after the build"); d.Kept != "kept" {
			t.Fatalf("the first unchanged run after the build: %+v, want it kept", d)
		}
		before := worktreeStats(t, w.root)
		_, d := w.served("the second unchanged run after the build")
		if !d.Answered {
			t.Errorf("the second unchanged run after the build: %+v, want it answered from memory", d)
		}
		after := worktreeStats(t, w.root)
		for path, stat := range after {
			if was, ok := before[path]; !ok || was != stat {
				t.Errorf("the second unchanged run wrote %s", path)
			}
		}
		for path := range before {
			if _, ok := after[path]; !ok {
				t.Errorf("the second unchanged run removed %s", path)
			}
		}
	})

	// configurationEdits are edits of a project's configuration, each with
	// the projects whose units it plans again. Each is weighed in a subtest
	// of its own, against the held run of the unchanged tree.
	configurationEdits := []struct {
		name, rel, content string
		reached            []string
	}{
		// An option of a project reaches its tasks.
		{"an option", "app/putnami.json", `{"name": "app", "extensions": ["@putnami/go"], "options": {"test": {"race-changed": false}}}`, []string{"/app"}},
		// A tag moves the project's identity, which its tasks' keys fold.
		{"a tag", "core/putnami.json", `{"name": "core", "extensions": ["@putnami/go"], "tags": ["base"]}`, []string{"/core"}},
		// A dependency moves the project's identity and its closure, and asks
		// the dependency for the steps the project's upstream references name.
		{"a dependency", "app/putnami.json", `{"name": "app", "extensions": ["@putnami/go"], "dependencies": ["core"]}`, []string{"/app", "/core"}},
		// An option of the TypeScript package.
		{"an option of the TypeScript package", "web/putnami.json", `{ "name": "web", "extensions": ["@putnami/typescript"], "options": {"test": {"types": false}} }`, []string{"/web"}},
	}
	for _, edit := range configurationEdits {
		t.Run("a project's configuration: "+edit.name, func(t *testing.T) {
			w := newWarmProviders(t, home)
			// A run after the edit reads that configuration again, loads no
			// workspace, plans again only the units of the projects it
			// reaches, and keys and looks up only its tasks and the fixed
			// part. Every task whose key a run in its own process computes
			// otherwise than the held run did is keyed, and every task
			// answered from memory has the key that run computes (edited
			// compares every key).
			held := taskKeys(sessionTasks(t, w.root))
			d := w.edited(edit.rel, edit.content+"\n")
			cold := taskKeys(sessionTasks(t, w.root))
			moved, bound := 0, 0
			for task, key := range cold {
				if held[task] != key {
					moved++
				}
				if slices.ContainsFunc(edit.reached, func(project string) bool { return strings.HasPrefix(task, project+":") }) ||
					slices.Contains(candidateKeyed, task) {
					bound++
				}
			}
			switch {
			case d.ProjectsReloaded != 1 || d.WorkspaceLoads != 0 || d.PlansComputed != 0 || d.Replanned != "":
				t.Errorf("%+v, want the configuration read again alone, and no load or plan", d)
			case !slices.Equal(d.ProjectsReplanned, edit.reached):
				t.Errorf("the units of %v were planned again, want those of %v", d.ProjectsReplanned, edit.reached)
			case d.TasksKeyed < moved || d.TasksKeyed > bound || d.CacheLookups != d.TasksKeyed:
				t.Errorf("%d tasks keyed and %d looked up, want at least the %d whose key moved "+
					"and at most the %d of %v and the fixed part", d.TasksKeyed, d.CacheLookups, moved, bound, edit.reached)
			}
		})
	}

	t.Run("the workspace's configuration", func(t *testing.T) {
		w := newWarmProviders(t, home)
		// The workspace's configuration reaches what every unit reads: the
		// run loads and plans again, and keys every task.
		data, err := os.ReadFile(filepath.Join(w.root, "putnami.workspace.json"))
		if err != nil {
			t.Fatal(err)
		}
		d := w.edited("putnami.workspace.json", string(data)+"\n")
		// The decision names the file; Replanned does only when the worker
		// still offered the held engine run, which the run before decides.
		if d.PlansComputed == 0 || d.ProjectsReloaded != 0 || !strings.Contains(d.Reason, "putnami.workspace.json") || d.TasksAnswered != 0 {
			t.Errorf("after an edit of the workspace's configuration: %+v, want the run to load, plan and key again", d)
		}
	})

	t.Run("an answer that moves", func(t *testing.T) {
		w := newWarmProviders(t, home)
		// An import of the other workspace module, which go.work resolves and
		// app's go.mod does not require, moves the Go provider's answer.
		d := w.edited("app/app.go", "// Package app greets.\npackage app\n\nimport \"example.com/core\"\n\n"+
			"// Greeting is a greeting.\nfunc Greeting() string { return string(rune('a' + core.Add(0, 0))) }\n")
		if d.PlansComputed == 0 || !strings.Contains(d.Replanned, "answered differently") {
			t.Errorf("after an import moved the Go provider's answer: %+v, want the run to load and plan again", d)
		}
	})
}

// warmProviders is a workspace of warmProvidersFiles that a warm worker
// serves, holding what an unchanged run loaded and planned.
type warmProviders struct {
	t    *testing.T
	root string
	args []string
}

// newWarmProviders prepares the workspace in home, starts a supervisor, and
// serves unchanged runs until the worker holds one (warm).
func newWarmProviders(t *testing.T, home string) *warmProviders {
	t.Helper()
	tc := extensionCase{
		name:        "warm-providers",
		extensions:  []string{"@putnami/go", "@putnami/typescript"},
		provisioned: pinnedBun,
		links: map[string]string{
			"node_modules/typescript": "node_modules/typescript", "node_modules/@biomejs/biome": "node_modules/@biomejs/biome",
		},
		// The extensions are the workspace's own path extensions, copied with
		// the local modules their runtimes build from, at the paths they hold
		// in this tree: a worker holds a run only when every extension whose
		// runtime it prepares from sources lies in the workspace, where its
		// journal sees them.
		copies:     extensionSources(t, "go/extension", "typescript/extension"),
		requires:   []string{"node_modules/typescript"},
		tools:      []string{"go"},
		toolchains: []string{"bun", "go"},
		files:      warmProvidersFiles,
	}
	root := prepareExtensionCase(t, home, tc)
	// The worker holds a run only while no witness outside the worktree moves,
	// and the directories of the Putnami home under the user's home that hold
	// extension runtimes and toolchains are witnesses (machineproc's
	// outsideWitness). The tests of other packages write the machine's, so the
	// runs here get a user home of their own, once the machine's tools and
	// toolchains above are resolved: their Putnami home is PUTNAMI_HOME either
	// way.
	t.Setenv("HOME", t.TempDir())
	// A copy keeps the mode of its source, an extension's prepare script
	// included.
	for rel := range tc.copies {
		if info, err := os.Stat(filepath.Join(repoRoot, rel)); err == nil && info.Mode()&0o111 != 0 {
			if err := os.Chmod(filepath.Join(root, rel), info.Mode().Perm()); err != nil {
				t.Fatal(err)
			}
		}
	}
	clitest.RunGit(t, root, "add", "-A")
	clitest.RunGit(t, root, "commit", "-q", "-m", "the copies keep their modes", "--allow-empty")
	w := &warmProviders{t: t, root: root, args: []string{"test,build", "--all"}}
	// The first run prepares the extension runtimes in this process.
	if code, out := clitest.RunGateArgs(t, root, w.args...); code != 0 {
		t.Fatalf("the first run: exit %d\n%s", code, out)
	}
	clitest.StartMachineSupervisor(t, true)
	t.Setenv(machineproc.SettleEnv, "on")
	w.served("the first served run")
	w.warm("an unchanged run")
	return w
}

// served serves a run of the workspace through the worker and returns its
// tasks and the worker's decision. It waits the file index's margin first: a
// cache entry, or a file, written within it of the run's read has no witness
// the worker can hold.
func (w *warmProviders) served(step string) ([]string, *machineproc.MemoryDecision) {
	t := w.t
	t.Helper()
	time.Sleep(fileindex.Margin + 100*time.Millisecond)
	t.Setenv(machineproc.Env, "on")
	code, out := clitest.RunGateArgs(t, w.root, w.args...)
	d := clitest.AwaitMemoryDecision(t, step)
	if code != 0 {
		t.Fatalf("%s: exit %d through the worker\n%s", step, code, out)
	}
	return sessionTasks(t, w.root), d
}

// warm serves unchanged runs until one is answered from the plans the worker
// holds, which leaves it the engine run that planned it too: a run whose
// cache entries were written within the file index's margin of its read is
// not answered.
func (w *warmProviders) warm(step string) {
	t := w.t
	t.Helper()
	for i := 0; ; i++ {
		_, d := w.served(step)
		if d.Answered {
			return
		}
		if i == 3 {
			t.Fatalf("%s: %+v, want an unchanged run answered from memory", step, d)
		}
	}
}

// edited serves a run after an edit of rel, compares it with a run in its own
// process on the same tree, and returns the worker's decision.
func (w *warmProviders) edited(rel, content string) *machineproc.MemoryDecision {
	t := w.t
	t.Helper()
	clitest.WriteFile(t, filepath.Join(w.root, filepath.FromSlash(rel)), content)
	tasks, d := w.served("after an edit of " + rel)
	t.Logf("after an edit of %s: %+v", rel, d)
	// The run in its own process is not held, so it needs no margin: a file or
	// cache entry younger than it only keys a task again rather than look it
	// up at a kept key (kept_keys.go), and a hit is served without a witness.
	// Neither moves a key or a status, which is all it is compared on.
	t.Setenv(machineproc.Env, "off")
	if code, out := clitest.RunGateArgs(t, w.root, w.args...); code != 0 {
		t.Fatalf("after an edit of %s: exit %d in its own process\n%s", rel, code, out)
	}
	if own := sessionTasks(t, w.root); !slices.Equal(tasks, own) {
		t.Errorf("after an edit of %s: tasks or keys differ\nthrough the worker:\n%s\nin its own process:\n%s",
			rel, strings.Join(tasks, "\n"), strings.Join(own, "\n"))
	}
	return d
}

// worktreeStats is the stat of every path of the worktree at root, by slash
// path relative to it, but those below its .putnami directory, the runs' own
// state: a write, a rename or a removal changes one.
func worktreeStats(t *testing.T, root string) map[string]machineproc.FileSig {
	t.Helper()
	stats := map[string]machineproc.FileSig{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == ".putnami" {
			return filepath.SkipDir
		}
		sig, ok := machineproc.SigOf(path)
		if !ok {
			t.Fatalf("cannot stat %s", path)
		}
		stats[filepath.ToSlash(rel)] = sig
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return stats
}

// extensionSources maps, for a workspace, each file this repository tracks
// under the extension directories dirs and under the local modules their
// runtimes build from (cachekey.RuntimeReplacementClosure) to itself.
func extensionSources(t *testing.T, dirs ...string) map[string]string {
	t.Helper()
	trees := slices.Clone(dirs)
	for _, dir := range dirs {
		replacements, err := cachekey.RuntimeReplacementClosure(filepath.Join(repoRoot, dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, replacement := range replacements {
			rel, err := filepath.Rel(repoRoot, replacement.Root)
			if err != nil || strings.HasPrefix(rel, "..") {
				t.Fatalf("a module %s builds from lies outside this tree: %s", dir, replacement.Root)
			}
			trees = append(trees, filepath.ToSlash(rel))
		}
	}
	out, err := exec.Command("git", append([]string{"-C", repoRoot, "ls-files", "--"}, trees...)...).Output()
	if err != nil {
		t.Fatal(err)
	}
	copies := map[string]string{}
	for _, rel := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if rel != "" {
			copies[rel] = rel
		}
	}
	return copies
}

// sessionTasks are the tasks of the last session recorded in root, each with
// its identity, input digest, status and exit code, sorted.
func sessionTasks(t *testing.T, root string) []string {
	t.Helper()
	var session struct {
		Tasks []struct {
			Identity struct {
				Key string `json:"key"`
			} `json:"identity"`
			InputDigest string `json:"inputDigest"`
			Status      string `json:"status"`
			ExitCode    *int   `json:"exitCode"`
		} `json:"tasks"`
	}
	readSession(t, root, &session)
	out := make([]string, 0, len(session.Tasks))
	for _, task := range session.Tasks {
		code := "-"
		if task.ExitCode != nil {
			code = strconv.Itoa(*task.ExitCode)
		}
		out = append(out, strings.Join([]string{task.Identity.Key, task.InputDigest, task.Status, code}, " "))
	}
	slices.Sort(out)
	return out
}

// taskKeys maps each task of tasks, as sessionTasks renders them, to its
// input digest.
func taskKeys(tasks []string) map[string]string {
	keys := make(map[string]string, len(tasks))
	for _, task := range tasks {
		if fields := strings.Fields(task); len(fields) >= 2 {
			keys[fields[0]] = fields[1]
		}
	}
	return keys
}

// projectTasks is the number of tasks of the project named name in the last
// session recorded in root.
func projectTasks(t *testing.T, root, name string) int {
	t.Helper()
	n := 0
	for _, task := range sessionTasks(t, root) {
		if strings.HasPrefix(task, "/"+name+":") {
			n++
		}
	}
	return n
}

// readSession decodes the last session recorded in root into v.
func readSession(t *testing.T, root string, v any) {
	t.Helper()
	id := clitest.LatestSessionID(t, root)
	data, err := os.ReadFile(filepath.Join(root, ".putnami", "sessions", id, "session.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatal(err)
	}
}
