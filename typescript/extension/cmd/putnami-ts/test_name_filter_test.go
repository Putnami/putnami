package main

import (
	"encoding/json"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

// --test-name-pattern reaches the test parameters under its flag and its
// option name, beside -t (--test).
func TestTestParamsFromContextReadsTestNamePattern(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "test-name-filter", "the-pattern-reaches-bun-test")
	for _, tc := range []struct {
		params      pctx.Params
		wantPattern string
		wantTest    string
	}{
		{pctx.Params{}, "", ""},
		{pctx.Params{"test-name-pattern": json.RawMessage(`"auth.*login"`)}, "auth.*login", ""},
		{pctx.Params{"testNamePattern": json.RawMessage(`"auth.*login"`)}, "auth.*login", ""},
		{pctx.Params{"test": json.RawMessage(`"auth"`)}, "", "auth"},
	} {
		got := testParamsFromContext(&pctx.Context{Params: tc.params})
		if got.TestNamePattern != tc.wantPattern || got.Test != tc.wantTest {
			t.Errorf("params %v: TestNamePattern, Test = %q, %q; want %q, %q", tc.params, got.TestNamePattern, got.Test, tc.wantPattern, tc.wantTest)
		}
	}
}

// --test-name-pattern is a flag of the test command, as -t is: the flags of a
// task's owning command enter its cache key, so the filter keys the test-run
// task the way -t does.
func TestTestNamePatternIsAFlagOfTheTestCommand(t *testing.T) {
	flags := readTscManifest(t).Commands["test"].Flags
	for _, name := range []string{"test-name-pattern", "test"} {
		if _, ok := flags[name]; !ok {
			t.Errorf("the test command declares no %s flag", name)
		}
	}
}

// Two different filters fail the solo and the batched task before any suite
// runs, naming both flags.
func TestRunTestFailsOnConflictingNameFilters(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "test-name-filter", "conflicting-filters-fail-the-task")
	conflict := pctx.Params{
		"test-name-pattern": json.RawMessage(`"login"`),
		"test":              json.RawMessage(`"logout"`),
	}

	solo, _ := makeTestCtx(t)
	solo.Params = conflict
	status, _, err := runTest(solo, jsonl.New(), nil)
	if status != "FAILED" || err == nil || !strings.Contains(err.Error(), "--test-name-pattern") {
		t.Errorf("solo: runTest = %q, %v; want FAILED naming both flags", status, err)
	}

	batch, _ := makeTestCtx(t)
	batch.Params = conflict
	batch.SelectedProjects = []pctx.ProjectRef{{ID: "@test/pkg", Path: "project"}}
	status, _, err = runTest(batch, jsonl.New(), nil)
	if status != "FAILED" || err == nil || !strings.Contains(err.Error(), "--test-name-pattern") {
		t.Errorf("batch: runTest = %q, %v; want FAILED naming both flags", status, err)
	}
}
