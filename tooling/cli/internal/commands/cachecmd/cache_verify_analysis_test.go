package cachecmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	"go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/store"
)

func TestAnalyzeRejectsVolatileCapturedBytes(t *testing.T) {
	fixture := newVerificationFixture(t, "stable-key", "stable-key", "first", "second")
	report := analyze([]string{"build"}, fixture.first, fixture.second, fixture.hit)

	assertFinding(t, report, "double-run-artifact", "error")
}

func TestAnalyzeIgnoresEphemeralBytesInCapturedDirectory(t *testing.T) {
	fixture := newGeneratedDirectoryVerificationFixture(t)
	report := analyze([]string{"build"}, fixture.first, fixture.second, fixture.hit)

	if report.Status != "passed" || report.Summary.Blocking != 0 {
		t.Fatalf("report = %+v, want the volatile version stamp to be ignored", report)
	}
}

func TestAnalyzeRejectsCacheHitTreeDrift(t *testing.T) {
	fixture := newVerificationFixture(t, "stable-key", "stable-key", "same", "same")
	fixture.hit.Trees[fixture.project.ID][".gen/out.txt"] = "restore-poison"
	report := analyze([]string{"build"}, fixture.first, fixture.second, fixture.hit)

	assertFinding(t, report, "hit-live", "error")
}

func TestAnalyzeRejectsUndeclaredWriters(t *testing.T) {
	fixture := newVerificationFixture(t, "stable-key", "stable-key", "same", "same")
	fixture.first.Results[fixture.job.Key()].VerificationWrites = []string{"rogue.txt"}
	report := analyze([]string{"build"}, fixture.first, fixture.second, fixture.hit)

	assertFinding(t, report, "write-closure", "error")
}

func TestAnalyzeReportsAmbientKeyDriftWithoutBlocking(t *testing.T) {
	fixture := newVerificationFixture(t, "ambient-a", "ambient-b", "same", "same")
	fixture.job.JobDef.TaskCachePolicy.Key = &extensionmodel.TaskCacheKey{Env: []string{"CLOCK"}}
	report := analyze([]string{"build"}, fixture.first, fixture.second, fixture.hit)

	assertFinding(t, report, "double-run-key", "info")
	if report.Status != "passed" || report.Summary.Blocking != 0 {
		t.Fatalf("ambient report = %+v, want a non-blocking pass", report)
	}
}

func TestAnalyzeRejectsUnclassifiedGeneratedPaths(t *testing.T) {
	fixture := newVerificationFixture(t, "stable-key", "stable-key", "same", "same")
	fixture.first.Trees[fixture.project.ID][".gen/mystery.txt"] = "same"
	fixture.hit.Trees[fixture.project.ID][".gen/mystery.txt"] = "same"
	report := analyze([]string{"build"}, fixture.first, fixture.second, fixture.hit)

	assertFinding(t, report, "gen-classification", "error")
}

// A source-bound task stores each run's entry at its cache key bound to the
// source binding that run was stamped with. The double-run comparison reads
// each entry there; a run whose stamp named no binding stored nothing, and
// reads as unpublished.
func TestAnalyzeReadsASourceBoundEntryAtItsStampedBinding(t *testing.T) {
	const binding = "source-v1:sha256:tree"
	// The entries at the plain key differ, so reading them there would report
	// a double-run artifact change.
	fixture := newVerificationFixture(t, "stable-key", "stable-key", "first", "second")
	fixture.job.JobDef.TaskCachePolicy.SourceBound = true
	ingestVerificationEntry(t, fixture.first.StoreRoot, cachekey.SourceBoundEntryKey("stable-key", binding), "same")
	ingestVerificationEntry(t, fixture.second.StoreRoot, cachekey.SourceBoundEntryKey("stable-key", binding), "same")
	for _, run := range []Run{fixture.first, fixture.second} {
		result := run.Results[fixture.job.Key()]
		result.SourceBinding, result.SourceBindingStamped = binding, true
	}
	report := analyze([]string{"build"}, fixture.first, fixture.second, fixture.hit)
	if report.Status != "passed" || report.Summary.Blocking != 0 {
		t.Fatalf("report = %+v, want each run's entry read at its stamped binding", report)
	}

	fixture.second.Results[fixture.job.Key()].SourceBindingStamped = false
	report = analyze([]string{"build"}, fixture.first, fixture.second, fixture.hit)
	assertFinding(t, report, "double-run-artifact", "error")
}

