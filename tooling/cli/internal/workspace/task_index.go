package workspace

import (
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extproto "go.putnami.dev/protocol/extension"
	wsproto "go.putnami.dev/protocol/workspace"
)

// The task index: which TASKS of a project read a path, and which tasks of a
// dependent one task reaches.
//
// It is the model's TaskImpactIndex built here, where the extension
// manifests are loaded, so `tooling/cli-model` keeps its rule of reading no
// manifest. Everything it answers comes from the declarations the build cache
// already keys on: a task's `inputs` ports through the protocol's own
// DeriveTaskCacheKey, a project's `options.<layer>.filePatterns`, its
// `options.generate.assets`, and the `^` step references the planner resolves
// in resolveExternalDeps.
//
// One `<command>~<step>` entry merges what every loaded manifest declares for
// that command and step, but each declaration keeps the command that names it
// and is read only in a project the planner may run that command in
// (mayPlanJob). A pattern of another language is no narrower than the path it
// names: a docs check of every stack reads `git:**`, a Docker packaging of
// several reads `**/*`, so a merged entry would credit a Go project's text file
// to tasks the project never runs, and their `^` and closure edges would carry
// it to every dependent. mayPlanJob is the planner's own condition, so the
// index stays wider than the plan, and this asymmetry holds: a
// task wrongly left out is a gate that never ran, one wrongly left in is a
// cache hit.
//
// A `closure` port reads the file in every project of a dependent's dependency
// closure, so it is read where the command may run in the project or in any
// project that depends on it. So is a step a dependent's step names through
// `^`: the dependent's toolchain may read the sources of a project that runs
// no such step, which the index cannot see, so it errs wide there too. Such a
// step is credited to the project alone, never closed over the project's own
// steps: the project runs none of them after a step it does not run, and
// another stack's step of the same name, closed over, would carry the change
// to every dependent that stack plans it in. A
// command the workspace-once activation plans reads no path for a project: the
// engine plans it on every impacted run, whatever the selection, so crediting
// it to a project would only add that project's own tasks. An input selector
// is read by the same rule, and where its command may run it reads every path
// when its answer fails.

// InputSelectorQuery is one input selector a task names in one project: the
// extension that lists it, the absolute project directory, the selector, and
// the other file patterns of the task input that names it.
type InputSelectorQuery struct {
	Extension string
	Dir       string
	Selector  string
	Patterns  []string
}

// InputSelectorMatcher answers which paths an input selector reads, through
// the extension that lists it. A matcher may answer every path of a query from
// its first resolution, so it, and the task index that
// holds it, lives as long as one selection: a later write in the work tree is
// not seen by it.
type InputSelectorMatcher interface {
	// SelectsInput reports whether the selector reads rel, a slash path
	// relative to the query's directory: a file its expansion lists, or a path
	// a set of its basis selects. A selector it cannot expand selects every
	// path but a file wsproto.IsNamedOnlyInput reports.
	SelectsInput(query InputSelectorQuery, rel string) bool
	// PrimeInputs asks each extension once for every query.
	PrimeInputs(queries []InputSelectorQuery)
}

// taskIndex answers the task-level impact questions for one loaded workspace.
type taskIndex struct {
	ws *workspacemodel.Workspace
	// inputs expands the input selectors tasks name; nil selects every path
	// but a file wsproto.IsNamedOnlyInput reports for each of them.
	inputs InputSelectorMatcher
	// tasks holds one entry per declared task scope, keyed by `<command>~<step>`
	// (or the command alone for a command with no pipeline).
	tasks map[string]*indexedTask
	// every is every declared task scope, sorted.
	every []string
	// closure maps a task scope to itself plus every task of the same project
	// that depends on it, transitively and sorted.
	closure map[string][]string
	// reachedBy maps a task scope to the task scopes of a DEPENDENT project
	// that name it through a `^` step reference or a `^command` dependency,
	// sorted.
	reachedBy map[string][]string
	// reachedByAny is the union of reachedBy's values: what a project that runs
	// every task carries across an edge.
	reachedByAny []string
	// reachedVia maps a task scope to the dependent task scopes that name it
	// through a `^` step reference or a `^command` dependency, each with the
	// commands that declare the reference (TasksReachedIn).
	reachedVia map[string]map[string][]*extensionmodel.JobDefinition
	// travelsOn holds the task scopes of a command another names through a
	// `^command` dependency. Such a prerequisite runs across the whole
	// dependency closure of the project that plans the dependent command, so
	// it reaches every dependent, whatever that dependent plans, and travels on
	// (TasksReachedIn).
	travelsOn map[string]bool
	// projectReachedVia is reachedVia for the `^command` dependencies a
	// project names under commands.<command>.dependsOn of its putnami.json: by upstream task scope, the dependent task scopes and
	// the projects whose entry links them, read in those projects alone. The
	// prerequisite's scopes travel on (travelsOn), as a manifest's do, since
	// the entry reads the whole dependency closure.
	projectReachedVia map[string]map[string]map[string]bool
	// byCommand maps a command name to its task scopes, sorted.
	byCommand map[string][]string
	// byExtension maps an extension's name and its workspace-relative path to
	// the task scopes it declares, sorted.
	byExtension map[string][]string
	// extensionProjects maps an in-workspace extension project's ID to the task
	// scopes that extension declares.
	extensionProjects map[string][]string
	// declaring maps an extension's name and its workspace-relative path to
	// the commands that declare each of its task scopes.
	declaring map[string]map[string][]*extensionmodel.JobDefinition
	// extensionCommands maps a task scope qualified by an in-workspace
	// extension project's ID, as extensionProjects spells it, to the commands
	// of that extension that declare it (TasksPlannedIn).
	extensionCommands map[string][]*extensionmodel.JobDefinition
	// assets maps a project ID to its cross-project generate asset sources,
	// workspace-relative and slash-separated.
	assets map[string][]string
	// runtimeInputs maps an in-workspace extension project's ID to the
	// extension-root-relative patterns its runtime is prepared from, test files
	// excluded (ReadsAsExtensionRuntime).
	runtimeInputs map[string][]string
	// runtimeEntries maps an extension's name to the runtime entry each of its
	// task scopes runs: "" for the main executable (PinnedTasksIn).
	runtimeEntries map[string]map[string]string
	// toolchainRefs maps an extension's name to the runtime toolchain aliases
	// each of its task scopes declares, sorted (ToolchainTasksIn).
	toolchainRefs map[string]map[string][]string
	// ownManifests holds the in-workspace extension projects whose loaded
	// manifest is their own putnami.extension.json, with no pinned build
	// replacing it (TasksOfManifestChange).
	ownManifests map[string]bool
	// baseline reads a manifest as the diff's base records it; nil reads
	// nothing (withManifestBaseline).
	baseline manifestBaseline

	// planned memoizes mayPlanJob. A copy of the index shares it
	// (withManifestBaseline).
	planned *plannedMemo
}

// plannedMemo memoizes mayPlanJob per command and project ID, and
// HasActivationFiles per project directory and pattern set. projectRoots
// holds the absolute directories of the workspace's projects. mu guards all
// three.
type plannedMemo struct {
	mu           sync.Mutex
	answers      map[plannedKey]bool
	hasFiles     map[string]bool
	projectRoots map[string]bool
}

