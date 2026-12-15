package planner

import (
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
)

// emitUpstreamJobs iteratively creates pipeline step jobs for upstream
// projects referenced by ^ dependencies. This ensures that when building
// a single project, all its transitive upstream dependencies get the
// necessary pipeline steps (e.g., build~generate) planned.
func emitUpstreamJobs(
	allJobs *[]*jobmodel.ScheduledJob,
	ws *workspacemodel.Workspace,
	jobMap map[string][]*extensionmodel.JobDefinition,
	disabledJobs, disabledExts map[string]bool,
	extensions []*extensionmodel.ExtensionDescription,
	commandParams map[string]any,
	cache *planCache,
) error {
	// Track which project:jobName combinations exist
	existing := make(map[string]bool)
	for _, j := range *allJobs {
		existing[j.Key()] = true
	}

	// Iterate until no new jobs are added (handles transitive deps)
	for {
		type need struct {
			cmdName string
			stepID  string
			depName string
		}
		var needs []need
		// A need is asked once per pass: the downstream jobs of one upstream
		// project ask for its step alike, and a repeated need would only
		// expand the steps the first one already added.
		asked := make(map[need]bool)

		// Build the lookup index once per fixpoint iteration. *allJobs only
		// grows at the end of the iteration, so this snapshot is valid for the
		// whole needs-collection pass and replaces the per-query index rebuild.
		index := buildPlannedIndex(*allJobs)

		for _, job := range *allJobs {
			if job.JobDef.DependsOn == nil {
				continue
			}
			cmdName := job.CommandName()
			for _, dep := range job.JobDef.DependsOn {
				if !strings.HasPrefix(dep, "^") {
					continue
				}
				stepID := dep[1:]
				// Emission is gated on the SAME exact identity that resolution
				// uses, over the same upstream projects.
				for _, depName := range ws.Graph.UpstreamOf(job.Project.ID) {
					n := need{cmdName: cmdName, stepID: stepID, depName: depName}
					if asked[n] || len(index.matchingKeys(depName, cmdName, stepID)) > 0 {
						continue
					}
					asked[n] = true
					needs = append(needs, n)
				}
			}
		}

		if len(needs) == 0 {
			break
		}

		added := false
		for _, n := range needs {
			proj := ws.ProjectByID(n.depName)
			if proj == nil {
				continue
			}

			jobDefs := matchJobs(n.cmdName, proj, jobMap, disabledJobs, disabledExts, ws.Root, cache)
			jobDefs = excludeWorkspaceOnceJobs(jobDefs)
			if len(jobDefs) == 0 {
				continue
			}
			if err := extensionmodel.ValidateCommandFlags(n.cmdName, jobDefs); err != nil {
				return err
			}
			namespace := len(jobDefs) > 1

			for _, jobDef := range jobDefs {
				ext := extensionmodel.FindExtensionByName(extensions, jobDef.ExtensionName)
				if ext == nil {
					continue
				}

				// A non-pipeline command job has no step to reference. It used
				// to be emitted here whenever its DISPLAY NAME happened to
				// equal the referenced step id — the emission half of the
				// stringly resolution B2b removes, and the only way a ^ref
				// could bind to a job that provides no such step.
				if len(jobDef.PipelineSteps) == 0 {
					continue
				}

				// Collect the target step and all its intra-pipeline dependencies:
				// when an upstream step like "npm" depends on "types" within the same
				// pipeline, "types" is emitted too, or the step is canceled on an
				// unresolvable dependency.
				stepsToExpand := collectPipelineStepClosure(jobDef, n.cmdName, n.depName, n.stepID, ext, namespace, existing)
				if len(stepsToExpand) == 0 {
					continue
				}

				expanded, err := expandSteps(ws, proj, ext, n.cmdName, jobDef, stepsToExpand, commandParams, namespace, cache)
				if err != nil {
					return fmt.Errorf("expand upstream step %s for %s: %w", n.stepID, n.depName, err)
				}
				if len(expanded) == 0 {
					continue
				}

				for _, e := range expanded {
					s := e.Step
					sj := &jobmodel.ScheduledJob{
						Project:   proj,
						Extension: ext,
						JobDef:    e.JobDef,
						Step:      &s,
					}
					if existing[sj.Key()] {
						continue
					}
					*allJobs = append(*allJobs, sj)
					existing[sj.Key()] = true
					added = true
				}
			}
		}

		if !added {
			break
		}
	}

	return nil
}

// collectPipelineStepClosure returns the target step (stepID) together with the
// transitive closure of its intra-pipeline dependencies, found by BFS over each
// step's DependsOn. Steps already planned for depName (present in existing) are
// skipped, and nil is returned when stepID is not part of jobDef's pipeline.
// Extracted from emitUpstreamJobs to keep that function's nesting shallow.
func collectPipelineStepClosure(
	jobDef *extensionmodel.JobDefinition,
	cmdName, depName, stepID string,
	ext *extensionmodel.ExtensionDescription,
	namespace bool,
	existing map[string]bool,
) []extensionmodel.PipelineStep {
	stepIndex := make(map[string]int, len(jobDef.PipelineSteps))
	for i, step := range jobDef.PipelineSteps {
		stepIndex[step.ID] = i
	}
	if _, ok := stepIndex[stepID]; !ok {
		return nil
	}

	var stepsToExpand []extensionmodel.PipelineStep
	visited := make(map[string]bool)
	queue := []string{stepID}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if visited[id] {
			continue
		}
		visited[id] = true

		idx, ok := stepIndex[id]
		if !ok {
			continue
		}
		step := jobDef.PipelineSteps[idx]
		stepName := extensionmodel.StepJobName(cmdName, id)
		if namespace {
			stepName = extensionmodel.NamespacedStepJobName(cmdName, ext.Name, id)
		}
		if existing[depName+":"+stepName] {
			continue
		}
		stepsToExpand = append(stepsToExpand, step)

		// Enqueue intra-pipeline dependencies.
		for _, dep := range step.DependsOn {
			if !extensionmodel.IsExternalRef(dep) && !visited[dep] {
				queue = append(queue, dep)
			}
		}
	}
	return stepsToExpand
}

