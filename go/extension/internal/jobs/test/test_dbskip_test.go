package test

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

// event renders one `go test -json` event line.
func event(action, pkg, test, output string) string {
	raw, _ := json.Marshal(map[string]string{"Action": action, "Package": pkg, "Test": test, "Output": output})
	return string(raw)
}

// skipEvents is the transcript of one suite testprovider.ForTest skipped
// because its test database did not answer.
func skipEvents(pkg, test string) []string {
	return []string{
		event("run", pkg, test, ""),
		event("output", pkg, test, "    store_test.go:12: "+noTestDatabaseMarker+" default=test@127.0.0.1:6432/test did not answer\n"),
		event("skip", pkg, test, ""),
	}
}

// suiteNames renders suites as `package.Test`.
func suiteNames(suites []skippedSuite) string {
	names := make([]string, len(suites))
	for i, suite := range suites {
		names[i] = suite.String()
	}
	return strings.Join(names, ",")
}

// The suites a transcript skipped with the test provider's marker are named
// once each, across the transcripts of a batch, in one line; other skips and
// passing suites are not.
func TestSkippedSuitesWithoutATestDatabaseAreSummarized(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "test-database-binding", "suites-skipped-without-a-test-database-are-summarized")
	first := strings.Join([]string{
		event("run", "example.com/a", "TestRepo", ""),
		event("output", "example.com/a", "TestRepo", "    repo_test.go:12: "+noTestDatabaseMarker+" default=svc@127.0.0.1:5432/svc did not answer\n"),
		event("skip", "example.com/a", "TestRepo", ""),
		event("output", "example.com/a", "TestShort", "    short_test.go:3: skipped in short mode\n"),
		event("output", "example.com/a", "", "ok  \texample.com/a\n"),
		"not json, but mentions no test database",
	}, "\n")
	second := strings.Join([]string{
		event("output", "example.com/b", "TestStore/insert", "    store_test.go:9: "+noTestDatabaseMarker+" (no DATABASE_TEST_BINDINGS is set)\n"),
		event("output", "example.com/a", "TestRepo", "    repo_test.go:12: "+noTestDatabaseMarker+" again\n"),
	}, "\n")

	suites := skippedWithoutTestDatabase(first, second)
	if got, want := suiteNames(suites), "example.com/a.TestRepo,example.com/b.TestStore/insert"; got != want {
		t.Fatalf("skipped = %v, want %v", got, want)
	}
	line := skippedSuitesLine(suites)
	if !strings.HasPrefix(line, "2 suite(s) skipped") || !strings.Contains(line, "example.com/a.TestRepo, example.com/b.TestStore/insert.") ||
		!strings.Contains(line, "not cached") {
		t.Errorf("line = %q", line)
	}
	if skippedSuitesLine(nil) != "" || skippedSuitesDiagnostic(nil) != nil || skippedSuitesHostDependence(nil, "example.com/a") != "" {
		t.Error("a run that skipped nothing reports a skip")
	}
}

// A long list names the first suites and counts the rest.
func TestSkippedSuitesLineIsBounded(t *testing.T) {
	var suites []skippedSuite
	for i := range 12 {
		suites = append(suites, skippedSuite{Package: "p", Test: "Test" + string(rune('A'+i))})
	}
	line := skippedSuitesLine(suites)
	if !strings.HasPrefix(line, "12 suite(s)") || !strings.Contains(line, "p.TestJ and 2 more.") || strings.Contains(line, "p.TestK") {
		t.Errorf("line = %q", line)
	}
	reason := skippedSuitesHostDependence(suites, "p")
	if !strings.HasPrefix(reason, "12 suite(s) skipped without a test database: TestA,") ||
		!strings.HasSuffix(reason, "TestJ and 2 more") || strings.Contains(reason, "TestK") {
		t.Errorf("host dependence = %q", reason)
	}
}

