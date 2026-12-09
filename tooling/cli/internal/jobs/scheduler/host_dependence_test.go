package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/store"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// databaseProbeFixture is a task that behaves as a Go test run with a suite
// that needs a test database: while databasePath does not exist, the suite is
// skipped and the result reports its host dependence; once it exists, every
// suite runs and the result depends on the task's inputs alone. The file sits
// outside the workspace, so it is no input of the task's cache key: both
// results are reached at one key, as a database that starts between two runs
// leaves the key of a test task unchanged.
func databaseProbeFixture(t *testing.T, logPath, databasePath string) (*workspace.Workspace, []*ScheduledJob) {
	t.Helper()
	ws, planned := flakeFixture(t, logPath, filepath.Join(t.TempDir(), "unused-verdict"))
	probe := filepath.Join(ws.Root, "database-probe.sh")
	writeExecutable(t, probe,
		"#!/bin/sh\n"+
			"printf 'probe\\n' >> "+shellQuote(logPath)+"\n"+
			"printf '%s\\n' '{\"v\":2,\"type\":\"meta\",\"data\":{\"protocol\":2}}'\n"+
			"if [ -e "+shellQuote(databasePath)+" ]; then\n"+
			"  printf '%s\\n' '{\"v\":2,\"type\":\"result\",\"data\":{\"status\":\"OK\",\"data\":{\"testSummary\":{\"total\":2,\"passed\":2,\"failed\":0,\"skipped\":0}}}}'\n"+
			"else\n"+
			"  printf '%s\\n' '{\"v\":2,\"type\":\"result\",\"data\":{\"status\":\"OK\",\"data\":{\"testSummary\":{\"total\":2,\"passed\":1,\"failed\":0,\"skipped\":1}},\"hostDependence\":\"1 suite(s) skipped without a test database: TestStore\"}}'\n"+
			"fi\n"+
			"exit 0\n")
	planned[0].JobDef.Command = probe
	return ws, planned
}

