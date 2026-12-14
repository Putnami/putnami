package remotecache

import (
	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
)

// cacheableJob builds a minimal cache-enabled job for a project.
func cacheableJob(name, projID, projName, projPath string, deps ...string) *jobmodel.ScheduledJob {
	const task = "cacheable"
	return &jobmodel.ScheduledJob{
		Project: &workspacemodel.Project{ID: projID, Name: projName, Path: projPath},
		Extension: &extensionmodel.ExtensionDescription{
			Name: "@test/ext",
			Tasks: map[string]extensionmodel.TaskDefinition{
				task: {Declares: &extensionmodel.TaskDeclaration{}},
			},
		},
		JobDef: &extensionmodel.JobDefinition{
			Name:          name,
			ExtensionName: "@test/ext",
			Cache:         true,
		},
		Step:      &extensionmodel.PipelineStep{Task: task},
		DependsOn: deps,
	}
}
