package main

import (
	"fmt"
	"path/filepath"
	"strings"

	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/typescript/extension/internal/build"
	"go.putnami.dev/typescript/extension/internal/parse"
	"go.putnami.dev/typescript/extension/internal/testjob"
)

// runTestTypes type-checks every TypeScript file of the project, tests
// included, without emitting. Bun strips types when it runs a test and the
// types phase reads only src, bin and .gen, so this step is the one that
// fails on a type error, or an unused @ts-expect-error, in a test. A project
// whose test runner is Vitest or Jest is checked with its own tsconfig's
// compiler options, where the runner's globals are declared. The
// type-checker parameter chooses tsc or bun check; unset, bun check runs when
// the Bun that runs the task supports it, and tsc otherwise.
func runTestTypes(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
	projectPath := filepath.Join(ctx.WorkspaceRoot, ctx.Project.Path)
	bunBin, err := resolveBunBin()
	if err != nil {
		return "FAILED", nil, err
	}

	runner, err := testjob.ResolveRunner(projectPath, ctx.Params.String("runner"))
	if err != nil {
		return "FAILED", nil, err
	}

	checker, err := build.ResolveTypeChecker(ctx.Params.String("type-checker"), bunBin, projectPath)
	if err != nil {
		return "FAILED", nil, err
	}

	emit.PhaseStart("typecheck")
	result, err := build.RunTypeCheck(bunBin, projectPath, typesBuildInfoDir(ctx.CacheRoot, "test-types", ctx.Project.Path), runner != testjob.RunnerBun, checker)
	if err != nil {
		emit.PhaseEnd("typecheck", "failed")
		return "FAILED", nil, err
	}
	if !result.Success {
		// The explanation goes first: a summary that shows only the first
		// diagnostics of a long failure still shows it.
		if hint := unlistedFilesHint(build.ReadProjectTsConfigScope(projectPath), result.Diagnostics); hint != "" {
			emit.Diagnostic("info", hint, "", 0)
		}
		for _, d := range result.Diagnostics {
			emit.DiagnosticWithCode(d.Category, d.Message, d.File, d.Line, d.Column, d.Code)
		}
		if len(result.Diagnostics) == 0 && result.RawOutput != "" {
			emit.Log("error", result.RawOutput)
		}
		emit.PhaseEnd("typecheck", "failed")
		return "FAILED", nil, nil
	}
	emit.PhaseEnd("typecheck", "success")
	return "OK", nil, nil
}

// unlistedFilesHint explains a diagnostic in a file the include of the
// project's tsconfig.json does not list: the step checks every TypeScript file
// of the project and the files they import. A project file that the exclude
// of tsconfig.json can leave out is named with that remedy; a file outside
// the project, or one already excluded, is checked because a checked file
// imports it, and is named with that cause and the exclude that leaves the
// importing file out; a test file, which the exclude
// cannot leave out, is named as always checked. It is "" when every diagnostic is
// in a listed file, or the project's tsconfig.json lists no include.
func unlistedFilesHint(scope build.TsConfigScope, diagnostics []parse.TscDiagnostic) string {
	if !scope.Found || scope.Include == nil {
		return ""
	}
	var excludable, imported, tests []string
	seen := map[string]bool{}
	for _, d := range diagnostics {
		if d.File == "" || seen[d.File] || scope.Lists(d.File) {
			continue
		}
		seen[d.File] = true
		rel := filepath.ToSlash(d.File)
		switch {
		case rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(d.File) || scope.Excludes(rel):
			imported = append(imported, d.File)
		case build.IsTestFile(rel):
			tests = append(tests, d.File)
		default:
			excludable = append(excludable, d.File)
		}
	}
	if len(excludable) == 0 && len(imported) == 0 && len(tests) == 0 {
		return ""
	}
	parts := []string{"test~types checks every TypeScript file of the project, and the files they import, not only those the include of tsconfig.json lists."}
	if len(excludable) > 0 {
		parts = append(parts, fmt.Sprintf("%s is not listed there: to leave a project file out, such as a root playwright.config.ts, add it to the exclude of the project's tsconfig.json.",
			strings.Join(excludable, ", ")))
	}
	if len(tests) > 0 {
		parts = append(parts, fmt.Sprintf("%s is a test file, which test~types checks whatever the exclude of tsconfig.json says.", strings.Join(tests, ", ")))
	}
	if len(imported) > 0 {
		parts = append(parts, fmt.Sprintf("%s is checked because a checked file imports it: leave out the project file that imports it, such as a root playwright.config.ts, by adding it to the exclude of the project's tsconfig.json.", strings.Join(imported, ", ")))
	}
	return strings.Join(parts, " ")
}
