package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/exec"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/typescript/extension/internal/parse"
)

// failBiomeResolution forces resolveBiomeBinFn to error for the test.
func failBiomeResolution(t *testing.T) {
	t.Helper()
	origBin := resolveBiomeBinFn
	origConfig := resolveBiomeConfigFn
	t.Cleanup(func() {
		resolveBiomeBinFn = origBin
		resolveBiomeConfigFn = origConfig
	})
	resolveBiomeBinFn = func(_, _ string) (string, error) { return "", errors.New("biome not found") }
	resolveBiomeConfigFn = func(_, _, _ string) string { return "" }
}

// ---- runLint ----

func TestRunLint_BiomeResolutionFails(t *testing.T) {
	failBiomeResolution(t)
	ctx, _ := makeTestCtx(t)

	status, _, err := runLint(ctx, jsonl.New(), nil)
	if err == nil {
		t.Fatal("expected error when biome resolution fails")
	}
	if status != "FAILED" {
		t.Errorf("expected FAILED, got %q", status)
	}
}

func TestRunLint_LintStepFails(t *testing.T) {
	mockBiomeResolution(t)

	// The combined `biome check` pass reports a lint diagnostic and exits 1.
	mockAllExec(t, func(_ string, _ []string, _ ...exec.Option) (*exec.Result, error) {
		return &exec.Result{Success: false, ExitCode: 1, Stdout: `{"diagnostics":[{"severity":"error","description":"unused var","file":"src/a.ts","line":1,"column":1,"category":"lint/correctness/noUnusedVariables"}]}`}, nil
	})

	ctx, _ := makeTestCtx(t)
	status, _, err := runLint(ctx, jsonl.New(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "FAILED" {
		t.Errorf("expected FAILED when lint step fails, got %q", status)
	}
}

// ---- runLintFormat ----

func TestRunLintFormat_BiomeResolutionFails(t *testing.T) {
	failBiomeResolution(t)
	ctx, _ := makeTestCtx(t)

	status, _, err := runLintFormat(ctx, jsonl.New(), nil)
	if err == nil {
		t.Fatal("expected error when biome resolution fails")
	}
	if status != "FAILED" {
		t.Errorf("expected FAILED, got %q", status)
	}
}

func TestRunLintFormat_Fails(t *testing.T) {
	mockBiomeResolution(t)

	// Non-success with diagnostics present but no stderr → ok=false, no error.
	mockAllExec(t, func(_ string, _ []string, _ ...exec.Option) (*exec.Result, error) {
		return &exec.Result{Success: false, ExitCode: 1, Stdout: `{"diagnostics":[{"severity":"error","description":"bad format","file":"src/a.ts","line":1,"column":1,"category":"format"}]}`}, nil
	})

	ctx, _ := makeTestCtx(t)
	status, _, err := runLintFormat(ctx, jsonl.New(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "FAILED" {
		t.Errorf("expected FAILED when format fails, got %q", status)
	}
}

// ---- runLintCheck ----

func TestRunLintCheck_BiomeResolutionFails(t *testing.T) {
	failBiomeResolution(t)
	ctx, _ := makeTestCtx(t)

	status, _, err := runLintCheck(ctx, jsonl.New(), nil)
	if err == nil {
		t.Fatal("expected error when biome resolution fails")
	}
	if status != "FAILED" {
		t.Errorf("expected FAILED, got %q", status)
	}
}

func TestRunLintCheck_Fails(t *testing.T) {
	mockBiomeResolution(t)

	mockAllExec(t, func(_ string, _ []string, _ ...exec.Option) (*exec.Result, error) {
		return &exec.Result{Success: false, ExitCode: 1, Stdout: `{"diagnostics":[{"severity":"error","description":"unused","file":"src/a.ts","line":2,"column":3,"category":"lint/correctness/noUnusedVariables"}]}`}, nil
	})

	ctx, _ := makeTestCtx(t)
	status, _, err := runLintCheck(ctx, jsonl.New(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "FAILED" {
		t.Errorf("expected FAILED when lint check fails, got %q", status)
	}
}

// Biome reports, in the shape of its JSON reporter, a finding with a safe fix,
// a format drift, a finding with no fix, and a finding of a test rule the
// writing pass skips, whose safe fix the fixing lint therefore never applies.
const (
	biomeSafeFixFinding = `{"category":"lint/style/useConst","severity":"error","message":"This let declares a variable that is only assigned once.","location":{"path":"project/src/a.ts","start":{"line":1,"column":1}},"advices":[{"start":{"line":1,"column":1},"end":{"line":1,"column":4},"text":"Safe fix: Use const instead."}]}`
	biomeFormatDrift    = `{"category":"format","severity":"error","message":"Formatter would have printed the following content:","location":{"path":"project/src/a.ts","start":{"line":0,"column":0}},"advices":[]}`
	biomeUnfixable      = `{"category":"lint/suspicious/noDoubleEquals","severity":"error","message":"Using == may be unsafe if you are relying on type coercion.","location":{"path":"project/src/b.ts","start":{"line":1,"column":5}},"advices":[]}`
	biomeSkippedRuleFix = `{"category":"lint/suspicious/noFocusedTests","severity":"error","message":"Don't focus the test.","location":{"path":"project/src/a.test.ts","start":{"line":1,"column":1}},"advices":[{"start":{"line":1,"column":1},"end":{"line":1,"column":5},"text":"Safe fix: Remove focus from test."}]}`
)

// biomeReport is a failed Biome JSON report holding findings.
func biomeReport(findings ...string) string {
	return fmt.Sprintf(`{"summary":{"errors":%d,"warnings":0,"infos":0},"diagnostics":[%s],"command":"check"}`,
		len(findings), strings.Join(findings, ","))
}

// lintMessages runs job and returns its status and the messages it emits.
func lintMessages(t *testing.T, ctx *pctx.Context, job func(*pctx.Context, *jsonl.Emitter, []string) (string, map[string]any, error)) (string, []string) {
	t.Helper()
	emit := jsonl.New()
	var messages []string
	emit.Observe(func(message string) { messages = append(messages, message) })
	status, _, err := job(ctx, emit, nil)
	if err != nil {
		t.Fatalf("lint job: %v", err)
	}
	return status, messages
}

// namesFixCommand reports whether one of messages names the command that
// applies the fixes of project.
func namesFixCommand(messages []string, project string) bool {
	return slices.ContainsFunc(messages, func(message string) bool {
		return strings.Contains(message, "`putnami lint --fix --projects "+project+"`")
	})
}

// A lint that writes nothing, the default with CI set, fails on a finding the
// fixing lint fixes and names the command that applies the fixes: a format
// drift or a Biome safe fix, past the diagnostics it shows too, an ESLint fix,
// and in a batch, on the failed projects with such a finding only.
func TestReadOnlyLintFailureNamesTheFixCommand(t *testing.T) {
	spectest.Proves(t, lintFeature, "lint", "a-read-only-lint-failure-names-the-command-that-applies-the-fixes")
	mockBiomeResolution(t)

	for name, findings := range map[string][]string{
		"a format drift": {biomeFormatDrift},
		"a safe fix":     {biomeSafeFixFinding},
		// The job shows one diagnostic, and the fix is the second.
		"a safe fix past the diagnostics shown": {biomeUnfixable, biomeSafeFixFinding},
	} {
		var calls [][]string
		mockAllExec(t, func(_ string, args []string, _ ...exec.Option) (*exec.Result, error) {
			calls = append(calls, args)
			return &exec.Result{Success: false, ExitCode: 1, Stdout: biomeReport(findings...)}, nil
		})
		ctx, _ := makeTestCtx(t)
		ctx.Params = pctx.Params{"max-diagnostics": []byte("1")}
		status, messages := lintMessages(t, ctx, runLint)
		if status != "FAILED" || !namesFixCommand(messages, "@test/pkg") {
			t.Errorf("%s: runLint = %q with %q, want FAILED naming `putnami lint --fix --projects @test/pkg`", name, status, messages)
		}
		if len(calls) != 1 || slices.Contains(calls[0], "--write") || !slices.Contains(calls[0], "--max-diagnostics=none") {
			t.Errorf("%s: biome ran %v, want one check that writes nothing and reports every diagnostic", name, calls)
		}
	}

	// An ESLint project reports a message that carries a fix.
	mockESLintResolution(t)
	ctx, root := makeTestCtx(t)
	ctx.Params = pctx.Params{"lint": []byte(`{"linter":"eslint"}`)}
	var eslintArgs []string
	mockAllExec(t, func(_ string, args []string, _ ...exec.Option) (*exec.Result, error) {
		eslintArgs = args
		return &exec.Result{Success: false, ExitCode: 1, Stdout: `[{"filePath":"` + filepath.ToSlash(filepath.Join(root, "project", "a.js")) +
			`","messages":[{"ruleId":"prefer-const","severity":2,"message":"use const","line":1,"column":5,"fix":{"range":[0,3],"text":"const"}}]}]`}, nil
	})
	if status, messages := lintMessages(t, ctx, runLint); status != "FAILED" || !namesFixCommand(messages, "@test/pkg") || slices.Contains(eslintArgs, "--fix") {
		t.Errorf("ESLint runLint = %q with %q, args %v; want FAILED without --fix, naming the fix command", status, messages, eslintArgs)
	}

	// In a batch, the failed project with a fix names it; its peers do not.
	batch, _ := makeLintBatchContext(t)
	mockAllExec(t, func(_ string, args []string, _ ...exec.Option) (*exec.Result, error) {
		if slices.Contains(args, "--write") {
			t.Errorf("the read-only batch ran a writer: %v", args)
		}
		return &exec.Result{Success: false, ExitCode: 1, Stdout: biomeReport(
			strings.ReplaceAll(biomeFormatDrift, "project/src", "packages/a/src"),
			strings.ReplaceAll(biomeUnfixable, "project/src", "packages/b/src"),
		)}, nil
	})
	_, data, err := runLintBatch(batch, lintBatchCombined)
	if err != nil {
		t.Fatal(err)
	}
	results := data["batchResults"].([]lintBatchProjectResult)
	if results[0].Status != "FAILED" || !namesFixCommand(descriptions(results[0].Diagnostics), "a") {
		t.Errorf("project a = %+v, want FAILED naming `putnami lint --fix --projects a`", results[0])
	}
	if results[1].Status != "FAILED" || namesFixCommand(descriptions(results[1].Diagnostics), "b") {
		t.Errorf("project b = %+v, want FAILED naming no fix command: it has nothing to fix", results[1])
	}
}

// A failure the fixing lint cannot fix names no command, and neither does a
// fixing lint, which already applied the fixes.
func TestLintFailureWithNothingToFixNamesNoCommand(t *testing.T) {
	spectest.Proves(t, lintFeature, "lint", "a-failure-with-nothing-to-fix-names-no-command")
	mockBiomeResolution(t)

	for name, findings := range map[string][]string{
		"a finding with no fix":              {biomeUnfixable},
		"a safe fix of a test rule it skips": {biomeSkippedRuleFix},
	} {
		mockAllExec(t, func(string, []string, ...exec.Option) (*exec.Result, error) {
			return &exec.Result{Success: false, ExitCode: 1, Stdout: biomeReport(findings...)}, nil
		})
		ctx, _ := makeTestCtx(t)
		if status, messages := lintMessages(t, ctx, runLint); status != "FAILED" || namesFixCommand(messages, "@test/pkg") {
			t.Errorf("%s: runLint = %q with %q, want FAILED naming no fix command", name, status, messages)
		}
	}

	// A fixing lint that still fails reports what it could not fix.
	mockAllExec(t, func(string, []string, ...exec.Option) (*exec.Result, error) {
		return &exec.Result{Success: false, ExitCode: 1, Stdout: biomeReport(biomeSafeFixFinding)}, nil
	})
	ctx, _ := makeTestCtx(t)
	ctx.Params = pctx.Params{"fix": []byte("true")}
	for name, job := range map[string]func(*pctx.Context, *jsonl.Emitter, []string) (string, map[string]any, error){
		"lint-format": runLintFormat, "lint-check": runLintCheck,
	} {
		if status, messages := lintMessages(t, ctx, job); status != "FAILED" || namesFixCommand(messages, "@test/pkg") {
			t.Errorf("fixing %s = %q with %q, want FAILED naming no fix command", name, status, messages)
		}
	}

	// An ESLint message without a fix.
	mockESLintResolution(t)
	ctx, root := makeTestCtx(t)
	ctx.Params = pctx.Params{"lint": []byte(`{"linter":"eslint"}`)}
	mockAllExec(t, func(string, []string, ...exec.Option) (*exec.Result, error) {
		return &exec.Result{Success: false, ExitCode: 1, Stdout: `[{"filePath":"` + filepath.ToSlash(filepath.Join(root, "project", "a.js")) +
			`","messages":[{"ruleId":"eqeqeq","severity":2,"message":"use ===","line":1,"column":5}]}]`}, nil
	})
	if status, messages := lintMessages(t, ctx, runLint); status != "FAILED" || namesFixCommand(messages, "@test/pkg") {
		t.Errorf("ESLint runLint = %q with %q, want FAILED naming no fix command", status, messages)
	}
}

// A failing lint shows the error that fails it, however many warnings Biome
// reports first, and counts what it leaves out: checking, fixing and in a batch.
func TestFailingLintShowsItsErrorsAndCountsTheRest(t *testing.T) {
	spectest.Proves(t, lintFeature, "lint", "a-failing-lint-shows-every-error-and-counts-what-it-leaves-out")
	mockBiomeResolution(t)
	report := func(root string) string {
		finding := `{"category":"lint/x","severity":"%s","message":"%s %d","location":{"path":"` + root + `/src/a.ts"}}`
		var findings []string
		for i := range 12 {
			findings = append(findings, fmt.Sprintf(finding, "warning", "warning", i))
		}
		findings = append(findings, fmt.Sprintf(finding, "error", "error", 0), fmt.Sprintf(finding, "error", "error", 1))
		return `{"summary":{"errors":2,"warnings":12,"infos":0},"command":"check","diagnostics":[` + strings.Join(findings, ",") + `]}`
	}
	check := func(name string, messages []string, shownWarnings int, notice string) {
		t.Helper()
		text := strings.Join(messages, "\n")
		if !strings.Contains(text, "error 0") || !strings.Contains(text, "error 1") {
			t.Errorf("%s hides an error: %q", name, messages)
		}
		if got := strings.Count(text, "warning "); got != shownWarnings {
			t.Errorf("%s shows %d warnings, want %d: %q", name, got, shownWarnings, messages)
		}
		if !strings.Contains(text, notice) {
			t.Errorf("%s does not say %q: %q", name, notice, messages)
		}
	}
	mockAllExec(t, func(_ string, args []string, _ ...exec.Option) (*exec.Result, error) {
		if !slices.Contains(args, "--max-diagnostics=none") {
			t.Errorf("biome caps its report: %v", args)
		}
		root := "project"
		if slices.Contains(args, "packages/a") {
			root = "packages/a"
		}
		return &exec.Result{Success: false, ExitCode: 1, Stdout: report(root)}, nil
	})
	for name, job := range map[string]func(*pctx.Context, *jsonl.Emitter, []string) (string, map[string]any, error){
		"lint": runLint, "lint-check": runLintCheck,
	} {
		ctx, _ := makeTestCtx(t)
		_, messages := lintMessages(t, ctx, job)
		check(name, messages, 8, "4 diagnostics left out (4 warnings): --max-diagnostics 14 shows every one")

		// An error is never the one left out, whatever the limit.
		ctx.Params = pctx.Params{"max-diagnostics": []byte("1")}
		_, messages = lintMessages(t, ctx, job)
		check(name+" --max-diagnostics 1", messages, 0, "12 diagnostics left out (12 warnings)")
	}
	batch, _ := makeLintBatchContext(t)
	_, data, err := runLintBatch(batch, lintBatchCheck)
	if err != nil {
		t.Fatal(err)
	}
	results := data["batchResults"].([]lintBatchProjectResult)
	check("a batch", descriptions(results[0].Diagnostics), 8, "4 diagnostics left out (4 warnings)")
	if len(results[1].Diagnostics) != 0 {
		t.Errorf("project b = %+v, want no diagnostic", results[1].Diagnostics)
	}
}

// descriptions returns the descriptions of diagnostics.
func descriptions(diagnostics []parse.BiomeDiagnostic) []string {
	out := make([]string, 0, len(diagnostics))
	for _, diagnostic := range diagnostics {
		out = append(out, diagnostic.Description)
	}
	return out
}