// The host dependence names a suite within the project's module: its test
// alone in the root package, its package path below the module, and its full
// name outside it or without a module path.
func TestSkippedSuitesHostDependenceNamesSuitesWithinTheModule(t *testing.T) {
	suites := []skippedSuite{
		{Package: "example.com/m", Test: "TestRoot"},
		{Package: "example.com/m/internal/store", Test: "TestStore/insert"},
		{Package: "example.com/other", Test: "TestOther"},
	}
	if got, want := skippedSuitesHostDependence(suites, "example.com/m"),
		"3 suite(s) skipped without a test database: TestRoot, internal/store.TestStore/insert, example.com/other.TestOther"; got != want {
		t.Errorf("host dependence = %q, want %q", got, want)
	}
	if got, want := skippedSuitesHostDependence(suites[:1], ""),
		"1 suite(s) skipped without a test database: example.com/m.TestRoot"; got != want {
		t.Errorf("host dependence without a module path = %q, want %q", got, want)
	}
	if got := withHostDependence("1/2 passed, 1 skipped", "1 suite(s) skipped without a test database: TestRoot"); got !=
		"1/2 passed, 1 skipped; 1 suite(s) skipped without a test database: TestRoot" {
		t.Errorf("summary = %q", got)
	}
	if withHostDependence("", "reason") != "reason" || withHostDependence("summary", "") != "summary" {
		t.Error("withHostDependence keeps a missing part")
	}
}

// runSoloForEvents runs the solo job on a module whose `go test` prints
// output, emits its result as the SDK's cli.Run does, and returns its events.
func runSoloForEvents(t *testing.T, output string) []map[string]any {
	t.Helper()
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "go.mod"), "module example.com/"+filepath.Base(dir)+"\n\ngo 1.21\n")
	mockGoCommand(t, func(_ string, _ []string, _ string, _ []string) ([]byte, error) {
		return []byte(output), nil
	})
	ctx := &pctx.Context{
		WorkspaceRoot: dir,
		OutputPath:    t.TempDir(),
		Project:       pctx.Project{Name: "store", FullPath: dir},
		Params:        pctx.Params{"coverage": json.RawMessage(`false`)},
	}
	return captureJobEvents(t, func(emit *jsonl.Emitter) {
		status, data, err := Run(ctx, emit, nil)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		emit.Result(status, data)
	})
}

// A solo run whose suites were skipped without a test database marks its
// result host-dependent, so the CLI never serves it once the database
// answers, and its plain summary names the suites; the warning stays. A run
// that skipped none carries no mark.
func TestRun_SuitesSkippedWithoutATestDatabaseMarkTheResult(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "test-database-binding", "suites-skipped-without-a-test-database-are-summarized")
	spectest.Proves(t, "go/go-project-toolchain", "test-database-binding", "a-result-that-skipped-a-database-suite-is-not-cached")
	pass := []string{event("run", "example.com/x", "TestPure", ""), event("pass", "example.com/x", "TestPure", "")}
	skipped := append(append([]string{}, pass...), skipEvents("example.com/x", "TestSaveLoadRoundTrip")...)

	events := runSoloForEvents(t, strings.Join(append(skipped, event("pass", "example.com/x", "", "")), "\n")+"\n")
	result := eventsOfType(events, "result")
	if len(result) != 1 {
		t.Fatalf("result events = %v, want one", result)
	}
	data, _ := result[0]["data"].(map[string]any)
	reason, _ := data["hostDependence"].(string)
	if data["status"] != "OK" || !strings.Contains(reason, "1 suite(s) skipped without a test database: example.com/x.TestSaveLoadRoundTrip") {
		t.Fatalf("result = %v, want OK with the skipped suite as its host dependence", data)
	}
	var summary string
	for _, event := range eventsOfType(events, "summary") {
		summary, _ = event["message"].(string)
	}
	if !strings.HasPrefix(summary, "1/2 passed, 1 skipped; 1 suite(s) skipped without a test database: ") ||
		!strings.Contains(summary, "TestSaveLoadRoundTrip") {
		t.Errorf("summary = %q, want the counts closed by the skipped suite", summary)
	}
	warned := false
	for _, diagnostic := range eventsOfType(events, "diagnostic") {
		warned = warned || (diagnostic["code"] == skippedSuitesCode && diagnostic["severity"] == "warning")
	}
	if !warned {
		t.Errorf("no %s warning; events = %v", skippedSuitesCode, eventsOfType(events, "diagnostic"))
	}

	events = runSoloForEvents(t, strings.Join(append(pass, event("pass", "example.com/x", "", "")), "\n")+"\n")
	data, _ = eventsOfType(events, "result")[0]["data"].(map[string]any)
	if _, marked := data["hostDependence"]; marked {
		t.Errorf("a run that skipped nothing is marked: %v", data)
	}
}

