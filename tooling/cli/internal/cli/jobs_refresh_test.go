package cli

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/engine"
)

const driftRefreshRequirement = "generated-output-drift"

// driftFailure is a task that failed on the drift of the output at file.
func driftFailure(file string) *jobmodel.JobResult {
	return &jobmodel.JobResult{
		Status: string(jobmodel.TaskStatusFailed),
		Error:  &jobmodel.JobError{Code: extensionmodel.OutputDriftDiagnosticCode, Message: "drift"},
		Events: []jobmodel.RawJobEvent{{
			Type: jobmodel.EventTypeDiagnostic,
			Data: map[string]any{"code": extensionmodel.OutputDriftDiagnosticCode, "file": file},
		}},
	}
}

func failedRun(results map[string]*jobmodel.JobResult) engine.SessionResult {
	return engine.SessionResult{ExitCode: engine.ExitError, Session: &jobmodel.SessionResult{}, Results: results}
}

// stubDriftRefresh records the second run instead of running the engine.
func stubDriftRefresh(code int) (engineRun, *[]engine.Request) {
	runs := &[]engine.Request{}
	return func(_ context.Context, req engine.Request, _ engine.EventSink) (engine.SessionResult, error) {
		*runs = append(*runs, req)
		return engine.SessionResult{ExitCode: code}, nil
	}, runs
}

func TestARunThatStopsOnlyOnDriftRunsAgainOnce(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", driftRefreshRequirement, "a-run-that-stops-only-on-drift-runs-again-once")
	run, runs := stubDriftRefresh(engine.ExitSuccess)
	parsed := &ParsedArgs{Commands: []string{"build"}, Global: GlobalFlags{Output: "text"}}
	first := failedRun(map[string]*jobmodel.JobResult{
		"app:build~generate":     driftFailure("app/schema/openapi.json"),
		"app:build~types":        {Status: string(jobmodel.TaskStatusCanceled)},
		"client:client-generate": {Status: string(jobmodel.TaskStatusSuccess)},
	})
	req := terminalRequest(parsed, &wsproto.Config{}, t.TempDir(), nil, false)
	req.ServeProcessEnv = []string{"KEY=value"}
	code, ok := runAgainOnDrift(context.Background(), parsed, req, t.TempDir(), first, nil, false, false, run)
	if !ok || code != engine.ExitSuccess {
		t.Fatalf("runAgainOnDrift = %d, %v; want the second run's success", code, ok)
	}
	if len(*runs) != 1 {
		t.Fatalf("second runs = %d, want exactly 1", len(*runs))
	}
	again := (*runs)[0]
	if again.ServeProcessEnv == nil {
		t.Fatal("the second run dropped the first request's serve environment")
	}
	if strings.Join(again.Commands, ",") != "build" || again.Observer != nil {
		t.Fatalf("second run = commands %v, observer %v; want the same commands and no second telemetry session", again.Commands, again.Observer)
	}

	// The second run's verdict is the command's: a second drift fails it, and
	// nothing runs a third time.
	run, runs = stubDriftRefresh(engine.ExitError)
	code, ok = runAgainOnDrift(context.Background(), parsed, terminalRequest(parsed, &wsproto.Config{}, t.TempDir(), nil, false), t.TempDir(), first, nil, false, false, run)
	if !ok || code != engine.ExitError || len(*runs) != 1 {
		t.Fatalf("runAgainOnDrift = %d, %v, %d runs; want the second run's failure, run once", code, ok, len(*runs))
	}
}

func TestCIAHostedRunAndFailOnDriftKeepTheFailure(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", driftRefreshRequirement, "ci-a-hosted-run-and-fail-on-drift-keep-the-failure")
	first := failedRun(map[string]*jobmodel.JobResult{"app:build~generate": driftFailure("app/schema/openapi.json")})
	for _, test := range []struct {
		name   string
		ci     bool
		global GlobalFlags
	}{
		{name: "CI or a hosted run", ci: true},
		{name: "--fail-on-drift", global: GlobalFlags{FailOnDrift: true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			run, runs := stubDriftRefresh(engine.ExitSuccess)
			parsed := &ParsedArgs{Commands: []string{"build"}, Global: test.global}
			if _, ok := runAgainOnDrift(context.Background(), parsed, terminalRequest(parsed, &wsproto.Config{}, t.TempDir(), nil, false), t.TempDir(), first, nil, test.ci, false, run); ok || len(*runs) != 0 {
				t.Fatalf("ran again (%v, %d runs); want the first run's drift failure", ok, len(*runs))
			}
		})
	}
	// The flag is execution policy: the global parser consumes it, so it
	// never reaches a job argument or a cache key.
	parsed := parseArgs([]string{"build", "--fail-on-drift"}, commandAliases{}, nil)
	if !parsed.Global.FailOnDrift {
		t.Fatal("--fail-on-drift did not reach the run-shaping flags")
	}
	for _, arg := range parsed.RawJobArgs {
		if strings.Contains(arg, "fail-on-drift") {
			t.Fatalf("--fail-on-drift leaked into the job arguments: %v", parsed.RawJobArgs)
		}
	}
}