func TestWriteAllowedResolvesProjectAndWorkspaceOutputRoots(t *testing.T) {
	job := &jobs.ScheduledJob{Project: &workspacemodel.Project{ID: "/app", Path: "apps/app"}}
	contract := cachekey.VerificationContract{Outputs: []cachekey.VerificationOutput{
		{Root: extensionmodel.OutputRootProject, Path: ".gen/client/**"},
		{Root: extensionmodel.OutputRootWorkspace, Path: "shared/report.json"},
	}}
	tests := []struct {
		path string
		want bool
	}{
		{path: "apps/app/.gen/client/index.ts", want: true},
		{path: "shared/report.json", want: true},
		{path: "apps/other/.gen/client/index.ts", want: false},
	}
	for _, testCase := range tests {
		if got := writeAllowed(job, contract, []cachekey.VerificationContract{contract}, testCase.path, overrides{}); got != testCase.want {
			t.Errorf("writeAllowed(%q) = %v, want %v", testCase.path, got, testCase.want)
		}
	}
}

// A task that names the files it rewrites in place may write those, and only
// those: the license is its own declaration, not a sibling's.
func TestWriteAllowedHonorsTheDeclaredRewrites(t *testing.T) {
	job := &jobs.ScheduledJob{Project: &workspacemodel.Project{ID: "/app", Path: "apps/app"}}
	tidy := cachekey.VerificationContract{Rewrites: []string{"go.mod", "go.sum"}}
	sibling := cachekey.VerificationContract{}
	if !writeAllowed(job, tidy, []cachekey.VerificationContract{tidy}, "apps/app/go.mod", overrides{}) {
		t.Error("a write of a declared rewritten file must be allowed")
	}
	if writeAllowed(job, tidy, []cachekey.VerificationContract{tidy}, "apps/app/main.go", overrides{}) {
		t.Error("a write of a file the task does not declare it rewrites must fail")
	}
	if writeAllowed(job, sibling, []cachekey.VerificationContract{sibling, tidy}, "apps/app/go.mod", overrides{}) {
		t.Error("a sibling's rewrites must not license another task's write")
	}
}

// TestWriteAllowedHonorsProjectLevelOwnership pins a write-ownership fix: write ownership
// is the PROJECT's declared output surface, matching the one-owner-per-output
// model the manifests declare (build-generate owns <project>/.gen whole while
// build-describe's staging and config-extract's fallback write inside it and
// declare nothing). Scoring a task against only its own outputs made this check
// fail by construction on every Go project.
func TestWriteAllowedHonorsProjectLevelOwnership(t *testing.T) {
	job := &jobs.ScheduledJob{Project: &workspacemodel.Project{ID: "/app", Path: "apps/app"}}
	// The writer declares nothing, exactly like build~describe's staging write.
	writer := cachekey.VerificationContract{}
	owner := cachekey.VerificationContract{Outputs: []cachekey.VerificationOutput{
		{Root: extensionmodel.OutputRootProject, Path: ".gen"},
	}}
	projectContracts := []cachekey.VerificationContract{writer, owner}

	if !writeAllowed(job, writer, projectContracts, "apps/app/.gen/schema/capabilities.json", overrides{}) {
		t.Error("a write into the sibling-owned .gen subtree must be allowed")
	}
	// The check still has teeth: outside every declared output of the project.
	if writeAllowed(job, writer, projectContracts, "apps/app/rogue.txt", overrides{}) {
		t.Error("a write outside the project's declared surface must still fail")
	}
	// And ownership does not cross project boundaries.
	if writeAllowed(job, writer, projectContracts, "apps/other/.gen/x.json", overrides{}) {
		t.Error("another project's tree must never be covered by this project's owners")
	}
}

type verificationFixture struct {
	job     *jobs.ScheduledJob
	project *workspacemodel.Project
	first   Run
	second  Run
	hit     Run
}

