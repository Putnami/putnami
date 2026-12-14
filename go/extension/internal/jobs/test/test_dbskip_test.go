package test

import (
	"encoding/json"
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

// The suites a transcript skipped with the test provider's marker are named
// once each, across the transcripts of a batch, in one line; other skips and
// passing suites are not.
func TestSkippedSuitesWithoutATestDatabaseAreSummarized(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "test-environment", "suites-skipped-without-a-test-database-are-summarized")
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

	names := skippedWithoutTestDatabase(first, second)
	want := []string{"example.com/a.TestRepo", "example.com/b.TestStore/insert"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("skipped = %v, want %v", names, want)
	}
	line := skippedSuitesLine(names)
	if !strings.HasPrefix(line, "2 suite(s) skipped") || !strings.Contains(line, "example.com/a.TestRepo, example.com/b.TestStore/insert.") {
		t.Errorf("line = %q", line)
	}
	if skippedSuitesLine(nil) != "" {
		t.Error("a run that skipped nothing has a line")
	}
}

// A long list names the first suites and counts the rest.
func TestSkippedSuitesLineIsBounded(t *testing.T) {
	var names []string
	for i := range 12 {
		names = append(names, "p.Test"+string(rune('A'+i)))
	}
	line := skippedSuitesLine(names)
	if !strings.HasPrefix(line, "12 suite(s)") || !strings.Contains(line, "p.TestJ and 2 more.") || strings.Contains(line, "p.TestK") {
		t.Errorf("line = %q", line)
	}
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

// unavailableServiceWarnings counts the warning diagnostics with the
// service-unavailable code among events.
func unavailableServiceWarnings(events []map[string]any) int {
	warnings := 0
	for _, diagnostic := range eventsOfType(events, "diagnostic") {
		if diagnostic["code"] == skippedSuitesCode && diagnostic["severity"] == "warning" {
			warnings++
		}
	}
	return warnings
}

// The batch charges a suite skipped without a test database to the member
// that owns its package, as one service-unavailable warning, and a suite whose
// package no member owns to every member; a member with no such suite carries
// none. The CLI reads the member's own diagnostics, so a member that carries
// the warning is not cached.
func TestRunBatch_ChargesSuitesSkippedWithoutATestDatabaseToTheirMember(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "test-environment",
		"a-batch-member-that-skipped-a-database-suite-carries-the-warning")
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
			want: map[string]string{"/a": "example.com/a.TestStore"},
		},
		{
			name: "a suite no member owns",
			output: append(skipEvents("example.com/c", "TestOther"),
				event("pass", "example.com/a", "", ""),
				event("pass", "example.com/b", "", "")),
			want: map[string]string{"/a": "example.com/c.TestOther", "/b": "example.com/c.TestOther"},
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
			events := captureJobEvents(t, func(emit *jsonl.Emitter) {
				_, data, runErr = runBatch(ctx, emit)
			})
			if runErr != nil {
				t.Fatalf("runBatch: %v", runErr)
			}
			if got := unavailableServiceWarnings(events); got != 0 {
				t.Errorf("group stream carries %d %s warning(s), want them on the members only", got, skippedSuitesCode)
			}
			for _, result := range data["batchResults"].([]batchProjectResult) {
				want := tc.want[result.ProjectID]
				var lines []string
				for _, diagnostic := range result.Diagnostics {
					if diagnostic.Category == skippedSuitesCode && diagnostic.Severity == "warning" {
						lines = append(lines, diagnostic.Description)
					}
				}
				switch {
				case want == "" && len(lines) != 0:
					t.Errorf("%s carries %v, want no %s warning", result.ProjectID, lines, skippedSuitesCode)
				case want != "" && (len(lines) != 1 || !strings.Contains(lines[0], want) || result.Summary.Warnings < 1):
					t.Errorf("%s warnings = %v (summary %d), want one naming %s", result.ProjectID, lines, result.Summary.Warnings, want)
				}
			}
		})
	}
}

// The race step reports a suite it skipped without a test database as the
// test step does, so its result is not cached either.
func TestRunRace_SuitesSkippedWithoutATestDatabaseCarryTheWarning(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "test-environment",
		"a-race-run-that-skipped-a-database-suite-carries-the-warning")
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
	if got := unavailableServiceWarnings(events); got != 1 {
		t.Errorf("race %s warnings = %d, want 1", skippedSuitesCode, got)
	}
}

// A plain-text transcript names no skipped suite, so a module that is or
// requires the test provider, tested where a suite whose database does not
// answer is skipped rather than failed, carries the unnamed warning: the run's
// test database mode is not require, and there is no binding, one in the auto
// mode, or one in the skip mode that names a database.
func TestUnreadSkipsLine(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "test-environment",
		"a-plain-text-run-that-may-skip-a-database-suite-carries-the-warning")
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
		{name: "the require mode of the run", project: usesDatabase, env: []string{"PUTNAMI_TEST_DB_MODE=require"}},
		{name: "a module without the test provider", project: noDatabase, env: nil},
		{name: "no go.mod", project: t.TempDir(), env: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := unreadSkipsLine(tc.env, tc.project)
			if marked := got != ""; marked != tc.marked {
				t.Fatalf("unreadSkipsLine = %q, want marked = %v", got, tc.marked)
			}
		})
	}
}

// A solo run with `--test-json=false` on a module that requires the test
// provider carries the unnamed service-unavailable warning; a module that does
// not carries none.
func TestRun_APlainTranscriptThatMaySkipADatabaseSuiteCarriesTheWarning(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "test-environment",
		"a-plain-text-run-that-may-skip-a-database-suite-carries-the-warning")
	t.Setenv("CI", "")
	t.Setenv(envDatabaseTestBindings, "")
	run := func(goMod string) int {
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
		return unavailableServiceWarnings(events)
	}

	if got := run("module example.com/store\n\ngo 1.21\n\nrequire go.putnami.dev/database v0.0.0\n"); got != 1 {
		t.Errorf("a module that requires the test provider carries %d warning(s), want 1", got)
	}
	if got := run("module example.com/pure\n\ngo 1.21\n"); got != 0 {
		t.Errorf("a module without the test provider carries %d warning(s), want none", got)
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
	spectest.Proves(t, "go/go-project-toolchain", "test-environment",
		"a-run-that-may-skip-a-database-suite-turns-go-test-cache-off")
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
