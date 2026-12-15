package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	cache "go.putnami.dev/protocol/cache"
	distribution "go.putnami.dev/protocol/distribution"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/runcredential"
	"go.putnami.dev/tooling/cli/internal/store"
)

// stoppedStep returns the one result the session of an early stop holds,
// failing unless the run recorded a session whose only step is key.
func stoppedStep(t *testing.T, result SessionResult, key string) *jobmodel.JobResult {
	t.Helper()
	if result.Session == nil {
		t.Fatalf("the stopped run recorded no session")
	}
	if len(result.Results) != 1 || result.Results[key] == nil {
		keys := make([]string, 0, len(result.Results))
		for k := range result.Results {
			keys = append(keys, k)
		}
		t.Fatalf("the session holds %v, want the one step %s", keys, key)
	}
	step := result.Results[key]
	if step.Status != "failed" || step.Error == nil {
		t.Fatalf("%s = %+v, want a failure", key, step)
	}
	if step.CacheKey != "" || step.Execution != nil {
		t.Errorf("%s keyed %q or ran a process: an early stop executes nothing", key, step.CacheKey)
	}
	return step
}

// A channel whose head no longer matches its canonical bytes stops the
// release-set preparation; under machine output the run still records a
// session whose failed coordinator carries the refusal the run wrote on
// stderr, and keeps its exit code.
func TestRun_AReleaseSetResolveFailureReportsAFailedCoordinator(t *testing.T) {
	spectest.Proves(t, "cli/early-exit-session", "a-run-that-stops-before-its-session-reports-it",
		"a-release-set-resolve-failure-reports-a-failed-coordinator")
	root, req := releaseSetSessionFixture(t)
	useUnchangedReleaseSetHead(t, root, req)
	path := os.Getenv(releaseSetFixtureHeadEnv)
	data, err := os.ReadFile(path) //nolint:gosec // the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	var head distribution.ChannelHead
	if err := json.Unmarshal(data, &head); err != nil {
		t.Fatal(err)
	}
	other := strings.Repeat("0", 64)
	head.Ref = distribution.ReleaseSetRef{ID: "rs_" + other, Digest: "sha256:" + other}
	tampered, err := json.Marshal(head)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	req.Global.Plan, req.Global.Output = false, "jsonl"

	var result SessionResult
	stderr := captureStderr(t, func() { result, err = New().Run(context.Background(), req, discardEvents{}) })
	if err != nil || result.ExitCode == ExitSuccess {
		t.Fatalf("a run over a tampered head = exit %d, err %v, want a failure", result.ExitCode, err)
	}
	const cause = "head ref does not match canonical release-set bytes"
	if !strings.Contains(stderr, cause) {
		t.Fatalf("stderr = %q, want the refusal", stderr)
	}
	step := stoppedStep(t, result, "putnami:publish~release-set")
	if !strings.Contains(step.Error.Message, cause) {
		t.Errorf("the coordinator failed with %q, want the refusal on stderr", step.Error.Message)
	}

	// A provider that cannot serve fails the coordinator with its own message.
	t.Setenv(releaseSetFixtureFailEnv, "not authenticated; run putnami cloud login")
	stderr = captureStderr(t, func() { result, err = New().Run(context.Background(), req, discardEvents{}) })
	if err != nil || result.ExitCode == ExitSuccess {
		t.Fatalf("a run over a failing provider = exit %d, err %v, want a failure", result.ExitCode, err)
	}
	step = stoppedStep(t, result, "putnami:publish~release-set")
	if !strings.Contains(step.Error.Message, "not authenticated") || !strings.Contains(stderr, "not authenticated") {
		t.Errorf("the coordinator failed with %q and stderr %q, want the provider's message", step.Error.Message, stderr)
	}
}