// plannedKey is one command of one extension in one project.
type plannedKey struct {
	job     *extensionmodel.JobDefinition
	project string
}

// indexedTask is one declared task scope, merged across every manifest that
// declares that command and step.
type indexedTask struct {
	scope   string
	command string
	// jobs are the commands that declare the task, each once
	// (TasksBuildingRuntime).
	jobs []*extensionmodel.JobDefinition
	// files are the project-relative patterns the task's inputs select, in the
	// exact flattened, sorted form DeriveTaskCacheKey hands the cache hasher.
	// A `closure` port's patterns are here too, for the reason
	// cachekey.KeyFilePatterns states: the closure covers the seed project.
	files []string
	// workspaceFiles are the patterns a `from: "workspace"` port selects,
	// matched against the workspace-relative path itself.
	workspaceFiles []string
	// closureFiles are the patterns of the task's `closure` ports alone: the
	// files it reads in EVERY project of its dependency closure, not only its
	// own (closureScopePrefix).
	closureFiles []string
	// selectors are the input selectors the task's project inputs name, each
	// with the extension that lists it and the other patterns of its input.
	selectors []indexedSelector
	// declarations are the patterns above, one entry per command that
	// declares the task: each is read only where its command may be planned
	// (TasksReadingPath). files, closureFiles and workspaceFiles keep their
	// union for the questions no project asks.
	declarations []indexedPatterns
	// readsCommandLayer is set when a step that declares the task reads its
	// project's command option layers: every step but one that declares
	// commandLayerInputs false (layerTasks).
	readsCommandLayer bool
	// readsNested is set when a command's declaration of the task reads
	// below the roots of the projects nested in its project.
	readsNested bool
}

// indexedPatterns is the file patterns one command's step declares for a task
// scope, with that command.
type indexedPatterns struct {
	job            *extensionmodel.JobDefinition
	files          []string
	closureFiles   []string
	workspaceFiles []string
	// nested says files and closureFiles read below the roots of the
	// projects nested in the project they read.
	nested bool
}

// workspaceOnceActivation is the command activation the planner plans once
// for the whole workspace (planner.workspaceOnceActivation).
const workspaceOnceActivation = "workspace-once"

// indexedSelector is one input selector a task names in a project input, with
// the command whose step runs the task.
type indexedSelector struct {
	extension string
	job       *extensionmodel.JobDefinition
	input     extproto.SelectorInput
	// nested says the task reads below the roots of the projects nested in
	// its project; otherwise its query stops there (StopAtNestedRoots).
	nested bool
}

// NewTaskIndex builds the index from the extensions a run loaded. inputs
// expands the input selectors their tasks name; a nil matcher has each
// selector select every path of a project.
//
// It returns a nil INTERFACE when no manifest declares a task, never a nil
// pointer inside one: a caller that could not load the extensions must keep the
// project-level behavior, and an index that answers "no task reads this" for
// every path would select nothing at all.
func NewTaskIndex(ws *workspacemodel.Workspace, extensions []*extensionmodel.ExtensionDescription, inputs InputSelectorMatcher) workspacemodel.TaskImpactIndex {
	if ws == nil || len(extensions) == 0 {
		return nil
	}
	idx := &taskIndex{
		ws:                ws,
		inputs:            inputs,
		tasks:             make(map[string]*indexedTask),
		closure:           make(map[string][]string),
		reachedBy:         make(map[string][]string),
		reachedVia:        make(map[string]map[string][]*extensionmodel.JobDefinition),
		travelsOn:         make(map[string]bool),
		projectReachedVia: make(map[string]map[string]map[string]bool),
		byCommand:         make(map[string][]string),
		byExtension:       make(map[string][]string),
		extensionProjects: make(map[string][]string),
		declaring:         make(map[string]map[string][]*extensionmodel.JobDefinition),
		extensionCommands: make(map[string][]*extensionmodel.JobDefinition),
		runtimeInputs:     make(map[string][]string),
		ownManifests:      make(map[string]bool),
		runtimeEntries:    make(map[string]map[string]string),
		toolchainRefs:     make(map[string]map[string][]string),
		planned:           &plannedMemo{answers: make(map[plannedKey]bool), hasFiles: make(map[string]bool)},
	}
	// successors is the intra-project task graph: a task scope mapped to the
	// task scopes of the same project that depend on it.
	successors := make(map[string]map[string]bool)
	// commandDeps collects command-level prerequisites, resolved once every
	// manifest is folded in: a command another extension contributes steps to
	// must be complete before its steps can be linked.
	commandDeps := make(map[string]map[string][]*extensionmodel.JobDefinition)
	for _, ext := range extensions {
		idx.addExtension(ext, successors, commandDeps)
	}
	projectLinks := addProjectCommandDeps(ws, commandDeps)
	if !idx.attributes() {
		return nil
	}
	idx.every = sortedTaskKeys(idx.tasks)
	idx.linkCommandDeps(successors, commandDeps)
	idx.linkProjectCommandDeps(projectLinks)
	idx.buildClosure(successors)
	idx.bindExtensionProjects(extensions)
	idx.assets = workspacemodel.CollectProjectAssetPaths(ws)
	return idx
}

// attributes reports whether the loaded manifests declare a file input at all.
//
// They may not: an extension whose tasks name no `inputs` port and no cache key
// says nothing about what its actions read, and an index built from it would
// answer "no task reads this" for every path in the workspace — a selection of
// nothing over a real diff, which is the one failure this whole mechanism must
// not have. Such a workspace keeps the project-level mapping, the same way a
// run that could not load its extensions does.
//
// A single declaration is enough, and a task that declares none inside an
// otherwise-declaring workspace reads nothing of its own: it runs when a task it
// depends on runs, through the intra-project closure. A declaration of a
// command the workspace-once activation plans does not count: it reads for no
// project (answersForProjects).
func (idx *taskIndex) attributes() bool {
	for _, task := range idx.tasks {
		for _, declared := range task.declarations {
			if answersForProjects(declared.job) && (len(declared.files) > 0 || len(declared.workspaceFiles) > 0) {
				return true
			}
		}
	}
	return false
}

// addExtension folds one manifest's commands into the index.
func (idx *taskIndex) addExtension(
	ext *extensionmodel.ExtensionDescription,
	successors map[string]map[string]bool,
	commandDeps map[string]map[string][]*extensionmodel.JobDefinition,
) {
	if ext == nil {
		return
	}
	for command, job := range ext.Jobs {
		if job == nil {
			continue
		}
		if job.CommandName != "" {
			command = job.CommandName
		}
		job = withDeclaringExtension(job, ext)
		idx.recordRuntimeEntries(ext, command, job)
		for _, scope := range idx.addCommand(ext, command, job, successors) {
			register(idx.byCommand, command, scope)
			register(idx.byExtension, ext.Name, scope)
			register(idx.byExtension, wsproto.CleanWorkspacePath(ext.RelPath), scope)
			idx.registerDeclaring(ext.Name, scope, job)
			idx.registerDeclaring(wsproto.CleanWorkspacePath(ext.RelPath), scope, job)
		}
		// A session barrier ("!cmd") orders two commands across the session
		// and carries no data, so it is not an impact edge. A dependency on
		// one step ("cmd~step") links the whole command, which widens the
		// closure and never narrows it. A dependency on the dependency
		// closure ("^cmd") reads the command in other projects, so it is
		// linked across projects (linkCommandDeps).
		for _, rawPrerequisite := range job.CommandDependsOn {
			prerequisite := extensionmodel.ParseCommandDependency(rawPrerequisite)
			if prerequisite.Session || prerequisite.Command == "" {
				continue
			}
			key := command
			if prerequisite.Dependencies {
				key = dependencyClosureKey + command
			}
			if commandDeps[key] == nil {
				commandDeps[key] = make(map[string][]*extensionmodel.JobDefinition)
			}
			if !slices.Contains(commandDeps[key][prerequisite.Command], job) {
				commandDeps[key][prerequisite.Command] = append(commandDeps[key][prerequisite.Command], job)
			}
		}
	}
}

