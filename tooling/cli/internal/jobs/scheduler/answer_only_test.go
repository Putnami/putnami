package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/tooling/cli/internal/store"
)

// countingFixture is inputDigestFixture whose tasks append a line to a file
// outside the workspace each time one executes; it returns that file.
func countingFixture(t *testing.T) (ws func() RunRequest, planned []*jobmodel.ScheduledJob, executions string, storeRoot string) {
	t.Helper()
	workspace, planned := inputDigestFixture(t)
	executions = filepath.Join(t.TempDir(), "executions")
	writeExecutable(t, filepath.Join(workspace.Root, "ok.sh"),
		"#!/bin/sh\n"+
			"echo executed >> '"+executions+"'\n"+
			"printf '%s\\n' '{\"v\":2,\"type\":\"meta\",\"data\":{\"protocol\":2}}'\n"+
			"printf '%s\\n' '{\"v\":2,\"type\":\"result\",\"data\":{\"status\":\"OK\"}}'\n"+
			"exit 0\n")
	storeRoot = filepath.Join(t.TempDir(), "store")
	return func() RunRequest {
		return RunRequest{
			Workspace: workspace, Plan: planned, Config: SchedulerConfig{MaxParallel: 1},
			Renderer: &mockRenderer{}, Cache: store.NewCacheManager(store.NewLocalStore(storeRoot)),
		}
	}, planned, executions, storeRoot
}

// executedTimes is how many task executions the counting fixture recorded.
func executedTimes(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "executed")
}

// workerRun is what RunPlan builds in a machine worker; settling makes it the
// worker's settling run.
func workerRun(req RunRequest, settling bool) *SchedulerResult {
	s := req.scheduler()
	s.servedEntries = map[string]store.EntryWitness{}
	if settling {
		s.answerOnly, s.remote = newAnswerOnly(s), nil
	}
	return s.Run(context.Background())
}

// TestASettlingRunExecutesNothingAndHoldsWhatARunComputes pins the settling
// run's scheduler (answer_only.go). With nothing in the store, it executes no
// task and records nothing a later run reads: each task ends failed,
// unexecuted, the run leaves no record to hold, and a run that follows
// executes every task and succeeds. Once every task is served from witnessed
// local entries, it gives the keys, statuses and reuse a run gives on the same
// tree, executes nothing, and leaves the record a worker holds. After an input
// moved, it executes nothing again and holds nothing, and a run that follows
// executes the tasks the move reached.
func TestASettlingRunExecutesNothingAndHoldsWhatARunComputes(t *testing.T) {
	t.Parallel()
	requireShell(t)
	request, planned, executions, storeRoot := countingFixture(t)

	settled := workerRun(request(), true)
	if n := executedTimes(t, executions); n != 0 {
		t.Fatalf("a settling run on an empty store executed %d tasks, want 0", n)
	}
	if settled.Success || holdRecord(request(), settled) != nil {
		t.Fatalf("a settling run on an empty store succeeded or left a record: success=%v", settled.Success)
	}
	for _, job := range planned {
		if r := settled.Results[job.Key()]; r == nil || r.Status == string(jobmodel.TaskStatusSuccess) || r.Reuse != jobmodel.ReuseNone {
			t.Fatalf("%s: %+v, want a task that neither ran nor was served", job.Key(), r)
		}
	}
	cold := workerRun(request(), false)
	if !cold.Success || executedTimes(t, executions) != len(planned) {
		t.Fatalf("the run after a settling run: success=%v, %d executions; want every task executed once and a success",
			cold.Success, executedTimes(t, executions))
	}
	for _, job := range planned {
		if r := cold.Results[job.Key()]; r == nil || r.Reuse != jobmodel.ReuseNone || r.Status != string(jobmodel.TaskStatusSuccess) {
			t.Fatalf("%s after a settling run: %+v, want executed, not a replayed failure", job.Key(), r)
		}
		awaitWitnessed(t, storeRoot, cold.Results[job.Key()].CacheKey)
	}

	warm := workerRun(request(), false)
	settled = workerRun(request(), true)
	if n := executedTimes(t, executions); n != len(planned) {
		t.Fatalf("the warm runs executed %d tasks in all, want only the cold run's %d", n, len(planned))
	}
	for _, job := range planned {
		got, want := settled.Results[job.Key()], warm.Results[job.Key()]
		if got == nil || want == nil || got.CacheKey != want.CacheKey || got.Status != want.Status || got.Reuse != want.Reuse {
			t.Fatalf("%s: the settling run gave %+v, a run gave %+v; want the same key, status and reuse", job.Key(), got, want)
		}
	}
	if !settled.Success || holdRecord(request(), settled) == nil {
		t.Fatal("a settling run served from witnessed entries left no record to hold")
	}

	ws := request().Workspace
	writeTestFile(t, filepath.Join(ws.Root, "a", "input.txt"), "a moved\n")
	before := filepath.Join(ws.Root, "a", "input.txt")
	settled = workerRun(request(), true)
	if n := executedTimes(t, executions); n != len(planned) {
		t.Fatalf("a settling run after an input moved executed %d tasks", n-len(planned))
	}
	if settled.Success || holdRecord(request(), settled) != nil {
		t.Fatal("a settling run after an input moved succeeded or left a record")
	}
	if data, err := os.ReadFile(before); err != nil || string(data) != "a moved\n" {
		t.Fatalf("the settling run touched the moved input: %q, %v", data, err)
	}
	after := workerRun(request(), false)
	if !after.Success || executedTimes(t, executions) != len(planned)+2 {
		t.Fatalf("the run after the move: success=%v, %d executions; want the two tasks the move reached executed",
			after.Success, executedTimes(t, executions)-len(planned))
	}
}