// emitCommandDeps plans same-project prerequisite commands declared via
// CommandDependsOn.
// For example, when publish declares dependsOn: ["build", "package"], this
// auto-plans build and package for each project that has publish jobs,
// then wires up the dependency so all publish steps wait for the prerequisite
// command's leaf steps to complete. A dependency on one step ("build~describe")
// plans the whole command too. A dependency on the dependency closure
// ("^client-generate") plans the command in every project the dependent's
// project depends on, directly or transitively. Session-scoped dependencies
// ("!build") are handled separately by emitSessionCommandDeps.
func emitCommandDeps(
	allJobs *[]*jobmodel.ScheduledJob,
	ws *workspacemodel.Workspace,
	jobMap map[string][]*extensionmodel.JobDefinition,
	disabledJobs, disabledExts map[string]bool,
	extensions []*extensionmodel.ExtensionDescription,
	commandParams map[string]any,
	cache *planCache,
) error {
	// Collect (project, depCommand) pairs from existing jobs
	type projCmd struct {
		proj    *workspacemodel.Project
		cmdName string
	}
	needed := make(map[string][]projCmd) // depCommand → projects needing it

	existing := make(map[string]bool)
	for _, j := range *allJobs {
		existing[j.Key()] = true
	}

	queued := make(map[string]bool)
	queue := func(proj *workspacemodel.Project, depCmd string) {
		if proj == nil || queued[depCmd+"\x00"+proj.ID] {
			return
		}
		queued[depCmd+"\x00"+proj.ID] = true
		needed[depCmd] = append(needed[depCmd], projCmd{proj: proj, cmdName: depCmd})
	}
	for _, job := range *allJobs {
		if len(job.JobDef.CommandDependsOn) == 0 {
			continue
		}
		for _, rawDep := range job.JobDef.CommandDependsOn {
			dep := extensionmodel.ParseCommandDependency(rawDep)
			depCmd := dep.Command
			if dep.Session || depCmd == "" {
				continue
			}
			if !dep.Dependencies {
				queue(job.Project, depCmd)
				continue
			}
			for _, id := range dependencyClosureOf(ws, cache.dependencyClosures, job.Project.ID) {
				queue(ws.ProjectByID(id), depCmd)
			}
		}
	}

	if len(needed) == 0 {
		return nil
	}

	// Iterate the prerequisite commands in sorted order (as
	// emitSessionCommandDeps already does): plan node ORDER is part of what
	// makes two Plans over one workspace comparable, and Go randomizes map
	// iteration.
	depCmds := make([]string, 0, len(needed))
	for depCmd := range needed {
		depCmds = append(depCmds, depCmd)
	}
	sort.Strings(depCmds)

	for _, depCmd := range depCmds {
		for _, pc := range needed[depCmd] {
			jobDefs := matchJobs(depCmd, pc.proj, jobMap, disabledJobs, disabledExts, ws.Root, cache)
			jobDefs = excludeWorkspaceOnceJobs(jobDefs)
			if len(jobDefs) == 0 {
				continue
			}
			if err := extensionmodel.ValidateCommandFlags(depCmd, jobDefs); err != nil {
				return err
			}
			namespace := len(jobDefs) > 1

			for _, jobDef := range jobDefs {
				ext := extensionmodel.FindExtensionByName(extensions, jobDef.ExtensionName)
				if ext == nil {
					continue
				}

				planned, err := expandJob(ws, pc.proj, ext, depCmd, jobDef, commandParams, namespace, cache)
				if err != nil {
					return err
				}
				for _, sj := range planned {
					if !existing[sj.Key()] {
						*allJobs = append(*allJobs, sj)
						existing[sj.Key()] = true
					}
				}
			}
		}
	}

	return nil
}

// emitSessionCommandDeps plans prerequisite commands declared as "!command".
// Unlike same-project command dependencies, a session barrier plans the
// prerequisite command across the current project selection. Resolution later
// wires each dependent root step to every leaf of that command in the final
// plan, so side-effecting commands such as publish/deploy can wait for the
// whole session gate instead of only their own project.
func emitSessionCommandDeps(
	allJobs *[]*jobmodel.ScheduledJob,
	ws *workspacemodel.Workspace,
	projects []*workspacemodel.Project,
	jobMap map[string][]*extensionmodel.JobDefinition,
	disabledJobs, disabledExts map[string]bool,
	extensions []*extensionmodel.ExtensionDescription,
	commandParams map[string]any,
	cache *planCache,
) error {
	needed := make(map[string]bool)
	for _, job := range *allJobs {
		for _, rawDep := range job.JobDef.CommandDependsOn {
			dep := extensionmodel.ParseCommandDependency(rawDep)
			if dep.Session && dep.Command != "" {
				needed[dep.Command] = true
			}
		}
	}
	if len(needed) == 0 {
		return nil
	}

	existing := make(map[string]bool, len(*allJobs))
	for _, job := range *allJobs {
		existing[job.Key()] = true
	}

	depCmds := make([]string, 0, len(needed))
	for depCmd := range needed {
		depCmds = append(depCmds, depCmd)
	}
	sort.Strings(depCmds)

	for _, depCmd := range depCmds {
		workspaceJobs := matchWorkspaceOnceJobs(depCmd, jobMap, disabledJobs, disabledExts)
		if err := extensionmodel.ValidateCommandFlags(depCmd, workspaceJobs); err != nil {
			return err
		}
		for _, jobDef := range workspaceJobs {
			ext := extensionmodel.FindExtensionByName(extensions, jobDef.ExtensionName)
			if ext == nil {
				continue
			}
			planned, err := expandJob(ws, WorkspaceOnceProject(ws), ext, depCmd, jobDef, commandParams, len(workspaceJobs) > 1, cache)
			if err != nil {
				return err
			}
			attachSelectedProjects(planned, projects)
			for _, sj := range planned {
				if !existing[sj.Key()] {
					*allJobs = append(*allJobs, sj)
					existing[sj.Key()] = true
				}
			}
		}

		for _, proj := range projects {
			jobDefs := matchJobs(depCmd, proj, jobMap, disabledJobs, disabledExts, ws.Root, cache)
			jobDefs = excludeWorkspaceOnceJobs(jobDefs)
			if len(jobDefs) == 0 {
				continue
			}
			if err := extensionmodel.ValidateCommandFlags(depCmd, jobDefs); err != nil {
				return err
			}

			namespace := len(jobDefs) > 1
			for _, jobDef := range jobDefs {
				ext := extensionmodel.FindExtensionByName(extensions, jobDef.ExtensionName)
				if ext == nil {
					continue
				}

				planned, err := expandJob(ws, proj, ext, depCmd, jobDef, commandParams, namespace, cache)
				if err != nil {
					return err
				}
				for _, sj := range planned {
					if !existing[sj.Key()] {
						*allJobs = append(*allJobs, sj)
						existing[sj.Key()] = true
					}
				}
			}
		}
	}

	return nil
}

// sessionPrerequisiteRelation is one active, dependent-command-owned
// prerequisite after its selector and per-project policy have been resolved.
// Params are invocation-local overrides for the prerequisite command only.
type sessionPrerequisiteRelation struct {
	owner           *jobmodel.ScheduledJob
	definition      extensionmodel.SessionPrerequisiteDefinition
	projects        []*workspacemodel.Project
	paramsByProject map[string]extensionmodel.ParamMap
}

type sessionPrerequisiteResolution struct {
	active                   bool
	relation                 sessionPrerequisiteRelation
	selectionIDs             []string
	projectIf                map[string]bool
	canonicalParamsByProject map[string]extensionmodel.ParamMap
}