// The batch charges a suite skipped without a test database to the member
// that owns its package, as its host dependence and one warning, and a suite
// whose package no member owns to every member; a member with no such suite
// carries neither.
func TestRunBatch_ChargesSuitesSkippedWithoutATestDatabaseToTheirMember(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "test-database-binding", "a-result-that-skipped-a-database-suite-is-not-cached")
	cases := []struct {
		name   string
		output []string
		want   map[string]string
	}{
		{
			name: "a member's own suite",
			output: append(skipEvents("example.com/a", "TestStore"),
				event("pass", "example.com/a", "", ""),
				event("run", "example.com/b", "TestB", ""),
				event("pass", "example.com/b", "TestB", ""),
				event("pass", "example.com/b", "", "")),
			want: map[string]string{"/a": "1 suite(s) skipped without a test database: TestStore"},
		},
		{
			name: "a suite no member owns",
			output: append(skipEvents("example.com/a/nested", "TestNested"),
				event("pass", "example.com/a/nested", "", ""),
				event("pass", "example.com/b", "", "")),
			want: map[string]string{
				"/a": "1 suite(s) skipped without a test database: nested.TestNested",
				"/b": "1 suite(s) skipped without a test database: example.com/a/nested.TestNested",
			},
		},
		{
			name:   "no suite skipped",
			output: []string{event("pass", "example.com/a", "", ""), event("pass", "example.com/b", "", "")},
			want:   map[string]string{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := makeBatchTestContext(t, false)
			output := strings.Join(tc.output, "\n") + "\n"
			mockGoCommand(t, func(_ string, _ []string, _ string, _ []string) ([]byte, error) {
				return []byte(output), nil
			})
			var data map[string]any
			var runErr error
			captureJobEvents(t, func(emit *jsonl.Emitter) {
				_, data, runErr = runBatch(ctx, emit)
			})
			if runErr != nil {
				t.Fatalf("runBatch: %v", runErr)
			}
			for _, result := range data["batchResults"].([]batchProjectResult) {
				want := tc.want[result.ProjectID]
				if result.HostDependence != want {
					t.Errorf("%s HostDependence = %q, want %q", result.ProjectID, result.HostDependence, want)
				}
				warnings := 0
				for _, diagnostic := range result.Diagnostics {
					if diagnostic.Category == skippedSuitesCode && diagnostic.Severity == "warning" {
						warnings++
					}
				}
				if wantWarnings := map[bool]int{true: 1, false: 0}[want != ""]; warnings != wantWarnings || result.Summary.Warnings < warnings {
					t.Errorf("%s warnings = %d (summary %d), want %d", result.ProjectID, warnings, result.Summary.Warnings, wantWarnings)
				}
				wire, err := json.Marshal(result)
				if err != nil {
					t.Fatal(err)
				}
				if got := strings.Contains(string(wire), `"hostDependence"`); got != (want != "") {
					t.Errorf("%s wire = %s, want hostDependence member %v", result.ProjectID, wire, want != "")
				}
			}
		})
	}
}

