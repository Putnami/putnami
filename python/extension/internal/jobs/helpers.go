// Package jobs provides shared helpers used across all Python extension jobs.
package jobs

import (
	"fmt"
	"os"

	"go.putnami.dev/python/extension/internal/toolchain"
	"go.putnami.dev/python/extension/internal/workspace"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/envkeys"
	"go.putnami.dev/sdk/extension/hostenv"
	"go.putnami.dev/sdk/extension/jsonl"
)

// ResolvePackageName returns the Python package name from pyproject.toml,
// falling back to the project name from the context.
func ResolvePackageName(ctx *pctx.Context) string {
	name, err := workspace.ParsePyprojectName(ctx.Project.FullPath + "/pyproject.toml")
	if err == nil && name != "" {
		return name
	}
	return ctx.Project.Name
}

// MakeEnv creates an environment for subprocess execution with standard
// Putnami variables set. The subprocess inherits the extension's environment
// whole — including any host platform identity, which `run` and `serve` want:
// a locally served app is a deployment, and lying to it about where it runs
// would be the bug. Test subprocesses use MakeTestEnv instead.
func MakeEnv(workspaceRoot, workingDir string, extra map[string]string) []string {
	return decorateEnv(os.Environ(), workspaceRoot, workingDir, extra)
}

// MakeTestEnv creates the environment for a TEST subprocess: MakeEnv minus the
// host platform identity block (go.putnami.dev/sdk/extension/hostenv).
//
// A `putnami test` run on a managed runtime — the reported case is a CI worker
// that is itself a Cloud Run service — would otherwise hand pytest the HOST's
// K_SERVICE, which application code reads as "I am the deployed production
// workload" and uses to refuse test-only behavior. The signal describes
// the harness host, not the code under test.
//
// The scrub covers the INHERITED environment only, so PYTHONPATH, the
// PUTNAMI_* locators and anything passed in extra are applied afterwards and
// still win. It is deliberately confined to the test paths: `run`, `serve`,
// `lint` and the workspace/deps jobs keep MakeEnv's inherit-everything
// behavior.
//
// The variables that describe this job to the extension on a hosted run
// (hostenv.JobVars) are removed as well: the repository's tests are not jobs of
// the run.
func MakeTestEnv(workspaceRoot, workingDir string, extra map[string]string) []string {
	return decorateEnv(hostenv.ScrubJobVars(hostenv.ScrubPlatformIdentity(os.Environ())), workspaceRoot, workingDir, extra)
}

// decorateEnv appends the standard Putnami variables, uv's workspace-local
// directories (toolchain.UVDirEnv), the variables that make uv read the
// workspace uv.toml and no other (toolchain.UVConfigEnv), and the caller's
// extras to a base environment, never aliasing it. The inherited values of
// the uv configuration variables are dropped, so a user's UV_CONFIG_FILE
// never reaches uv.
func decorateEnv(base []string, workspaceRoot, workingDir string, extra map[string]string) []string {
	for _, name := range uvConfigVars {
		base = envkeys.Host.Remove(base, name)
	}
	uvDirs := toolchain.UVDirEnv(workspaceRoot, base)
	uvConfig := toolchain.UVConfigEnv(workspaceRoot)
	env := make([]string, 0, len(base)+3+len(uvDirs)+len(uvConfig)+len(extra))
	env = append(env, base...)
	env = append(env,
		"FORCE_COLOR=1",
		"PUTNAMI_WORKSPACE="+workspaceRoot,
		"PUTNAMI_WORKING_DIR="+workingDir,
	)
	for k, v := range uvDirs {
		env = append(env, k+"="+v)
	}
	for _, k := range uvConfigVars {
		if v, ok := uvConfig[k]; ok {
			env = append(env, k+"="+v)
		}
	}
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env
}

// uvConfigVars are the variables toolchain.UVConfigEnv sets: a job drops
// their inherited values and sets its own.
var uvConfigVars = []string{toolchain.UVNoConfigEnv, toolchain.UVConfigFileEnv}

// ruffThreadVars bound ruff's Rayon pool: ruff takes the job's CPU budget
// through it, unless the environment sets it. Only the lint steps that run
// ruff receive it, never an application a job serves or runs.
var ruffThreadVars = []string{"RAYON_NUM_THREADS"}

// FileExists returns true if the path exists.
func FileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// resolveUV returns the uv program the jobs of a workspace run
// (toolchain.ResolveUV). It is a seam so the jobs can be tested without a uv of
// the pinned release on the machine.
var resolveUV = toolchain.ResolveUV

// SyncWorkspace runs the UV workspace sync phase and resolves the uv program
// of the release the workspace pins (toolchain.ResolveUV), which every uv
// command of the job then runs. ok is false if the job should return early: the
// sync failed, or the machine has no uv of that release.
func SyncWorkspace(wsRoot string, emit *jsonl.Emitter) (uv string, ok bool) {
	emit.PhaseStart("sync")
	updated, members, err := workspace.SyncUVWorkspace(wsRoot)
	if err != nil {
		emit.PhaseEnd("sync", "failed")
		emit.Diagnostic("error", fmt.Sprintf("Workspace sync failed: %v", err), "", 0)
		return "", false
	}
	if len(members) == 0 {
		emit.PhaseEnd("sync", "skipped")
	} else {
		if updated {
			emit.Log("info", fmt.Sprintf("Updated uv workspace members (%d)", len(members)))
		}
		emit.PhaseEnd("sync", "success")
	}

	uv, err = resolveUV(wsRoot)
	if err != nil {
		emit.Diagnostic("error", err.Error(), "", 0)
		return "", false
	}
	return uv, true
}

// refuseToolUVSettings reports, as an error diagnostic, each uv setting the
// [tool.uv] table of the workspace's or a project's pyproject.toml holds
// (toolchain.CheckToolUVSettings), and returns false when there is one: the
// job runs uv under UV_NO_CONFIG, which would ignore it.
func refuseToolUVSettings(wsRoot string, projectDirs []string, emit *jsonl.Emitter) bool {
	if len(projectDirs) == 0 {
		projectDirs = []string{wsRoot}
	}
	for _, dir := range projectDirs {
		if err := toolchain.CheckToolUVSettings(wsRoot, dir); err != nil {
			emit.Diagnostic("error", err.Error(), "", 0)
			return false
		}
	}
	return true
}

// projectDirs returns the absolute directories of projects.
func projectDirs(projects []pctx.ProjectRef) []string {
	dirs := make([]string, 0, len(projects))
	for _, p := range projects {
		dirs = append(dirs, p.FullPath)
	}
	return dirs
}
