package scheduler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/store"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// databaseProbeScript is the script of a task that behaves as a Go test run with a suite
// that needs a test database: while databasePath does not exist, the suite is
// skipped and the result reports its host dependence; once it exists, every
// suite runs and the result depends on the task's inputs alone. The file sits
// outside the workspace, so it is no input of the task's cache key: both
// results are reached at one key, as a database that starts between two runs
// leaves the key of a test task unchanged.
func databaseProbeScript(logPath, databasePath string) string {
	return "#!/bin/sh\n" +
		"printf 'probe\\n' >> " + shellQuote(logPath) + "\n" +
		"printf '%s\\n' '{\"v\":2,\"type\":\"meta\",\"data\":{\"protocol\":2}}'\n" +
		"if [ -e " + shellQuote(databasePath) + " ]; then\n" +
		"  printf '%s\\n' '{\"v\":2,\"type\":\"result\",\"data\":{\"status\":\"OK\",\"data\":{\"testSummary\":{\"total\":2,\"passed\":2,\"failed\":0,\"skipped\":0}}}}'\n" +
		"else\n" +
		"  printf '%s\\n' '{\"v\":2,\"type\":\"result\",\"data\":{\"status\":\"OK\",\"data\":{\"testSummary\":{\"total\":2,\"passed\":1,\"failed\":0,\"skipped\":1}},\"hostDependence\":\"1 suite(s) skipped without a test database: TestStore\"}}'\n" +
		"fi\n" +
		"exit 0\n"
}

// databaseProbeFixture plans the database probe as the one task of a project.
func databaseProbeFixture(t *testing.T, logPath, databasePath string) (*workspace.Workspace, []*ScheduledJob) {
	t.Helper()
	ws, planned := flakeFixture(t, logPath, filepath.Join(t.TempDir(), "unused-verdict"))
	probe := filepath.Join(ws.Root, "database-probe.sh")
	writeExecutable(t, probe, databaseProbeScript(logPath, databasePath))
	planned[0].JobDef.Command = probe
	return ws, planned
}

