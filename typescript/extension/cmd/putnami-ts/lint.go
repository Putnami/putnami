package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/typescript/extension/internal/lint"
	"go.putnami.dev/typescript/extension/internal/parse"
)

// runLint executes the no-fix (read-only) lint path. A project that lints
// with ESLint runs ESLint without fixes (runESLint); any other runs a single
// `biome check` pass that combines the formatter and linter in one file scan. The fix
// (writer) path is handled by the distinct runLintFormat + runLintCheck phases
// so auto-fix write behavior is preserved exactly.
func runLint(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
	if len(ctx.SelectedProjects) > 0 {
		return runLintBatch(ctx, lintBatchCombined)
	}
	projectPath := filepath.Join(ctx.WorkspaceRoot, ctx.Project.Path)
	linter, err := projectLinter(ctx.Params, projectPath)
	if err != nil {
		return "FAILED", nil, err
	}
	if linter == lint.LinterESLint {
		return runESLint(ctx, emit, false)
	}
	maxDiagnostics := ctx.Params.Int("max-diagnostics", 10, "maxDiagnostics")
	diagnosticLevel := ctx.Params.String("diagnostic-level", "diagnosticLevel")

	biomeBin, err := resolveBiomeBinFn(projectPath, ctx.WorkspaceRoot)
	if err != nil {
		return "FAILED", nil, err
	}

	configPath := resolveBiomeConfigFn(projectPath, ctx.WorkspaceRoot, ctx.Extension.Root)

	// Single combined pass: `biome check` runs the formatter and the linter in
	// one file scan, replacing the previous separate `biome format` +
	// `biome lint` invocations that each scanned the project independently.
	// Biome reports every diagnostic and the job shows the first ones, as a
	// batch does, so the fix hint reads the whole report.
	emit.Progress(1, 1, "Formatting and linting code")
	emit.PhaseStart("lint")
	report, ok, err := lint.CheckAll(biomeBin, projectPath, configPath, -1, diagnosticLevel)
	if err != nil {
		emit.PhaseEnd("lint", "failed")
		return "FAILED", nil, err
	}
	emitBiomeDiagnostics(emit, capDiagnostics(report, biomeDisplayMax(maxDiagnostics)))
	skipFailures, skipWarnings := 0, 0
	if skipGuardEnabled(ctx.Params) {
		skipFailures, skipWarnings = runSkipGuard(emit, ctx.WorkspaceRoot, projectPath)
	}
	if !ok || skipFailures > 0 {
		emitFixHint(emit, ctx.Project.Name, report)
		emit.PhaseEnd("lint", "failed")
		return "FAILED", nil, nil
	}
	emit.PhaseEnd("lint", "success")

	emit.Log("info", "Lint completed for "+ctx.Project.Name)

	// Summary
	errors := report.Summary.Errors
	warnings := report.Summary.Warnings + skipWarnings
	var parts []string
	if errors > 0 {
		parts = append(parts, fmt.Sprintf("%d error%s", errors, plural(errors)))
	}
	if warnings > 0 {
		parts = append(parts, fmt.Sprintf("%d warning%s", warnings, plural(warnings)))
	}
	if len(parts) > 0 {
		emit.Summary(join(parts, ", "))
	}

	return "OK", nil, nil
}

func runLintFormat(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
	if len(ctx.SelectedProjects) > 0 {
		return runLintBatch(ctx, lintBatchFormat)
	}
	projectPath := filepath.Join(ctx.WorkspaceRoot, ctx.Project.Path)
	linter, err := projectLinter(ctx.Params, projectPath)
	if err != nil {
		return "FAILED", nil, err
	}
	if linter == lint.LinterESLint {
		return skipBiomeFormatter(ctx, emit)
	}
	fix := ctx.Params.Bool("fix", true)

	biomeBin, err := resolveBiomeBinFn(projectPath, ctx.WorkspaceRoot)
	if err != nil {
		return "FAILED", nil, err
	}

	configPath := resolveBiomeConfigFn(projectPath, ctx.WorkspaceRoot, ctx.Extension.Root)

	emit.PhaseStart("format")
	report, ok, err := lint.Format(biomeBin, projectPath, configPath, fix)
	if err != nil {
		emit.PhaseEnd("format", "failed")
		return "FAILED", nil, err
	}
	// The summary goes first: a run that reports many diagnostics keeps it
	// within the task's retained events.
	emitRewrittenSummary(emit, ctx.Project.Name, report.Rewritten)
	emitBiomeDiagnostics(emit, report)

	status := "success"
	if !ok {
		status = "failed"
		if !fix {
			emitFixHint(emit, ctx.Project.Name, report)
		}
	}
	emit.PhaseEnd("format", status)

	if !ok {
		return "FAILED", nil, nil
	}
	return "OK", nil, nil
}