func TestAnotherFailureOrMachineOutputKeepsTheFailure(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", driftRefreshRequirement, "another-failure-or-machine-output-keeps-the-failure")
	other := failedRun(map[string]*jobmodel.JobResult{
		"app:build~generate": driftFailure("app/schema/openapi.json"),
		"app:test~run": {
			Status: string(jobmodel.TaskStatusFailed),
			Error:  &jobmodel.JobError{Code: "test-failed", Message: "1 test failed"},
		},
	})
	if refresh := driftOnlyFailure(other); refresh != nil {
		t.Fatalf("driftOnlyFailure = %+v with another failure; want nil", refresh)
	}
	if refresh := driftOnlyFailure(engine.SessionResult{ExitCode: engine.ExitSuccess}); refresh != nil {
		t.Fatalf("driftOnlyFailure = %+v on a passing run; want nil", refresh)
	}
	if refresh := driftOnlyFailure(engine.SessionResult{ExitCode: engine.ExitError}); refresh != nil {
		t.Fatalf("driftOnlyFailure = %+v on a run no scheduler ran; want nil", refresh)
	}
	aborted := failedRun(map[string]*jobmodel.JobResult{"app:build~generate": driftFailure("app/schema/openapi.json")})
	aborted.Session.Aborted = true
	if refresh := driftOnlyFailure(aborted); refresh != nil {
		t.Fatalf("driftOnlyFailure = %+v on an interrupted run; want nil", refresh)
	}
	effects := failedRun(map[string]*jobmodel.JobResult{"app:build~generate": driftFailure("app/schema/openapi.json")})
	effects.Plan = []*jobmodel.ScheduledJob{{JobDef: &extensionmodel.JobDefinition{Traits: extensionmodel.CommandTraits{SideEffects: extensionproto.SideEffectsRegistry}}}}
	if refresh := driftOnlyFailure(effects); refresh != nil {
		t.Fatalf("driftOnlyFailure = %+v on a run that planned a publication; want nil", refresh)
	}
	extensions := []*extensionmodel.ExtensionDescription{{Jobs: map[string]*extensionmodel.JobDefinition{
		"build":   {},
		"publish": {Traits: extensionmodel.CommandTraits{SideEffects: extensionproto.SideEffectsRegistry}},
		"serve":   {Traits: extensionmodel.CommandTraits{Workload: extensionmodel.WorkloadServe}},
	}}}
	if !runsAgainCommands(extensions, []string{"lint", "build"}) {
		t.Fatal("runsAgainCommands refused lint,build")
	}
	for _, commands := range [][]string{{"publish"}, {"build", "publish"}, {"serve"}} {
		if runsAgainCommands(extensions, commands) {
			t.Fatalf("runsAgainCommands(%v) = true; want false", commands)
		}
	}
	run, runs := stubDriftRefresh(engine.ExitSuccess)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	parsed := &ParsedArgs{Commands: []string{"build"}, Global: GlobalFlags{Output: "text"}}
	first := failedRun(map[string]*jobmodel.JobResult{"app:build~generate": driftFailure("app/schema/openapi.json")})
	if _, ok := runAgainOnDrift(canceled, parsed, terminalRequest(parsed, &wsproto.Config{}, t.TempDir(), nil, false), t.TempDir(), first, nil, false, false, run); ok || len(*runs) != 0 {
		t.Fatalf("an interrupted command ran again (%v, %d runs)", ok, len(*runs))
	}
	// On Cloud Run an auto or text output renders cloud-logging.
	if _, ok := runAgainOnDrift(context.Background(), parsed, terminalRequest(parsed, &wsproto.Config{}, t.TempDir(), nil, false), t.TempDir(), first, nil, false, true, run); ok || len(*runs) != 0 {
		t.Fatalf("a text run on Cloud Run ran again (%v, %d runs)", ok, len(*runs))
	}
	// The auto cases read no PUTNAMI_OUTPUT, which would win over them.
	if os.Getenv("PUTNAMI_OUTPUT") == "" {
		auto := &ParsedArgs{Commands: []string{"build"}}
		autoRequest := terminalRequest(auto, &wsproto.Config{}, t.TempDir(), nil, false)
		if _, ok := runAgainOnDrift(context.Background(), auto, autoRequest, t.TempDir(), first, nil, false, true, run); ok || len(*runs) != 0 {
			t.Fatalf("an auto run on Cloud Run ran again (%v, %d runs)", ok, len(*runs))
		}
		// A workspace whose configuration sets machine output renders it too.
		jsonRequest := terminalRequest(auto, &wsproto.Config{Output: "json"}, t.TempDir(), nil, false)
		if _, ok := runAgainOnDrift(context.Background(), auto, jsonRequest, t.TempDir(), first, nil, false, false, run); ok || len(*runs) != 0 {
			t.Fatalf("a run the workspace configures for json output ran again (%v, %d runs)", ok, len(*runs))
		}
	}
	for _, global := range []GlobalFlags{
		{Output: "json"}, {Output: "jsonl"}, {Output: "cloud-logging"}, {JSON: true},
		{Watch: true}, {Plan: true}, {DryRun: true},
	} {
		if refreshesOnDrift(&global, false) {
			t.Fatalf("refreshesOnDrift(%+v) = true; want false", global)
		}
	}
	for _, global := range []GlobalFlags{{}, {Output: "text"}} {
		if !refreshesOnDrift(&global, false) {
			t.Fatalf("refreshesOnDrift(%+v) = false; want true", global)
		}
		if refreshesOnDrift(&global, true) {
			t.Fatalf("refreshesOnDrift(%+v) in CI = true; want false", global)
		}
	}
}