// skippedSuites is the skipped count of the test summary result carries.
func skippedSuites(t *testing.T, result *JobResult) float64 {
	t.Helper()
	raw, err := json.Marshal(result.Data["testSummary"])
	if err != nil {
		t.Fatal(err)
	}
	var summary struct {
		Skipped float64 `json:"skipped"`
	}
	_ = json.Unmarshal(raw, &summary)
	return summary.Skipped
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
	skipped := func(result *JobResult) float64 { return skippedSuites(t, result) }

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
	var wire batchWireResult
	if err := json.Unmarshal([]byte(`{"projectId":"/`+captureTestProject+`","status":"OK",`+
		`"data":{"testSummary":{"passed":1,"failed":0,"skipped":2,"total":3},"coverageSummary":{"percentage":36.1}},`+
		`"hostDependence":"`+reason+`"}`), &wire); err != nil {
		t.Fatal(err)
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
	if want := "1/3 passed, 2 skipped, 36.1% coverage; " + reason; summary != want {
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

// hostDependentChainFixture plans the database probe in /app and a cacheable
// task of /race that depends on it, as the race step of a Go project depends
// on its test step. The dependent's own inputs are its project's files alone:
// it sees a change of the probe's inputs only through the probe's key.
func hostDependentChainFixture(t *testing.T, probeLog, dependentLog, databasePath string) (*workspace.Workspace, []*ScheduledJob) {
	t.Helper()
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "app", "main.go"), "package main\n")
	writeTestFile(t, filepath.Join(root, "race", "main.go"), "package main\n")
	probe := filepath.Join(root, "database-probe.sh")
	writeExecutable(t, probe, databaseProbeScript(probeLog, databasePath))
	dependent := filepath.Join(root, "dependent.sh")
	writeExecutable(t, dependent,
		"#!/bin/sh\n"+
			"printf 'dependent\\n' >> "+shellQuote(dependentLog)+"\n"+
			"printf '%s\\n' '{\"v\":2,\"type\":\"meta\",\"data\":{\"protocol\":2}}'\n"+
			"printf '%s\\n' '{\"v\":2,\"type\":\"result\",\"data\":{\"status\":\"OK\"}}'\n"+
			"exit 0\n")

	app := &workspace.Project{ID: "/app", Name: "app", Path: "app"}
	race := &workspace.Project{ID: "/race", Name: "race", Path: "race"}
	ws := workspace.NewWorkspace(root, nil, []*workspace.Project{app, race})
	ws.Name = "host-dependent-chain-ws"
	ext := &extension.ExtensionDescription{
		Name:    "@test/chain",
		Version: "1.0.0",
		Path:    filepath.Join(root, "ext"),
		Tasks: map[string]extension.TaskDefinition{
			"probe-task":     {Declares: &extension.TaskDeclaration{}},
			"dependent-task": {Declares: &extension.TaskDeclaration{}},
		},
	}
	newJob := func(project *workspace.Project, name, task, command string) *ScheduledJob {
		commandName, step := jobCommandAndStep(name)
		return &ScheduledJob{
			Project:   project,
			Extension: ext,
			Step:      &extension.PipelineStep{ID: step, Task: task},
			JobDef: &extension.JobDefinition{
				ExtensionName:   "@test/chain",
				Name:            name,
				CommandName:     commandName,
				StepID:          step,
				Command:         command,
				Cwd:             "{projectRoot}",
				Cache:           true,
				FilePatterns:    []string{"main.go"},
				TaskCachePolicy: &extension.TaskCachePolicy{NoOutput: true},
			},
		}
	}
	planned := []*ScheduledJob{
		newJob(app, "test~probe", "probe-task", probe),
		newJob(race, "test~dependent", "dependent-task", dependent),
	}
	planned[1].DependsOn = []string{planned[0].Key()}
	return ws, planned
}

// TestHostDependentResult_ItsDependentIsNotServed is the dependent's half: a
// task whose verdict rests on the host publishes no key, so its dependent
// would key without it and be served, after the producer's inputs changed,
// the entry it stored against the earlier ones. It inherits the dependence
// instead: while the database does not answer, it executes on every run, even
// when an entry sits at the key it computes without the producer's, and once
// only the producer's inputs changed; once it answers, both execute, and the
// next run serves both.
func TestHostDependentResult_ItsDependentIsNotServed(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "a-host-dependent-result-is-never-cached",
		"a-dependent-of-a-host-dependent-result-is-not-served")
	requireShell(t)

	probeLog := filepath.Join(t.TempDir(), "probe-invocations")
	dependentLog := filepath.Join(t.TempDir(), "dependent-invocations")
	databasePath := filepath.Join(t.TempDir(), "database-answers")
	ws, planned := hostDependentChainFixture(t, probeLog, dependentLog, databasePath)
	storeRoot := filepath.Join(t.TempDir(), "store")
	newCache := func() *store.CacheManager {
		return store.NewCacheManager(store.NewLocalStore(storeRoot))
	}
	run := func() (*JobResult, *JobResult) {
		t.Helper()
		result := runSharedScheduler(context.Background(), ws, planned, SchedulerConfig{MaxParallel: 1}, newCache())
		if !result.Success {
			t.Fatalf("run failed: %+v", result.Results)
		}
		return resultOf(t, result, planned, 0), resultOf(t, result, planned, 1)
	}
	runs := func(wantProbe, wantDependent int) {
		t.Helper()
		if got := subprocessRuns(t, probeLog); got != wantProbe {
			t.Fatalf("probe runs = %d, want %d", got, wantProbe)
		}
		if got := subprocessRuns(t, dependentLog); got != wantDependent {
			t.Fatalf("dependent runs = %d, want %d", got, wantDependent)
		}
	}

	// An entry already sits at the key the dependent computes without the
	// probe's: a plan without the probe stores it there.
	alone := *planned[1]
	alone.DependsOn = nil
	seeded := resultOf(t, runSharedScheduler(context.Background(), ws, []*ScheduledJob{&alone}, SchedulerConfig{MaxParallel: 1}, newCache()),
		[]*ScheduledJob{&alone}, 0)
	runs(0, 1)
	if entry, _ := newCache().LookupTaskEntry(seeded.CacheKey); entry == nil {
		t.Fatalf("the seeding run stored no entry at %s", seeded.CacheKey)
	}

	// No database: the dependent inherits the probe's dependence, so it is not
	// served the entry at that key, and stores nothing.
	_, dependent := run()
	runs(1, 2)
	if dependent.CacheKey != seeded.CacheKey {
		t.Fatalf("dependent key = %s, want the seeded %s: the seed must sit where a lookup would read", dependent.CacheKey, seeded.CacheKey)
	}
	if dependent.ReuseKind().CacheHit() {
		t.Fatal("the dependent of a host-dependent result was served the entry at its key")
	}
	if !strings.Contains(dependent.HostDependence, planned[0].Key()) {
		t.Fatalf("dependent host dependence = %q, want it to name %s", dependent.HostDependence, planned[0].Key())
	}

	// Still no database, and only the probe's inputs changed: the dependent's
	// own inputs did not, and it runs again rather than being served.
	writeTestFile(t, filepath.Join(ws.Root, "app", "main.go"), "package main\n\nfunc changed() {}\n")
	_, dependent = run()
	runs(2, 3)
	if dependent.ReuseKind().CacheHit() {
		t.Fatal("the dependent of a host-dependent result was served from the cache")
	}

	// The database answers: both execute, and neither carries a dependence.
	if err := os.WriteFile(databasePath, []byte("up\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	probe, dependent := run()
	runs(3, 4)
	if probe.HostDependence != "" || dependent.HostDependence != "" {
		t.Fatalf("host dependence with the database: probe %q, dependent %q, want none", probe.HostDependence, dependent.HostDependence)
	}

	// Both results are stored, and the next run serves them.
	probe, dependent = run()
	runs(3, 4)
	if !probe.ReuseKind().CacheHit() || !dependent.ReuseKind().CacheHit() {
		t.Fatalf("run after the complete results: probe hit = %v, dependent hit = %v, want both served",
			probe.ReuseKind().CacheHit(), dependent.ReuseKind().CacheHit())
	}
}
