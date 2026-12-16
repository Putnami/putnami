package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/store"
)

// markedJob is a cacheable job of project path whose command appends a line
// to marker, and whose key reads patterns.
func markedJob(name, path, marker string, patterns ...string) *jobmodel.ScheduledJob {
	job := cacheableJob(name, "/"+path, path, path)
	job.JobDef.FilePatterns = patterns
	job.JobDef.Command = "sh"
	job.JobDef.Args = []string{"-c", "echo ran >> " + marker}
	return job
}

// runs counts the lines a markedJob appended to marker.
func runs(marker string) int {
	data, _ := os.ReadFile(marker)
	return strings.Count(string(data), "ran")
}

// requireFailedUnserved fails t unless job's row failed before it executed,
// with an error containing want, and the run served it no entry.
func requireFailedUnserved(t *testing.T, result *SchedulerResult, job *jobmodel.ScheduledJob, marker string, want ...string) {
	t.Helper()
	row := result.Results[job.Key()]
	if result.Success || row == nil || row.Status != string(jobmodel.TaskStatusFailed) || row.Error == nil {
		t.Fatalf("the task whose key failed did not fail: row=%+v", row)
	}
	for _, text := range want {
		if !strings.Contains(row.Error.Message, text) {
			t.Errorf("the failure %q does not name %q", row.Error.Message, text)
		}
	}
	if row.Reuse != "" || row.CacheKey != "" {
		t.Errorf("the task whose key failed was served: reuse=%q key=%q", row.Reuse, row.CacheKey)
	}
	if n := runs(marker); n != 0 {
		t.Errorf("the task whose key failed executed %d times", n)
	}
}

// A cached task whose project options name a setting its extension does not
// let the workspace configure fails before it runs, in every cache mode, and
// is never served nor executed without the value.
func TestATaskWhoseKeyMeetsAnUnconfigurableOptionFailsUnserved(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "an-unconfigurable-option-stops-the-run", "a-task-whose-key-meets-an-unconfigurable-option-fails-unserved")
	requireShell(t)
	ws := makeExecutorTestWorkspace(t)
	marker := filepath.Join(ws.Root, "ran")
	job := markedJob("build~compile", "proj", marker)
	job.Extension.Environment = &extensionproto.EnvironmentCatalog{
		Variables: map[string]extensionproto.EnvironmentVariable{"SAMPLE_FLAGS": {Class: extensionproto.EnvironmentClassSetting}},
	}
	job.Project.Config = &wsproto.ProjectConfig{Options: map[string]extensionmodel.ParamMap{
		job.Extension.Name: {extensionproto.EnvironmentOptionMember: extensionmodel.ParamMap{"SAMPLE_OTHER": "x"}},
	}}
	ws = workspacemodel.NewWorkspace(ws.Root, nil, []*workspacemodel.Project{job.Project})
	manager := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	for _, bypass := range []bool{false, true} {
		result := runSharedScheduler(context.Background(), ws, []*jobmodel.ScheduledJob{job}, SchedulerConfig{NoCache: bypass}, manager)
		requireFailedUnserved(t, result, job, marker, `options["@test/ext"].environment names SAMPLE_OTHER`, "the configuration of project proj")
	}
}

// A task whose key reads a git: input where Git does not manage the root
// runs without the cache, the one key failure that does not fail the task:
// it executes on every run and is never stored nor served.
func TestAGitInputOutsideAWorkTreeRunsTheTaskUncached(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "the-tolerated-reads", "a-git-read-where-git-manages-no-root-runs-the-task-uncached")
	requireShell(t)
	ws := makeExecutorTestWorkspace(t)
	marker := filepath.Join(ws.Root, "ran")
	writeTestFile(t, filepath.Join(ws.Root, "proj", "main.txt"), "source")
	job := markedJob("build~compile", "proj", marker, "git:**/*.txt")
	ws = workspacemodel.NewWorkspace(ws.Root, nil, []*workspacemodel.Project{job.Project})
	manager := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	for run := 1; run <= 2; run++ {
		result := runSharedScheduler(context.Background(), ws, []*jobmodel.ScheduledJob{job}, SchedulerConfig{}, manager)
		row := result.Results[job.Key()]
		if !result.Success || row == nil || row.Reuse != "" || row.CacheKey != "" {
			t.Fatalf("run %d: the task did not run uncached: success=%v row=%+v", run, result.Success, row)
		}
		if n := runs(marker); n != run {
			t.Fatalf("run %d: the task executed %d times", run, n)
		}
	}
}

