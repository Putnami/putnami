//go:build !windows

package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/typescript/extension/internal/e2e"
	"go.putnami.dev/typescript/extension/internal/toolchain"
)

const e2eFeature = "typescript/typescript-end-to-end-suite"

// fakePlaywright is a node_modules/.bin/playwright that runs, with the Bun the
// test names in FAKE_BUN, a script that fetches BASE_URL and records what the
// step handed it; FAKE_EXIT is its exit code.
const fakePlaywright = `#!/bin/sh
exec "$FAKE_BUN" "$(dirname "$0")/../fake-playwright.js" "$@"
`

const fakePlaywrightScript = `const response = await fetch(process.env.BASE_URL + "/hello");
const record = {
	args: process.argv.slice(2),
	answer: await response.text(),
	nodePath: process.env.NODE_PATH,
	report: process.env.PLAYWRIGHT_HTML_REPORT,
	open: process.env.PLAYWRIGHT_HTML_OPEN,
};
await Bun.write(process.env.FAKE_RECORD, JSON.stringify(record));
if (process.env.FAKE_OUTCOMES) {
	// Playwright loads the reporter PW_TEST_REPORTER names and calls these hooks.
	const Reporter = (await import(process.env.PW_TEST_REPORTER)).default;
	const reporter = new Reporter();
	const tests = process.env.FAKE_OUTCOMES.split(",").map((outcome, i) => ({
		outcome: () => outcome,
		expectedStatus: "passed",
		retries: outcome === "flaky" ? 1 : 0,
		titlePath: () => ["", "chromium", "home.e2e.ts", "test " + i],
		location: { file: process.cwd() + "/e2e/home.e2e.ts", line: i + 1 },
	}));
	reporter.onBegin({}, { allTests: () => tests });
	const failed = { status: "failed", retry: 0, error: { message: "\u001b[31mError: no heading\u001b[39m\nat home" } };
	for (const test of tests) {
		if (test.outcome() === "flaky" || test.outcome() === "unexpected") reporter.onTestEnd(test, failed);
		if (test.outcome() === "flaky") reporter.onTestEnd(test, { status: "passed", retry: 1 });
		if (test.outcome() === "expected") reporter.onTestEnd(test, { status: "passed", retry: 0 });
		if (test.outcome() === "skipped") reporter.onTestEnd(test, { status: "skipped", retry: 0 });
	}
	// The suite goes on until the test that waits for a report lets it end.
	while (process.env.FAKE_WAIT && !(await Bun.file(process.env.FAKE_WAIT).exists())) await Bun.sleep(20);
	reporter.onEnd();
}
process.exit(Number(process.env.FAKE_EXIT ?? 0));
`

// fakeServe answers with the database DATABASE_BINDINGS names, or "hello"
// when it names none.
const fakeServe = `const bindings = process.env.DATABASE_BINDINGS;
const answer = bindings ? JSON.parse(bindings).databases.default.name : "hello";
Bun.serve({ port: Number(process.env.PORT), fetch: () => new Response(answer) });
`

// fakeDatabase stands for @putnami/database: provision() makes a database of
// a fresh name, logs it with the test binding it read, and sets
// DATABASE_BINDINGS; cleanup() logs its drop. FAKE_DB_SKIP makes it skip.
const fakeDatabase = `import { appendFileSync } from "node:fs";
export class TestProviderSkip extends Error {}
export async function provision(options = {}) {
  if (process.env.FAKE_DB_SKIP) throw new TestProviderSkip("skip");
  const name = "e2e_" + Math.random().toString(16).slice(2, 10);
  appendFileSync(process.env.FAKE_DB_LOG, "create " + name + " on " + process.env.DATABASE_TEST_BINDINGS + " for " + (options.datasources ?? []).join(",") + "\n");
  process.env.DATABASE_BINDINGS = JSON.stringify({ databases: { default: { engine: "postgres", name } } });
  return { cleanup: async () => appendFileSync(process.env.FAKE_DB_LOG, "drop " + name + "\n") };
}
`

