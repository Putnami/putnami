package workspace

import (
	"slices"
	"sort"

	"go.putnami.dev/tooling/cli/internal/extension"
)

// recordRuntimeEntries records the runtime entry each task scope of one
// command of ext runs: the step's task's entry, or the command's own for a
// command with no pipeline. "" names the main executable.
func (idx *taskIndex) recordRuntimeEntries(ext *extension.ExtensionDescription, command string, job *extension.JobDefinition) {
	entries := idx.runtimeEntries[ext.Name]
	if entries == nil {
		entries = make(map[string]string)
		idx.runtimeEntries[ext.Name] = entries
	}
	if len(job.PipelineSteps) == 0 {
		entries[command] = job.RuntimeEntry
		return
	}
	for _, step := range job.PipelineSteps {
		entries[taskScope(command, step.ID)] = ext.Tasks[step.Task].RuntimeEntry
	}
}

// PinnedTasksIn returns, sorted, the task scopes of the extension named
// extensionName that the planner may run in the project and that run one of
// entries ("" for the main executable), or every one of its task scopes the
// project may run when every is true, closed under the tasks of the project
// that depend on them (CLI ADR 0140). A command the
// workspace-once activation plans answers for no project, as in
// TasksPlannedIn.
func (idx *taskIndex) PinnedTasksIn(projectID, extensionName string, every bool, entries map[string]bool) []string {
	project := idx.ws.ProjectByID(projectID)
	if project == nil {
		return nil
	}
	var tasks []string
	for scope, entry := range idx.runtimeEntries[extensionName] {
		if !every && !entries[entry] {
			continue
		}
		for _, job := range idx.declaring[extensionName][scope] {
			if answersForProjects(job) && idx.mayPlan(job, project) {
				// The tasks that depend on a re-keyed task inside the project
				// fold its key into theirs, as they do a changed file's.
				tasks = append(tasks, scope)
				tasks = append(tasks, idx.closure[scope]...)
				break
			}
		}
	}
	sort.Strings(tasks)
	return slices.Compact(tasks)
}

// pinnedTasksIndex is the index PinnedTasksIn answers on.
type pinnedTasksIndex interface {
	PinnedTasksIn(projectID, extensionName string, every bool, entries map[string]bool) []string
}
