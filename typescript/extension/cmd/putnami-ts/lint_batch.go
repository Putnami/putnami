package main

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/typescript/extension/internal/lint"
	"go.putnami.dev/typescript/extension/internal/parse"
)

const (
	lintBatchCombined = "combined"
	lintBatchFormat   = "format"
	lintBatchCheck    = "check"
)

type lintBatchProjectResult struct {
	ProjectID   string                  `json:"projectId"`
	Status      string                  `json:"status"`
	Diagnostics []parse.BiomeDiagnostic `json:"diagnostics,omitempty"`
	Summary     parse.BiomeSummary      `json:"summary,omitempty"`
	// Data carries visibleSummary, the files a fixing lint rewrote in the
	// project, which every output mode prints.
	Data map[string]any `json:"data,omitempty"`
	// fixable records that a fixing lint applies a fix for one of the
	// project's diagnostics, those past the display cap included.
	fixable bool
	// rewritten names the files a fixing lint rewrote in the project.
	rewritten []string
}

func runLintBatch(ctx *pctx.Context, mode string) (string, map[string]any, error) {
	projects := append([]pctx.ProjectRef(nil), ctx.SelectedProjects...)
	if len(projects) == 0 {
		return "FAILED", nil, fmt.Errorf("lint batch requires at least one selected project")
	}
	switch mode {
	case lintBatchCombined, lintBatchFormat, lintBatchCheck:
	default:
		return "FAILED", nil, fmt.Errorf("unsupported lint batch mode %q", mode)
	}
	maxDiagnostics := ctx.Params.Int("max-diagnostics", 10, "maxDiagnostics")
	diagnosticLevel := ctx.Params.String("diagnostic-level", "diagnosticLevel")

	// Biome's singleton default is 20 when the flag is omitted. The format
	// phase never consumes the command's max-diagnostics parameter, while the
	// check phases override that default only with a positive value.
	displayMaxDiagnostics := biomeDefaultMaxDiagnostics
	if mode != lintBatchFormat {
		displayMaxDiagnostics = biomeDisplayMax(maxDiagnostics)
	}

	// Each member lints with its own linter. The Biome members share one
	// Biome invocation; each ESLint member runs ESLint from its own directory,
	// where ESLint resolves that project's configuration.
	results := make([]lintBatchProjectResult, len(projects))
	var biomeProjects []pctx.ProjectRef
	var biomeIndexes, eslintIndexes []int
	for i, project := range projects {
		linter, err := projectLinter(ctx.Params, filepath.Join(ctx.WorkspaceRoot, project.Path))
		if err != nil {
			return "FAILED", nil, err
		}
		switch {
		case linter != lint.LinterESLint:
			biomeProjects = append(biomeProjects, project)
			biomeIndexes = append(biomeIndexes, i)
		case mode == lintBatchFormat:
			results[i] = lintBatchProjectResult{ProjectID: project.ID, Status: "OK"}
		default:
			eslintIndexes = append(eslintIndexes, i)
		}
	}
	fix := mode == lintBatchCheck && ctx.Params.Bool("fix", true)
	runESLintMembers(eslintIndexes, func(i int) {
		results[i] = eslintBatchResult(ctx.WorkspaceRoot, projects[i], fix, diagnosticLevel, displayMaxDiagnostics)
	})
	if len(biomeProjects) > 0 {
		biomeResults, err := runBiomeBatch(ctx, mode, biomeProjects, diagnosticLevel, displayMaxDiagnostics)
		if err != nil {
			return "FAILED", nil, err
		}
		for j, i := range biomeIndexes {
			results[i] = biomeResults[j]
		}
	}
	if mode != lintBatchFormat && skipGuardEnabled(ctx.Params) {
		addSkipGuardDiagnostics(ctx.WorkspaceRoot, projects, results, displayMaxDiagnostics)
	}
	// A batch that wrote nothing names, on each failed project whose findings
	// a fixing lint fixes, the command that applies the fixes.
	if mode == lintBatchCombined || !ctx.Params.Bool("fix", true) {
		for i := range results {
			if results[i].Status == "FAILED" && results[i].fixable {
				results[i].Diagnostics = append(results[i].Diagnostics,
					parse.BiomeDiagnostic{Severity: "info", Description: fixHint(projects[i].Name)})
			}
		}
	}
	for i := range results {
		if summary := rewrittenSummary(projects[i].Name, results[i].rewritten); summary != "" {
			results[i].Data = map[string]any{"visibleSummary": summary}
		}
	}
	// The subprocess itself succeeded in producing the split protocol. Per-job
	// failures stay in batchResults so the scheduler can preserve independent
	// DAG and cache outcomes without turning every peer into a process failure.
	return "OK", map[string]any{"batchResults": results}, nil
}