type e2eRecord struct {
	Args     []string `json:"args"`
	Answer   string   `json:"answer"`
	NodePath string   `json:"nodePath"`
	Report   string   `json:"report"`
	Open     string   `json:"open"`
}

// e2eCtx is a project with a Playwright config whose serve entrypoint
// answers "hello", with @playwright/test installed in the workspace's
// node_modules, where a workspace install hoists it.
func e2eCtx(t *testing.T) (*pctx.Context, string) {
	t.Helper()
	ctx, dir := makeTestCtx(t)
	files := map[string]string{
		"project/package.json":                        `{"name":"@test/app","type":"module","exports":{"./serve":"./src/serve.ts"}}`,
		"project/src/serve.ts":                        fakeServe,
		"project/playwright.config.ts":                "export default {};\n",
		"node_modules/@playwright/test/package.json":  `{"name":"@playwright/test"}`,
		"node_modules/fake-playwright.js":             fakePlaywrightScript,
		"node_modules/@putnami/database/package.json": `{"name":"@putnami/database","type":"module","exports":{".":"./index.js"}}`,
		"node_modules/@putnami/database/index.js":     fakeDatabase,
	}
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(dir, "node_modules", ".bin", "playwright")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte(fakePlaywright), 0o755); err != nil {
		t.Fatal(err)
	}
	bun, err := toolchain.ResolveBun()
	if err != nil {
		t.Fatal(err)
	}
	origBun, origServer := resolveBunBin, e2eTestServer
	t.Cleanup(func() { resolveBunBin, e2eTestServer = origBun, origServer })
	resolveBunBin = func() (string, error) { return bun, nil }
	e2eTestServer = func(*pctx.Context) (string, error) { return "", nil }
	record := filepath.Join(t.TempDir(), "record.json")
	t.Setenv("FAKE_BUN", bun)
	t.Setenv("FAKE_RECORD", record)
	t.Setenv("FAKE_DB_LOG", filepath.Join(t.TempDir(), "databases.log"))
	t.Setenv(e2e.EnvTestBindings, "")
	return ctx, record
}

func readE2ERecord(t *testing.T, path string) e2eRecord {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the suite left no record: %v", err)
	}
	var record e2eRecord
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	return record
}

func TestTestE2ERunsTheSuiteAgainstTheServedProject(t *testing.T) {
	spectest.Proves(t, e2eFeature, "the-suite-runs-against-the-served-project", "the-suite-reaches-the-served-project-and-its-failure-fails-the-step")
	ctx, recordPath := e2eCtx(t)
	status, _, err := runTestE2E(ctx, jsonl.New(), nil)
	if err != nil || status != "OK" {
		t.Fatalf("test-e2e = %s, %v", status, err)
	}
	record := readE2ERecord(t, recordPath)
	if record.Answer != "hello" {
		t.Errorf("the suite read %q at BASE_URL, want the served project's answer", record.Answer)
	}
	outDir := filepath.Join(ctx.WorkspaceRoot, ".putnami", "out", "e2e", "project")
	want := []string{"test", "--config", "playwright.config.ts", "--output", filepath.Join(outDir, "test-results")}
	if strings.Join(record.Args, " ") != strings.Join(want, " ") {
		t.Errorf("args = %v, want %v", record.Args, want)
	}
	if record.Report != filepath.Join(outDir, "playwright-report") || record.Open != "never" {
		t.Errorf("report = %q, open = %q", record.Report, record.Open)
	}

	t.Setenv("FAKE_EXIT", "1")
	if status, _, err := runTestE2E(ctx, jsonl.New(), nil); err != nil || status != "FAILED" {
		t.Fatalf("a failing suite: test-e2e = %s, %v; want FAILED", status, err)
	}
}