// resolveSessionPrerequisiteForOwner evaluates every observable part of one
// command-level relation for one functional root. activeSessionPrerequisites
// compares these values across all roots before it de-duplicates the relation.
func resolveSessionPrerequisiteForOwner(
	ws *workspacemodel.Workspace,
	fallbackProjects []*workspacemodel.Project,
	commandParams extensionmodel.ParamMap,
	owner *jobmodel.ScheduledJob,
	index int,
) (sessionPrerequisiteResolution, error) {
	definition := owner.JobDef.SessionPrerequisites[index]
	ownerCommand := owner.CommandName()
	ownerDef := owner.Extension.Jobs[ownerCommand]
	if ownerDef == nil {
		ownerDef = owner.JobDef
	}
	ownerParams := mergeCommandParams(ws, owner.Project, owner.Extension, ownerCommand, ownerDef, commandParams)
	cachekey.ApplyBoundParams(ownerParams, owner.JobDef.BoundParams)
	if definition.Command == "" || definition.Command == ownerCommand {
		return sessionPrerequisiteResolution{}, fmt.Errorf("%s session prerequisite %d has invalid command %q", owner.Key(), index, definition.Command)
	}
	for _, gate := range definition.DependsOn {
		if gate == "" || gate == definition.Command || gate == ownerCommand {
			return sessionPrerequisiteResolution{}, fmt.Errorf("%s session prerequisite %q has cyclic or empty gate %q", owner.Key(), definition.Command, gate)
		}
	}
	if !extensionmodel.ValidateExpressionSyntax(definition.If) {
		return sessionPrerequisiteResolution{}, fmt.Errorf("%s session prerequisite %q has invalid if expression %q", owner.Key(), definition.Command, definition.If)
	}
	if !extensionmodel.ValidateExpressionSyntax(definition.ProjectIf) {
		return sessionPrerequisiteResolution{}, fmt.Errorf("%s session prerequisite %q has invalid projectIf expression %q", owner.Key(), definition.Command, definition.ProjectIf)
	}
	resolved := sessionPrerequisiteResolution{
		active: extensionmodel.EvaluateExpression(definition.If, &extensionmodel.WhenContext{Params: ownerParams}),
		relation: sessionPrerequisiteRelation{
			owner:           owner,
			definition:      definition,
			paramsByProject: make(map[string]extensionmodel.ParamMap),
		},
		projectIf:                make(map[string]bool),
		canonicalParamsByProject: make(map[string]extensionmodel.ParamMap),
	}
	if !resolved.active {
		return resolved, nil
	}

	// Keep implicit selection local to its owning invocation. Project commands
	// carry their project; workspace-once commands carry their resolved union.
	selected := fallbackProjects
	if len(owner.SelectedProjects) > 0 {
		selected = owner.SelectedProjects
	} else if owner.JobDef.Activation != workspaceOnceActivation && owner.Project != nil {
		selected = []*workspacemodel.Project{owner.Project}
	}
	if definition.ProjectsFromParam != "" {
		raw, present := ownerParams[definition.ProjectsFromParam]
		if present && raw != nil {
			selector, ok := raw.(string)
			if !ok {
				return sessionPrerequisiteResolution{}, fmt.Errorf("%s session prerequisite projects parameter %q must be a string", owner.Key(), definition.ProjectsFromParam)
			}
			if strings.TrimSpace(selector) != "" {
				selected = workspacemodel.ResolveTarget(ws, selector, ws.Root, ws.ScopeIndex)
				if len(selected) == 0 {
					return sessionPrerequisiteResolution{}, fmt.Errorf("%s session prerequisite selector %q matched no projects", owner.Key(), selector)
				}
			}
		}
	}
	for _, project := range selected {
		if project != nil {
			resolved.selectionIDs = append(resolved.selectionIDs, project.ID)
		}
	}
	resolved.selectionIDs = jobmodel.DedupeSorted(resolved.selectionIDs)

	paramNames := make([]string, 0, len(definition.Params))
	for name := range definition.Params {
		paramNames = append(paramNames, name)
	}
	sort.Strings(paramNames)
	for _, project := range selected {
		if project == nil {
			continue
		}
		projectParams := mergeCommandParams(ws, project, owner.Extension, ownerCommand, ownerDef, commandParams)
		cachekey.ApplyBoundParams(projectParams, owner.JobDef.BoundParams)
		eligible := extensionmodel.EvaluateExpression(definition.ProjectIf, &extensionmodel.WhenContext{Params: projectParams})
		resolved.projectIf[project.ID] = eligible
		if !eligible {
			continue
		}
		overrides := make(extensionmodel.ParamMap)
		for _, name := range paramNames {
			binding := definition.Params[name]
			hasValue := binding.Value != nil
			hasProjectParam := binding.FromProjectParam != ""
			if hasValue == hasProjectParam {
				return sessionPrerequisiteResolution{}, fmt.Errorf("%s session prerequisite parameter %q must declare exactly one of value or fromProjectParam", owner.Key(), name)
			}
			if hasValue {
				overrides[name] = binding.Value
				continue
			}
			path := strings.TrimPrefix(binding.FromProjectParam, "params.")
			var value any = projectParams
			present := path != ""
			for _, segment := range strings.Split(path, ".") {
				object, ok := value.(extensionmodel.ParamMap)
				if !ok {
					present = false
					break
				}
				value, present = object[segment]
				if !present {
					break
				}
			}
			if !present {
				return sessionPrerequisiteResolution{}, fmt.Errorf("%s session prerequisite %q parameter %q fromProjectParam %q was not found for project %q",
					owner.Key(), definition.Command, name, binding.FromProjectParam, project.ID)
			}
			overrides[name] = value
		}
		resolved.relation.projects = append(resolved.relation.projects, project)
		if len(overrides) > 0 {
			resolved.relation.paramsByProject[project.ID] = overrides
			resolved.canonicalParamsByProject[project.ID], _ = cachekey.ProjectParamAliases(overrides)
		}
	}
	return resolved, nil
}

// activeSessionPrerequisites resolves command-level conditions, optional
// selection overrides, per-project policy, and param bindings without planning
// any jobs. Re-running it at the fixpoint and again before edge resolution is
// deterministic because all of its inputs are immutable plan facts.
func activeSessionPrerequisites(
	jobs []*jobmodel.ScheduledJob,
	ws *workspacemodel.Workspace,
	fallbackProjects []*workspacemodel.Project,
	commandParams extensionmodel.ParamMap,
) ([]sessionPrerequisiteRelation, error) {
	seen := make(map[string]bool)
	var relations []sessionPrerequisiteRelation
	for _, owner := range jobs {
		if owner == nil || owner.Extension == nil || !isCommandRoot(owner) || len(owner.JobDef.SessionPrerequisites) == 0 {
			continue
		}
		ownerCommand := owner.CommandName()
		for i := range owner.JobDef.SessionPrerequisites {
			key := fmt.Sprintf("%s\x00%s\x00%s\x00%d", owner.Project.ID, owner.Extension.Name, ownerCommand, i)
			if seen[key] {
				continue
			}
			var roots []*jobmodel.ScheduledJob
			for _, candidate := range jobs {
				if candidate == nil || candidate.Project == nil || candidate.Extension == nil || !isCommandRoot(candidate) ||
					candidate.Project.ID != owner.Project.ID || candidate.Extension.Name != owner.Extension.Name ||
					candidate.CommandName() != ownerCommand || len(candidate.JobDef.SessionPrerequisites) <= i {
					continue
				}
				roots = append(roots, candidate)
			}
			sort.Slice(roots, func(left, right int) bool { return roots[left].Key() < roots[right].Key() })
			baseline, err := resolveSessionPrerequisiteForOwner(ws, fallbackProjects, commandParams, roots[0], i)
			if err != nil {
				return nil, err
			}
			for _, root := range roots[1:] {
				candidate, candidateErr := resolveSessionPrerequisiteForOwner(ws, fallbackProjects, commandParams, root, i)
				if candidateErr != nil {
					return nil, candidateErr
				}
				compatible := baseline.active == candidate.active
				if compatible && baseline.active {
					compatible = reflect.DeepEqual(baseline.selectionIDs, candidate.selectionIDs) &&
						reflect.DeepEqual(baseline.projectIf, candidate.projectIf) &&
						reflect.DeepEqual(baseline.canonicalParamsByProject, candidate.canonicalParamsByProject)
				}
				if compatible {
					continue
				}
				leftParams, _ := cachekey.ProjectParamAliases(roots[0].JobDef.BoundParams)
				rightParams, _ := cachekey.ProjectParamAliases(root.JobDef.BoundParams)
				paramSet := make(map[string]struct{}, len(leftParams)+len(rightParams))
				for name := range leftParams {
					paramSet[name] = struct{}{}
				}
				for name := range rightParams {
					paramSet[name] = struct{}{}
				}
				var differing []string
				for name := range paramSet {
					leftValue, leftOK := leftParams[name]
					rightValue, rightOK := rightParams[name]
					if leftOK != rightOK || !reflect.DeepEqual(leftValue, rightValue) {
						differing = append(differing, name)
					}
				}
				sort.Strings(differing)
				detail := "resolved policy"
				if len(differing) > 0 {
					detail = strings.Join(differing, ",")
				}
				return nil, fmt.Errorf("command %q session prerequisite %d resolves incompatibly across command roots %s and %s: %s",
					ownerCommand, i, roots[0].Key(), root.Key(), detail)
			}
			seen[key] = true
			if !baseline.active {
				continue
			}
			baseline.relation.owner = roots[0]
			relations = append(relations, baseline.relation)
		}
	}
	return relations, nil
}