// runBiomeBatch runs one Biome invocation over the projects that lint with
// Biome and splits its report into one result per project, in their order.
func runBiomeBatch(
	ctx *pctx.Context,
	mode string,
	projects []pctx.ProjectRef,
	diagnosticLevel string,
	displayMaxDiagnostics int,
) ([]lintBatchProjectResult, error) {
	projectPaths := make([]string, 0, len(projects))
	for _, project := range projects {
		projectPaths = append(projectPaths, filepath.Join(ctx.WorkspaceRoot, project.Path))
	}

	biomeBin, err := resolveBiomeBinFn(projectPaths[0], ctx.WorkspaceRoot)
	if err != nil {
		return nil, err
	}
	configPath := resolveBiomeConfigFn(projectPaths[0], ctx.WorkspaceRoot, ctx.Extension.Root)

	var report parse.BiomeReport
	var ok bool
	switch mode {
	case lintBatchCombined:
		report, ok, err = lint.CheckAllProjects(
			biomeBin,
			projectPaths,
			ctx.WorkspaceRoot,
			configPath,
			-1,
			diagnosticLevel,
		)
	case lintBatchFormat:
		report, ok, err = lint.FormatProjects(
			biomeBin,
			projectPaths,
			ctx.WorkspaceRoot,
			configPath,
			ctx.Params.Bool("fix", true),
		)
	default:
		report, ok, err = lint.CheckProjects(
			biomeBin,
			projectPaths,
			ctx.WorkspaceRoot,
			configPath,
			ctx.Params.Bool("fix", true),
			unsafeFixes(ctx.Params),
			-1,
			diagnosticLevel,
		)
	}
	if err != nil {
		return nil, err
	}
	return splitBiomeBatchReport(ctx.WorkspaceRoot, projects, report, ok, displayMaxDiagnostics), nil
}

func splitBiomeBatchReport(
	workspaceRoot string,
	projects []pctx.ProjectRef,
	report parse.BiomeReport,
	toolSucceeded bool,
	maxDiagnostics int,
) []lintBatchProjectResult {
	results := make([]lintBatchProjectResult, len(projects))
	indexByID := make(map[string]int, len(projects))
	for i, project := range projects {
		results[i] = lintBatchProjectResult{ProjectID: project.ID, Status: "OK"}
		indexByID[project.ID] = i
	}

	type projectPrefix struct {
		id   string
		path string
	}
	prefixes := make([]projectPrefix, 0, len(projects))
	rootProjectID := ""
	for _, project := range projects {
		projectPath := filepath.ToSlash(filepath.Clean(project.Path))
		if projectPath == "." {
			rootProjectID = project.ID
			continue
		}
		prefixes = append(prefixes, projectPrefix{
			id:   project.ID,
			path: projectPath,
		})
	}
	sort.SliceStable(prefixes, func(i, j int) bool {
		return len(prefixes[i].path) > len(prefixes[j].path)
	})

	// projectOf returns the selected project a workspace-relative file lies
	// in, the deepest one, or "" for none.
	projectOf := func(file string) string {
		for _, prefix := range prefixes {
			if file == prefix.path || strings.HasPrefix(file, prefix.path+"/") {
				return prefix.id
			}
		}
		return rootProjectID
	}

	unattributedFailure := false
	for _, diagnostic := range report.Diagnostics {
		file := batchWorkspacePath(workspaceRoot, diagnostic.File)
		diagnostic.File = file
		projectID := projectOf(file)
		if projectID == "" {
			if diagnostic.Severity == "error" {
				unattributedFailure = true
			}
			for i := range results {
				appendBatchDiagnostic(&results[i], diagnostic, maxDiagnostics)
			}
			continue
		}
		appendBatchDiagnostic(&results[indexByID[projectID]], diagnostic, maxDiagnostics)
	}
	// Each rewritten file is named on its project, whatever the display cap:
	// a batch gives Biome only the selected projects' files.
	for _, rewritten := range report.Rewritten {
		file := batchWorkspacePath(workspaceRoot, rewritten)
		if projectID := projectOf(file); projectID != "" {
			i := indexByID[projectID]
			results[i].rewritten = append(results[i].rewritten, file)
		}
	}

	anyAttributedError := false
	if !toolSucceeded {
		for i := range results {
			if results[i].Summary.Errors > 0 {
				results[i].Status = "FAILED"
				anyAttributedError = true
			}
		}
	}
	if !toolSucceeded && (!anyAttributedError || unattributedFailure) {
		for i := range results {
			results[i].Status = "FAILED"
		}
	}
	return results
}

func appendBatchDiagnostic(result *lintBatchProjectResult, diagnostic parse.BiomeDiagnostic, maxDiagnostics int) {
	if lint.FixApplies(diagnostic) {
		result.fixable = true
	}
	switch diagnostic.Severity {
	case "error":
		result.Summary.Errors++
	case "warning":
		result.Summary.Warnings++
	default:
		result.Summary.Infos++
	}
	if maxDiagnostics <= 0 || len(result.Diagnostics) < maxDiagnostics {
		result.Diagnostics = append(result.Diagnostics, diagnostic)
	}
}

func batchWorkspacePath(workspaceRoot, path string) string {
	if path == "" {
		return ""
	}
	native := filepath.Clean(filepath.FromSlash(path))
	if filepath.IsAbs(native) {
		if rel, err := filepath.Rel(workspaceRoot, native); err == nil &&
			rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			native = rel
		}
	}
	return filepath.ToSlash(strings.TrimPrefix(filepath.Clean(native), "."+string(filepath.Separator)))
}