// The task's line counts the suite's tests, whether it passes or fails, and a
// run that ended before Playwright reported any says nothing of them.
func TestTestE2ECountsTheTests(t *testing.T) {
	spectest.Proves(t, e2eFeature, "the-suite-runs-against-the-served-project", "the-task-line-counts-the-tests-passed-failed-and-skipped")
	ctx, _ := e2eCtx(t)
	for _, run := range []struct{ outcomes, exit, status, line string }{
		{"expected,expected,skipped", "0", "OK", "2/3 passed, 1 skipped"},
		{"expected,flaky,unexpected,skipped", "1", "FAILED", "2/4 passed, 1 failed, 1 skipped, 1 flaky"},
		{"", "1", "FAILED", ""},
	} {
		t.Setenv("FAKE_OUTCOMES", run.outcomes)
		t.Setenv("FAKE_EXIT", run.exit)
		var out strings.Builder
		status, data, err := runTestE2E(ctx, jsonl.NewWriter(&out), nil)
		if err != nil || status != run.status {
			t.Fatalf("%s: test-e2e = %s, %v; want %s", run.outcomes, status, err, run.status)
		}
		if run.line == "" {
			if data != nil || strings.Contains(out.String(), " passed") {
				t.Errorf("a run without a report counts tests: %v\n%s", data, out.String())
			}
			continue
		}
		if !strings.Contains(out.String(), `"`+run.line+`"`) {
			t.Errorf("%s: no summary %q in\n%s", run.outcomes, run.line, out.String())
		}
		if summary, _ := data["testSummary"].(map[string]any); summary["total"] != strings.Count(run.outcomes, ",")+1 {
			t.Errorf("%s: result = %v", run.outcomes, data)
		}
	}
}

// signalWriter keeps what the step writes and closes seen once it holds mark.
type signalWriter struct {
	mu   sync.Mutex
	out  strings.Builder
	mark string
	seen chan struct{}
}

func (w *signalWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	had := strings.Contains(w.out.String(), w.mark)
	n, err := w.out.Write(p)
	if !had && strings.Contains(w.out.String(), w.mark) {
		close(w.seen)
	}
	return n, err
}

// The suite runs until the failure of its first test is on the step's
// output: a failure held until the suite ends would never get there.
func TestTestE2EReportsAFailureWhileTheSuiteRuns(t *testing.T) {
	spectest.Proves(t, e2eFeature, "the-suite-reports-while-it-runs", "a-failed-browser-test-is-reported-before-the-suite-ends")
	ctx, _ := e2eCtx(t)
	release := filepath.Join(t.TempDir(), "release")
	t.Setenv("FAKE_WAIT", release)
	t.Setenv("FAKE_OUTCOMES", "flaky,unexpected,expected")
	t.Setenv("FAKE_EXIT", "1")
	interval := e2eCountInterval
	e2eCountInterval = 0
	t.Cleanup(func() { e2eCountInterval = interval })
	out := &signalWriter{mark: "failed: e2e/home.e2e.ts:2 chromium › test 1: Error: no heading", seen: make(chan struct{})}
	reported := make(chan bool, 1)
	go func() {
		select {
		case <-out.seen:
			reported <- true
		case <-time.After(30 * time.Second):
			reported <- false
		}
		_ = os.WriteFile(release, nil, 0o600)
	}()
	if status, _, err := runTestE2E(ctx, jsonl.NewWriter(out), nil); err != nil || status != "FAILED" {
		t.Fatalf("test-e2e = %s, %v; want FAILED", status, err)
	}
	if !<-reported {
		t.Fatalf("no failure was reported while the suite ran:\n%s", out.out.String())
	}
	for _, want := range []string{
		"Playwright runs playwright.config.ts; its results go to .putnami/out/e2e/project/test-results",
		"failed (attempt 1 of 2): e2e/home.e2e.ts:1 chromium › test 0: Error: no heading",
		"3/3 tests done, 1 failed",
		`"current":3,"total":3`,
	} {
		if !strings.Contains(out.out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.out.String())
		}
	}
}

func TestTestE2EFiltersTheBrowserTests(t *testing.T) {
	spectest.Proves(t, e2eFeature, "a-run-selects-its-tests-and-its-config", "the-name-filter-selects-the-browser-tests")
	for _, flag := range []string{"test", "test-name-pattern"} {
		ctx, recordPath := e2eCtx(t)
		ctx.Params = pctx.Params{flag: json.RawMessage(`"sign in"`)}
		if status, _, err := runTestE2E(ctx, jsonl.New(), nil); err != nil || status != "OK" {
			t.Fatalf("test-e2e = %s, %v", status, err)
		}
		if args := readE2ERecord(t, recordPath).Args; !slices.Contains(args, "--grep=sign in") {
			t.Errorf("--%s: args = %v, want --grep=sign in", flag, args)
		}
	}
}