// emitSessionPrerequisites plans each active prerequisite and every declared
// gate across the prerequisite's resolved project selection.
func emitSessionPrerequisites(
	allJobs *[]*jobmodel.ScheduledJob,
	ws *workspacemodel.Workspace,
	projects []*workspacemodel.Project,
	explicitCommands map[string]bool,
	jobMap map[string][]*extensionmodel.JobDefinition,
	disabledJobs, disabledExts map[string]bool,
	extensions []*extensionmodel.ExtensionDescription,
	commandParams extensionmodel.ParamMap,
	cache *planCache,
) (bool, error) {
	relations, err := activeSessionPrerequisites(*allJobs, ws, projects, commandParams)
	if err != nil {
		return false, err
	}
	changed := false
	for _, relation := range relations {
		if len(relation.projects) == 0 {
			continue
		}
		for _, gate := range relation.definition.DependsOn {
			if len(jobMap[gate]) == 0 {
				return false, fmt.Errorf("%s session prerequisite %q has unknown gate %q", relation.owner.Key(), relation.definition.Command, gate)
			}
		}
		if len(relation.definition.Params) > 0 && explicitCommands[relation.definition.Command] {
			return false, fmt.Errorf("%s session prerequisite %q has local parameter bindings but that command was explicitly requested in the same plan", relation.owner.Key(), relation.definition.Command)
		}
		commandChanged, err := emitCommandForSelection(allJobs, ws, relation.definition.Command, relation.projects,
			jobMap, disabledJobs, disabledExts, extensions, commandParams, relation.definition.Params, relation.paramsByProject, cache)
		if err != nil {
			return false, err
		}
		changed = changed || commandChanged
		for _, gate := range relation.definition.DependsOn {
			gateChanged, err := emitCommandForSelection(allJobs, ws, gate, relation.projects,
				jobMap, disabledJobs, disabledExts, extensions, commandParams, nil, nil, cache)
			if err != nil {
				return false, err
			}
			changed = changed || gateChanged
		}
	}
	return changed, nil
}

// emitCommandForSelection plans all contributors to one command. Per-project
// overrides affect both plan-time `if` conditions and the eventual task
// context, but only for jobs introduced by this prerequisite relation.
func emitCommandForSelection(
	allJobs *[]*jobmodel.ScheduledJob,
	ws *workspacemodel.Workspace,
	command string,
	projects []*workspacemodel.Project,
	jobMap map[string][]*extensionmodel.JobDefinition,
	disabledJobs, disabledExts map[string]bool,
	extensions []*extensionmodel.ExtensionDescription,
	commandParams extensionmodel.ParamMap,
	bindings map[string]extensionmodel.SessionPrerequisiteParamBinding,
	paramsByProject map[string]extensionmodel.ParamMap,
	cache *planCache,
) (bool, error) {
	changed := false
	workspaceJobs := matchWorkspaceOnceJobs(command, jobMap, disabledJobs, disabledExts)
	var workspaceOverrides extensionmodel.ParamMap
	if len(workspaceJobs) > 0 && len(bindings) > 0 && len(projects) > 0 {
		if len(projects) > 1 {
			names := make([]string, 0, len(bindings))
			for name := range bindings {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				if bindings[name].FromProjectParam != "" {
					return false, fmt.Errorf("session prerequisite command %q workspace-once parameter %q uses fromProjectParam across multiple projects", command, name)
				}
			}
		}
		workspaceOverrides = paramsByProject[projects[0].ID]
		for _, project := range projects[1:] {
			if !reflect.DeepEqual(workspaceOverrides, paramsByProject[project.ID]) {
				return false, fmt.Errorf("session prerequisite command %q has incompatible workspace-once local parameters across multiple projects", command)
			}
		}
	}
	if err := extensionmodel.ValidateCommandFlags(command, workspaceJobs); err != nil {
		return false, err
	}
	var workspaceCandidates []*jobmodel.ScheduledJob
	workspaceParams, _ := cachekey.ProjectParamAliases(commandParams)
	if len(workspaceOverrides) > 0 {
		cachekey.ApplyProjectedParamLayer(workspaceParams, workspaceOverrides)
	}
	for _, jobDef := range workspaceJobs {
		ext := extensionmodel.FindExtensionByName(extensions, jobDef.ExtensionName)
		if ext == nil {
			continue
		}
		planned, err := expandJob(ws, WorkspaceOnceProject(ws), ext, command, jobDef, workspaceParams, len(workspaceJobs) > 1, cache)
		if err != nil {
			return false, err
		}
		workspaceCandidates = append(workspaceCandidates, planned...)
	}
	if len(workspaceJobs) > 0 {
		workspaceChanged, err := mergeSessionPrerequisiteCandidates(allJobs, command, WorkspaceOnceProject(ws).ID,
			workspaceCandidates, workspaceOverrides, projects)
		if err != nil {
			return false, err
		}
		changed = changed || workspaceChanged
	}

	for _, project := range projects {
		jobDefs := excludeWorkspaceOnceJobs(matchJobs(command, project, jobMap, disabledJobs, disabledExts, ws.Root, cache))
		if len(jobDefs) == 0 {
			continue
		}
		if err := extensionmodel.ValidateCommandFlags(command, jobDefs); err != nil {
			return false, err
		}
		overrides := paramsByProject[project.ID]
		effectiveParams, _ := cachekey.ProjectParamAliases(commandParams)
		if len(overrides) > 0 {
			cachekey.ApplyProjectedParamLayer(effectiveParams, overrides)
		}
		var candidates []*jobmodel.ScheduledJob
		for _, jobDef := range jobDefs {
			ext := extensionmodel.FindExtensionByName(extensions, jobDef.ExtensionName)
			if ext == nil {
				continue
			}
			planned, err := expandJob(ws, project, ext, command, jobDef, effectiveParams, len(jobDefs) > 1, cache)
			if err != nil {
				return false, err
			}
			candidates = append(candidates, planned...)
		}
		projectChanged, err := mergeSessionPrerequisiteCandidates(allJobs, command, project.ID, candidates, overrides, nil)
		if err != nil {
			return false, err
		}
		changed = changed || projectChanged
	}
	return changed, nil
}

// mergeSessionPrerequisiteCandidates enforces one representation for one
// command invocation. Reuse is permitted only when every planned job belongs to
// the invocation and task-local parameters agree; the invocation's other jobs
// are then added, and workspace selections are unioned rather than discarded by
// first-wins key de-duplication.
func mergeSessionPrerequisiteCandidates(
	allJobs *[]*jobmodel.ScheduledJob,
	command, projectID string,
	candidates []*jobmodel.ScheduledJob,
	overrides extensionmodel.ParamMap,
	selectedProjects []*workspacemodel.Project,
) (bool, error) {
	paramNames := make([]string, 0, len(overrides))
	for name := range overrides {
		paramNames = append(paramNames, name)
	}
	sort.Strings(paramNames)
	for _, candidate := range candidates {
		if len(overrides) == 0 {
			continue
		}
		definition := cloneJobDefinition(candidate.JobDef)
		definition.BoundParams = make(extensionmodel.ParamMap, len(candidate.JobDef.BoundParams)+len(overrides))
		for name, value := range candidate.JobDef.BoundParams {
			definition.BoundParams[name] = value
		}
		literalParams, literalSources := cachekey.ProjectParamAliases(definition.BoundParams)
		overrideParams, overrideSources := cachekey.ProjectParamAliases(overrides)
		canonicalNames := make([]string, 0, len(overrideParams))
		for name := range overrideParams {
			canonicalNames = append(canonicalNames, name)
		}
		sort.Strings(canonicalNames)
		for _, canonicalName := range canonicalNames {
			value := overrideParams[canonicalName]
			if literal, exists := literalParams[canonicalName]; exists && !reflect.DeepEqual(literal, value) {
				return false, fmt.Errorf("session prerequisite command %q local parameter %q conflicts with literal run[].with %q on %s", command, overrideSources[canonicalName], literalSources[canonicalName], candidate.Key())
			}
		}
		for _, name := range paramNames {
			value := overrides[name]
			definition.BoundParams[name] = value
		}
		candidate.JobDef = definition
	}

	existing := make(map[string]*jobmodel.ScheduledJob)
	for _, job := range *allJobs {
		if job != nil && job.Project != nil && job.Project.ID == projectID && job.CommandName() == command {
			existing[job.Key()] = job
		}
	}
	candidateByKey := make(map[string]*jobmodel.ScheduledJob, len(candidates))
	for _, candidate := range candidates {
		candidateByKey[candidate.Key()] = candidate
	}
	if len(existing) > 0 {
		return mergeExistingSessionPrerequisiteCandidates(allJobs, existing, candidateByKey, command, projectID, paramNames, selectedProjects)
	}

	if len(selectedProjects) > 0 {
		attachSelectedProjects(candidates, selectedProjects)
	}
	*allJobs = append(*allJobs, candidates...)
	return len(candidates) > 0, nil
}