// projectCommandLink is one `^command` dependency a project names under
// commands.<command>.dependsOn of its putnami.json.
type projectCommandLink struct {
	project, dependent, prerequisite string
}

// addProjectCommandDeps folds into commandDeps the same-project prerequisites
// projects name under commands.<command>.dependsOn of their putnami.json, which link a command's tasks after the prerequisite's in every
// project, as an intra-project link does, and returns the `^command` ones,
// which linkProjectCommandDeps links for the projects that name them alone.
func addProjectCommandDeps(ws *workspacemodel.Workspace, commandDeps map[string]map[string][]*extensionmodel.JobDefinition) []projectCommandLink {
	if ws == nil {
		return nil
	}
	var links []projectCommandLink
	for _, project := range ws.Projects {
		if project == nil || project.Config == nil {
			continue
		}
		for command, declared := range project.Config.Commands {
			for _, rawPrerequisite := range declared.DependsOn {
				prerequisite := extensionmodel.ParseCommandDependency(rawPrerequisite)
				if prerequisite.Session || prerequisite.Command == "" {
					continue
				}
				if prerequisite.Dependencies {
					links = append(links, projectCommandLink{project: project.ID, dependent: command, prerequisite: prerequisite.Command})
					continue
				}
				if commandDeps[command] == nil {
					commandDeps[command] = make(map[string][]*extensionmodel.JobDefinition)
				}
				if _, ok := commandDeps[command][prerequisite.Command]; !ok {
					commandDeps[command][prerequisite.Command] = nil
				}
			}
		}
	}
	return links
}

// linkProjectCommandDeps links each project's `^command` dependency: the
// prerequisite's task scopes travel on through every dependent, so a project
// further up the closure still reaches them, and reach the dependent
// command's scopes in that project alone, and in the answer for an unknown
// project (TasksReachedFrom), which reads every link.
func (idx *taskIndex) linkProjectCommandDeps(links []projectCommandLink) {
	for _, link := range links {
		for _, before := range idx.byCommand[link.prerequisite] {
			register(idx.reachedBy, before, before)
			idx.travelsOn[before] = true
			for _, after := range idx.byCommand[link.dependent] {
				register(idx.reachedBy, before, after)
				via := idx.projectReachedVia[before]
				if via == nil {
					via = make(map[string]map[string]bool)
					idx.projectReachedVia[before] = via
				}
				if via[after] == nil {
					via[after] = make(map[string]bool)
				}
				via[after][link.project] = true
			}
		}
	}
}

// withDeclaringExtension returns job naming the extension that declares it,
// as discovery fills it in: a copy carrying the manifest's name or
// workspace-relative path where the job leaves it empty, and job itself when
// it names both or the manifest has neither. The planner's job is left as it
// is.
func withDeclaringExtension(job *extensionmodel.JobDefinition, ext *extensionmodel.ExtensionDescription) *extensionmodel.JobDefinition {
	fillName := job.ExtensionName == "" && ext.Name != ""
	fillPath := job.ExtensionPath == "" && ext.RelPath != ""
	if !fillName && !fillPath {
		return job
	}
	named := *job
	if fillName {
		named.ExtensionName = ext.Name
	}
	if fillPath {
		named.ExtensionPath = ext.RelPath
	}
	return &named
}

// dependencyClosureKey prefixes a command in commandDeps whose prerequisites
// run across its project's dependency closure (`^command`).
const dependencyClosureKey = "^"

// linkCommandDeps turns each command-level prerequisite into intra-project task
// edges. The planner makes a command's root steps depend on the prerequisite
// command's leaf steps in the same project; every pair is linked here rather
// than the exact roots and leaves, which widens the closure and never narrows
// it.
//
// A prerequisite across the dependency closure (`^command`) runs in the
// projects the dependent's project depends on, transitively. Each of its task
// scopes reaches the dependent command's scopes in a dependent project, and
// reaches itself, so the change travels on to every project further up the
// closure, as a closure port does. The dependent command's scopes are reached
// in a dependent project only where a command that declares the dependency
// may be planned (reachedVia); the prerequisite's own scopes travel on
// whatever the dependent plans (travelsOn).
func (idx *taskIndex) linkCommandDeps(successors map[string]map[string]bool, commandDeps map[string]map[string][]*extensionmodel.JobDefinition) {
	for command, prerequisites := range commandDeps {
		if dependent, closure := strings.CutPrefix(command, dependencyClosureKey); closure {
			for prerequisite, declaring := range prerequisites {
				for _, before := range idx.byCommand[prerequisite] {
					register(idx.reachedBy, before, before)
					idx.travelsOn[before] = true
					for _, after := range idx.byCommand[dependent] {
						register(idx.reachedBy, before, after)
						for _, job := range declaring {
							idx.registerReachedVia(before, after, job)
						}
					}
				}
			}
			continue
		}
		for prerequisite := range prerequisites {
			for _, before := range idx.byCommand[prerequisite] {
				for _, after := range idx.byCommand[command] {
					link(successors, before, after)
				}
			}
		}
	}
}

// addCommand folds one command's steps in and returns the task scopes it
// declares.
func (idx *taskIndex) addCommand(
	ext *extensionmodel.ExtensionDescription,
	command string,
	job *extensionmodel.JobDefinition,
	successors map[string]map[string]bool,
) []string {
	if len(job.PipelineSteps) == 0 {
		// A command with no pipeline is one job named after the command.
		scope := command
		idx.mergeTask(scope, command, job, job.FilePatterns, nil, nil, nil, job.TaskCachePolicy != nil && job.TaskCachePolicy.Key != nil && job.TaskCachePolicy.Key.NestedProjects)
		idx.tasks[scope].readsCommandLayer = true
		return []string{scope}
	}
	scopes := make([]string, 0, len(job.PipelineSteps))
	for _, step := range job.PipelineSteps {
		scope := taskScope(command, step.ID)
		files, closureFiles, workspaceFiles, nested := stepKeyPatterns(ext, step.Task)
		idx.mergeTask(scope, command, job, append(files, job.FilePatterns...), closureFiles, workspaceFiles, stepSelectors(ext, job, step.Task), nested)
		if step.ReadsCommandLayer() {
			idx.tasks[scope].readsCommandLayer = true
		}
		scopes = append(scopes, scope)
		for _, dep := range step.DependsOn {
			if upstream, ok := strings.CutPrefix(dep, "^"); ok {
				// The `^` reference the planner resolves against every
				// dependency: this step runs after the SAME command's step of
				// that name, in the other project.
				register(idx.reachedBy, taskScope(command, upstream), scope)
				idx.registerReachedVia(taskScope(command, upstream), scope, job)
				continue
			}
			link(successors, taskScope(command, dep), scope)
		}
		// A finalizer runs BECAUSE its producer and consumers ran, and it is the
		// only step that tears down what they provisioned. It declares no
		// dependency on them — the relation points the other way — so without
		// this edge a scope that names `test` would drop the teardown of the
		// environment that `test` ran against, and the run would leak it.
		if step.Finalizes != nil {
			for _, member := range append([]string{step.Finalizes.Producer}, step.Finalizes.Consumers...) {
				link(successors, taskScope(command, member), scope)
			}
		}
	}
	return scopes
}

