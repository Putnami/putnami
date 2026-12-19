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
	runnerBin     = "putnami-generate"
	runnerRelPath = "bin/putnami-generate.ts"
	// runnerSlack is the time the runner may take beyond the sum of its
	// hooks' own timeouts: its start, discovery and the summary.
	runnerSlack = 30 * time.Second
	// runnerPipeWaitDelay is how long the runner waits for a hook's output
	// to close once the hook has exited (PIPE_WAIT_DELAY_MS in the runner).
	runnerPipeWaitDelay = 5 * time.Second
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

// runnerCandidate is an @putnami/application the project reaches, and the
// generate runner protocol its package.json declares (0 when it declares none).
type runnerCandidate struct {
	root     string
	protocol int
}

// locateRunner returns the generate runner the CLI runs the preBuild hooks
// through, or "" with the candidate that ships none it can run. The
// @putnami/application it considers is the one the project's hooks reach: the
// project's own dependency when it declares a hook, else the one each hook's
// package resolves, from its own node_modules up the directories above it, as
// Node resolves that package's imports. A hoisted copy that no declared
// dependency reaches is not considered.
//
// The runner is run only when the package declares, in package.json
// putnami.generateRunnerProtocol, the protocol this extension reads, and ships
// the bin: a release that speaks another protocol is never started, so a
// framework and an extension released apart fall back to the Go loop before
// any hook runs.
func locateRunner(found []discoveredHook) (string, *runnerCandidate) {
	var roots []string
	for _, h := range found {
		if h.name == runnerPackage {
			roots = append(roots, h.extensionRoot)
		}
	}
	for _, h := range found {
		for dir := h.extensionRoot; ; dir = filepath.Dir(dir) {
			roots = append(roots, filepath.Join(dir, "node_modules", filepath.FromSlash(runnerPackage)))
			if filepath.Dir(dir) == dir {
				break
			}
		}
	}
	for _, root := range roots {
		pkg, err := project.ReadPackageJSON(filepath.Join(root, "package.json"))
		if err != nil {
			continue
		}
		candidate := &runnerCandidate{root: root, protocol: declaredRunnerProtocol(pkg)}
		if candidate.protocol != runnerProtocol {
			return "", candidate
		}
		return runnerFile(root, pkg), candidate
	}
	return "", nil
}

// runnerFile returns the file of the package's putnami-generate bin, or ""
// when it ships none. The package.json bin entry names it: the source tree
// points it at bin/putnami-generate.ts, and the npm packager rewrites the
// entry, and the file, to bin/putnami-generate.js. A package.json that names
// no such bin is looked up at the source path.
func runnerFile(root string, pkg *project.PackageJSON) string {
	rel := runnerRelPath
	var bins map[string]string
	if len(pkg.Bin) > 0 && json.Unmarshal(pkg.Bin, &bins) == nil && bins[runnerBin] != "" {
		rel = bins[runnerBin]
	}
	path := filepath.Join(root, filepath.FromSlash(rel))
	if !filepath.IsLocal(filepath.FromSlash(strings.TrimPrefix(rel, "./"))) {
		return ""
	}
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		return path
	}
	return ""
}

// declaredRunnerProtocol reads package.json putnami.generateRunnerProtocol,
// or 0 when the package declares none.
func declaredRunnerProtocol(pkg *project.PackageJSON) int {
	var meta struct {
		GenerateRunnerProtocol int `json:"generateRunnerProtocol"`
	}
	if raw, ok := pkg.Raw["putnami"]; ok && json.Unmarshal(raw, &meta) == nil {
		return meta.GenerateRunnerProtocol
	}
	return 0
}

// runnerFallbackNotice is the one diagnostic of a run that falls back to the
// Go loop: it names the @putnami/application release it found and the runner
// protocol that release declares, so the reader knows which upgrade puts the
// CLI and a Bun-only project on one hook loop.
func runnerFallbackNotice(candidate *runnerCandidate, hookCount int) string {
	release := "is not reachable from the project's hooks"
	if candidate != nil {
		version := "of an unknown version"
		if pkg, err := project.ReadPackageJSON(filepath.Join(candidate.root, "package.json")); err == nil && pkg.Version != "" {
			version = pkg.Version
		}
		switch candidate.protocol {
		case 0:
			release = version + " declares no generate runner protocol"
		case runnerProtocol:
			release = version + " declares generate runner protocol " + fmt.Sprint(runnerProtocol) + " but ships no " + runnerBin + " bin"
		default:
			release = fmt.Sprintf("%s declares generate runner protocol %d, and this extension reads protocol %d", version, candidate.protocol, runnerProtocol)
		}
	}
	return fmt.Sprintf("%s %s: the CLI runs the %d preBuild hook(s) one by one instead of through putnami-generate; "+
		"install @putnami/application and @putnami/typescript from one release to run them as a project without the CLI runs them",
		runnerPackage, release, hookCount)
}

// runnerTimeout bounds the runner by the hooks it runs: each hook's own
// timeout, or the default one, and the wait delay the runner grants each
// hook's output, plus runnerSlack. The runner kills a hook at the hook's own
// timeout, well before this one fires, so the CLI's kill, which reaches the
// runner and not its child, never leaves a hook running.
func runnerTimeout(found []discoveredHook) time.Duration {
	total := runnerSlack
	for _, h := range found {
		total += runnerPipeWaitDelay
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
		hookUnsetEnv(),
		exec.Env(map[string]string{
			"PUTNAMI_PROJECT_ROOT":   projectPath,
			"PUTNAMI_WORKSPACE_ROOT": workspaceRoot,
			"PUTNAMI_PROJECT_NAME":   projectName,
			CachedTaskEnv:            "true",
			"NODE_ENV":               hookNodeEnv,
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