// TestASettlingRunRefusesAnExecutionItsLookupsDidNotStop pins the last guard:
// a task a settling run would execute without a lookup, as a finalizer is,
// ends failed and starts no process.
func TestASettlingRunRefusesAnExecutionItsLookupsDidNotStop(t *testing.T) {
	t.Parallel()
	requireShell(t)
	request, planned, executions, _ := countingFixture(t)
	s := request().scheduler()
	s.answerOnly = newAnswerOnly(s)
	result := s.runTaskAttempt(context.Background(), planned[0], nil)
	if result == nil || result.Status != string(jobmodel.TaskStatusFailed) || !strings.Contains(result.Error.Message, "executes no task") {
		t.Fatalf("result %+v, want a refused execution", result)
	}
	if n := executedTimes(t, executions); n != 0 {
		t.Fatalf("the refused execution started %d processes", n)
	}
}

// TestASettlingRunRewritesNoBuildStamp pins that a settling run whose run
// would rewrite a project's build stamp before it keys a task serves no task,
// executes none and leaves the stamp as it stands.
func TestASettlingRunRewritesNoBuildStamp(t *testing.T) {
	t.Parallel()
	requireShell(t)
	request, planned, executions, _ := countingFixture(t)
	if cold := workerRun(request(), false); !cold.Success {
		t.Fatal("the cold run failed")
	}
	stamp := filepath.Join(request().Workspace.Root, "a", ".gen", "version.json")
	if _, err := os.Stat(stamp); err != nil {
		t.Skipf("the fixture's run writes no build stamp: %v", err)
	}
	writeTestFile(t, stamp, "{\"stale\":true}\n")
	settled := workerRun(request(), true)
	if data, err := os.ReadFile(stamp); err != nil || string(data) != "{\"stale\":true}\n" {
		t.Fatalf("the settling run rewrote the stamp: %q, %v", data, err)
	}
	refused := 0
	for _, job := range planned {
		r := settled.Results[job.Key()]
		if r == nil || r.Status == string(jobmodel.TaskStatusSuccess) {
			t.Fatalf("%s: %+v, want refused or canceled", job.Key(), r)
		}
		if r.Error != nil && strings.Contains(r.Error.Message, "build stamp") {
			refused++
		}
	}
	if refused == 0 {
		t.Fatal("no task was refused for the build stamp")
	}
	if n := executedTimes(t, executions); n != len(planned) {
		t.Fatalf("the settling run executed %d tasks", n-len(planned))
	}
}