// stepKeyPatterns reads a step's task input ports the way the cache does:
// through the protocol's DeriveTaskCacheKey, so selection and the key stand on
// one declaration and one grammar.
//
// files carries the closure ports' patterns too — the closure covers the seed
// project — and closureFiles repeats them alone, because a file one of them
// selects is also read by every dependent that runs the task. nested reports
// whether those patterns read below the roots of the projects nested in the
// project they read (TaskInputPort.NestedProjects).
func stepKeyPatterns(ext *extensionmodel.ExtensionDescription, taskName string) (files, closureFiles, workspaceFiles []string, nested bool) {
	task, ok := ext.Tasks[taskName]
	if !ok {
		return nil, nil, nil, false
	}
	if len(task.Inputs) > 0 {
		key := extensionmodel.DeriveTaskCacheKey(task.Inputs)
		return append(append([]string(nil), key.Files...), key.ClosureFiles...),
			append([]string(nil), key.ClosureFiles...), key.WorkspaceFiles, key.NestedProjects
	}
	if task.Cache != nil && task.Cache.Key != nil {
		return append(append([]string(nil), task.Cache.Key.Files...), task.Cache.Key.ClosureFiles...),
			append([]string(nil), task.Cache.Key.ClosureFiles...), task.Cache.Key.WorkspaceFiles, task.Cache.Key.NestedProjects
	}
	return nil, nil, nil, false
}

// stepSelectors lists the input selectors a step's task names in its project
// inputs, each with the extension that declares the task and the command job
// whose step runs it.
func stepSelectors(ext *extensionmodel.ExtensionDescription, job *extensionmodel.JobDefinition, taskName string) []indexedSelector {
	task, ok := ext.Tasks[taskName]
	if !ok {
		return nil
	}
	var selectors []indexedSelector
	nested := len(task.Inputs) > 0 && extensionmodel.DeriveTaskCacheKey(task.Inputs).NestedProjects ||
		len(task.Inputs) == 0 && task.Cache != nil && task.Cache.Key != nil && task.Cache.Key.NestedProjects
	for _, input := range extproto.TaskSelectorInputs(task) {
		selectors = append(selectors, indexedSelector{extension: ext.Name, job: job, input: input, nested: nested})
	}
	return selectors
}

// mergeTask folds one command's declaration of a task scope in: its patterns
// join the scope's union and are kept with the command that declares them.
func (idx *taskIndex) mergeTask(
	scope, command string,
	job *extensionmodel.JobDefinition,
	files, closureFiles, workspaceFiles []string,
	selectors []indexedSelector,
	nested bool,
) {
	task, known := idx.tasks[scope]
	if !known {
		task = &indexedTask{scope: scope, command: command}
		idx.tasks[scope] = task
	}
	if !slices.Contains(task.jobs, job) {
		task.jobs = append(task.jobs, job)
	}
	task.files = mergePatterns(task.files, files)
	task.closureFiles = mergePatterns(task.closureFiles, closureFiles)
	task.workspaceFiles = mergePatterns(task.workspaceFiles, workspaceFiles)
	task.selectors = append(task.selectors, selectors...)
	task.readsNested = task.readsNested || nested
	if len(files) > 0 || len(closureFiles) > 0 || len(workspaceFiles) > 0 {
		task.declarations = append(task.declarations, indexedPatterns{
			job:            job,
			files:          mergePatterns(nil, files),
			closureFiles:   mergePatterns(nil, closureFiles),
			workspaceFiles: mergePatterns(nil, workspaceFiles),
			nested:         nested,
		})
	}
}

// buildClosure resolves the transitive intra-project successors of every task
// scope, so one lookup answers "this task and everything that depends on it".
func (idx *taskIndex) buildClosure(successors map[string]map[string]bool) {
	for scope := range idx.tasks {
		reached := map[string]bool{scope: true}
		stack := []string{scope}
		for len(stack) > 0 {
			current := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			for next := range successors[current] {
				if reached[next] {
					continue
				}
				reached[next] = true
				stack = append(stack, next)
			}
		}
		idx.closure[scope] = sortedSet(reached)
	}
	any := make(map[string]bool)
	for source, reached := range idx.reachedBy {
		idx.reachedBy[source] = idx.closureOf(reached)
		for _, scope := range idx.reachedBy[source] {
			any[scope] = true
		}
	}
	// A project that runs every task moved every file its closure ports
	// select, so it carries what a closure scope carries too.
	for scope, task := range idx.tasks {
		if len(task.closureFiles) == 0 {
			continue
		}
		any[closureScopePrefix+scope] = true
		for _, next := range idx.closure[scope] {
			any[next] = true
		}
	}
	idx.reachedByAny = sortedSet(any)
}

// bindExtensionProjects maps each in-workspace extension project onto the task
// scopes its own manifest declares, each QUALIFIED by that extension project's
// id: `/go/extension#build~describe`.
//
// The qualifier is what keeps the extension-consumer edge narrow. Two extensions routinely declare the same command and step — Go and
// TypeScript both declare `build~generate` — so an unqualified entry would let a
// Go tool change keep a consumer's TypeScript jobs of the same name, on every
// project that runs under both.
//
// An extension is discovered from its project directory, so the description's
// workspace-relative path is the project's path; names are not compared,
// because a registry-installed extension can share a name with a project. A
// pinned build that replaces a project's manifest of the same name binds that
// project to the tasks the pinned build declares, and the project then has no
// own manifest: the file in its directory is not what its consumers run
// (TasksOfManifestChange).
func (idx *taskIndex) bindExtensionProjects(extensions []*extensionmodel.ExtensionDescription) {
	byPath := make(map[string]string, len(idx.ws.Projects))
	for _, p := range idx.ws.Projects {
		byPath[wsproto.CleanWorkspacePath(p.Path)] = p.ID
	}
	pinned := make(map[string]bool)
	for _, ext := range extensions {
		if ext == nil {
			continue
		}
		projectPath, declared := ext.RelPath, wsproto.CleanWorkspacePath(ext.RelPath)
		if projectPath == "" {
			projectPath, declared = ext.PinnedOver, ext.Name
		}
		if projectPath == "" {
			continue
		}
		id, ok := byPath[wsproto.CleanWorkspacePath(projectPath)]
		if !ok {
			continue
		}
		if ext.RelPath == "" {
			pinned[id] = true
		} else {
			idx.ownManifests[id] = true
		}
		scopes := append([]string(nil), idx.extensionProjects[id]...)
		for _, scope := range idx.byExtension[declared] {
			qualified := id + extensionScopeSeparator + scope
			scopes = append(scopes, qualified)
			for _, job := range idx.declaring[declared][scope] {
				if !slices.Contains(idx.extensionCommands[qualified], job) {
					idx.extensionCommands[qualified] = append(idx.extensionCommands[qualified], job)
				}
			}
		}
		idx.extensionProjects[id] = dedupeSortedStrings(scopes)
		if ext.Runtime != nil && ext.Runtime.Prepare != nil && len(ext.Runtime.Prepare.Inputs) > 0 {
			idx.runtimeInputs[id] = append(append([]string(nil), ext.Runtime.Prepare.Inputs...), "!**/*_test.go")
		}
	}
	for id := range pinned {
		delete(idx.ownManifests, id)
	}
}

