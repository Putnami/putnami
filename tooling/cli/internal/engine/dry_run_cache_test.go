package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	modeljobs "go.putnami.dev/cli/model/jobs"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	workspacepb "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// dryRunCacheScript is the one command of the fixture's two cached tasks. It
// records each execution as "<project> <task>", then gen copies seed.txt to
// gen.txt and build writes out.txt from src.txt and gen.txt.
const dryRunCacheScript = `#!/bin/sh
echo "$(basename "$PWD") $2" >> "$1"
case "$2" in
gen) cp seed.txt gen.txt ;;
build) cat src.txt gen.txt > out.txt ;;
esac
`

// dryRunCacheFixture writes a workspace of two projects, app depending on lib,
// whose build runs gen, which writes gen.txt, then build, which reads it and
// runs after the build of every dependency. It returns the root and the file
// the executions are recorded in.
func dryRunCacheFixture(t *testing.T) (root, runs string) {
	t.Helper()
	requireSh(t)
	root = rootWithoutRepository(t)
	tools := t.TempDir()
	runs = filepath.Join(tools, "runs")
	script := filepath.Join(tools, "task.sh")
	write := func(path, data string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(script, dryRunCacheScript, 0o755)
	enabled := true
	task := func(name string, inputs []string, output string) extensionproto.TaskDefinition {
		return extensionproto.TaskDefinition{
			Kind: "command", Command: script, Args: []string{runs, name}, Cwd: "{projectRoot}",
			Inputs: map[string]extensionproto.TaskInputPort{"sources": {From: "project", Files: inputs}},
			Cache:  &extensionproto.TaskCachePolicy{Enabled: &enabled},
			Declares: &extensionproto.TaskDeclaration{Outputs: map[string]extensionproto.DeclaredOutput{
				"out": {Kind: extensionproto.OutputKindFile, Root: extensionproto.OutputRootProject, Path: output},
			}},
		}
	}
	manifest, err := json.Marshal(extensionproto.Manifest{
		Name: "@test/cached", Version: "1.0.0", CLIContract: 4,
		Commands: map[string]extensionproto.CommandDefinition{
			"build": {Run: []extensionproto.PipelineStep{
				{ID: "gen", Task: "gen"},
				{ID: "build", Task: "build", DependsOn: []string{"gen", "^build"}},
			}},
		},
		Tasks: map[string]extensionproto.TaskDefinition{
			"gen":   task("gen", []string{"seed.txt"}, "gen.txt"),
			"build": task("build", []string{"src.txt", "gen.txt"}, "out.txt"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(root, "putnami.workspace.json"), `{"name":"dry-run-cache","includes":["lib","app","extension"]}`, 0o644)
	for _, project := range []string{"lib", "app"} {
		dependencies := ""
		if project == "app" {
			dependencies = `"dependencies":["lib"],`
		}
		write(filepath.Join(root, project, "putnami.json"), `{"name":"`+project+`",`+dependencies+`"extensions":["/extension"]}`, 0o644)
		write(filepath.Join(root, project, "seed.txt"), project+" seed\n", 0o644)
		write(filepath.Join(root, project, "src.txt"), project+" source\n", 0o644)
	}
	write(filepath.Join(root, "extension", "putnami.json"), `{"name":"@test/cached"}`, 0o644)
	write(filepath.Join(root, "extension", "putnami.extension.json"), string(manifest), 0o644)
	workspace.InvalidateLoadCache(root)
	return root, runs
}

var dryRunTableRow = regexp.MustCompile(`^    (\S+)\s{2,}(\S.*?)(?:\s{2,}\[.*)?$`)

// dryRun runs a plan-only build --dry-run of the workspace at root and
// returns the cache column of its table, by "<project> <job>".
func dryRun(t *testing.T, root string) map[string]string {
	t.Helper()
	var table bytes.Buffer
	var result SessionResult
	var err error
	stderr := captureStderr(t, func() {
		result, err = New().Run(context.Background(), Request{
			WorkspaceRoot: root, Config: workspacepb.Load(root), Commands: []string{"build"},
			Global: GlobalFlags{DryRun: true}, Stdout: &table,
		}, discardEvents{})
	})
	if err != nil || result.ExitCode != ExitSuccess {
		t.Fatalf("build --dry-run = exit %d, %v (stderr %q)", result.ExitCode, err, stderr)
	}
	states := map[string]string{}
	project := ""
	for _, line := range strings.Split(table.String(), "\n") {
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") && !strings.Contains(line, "·") &&
			!strings.HasPrefix(line, "  by command") {
			project = strings.TrimSpace(line)
			continue
		}
		if match := dryRunTableRow.FindStringSubmatch(line); match != nil {
			states[project+" "+match[1]] = match[2]
		}
	}
	if len(states) != 4 {
		t.Fatalf("the dry run listed %v, want the four jobs; table:\n%s", states, table.String())
	}
	return states
}

// executions runs a build of the workspace at root and returns the jobs it
// executed, as "<project> build~<task>", sorted.
func executions(t *testing.T, root, runs string) []string {
	t.Helper()
	if err := os.Remove(runs); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var result SessionResult
	var err error
	stderr := captureStderr(t, func() {
		result, err = New().Run(context.Background(), Request{
			WorkspaceRoot: root, Config: workspacepb.Load(root), Commands: []string{"build"}, Stdout: io.Discard,
		}, discardEvents{})
	})
	if err != nil || result.ExitCode != ExitSuccess {
		t.Fatalf("build = exit %d, %v (stderr %q)", result.ExitCode, err, stderr)
	}
	data, err := os.ReadFile(runs)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var ran []string
	for _, line := range strings.Fields(strings.ReplaceAll(string(data), " ", "\x00")) {
		project, task, _ := strings.Cut(line, "\x00")
		ran = append(ran, project+" build~"+task)
	}
	slices.Sort(ran)
	return ran
}

// storeState is the path, size and modification time of every file and
// directory under root, so a dry run that wrote, stamped or created anything
// there changes it.
func storeState(t *testing.T, root string) map[string]string {
	t.Helper()
	state := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		state[path] = fmt.Sprintf("%d %d", info.Size(), info.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func withState(states map[string]string, want func(string) bool) []string {
	var jobs []string
	for job, state := range states {
		if want(state) {
			jobs = append(jobs, job)
		}
	}
	slices.Sort(jobs)
	return jobs
}

// A plan-only --dry-run says, for each cached task, what the build that
// follows does with it: a cold cache misses or waits for the task that writes
// what it reads, a warm unchanged one serves everything, and after an edit the
// misses are exactly the tasks the build executes. A task whose key waits for
// a writer that misses is unknown, never a guessed miss or hit. The dry run
// executes nothing and leaves the store as it found it.
func TestDryRun_ReportsWhatTheCacheServes(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "a-dry-run-reports-what-the-cache-serves",
		"dry-run-misses-are-the-executions")
	storeRoot := filepath.Join(t.TempDir(), "store")
	t.Setenv("PUTNAMI_STORE_DIR", storeRoot)
	root, runs := dryRunCacheFixture(t)

	// check runs a dry run, proves it executed and stored nothing, then runs
	// the build and holds its executions against what the dry run said.
	check := func(step string, want map[string]string) {
		t.Helper()
		before := storeState(t, storeRoot)
		states := dryRun(t, root)
		if _, err := os.Stat(runs); !os.IsNotExist(err) {
			t.Fatalf("%s: the dry run executed a task: %v", step, err)
		}
		if after := storeState(t, storeRoot); !maps.Equal(before, after) {
			t.Fatalf("%s: the dry run changed the store", step)
		}
		if !maps.Equal(states, want) {
			t.Fatalf("%s: dry run = %v, want %v", step, states, want)
		}
		ran := executions(t, root, runs)
		misses := withState(states, func(state string) bool { return state == cacheMiss })
		unknown := withState(states, func(state string) bool { return strings.HasPrefix(state, cacheUnknown) })
		for _, job := range misses {
			if !slices.Contains(ran, job) {
				t.Errorf("%s: the dry run reported %s a miss, and the build served it (ran %v)", step, job, ran)
			}
		}
		for _, job := range ran {
			if !slices.Contains(misses, job) && !slices.Contains(unknown, job) {
				t.Errorf("%s: the build executed %s, which the dry run reported %q", step, job, states[job])
			}
		}
		if err := os.Remove(runs); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	edit := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	check("cold", map[string]string{
		"lib build~gen":   cacheMiss,
		"lib build~build": "UNKNOWN: depends on lib build~gen",
		"app build~gen":   cacheMiss,
		"app build~build": "UNKNOWN: depends on app build~gen",
	})
	check("warm", map[string]string{
		"lib build~gen": cacheHit, "lib build~build": cacheHit, "app build~gen": cacheHit, "app build~build": cacheHit,
	})
	edit("lib/src.txt", "lib source, edited\n")
	check("body edit", map[string]string{
		"lib build~gen": cacheHit, "lib build~build": cacheMiss, "app build~gen": cacheHit, "app build~build": cacheMiss,
	})
	edit("app/seed.txt", "app seed, edited\n")
	check("generator edit", map[string]string{
		"lib build~gen":   cacheHit,
		"lib build~build": cacheHit,
		"app build~gen":   cacheMiss,
		"app build~build": "UNKNOWN: depends on app build~gen",
	})
}

// classifyCacheStates names, for a job whose key waits for an upstream run,
// the task that run starts from, and resolves writers that form a cycle
// when each is a hit that leaves the tree as it stands.
func TestClassifyCacheStates(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "a-dry-run-reports-what-the-cache-serves",
		"an-unknown-key-names-the-task-it-waits-for")
	project := &workspace.Project{ID: "/p", Name: "p", Path: "p"}
	provider := &extension.ExtensionDescription{Name: "@test/x", Tasks: map[string]extension.TaskDefinition{}}
	job := func(name string, cacheable bool, deps ...string) *scheduler.ScheduledJob {
		def := &extension.JobDefinition{Name: name, ExtensionName: "@test/x", Cache: cacheable}
		provider.Tasks[name] = extension.TaskDefinition{Kind: "command", Command: name, Declares: &extension.TaskDeclaration{}}
		return &scheduler.ScheduledJob{
			Project: project, Extension: provider,
			JobDef:    def,
			DependsOn: deps,
			Step:      &extension.PipelineStep{ID: name, Task: name},
		}
	}
	hit, miss, failed := job("hit", true), job("miss", true), job("failed", true)
	folds := job("folds-miss", true, miss.Key())
	writerA, writerB := job("writer-a", true), job("writer-b", true)
	written := job("written", true)
	consumer := job("consumer", true)
	consumer.ArtifactInputs = []modeljobs.ArtifactInput{{Producers: []modeljobs.ArtifactProducer{{Key: miss.Key()}}}}
	downstream := job("downstream", true, consumer.Key())
	uncached := job("uncached", false)
	planned := []*scheduler.ScheduledJob{hit, miss, failed, folds, writerA, writerB, written, consumer, downstream, uncached}

	keys := map[string]string{}
	for _, j := range planned {
		if j != uncached {
			keys[j.Key()] = "key-" + j.JobDef.Name
		}
	}
	movement := cachekey.KeyMovement{
		Writers: map[string][]string{
			writerA.Key(): {writerB.Key()}, writerB.Key(): {writerA.Key()},
			written.Key(): {writerA.Key()},
		},
		Moving: map[string]bool{
			writerA.Key(): true, writerB.Key(): true, written.Key(): true, consumer.Key(): true, downstream.Key(): true,
		},
	}
	present := map[string]bool{hit.Key(): true, writerA.Key(): true, writerB.Key(): true, written.Key(): true, downstream.Key(): true}
	lookup := cacheLookup{
		hit:     func(j *scheduler.ScheduledJob, _ string) bool { return present[j.Key()] },
		failure: func(j *scheduler.ScheduledJob, _ string) bool { return j == failed },
		holds:   func(*scheduler.ScheduledJob, string) bool { return true },
	}
	for _, j := range planned {
		if keys[j.Key()] == "" && j != uncached {
			t.Fatalf("no key for %s", j.Key())
		}
	}
	got := classifyCacheStates(planned, keys, movement, nil, cachekey.CacheBypass{}, lookup)
	want := map[string]string{
		hit.Key(): cacheHit, miss.Key(): cacheMiss, failed.Key(): cacheFailureHit,
		// A key that folds a missing job's key is still known: it is input-derived.
		folds.Key(): cacheMiss,
		// Two writers of each other's inputs, each a hit that holds the tree.
		writerA.Key(): cacheHit, writerB.Key(): cacheHit, written.Key(): cacheHit,
		// An artifact folded from a job that misses is only known once it ran,
		// and so is every key that folds a key waiting for it.
		consumer.Key():   "UNKNOWN: depends on p miss",
		downstream.Key(): "UNKNOWN: depends on p miss",
		uncached.Key():   cacheNone,
	}
	if !maps.Equal(got, want) {
		t.Fatalf("states = %v\nwant %v", got, want)
	}

	if summary := summarizeCacheStates(planned, got); summary != "2 miss · 4 hit · 1 failure replayed · 2 unknown until an upstream task runs · 1 no cache" {
		t.Fatalf("summary = %q", summary)
	}

	// A job the run's own setup waits for names it, and so does each key that
	// folds its key.
	got = classifyCacheStates(planned, keys, movement, map[string]string{hit.Key(): "the build stamps this run rewrites first"},
		cachekey.CacheBypass{}, lookup)
	if got[hit.Key()] != "UNKNOWN: depends on the build stamps this run rewrites first" {
		t.Fatalf("with a preset wait, states = %v", got)
	}

	// A writer that starts only once the job ended cannot move its key.
	late := job("late-writer", true, written.Key())
	lateMovement := cachekey.KeyMovement{Writers: map[string][]string{written.Key(): {late.Key()}}, Moving: map[string]bool{written.Key(): true}}
	got = classifyCacheStates(append(slices.Clone(planned), late), keys, lateMovement, nil, cachekey.CacheBypass{}, lookup)
	if got[written.Key()] != cacheHit {
		t.Fatalf("with a writer that runs after it, written = %q", got[written.Key()])
	}

	// A writer whose restore would rewrite what its readers read moves their
	// keys, and so does each writer of the cycle; the writer itself names the
	// writer it waits for, not itself.
	lookup.holds = func(j *scheduler.ScheduledJob, _ string) bool { return j != writerA }
	got = classifyCacheStates(planned, keys, movement, nil, cachekey.CacheBypass{}, lookup)
	if got[written.Key()] != "UNKNOWN: depends on p writer-a" || got[writerB.Key()] != "UNKNOWN: depends on p writer-a" ||
		got[writerA.Key()] != "UNKNOWN: depends on p writer-b" {
		t.Fatalf("with writer-a rewriting its outputs, states = %v", got)
	}
}