// TestHostDependentResult_ALaterRunWithTheDatabaseRunsTheSuites is the cache
// half of a test run whose database did not answer, end to end through the
// real subprocess, parse and store: the result that skipped the database
// suites is never stored, so a run without the database executes again, and
// the first run with the database executes the suites instead of serving the
// skipped result. Only that complete result is stored and served.
func TestHostDependentResult_ALaterRunWithTheDatabaseRunsTheSuites(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "a-host-dependent-result-is-never-cached",
		"a-host-dependent-result-is-neither-stored-nor-recorded")
	spectest.Proves(t, "cli/job-planning-execution", "a-host-dependent-result-is-never-cached",
		"the-next-run-executes-a-host-dependent-task-again")
	requireShell(t)

	logPath := filepath.Join(t.TempDir(), "invocations")
	databasePath := filepath.Join(t.TempDir(), "database-answers")
	ws, planned := databaseProbeFixture(t, logPath, databasePath)
	storeRoot := filepath.Join(t.TempDir(), "store")
	newCache := func() *store.CacheManager {
		return store.NewCacheManager(store.NewLocalStore(storeRoot))
	}
	run := func() *JobResult {
		t.Helper()
		result := runSharedScheduler(context.Background(), ws, planned, SchedulerConfig{MaxParallel: 1}, newCache())
		return resultOf(t, result, planned, 0)
	}
	skipped := func(result *JobResult) float64 {
		summary, _ := result.Data["testSummary"].(map[string]any)
		value, _ := summary["skipped"].(float64)
		return value
	}

	// No database: the suite is skipped and the result says why.
	cold := run()
	if cold.Status != "success" || cold.CacheKey == "" || cold.ReuseKind().CacheHit() {
		t.Fatalf("cold result = %+v, want an executed success with a cache key", cold)
	}
	if cold.HostDependence == "" || skipped(cold) != 1 {
		t.Fatalf("cold result host dependence = %q, skipped = %v, want the skipped suite reported", cold.HostDependence, skipped(cold))
	}
	if entry, _ := newCache().LookupTaskEntry(cold.CacheKey); entry != nil {
		t.Fatalf("the host-dependent result was stored at %s", cold.CacheKey)
	}
	if newCache().LookupResultOnlyTaskEntry(cold.CacheKey) != nil {
		t.Fatalf("the host-dependent result was stored as a result-only entry at %s", cold.CacheKey)
	}
	if newCache().LookupTaskFailure(cold.CacheKey) != nil {
		t.Fatal("the host-dependent result was recorded for replay")
	}

	// Still no database: nothing to serve, so the task runs again.
	again := run()
	if again.ReuseKind().CacheHit() || subprocessRuns(t, logPath) != 2 {
		t.Fatalf("second run without the database: hit = %v, runs = %d, want an execution",
			again.ReuseKind().CacheHit(), subprocessRuns(t, logPath))
	}

	// The database answers: the same key runs the suites.
	if err := os.WriteFile(databasePath, []byte("up\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	withDatabase := run()
	if withDatabase.ReuseKind().CacheHit() || subprocessRuns(t, logPath) != 3 {
		t.Fatalf("first run with the database: hit = %v, runs = %d, want an execution",
			withDatabase.ReuseKind().CacheHit(), subprocessRuns(t, logPath))
	}
	if withDatabase.CacheKey != cold.CacheKey {
		t.Fatalf("key moved from %s to %s: the fixture must reach both results at one key", cold.CacheKey, withDatabase.CacheKey)
	}
	if withDatabase.HostDependence != "" || skipped(withDatabase) != 0 {
		t.Fatalf("result with the database: host dependence = %q, skipped = %v, want every suite run",
			withDatabase.HostDependence, skipped(withDatabase))
	}

	// That complete result is stored, and the next run is served from it.
	if entry, _ := newCache().LookupTaskEntry(withDatabase.CacheKey); entry == nil {
		t.Fatalf("the complete result was not stored at %s", withDatabase.CacheKey)
	}
	served := run()
	if !served.ReuseKind().CacheHit() || subprocessRuns(t, logPath) != 3 {
		t.Fatalf("run after the complete result: hit = %v, runs = %d, want a cache hit",
			served.ReuseKind().CacheHit(), subprocessRuns(t, logPath))
	}
	if served.HostDependence != "" || skipped(served) != 0 {
		t.Fatalf("served result: host dependence = %q, skipped = %v, want the complete result",
			served.HostDependence, skipped(served))
	}
}

// TestHostDependentBatchMember_IsNamedAndNeverCached is the batch form: a
// member whose wire carries a host dependence keeps it on its result, closes
// its summary line with it, so a plain run names the skipped suites, and
// carries it on the result event its stream projects. The failure cache
// refuses such a member as it refuses a solo result.
func TestHostDependentBatchMember_IsNamedAndNeverCached(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "a-host-dependent-result-is-never-cached",
		"a-host-dependent-result-is-neither-stored-nor-recorded")
	const reason = "2 suite(s) skipped without a test database: TestRotate, TestStore"
	job := failureFixtureJob()
	job.JobDef.Batchable = &extension.TaskBatchPolicy{Kind: extensionproto.CommandKindVerification}
	wire := batchWireResult{
		ProjectID: "/" + captureTestProject,
		Status:    "OK",
		Data: map[string]any{
			"testSummary": map[string]any{"passed": float64(1), "failed": float64(0), "skipped": float64(2), "total": float64(3)},
		},
		HostDependence: reason,
	}
	result := jobResultFromBatchWire("", job, wire, &JobResult{}, nil)
	if result.HostDependence != reason {
		t.Fatalf("HostDependence = %q, want %q", result.HostDependence, reason)
	}
	var summary string
	var projected any
	for _, event := range result.Events {
		switch event.Type {
		case EventTypeSummary:
			summary = event.Message
		case EventTypeResult:
			projected = event.Data["hostDependence"]
		}
	}
	if want := "1/3 passed, 2 skipped; " + reason; summary != want {
		t.Errorf("summary = %q, want %q", summary, want)
	}
	if projected != reason {
		t.Errorf("projected result hostDependence = %v, want %q", projected, reason)
	}
	if cachekey.IsCacheableResult(job, result) {
		t.Error("a host-dependent batch member is cacheable")
	}

	wire.Status = "FAILED"
	failed := jobResultFromBatchWire("", job, wire, &JobResult{}, nil)
	failed.Events = append(failed.Events, metaEvent())
	f := newCaptureFixture(t)
	if got := recordThrough(t, f, failed, true, captureHashA); got != nil {
		t.Fatalf("recorded a host-dependent batch failure: %+v", got)
	}
}