func newVerificationFixture(t *testing.T, firstKey, secondKey, firstBytes, secondBytes string) verificationFixture {
	t.Helper()
	project := &workspacemodel.Project{ID: "/app", Name: "app", Path: "."}
	job := &jobs.ScheduledJob{
		Project: project,
		Extension: &extensionmodel.ExtensionDescription{Name: "@test/cache-verify", Tasks: map[string]extensionmodel.TaskDefinition{
			"emit": {Declares: &extensionmodel.TaskDeclaration{Outputs: map[string]extensionmodel.DeclaredOutput{
				"generated": {Kind: extensionmodel.OutputKindFile, Root: extensionmodel.OutputRootProject, Path: ".gen/out.txt"},
			}}},
		}},
		JobDef: &extensionmodel.JobDefinition{
			Name: "build~emit", Cache: true,
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{Deterministic: true},
		},
		Step: &extensionmodel.PipelineStep{Task: "emit"},
	}
	ws := workspacemodel.NewWorkspace(t.TempDir(), nil, []*workspacemodel.Project{project})
	firstStore, secondStore := t.TempDir(), t.TempDir()
	ingestVerificationEntry(t, firstStore, firstKey, firstBytes)
	ingestVerificationEntry(t, secondStore, secondKey, secondBytes)

	firstResult := &jobs.JobResult{Status: "success", CacheKey: firstKey}
	secondResult := &jobs.JobResult{Status: "success", CacheKey: secondKey}
	hitResult := &jobs.JobResult{Status: "success", CacheKey: firstKey, Reuse: jobs.ReuseLocalCache}
	tree := Tree{".gen/out.txt": "stable"}
	return verificationFixture{
		job: job, project: project,
		first: Run{Workspace: ws, Plan: []*jobs.ScheduledJob{job}, Results: map[string]*jobs.JobResult{job.Key(): firstResult},
			Trees: map[string]Tree{project.ID: cloneTree(tree)}, StoreRoot: firstStore},
		second: Run{Workspace: ws, Plan: []*jobs.ScheduledJob{job}, Results: map[string]*jobs.JobResult{job.Key(): secondResult},
			Trees: map[string]Tree{project.ID: cloneTree(tree)}, StoreRoot: secondStore},
		hit: Run{Workspace: ws, Plan: []*jobs.ScheduledJob{job}, Results: map[string]*jobs.JobResult{job.Key(): hitResult},
			Trees: map[string]Tree{project.ID: cloneTree(tree)}, StoreRoot: firstStore},
	}
}

func newGeneratedDirectoryVerificationFixture(t *testing.T) verificationFixture {
	t.Helper()
	project := &workspacemodel.Project{ID: "/app", Name: "app", Path: "."}
	job := &jobs.ScheduledJob{
		Project: project,
		Extension: &extensionmodel.ExtensionDescription{Name: "@test/cache-verify", Tasks: map[string]extensionmodel.TaskDefinition{
			"emit": {Declares: &extensionmodel.TaskDeclaration{Outputs: map[string]extensionmodel.DeclaredOutput{
				"generated": {Kind: extensionmodel.OutputKindDirectory, Root: extensionmodel.OutputRootProject, Path: ".gen"},
			}}},
		}},
		JobDef: &extensionmodel.JobDefinition{
			Name: "build~emit", Cache: true,
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{Deterministic: true},
		},
		Step: &extensionmodel.PipelineStep{Task: "emit"},
	}
	ws := workspacemodel.NewWorkspace(t.TempDir(), nil, []*workspacemodel.Project{project})
	firstStore, secondStore := t.TempDir(), t.TempDir()
	ingestVerificationDirectoryEntry(t, firstStore, "stable-key", map[string]string{
		"out.txt": "stable", "version.json": "first build time",
	})
	ingestVerificationDirectoryEntry(t, secondStore, "stable-key", map[string]string{
		"out.txt": "stable", "version.json": "second build time",
	})

	firstResult := &jobs.JobResult{Status: "success", CacheKey: "stable-key"}
	secondResult := &jobs.JobResult{Status: "success", CacheKey: "stable-key"}
	hitResult := &jobs.JobResult{Status: "success", CacheKey: "stable-key", Reuse: jobs.ReuseLocalCache}
	tree := Tree{".gen/out.txt": "stable", ".gen/version.json": "first"}
	return verificationFixture{
		job: job, project: project,
		first: Run{Workspace: ws, Plan: []*jobs.ScheduledJob{job}, Results: map[string]*jobs.JobResult{job.Key(): firstResult},
			Trees: map[string]Tree{project.ID: cloneTree(tree)}, StoreRoot: firstStore},
		second: Run{Workspace: ws, Plan: []*jobs.ScheduledJob{job}, Results: map[string]*jobs.JobResult{job.Key(): secondResult},
			Trees: map[string]Tree{project.ID: cloneTree(tree)}, StoreRoot: secondStore},
		hit: Run{Workspace: ws, Plan: []*jobs.ScheduledJob{job}, Results: map[string]*jobs.JobResult{job.Key(): hitResult},
			Trees: map[string]Tree{project.ID: cloneTree(tree)}, StoreRoot: firstStore},
	}
}