// Outside every repository and with no git program on PATH, a task whose key
// reads the candidate cut runs without the cache, since no Git read answers;
// with a git program, the cut keys as unmanaged instead.
func TestACandidateCutWithoutAGitProgramRunsTheTaskUncached(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "the-tolerated-reads", "a-git-read-where-git-manages-no-root-runs-the-task-uncached")
	requireShell(t)
	ws := makeExecutorTestWorkspace(t)
	marker := filepath.Join(ws.Root, "ran")
	writeTestFile(t, filepath.Join(ws.Root, "proj", "main.txt"), "source")
	job := markedJob("build~compile", "proj", marker, "*.txt")
	job.JobDef.Command = "/bin/sh"
	job.JobDef.TaskCachePolicy = &extensionmodel.TaskCachePolicy{Key: &extensionmodel.TaskCacheKey{
		Files: []string{"*.txt"}, Runtime: []string{extensionproto.RuntimeInputCandidateFiles},
	}}
	ws = workspacemodel.NewWorkspace(ws.Root, nil, []*workspacemodel.Project{job.Project})
	t.Setenv("PATH", t.TempDir())
	for run := 1; run <= 2; run++ {
		manager := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
		result := runSharedScheduler(context.Background(), ws, []*jobmodel.ScheduledJob{job}, SchedulerConfig{}, manager)
		row := result.Results[job.Key()]
		if !result.Success || row == nil || row.Reuse != "" || row.CacheKey != "" {
			t.Fatalf("run %d: the task did not run uncached: success=%v row=%+v", run, result.Success, row)
		}
		if n := runs(marker); n != run {
			t.Fatalf("run %d: the task executed %d times", run, n)
		}
	}
}

// A run that only answers from memory serves no task whose key failed and
// records why, as for any task it does not serve; a tolerated key failure
// is not answered either, since the task has no key.
func TestASettlingRunRecordsAFailedKey(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "a-key-that-cannot-be-computed-fails-the-task", "a-run-that-answers-from-memory-records-a-failed-key")
	ws := makeExecutorTestWorkspace(t)
	job := markedJob("build~compile", "proj", filepath.Join(ws.Root, "ran"))
	ws = workspacemodel.NewWorkspace(ws.Root, nil, []*workspacemodel.Project{job.Project})
	manager := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	s := RunRequest{Workspace: ws, Plan: []*jobmodel.ScheduledJob{job}, Renderer: &mockRenderer{}, Cache: manager}.scheduler()
	s.answerOnly = newAnswerOnly(s)
	for _, tc := range []struct {
		err  error
		want string
	}{
		{errors.New("read the key input proj/a.txt: input/output error"), "not answered while settling: the task's key failed: read the key input proj/a.txt"},
		{fmt.Errorf("%w: proj", store.ErrUnmanagedGitInput), "not answered while settling: the task has no key: "},
	} {
		result := s.keyFailure(job, tc.err)
		if result == nil || result.Status != string(jobmodel.TaskStatusFailed) || result.Error == nil || !strings.HasPrefix(result.Error.Message, tc.want) {
			t.Errorf("keyFailure(%v) = %+v, want a refusal starting %q", tc.err, result, tc.want)
		}
	}
}

