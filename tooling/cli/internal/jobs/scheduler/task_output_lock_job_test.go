package scheduler

import (
	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/cli/model/workspace"
)

// outputLockJob is a plan node for project path projectPath running name
// (command~step), whose task declares outputs.
func outputLockJob(projectPath, name string, outputs map[string]extensionmodel.DeclaredOutput) *jobmodel.ScheduledJob {
	job := &jobmodel.ScheduledJob{
		Project:   &workspace.Project{ID: "/" + projectPath, Name: projectPath, Path: projectPath},
		Extension: &extensionmodel.ExtensionDescription{Name: "@test/ext"},
		JobDef:    &extensionmodel.JobDefinition{Name: name, ExtensionName: "@test/ext"},
	}
	if outputs != nil {
		job.Extension.Tasks = map[string]extensionmodel.TaskDefinition{
			"task": {Declares: &extensionmodel.TaskDeclaration{Outputs: outputs}},
		}
		job.Step = &extensionmodel.PipelineStep{Task: "task"}
	}
	return job
}
