package hooks

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.putnami.dev/sdk/extension/exec"
	"go.putnami.dev/typescript/extension/internal/project"
)

// The generate runner is the Bun command @putnami/application ships to run a
// project's preBuild hooks without the CLI (bin/putnami-generate.ts). The
// preBuild hooks run through it whenever the installed framework ships it, so
// the CLI and a standalone Bun project share one hook loop; invokeHook remains
// the loop of a framework release that predates the runner.
const (
	runnerPackage = "@putnami/application"
	runnerRelPath = "bin/putnami-generate.ts"
	// runnerSlack is the time the runner may take beyond the sum of its
	// hooks' own timeouts: its start, discovery and the summary.
	runnerSlack = 30 * time.Second
	// runnerProtocol is the version of the runner's flags and summary this
	// extension reads (RUNNER_PROTOCOL in the runner).
	runnerProtocol = 1
)

// runnerSummaryData is the data of the runner's summary event.
type runnerSummaryData struct {
	Protocol    *int              `json:"protocol"`
	Exports     map[string]string `json:"exports"`
	Assets      map[string]string `json:"assets"`
	HookCount   *int              `json:"hookCount"`
	Statuses    []string          `json:"statuses"`
	Unavailable []string          `json:"unavailable"`
}

// locateRunner returns the generate runner of the @putnami/application the
// project resolves, or "" when none ships it. It looks where the project's
// own dependencies resolve from, then under each hook's package, where an
// isolated linker installs the framework a hook depends on.
func locateRunner(workspaceRoot, projectPath string, found []discoveredHook) string {
	candidates := make([]string, 0, len(found)*2+4)
	for _, h := range found {
		if h.name == runnerPackage {
			candidates = append(candidates, h.extensionRoot)
		}
	}
	for _, dir := range resolutionDirs(workspaceRoot, projectPath) {
		candidates = append(candidates, filepath.Join(dir, "node_modules", filepath.FromSlash(runnerPackage)))
	}
	for _, h := range found {
		candidates = append(candidates, filepath.Join(h.extensionRoot, "node_modules", filepath.FromSlash(runnerPackage)))
	}
	for _, root := range candidates {
		path := filepath.Join(root, filepath.FromSlash(runnerRelPath))
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	return ""
}

// runnerFallbackNotice is the one diagnostic of a run whose framework ships
// no generate runner: it names the @putnami/application release it found, so
// the reader knows which upgrade puts the CLI and a Bun-only project on one
// hook loop.
func runnerFallbackNotice(workspaceRoot, projectPath string, found []discoveredHook) string {
	release := "is not installed where the project resolves it"
	for _, dir := range resolutionDirs(workspaceRoot, projectPath) {
		pkg, err := project.ReadPackageJSON(filepath.Join(dir, "node_modules", filepath.FromSlash(runnerPackage), "package.json"))
		if err == nil {
			version := pkg.Version
			if version == "" {
				version = "of an unknown version"
			}
			release = version + " ships no " + runnerRelPath
			break
		}
	}
	return fmt.Sprintf("%s %s: the CLI runs the %d preBuild hook(s) one by one instead of through putnami-generate; "+
		"upgrade %s to run them as a project without the CLI runs them", runnerPackage, release, len(found), runnerPackage)
}

// runnerTimeout bounds the runner by the hooks it runs: each hook's own
// timeout, or the default one, plus runnerSlack.
func runnerTimeout(found []discoveredHook) time.Duration {
	total := runnerSlack
	for _, h := range found {
		if h.hook != nil && h.hook.TimeoutMs > 0 {
			total += time.Duration(h.hook.TimeoutMs) * time.Millisecond
		} else {
			total += defaultHookTimeout
		}
	}
	return total
}

// runThroughRunner runs the preBuild hooks of a project through the generate
// runner and returns what they produced. The runner discovers, orders and
// invokes the hooks with the context invokeHook writes, merges their exports
// and assets, and reports every route evaluation that is not complete; it
// prepares no .gen and writes no route inventory (--hooks-only), which the
// build step does after it returns.
func runThroughRunner(runner, workspaceRoot, projectPath, projectName, mode, bunBin string, debug bool, found []discoveredHook, logs LogSink) (*Result, error) {
	args := []string{"run", runner, "--hooks-only", "--jsonl", "--project", projectPath}
	if mode != "" {
		args = append(args, "--mode", mode)
	}
	if debug {
		args = append(args, "--debug")
	}

	result, err := execRunFunc(bunBin, args,
		exec.Dir(projectPath),
		exec.Env(map[string]string{
			"PUTNAMI_PROJECT_ROOT":   projectPath,
			"PUTNAMI_WORKSPACE_ROOT": workspaceRoot,
			"PUTNAMI_PROJECT_NAME":   projectName,
		}),
		exec.Timeout(runnerTimeout(found)),
	)
	if err != nil {
		return nil, fmt.Errorf("generate runner %s: %w", runner, err)
	}
	forwardLogs(result.Stdout, logs)

	if !result.Success {
		// The runner reports a failed hook with the wording RunHooks uses,
		// `hook <name>: ...`, in one error event.
		if msgs := extractErrorEvents(result.Stdout); len(msgs) > 0 {
			return nil, errors.New(strings.Join(msgs, "; "))
		}
		return nil, fmt.Errorf("generate runner %s exited with code %d: %s", runner, result.ExitCode, formatFailure(result.Stdout, result.Stderr))
	}

	data, err := parseRunnerSummary(result.Stdout)
	if err != nil {
		return nil, fmt.Errorf("generate runner %s: %w", runner, err)
	}
	out := &Result{
		Exports:     data.Exports,
		Assets:      data.Assets,
		HookCount:   *data.HookCount,
		Statuses:    data.Statuses,
		Unavailable: data.Unavailable,
	}
	if out.Exports == nil {
		out.Exports = map[string]string{}
	}
	if out.Assets == nil {
		out.Assets = map[string]string{}
	}
	return out, nil
}

// parseRunnerSummary reads the runner's summary event. A runner that exits
// successfully always writes one, with hookCount, so a missing or partial
// summary is a protocol violation.
func parseRunnerSummary(output string) (runnerSummaryData, error) {
	scanner := bufio.NewScanner(strings.NewReader(output))
	scanner.Buffer(make([]byte, 0, 64*1024), maxHookEventBytes)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		var event hookEvent
		if json.Unmarshal([]byte(line), &event) != nil {
			if strings.Contains(line, `"type":"summary"`) {
				return runnerSummaryData{}, fmt.Errorf("summary event is not valid JSON (runner stdout truncated?): %s", truncateTail(line, 200))
			}
			continue
		}
		if event.Type != "summary" {
			continue
		}
		var data runnerSummaryData
		if err := json.Unmarshal(event.Data, &data); err != nil {
			return runnerSummaryData{}, fmt.Errorf("summary event has malformed data: %w", err)
		}
		if data.Protocol == nil || *data.Protocol != runnerProtocol {
			got := "none"
			if data.Protocol != nil {
				got = fmt.Sprint(*data.Protocol)
			}
			return runnerSummaryData{}, fmt.Errorf("the runner reports protocol %s, and this extension reads protocol %d: "+
				"install @putnami/application and @putnami/typescript from one release", got, runnerProtocol)
		}
		if data.HookCount == nil {
			return runnerSummaryData{}, errors.New("summary event has no hookCount")
		}
		return data, nil
	}
	if err := scanner.Err(); err != nil {
		return runnerSummaryData{}, fmt.Errorf("scanning runner output: %w", err)
	}
	return runnerSummaryData{}, errors.New("runner exited successfully but emitted no summary event")
}