// ReadsAsExtensionRuntime reports whether a path is part of an in-workspace
// extension's RUNTIME: a file its `runtime.prepare.inputs` select, test files
// excluded.
//
// Such a file is compiled or embedded into the binary every consumer executes
// — `go/extension/tools/versions.json` is embedded and pins the linters every
// Go consumer runs — whatever task of the extension project happens to declare
// it. The index merges every manifest's patterns per `<command>~<step>`, so a
// foreign extension's `lint~check` over `**/*.json` claims that file; left to
// that answer, the extension would run a lint task it does not have and no
// consumer would be reached. The model keeps such a project whole instead.
func (idx *taskIndex) ReadsAsExtensionRuntime(projectID, path string) bool {
	patterns := idx.runtimeInputs[projectID]
	if len(patterns) == 0 {
		return false
	}
	project := idx.ws.ProjectByID(projectID)
	if project == nil {
		return false
	}
	rel, relative := projectRelative(project, filepath.ToSlash(filepath.Clean(path)))
	if !relative || isParentRelative(rel) {
		return false
	}
	return wsproto.SelectsPath(rel, patterns)
}

// TasksReadingPath returns the tasks of a project whose declared inputs select
// a workspace-relative path, closed under the tasks that depend on them, but
// for a task read there only because a dependent may run its command, which
// claims itself alone (credit).
//
// Three declarations answer, and they are the three the cache hasher reads for
// the same job: the task's own input ports, the project's option layers
// (`options.<layer>.filePatterns`, attributed to the layer's tasks), and the
// project's cross-project generate assets, which every job of the project keys
// on and therefore every task reads.
//
// The two pattern families are matched over different reaches, because their
// authors are different. A task's `from: "project"` ports are written ONCE in an
// extension manifest for every project that runs under it (`**/*.go`), so they
// are read inside the project root and nowhere else; letting one escape would
// have every Go project read every Go file in the workspace. A project's own
// option layers are written BY that project and may name a file above its root
// on purpose — `../../**/putnami.json`, `git:**` — so they are matched in the
// "../" form filepath.Rel produces, the same coordinate system the cache hasher
// resolves them in and the model's declared-input index seeds from. Answering
// "no task reads this" for such a layer would drop exactly the drift gates that
// exist to watch files they do not own.
//
// A task's ports are read only where the command that declares them may be
// planned, as the header states: in the project for its own ports, and in the
// project or one of its dependents for a `closure` port, whose closure scope
// then travels to the dependents, and for the ports of a step a dependent's
// step names through `^`. A command the workspace-once activation plans
// answers for no project.
//
// A file wsproto.IsNamedOnlyInput reports is read only by a task whose pattern
// names it, as every pattern match below states (wsproto.SelectsPath).
func (idx *taskIndex) TasksReadingPath(projectID, path string) []string {
	project := idx.ws.ProjectByID(projectID)
	if project == nil {
		return nil
	}
	lookup := filepath.ToSlash(filepath.Clean(path))
	rel, relative := projectRelative(project, lookup)
	if idx.readsAsGenerateAsset(project, lookup) {
		return idx.closureOf(idx.every)
	}
	inProject := relative && !isParentRelative(rel)
	reading := make(map[string]bool)
	carried := make(map[string]bool)
	dir := filepath.Join(idx.ws.Root, project.Path)
	layers := declaredLayerPatterns(project)
	// stopped reports whether a declaration's patterns stop before rel: rel
	// lies below the root of a project nested in this one, and neither the
	// declaration, which does not declare nestedProjects, nor any option layer
	// of the project names that root. The key stops there by the same rule
	// (cachekey.KeyFilePatterns); a layer that names the root is counted for
	// every task, the wider answer.
	nestedRoot, belowNested := "", false
	if inProject {
		nestedRoot, belowNested = workspacemodel.UnderNestedRoot(workspacemodel.NestedProjectRoots(idx.ws, project), rel)
	}
	var layerPatterns []string
	for _, patterns := range layers {
		layerPatterns = append(layerPatterns, patterns...)
	}
	stopped := func(nested bool, patterns []string) bool {
		if !belowNested || nested {
			return false
		}
		return len(workspacemodel.NestedProjectStops([]string{nestedRoot}, append(slices.Clip(patterns), layerPatterns...))) > 0
	}
	for _, scope := range idx.every {
		task := idx.tasks[scope]
		if inProject && idx.selectorsRead(task, project, dir, rel) {
			reading[scope] = true
		}
		for _, declared := range task.declarations {
			if !answersForProjects(declared.job) {
				continue
			}
			if inProject && !stopped(declared.nested, declared.files) && wsproto.SelectsPath(rel, declared.files) {
				idx.credit(scope, declared.job, project, reading, carried)
				if wsproto.SelectsPath(rel, declared.closureFiles) && idx.mayPlanInClosureOf(declared.job, project) {
					reading[closureScopePrefix+scope] = true
				}
				continue
			}
			if wsproto.SelectsPath(lookup, declared.workspaceFiles) {
				idx.credit(scope, declared.job, project, reading, carried)
			}
		}
	}
	for layer, patterns := range layers {
		if !relative || !wsproto.SelectsPath(rel, patterns) {
			continue
		}
		for _, scope := range idx.layerTasks(layer) {
			if stopped(idx.tasks[scope].readsNested, idx.tasks[scope].files) {
				continue
			}
			if idx.plannedFor(scope, project) {
				reading[scope] = true
			}
		}
	}
	if len(reading) == 0 && len(carried) == 0 {
		return nil
	}
	for _, scope := range idx.closureOf(sortedSet(reading)) {
		carried[scope] = true
	}
	return sortedSet(carried)
}

// credit records a port of scope, which job declares, as read in project:
// into reading where the planner may run job there, so the project's steps
// that follow it read the change too, and into carried where only a project
// that depends on it may run it through a `^` reference (readsWhere). The
// project runs none of its own steps after a step it does not run, so a
// carried task claims itself alone, and a dependent takes it through
// TasksReachedIn.
func (idx *taskIndex) credit(scope string, job *extensionmodel.JobDefinition, project *workspacemodel.Project, reading, carried map[string]bool) {
	switch {
	case idx.mayPlan(job, project):
		reading[scope] = true
	case idx.readsWhere(scope, job, project):
		carried[scope] = true
	}
}

