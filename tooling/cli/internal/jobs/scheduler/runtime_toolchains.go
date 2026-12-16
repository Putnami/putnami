package scheduler

import (
	"context"
	"maps"
	"slices"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// RequirePlannedRuntimeToolchains resolves, before any planned job runs or is
// served from the cache, each toolchain a planned job requires that runtime
// synchronization left unresolved (toolchain.ResolveDeferred). A job of another
// command is checked before a job of toolchain.ToolchainProvisioningCommand, so
// an alias both need resolves strictly. The error is the one strict resolution
// returns.
func RequirePlannedRuntimeToolchains(ws *workspacemodel.Workspace, planned []*jobmodel.ScheduledJob) error {
	root := ""
	if ws != nil {
		root = ws.Root
	}
	for _, provisioning := range []bool{false, true} {
		for _, job := range planned {
			if job == nil || toolchain.IsToolchainProvisioningCommand(job.CommandName()) != provisioning {
				continue
			}
			if err := toolchain.EnsureJobRuntimeToolchains(root, job); err != nil {
				return runtimeFailure(extensionproto.FailureRuntimePrepareFailed,
					"resolve extension runtime toolchains: %v", err)
			}
		}
	}
	return nil
}

// ResolveRuntimeToolchainsAgain resolves again, against the workspace lock as
// it stands, the task toolchains of extensions that commands activate and
// that hold no resolution (toolchain.ForgetRuntimeToolchains), as
// SynchronizeExtensionRuntimesForCommands resolves them, then those planned
// requires (RequirePlannedRuntimeToolchains). A run that reuses the plan a
// held run computed calls it once a lock change moved toolchain pins, before
// any key.
func ResolveRuntimeToolchainsAgain(
	ctx context.Context,
	ws *workspacemodel.Workspace,
	extensions []*extensionmodel.ExtensionDescription,
	commands []string,
	planned []*jobmodel.ScheduledJob,
) error {
	if projectDeps := workspace.ProjectCommandDependencies(ws); len(projectDeps) > 0 {
		commands = slices.Sorted(maps.Keys(toolchain.CommandDependencyClosureWith(extensions, commands, projectDeps)))
	}
	activeCommands := toolchain.CommandDependencyClosure(extensions, commands)
	if err := resolveCommandRuntimeToolchains(ctx, workspaceRootOf(ws), extensions, activeCommands, toolchain.ResolveDeferred); err != nil {
		return err
	}
	return RequirePlannedRuntimeToolchains(ws, planned)
}
