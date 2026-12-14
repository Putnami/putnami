package machine

import (
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
)

// TestRunOf_ReadsTheSchedulersProjection pins that a renderer's run view reads
// the tasks the scheduler projected once (SessionOutcome.Tasks), and projects
// the results itself only when the outcome carries none.
func TestRunOf_ReadsTheSchedulersProjection(t *testing.T) {
	project := &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "."}
	job := &jobmodel.ScheduledJob{Project: project, JobDef: &extensionmodel.JobDefinition{Name: "build", CommandName: "build"}}
	results := map[string]*jobmodel.JobResult{job.Key(): {Status: "success"}}

	projected := jobmodel.RunTasks([]*jobmodel.ScheduledJob{job}, results)
	projected[0].Task.Error = &jobmodel.JobError{Message: "from the scheduler's projection"}
	run := RunOf([]*jobmodel.ScheduledJob{job}, results, jobmodel.SessionOutcome{Tasks: projected})
	if len(run.Tasks) != 1 || run.Tasks[0].Result.Error == nil {
		t.Fatalf("run tasks = %+v, want the scheduler's projection", run.Tasks)
	}

	run = RunOf([]*jobmodel.ScheduledJob{job}, results, jobmodel.SessionOutcome{})
	if len(run.Tasks) != 1 || run.Tasks[0].Result.Error != nil || run.Tasks[0].Result.Status != jobmodel.TaskStatusSuccess {
		t.Fatalf("run tasks = %+v, want the results projected", run.Tasks)
	}
}