// selectorsRead reports whether an input selector the task names reads rel in
// project, whose directory is dir. A selector whose command the planner cannot
// run in the project, or plans once for the workspace, reads nothing there.
// Without a matcher each other selector reads every path but a file
// wsproto.IsNamedOnlyInput reports, which a selector reads only when its
// extension lists the file: a task wrongly left out is a gate that never ran.
func (idx *taskIndex) selectorsRead(task *indexedTask, project *workspacemodel.Project, dir, rel string) bool {
	for _, selector := range task.selectors {
		if !answersForProjects(selector.job) || !idx.mayPlan(selector.job, project) {
			continue
		}
		if idx.inputs == nil {
			if !wsproto.IsNamedOnlyInput(rel) {
				return true
			}
			continue
		}
		if idx.inputs.SelectsInput(idx.selectorQuery(selector, project, dir), rel) {
			return true
		}
	}
	return false
}

// answersForProjects reports whether a command's declarations can credit a
// changed path to a project: every command but one the workspace-once
// activation plans, which the engine plans on every impacted run whatever the
// selection. A declaration with no command answers.
func answersForProjects(job *extensionmodel.JobDefinition) bool {
	return job == nil || job.Activation != workspaceOnceActivation
}

// mayPlan reports mayPlanJob for job in project, once per pair. A declaration
// with no command job, or whose command names no extension, takes part in
// every project: the index cannot tell where it runs, and errs wide.
func (idx *taskIndex) mayPlan(job *extensionmodel.JobDefinition, project *workspacemodel.Project) bool {
	if job == nil || (job.ExtensionName == "" && job.ExtensionPath == "") {
		return true
	}
	key := plannedKey{job: job, project: project.ID}
	memo := idx.planned
	memo.mu.Lock()
	defer memo.mu.Unlock()
	if planned, ok := memo.answers[key]; ok {
		return planned
	}
	if memo.projectRoots == nil {
		memo.projectRoots = make(map[string]bool, len(idx.ws.Projects))
		for _, p := range idx.ws.Projects {
			memo.projectRoots[filepath.Clean(filepath.Join(idx.ws.Root, filepath.FromSlash(p.Path)))] = true
		}
	}
	dir := filepath.Join(idx.ws.Root, filepath.FromSlash(project.Path))
	planned := mayPlanJob(project, job, func(patterns []string) bool {
		key := dir + "\x00" + strings.Join(patterns, "\x01")
		found, ok := memo.hasFiles[key]
		if !ok {
			found = HasActivationFiles(dir, patterns, memo.projectRoots)
			memo.hasFiles[key] = found
		}
		return found
	})
	memo.answers[key] = planned
	return planned
}

// readsWhere reports whether a port of scope, which job declares, is read in
// project: where the planner may run job there, or, for a step a dependent's
// step names through `^`, where it may run in a project that depends on it.
func (idx *taskIndex) readsWhere(scope string, job *extensionmodel.JobDefinition, project *workspacemodel.Project) bool {
	if idx.mayPlan(job, project) {
		return true
	}
	return len(idx.reachedBy[scope]) > 0 && idx.mayPlanInClosureOf(job, project)
}

// mayPlanInClosureOf reports whether job may be planned in project or in a
// project that depends on it, transitively: the projects whose `closure` ports
// and `^` steps read project's files. Without a graph it answers true.
func (idx *taskIndex) mayPlanInClosureOf(job *extensionmodel.JobDefinition, project *workspacemodel.Project) bool {
	if idx.mayPlan(job, project) {
		return true
	}
	if idx.ws.Graph == nil {
		return true
	}
	for _, id := range idx.ws.Graph.TransitiveDependentsOf([]string{project.ID}) {
		if dependent := idx.ws.ProjectByID(id); dependent != nil && idx.mayPlan(job, dependent) {
			return true
		}
	}
	return false
}

// PrimeChangedPaths asks the extensions once for every input selector the
// tasks name in each project a changed path falls in, before the impact pass
// reads them path by path. It asks for no selector in a project the planner
// cannot run its command in.
func (idx *taskIndex) PrimeChangedPaths(paths []string) {
	if idx.inputs == nil {
		return
	}
	projects := make(map[string]*workspacemodel.Project)
	for _, path := range paths {
		lookup := filepath.ToSlash(filepath.Clean(path))
		for _, project := range workspacemodel.ProjectOwnersForPath(idx.ws, lookup) {
			projects[project.ID] = project
		}
		for _, project := range workspacemodel.EnclosingProjectsOfPath(idx.ws, lookup) {
			projects[project.ID] = project
		}
	}
	var queries []InputSelectorQuery
	for _, id := range sortedProjectIDs(projects) {
		dir := filepath.Join(idx.ws.Root, projects[id].Path)
		for _, scope := range idx.every {
			for _, selector := range idx.tasks[scope].selectors {
				if answersForProjects(selector.job) && idx.mayPlan(selector.job, projects[id]) {
					queries = append(queries, idx.selectorQuery(selector, projects[id], dir))
				}
			}
		}
	}
	if len(queries) > 0 {
		idx.inputs.PrimeInputs(queries)
	}
}

// selectorQuery is the query the key sends for selector in project, whose
// directory is dir: its patterns stop at the project's nested roots as
// cachekey.JobInputQueries stops them (StopAtNestedRoots).
func (idx *taskIndex) selectorQuery(selector indexedSelector, project *workspacemodel.Project, dir string) InputSelectorQuery {
	return InputSelectorQuery{
		Extension: selector.extension,
		Dir:       dir,
		Selector:  selector.input.Selector,
		Patterns:  workspacemodel.StopAtNestedRoots(idx.ws, project, selector.input.Patterns, selector.nested),
	}
}

