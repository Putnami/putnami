package remotecache

import (
	"io"
	"slices"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	cache "go.putnami.dev/protocol/cache"
	features "go.putnami.dev/protocol/features"
	"go.putnami.dev/protocol/features/spectest"
	protocoljob "go.putnami.dev/protocol/job"
	"go.putnami.dev/tooling/cli/internal/cacheprovider"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
)

// initializedSession returns a session that completed initialize against the
// fake provider, which echoes cache.CapabilityRestoreResultOnly when echo is
// set. The session is the only record of the echo.
func initializedSession(t *testing.T, mode cache.Mode, echo bool) *cacheprovider.Session {
	t.Helper()
	server := newFakeCacheServer()
	if echo {
		server.echoResultOnly()
	}
	reqR, reqW := io.Pipe()
	respR, respW := io.Pipe()
	go func() {
		serveSharedFakeProvider(reqR, respW, server)
		_ = respW.Close()
		_ = reqR.Close()
	}()
	sess := cacheprovider.Connect(reqW, respR)
	t.Cleanup(func() { _ = sess.Close() })
	if _, err := sess.Initialize(t.Context(), &cache.InitializeParams{
		ProtocolVersion: cache.ProviderProtocolVersion,
		BlobExchangeDir: t.TempDir(),
		Mode:            mode,
	}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if got := sess.RestoreResultOnly(); got != echo {
		t.Fatalf("session echo = %v, want %v", got, echo)
	}
	return sess
}

func resultOnlyRemote(t *testing.T, mode cache.Mode, echo bool, dependedOn ...string) *RemoteCache {
	t.Helper()
	waited := map[string]bool{}
	for _, key := range dependedOn {
		waited[key] = true
	}
	return &RemoteCache{
		provider:   &providerRemote{mode: mode, ready: true, session: initializedSession(t, mode, echo)},
		dependedOn: waited,
	}
}

func selectedJob(selected ...string) *jobmodel.ScheduledJob {
	job := matrixJob()
	job.Selection = &protocoljob.Selection{ProjectIDs: selected}
	return job
}

func TestTaskFilesNeeded(t *testing.T) {
	leaf := selectedJob("/other")
	cases := []struct {
		name   string
		remote *RemoteCache
		job    *jobmodel.ScheduledJob
		want   bool
	}{
		{"no remote cache", nil, leaf, true},
		{"provider without the echo", resultOnlyRemote(t, cache.ModeMinimal, false), leaf, true},
		{"plan never negotiated", &RemoteCache{provider: &providerRemote{mode: cache.ModeMinimal, ready: true, session: initializedSession(t, cache.ModeMinimal, true)}}, leaf, true},
		{"provider not started", &RemoteCache{provider: &providerRemote{mode: cache.ModeMinimal}, dependedOn: map[string]bool{}}, leaf, true},
		{"provider not ready", &RemoteCache{provider: &providerRemote{mode: cache.ModeMinimal, session: initializedSession(t, cache.ModeMinimal, true)}, dependedOn: map[string]bool{}}, leaf, true},
		{"full mode", resultOnlyRemote(t, cache.ModeFull, true), leaf, true},
		{"minimal mode, nothing waits", resultOnlyRemote(t, cache.ModeMinimal, true), leaf, false},
		{"minimal mode, a job waits", resultOnlyRemote(t, cache.ModeMinimal, true, leaf.Key()), leaf, true},
		{"toplevel mode, project not selected", resultOnlyRemote(t, cache.ModeToplevel, true), leaf, false},
		{"toplevel mode, project selected", resultOnlyRemote(t, cache.ModeToplevel, true), selectedJob("/" + captureTestProject), true},
		{"toplevel mode, no selection", resultOnlyRemote(t, cache.ModeToplevel, true), matrixJob(), true},
		{"toplevel mode, workspace-once job", resultOnlyRemote(t, cache.ModeToplevel, true), func() *jobmodel.ScheduledJob {
			job := selectedJob("/other")
			job.SelectedProjects = []*workspacemodel.Project{{ID: "/other"}}
			return job
		}(), true},
		{"minimal mode, post-run report", resultOnlyRemote(t, cache.ModeMinimal, true), declaredJob("test~verify", "verify",
			&extensionmodel.TaskDeclaration{Outputs: map[string]extensionmodel.DeclaredOutput{
				"evidence": fileDeclaration(extensionmodel.OutputRootCommandOutput, cachekey.EvidenceFragmentFilename, true),
			}}), true},
		{"minimal mode, policed drift", resultOnlyRemote(t, cache.ModeMinimal, true), func() *jobmodel.ScheduledJob {
			output := dirDeclaration(extensionmodel.OutputRootProject, "client", false)
			output.Drift = extensionmodel.OutputDriftFail
			return declaredJob("generate~client", "client",
				&extensionmodel.TaskDeclaration{Outputs: map[string]extensionmodel.DeclaredOutput{"client": output}})
		}(), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.remote.TaskFilesNeeded(tc.job); got != tc.want {
				t.Fatalf("TaskFilesNeeded = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDeclaresPostRunReport(t *testing.T) {
	commandOutputFile := func(path string) extensionmodel.DeclaredOutput {
		return fileDeclaration(extensionmodel.OutputRootCommandOutput, path, true)
	}
	runTimeFile := extensionmodel.DeclaredOutput{Kind: extensionmodel.OutputKindFile, Root: extensionmodel.OutputRootCommandOutput, PathFrom: "report"}
	cases := map[string]struct {
		output extensionmodel.DeclaredOutput
		want   bool
	}{
		"evidence fragments":            {commandOutputFile(cachekey.EvidenceFragmentFilename), true},
		"withdrawn verification report": {commandOutputFile("putnami-feature-verification.json"), false},
		"criteria projection":           {commandOutputFile(features.SpecCriteriaProjectionFilename), true},
		"command-output run-time file":  {runTimeFile, true},
		"command-output directory":      {dirDeclaration(extensionmodel.OutputRootCommandOutput, "bin", false), false},
		"other command-output file":     {commandOutputFile("package.tgz"), false},
		"report name in the project":    {fileDeclaration(extensionmodel.OutputRootProject, cachekey.EvidenceFragmentFilename, true), false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			job := declaredJob("test~task", "task", &extensionmodel.TaskDeclaration{
				Outputs: map[string]extensionmodel.DeclaredOutput{"out": tc.output},
			})
			if got := declaresPostRunReport(job); got != tc.want {
				t.Fatalf("declaresPostRunReport = %v, want %v", got, tc.want)
			}
		})
	}
	if declaresPostRunReport(declaredJob("test~task", "task", nil)) {
		t.Fatal("a job without a declaration declares no report")
	}
}

// TestNegotiateNamesAKeyResultOnlyOnlyWhenNoJobSharingItReadsTheFiles pins the
// subset rule: a key two planned jobs restore is result-only only when neither
// reads the files.
func TestNegotiateNamesAKeyResultOnlyOnlyWhenNoJobSharingItReadsTheFiles(t *testing.T) {
	remote := resultOnlyRemote(t, cache.ModeMinimal, true, "/proj:reader")
	leaf := matrixJob()
	waited := declaredJob("reader", "reader", &extensionmodel.TaskDeclaration{})
	declared := map[string][]*jobmodel.ScheduledJob{
		"k-leaf":   {leaf},
		"k-shared": {leaf, waited},
		"k-waited": {waited},
	}
	got := remote.resultOnlyKeys([]string{"k-waited", "k-leaf", "k-shared", "k-leaf", "k-legacy"}, declared)
	if want := []string{"k-leaf"}; !slices.Equal(got, want) {
		t.Fatalf("resultOnlyKeys = %v, want %v", got, want)
	}
}

// TestDependedOnJobsCountsOnlyTheEdgesThatReadFiles pins which predecessors
// keep their files: every functional dependency, and a
// serialization predecessor only when the waiter's key reads what it writes,
// it declares an output its dependents read, it shares the waiter's execution,
// or it is not planned. Without key movement every serialization edge counts.
func TestDependedOnJobsCountsOnlyTheEdgesThatReadFiles(t *testing.T) {
	waiterNamed := func(name string) *jobmodel.ScheduledJob {
		return declaredJob(name, name, &extensionmodel.TaskDeclaration{})
	}
	cases := []struct {
		name     string
		arrange  func(task, waiter *jobmodel.ScheduledJob, movement *cachekey.KeyMovement)
		noMoving bool
		want     bool
	}{
		{"a functional dependency", func(task, waiter *jobmodel.ScheduledJob, _ *cachekey.KeyMovement) {
			waiter.DependsOn = []string{task.Key()}
		}, false, true},
		{"order only", func(task, waiter *jobmodel.ScheduledJob, _ *cachekey.KeyMovement) {
			waiter.SerializeAfter = []string{task.Key()}
		}, false, false},
		{"order only, the waiter's key reads the task's writes", func(task, waiter *jobmodel.ScheduledJob, movement *cachekey.KeyMovement) {
			waiter.SerializeAfter = []string{task.Key()}
			movement.Writers[waiter.Key()] = []string{task.Key()}
		}, false, true},
		{"order only, the task's dependents read an output", func(task, waiter *jobmodel.ScheduledJob, _ *cachekey.KeyMovement) {
			waiter.SerializeAfter = []string{task.Key()}
			gen := task.Extension.Tasks["emit"].Declares.Outputs["gen"]
			gen.ReadByDependents = true
			task.Extension.Tasks["emit"].Declares.Outputs["gen"] = gen
		}, false, true},
		{"order only, one shared execution", func(task, waiter *jobmodel.ScheduledJob, _ *cachekey.KeyMovement) {
			waiter.SerializeAfter = []string{task.Key()}
			task.SharedExecutionID, waiter.SharedExecutionID = "shared", "shared"
		}, false, true},
		{"order only, no key movement", func(task, waiter *jobmodel.ScheduledJob, _ *cachekey.KeyMovement) {
			waiter.SerializeAfter = []string{task.Key()}
		}, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task, waiter := matrixJob(), waiterNamed("build~infra")
			movement := &cachekey.KeyMovement{Writers: map[string][]string{}, Moving: map[string]bool{}}
			tc.arrange(task, waiter, movement)
			if tc.noMoving {
				movement = nil
			}
			got := dependedOnJobs([]*jobmodel.ScheduledJob{task, waiter}, movement)
			if got[task.Key()] != tc.want {
				t.Fatalf("task files needed = %v, want %v", got[task.Key()], tc.want)
			}
		})
	}
	t.Run("an unplanned predecessor", func(t *testing.T) {
		waiter := waiterNamed("build~infra")
		waiter.SerializeAfter = []string{"/elsewhere:build~compile"}
		movement := &cachekey.KeyMovement{Writers: map[string][]string{}, Moving: map[string]bool{}}
		if got := dependedOnJobs([]*jobmodel.ScheduledJob{waiter}, movement); !got["/elsewhere:build~compile"] {
			t.Fatal("an unplanned serialization predecessor lost its files")
		}
	})
}

// TestAStepDependencyLeavesTheCompileResultOnly pins the clientgen half of a
// step dependency in a minimal session. The plan has the shape the planner
// builds for a Go app whose clientgen depends on build~generate and
// build~describe (planner
// TestPlan_StepDependencyReadsOneStepAndRunsAfterTheCommand): each generator
// depends on generate and describe and is ordered after compile and infra, the
// build's leaves, by order-only edges; infra is ordered after compile the same
// way. No job reads the files of compile or infra, so their hits are
// result-only, while describe, which the generators read, keeps its files. With
// the bare build dependency, the generators depend on the compile leaf and it
// keeps its files.
func TestAStepDependencyLeavesTheCompileResultOnly(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "failure-replay-cache", "a-hit-no-job-waits-for-moves-no-bytes")
	keys := func(jobs []*jobmodel.ScheduledJob) []string {
		out := make([]string, 0, len(jobs))
		for _, job := range jobs {
			out = append(out, job.Key())
		}
		return out
	}
	step := func(name string, dependsOn, after []*jobmodel.ScheduledJob) *jobmodel.ScheduledJob {
		job := declaredJob(name, name, &extensionmodel.TaskDeclaration{})
		job.DependsOn = keys(dependsOn)
		if len(after) > 0 {
			job.SerializeAfter = keys(after)
		}
		return job
	}
	type build struct{ generate, describe, compile, infra *jobmodel.ScheduledJob }
	plan := func(generatorsWaitFor func(build) (reads, after []*jobmodel.ScheduledJob)) (build, *RemoteCache) {
		var b build
		b.generate = step("build~generate", nil, nil)
		b.describe = step("build~describe", []*jobmodel.ScheduledJob{b.generate}, nil)
		b.compile = step("build~compile", []*jobmodel.ScheduledJob{b.describe}, nil)
		b.infra = step("build~infra", []*jobmodel.ScheduledJob{b.generate, b.describe}, []*jobmodel.ScheduledJob{b.compile})
		reads, after := generatorsWaitFor(b)
		planned := []*jobmodel.ScheduledJob{b.generate, b.describe, b.compile, b.infra,
			step("clientgen~generate-go", reads, after), step("clientgen~generate-ts", reads, after)}
		movement := &cachekey.KeyMovement{Writers: map[string][]string{}, Moving: map[string]bool{}}
		remote := resultOnlyRemote(t, cache.ModeMinimal, true)
		remote.dependedOn = dependedOnJobs(planned, movement)
		return b, remote
	}

	b, remote := plan(func(b build) (reads, after []*jobmodel.ScheduledJob) {
		return []*jobmodel.ScheduledJob{b.describe, b.generate}, []*jobmodel.ScheduledJob{b.compile, b.infra}
	})
	if remote.TaskFilesNeeded(b.compile) {
		t.Error("TaskFilesNeeded(compile) = true, want false: no job reads the compile's files")
	}
	if remote.TaskFilesNeeded(b.infra) {
		t.Error("TaskFilesNeeded(infra) = true, want false: the generators are only ordered after infra")
	}
	if !remote.TaskFilesNeeded(b.describe) {
		t.Error("TaskFilesNeeded(describe) = false, want true: the generators read the contract describe writes")
	}

	b, remote = plan(func(b build) (reads, after []*jobmodel.ScheduledJob) {
		return []*jobmodel.ScheduledJob{b.compile, b.infra}, nil
	})
	if !remote.TaskFilesNeeded(b.compile) {
		t.Error("TaskFilesNeeded(compile) = false with the generators depending on the build leaves, want true")
	}
}
