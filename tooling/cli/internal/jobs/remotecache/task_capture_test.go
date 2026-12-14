package remotecache

import (
	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
)

const captureTestProject = "proj"

// declaredJob builds a plan node whose manifest task carries a v3 declaration.
// The declaration hangs off the extension's task table (never off JobDefinition),
// exactly as extension.Resolve leaves it, so the tests exercise the same lookup
// the scheduler does.
func declaredJob(name, task string, declaration *extensionmodel.TaskDeclaration, writes ...extensionmodel.ResourceRef) *jobmodel.ScheduledJob {
	return &jobmodel.ScheduledJob{
		Project: &workspacemodel.Project{ID: "/" + captureTestProject, Name: captureTestProject, Path: captureTestProject},
		Extension: &extensionmodel.ExtensionDescription{
			Name:  "@test/ext",
			Tasks: map[string]extensionmodel.TaskDefinition{task: {Declares: declaration}},
		},
		JobDef: &extensionmodel.JobDefinition{Name: name, Cache: true, Writes: writes},
		Step:   &extensionmodel.PipelineStep{Task: task},
	}
}

func dirDeclaration(root, path string, optional bool) extensionmodel.DeclaredOutput {
	return extensionmodel.DeclaredOutput{Kind: extensionmodel.OutputKindDirectory, Root: root, Path: path, OptionalEmpty: optional}
}

func fileDeclaration(root, path string, optional bool) extensionmodel.DeclaredOutput {
	return extensionmodel.DeclaredOutput{Kind: extensionmodel.OutputKindFile, Root: root, Path: path, OptionalEmpty: optional}
}