// The race step marks its result as the test step does when a suite it ran
// was skipped without a test database.
func TestRunRace_SuitesSkippedWithoutATestDatabaseMarkTheResult(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "test-database-binding", "a-result-that-skipped-a-database-suite-is-not-cached")
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "go.mod"), "module racemod\n\ngo 1.21\n")
	onHost(t, "linux", true)
	output := strings.Join(append(skipEvents("racemod/internal/x", "TestStore"), event("pass", "racemod/internal/x", "", "")), "\n") + "\n"
	mockGoCommandRaw(t, func(_ string, args []string, _ string, _ []string) ([]byte, error) {
		switch args[0] {
		case "list":
			return []byte("racemod/internal/x\n"), nil
		case "env":
			return json.Marshal(map[string]string{"GOOS": "linux", "CC": "gcc"})
		default:
			return []byte(output), nil
		}
	})

	status, events, jobErr := runRaceForResult(t, raceContext(t, dir, []string{"internal/x/y.go"}, nil))
	if status != "OK" || jobErr != nil {
		t.Fatalf("RunRace = %q, error %v; want OK", status, jobErr)
	}
	data, _ := eventsOfType(events, "result")[0]["data"].(map[string]any)
	if got, want := data["hostDependence"], "1 suite(s) skipped without a test database: internal/x.TestStore"; got != want {
		t.Errorf("race result hostDependence = %v, want %q", got, want)
	}
}

// Keep the transcript helpers honest: a failure transcript with a database
// skip still reports both.
func TestRun_AFailureThatAlsoSkippedADatabaseSuiteIsMarked(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "go.mod"), "module example.com/"+filepath.Base(dir)+"\n\ngo 1.21\n")
	output := strings.Join(append(skipEvents("example.com/x", "TestStore"),
		event("run", "example.com/x", "TestBroken", ""),
		event("output", "example.com/x", "TestBroken", "    broken_test.go:3: boom\n"),
		event("fail", "example.com/x", "TestBroken", ""),
		event("fail", "example.com/x", "", "")), "\n") + "\n"
	mockGoCommand(t, func(_ string, _ []string, _ string, _ []string) ([]byte, error) {
		return []byte(output), errors.New("exit status 1")
	})
	ctx := &pctx.Context{
		WorkspaceRoot: dir,
		OutputPath:    t.TempDir(),
		Project:       pctx.Project{Name: "x", FullPath: dir},
		Params:        pctx.Params{"coverage": json.RawMessage(`false`)},
	}
	events := captureJobEvents(t, func(emit *jsonl.Emitter) {
		status, data, err := Run(ctx, emit, nil)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		emit.Result(status, data)
	})
	data, _ := eventsOfType(events, "result")[0]["data"].(map[string]any)
	if data["status"] != "FAILED" || data["hostDependence"] == nil {
		t.Errorf("result = %v, want FAILED with its host dependence", data)
	}
}

