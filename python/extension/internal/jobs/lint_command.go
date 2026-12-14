package jobs

import (
	"bytes"
	"fmt"
	"os/exec"

	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/python/extension/internal/toolchain"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/sdk/extension/procstat"
)

// ruffSingleRun executes a solo ruff invocation. Keeping the command boundary
// replaceable lets tests verify its scope without requiring uv or ruff.
var ruffSingleRun = runRuffSingle

// ruffCheckResult keeps Ruff's JSON output separate from uv's status output.
// Ruff writes machine-readable findings to stdout while uv may write messages
// to stderr, so combining them makes otherwise valid JSON unparsable.
type ruffCheckResult struct {
	Stdout []byte
	Stderr []byte
}

// ruffSingleCheckRun executes a solo Ruff check and preserves its output streams so
// callers can parse the JSON stdout independently from diagnostic stderr.
var ruffSingleCheckRun = runRuffSingleCheck

func runRuffSingle(name string, args []string, dir string, env []string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = env
	return procstat.CombinedOutput(cmd)
}

func runRuffSingleCheck(name string, args []string, dir string, env []string) (ruffCheckResult, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = env

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := procstat.Run(cmd)
	return ruffCheckResult{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}, err
}

// installRuff installs the Ruff release the extension pins
// (toolchain.RuffVersion) under outDir, from the wheels whose sha256
// toolchain.RuffWheels lists, and returns the Ruff program. It is a seam so
// the lint tests run without uv or a package index.
var installRuff = installPinnedRuff

// installPinnedRuff writes the hashed requirements file in outDir and has uv
// install it into toolchain.RuffInstallDir(outDir). uv runs from the
// workspace root, so it reads the workspace's interpreter and configuration.
func installPinnedRuff(uv, wsRoot, outDir string, env []string) (string, error) {
	requirements, err := toolchain.WriteRuffRequirements(outDir)
	if err != nil {
		return "", err
	}
	target := toolchain.RuffInstallDir(outDir)
	args := toolchain.RuffInstallArgs(uv, requirements, target)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = wsRoot
	cmd.Env = env
	if output, err := procstat.CombinedOutput(cmd); err != nil {
		return "", fmt.Errorf("install Ruff %s: %s", toolchain.RuffVersion, toolchain.TailText(string(output), "", 30))
	}
	return toolchain.RuffProgram(target), nil
}

// lintOutputDir is the job's output directory, where the pinned Ruff and its
// requirements file live: the orchestrator's OutputPath, else the lint
// command output directory of the project.
func lintOutputDir(ctx *pctx.Context) string {
	if ctx.OutputPath != "" {
		return ctx.OutputPath
	}
	return wsproto.CommandOutputDir(ctx.WorkspaceRoot, ctx.Project.Path, "lint")
}

// pinnedRuff installs the pinned Ruff for a lint job and reports a failure
// as an error diagnostic; ok is false when the job should fail.
func pinnedRuff(ctx *pctx.Context, emit *jsonl.Emitter, uv string) (program string, ok bool) {
	wsRoot := ctx.WorkspaceRoot
	program, err := installRuff(uv, wsRoot, lintOutputDir(ctx), MakeEnv(wsRoot, wsRoot, nil))
	if err != nil {
		emit.Diagnostic("error", err.Error(), "", 0)
		return "", false
	}
	return program, true
}