// mergeExistingSessionPrerequisiteCandidates adds the candidates the plan does
// not hold yet: a dependency-narrowed plan may hold a subset of the command's
// contributors. A planned job outside the candidates, or one with other local
// parameters, is a different invocation.
func mergeExistingSessionPrerequisiteCandidates(
	allJobs *[]*jobmodel.ScheduledJob,
	existing, candidates map[string]*jobmodel.ScheduledJob,
	command, projectID string,
	paramNames []string,
	selectedProjects []*workspacemodel.Project,
) (bool, error) {
	detail := ""
	if len(paramNames) > 0 {
		detail = fmt.Sprintf(" local parameters %s", strings.Join(paramNames, ","))
	}
	incompatible := fmt.Errorf("session prerequisite command %q is already planned with an incompatible%s invocation for %q", command, detail, projectID)
	for key, planned := range existing {
		candidate := candidates[key]
		if candidate == nil {
			return false, incompatible
		}
		plannedParams, _ := cachekey.ProjectParamAliases(planned.JobDef.BoundParams)
		candidateParams, _ := cachekey.ProjectParamAliases(candidate.JobDef.BoundParams)
		if !reflect.DeepEqual(plannedParams, candidateParams) {
			return false, incompatible
		}
	}
	keys := make([]string, 0, len(candidates))
	for key := range candidates {
		if existing[key] == nil {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	missing := make([]*jobmodel.ScheduledJob, 0, len(keys))
	for _, key := range keys {
		missing = append(missing, candidates[key])
	}
	if len(selectedProjects) > 0 {
		attachSelectedProjects(missing, selectedProjects)
	}
	*allJobs = append(*allJobs, missing...)
	if len(selectedProjects) == 0 {
		return len(missing) > 0, nil
	}
	changed := len(missing) > 0
	for _, job := range existing {
		byID := make(map[string]*workspacemodel.Project)
		for _, project := range append(job.SelectedProjects, selectedProjects...) {
			if project != nil {
				byID[project.ID] = project
			}
		}
		ids := make([]string, 0, len(byID))
		for id := range byID {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		next := make([]*workspacemodel.Project, 0, len(ids))
		for _, id := range ids {
			next = append(next, byID[id])
		}
		if !reflect.DeepEqual(job.SelectedProjects, next) {
			job.SelectedProjects = next
			changed = true
		}
	}
	return changed, nil
}

// ownerGateLeafFrontier computes each owner's functional gate frontier: the
// deduplicated union of every gate leaf its relations declared over their own
// selections (plus the workspace-once project). Each relation's own leaves are
// recomputed identically in the wiring loop; the frontier only widens what a
// root will wait FOR, never which gates a relation declares — policy, no-op
// bookkeeping, and the provenance checks stay per relation.
func ownerGateLeafFrontier(
	relations []sessionPrerequisiteRelation,
	leaves map[string][]string,
	workspaceID string,
) map[string][]string {
	frontier := make(map[string][]string)
	for _, relation := range relations {
		if len(relation.projects) == 0 {
			continue
		}
		included := make(map[string]bool, len(relation.projects)+1)
		included[workspaceID] = true
		for _, project := range relation.projects {
			included[project.ID] = true
		}
		ownerKey := relation.owner.Key()
		for _, gate := range relation.definition.DependsOn {
			for projectID := range included {
				frontier[ownerKey] = append(frontier[ownerKey], leaves[projectID+":"+gate]...)
			}
		}
	}
	for ownerKey := range frontier {
		frontier[ownerKey] = jobmodel.DedupeSorted(frontier[ownerKey])
	}
	return frontier
}

// resolveSessionPrerequisites turns the policy into functional DAG edges:
// every prerequisite root waits for every declared gate leaf, and every owner
// root waits for every prerequisite leaf. Functional dependencies make failure
// propagation the scheduler's ordinary behavior rather than a second policy.
//
// One owner has ONE functional gate frontier. Sibling relations of the same
// owner may declare gates over disjoint selections (deploy gates its apps'
// publish while a packageAsDependency relation gates a dependency-packaged
// base project); a prerequisite root then waits for the UNION of every gate
// leaf its owner's relations declared, not only its own relation's. Without
// the union, one relation's gate leaves are invisible to a sibling's jobs, and
// a capability contract that quantifies over the FINAL DAG ("every protected
// job after every leaf of each required command") is unsatisfiable the moment
// two relations contribute leaves for the same command over different
// projects: the sibling's protected jobs sit beside — not after — the new
// leaves, and authorization fails closed.
func resolveSessionPrerequisites(
	jobs []*jobmodel.ScheduledJob,
	ws *workspacemodel.Workspace,
	projects []*workspacemodel.Project,
	commandParams extensionmodel.ParamMap,
) error {
	relations, err := activeSessionPrerequisites(jobs, ws, projects, commandParams)
	if err != nil {
		return err
	}
	leaves := computeCommandLeaves(jobs)
	workspaceID := WorkspaceOnceProject(ws).ID
	gatePolicyByJob := make(map[string][]string)
	noopGatesByJob := make(map[string]map[string]bool)
	gatePolicyProjectsByJob := make(map[string]map[string]bool)

	ownerGateLeaves := ownerGateLeafFrontier(relations, leaves, workspaceID)
	plannedByKey := JobsByPlanKey(jobs)

	for _, relation := range relations {
		if len(relation.projects) == 0 {
			continue
		}
		included := make(map[string]bool, len(relation.projects)+1)
		included[workspaceID] = true
		for _, project := range relation.projects {
			included[project.ID] = true
		}

		var gateLeaves, noopGates []string
		for _, gate := range relation.definition.DependsOn {
			var commandGateLeaves []string
			for projectID := range included {
				commandGateLeaves = append(commandGateLeaves, leaves[projectID+":"+gate]...)
			}
			commandGateLeaves = jobmodel.DedupeSorted(commandGateLeaves)
			if len(commandGateLeaves) == 0 {
				noopGates = append(noopGates, gate)
				continue
			}
			gateLeaves = append(gateLeaves, commandGateLeaves...)
		}
		gateLeaves = jobmodel.DedupeSorted(gateLeaves)
		noopGates = jobmodel.DedupeSorted(noopGates)
		gatePolicy := jobmodel.DedupeSorted(append([]string(nil), relation.definition.DependsOn...))
		relationNoopGates := make(map[string]bool, len(noopGates))
		for _, gate := range noopGates {
			relationNoopGates[gate] = true
		}
		for _, job := range jobs {
			if job.CommandName() != relation.definition.Command || !included[job.Project.ID] {
				continue
			}
			key := job.Key()
			if existingPolicy, seen := gatePolicyByJob[key]; seen {
				if !reflect.DeepEqual(existingPolicy, gatePolicy) {
					return fmt.Errorf(
						"session prerequisite workspace-once command %q reuses %s with incompatible gate policy %v versus %v",
						relation.definition.Command, key, existingPolicy, gatePolicy,
					)
				}
				for gate := range noopGatesByJob[key] {
					if !relationNoopGates[gate] {
						delete(noopGatesByJob[key], gate)
					}
				}
			} else {
				gatePolicyByJob[key] = gatePolicy
				noopGatesByJob[key] = relationNoopGates
			}
			if gatePolicyProjectsByJob[key] == nil {
				gatePolicyProjectsByJob[key] = make(map[string]bool)
			}
			for _, project := range relation.projects {
				if project != nil {
					gatePolicyProjectsByJob[key][project.ID] = true
				}
			}
			if isCommandRoot(job) {
				frontier := ownerGateLeaves[relation.owner.Key()]
				if len(frontier) == 0 {
					frontier = gateLeaves
				}
				// A root never waits for its own command's leaves: a sibling
				// relation may legally gate on THIS relation's command, and a
				// root waiting for a same-command leaf would self-reference or
				// cycle inside the frontier it is part of.
				filtered := make([]string, 0, len(frontier))
				for _, leaf := range frontier {
					if leaf == key {
						continue
					}
					if leafJob := plannedByKey[leaf]; leafJob != nil &&
						leafJob.CommandName() == relation.definition.Command {
						continue
					}
					filtered = append(filtered, leaf)
				}
				job.DependsOn = jobmodel.DedupeSorted(append(job.DependsOn, filtered...))
			}
		}

		var prerequisiteLeaves []string
		for projectID := range included {
			prerequisiteLeaves = append(prerequisiteLeaves, leaves[projectID+":"+relation.definition.Command]...)
		}
		prerequisiteLeaves = jobmodel.DedupeSorted(prerequisiteLeaves)
		if len(prerequisiteLeaves) == 0 {
			return fmt.Errorf("%s session prerequisite %q planned no jobs", relation.owner.Key(), relation.definition.Command)
		}
		for _, job := range jobs {
			if job.Project.ID == relation.owner.Project.ID && job.Extension != nil &&
				job.Extension.Name == relation.owner.Extension.Name && job.CommandName() == relation.owner.CommandName() && isCommandRoot(job) {
				job.DependsOn = jobmodel.DedupeSorted(append(job.DependsOn, prerequisiteLeaves...))
			}
		}
	}
	return finalizeSessionPrerequisiteNoopGates(jobs, gatePolicyByJob, noopGatesByJob, gatePolicyProjectsByJob)
}

func finalizeSessionPrerequisiteNoopGates(
	jobs []*jobmodel.ScheduledJob,
	gatePolicyByJob map[string][]string,
	noopGatesByJob, gatePolicyProjectsByJob map[string]map[string]bool,
) error {
	for _, job := range jobs {
		key := job.Key()
		noopSet, seen := noopGatesByJob[key]
		if !seen {
			continue
		}
		if len(gatePolicyByJob[key]) > 0 && len(job.SelectedProjects) > 0 {
			var uncovered []string
			for _, project := range job.SelectedProjects {
				if project != nil && !gatePolicyProjectsByJob[key][project.ID] {
					uncovered = append(uncovered, project.ID)
				}
			}
			uncovered = jobmodel.DedupeSorted(uncovered)
			if len(uncovered) > 0 {
				return fmt.Errorf(
					"session prerequisite workspace-once command %q reuses %s with selected projects %s outside its gate policy provenance",
					job.CommandName(), key, strings.Join(uncovered, ","),
				)
			}
		}
		job.SessionPrerequisiteNoopGates = job.SessionPrerequisiteNoopGates[:0]
		for gate := range noopSet {
			job.SessionPrerequisiteNoopGates = append(job.SessionPrerequisiteNoopGates, gate)
		}
		sort.Strings(job.SessionPrerequisiteNoopGates)
	}
	return nil
}

func isCommandRoot(job *jobmodel.ScheduledJob) bool {
	if jobmodel.IsFinalizerJob(job) {
		return false
	}
	for _, dependency := range job.JobDef.DependsOn {
		if !extensionmodel.IsExternalRef(dependency) {
			return false
		}
	}
	return true
}

// resolveExternalDeps resolves ^, /, * dependency references and command-level
// deps.
//
// Every external reference resolves by EXACT identity — the (command, step) a
// job IS, never a derived display string, plan name or synthesized key. A
// reference that matches nothing exactly is legal and contributes no edge:
// `^generate` simply has no upstream provider in a project
// whose dependencies do not run that step.
func resolveExternalDeps(jobs []*jobmodel.ScheduledJob, ws *workspacemodel.Workspace) {
	// Build the lookup index once: by key, by project, and by identity name
	// (the last drives the "*" wildcard branch below without rescanning jobs).
	idx := buildPlannedIndex(jobs)

	// Pre-compute leaf steps per (project, command) for command-level deps.
	// A leaf step is one that no other step in the same command depends on.
	commandLeaves := computeCommandLeaves(jobs)

	// Resolve command-level dependencies: each root step of a command
	// (step with no intra-pipeline deps) gets dependencies on the leaf
	// steps of each prerequisite command in the same project.
	resolveCommandDeps(jobs, commandLeaves, ws)
	resolveSessionCommandDeps(jobs, commandLeaves)

	for _, job := range jobs {
		if job.JobDef.DependsOn == nil {
			continue
		}

		cmdName := job.CommandName()

		resolved := append([]string(nil), job.DependsOn...)
		for _, dep := range job.JobDef.DependsOn {
			if !extensionmodel.IsExternalRef(dep) {
				// Intra-pipeline: qualify with project ID
				resolved = append(resolved, job.Project.ID+":"+dep)
				continue
			}

			switch {
			case strings.HasPrefix(dep, "^"):
				// ^ = upstream dependencies: the direct dependencies outside
				// the project's own component, so the members of a cycle
				// never wait for each other and the component waits for
				// what any member depends on.
				stepID := dep[1:]
				for _, depName := range ws.Graph.UpstreamOf(job.Project.ID) {
					resolved = append(resolved, idx.matchingKeys(depName, cmdName, stepID)...)
				}

			case strings.HasPrefix(dep, "/"):
				// / = workspace-level job
				stepID := dep[1:]
				resolved = append(resolved, idx.matchingKeys(ws.Name, cmdName, stepID)...)

			case strings.HasPrefix(dep, "*"):
				// * = all projects providing this step or command. byStepName
				// indexes every job under the command it belongs to and the
				// step it is, so a single lookup replaces a full scan;
				// self-references and duplicates are pruned by dedupeSorted on
				// resolved below.
				stepID := dep[1:]
				for _, j := range idx.byStepName[stepID] {
					if j.Key() == job.Key() {
						continue
					}
					resolved = append(resolved, j.Key())
				}
			}
		}

		job.DependsOn = jobmodel.DedupeSorted(resolved)
	}
}

// orderDependentReaders orders every job of a project that depends on a
// writer's project, directly or transitively, after that writer, as ORDERING
// edges alone. A writer is a job whose task declares a project-rooted output
// with readByDependents: a generated client its project builds and its
// dependents compile. A resource cannot state this, because a resource
// conflicts only within one project. The rule follows declared dependency
// edges; the implicit edge from a scope include to its scope reads nothing, so
// it does not count.
//
// SerializeAfter is the ordering-only family: it sequences execution, never
// contributes to a key, and a failed predecessor does not cancel the
// successor. DependsOn would be wrong here, because
// cachekey.ComputeJobCacheHashWith folds every DependsOn key into the
// dependent's key, and the dependent already states what it reads.
//
// The contract edge between a generated client and its provider orders no job: the client reads the provider's committed contract, which no
// job rewrites, and its identity already folds that contract's digest.
//
// An unplanned writer contributes no edge, and nothing is emitted into the
// plan for it, so an ordering relation never widens a selection. A finalizer
// is on neither end of an edge: the invocation runtime dispatches it, not the
// DAG.
//
// An edge is added only when the writer does not already run after the
// waiting job, so a plan stays a DAG. The check is over every edge the plan
// holds, functional and write-serialization, so the pass runs after
// serializeWriteResources, and nothing later adds an edge.
//
// The writer's ancestors, the jobs that already run before it, are read once
// per writer. An edge that makes a job outside them wait for the writer leaves
// them unchanged, so one read decides every edge to that writer.
func orderDependentReaders(jobs []*jobmodel.ScheduledJob, ws *workspacemodel.Workspace) {
	graph := ws.Graph
	if graph == nil {
		return
	}
	idx := buildPlannedIndex(jobs)
	predecessors := make(map[string][]string, len(jobs))
	inPlan := make(map[string]bool, len(jobs))
	for _, job := range jobs {
		inPlan[job.Key()] = true
	}
	for _, job := range jobs {
		var edges []string
		for _, key := range append(append([]string(nil), job.DependsOn...), job.SerializeAfter...) {
			if inPlan[key] {
				edges = append(edges, key)
			}
		}
		predecessors[job.Key()] = edges
	}
	// declaresReadByDependents reports whether a planned job's task declares a
	// project-rooted output that the projects depending on its project read.
	declaresReadByDependents := func(job *jobmodel.ScheduledJob) bool {
		if job.JobDef == nil || job.Project == nil || jobmodel.IsFinalizerJob(job) {
			return false
		}
		declaration := jobmodel.TaskDeclarationOf(job)
		if declaration == nil {
			return false
		}
		for _, output := range declaration.Outputs {
			if output.ReadByDependents && output.EffectiveRoot() == extensionmodel.OutputRootProject {
				return true
			}
		}
		return false
	}
	// dependentsOf returns, sorted, every project that depends on projectID
	// through declared dependency edges, directly or transitively, outside
	// projectID's own component: the members of a cycle are ordered by the
	// build tool that runs them, not by each other.
	dependentsOf := func(projectID string) []string {
		seen := map[string]bool{projectID: true}
		for _, member := range graph.ComponentOf(projectID) {
			seen[member] = true
		}
		queue := append([]string(nil), graph.ImpactDependentsOf(projectID)...)
		var dependents []string
		for len(queue) > 0 {
			current := queue[0]
			queue = queue[1:]
			if seen[current] {
				continue
			}
			seen[current] = true
			dependents = append(dependents, current)
			queue = append(queue, graph.ImpactDependentsOf(current)...)
		}
		sort.Strings(dependents)
		return dependents
	}
	// ancestorsOf returns the plan keys that run before key over the edges in
	// predecessors.
	ancestorsOf := func(key string) map[string]bool {
		ancestors := make(map[string]bool)
		stack := append([]string(nil), predecessors[key]...)
		for len(stack) > 0 {
			current := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if ancestors[current] {
				continue
			}
			ancestors[current] = true
			stack = append(stack, predecessors[current]...)
		}
		return ancestors
	}

	readersOf := make(map[string][]string)
	added := make(map[*jobmodel.ScheduledJob][]string)
	for _, writer := range jobs {
		if !declaresReadByDependents(writer) {
			continue
		}
		projectID := writer.Project.ID
		readers, ok := readersOf[projectID]
		if !ok {
			readers = dependentsOf(projectID)
			readersOf[projectID] = readers
		}
		if len(readers) == 0 {
			continue
		}
		key := writer.Key()
		ancestors := ancestorsOf(key)
		for _, readerProject := range readers {
			for _, reader := range idx.byProject[readerProject] {
				readerKey := reader.Key()
				if reader.JobDef == nil || jobmodel.IsFinalizerJob(reader) || readerKey == key || ancestors[readerKey] ||
					slices.Contains(reader.DependsOn, key) || slices.Contains(reader.SerializeAfter, key) {
					continue
				}
				added[reader] = append(added[reader], key)
				predecessors[readerKey] = append(predecessors[readerKey], key)
			}
		}
	}
	for reader, keys := range added {
		reader.SerializeAfter = jobmodel.DedupeSorted(append(append([]string(nil), reader.SerializeAfter...), keys...))
	}
}

// computeCommandLeaves finds the leaf steps (steps not depended on by
// any other step in the same command+project) for each (project, command).
// Returns a map of "projectID:commandName" → list of leaf job keys.
func computeCommandLeaves(jobs []*jobmodel.ScheduledJob) map[string][]string {
	// Group jobs by project+command
	type cmdKey struct {
		projectID string
		cmdName   string
	}
	groups := make(map[cmdKey][]*jobmodel.ScheduledJob)
	for _, j := range jobs {
		if jobmodel.IsFinalizerJob(j) {
			continue
		}
		cmd := j.CommandName()
		k := cmdKey{projectID: j.Project.ID, cmdName: cmd}
		groups[k] = append(groups[k], j)
	}

	result := make(map[string][]string)
	for k, groupJobs := range groups {
		// Collect all step IDs that are depended on by other steps
		dependedOn := make(map[string]bool)
		for _, j := range groupJobs {
			for _, dep := range j.JobDef.DependsOn {
				if !extensionmodel.IsExternalRef(dep) {
					dependedOn[dep] = true
				}
			}
		}

		// Leaves are steps not in the dependedOn set
		mapKey := k.projectID + ":" + k.cmdName
		for _, j := range groupJobs {
			if !dependedOn[j.PlanName()] {
				result[mapKey] = append(result[mapKey], j.Key())
			}
		}
	}

	return result
}

// dependencyClosureOf returns every project the project depends on, directly
// or transitively, outside the project's own component, sorted: the projects a
// `^command` dependency plans its command in. A member of a cycle reaches its
// whole component, and waiting for it would close a cycle of jobs.
//
// memo keeps each project's closure for the plan, whose graph does not move
// while it is planned: a `^command` asks for it once per job and per round of
// the emitters. The closure is shared: callers only read it.
func dependencyClosureOf(ws *workspacemodel.Workspace, memo map[string][]string, projectID string) []string {
	if ws == nil || ws.Graph == nil {
		return nil
	}
	if closure, ok := memo[projectID]; ok {
		return closure
	}
	closure := ws.Graph.TransitiveDependenciesOf(ws.Graph.UpstreamOf(projectID))
	if memo != nil {
		memo[projectID] = closure
	}
	return closure
}

// resolveCommandDeps wires command-level dependsOn into job-level deps.
// For each job whose command has CommandDependsOn, its root steps (steps
// with no intra-pipeline deps) get dependencies on the leaf steps of
// each prerequisite command in the same project, or, for a dependency on the
// dependency closure ("^client-generate"), in every project dependencyClosureOf
// returns.
//
// A dependency on one step ("build~describe") depends instead on the planned
// jobs of the project that are that step of that command, whichever extension
// runs them, and reads their files; a step the plan does not hold adds no
// dependency. The root step is still ordered after every leaf of the command it
// does not depend on, by an order-only edge (SerializeAfter), so it runs where
// a dependency on the whole command runs it. That edge keeps a leaf's files
// only when the dependent's key reads a file the leaf writes.
func resolveCommandDeps(jobs []*jobmodel.ScheduledJob, leaves map[string][]string, ws *workspacemodel.Workspace) {
	closures := map[string][]string{}
	var stepJobs func(projectID, command, step string) []string
	for _, job := range jobs {
		if len(job.JobDef.CommandDependsOn) == 0 {
			continue
		}

		// Only apply to root steps (no intra-pipeline deps)
		hasIntraDeps := false
		for _, dep := range job.JobDef.DependsOn {
			if !extensionmodel.IsExternalRef(dep) {
				hasIntraDeps = true
				break
			}
		}
		if hasIntraDeps {
			continue
		}

		var orderedLeaves []string
		for _, rawDep := range job.JobDef.CommandDependsOn {
			dep := extensionmodel.ParseCommandDependency(rawDep)
			if dep.Session || dep.Command == "" {
				continue
			}
			if dep.Dependencies {
				for _, id := range dependencyClosureOf(ws, closures, job.Project.ID) {
					job.DependsOn = append(job.DependsOn, leaves[id+":"+dep.Command]...)
				}
				continue
			}
			commandLeaves := leaves[job.Project.ID+":"+dep.Command]
			if dep.Step == "" {
				job.DependsOn = append(job.DependsOn, commandLeaves...)
				continue
			}
			if stepJobs == nil {
				stepJobs = commandStepJobs(jobs)
			}
			job.DependsOn = append(job.DependsOn, stepJobs(job.Project.ID, dep.Command, dep.Step)...)
			orderedLeaves = append(orderedLeaves, commandLeaves...)
		}
		job.DependsOn = jobmodel.DedupeSorted(job.DependsOn)
		var orderOnly []string
		for _, leaf := range orderedLeaves {
			if leaf != job.Key() && !slices.Contains(job.DependsOn, leaf) {
				orderOnly = append(orderOnly, leaf)
			}
		}
		if len(orderOnly) > 0 {
			job.SerializeAfter = jobmodel.DedupeSorted(append(job.SerializeAfter, orderOnly...))
		}
	}
}

// commandStepJobs indexes the key of every planned job by its project, its
// command and its step id, and returns the lookup of one step of a command in
// a project. The step id is the one the manifest declares, so a step that
// several extensions contribute to one command, each under its own namespaced
// plan name, is indexed under one entry. A finalizer is left out, as
// computeCommandLeaves leaves it out: no dependent waits for a cleanup.
func commandStepJobs(jobs []*jobmodel.ScheduledJob) func(projectID, command, step string) []string {
	entry := func(projectID, command, step string) string {
		return projectID + ":" + extensionmodel.StepJobName(command, step)
	}
	index := make(map[string][]string)
	for _, job := range jobs {
		if job.Project == nil || job.JobDef == nil || job.StepID() == "" || jobmodel.IsFinalizerJob(job) {
			continue
		}
		key := entry(job.Project.ID, job.CommandName(), job.StepID())
		index[key] = append(index[key], job.Key())
	}
	return func(projectID, command, step string) []string {
		return index[entry(projectID, command, step)]
	}
}

// resolveSessionCommandDeps wires "!command" dependencies into job-level deps.
// For each root step of the dependent command, it waits for all leaf jobs of
// the prerequisite command that are present anywhere in the plan.
func resolveSessionCommandDeps(jobs []*jobmodel.ScheduledJob, leaves map[string][]string) {
	sessionLeaves := make(map[string][]string)
	for projectCommand, keys := range leaves {
		_, cmdName, ok := strings.Cut(projectCommand, ":")
		if !ok || cmdName == "" {
			continue
		}
		sessionLeaves[cmdName] = append(sessionLeaves[cmdName], keys...)
	}
	for cmdName, keys := range sessionLeaves {
		sessionLeaves[cmdName] = jobmodel.DedupeSorted(keys)
	}

	for _, job := range jobs {
		if len(job.JobDef.CommandDependsOn) == 0 {
			continue
		}

		hasIntraDeps := false
		for _, dep := range job.JobDef.DependsOn {
			if !extensionmodel.IsExternalRef(dep) {
				hasIntraDeps = true
				break
			}
		}
		if hasIntraDeps {
			continue
		}

		for _, rawDep := range job.JobDef.CommandDependsOn {
			dep := extensionmodel.ParseCommandDependency(rawDep)
			if !dep.Session || dep.Command == "" {
				continue
			}
			for _, depKey := range sessionLeaves[dep.Command] {
				if depKey != job.Key() {
					job.DependsOn = append(job.DependsOn, depKey)
				}
			}
		}
		job.DependsOn = jobmodel.DedupeSorted(job.DependsOn)
	}
}

// plannedIndex provides O(1) lookups over a set of scheduled jobs by full key,
// by project ID, and by the identity names a reference may name. It is built
// once and reused across dependency-resolution queries so the planner stops
// rescanning the whole job list (and re-deriving job-name strings) on every
// query.
type plannedIndex struct {
	byKey     map[string]*jobmodel.ScheduledJob
	byProject map[string][]*jobmodel.ScheduledJob
	// byStepName indexes each job under its IDENTITY names only: the command
	// it belongs to and the step it is. These are the two things a reference is
	// allowed to name.
	byStepName map[string][]*jobmodel.ScheduledJob
}

func buildPlannedIndex(jobs []*jobmodel.ScheduledJob) *plannedIndex {
	idx := &plannedIndex{
		byKey:      make(map[string]*jobmodel.ScheduledJob, len(jobs)),
		byProject:  make(map[string][]*jobmodel.ScheduledJob),
		byStepName: make(map[string][]*jobmodel.ScheduledJob),
	}
	for _, job := range jobs {
		idx.byKey[job.Key()] = job
		pid := job.Project.ID
		idx.byProject[pid] = append(idx.byProject[pid], job)
		indexJobNames(idx.byStepName, job, job.CommandName(), job.StepID())
	}
	return idx
}

// indexJobNames adds job to index under each distinct non-empty name. An empty
// name is skipped: a non-pipeline job has no step id, and a reference never
// binds a job by an empty name.
func indexJobNames(index map[string][]*jobmodel.ScheduledJob, job *jobmodel.ScheduledJob, names ...string) {
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		index[name] = append(index[name], job)
	}
}

// matchingKeys returns the keys of jobs in the given project that provide the
// named step or command, by EXACT identity: the job's command is cmdName and
// the job IS step stepID. No display name, plan name or synthesized key form
// participates — those are how a reference silently binds to the wrong job.
func (idx *plannedIndex) matchingKeys(projectID, cmdName, stepID string) []string {
	var keys []string
	for _, job := range idx.byProject[projectID] {
		if job.CommandName() == cmdName && job.StepID() == stepID {
			keys = append(keys, job.Key())
		}
	}
	return jobmodel.DedupeSorted(keys)
}

// validateCyclicComponents refuses a plan that runs, in a project of a
// dependency cycle, a task no build tool orders.
//
// The workspace loads a cycle whose projects name only delegating extensions
// (Workspace.CycleError), and the planner orders a cycle's projects as one
// component: no member waits for another. That is sound only when a build tool
// runs every task of every member and orders their targets itself. A task can
// still reach such a project from an extension the project does not name,
// through activation files; the plan holds it, so the plan is where it is
// refused.
func validateCyclicComponents(jobs []*jobmodel.ScheduledJob, ws *workspacemodel.Workspace) error {
	if ws == nil || ws.Graph == nil {
		return nil
	}
	cyclic := ws.Graph.CyclicComponents()
	if len(cyclic) == 0 {
		return nil
	}
	componentOf := make(map[string]int)
	for i, members := range cyclic {
		for _, id := range members {
			componentOf[id] = i
		}
	}
	for _, job := range jobs {
		if job.Project == nil || job.JobDef == nil {
			continue
		}
		i, inCycle := componentOf[job.Project.ID]
		if !inCycle || delegatesTasks(job) {
			continue
		}
		return fmt.Errorf("dependency cycle among %s: %s runs %s of %s, a task Putnami orders; "+
			"only tasks of an extension that declares workspace.buildGraphEdges may run in a cycle, "+
			"since its build tool orders the targets",
			strings.Join(cyclic[i], ", "), job.Project.ID, job.PlanName(), job.JobDef.ExtensionName)
	}
	return nil
}

// delegatesTasks reports whether a job's extension hands its tasks to a build
// tool that states and orders the edges between its own targets.
func delegatesTasks(job *jobmodel.ScheduledJob) bool {
	return job.Extension != nil && job.Extension.Workspace != nil && job.Extension.Workspace.BuildGraphEdges
}
