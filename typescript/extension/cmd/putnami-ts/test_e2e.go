package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/dbtestenv"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/typescript/extension/internal/e2e"
	"go.putnami.dev/typescript/extension/internal/errs"
	"go.putnami.dev/typescript/extension/internal/parse"
	"go.putnami.dev/typescript/extension/internal/project"
	"go.putnami.dev/typescript/extension/internal/serve"
	"go.putnami.dev/typescript/extension/internal/testjob"
)

// e2eListenTimeout bounds how long test-e2e waits for the served project to
// listen before it fails.
const e2eListenTimeout = 120 * time.Second

// The test modes the step reads, in the vocabulary of `--infra`.
const (
	testModeSkip    = "skip"
	testModeRequire = "require"
)

// e2eTestServer starts, or reuses, the local test database server for a
// project whose closure declares a database and whose test environment
// provisioned none, and returns the test binding of its datasources; "" when
// the closure declares none or e2eMayStartTestServer says no. Tests replace
// it.
var e2eTestServer = func(ctx *pctx.Context) (string, error) {
	databases, _ := dbtestenv.ClosureDatabases(ctx)
	if len(databases) == 0 {
		return "", nil
	}
	start, err := e2eMayStartTestServer(ctx, os.Getenv(dbtestenv.EnvCI) != "")
	if err != nil || !start {
		return "", err
	}
	conn, _, err := dbtestenv.SelectProvider().Provision()
	if err != nil {
		return "", fmt.Errorf("start a test database server: %w", err)
	}
	return dbtestenv.SynthesizeBinding(dbtestenv.TestPolicy{Mode: testModeRequire}, databases, conn)
}

// e2eMayStartTestServer says whether the step starts a test server of its own
// when the test environment supplied no binding. On CI, where the test mode
// is require and the test environment only consumes a binding the pipeline
// supplies, it does, so an end-to-end run needs no database configuration;
// `auto` already started one, unless that failed, and the step tries once
// more. `--infra skip` and `--infra-down` start nothing. A local `--infra
// require` asked to start nothing: the step fails and names what to supply.
func e2eMayStartTestServer(ctx *pctx.Context, onCI bool) (bool, error) {
	if ctx.Params.Bool(dbtestenv.ParamInfraDown, false, "infraDown") {
		return false, nil
	}
	switch dbtestenv.ResolveMode(ctx) {
	case testModeSkip:
		return false, nil
	case testModeRequire:
		if !onCI {
			return false, fmt.Errorf("--infra require starts no test server, and no %s is set; set it, or run with --infra auto", e2e.EnvTestBindings)
		}
	}
	return true, nil
}

// e2eDatasources names the datasources the project's closure declares in its
// infra/requirements.json manifests: the ones its run's database provisions.
func e2eDatasources(ctx *pctx.Context) []string {
	databases, _ := dbtestenv.ClosureDatabases(ctx)
	names := make([]string, 0, len(databases))
	for _, database := range databases {
		names = append(names, database.Name)
	}
	return names
}

// describeRuntimeDatabases names the datasources of a runtime binding, as
// " (default)", without any connection member; "" when it names none.
func describeRuntimeDatabases(binding string) string {
	if names := testjob.DescribeDatabases(binding); names != "" {
		return " (" + names + ")"
	}
	return ""
}

// e2eCountInterval is the shortest time between two lines that count the tests
// done and failed so far, each printed as a test ends, for a reader off a terminal, where no row counts them.
var e2eCountInterval = 30 * time.Second

// message prints a line while the step runs.
func message(emit *jsonl.Emitter, line string) { emit.Progress(0, 0, line) }

// followE2E runs cmd and reports its tests as they end: the count on the
// task's row, each failed attempt on a line of its own, and the count on a
// line every e2eCountInterval it changed. It returns the counts of the run,
// nil when Playwright reported none, and how cmd ended.
func followE2E(cmd *exec.Cmd, reporter *e2e.Reporter, emit *jsonl.Emitter) (*e2e.Counts, error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var counts *e2e.Counts
	ended, followed := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(followed)
		counted, printed := time.Now(), 0
		reporter.Follow(ended, func(event e2e.Event) {
			if event.Counts != nil {
				counts = event.Counts
				return
			}
			emit.Progress(event.Done, event.Total, "")
			if event.Failure != nil {
				message(emit, event.Failure.String())
			}
			if time.Since(counted) >= e2eCountInterval && event.Done > printed {
				message(emit, fmt.Sprintf("%d/%d tests done, %d failed", event.Done, event.Total, event.Failed))
				counted, printed = time.Now(), event.Done
			}
		})
	}()
	err := cmd.Wait()
	close(ended)
	<-followed
	return counts, err
}

