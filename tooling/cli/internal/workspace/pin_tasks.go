package workspace

import (
	"slices"
	"sort"

	extensionmodel "go.putnami.dev/cli/model/extension"
)

// recordRuntimeEntries records the runtime entry each task scope of one
// command of ext runs: the step's task's entry, or the command's own for a
// command with no pipeline. "" names the main executable. It records the
// runtime toolchain aliases each one declares too, its task's and the
// runtime's runToolchains, as the job the planner keys on names them.
func (idx *taskIndex) recordRuntimeEntries(ext *extensionmodel.ExtensionDescription, command string, job *extensionmodel.JobDefinition) {
	entries := idx.runtimeEntries[ext.Name]
	if entries == nil {
		entries = make(map[string]string)
		idx.runtimeEntries[ext.Name] = entries
	}
	toolchains := idx.toolchainRefs[ext.Name]
	if toolchains == nil {
		toolchains = make(map[string][]string)
		idx.toolchainRefs[ext.Name] = toolchains
	}
	if len(job.PipelineSteps) == 0 {
		entries[command] = job.RuntimeEntry
		toolchains[command] = job.Toolchains
		return
	}
	for _, step := range job.PipelineSteps {
		scope := taskScope(command, step.ID)
		entries[scope] = ext.Tasks[step.Task].RuntimeEntry
		toolchains[scope] = declaredToolchains(ext, ext.Tasks[step.Task].Toolchains)
	}
}

// declaredToolchains is the sorted union of a task's toolchain aliases and
// its runtime's runToolchains: the aliases the key of a job running it holds.
func declaredToolchains(ext *extensionmodel.ExtensionDescription, task []string) []string {
	refs := append([]string(nil), task...)
	if ext.Runtime != nil {
		refs = append(refs, ext.Runtime.RunToolchains...)
	}
	sort.Strings(refs)
	return slices.Compact(refs)
}

// PinnedTasksIn returns, sorted, the task scopes of the extension named
// extensionName that the planner may run in the project and that run one of
// entries ("" for the main executable), or every one of its task scopes the
// project may run when every is true, closed under the tasks of the project
// that depend on them. A command the
// workspace-once activation plans answers for no project, as in
// TasksPlannedIn.
func (idx *taskIndex) PinnedTasksIn(projectID, extensionName string, every bool, entries map[string]bool) []string {
	return idx.tasksIn(projectID, extensionName, func(scope string) bool {
		return every || entries[idx.runtimeEntries[extensionName][scope]]
	})
}

// ToolchainTasksIn returns, sorted, the task scopes of the extension named
// extensionName that the planner may run in the project and that declare one
// of the runtime toolchain aliases refs, or every one of its task scopes the
// project may run when every is true, closed under the tasks of the project
// that depend on them, as PinnedTasksIn does.
func (idx *taskIndex) ToolchainTasksIn(projectID, extensionName string, every bool, refs map[string]bool) []string {
	return idx.tasksIn(projectID, extensionName, func(scope string) bool {
		return every || slices.ContainsFunc(idx.toolchainRefs[extensionName][scope], func(ref string) bool { return refs[ref] })
	})
}

// tasksIn returns, sorted, the task scopes of the extension named
// extensionName that match and that a command of it which declares them may
// run in the project, closed under the tasks of the project that depend on
// them.
func (idx *taskIndex) tasksIn(projectID, extensionName string, match func(scope string) bool) []string {
	project := idx.ws.ProjectByID(projectID)
	if project == nil {
		return nil
	}
	var tasks []string
	for scope := range idx.runtimeEntries[extensionName] {
		if !match(scope) {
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

// toolchainTasksIndex is the index ToolchainTasksIn answers on.
type toolchainTasksIndex interface {
	ToolchainTasksIn(projectID, extensionName string, every bool, refs map[string]bool) []string
}