// A plain-text transcript names no skipped suite, so a module that requires
// the test provider, tested where a suite whose database does not answer is
// skipped rather than failed, is marked as if one was: not on CI, and with no
// binding or one in the auto mode.
func TestUnreadSkipsHostDependence(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "test-database-binding", "a-result-that-skipped-a-database-suite-is-not-cached")
	usesDatabase := t.TempDir()
	mustWrite(t, filepath.Join(usesDatabase, "go.mod"),
		"module example.com/store\n\ngo 1.21\n\nrequire (\n\tgo.putnami.dev/database v0.0.0\n)\n")
	noDatabase := t.TempDir()
	mustWrite(t, filepath.Join(noDatabase, "go.mod"), "module example.com/pure\n\ngo 1.21\n")
	databaseModule := t.TempDir()
	mustWrite(t, filepath.Join(databaseModule, "go.mod"), "module go.putnami.dev/database\n\ngo 1.21\n")
	binding := func(mode string) string {
		return envDatabaseTestBindings + `={"protocolVersion":1` + mode + `,"databases":{}}`
	}
	cases := []struct {
		name    string
		project string
		env     []string
		marked  bool
	}{
		{name: "no binding", project: usesDatabase, env: []string{"HOME=/home/dev"}, marked: true},
		{name: "a binding in the auto mode", project: usesDatabase, env: []string{binding(`,"mode":"auto"`)}, marked: true},
		{name: "a binding in the require mode", project: usesDatabase, env: []string{binding(`,"mode":"require"`)}},
		{name: "a binding that states no mode", project: usesDatabase, env: []string{binding("")}},
		{name: "a binding in the skip mode", project: usesDatabase, env: []string{binding(`,"mode":"skip"`)}},
		{
			name: "a binding in the skip mode that names a database", project: usesDatabase, marked: true,
			env: []string{envDatabaseTestBindings + `={"protocolVersion":1,"mode":"skip","databases":{"main":{"dsn":"postgres://localhost/x"}}}`},
		},
		{name: "the test provider's own module", project: databaseModule, env: nil, marked: true},
		{name: "a binding the provider cannot read", project: usesDatabase, env: []string{envDatabaseTestBindings + "=not json"}},
		{name: "on CI", project: usesDatabase, env: []string{"CI=true"}},
		{name: "a module without the test provider", project: noDatabase, env: nil},
		{name: "no go.mod", project: t.TempDir(), env: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := unreadSkipsHostDependence(tc.env, tc.project)
			if marked := got != ""; marked != tc.marked {
				t.Fatalf("unreadSkipsHostDependence = %q, want marked = %v", got, tc.marked)
			}
		})
	}
}

// A solo run with `--test-json=false` on a module that requires the test
// provider carries the mark and closes its summary with it; a module that
// does not carries none.
func TestRun_APlainTranscriptThatMaySkipADatabaseSuiteIsMarked(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "test-database-binding", "a-result-that-skipped-a-database-suite-is-not-cached")
	t.Setenv("CI", "")
	t.Setenv(envDatabaseTestBindings, "")
	run := func(goMod string) map[string]any {
		t.Helper()
		dir := t.TempDir()
		mustWrite(t, filepath.Join(dir, "go.mod"), goMod)
		mockGoCommand(t, func(_ string, _ []string, _ string, _ []string) ([]byte, error) {
			return []byte("ok  \texample.com/store\t0.010s\n"), nil
		})
		ctx := &pctx.Context{
			WorkspaceRoot: dir,
			OutputPath:    t.TempDir(),
			Project:       pctx.Project{Name: "store", FullPath: dir},
			Params:        pctx.Params{"coverage": json.RawMessage(`false`), "test-json": json.RawMessage(`false`)},
		}
		events := captureJobEvents(t, func(emit *jsonl.Emitter) {
			status, data, err := Run(ctx, emit, nil)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			emit.Result(status, data)
		})
		data, _ := eventsOfType(events, "result")[0]["data"].(map[string]any)
		var summary string
		for _, event := range eventsOfType(events, "summary") {
			summary, _ = event["message"].(string)
		}
		data["summary"] = summary
		return data
	}

	data := run("module example.com/store\n\ngo 1.21\n\nrequire go.putnami.dev/database v0.0.0\n")
	reason, _ := data["hostDependence"].(string)
	if data["status"] != "OK" || !strings.Contains(reason, "--test-json=false") {
		t.Fatalf("result = %v, want OK marked host-dependent", data)
	}
	if summary, _ := data["summary"].(string); !strings.HasSuffix(summary, reason) {
		t.Errorf("summary = %q, want it closed by %q", summary, reason)
	}

	data = run("module example.com/pure\n\ngo 1.21\n")
	if _, marked := data["hostDependence"]; marked {
		t.Errorf("a module without the test provider is marked: %v", data)
	}
}

// goTestArgs returns the arguments of every `go test` a run makes. `go list`
// answers listed, or the fixture module of its directory when listed is "".
func goTestArgs(t *testing.T, listed, output string) *[][]string {
	t.Helper()
	var calls [][]string
	mockGoCommandRaw(t, func(_ string, args []string, dir string, _ []string) ([]byte, error) {
		switch args[0] {
		case "list":
			if listed != "" {
				return []byte(listed + "\n"), nil
			}
			return []byte("example.com/" + filepath.Base(dir) + "\n"), nil
		case "env":
			return json.Marshal(map[string]string{"GOOS": "linux", "CC": "gcc"})
		}
		calls = append(calls, append([]string(nil), args...))
		return []byte(output), nil
	})
	return &calls
}