// A selection that names no project stops the run at planning; under
// machine output the run records a session whose failed <command>~plan step
// of kind plan carries exactly what the stage wrote on stderr, with the exit
// code the stop had. The run's stderr is the one a text run without a
// reporter writes, byte for byte.
func TestRun_AStopBeforeExecutionReportsAFailedPlanStep(t *testing.T) {
	spectest.Proves(t, "cli/early-exit-session", "a-run-that-stops-before-its-session-reports-it",
		"a-stop-before-execution-reports-a-failed-plan-step")
	_, req := releaseSetSessionFixture(t)
	req.Commands, req.CommandParams = []string{"lint"}, nil
	req.Global = GlobalFlags{Projects: "@fixture/no-such-project"}
	var text SessionResult
	textErr := captureStderr(t, func() { text, _ = New().Run(context.Background(), req, discardEvents{}) })

	req.Global.Output = "jsonl"
	var result SessionResult
	var err error
	stderr := captureStderr(t, func() { result, err = New().Run(context.Background(), req, discardEvents{}) })
	if result.ExitCode == ExitSuccess || result.ExitCode != text.ExitCode {
		t.Fatalf("a selection of no project = exit %d, err %v, want the text run's failure %d", result.ExitCode, err, text.ExitCode)
	}
	if stderr != textErr {
		t.Errorf("stderr moved: got %q, want the text run's %q", stderr, textErr)
	}
	step := stoppedStep(t, result, "putnami:lint~plan")
	if !strings.HasPrefix(step.Error.Message, "putnami: no project matched") ||
		!strings.Contains(stderr, step.Error.Message+"\n") {
		t.Errorf("the plan step failed with %q, want exactly the stage's stderr line in %q", step.Error.Message, stderr)
	}
	for _, job := range result.Plan {
		if job.Key() == "putnami:lint~plan" && job.JobDef.Kind != earlyStopPlanKind {
			t.Errorf("the plan step is of kind %q, want %q", job.JobDef.Kind, earlyStopPlanKind)
		}
	}
}

// A text run with no session reporter stops as it did: no session.
func TestRun_ATextRunWithoutAReporterRecordsNoSessionWhenItStops(t *testing.T) {
	spectest.Proves(t, "cli/early-exit-session", "a-run-that-stops-before-its-session-reports-it",
		"a-text-run-without-a-reporter-records-no-session")
	_, req := releaseSetSessionFixture(t)
	req.Commands, req.CommandParams = []string{"lint"}, nil
	req.Global = GlobalFlags{Projects: "@fixture/no-such-project"}

	var result SessionResult
	captureStderr(t, func() { result, _ = New().Run(context.Background(), req, discardEvents{}) })
	if result.ExitCode == ExitSuccess {
		t.Fatalf("a selection of no project = exit %d, want a failure", result.ExitCode)
	}
	if result.Session != nil || len(result.Results) != 0 {
		t.Errorf("a text run without a reporter recorded a session with %d results", len(result.Results))
	}
}

// stopMessage runs req with machine output and returns the step its stop
// session holds, the run's stderr and its exit code.
func stopMessage(t *testing.T, req Request, key string) (*jobmodel.JobResult, string, int) {
	t.Helper()
	var result SessionResult
	stderr := captureStderr(t, func() { result, _ = New().Run(context.Background(), req, discardEvents{}) })
	step := stoppedStep(t, result, key)
	if !strings.Contains(stderr, step.Error.Message+"\n") {
		t.Errorf("the step failed with %q, want exactly a line of stderr %q", step.Error.Message, stderr)
	}
	return step, stderr, result.ExitCode
}