func runLintCheck(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
	if len(ctx.SelectedProjects) > 0 {
		return runLintBatch(ctx, lintBatchCheck)
	}
	projectPath := filepath.Join(ctx.WorkspaceRoot, ctx.Project.Path)
	fix := ctx.Params.Bool("fix", true)
	linter, err := projectLinter(ctx.Params, projectPath)
	if err != nil {
		return "FAILED", nil, err
	}
	if linter == lint.LinterESLint {
		return runESLint(ctx, emit, fix)
	}
	maxDiagnostics := ctx.Params.Int("max-diagnostics", 10, "maxDiagnostics")
	diagnosticLevel := ctx.Params.String("diagnostic-level", "diagnosticLevel")

	biomeBin, err := resolveBiomeBinFn(projectPath, ctx.WorkspaceRoot)
	if err != nil {
		return "FAILED", nil, err
	}

	configPath := resolveBiomeConfigFn(projectPath, ctx.WorkspaceRoot, ctx.Extension.Root)

	emit.PhaseStart("lint")
	report, ok, err := lint.Check(biomeBin, projectPath, configPath, fix, unsafeFixes(ctx.Params), maxDiagnostics, diagnosticLevel)
	if err != nil {
		emit.PhaseEnd("lint", "failed")
		return "FAILED", nil, err
	}
	// The summary goes first: a run that reports many diagnostics keeps it
	// within the task's retained events.
	emitRewrittenSummary(emit, ctx.Project.Name, report.Rewritten)
	emitBiomeDiagnostics(emit, report)
	if skipGuardEnabled(ctx.Params) {
		if failures, _ := runSkipGuard(emit, ctx.WorkspaceRoot, projectPath); failures > 0 {
			ok = false
		}
	}

	status := "success"
	if !ok {
		status = "failed"
		if !fix {
			emitFixHint(emit, ctx.Project.Name, report)
		}
	}
	emit.PhaseEnd("lint", status)

	if !ok {
		return "FAILED", nil, nil
	}
	return "OK", nil, nil
}

// biomeDefaultMaxDiagnostics is the number of diagnostics Biome shows when the
// command names none.
const biomeDefaultMaxDiagnostics = 20

// biomeDisplayMax is the number of diagnostics a lint job shows for the
// max-diagnostics parameter: the parameter when positive, else Biome's default.
func biomeDisplayMax(maxDiagnostics int) int {
	if maxDiagnostics > 0 {
		return maxDiagnostics
	}
	return biomeDefaultMaxDiagnostics
}

// fixHint names the command that applies the fixes a lint that wrote nothing
// reports. A lint writes nothing with --fix=false, the default when CI is set.
func fixHint(project string) string {
	return "lint --fix, the default outside CI, applies the fixes reported here: run `putnami lint --fix --projects " +
		project + "` and commit the result"
}

// reportsAFix reports whether a fixing lint applies a fix for one of
// diagnostics.
func reportsAFix(diagnostics []parse.BiomeDiagnostic) bool {
	return slices.ContainsFunc(diagnostics, lint.FixApplies)
}

// emitFixHint names, on a failed lint that wrote nothing, the command that
// applies the fixes report holds, when it holds one.
func emitFixHint(emit *jsonl.Emitter, project string, report parse.BiomeReport) {
	if reportsAFix(report.Diagnostics) {
		emit.Diagnostic("info", fixHint(project), "", 0)
	}
}

// rewrittenSummaryMaxFiles is the number of rewritten files a summary names;
// it counts the others, so the summary stays within a task's retained events.
const rewrittenSummaryMaxFiles = 500

// rewrittenSummary names, in a summary every output mode prints, the files a
// fixing lint of project rewrote, the first rewrittenSummaryMaxFiles of them,
// or is "" when it rewrote none.
func rewrittenSummary(project string, files []string) string {
	if len(files) == 0 {
		return ""
	}
	lines := []string{fmt.Sprintf("lint --fix rewrote %d file%s in %s; review the change and commit it:", len(files), plural(len(files)), project)}
	for _, file := range files[:min(len(files), rewrittenSummaryMaxFiles)] {
		lines = append(lines, "  "+file)
	}
	if more := len(files) - rewrittenSummaryMaxFiles; more > 0 {
		lines = append(lines, fmt.Sprintf("  and %d more", more))
	}
	return strings.Join(lines, "\n")
}

// emitRewrittenSummary emits rewrittenSummary with visibility "always", which
// prints it even when the task succeeds.
func emitRewrittenSummary(emit *jsonl.Emitter, project string, files []string) {
	if summary := rewrittenSummary(project, files); summary != "" {
		emit.SummaryWithData(summary, map[string]any{"visibility": "always"})
	}
}

func emitBiomeDiagnostics(emit *jsonl.Emitter, report parse.BiomeReport) {
	for _, d := range report.Diagnostics {
		emit.DiagnosticWithCode(d.Severity, d.Description, d.File, d.Line, d.Column, d.Category)
	}
	if report.Summary.Errors > 0 {
		emit.Metric("lint-errors", report.Summary.Errors, "count")
	}
	if report.Summary.Warnings > 0 {
		emit.Metric("lint-warnings", report.Summary.Warnings, "count")
	}
	if report.Summary.Infos > 0 {
		emit.Metric("lint-infos", report.Summary.Infos, "count")
	}
}

func plural(n int) string {
	if n != 1 {
		return "s"
	}
	return ""
}

func join(parts []string, sep string) string {
	result := ""
	for i, p := range parts {
		if i > 0 {
			result += sep
		}
		result += p
	}
	return result
}

// unsafeFixesParam is the lint flag that lets the writing pass apply Biome's
// unsafe fixes as well as its safe ones.
const unsafeFixesParam = "unsafe-fixes"

// unsafeFixes reports whether the lint applies Biome's unsafe fixes. They can
// change what the code means, so they apply only when asked for.
func unsafeFixes(params pctx.Params) bool {
	return params.Bool(unsafeFixesParam, false, "unsafeFixes")
}