func sortedProjectIDs(projects map[string]*workspacemodel.Project) []string {
	ids := make([]string, 0, len(projects))
	for id := range projects {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// TasksReachedFrom returns the tasks a dependent runs because the listed tasks
// of a project it reads moved. A nil list stands for every task.
func (idx *taskIndex) TasksReachedFrom(tasks []string) []string {
	if tasks == nil {
		return idx.reachedByAny
	}
	reached := make(map[string]bool)
	for _, task := range tasks {
		if inner, closure := strings.CutPrefix(task, closureScopePrefix); closure {
			// A closure port reads the file in every project of the
			// dependency closure: the dependent runs the same task, and the
			// closure scope travels on so the next dependent does too.
			reached[task] = true
			for _, next := range idx.closure[inner] {
				reached[next] = true
			}
			continue
		}
		for _, next := range idx.reachedBy[task] {
			reached[next] = true
		}
	}
	return sortedSet(reached)
}

// TasksReachedIn is TasksReachedFrom for one dependent project: a `^` step
// reference or a `^command` dependency reaches the project only when a
// command that declares it may be planned there, so one stack's `^test`
// carries no other stack's test step. A closure scope, and the prerequisite
// of a `^command` dependency, travel as they do in TasksReachedFrom, but a
// closure scope claims its task and the tasks that follow it only where a
// command that declares its closure port may be planned (closurePlannedIn):
// elsewhere it travels on alone, so a dependent that only relays it to the
// project that packages its closure runs nothing for it. A nil list stands
// for every task; an unknown project gets TasksReachedFrom.
func (idx *taskIndex) TasksReachedIn(projectID string, tasks []string) []string {
	project := idx.ws.ProjectByID(projectID)
	if project == nil {
		return idx.TasksReachedFrom(tasks)
	}
	reached := make(map[string]bool)
	through := func(upstream string) {
		if idx.travelsOn[upstream] {
			for _, next := range idx.closureOf([]string{upstream}) {
				reached[next] = true
			}
		}
		for scope, jobs := range idx.reachedVia[upstream] {
			if idx.anyPlanned(jobs, project) {
				for _, next := range idx.closureOf([]string{scope}) {
					reached[next] = true
				}
			}
		}
		for scope, projects := range idx.projectReachedVia[upstream] {
			if projects[project.ID] {
				for _, next := range idx.closureOf([]string{scope}) {
					reached[next] = true
				}
			}
		}
	}
	travel := func(scope string) {
		reached[closureScopePrefix+scope] = true
		if !idx.closurePlannedIn(scope, project) {
			return
		}
		for _, next := range idx.closure[scope] {
			reached[next] = true
		}
	}
	if tasks == nil {
		for upstream := range idx.reachedVia {
			through(upstream)
		}
		for upstream := range idx.travelsOn {
			through(upstream)
		}
		for upstream := range idx.projectReachedVia {
			through(upstream)
		}
		for scope, task := range idx.tasks {
			if len(task.closureFiles) > 0 {
				travel(scope)
			}
		}
		return sortedSet(reached)
	}
	for _, task := range tasks {
		if inner, closure := strings.CutPrefix(task, closureScopePrefix); closure {
			travel(inner)
			continue
		}
		through(task)
	}
	return sortedSet(reached)
}

// closurePlannedIn reports whether a command that declares a closure port of
// scope answers for projects and may be planned in project.
func (idx *taskIndex) closurePlannedIn(scope string, project *workspacemodel.Project) bool {
	task := idx.tasks[scope]
	if task == nil {
		return false
	}
	for _, declared := range task.declarations {
		if len(declared.closureFiles) > 0 && answersForProjects(declared.job) && idx.mayPlan(declared.job, project) {
			return true
		}
	}
	return false
}

// registerReachedVia records that job's step of scope names upstream through
// a `^` reference.
func (idx *taskIndex) registerReachedVia(upstream, scope string, job *extensionmodel.JobDefinition) {
	via := idx.reachedVia[upstream]
	if via == nil {
		via = make(map[string][]*extensionmodel.JobDefinition)
		idx.reachedVia[upstream] = via
	}
	if !slices.Contains(via[scope], job) {
		via[scope] = append(via[scope], job)
	}
}

// anyPlanned reports whether one of jobs answers for projects and may be
// planned in project.
func (idx *taskIndex) anyPlanned(jobs []*extensionmodel.JobDefinition, project *workspacemodel.Project) bool {
	for _, job := range jobs {
		if answersForProjects(job) && idx.mayPlan(job, project) {
			return true
		}
	}
	return false
}

// checkingKinds are the command kinds whose result is a report on the
// project, never a file a consumer executes.
var checkingKinds = []string{
	extproto.CommandKindVerification,
	extproto.CommandKindCriteria,
	extproto.CommandKindDiagnostics,
}

// TasksBuildingRuntime returns the entries of tasks that may build what an
// extension's consumers execute: it drops an entry when every command that
// declares it is of a checking kind, and a closure entry: it marks the files
// the project's dependents read for a task of their own, and builds nothing
// in the project that carries it, which takes the task itself where it runs
// it (TasksReachedIn). A qualified entry is answered by the commands of its
// extension. An entry the index attributes to no command stays.
func (idx *taskIndex) TasksBuildingRuntime(tasks []string) []string {
	building := make([]string, 0, len(tasks))
	for _, task := range tasks {
		if strings.HasPrefix(task, closureScopePrefix) {
			continue
		}
		if !idx.checksOnly(task) {
			building = append(building, task)
		}
	}
	return building
}

// checksOnly reports whether every command that declares the task is of a
// checking kind. A task no command is known to declare is not.
func (idx *taskIndex) checksOnly(task string) bool {
	scope := strings.TrimPrefix(task, closureScopePrefix)
	jobs, qualified := idx.extensionCommands[scope]
	if !qualified {
		if _, unqualified, cut := strings.Cut(scope, extensionScopeSeparator); cut {
			scope = unqualified
		}
		if indexed := idx.tasks[scope]; indexed != nil {
			jobs = indexed.jobs
		}
	}
	if len(jobs) == 0 {
		return false
	}
	for _, job := range jobs {
		if job == nil || !slices.Contains(checkingKinds, job.Traits.Kind) {
			return false
		}
	}
	return true
}

// TasksOfExtension returns the task scopes an in-workspace extension project's
// manifest declares.
func (idx *taskIndex) TasksOfExtension(extensionProjectID string) []string {
	return idx.extensionProjects[extensionProjectID]
}

// registerDeclaring records that job, a command of the extension key names,
// declares scope.
func (idx *taskIndex) registerDeclaring(key, scope string, job *extensionmodel.JobDefinition) {
	if idx.declaring[key] == nil {
		idx.declaring[key] = make(map[string][]*extensionmodel.JobDefinition)
	}
	if !slices.Contains(idx.declaring[key][scope], job) {
		idx.declaring[key][scope] = append(idx.declaring[key][scope], job)
	}
}

// TasksPlannedIn returns the entries of tasks that the planner may run in the
// project: a qualified task scope stays when one of the extension's commands
// that declare it may be planned there (mayPlanJob). A command the
// workspace-once activation plans answers for no project (answersForProjects):
// the engine plans it once on every impacted run, whatever the selection.
//
// It errs wide. An entry the index attributes to no command stays: a task a
// confined manifest change removed, or a scope the index did not qualify. So
// does every entry when the project is unknown.
func (idx *taskIndex) TasksPlannedIn(projectID string, tasks []string) []string {
	project := idx.ws.ProjectByID(projectID)
	if project == nil {
		return tasks
	}
	planned := make([]string, 0, len(tasks))
	for _, task := range tasks {
		commands, attributed := idx.extensionCommands[task]
		if !attributed {
			planned = append(planned, task)
			continue
		}
		for _, job := range commands {
			if answersForProjects(job) && idx.mayPlan(job, project) {
				planned = append(planned, task)
				break
			}
		}
	}
	return planned
}

// layerTasks attributes one option layer to task scopes, by the same rule the
// cache key's layer grouping applies: a COMMAND layer reaches that command's
// tasks, an EXTENSION layer reaches the tasks that extension declares, and
// `<extension>:<command>` reaches the intersection. A command layer, bare or
// qualified, leaves out a task whose every declaring step declares
// commandLayerInputs false. A layer that resolves to neither reaches every
// task — an unattributed declaration is read by whoever asks for it, and
// erring wide here costs a cache hit.
func (idx *taskIndex) layerTasks(layer string) []string {
	if extRef, command, qualified := strings.Cut(layer, ":"); qualified {
		scopes := idx.extensionRefTasks(extRef)
		if len(scopes) == 0 {
			// An extension reference nothing resolves is an unattributed
			// declaration, exactly like an unqualified one below.
			return idx.every
		}
		return idx.commandLayerReaders(intersectSorted(scopes, idx.byCommand[command]))
	}
	if scopes, ok := idx.byCommand[layer]; ok {
		return idx.commandLayerReaders(scopes)
	}
	if scopes := idx.extensionRefTasks(layer); len(scopes) > 0 {
		return scopes
	}
	return idx.every
}

// plannedFor reports whether a command that declares the task scope may be
// planned in project: an option layer is read only by a task the project runs,
// as a task's own ports are (readsWhere).
func (idx *taskIndex) plannedFor(scope string, project *workspacemodel.Project) bool {
	task := idx.tasks[scope]
	return task == nil || idx.anyPlanned(task.jobs, project)
}

// commandLayerReaders keeps the scopes a step reads its command layers for.
func (idx *taskIndex) commandLayerReaders(scopes []string) []string {
	readers := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		if idx.tasks[scope].readsCommandLayer {
			readers = append(readers, scope)
		}
	}
	return readers
}

// extensionRefTasks resolves an option layer's extension reference — a package
// name, a workspace path, or a project ID — onto the tasks that extension
// declares.
func (idx *taskIndex) extensionRefTasks(ref string) []string {
	if scopes, ok := idx.byExtension[ref]; ok {
		return scopes
	}
	if scopes, ok := idx.byExtension[wsproto.CleanWorkspacePath(strings.TrimPrefix(ref, "./"))]; ok {
		return scopes
	}
	if p := idx.ws.ProjectByID(ref); p != nil {
		return idx.byExtension[wsproto.CleanWorkspacePath(p.Path)]
	}
	return nil
}

// readsAsGenerateAsset reports whether a path is one of the project's
// cross-project generate assets. Such a file is folded into EVERY job's key of
// the declaring project (cachekey.GenerateAssetFiles), so every task reads it.
// A file wsproto.IsNamedOnlyInput reports under an asset directory is not
// folded in (store.ExtraKeyFiles): only an asset that names the file itself
// reads it.
func (idx *taskIndex) readsAsGenerateAsset(project *workspacemodel.Project, path string) bool {
	for _, source := range idx.assets[project.ID] {
		source = filepath.ToSlash(filepath.Clean(source))
		if path == source || (strings.HasPrefix(path, source+"/") && !wsproto.IsNamedOnlyInput(path)) {
			return true
		}
	}
	return false
}

// closureOf expands task scopes with everything that depends on them inside the
// project.
func (idx *taskIndex) closureOf(scopes []string) []string {
	reached := make(map[string]bool, len(scopes))
	for _, scope := range scopes {
		for _, next := range idx.closure[scope] {
			reached[next] = true
		}
		reached[scope] = true
	}
	return sortedSet(reached)
}

// register adds one task scope under an index key, keeping the entry sorted
// and free of repeats.
func register(into map[string][]string, key, scope string) {
	if key == "" {
		return
	}
	into[key] = dedupeSortedStrings(append(into[key], scope))
}

// declaredLayerPatterns reads each option layer's `filePatterns` as its own
// pattern set, the way the model's declared-input index does: a real key groups
// the layers that apply to one job, so evaluating each alone applies strictly
// weaker exclusions and can never select less than the key reads.
func declaredLayerPatterns(p *workspacemodel.Project) map[string][]string {
	if p == nil || p.Config == nil || len(p.Config.Options) == 0 {
		return nil
	}
	layers := make(map[string][]string, len(p.Config.Options))
	for layer, options := range p.Config.Options {
		raw, ok := options["filePatterns"]
		if !ok {
			continue
		}
		values, ok := raw.([]any)
		if !ok {
			continue
		}
		patterns := make([]string, 0, len(values))
		for _, value := range values {
			if s, ok := value.(string); ok && s != "" {
				patterns = append(patterns, s)
			}
		}
		if len(patterns) > 0 {
			layers[layer] = patterns
		}
	}
	return layers
}

// extensionScopeSeparator joins an extension project id to a task scope. A
// scope entry is `[<extension-project-id>#]<command>~<step>`: unqualified when
// the change reaches the task whoever runs it, qualified when only one
// extension's version of that task is reached.
const extensionScopeSeparator = "#"

// closureScopePrefix marks a scope entry that is not a task but a READ: a file
// a task's `closure` port selects moved, so every dependent running that task
// reads it too. `closure:test~test-env` reaches a dependent's `test~test-env`
// and travels on to the next dependent, which a `^` reference never does — a
// dependency's infra/requirements.json provisions the test environment of
// every project above it. No planned job is named by it; it is carried, never
// matched.
const closureScopePrefix = "closure:"

// taskScope is the plan name of one declared task: `<command>~<step>`, or the
// command alone for a command with no pipeline. It is exactly what
// ScheduledJob.CommandName() and StepID() derive for a planned job, which is
// what lets the plan narrowing match a scope without parsing a job name.
func taskScope(command, step string) string {
	if step == "" {
		return command
	}
	return command + extensionmodel.StepSeparator + step
}

// projectRelative makes a workspace-relative path relative to a project, in the
// exact form filepath.Rel produces — a path OUTSIDE the project root keeps its
// "../" prefix, which is the form a declared pattern such as
// "../../**/putnami.json" is written against. It reports false only when no
// relative form exists.
func projectRelative(p *workspacemodel.Project, path string) (string, bool) {
	base := wsproto.CleanWorkspacePath(p.Path)
	if base == "" || base == "." {
		return path, true
	}
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// isParentRelative reports whether a project-relative path climbs out of the
// project root.
func isParentRelative(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, "../")
}

func link(successors map[string]map[string]bool, before, after string) {
	if before == after {
		return
	}
	if successors[before] == nil {
		successors[before] = make(map[string]bool)
	}
	successors[before][after] = true
}

func mergePatterns(into, add []string) []string {
	if len(add) == 0 {
		return into
	}
	return dedupeSortedStrings(append(append([]string(nil), into...), add...))
}

func sortedSet(set map[string]bool) []string {
	list := make([]string, 0, len(set))
	for key := range set {
		list = append(list, key)
	}
	sort.Strings(list)
	return list
}

func sortedTaskKeys(tasks map[string]*indexedTask) []string {
	list := make([]string, 0, len(tasks))
	for key := range tasks {
		list = append(list, key)
	}
	sort.Strings(list)
	return list
}

func dedupeSortedStrings(values []string) []string {
	sort.Strings(values)
	out := values[:0]
	for i, value := range values {
		if i > 0 && values[i-1] == value {
			continue
		}
		out = append(out, value)
	}
	return out
}

func intersectSorted(a, b []string) []string {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	in := make(map[string]bool, len(b))
	for _, value := range b {
		in[value] = true
	}
	out := make([]string, 0, len(a))
	for _, value := range a {
		if in[value] {
			out = append(out, value)
		}
	}
	return out
}
