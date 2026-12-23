package lint

import (
	"fmt"
	"strings"

	"go.putnami.dev/typescript/extension/internal/parse"
)

// reportEveryDiagnostic makes Biome report every diagnostic. Biome's own cap
// keeps the first ones in its order, so warnings could hide the error that
// fails the lint: the lint job chooses what it shows from the whole report.
const reportEveryDiagnostic = "--max-diagnostics=none"

// Check runs biome lint on the project.
func Check(biomeBin, projectPath, configPath string, fix, unsafe bool, diagnosticLevel string) (parse.BiomeReport, bool, error) {
	return CheckProjects(biomeBin, []string{projectPath}, "", configPath, fix, unsafe, diagnosticLevel)
}

// testRuleSkips keeps the writing pass from running Biome's test rules. Their
// fixes remove `.skip` and `.only`, which silently changes what runs and
// happens before the skip guard reads the file. The skip guard judges those
// calls instead. The built-in preset turns noSkippedTests off, but a workspace
// biome.json written before that still turns it on, and Biome turns
// noFocusedTests on by itself in a workspace that depends on a test framework.
var testRuleSkips = []string{"--skip=suspicious/noSkippedTests", "--skip=suspicious/noFocusedTests"}

// FixApplies reports whether a fixing lint applies a fix for d: the formatter
// rewrites a format drift, and the linter writes the safe fix Biome offers, or
// the fix ESLint offers, except for the test rules the writing pass skips. The
// formatting pass applies the safe fix of an assist action, such as the import
// order.
func FixApplies(d parse.BiomeDiagnostic) bool {
	if d.Category == "format" {
		return true
	}
	if !d.Fixable {
		return false
	}
	for _, skip := range testRuleSkips {
		if d.Category == "lint/"+strings.TrimPrefix(skip, "--skip=") {
			return false
		}
	}
	return true
}

// CheckProjects runs one Biome lint invocation over all selected roots. With
// fix, Biome writes its safe fixes, which never change what the code means.
// Its unsafe fixes can: the one for noNonNullAssertion turns `x!` into `x?.`,
// which changes the type of the expression and can break the type check of a
// file the lint reports as fixed. They apply only with unsafe as well. With
// fix, the report names the files the pass rewrote.
func CheckProjects(
	biomeBin string,
	projectPaths []string,
	workspaceRoot, configPath string,
	fix, unsafe bool,
	diagnosticLevel string,
) (parse.BiomeReport, bool, error) {
	args := []string{"lint", "--reporter=json", "--config-path=" + configPath, reportEveryDiagnostic}
	if fix {
		args = append(args, "--write")
		if unsafe {
			args = append(args, "--unsafe")
		}
		args = append(args, testRuleSkips...)
	}
	if diagnosticLevel != "" {
		args = append(args, "--diagnostic-level="+diagnosticLevel)
	}
	runDir, targets, err := biomeTargets(workspaceRoot, projectPaths, configPath, !fix)
	if err != nil {
		return parse.EmptyBiomeReport(), false, fmt.Errorf("biome lint: %w", err)
	}
	if len(targets) == 0 {
		return parse.EmptyBiomeReport(), true, nil
	}
	args = append(args, targets...)

	var before fileStates
	if fix {
		before = statTargets(runDir, targets)
	}
	result, err := runBiome(biomeBin, args, biomeExecOptions(runDir)...)
	if err != nil {
		return parse.EmptyBiomeReport(), false, err
	}

	report := parse.ParseBiomeOutput(result.Stdout)
	if fix {
		report.Rewritten = rewrittenFiles(runDir, workspaceRoot, before, statTargets(runDir, targets))
	}
	if !result.Success && len(report.Diagnostics) == 0 && strings.TrimSpace(result.Stderr) != "" {
		return report, false, fmt.Errorf("biome lint failed (exit %d): %s", result.ExitCode, strings.TrimSpace(result.Stderr))
	}
	return report, result.Success, nil
}