// The run says once that a task runs without the cache because Git manages
// no root its key reads, however many tasks do.
func TestTheRunSaysOnceThatATaskRunsWithoutTheCache(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "the-tolerated-reads", "the-run-says-once-that-a-task-runs-without-the-cache")
	requireShell(t)
	ws := makeExecutorTestWorkspace(t)
	writeTestFile(t, filepath.Join(ws.Root, "proj", "main.txt"), "source")
	writeTestFile(t, filepath.Join(ws.Root, "test-proj", "main.txt"), "source")
	first := markedJob("build~compile", "proj", filepath.Join(ws.Root, "ran"), "git:**/*.txt")
	second := markedJob("build~compile", "test-proj", filepath.Join(ws.Root, "ran-too"), "git:**/*.txt")
	ws = workspacemodel.NewWorkspace(ws.Root, nil, []*workspacemodel.Project{first.Project, second.Project})
	manager := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	drained := make(chan []byte)
	go func() {
		data, _ := io.ReadAll(reader)
		drained <- data
	}()
	stderr := os.Stderr
	t.Cleanup(func() { os.Stderr = stderr })
	os.Stderr = writer
	result := runSharedScheduler(context.Background(), ws, []*jobmodel.ScheduledJob{first, second}, SchedulerConfig{MaxParallel: 1}, manager)
	os.Stderr = stderr
	_ = writer.Close()
	data := <-drained
	if !result.Success {
		t.Fatalf("the run failed: %+v", result.Results)
	}
	for _, job := range []*jobmodel.ScheduledJob{first, second} {
		if row := result.Results[job.Key()]; row == nil || row.Reuse != "" || row.CacheKey != "" {
			t.Errorf("%s did not run without the cache: %+v", job.Key(), row)
		}
	}
	if n := strings.Count(string(data), "runs without the cache"); n != 1 {
		t.Errorf("the run said %d times that a task runs without the cache, want once:\n%s", n, data)
	}
}

// The prediction of a run's keys skips a task that will run without the
// cache, as its execution does, instead of failing for the whole run.
func TestPrecomputeSkipsATaskThatRunsWithoutTheCache(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "the-tolerated-reads", "a-git-read-where-git-manages-no-root-runs-the-task-uncached")
	ws := makeExecutorTestWorkspace(t)
	writeTestFile(t, filepath.Join(ws.Root, "proj", "main.txt"), "source")
	writeTestFile(t, filepath.Join(ws.Root, "test-proj", "main.txt"), "source")
	uncached := markedJob("build~compile", "proj", filepath.Join(ws.Root, "ran"), "git:**/*.txt")
	keyed := markedJob("build~compile", "test-proj", filepath.Join(ws.Root, "ran-too"), "*.txt")
	ws = workspacemodel.NewWorkspace(ws.Root, nil, []*workspacemodel.Project{uncached.Project, keyed.Project})
	manager := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	keys, err := cachekey.PrecomputeKeys(ws, []*jobmodel.ScheduledJob{uncached, keyed}, nil, nil, manager, cachekey.CacheBypass{})
	if err != nil {
		t.Fatalf("PrecomputeKeys: %v", err)
	}
	if _, ok := keys[uncached.Key()]; ok || keys[keyed.Key()] == "" {
		t.Errorf("keys = %v, want the keyed task's alone", keys)
	}
}