// A --serve-env run whose plan holds no serve step is refused before it
// executes; under machine output the refusal is the plan step's message.
func TestRun_ARefusedServeEnvironmentReportsAFailedPlanStep(t *testing.T) {
	spectest.Proves(t, "cli/early-exit-session", "a-run-that-stops-before-its-session-reports-it",
		"a-stop-before-execution-reports-a-failed-plan-step")
	_, req := releaseSetSessionFixture(t)
	req.Commands, req.CommandParams = []string{"lint"}, nil
	req.Global = GlobalFlags{Projects: "@fixture/lib", Output: "jsonl", ServeEnv: "-"}
	req.ServeProcessEnv = []string{"PORT=0"}
	step, _, code := stopMessage(t, req, "putnami:lint~plan")
	if code != ExitUsage || !strings.HasPrefix(step.Error.Message, "putnami: --serve-env needs a serve-workload step") {
		t.Errorf("exit %d with %q, want the serve refusal with exit %d", code, step.Error.Message, ExitUsage)
	}
}

// A scratch lease the run cannot take stops it before it executes; the stop
// session takes no lease, so the refusal is still its plan step's message.
func TestRun_AScratchLeaseFailureReportsAFailedPlanStep(t *testing.T) {
	spectest.Proves(t, "cli/early-exit-session", "a-run-that-stops-before-its-session-reports-it",
		"a-stop-before-execution-reports-a-failed-plan-step")
	root, req := releaseSetSessionFixture(t)
	if err := os.MkdirAll(filepath.Join(root, ".putnami", "cache.lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	req.Commands, req.CommandParams = []string{"lint"}, nil
	req.Global = GlobalFlags{Projects: "@fixture/lib", Output: "jsonl"}
	step, _, code := stopMessage(t, req, "putnami:lint~plan")
	if code != ExitError || !strings.Contains(step.Error.Message, "scratch lease") {
		t.Errorf("exit %d with %q, want the lease failure with exit %d", code, step.Error.Message, ExitError)
	}
}

// A hosted run whose cache provider cannot start stops before it executes;
// the stop session reads no cache, so the refusal is still its plan step's
// message, with the exit code the stop had.
func TestExecute_AHostedRemoteCacheFailureReportsAFailedPlanStep(t *testing.T) {
	spectest.Proves(t, "cli/early-exit-session", "a-run-that-stops-before-its-session-reports-it",
		"a-stop-before-execution-reports-a-failed-plan-step")
	wsRoot := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	discovered := &extension.DiscoveryResult{Extensions: []*extensionmodel.ExtensionDescription{{
		Name:     custodyProviderName,
		Version:  "0.1.0",
		Path:     t.TempDir(),
		Commands: map[string]string{cache.ProviderCommandName: "serve"},
		Jobs: map[string]*extensionmodel.JobDefinition{cache.ProviderCommandName: {
			ExtensionName: custodyProviderName, Name: cache.ProviderCommandName, Command: executable,
		}},
	}}}
	ws := workspacemodel.NewWorkspace(wsRoot, nil, nil)
	cm := scheduler.NewRunCacheManager(store.ResolveStoreRoot(wsRoot), "")
	t.Cleanup(runcredential.SetForTest("prc_engine_early_exit"))
	runcredential.MarkRepositoryCodeStarted("hook hooks.commands.build.before")
	req := &Request{WorkspaceRoot: wsRoot, Commands: []string{"build"}, stageOut: os.Stderr,
		storeRoot: &store.RunStoreRoot{}, orchestration: scheduler.NewOrchestrationClock(),
		Global: GlobalFlags{CacheTrust: string(store.CacheTrustAny), Output: "jsonl"}}

	var result SessionResult
	stderr := captureStderr(t, func() {
		result = New().execute(context.Background(), req, ws, nil, discovered, nil, cm, discardEvents{})
	})
	step := stoppedStep(t, result, "putnami:build~plan")
	if result.ExitCode != ExitError || !strings.Contains(stderr, step.Error.Message+"\n") ||
		!strings.Contains(step.Error.Message, "hook hooks.commands.build.before") {
		t.Errorf("exit %d with %q and stderr %q, want the provider refusal with exit %d", result.ExitCode, step.Error.Message, stderr, ExitError)
	}
}