func TestTestE2ERunsTheConfigItIsNamed(t *testing.T) {
	spectest.Proves(t, e2eFeature, "a-run-selects-its-tests-and-its-config", "a-named-config-runs-in-place-of-the-default-one")
	ctx, recordPath := e2eCtx(t)
	named := filepath.Join(ctx.WorkspaceRoot, ctx.Project.Path, "e2e", "smoke.config.ts")
	if err := os.MkdirAll(filepath.Dir(named), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(named, []byte("export default {};\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx.Params = pctx.Params{"e2e-config": json.RawMessage(`"e2e/smoke.config.ts"`)}
	if status, _, err := runTestE2E(ctx, jsonl.New(), nil); err != nil || status != "OK" {
		t.Fatalf("test-e2e = %s, %v", status, err)
	}
	if args := readE2ERecord(t, recordPath).Args; len(args) < 3 || args[2] != "e2e/smoke.config.ts" {
		t.Errorf("args = %v, want --config e2e/smoke.config.ts", args)
	}
	for _, name := range []string{"missing.config.ts", "../playwright.config.ts"} {
		ctx.Params = pctx.Params{"e2e-config": json.RawMessage(`"` + name + `"`)}
		var out strings.Builder
		if status, _, err := runTestE2E(ctx, jsonl.NewWriter(&out), nil); err != nil || status != "FAILED" || !strings.Contains(out.String(), "--e2e-config "+name) {
			t.Errorf("--e2e-config %s: test-e2e = %s, %v; want FAILED naming it\n%s", name, status, err, out.String())
		}
	}
}

func TestTestE2EResolvesAHoistedPlaywrightThroughNodePath(t *testing.T) {
	spectest.Proves(t, e2eFeature, "a-suite-outside-the-project-resolves-playwright", "a-hoisted-playwright-resolves-through-node-path")
	ctx, recordPath := e2eCtx(t)
	t.Setenv("NODE_PATH", "/opt/shared")
	if status, _, err := runTestE2E(ctx, jsonl.New(), nil); err != nil || status != "OK" {
		t.Fatalf("test-e2e = %s, %v", status, err)
	}
	modules := filepath.Join(ctx.WorkspaceRoot, "node_modules")
	if got := readE2ERecord(t, recordPath).NodePath; got != modules+string(os.PathListSeparator)+"/opt/shared" {
		t.Errorf("NODE_PATH = %q, want %s first", got, modules)
	}
}

func TestTestE2EWithoutPlaywrightNamesItsInstall(t *testing.T) {
	spectest.Proves(t, e2eFeature, "a-missing-playwright-names-its-install", "a-missing-playwright-names-its-install")
	ctx, _ := e2eCtx(t)
	if err := os.RemoveAll(filepath.Join(ctx.WorkspaceRoot, "node_modules", "@playwright")); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	emit := jsonl.NewWriter(&out)
	if status, _, err := runTestE2E(ctx, emit, nil); err != nil || status != "FAILED" {
		t.Fatalf("test-e2e = %s, %v; want FAILED", status, err)
	}
	if !strings.Contains(out.String(), "putnami deps add @playwright/test --dev") {
		t.Errorf("the failure does not name the install:\n%s", out.String())
	}
}

// The step stops the server it started once the suite ends: its port
// refuses connections afterwards.
func TestTestE2EStopsTheServer(t *testing.T) {
	spectest.Proves(t, e2eFeature, "the-suite-runs-against-the-served-project", "the-suite-reaches-the-served-project-and-its-failure-fails-the-step")
	ctx, _ := e2eCtx(t)
	var out strings.Builder
	if status, _, err := runTestE2E(ctx, jsonl.NewWriter(&out), nil); err != nil || status != "OK" {
		t.Fatalf("test-e2e = %s, %v", status, err)
	}
	_, rest, found := strings.Cut(out.String(), " at http://")
	if !found {
		t.Fatalf("the step did not name the served address:\n%s", out.String())
	}
	address := strings.Fields(rest)[0]
	if conn, err := net.DialTimeout("tcp", address, time.Second); err == nil {
		_ = conn.Close()
		t.Fatalf("the server at %s still listens after the step", address)
	}
}

// declareDatabase makes the project declare a default datasource in its
// infra/requirements.json.
func declareDatabase(t *testing.T, ctx *pctx.Context) {
	t.Helper()
	path := filepath.Join(ctx.WorkspaceRoot, ctx.Project.Path, "infra", "requirements.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"protocolVersion":2,"databases":[{"name":"default","engine":"postgres","schemas":["public"]}]}`
	if err := os.WriteFile(path, []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
}

// databaseLog is the fake provider's log, one "create" or "drop" per line.
func databaseLog(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("FAKE_DB_LOG"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// Two runs each make their database on the test server, hand it to the app,
// and drop it: the second run never sees the first one's data.
func TestTestE2EGivesEachRunAFreshDatabase(t *testing.T) {
	spectest.Proves(t, e2eFeature, "each-run-owns-a-fresh-database", "two-runs-never-see-each-others-data")
	ctx, recordPath := e2eCtx(t)
	declareDatabase(t, ctx)
	t.Setenv(e2e.EnvTestBindings, `{"server":"test"}`)
	var answers []string
	for range 2 {
		if status, _, err := runTestE2E(ctx, jsonl.New(), nil); err != nil || status != "OK" {
			t.Fatalf("test-e2e = %s, %v", status, err)
		}
		answers = append(answers, readE2ERecord(t, recordPath).Answer)
	}
	if !strings.HasPrefix(answers[0], "e2e_") || answers[0] == answers[1] {
		t.Fatalf("the app read databases %v, want a fresh one per run", answers)
	}
	want := []string{
		"create " + answers[0] + ` on {"server":"test"} for default`, "drop " + answers[0],
		"create " + answers[1] + ` on {"server":"test"} for default`, "drop " + answers[1],
	}
	if got := databaseLog(t); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("databases = %v, want %v", got, want)
	}
}

// A failing suite drops its database as a passing one does, and so does an
// interrupted run: the runner's SIGTERM reaches the provisioner, which drops
// the database before it exits.
func TestTestE2EDropsTheDatabaseWhenTheSuiteFailsOrIsInterrupted(t *testing.T) {
	spectest.Proves(t, e2eFeature, "each-run-owns-a-fresh-database", "the-database-is-dropped-when-the-suite-fails-or-is-interrupted")
	ctx, recordPath := e2eCtx(t)
	declareDatabase(t, ctx)
	t.Setenv(e2e.EnvTestBindings, `{"server":"test"}`)
	t.Setenv("FAKE_EXIT", "1")
	if status, _, err := runTestE2E(ctx, jsonl.New(), nil); err != nil || status != "FAILED" {
		t.Fatalf("a failing suite: test-e2e = %s, %v; want FAILED", status, err)
	}
	failed := readE2ERecord(t, recordPath).Answer
	if got := databaseLog(t); len(got) != 2 || got[1] != "drop "+failed {
		t.Fatalf("after a failing suite, databases = %v, want %s dropped", got, failed)
	}

	bun, err := resolveBunBin()
	if err != nil {
		t.Fatal(err)
	}
	database, err := e2e.ProvisionDatabase(bun, filepath.Join(ctx.WorkspaceRoot, ctx.Project.Path), `{"server":"test"}`, []string{"default"}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(database.Pid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := database.Drop(); err != nil {
		t.Fatal(err)
	}
	got := databaseLog(t)
	created := strings.Fields(got[2])[1]
	if len(got) != 4 || got[3] != "drop "+created {
		t.Fatalf("after an interrupted run, databases = %v, want %s dropped", got, created)
	}
}

// An app without a database runs with none: a project that declares no
// database gets none, whatever binding the environment holds, and a binding
// that says skip makes none either.
func TestTestE2ERunsAnAppWithoutADatabase(t *testing.T) {
	spectest.Proves(t, e2eFeature, "each-run-owns-a-fresh-database", "an-app-without-a-database-still-runs")
	ctx, recordPath := e2eCtx(t)
	t.Setenv(e2e.EnvTestBindings, `{"server":"test"}`)
	if status, _, err := runTestE2E(ctx, jsonl.New(), nil); err != nil || status != "OK" {
		t.Fatalf("no database declared: test-e2e = %s, %v", status, err)
	}
	if answer := readE2ERecord(t, recordPath).Answer; answer != "hello" {
		t.Errorf("no database declared: the app read %q, want no database", answer)
	}
	declareDatabase(t, ctx)
	t.Setenv("FAKE_DB_SKIP", "1")
	if status, _, err := runTestE2E(ctx, jsonl.New(), nil); err != nil || status != "OK" {
		t.Fatalf("a skipping binding: test-e2e = %s, %v", status, err)
	}
	if answer := readE2ERecord(t, recordPath).Answer; answer != "hello" {
		t.Errorf("a skipping binding: the app read %q, want no database", answer)
	}
	if got := databaseLog(t); len(got) != 0 {
		t.Errorf("databases = %v, want none", got)
	}
}

// On CI the test environment consumes a binding the pipeline supplies, and
// starts no server: with none supplied, the step starts the local test server
// itself, so the run needs no database configuration.
func TestTestE2EOnCIStartsItsOwnTestServer(t *testing.T) {
	spectest.Proves(t, e2eFeature, "each-run-owns-a-fresh-database", "a-run-on-ci-starts-its-own-test-server")
	ctx, recordPath := e2eCtx(t)
	declareDatabase(t, ctx)
	t.Setenv("CI", "true")
	started := 0
	e2eTestServer = func(*pctx.Context) (string, error) {
		started++
		return `{"server":"local"}`, nil
	}
	if status, _, err := runTestE2E(ctx, jsonl.New(), nil); err != nil || status != "OK" {
		t.Fatalf("test-e2e = %s, %v", status, err)
	}
	answer := readE2ERecord(t, recordPath).Answer
	want := []string{"create " + answer + ` on {"server":"local"} for default`, "drop " + answer}
	if got := databaseLog(t); started != 1 || strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("servers started %d, databases = %v, want %v", started, got, want)
	}
}

// The step starts a test server of its own only where the test environment
// supplies none by policy: on CI under require, or after a failed auto. Skip
// and --infra-down start nothing, and a local --infra require fails, naming
// the binding to supply.
func TestE2EMayStartTestServer(t *testing.T) {
	spectest.Proves(t, e2eFeature, "each-run-owns-a-fresh-database", "a-run-on-ci-starts-its-own-test-server")
	for _, run := range []struct {
		name   string
		params pctx.Params
		onCI   bool
		start  bool
		fails  bool
	}{
		{name: "CI require", params: pctx.Params{"infra": json.RawMessage(`"require"`)}, onCI: true, start: true},
		{name: "auto", params: pctx.Params{"infra": json.RawMessage(`"auto"`)}, start: true},
		{name: "skip", params: pctx.Params{"infra": json.RawMessage(`"skip"`)}, onCI: true},
		{name: "infra-down", params: pctx.Params{"infra": json.RawMessage(`"auto"`), "infra-down": json.RawMessage(`true`)}},
		{name: "local require", params: pctx.Params{"infra": json.RawMessage(`"require"`)}, fails: true},
	} {
		start, err := e2eMayStartTestServer(&pctx.Context{Params: run.params}, run.onCI)
		if start != run.start || (err != nil) != run.fails {
			t.Errorf("%s: start %t, error %v; want start %t, failure %t", run.name, start, err, run.start, run.fails)
		}
		if err != nil && !strings.Contains(err.Error(), e2e.EnvTestBindings) {
			t.Errorf("%s: %v does not name %s", run.name, err, e2e.EnvTestBindings)
		}
	}
}