func ingestVerificationEntry(t *testing.T, storeRoot, key, contents string) {
	t.Helper()
	staging := t.TempDir()
	output := store.DeclaredEntryOutput{
		ID: "generated", Kind: extensionmodel.OutputKindFile, Root: extensionmodel.OutputRootProject, Path: ".gen/out.txt",
	}
	filename := store.TaskStagingPath(staging, output)
	if err := os.MkdirAll(filepath.Dir(filename), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := store.NewLocalStore(storeRoot).IngestTaskEntry(staging, store.TaskEntrySpec{
		Key: key, Result: &store.EntryResult{Status: "success"}, Outputs: []store.DeclaredEntryOutput{output},
	})
	if err != nil {
		t.Fatalf("ingest verification entry: %v", err)
	}
}

func ingestVerificationDirectoryEntry(t *testing.T, storeRoot, key string, files map[string]string) {
	t.Helper()
	staging := t.TempDir()
	output := store.DeclaredEntryOutput{
		ID: "generated", Kind: extensionmodel.OutputKindDirectory, Root: extensionmodel.OutputRootProject, Path: ".gen",
	}
	for name, contents := range files {
		filename := filepath.Join(store.TaskStagingPath(staging, output), filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(filename), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, err := store.NewLocalStore(storeRoot).IngestTaskEntry(staging, store.TaskEntrySpec{
		Key: key, Result: &store.EntryResult{Status: "success"}, Outputs: []store.DeclaredEntryOutput{output},
	})
	if err != nil {
		t.Fatalf("ingest verification directory entry: %v", err)
	}
}

func assertFinding(t *testing.T, report Report, check, severity string) {
	t.Helper()
	for _, finding := range report.Findings {
		if finding.Check == check && finding.Severity == severity {
			return
		}
	}
	t.Fatalf("findings = %+v, want %s/%s", report.Findings, check, severity)
}

func cloneTree(tree Tree) Tree {
	result := make(Tree, len(tree))
	for item, digest := range tree {
		result[item] = digest
	}
	return result
}

// TestFailedTaskSuffixNamesFailingTasks pins a diagnostic fix: an aborted
// verification run must say which tasks failed and why, instead of leaving a
// bare exit code that reads like a determinism bug when the cause is an
// ordinary build failure in a throwaway worktree.
func TestFailedTaskSuffixNamesFailingTasks(t *testing.T) {
	if got := failedTaskSuffix(map[string]*jobs.JobResult{
		"/app:build~compile": {Status: "success"},
	}); got != "" {
		t.Errorf("suffix = %q, want empty when nothing failed", got)
	}

	got := failedTaskSuffix(map[string]*jobs.JobResult{
		"/app:build~compile": {Status: "failed", Error: &jobs.JobError{Message: "undefined: foo"}},
		"/app:test~unit":     {Status: "failed"},
		"/app:lint~check":    {Status: "success"},
	})
	for _, want := range []string{"/app:build~compile", "undefined: foo", "/app:test~unit"} {
		if !strings.Contains(got, want) {
			t.Errorf("suffix = %q, want it to mention %q", got, want)
		}
	}
	if strings.Contains(got, "lint~check") {
		t.Errorf("suffix = %q, want successful tasks omitted", got)
	}

	many := map[string]*jobs.JobResult{}
	for _, key := range []string{"a", "b", "c", "d", "e"} {
		many["/app:"+key] = &jobs.JobResult{Status: "failed"}
	}
	if suffix := failedTaskSuffix(many); !strings.Contains(suffix, "+2 more failed task(s)") {
		t.Errorf("suffix = %q, want the list bounded with a remainder count", suffix)
	}
}