// reportE2ECounts puts the tests the suite passed, failed and skipped on the
// task's line, as the unit tests' task does, and returns them as its result; a
// run that reported none has neither.
func reportE2ECounts(emit *jsonl.Emitter, counts *e2e.Counts) map[string]any {
	if counts == nil {
		return nil
	}
	summary := &parse.TestSummary{
		Total:   counts.Passed + counts.Failed + counts.Skipped,
		Passed:  counts.Passed,
		Failed:  counts.Failed,
		Skipped: counts.Skipped,
	}
	line := formatTestSummary(summary, false, nil, 0, "")
	if line == "" {
		return nil
	}
	if counts.Flaky > 0 {
		line += fmt.Sprintf(", %d flaky", counts.Flaky)
	}
	emit.Summary(line)
	return testResultData(summary, nil, 0)
}

// runTestE2E runs the project's Playwright suite, the step `putnami test
// --e2e` adds: it starts the project's serve entrypoint on a free port, with
// a fresh database of its own when the test environment resolved a test
// binding, runs the project's own `playwright test`, on the config
// --e2e-config names or the default one and the tests the name filter
// selects, with BASE_URL set to the served address, NODE_PATH set to
// the node_modules that holds @playwright/test, and its results and report
// under .putnami/out/e2e/, reports the tests as they end, then stops the server and drops the database. Playwright's exit status is
// the task's verdict.
func runTestE2E(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
	projectPath := filepath.Join(ctx.WorkspaceRoot, ctx.Project.Path)
	filter, err := testParamsFromContext(ctx).NameFilter()
	if err != nil {
		return "FAILED", nil, err
	}
	config := e2e.ConfigFile(projectPath)
	if name := ctx.Params.String("e2e-config", "e2eConfig"); name != "" {
		if config, err = e2e.NamedConfig(projectPath, name); err != nil {
			emit.Diagnostic("error", err.Error(), "", 0)
			return "FAILED", nil, nil
		}
	}
	if config == "" {
		emit.Log("info", "no playwright.config.ts in the project: no end-to-end suite to run")
		return "OK", nil, nil
	}
	playwright, err := e2e.FindPlaywright(projectPath, ctx.WorkspaceRoot)
	if err != nil {
		emit.DiagnosticWithCode("error", err.Error(), config, 0, 0, errs.CodeOf(err).String())
		return "FAILED", nil, nil
	}
	runtime, err := workloadRuntime(ctx)
	if err != nil {
		emit.DiagnosticWithCode("error", err.Error(), "", 0, 0, errs.CodeOf(err).String())
		return "FAILED", nil, nil
	}
	if runtime == project.RuntimeNode {
		emit.DiagnosticWithCode("error", "test --e2e serves the project with Bun, and this project runs on the node runtime: "+
			"serve it with `putnami serve --no-watch` and run its suite by hand", config, 0, 0, errs.CodeInvalidRuntime.String())
		return "FAILED", nil, nil
	}
	bunBin, err := resolveBunBin()
	if err != nil {
		return "FAILED", nil, err
	}

	emit.PhaseStart("serve")
	entrypoint, err := serve.ResolveEntrypoint(projectPath, "")
	if err != nil {
		emit.PhaseEnd("serve", "failed")
		emit.DiagnosticWithCode("error", err.Error(), "", 0, 0, errs.CodeOf(err).String())
		return "FAILED", nil, nil
	}
	port, err := serve.FreePort()
	if err != nil {
		emit.PhaseEnd("serve", "failed")
		return "FAILED", nil, fmt.Errorf("choose a port for the server: %w", err)
	}
	params := serve.Params{Entrypoint: entrypoint}
	// The run's own database, for a project whose closure declares one: made
	// fresh on the test server the test environment resolved, migrated before
	// the server starts, and dropped once the suite ends, whatever its
	// verdict. A project that declares none gets none, whatever binding the
	// environment holds.
	datasources := e2eDatasources(ctx)
	binding := ""
	if len(datasources) > 0 {
		binding = testjob.EffectiveDatabaseBinding(testjob.TestParams{DatabaseBinding: provisionedDatabaseBinding(ctx)})
	}
	if binding == "" && len(datasources) > 0 {
		// The test environment started no server, as on CI, where it only
		// consumes a binding the pipeline supplies: a project that declares a
		// database still gets one, on a test server the step starts itself.
		if binding, err = e2eTestServer(ctx); err != nil {
			emit.PhaseEnd("serve", "failed")
			emit.Diagnostic("error", "the end-to-end database: "+err.Error(), "", 0)
			return "FAILED", nil, nil
		}
	}
	if binding != "" {
		database, err := e2e.ProvisionDatabase(bunBin, projectPath, binding, datasources, os.Stderr)
		if err != nil {
			emit.PhaseEnd("serve", "failed")
			emit.Diagnostic("error", "the end-to-end database: "+err.Error(), "", 0)
			return "FAILED", nil, nil
		}
		defer func() {
			if err := database.Drop(); err != nil {
				emit.Warn(err.Error() + "; drop it on the test server by hand")
			}
		}()
		if database.Bindings != "" {
			emit.Log("info", "the suite runs against a fresh database of its own"+describeRuntimeDatabases(database.Bindings)+", dropped when it ends")
		}
		params.DatabaseBindings = database.Bindings
	}
	server, err := serve.Start(bunBin, projectPath, entrypoint, port, params, os.Stderr)
	if err != nil {
		emit.PhaseEnd("serve", "failed")
		return "FAILED", nil, err
	}
	defer server.Stop()
	if err := server.WaitListening(e2eListenTimeout); err != nil {
		emit.PhaseEnd("serve", "failed")
		emit.Diagnostic("error", err.Error(), "", 0)
		return "FAILED", nil, nil
	}
	emit.Log("info", "serving "+ctx.Project.Name+" at "+server.Address()+" for the end-to-end suite")
	emit.PhaseEnd("serve", "success")

	emit.PhaseStart("playwright")
	outDir := filepath.Join(ctx.WorkspaceRoot, ".putnami", "out", "e2e", filepath.FromSlash(ctx.Project.Path))
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		emit.PhaseEnd("playwright", "failed")
		return "FAILED", nil, err
	}
	cmd := exec.Command(playwright.Bin, e2e.Args(config, outDir, filter)...) //nolint:gosec // the project's own Playwright program
	cmd.Dir = projectPath
	cmd.Env = e2e.Env(os.Environ(), server.Address(), playwright, outDir)
	reporter, err := e2e.NewReporter()
	if err != nil {
		emit.PhaseEnd("playwright", "failed")
		return "FAILED", nil, err
	}
	defer reporter.Remove()
	cmd.Env = append(cmd.Env, reporter.Env()...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	message(emit, "Playwright runs "+config+"; its results go to "+displayPath(ctx.WorkspaceRoot, e2e.ResultsDir(outDir)))
	counts, err := followE2E(cmd, reporter, emit)
	emit.Log("info", "Playwright results and report: "+outDir)
	data := reportE2ECounts(emit, counts)
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		emit.PhaseEnd("playwright", "success")
		return "OK", data, nil
	case errors.As(err, &exitErr) && exitErr.ExitCode() == 127:
		// The shim's interpreter is missing: Playwright's program runs on Node.
		emit.PhaseEnd("playwright", "failed")
		emit.DiagnosticWithCode("error", "Playwright could not start (exit code 127): its program runs on Node, so install node and put it on PATH", config, 0, 0, errs.CodeNodeNotFound.String())
		return "FAILED", nil, nil
	case errors.As(err, &exitErr):
		emit.PhaseEnd("playwright", "failed")
		emit.DiagnosticWithCode("error", fmt.Sprintf("the Playwright suite failed (exit code %d)", exitErr.ExitCode()), config, 0, 0, errs.CodeTestsFailed.String())
		return "FAILED", data, nil
	default:
		emit.PhaseEnd("playwright", "failed")
		return "FAILED", nil, fmt.Errorf("run %s: %w", playwright.Bin, err)
	}
}