// countOf is the value of -count in args, or "" when it has none.
func countOf(args []string) string {
	if i := slices.Index(args, "-count"); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

// Go's test cache keys on the binding a suite reads, not on whether its
// database answered, so a run that may skip a suite without its test
// database turns it off: the solo, batched and race runs of a module that
// requires the test provider pass -count 1, unless the run states a count;
// a module that does not keeps the cache.
func TestGoTestCacheIsOffWhereASuiteMaySkipWithoutItsDatabase(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "test-database-binding", "a-result-that-skipped-a-database-suite-is-not-cached")
	t.Setenv("CI", "")
	t.Setenv(envDatabaseTestBindings, "")
	const usesDatabase = "require go.putnami.dev/database v0.0.0\n"
	output := event("pass", "example.com/x", "", "") + "\n"

	solo := func(goModExtra string, params pctx.Params) string {
		t.Helper()
		dir := t.TempDir()
		mustWrite(t, filepath.Join(dir, "go.mod"), "module example.com/"+filepath.Base(dir)+"\n\ngo 1.21\n\n"+goModExtra)
		calls := goTestArgs(t, "", output)
		params["coverage"] = json.RawMessage(`false`)
		ctx := &pctx.Context{WorkspaceRoot: dir, OutputPath: t.TempDir(), Project: pctx.Project{Name: "x", FullPath: dir}, Params: params}
		captureJobEvents(t, func(emit *jsonl.Emitter) {
			if _, _, err := Run(ctx, emit, nil); err != nil {
				t.Fatalf("Run: %v", err)
			}
		})
		if len(*calls) != 1 {
			t.Fatalf("go test calls = %v, want one", *calls)
		}
		return countOf((*calls)[0])
	}
	if got := solo(usesDatabase, pctx.Params{}); got != "1" {
		t.Errorf("solo -count = %q, want 1", got)
	}
	if got := solo(usesDatabase, pctx.Params{"count": json.RawMessage(`"3"`)}); got != "3" {
		t.Errorf("solo -count with --count 3 = %q, want 3", got)
	}
	if got := solo("", pctx.Params{}); got != "" {
		t.Errorf("solo -count without the test provider = %q, want none", got)
	}

	ctx := makeBatchTestContext(t, false)
	mustWrite(t, filepath.Join(ctx.WorkspaceRoot, "a", "go.mod"), "module example.com/a\n\ngo 1.25.7\n\n"+usesDatabase)
	calls := goTestArgs(t, "", output)
	captureJobEvents(t, func(emit *jsonl.Emitter) {
		if _, _, err := runBatch(ctx, emit); err != nil {
			t.Fatalf("runBatch: %v", err)
		}
	})
	if len(*calls) == 0 {
		t.Fatal("the batch ran no go test")
	}
	for _, args := range *calls {
		if got := countOf(args); got != "1" {
			t.Errorf("batch go test %v: -count = %q, want 1", args, got)
		}
	}

	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "go.mod"), "module racemod\n\ngo 1.21\n\n"+usesDatabase)
	onHost(t, "linux", true)
	calls = goTestArgs(t, "racemod/internal/x", event("pass", "racemod/internal/x", "", "")+"\n")
	if status, _, jobErr := runRaceForResult(t, raceContext(t, dir, []string{"internal/x/y.go"}, nil)); status != "OK" || jobErr != nil {
		t.Fatalf("RunRace = %q, error %v; want OK", status, jobErr)
	}
	if len(*calls) != 1 || countOf((*calls)[0]) != "1" {
		t.Errorf("race go test calls = %v, want one with -count 1", *calls)
	}
}