// A cached task whose key reads the key of a task that runs without its key
// runs without the cache too, on every run: it never keys on less than it
// reads, so an edit its dependency reads never serves its earlier result.
// The prediction of the run's keys gives it none either.
func TestATaskWhoseKeyReadsATaskRunWithoutItsKeyRunsUncached(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "the-tolerated-reads", "a-task-whose-key-reads-a-task-run-without-its-key-runs-without-the-cache")
	requireShell(t)
	ws := makeExecutorTestWorkspace(t)
	writeTestFile(t, filepath.Join(ws.Root, "proj", "main.txt"), "source")
	writeTestFile(t, filepath.Join(ws.Root, "test-proj", "main.txt"), "source")
	marker := filepath.Join(ws.Root, "dependent-ran")
	uncached := markedJob("build~compile", "proj", filepath.Join(ws.Root, "ran"), "git:**/*.txt")
	dependent := markedJob("build~compile", "test-proj", marker, "*.txt")
	dependent.DependsOn = []string{uncached.Key()}
	ws = workspacemodel.NewWorkspace(ws.Root, nil, []*workspacemodel.Project{uncached.Project, dependent.Project})
	planned := []*jobmodel.ScheduledJob{uncached, dependent}
	for run := 1; run <= 2; run++ {
		manager := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
		result := runSharedScheduler(context.Background(), ws, planned, SchedulerConfig{MaxParallel: 1}, manager)
		row := result.Results[dependent.Key()]
		if !result.Success || row == nil || row.Reuse != "" || row.CacheKey != "" {
			t.Fatalf("run %d: the dependent did not run without the cache: success=%v row=%+v", run, result.Success, row)
		}
		if n := runs(marker); n != run {
			t.Fatalf("run %d: the dependent executed %d times", run, n)
		}
	}
	manager := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	keys, err := cachekey.PrecomputeKeys(ws, planned, nil, nil, manager, cachekey.CacheBypass{})
	if err != nil {
		t.Fatalf("PrecomputeKeys: %v", err)
	}
	if len(keys) != 0 {
		t.Errorf("predicted keys = %v, want none", keys)
	}
}

// A task that runs without its key reaches every task whose key reads it,
// through a keyless job of another project or of the reader's own project,
// and the readers of those readers: each runs without the cache on every
// run, and the prediction gives none of them a key.
func TestRunningWithoutAKeyReachesEveryReaderThroughKeylessJobs(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "the-tolerated-reads", "a-task-whose-key-reads-a-task-run-without-its-key-runs-without-the-cache")
	requireShell(t)
	for _, tc := range []struct {
		name          string
		keylessInPath string
	}{
		{"a keyless job of another project", "middle"},
		{"a keyless job of the reader's project", "reader"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := makeExecutorTestWorkspace(t)
			for _, dir := range []string{"proj", "middle", "reader", "last"} {
				writeTestFile(t, filepath.Join(ws.Root, dir, "main.txt"), "source")
			}
			git := markedJob("build~compile", "proj", filepath.Join(ws.Root, "ran-git"), "git:**/*.txt")
			keyless := markedJob("build~generate", tc.keylessInPath, filepath.Join(ws.Root, "ran-keyless"), "*.txt")
			keyless.JobDef.Cache = false
			keyless.DependsOn = []string{git.Key()}
			reader := markedJob("build~compile", "reader", filepath.Join(ws.Root, "ran-reader"), "*.txt")
			reader.DependsOn = []string{keyless.Key()}
			last := markedJob("build~compile", "last", filepath.Join(ws.Root, "ran-last"), "*.txt")
			last.DependsOn = []string{reader.Key()}
			projects := []*workspacemodel.Project{git.Project, keyless.Project, reader.Project, last.Project}
			if tc.keylessInPath == "reader" {
				keyless.Project = reader.Project
				projects = []*workspacemodel.Project{git.Project, reader.Project, last.Project}
			}
			ws = workspacemodel.NewWorkspace(ws.Root, nil, projects)
			planned := []*jobmodel.ScheduledJob{git, keyless, reader, last}
			for run := 1; run <= 2; run++ {
				manager := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
				result := runSharedScheduler(context.Background(), ws, planned, SchedulerConfig{MaxParallel: 1}, manager)
				if !result.Success {
					t.Fatalf("run %d failed: %+v", run, result.Results)
				}
				for _, job := range []*jobmodel.ScheduledJob{reader, last} {
					if row := result.Results[job.Key()]; row == nil || row.Reuse != "" || row.CacheKey != "" {
						t.Errorf("run %d: %s did not run without the cache: %+v", run, job.Key(), row)
					}
				}
			}
			manager := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
			keys, err := cachekey.PrecomputeKeys(ws, planned, nil, nil, manager, cachekey.CacheBypass{})
			if err != nil {
				t.Fatalf("PrecomputeKeys: %v", err)
			}
			if len(keys) != 0 {
				t.Errorf("predicted keys = %v, want none", keys)
			}
		})
	}
}
