package lint

import (
	"fmt"
	"strings"

	"go.putnami.dev/typescript/extension/internal/parse"
)

// CheckAll runs Biome's combined `check` command in read-only mode, which
// executes the formatter and the linter in a single file scan. It powers the
// no-fix lint path and replaces the previous two-pass `biome format` +
// `biome lint` invocations, which scanned and parsed the project twice.
//
// The configuration says whether assist runs, and its enforcement is
// disabled (`--enforce-assist=false`), so an unsorted import never fails a
// lint. With the default `warn` diagnostic level, assist findings are filtered
// out.
//
// CheckAll never writes: the fix (writer) path keeps using the distinct
// Format and Check writer phases.
func CheckAll(biomeBin, projectPath, configPath string, diagnosticLevel string) (parse.BiomeReport, bool, error) {
	return CheckAllProjects(biomeBin, []string{projectPath}, "", configPath, diagnosticLevel)
}

// CheckAllProjects runs one combined Biome check over all selected roots.
func CheckAllProjects(
	biomeBin string,
	projectPaths []string,
	workspaceRoot, configPath string,
	diagnosticLevel string,
) (parse.BiomeReport, bool, error) {
	args := []string{
		"check",
		"--reporter=json",
		"--config-path=" + configPath,
		"--enforce-assist=false",
		reportEveryDiagnostic,
	}
	if diagnosticLevel != "" {
		args = append(args, "--diagnostic-level="+diagnosticLevel)
	}
	runDir, targets, err := biomeTargets(workspaceRoot, projectPaths, configPath, true)
	if err != nil {
		return parse.EmptyBiomeReport(), false, fmt.Errorf("biome check: %w", err)
	}
	if len(targets) == 0 {
		return parse.EmptyBiomeReport(), true, nil
	}
	args = append(args, targets...)

	result, err := runBiome(biomeBin, args, biomeExecOptions(runDir)...)
	if err != nil {
		return parse.EmptyBiomeReport(), false, err
	}

	report := parse.ParseBiomeOutput(result.Stdout)
	if !result.Success && len(report.Diagnostics) == 0 && strings.TrimSpace(result.Stderr) != "" {
		return report, false, fmt.Errorf("biome check failed (exit %d): %s", result.ExitCode, strings.TrimSpace(result.Stderr))
	}
	return report, result.Success, nil
}