func TestTheRunNamesTheRefreshedOutputsAndTheirClients(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", driftRefreshRequirement, "the-run-names-the-refreshed-outputs-and-their-clients")
	refresh := driftOnlyFailure(failedRun(map[string]*jobmodel.JobResult{
		"app:build~generate":   driftFailure("app/schema/openapi.json"),
		"app:build~generate#2": driftFailure("app/schema/http-routes.json"),
	}))
	if refresh == nil || strings.Join(refresh.outputs, ",") != "app/schema/http-routes.json,app/schema/openapi.json" {
		t.Fatalf("refreshed outputs = %+v", refresh)
	}
	ws := &workspacemodel.Workspace{Projects: []*workspacemodel.Project{
		{Name: "app"},
		{Name: "items-client", GeneratedClient: &workspacemodel.GeneratedClientBinding{ContractPath: "app/schema/openapi.json"}},
		{Name: "admin-client", GeneratedClient: &workspacemodel.GeneratedClientBinding{ContractPath: "app/schema/openapi.json"}},
		{Name: "other-client", GeneratedClient: &workspacemodel.GeneratedClientBinding{ContractPath: "other/schema/openapi.json"}},
		{Name: "orphan-client", GeneratedClient: &workspacemodel.GeneratedClientBinding{}},
	}}
	var planned []*jobmodel.ScheduledJob
	for _, project := range ws.Projects {
		project.ID = project.Name
		if project.Name != "admin-client" {
			planned = append(planned, &jobmodel.ScheduledJob{Project: project})
		}
	}
	if clients := boundClients(ws, refresh.outputs, planned); strings.Join(clients, ",") != "items-client" {
		t.Fatalf("bound clients of the planned projects = %v, want items-client: a client the run did not plan is not regenerated", clients)
	}
	planned = append(planned, &jobmodel.ScheduledJob{Project: ws.Projects[2]})
	refresh.clients = boundClients(ws, refresh.outputs, planned)
	if strings.Join(refresh.clients, ",") != "admin-client,items-client" {
		t.Fatalf("bound clients = %v", refresh.clients)
	}
	var out bytes.Buffer
	reportDriftRefresh(&out, []string{"lint", "build"}, refresh)
	want := "putnami: refreshed app/schema/http-routes.json, app/schema/openapi.json; running lint,build again on them, " +
		"which generates the clients admin-client, items-client and checks their consumers. " +
		"Commit the refreshed files: CI and --fail-on-drift fail on them."
	if !strings.Contains(out.String(), want) {
		t.Fatalf("report = %q, want it to hold %q", out.String(), want)
	}
	out.Reset()
	reportDriftRefresh(&out, []string{"build"}, &driftRefresh{outputs: []string{"app/schema/http-routes.json"}})
	if strings.Contains(out.String(), "clients") || !strings.Contains(out.String(), "refreshed app/schema/http-routes.json; running build again") {
		t.Fatalf("report without clients = %q", out.String())
	}
}
