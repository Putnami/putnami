// Package planner turns a selection of projects and commands into the typed plan
// of a run, from the workspace and extension models, the job model and the task
// cache key package. It never imports the scheduler or the runner: the scheduler
// reads the plan, and the engine is the only package that calls Plan.
package planner

import (
	"fmt"
	"sort"

	jobmodel "go.putnami.dev/cli/model/jobs"
	protocoljob "go.putnami.dev/protocol/job"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// Plan computes the full execution plan for the given commands and projects.
// It resolves extensions, expands pipelines, and builds the dependency graph.
//
// changedFiles is the run's measured diff, workspace-relative, and nil when
// the run measured none (`--all`, `--projects`). A step that gates on the
// changed files (activation.changedFiles) or binds them (a context binding)
// reads the ones each project owns, so the same diff plans and keys the same
// steps wherever it is planned.
func Plan(
	ws *workspace.Workspace,
	commands []string,
	projects []*workspace.Project,
	extensions []*extension.ExtensionDescription,
	commandParams map[string]any,
	disabledJobs []string,
	disabledExtensions []string,
	changedFiles []string,
) ([]*jobmodel.ScheduledJob, error) {
	planned, _, err := plan(nil, false, ws, commands, projects, extensions, commandParams, disabledJobs, disabledExtensions, changedFiles)
	return planned, err
}

// PlanWithUnits is Plan, which takes each unit whose key holds from held and
// computes the others, and returns with the plan the units it used, which a
// later plan of the same request may be given. held may be nil. The plan is
// the one Plan computes: assembly runs whole over the units, held or computed.
//
// The caller vouches for the activation answers of the held units: no path
// they read changed since held was computed (Units).
func PlanWithUnits(
	held *Units,
	ws *workspace.Workspace,
	commands []string,
	projects []*workspace.Project,
	extensions []*extension.ExtensionDescription,
	commandParams extension.ParamMap,
	disabledJobs []string,
	disabledExtensions []string,
	changedFiles []string,
) ([]*jobmodel.ScheduledJob, *Units, error) {
	return plan(held, true, ws, commands, projects, extensions, commandParams, disabledJobs, disabledExtensions, changedFiles)
}

func plan(
	held *Units,
	keepUnits bool,
	ws *workspace.Workspace,
	commands []string,
	projects []*workspace.Project,
	extensions []*extension.ExtensionDescription,
	commandParams extension.ParamMap,
	disabledJobs []string,
	disabledExtensions []string,
	changedFiles []string,
) ([]*jobmodel.ScheduledJob, *Units, error) {
	plansComputed.Add(1)
	jobMap := extension.BuildJobMap(extensions)
	commands = extension.ExpandAlsoRunCommands(commands, jobMap)
	explicitCommands := toSet(commands)
	disabledJobSet := toSet(disabledJobs)
	disabledExtSet := toSet(disabledExtensions)

	// cache is shared by every matchJob (direct and via dependency resolution)
	// so activation-file probes for the same (extension, project) pair are
	// computed once per Plan invocation.
	cache := newPlanCache(ws)
	cache.ownedChangedFiles = workspace.OwnedChangedFiles(ws, changedFiles)
	if keepUnits {
		cache.units = newUnitMemo(held, ws, extensions, commandParams, disabledJobs, disabledExtensions, cache.rootsDigest)
	}
	planned, err := assemble(ws, commands, explicitCommands, projects, extensions, jobMap, commandParams, disabledJobSet, disabledExtSet, cache)
	if err != nil || cache.units == nil || cache.units.next.global == "" {
		return planned, nil, err
	}
	return planned, cache.units.next, nil
}

// assemble is the plan over its units: it asks each unit of the selection and
// of the fixpoint's emitters, in the cold order, and orders, joins and numbers
// what they planned.
func assemble(
	ws *workspace.Workspace,
	commands []string,
	explicitCommands map[string]bool,
	projects []*workspace.Project,
	extensions []*extension.ExtensionDescription,
	jobMap map[string][]*extension.JobDefinition,
	commandParams extension.ParamMap,
	disabledJobSet, disabledExtSet map[string]bool,
	cache *planCache,
) ([]*jobmodel.ScheduledJob, error) {
	// Resolve command availability and params before expanding any pipeline so
	// conditions are independent of command order. Scope the facts by provider
	// and selected project: a disabled or unmatched test, another provider's
	// test, and an unselected dependency are not replacement evidence.
	primeEffectiveCommands(ws, commands, projects, extensions, jobMap, disabledJobSet, disabledExtSet, commandParams, cache)

	var allJobs []*jobmodel.ScheduledJob

	for _, cmdName := range commands {
		workspaceJobs := matchWorkspaceOnceJobs(cmdName, jobMap, disabledJobSet, disabledExtSet)
		if err := extension.ValidateCommandFlags(cmdName, workspaceJobs); err != nil {
			return nil, err
		}
		for _, jobDef := range workspaceJobs {
			ext := extension.FindExtensionByName(extensions, jobDef.ExtensionName)
			if ext == nil {
				continue
			}
			proj := WorkspaceOnceProject(ws)
			planned, err := expandJob(ws, proj, ext, cmdName, jobDef, commandParams, len(workspaceJobs) > 1, cache)
			if err != nil {
				return nil, err
			}
			attachSelectedProjects(planned, projects)
			allJobs = append(allJobs, planned...)
		}

		for _, proj := range projects {
			// Find all matching extension jobs for this project/command.
			jobDefs := matchJobs(cmdName, proj, jobMap, disabledJobSet, disabledExtSet, ws.Root, cache)
			jobDefs = excludeWorkspaceOnceJobs(jobDefs)
			if len(jobDefs) == 0 {
				continue
			}
			if err := extension.ValidateCommandFlags(cmdName, jobDefs); err != nil {
				return nil, err
			}

			namespace := len(jobDefs) > 1
			for _, jobDef := range jobDefs {
				ext := extension.FindExtensionByName(extensions, jobDef.ExtensionName)
				if ext == nil {
					continue
				}

				planned, err := expandJob(ws, proj, ext, cmdName, jobDef, commandParams, namespace, cache)
				if err != nil {
					return nil, err
				}
				allJobs = append(allJobs, planned...)
			}
		}
	}

	// Expand implicit jobs to a fixpoint. ^ references can introduce upstream
	// project steps; command dependencies can introduce prerequisite commands;
	// session barriers (!command) can introduce jobs across the selected scope.
	// Newly-added jobs may themselves carry any of those relationships.
	for {
		countBefore := len(allJobs)
		prerequisiteChanged := false

		if err := emitUpstreamJobs(&allJobs, ws, jobMap, disabledJobSet, disabledExtSet, extensions, commandParams, cache); err != nil {
			return nil, err
		}
		if err := emitCommandDeps(&allJobs, ws, jobMap, disabledJobSet, disabledExtSet, extensions, commandParams, cache); err != nil {
			return nil, err
		}
		if err := emitSessionCommandDeps(&allJobs, ws, projects, jobMap, disabledJobSet, disabledExtSet, extensions, commandParams, cache); err != nil {
			return nil, err
		}
		var err error
		prerequisiteChanged, err = emitSessionPrerequisites(&allJobs, ws, projects, explicitCommands, jobMap, disabledJobSet, disabledExtSet, extensions, commandParams, cache)
		if err != nil {
			return nil, err
		}

		if len(allJobs) == countBefore && !prerequisiteChanged {
			break
		}
	}
	if err := resolveSessionPrerequisites(allJobs, ws, projects, commandParams); err != nil {
		return nil, err
	}

	// Resolve cross-project dependencies (^, /, *)
	resolveExternalDeps(allJobs, ws)
	if err := resolveArtifactInputs(allJobs, ws); err != nil {
		return nil, err
	}
	serializeWithSharedExecutions(ws, allJobs, attachSharedExecutions(ws, allJobs, commandParams))

	if err := validateCyclicComponents(allJobs, ws); err != nil {
		return nil, err
	}
	if err := ValidatePlanDAG(allJobs); err != nil {
		return nil, err
	}
	if err := validatePlanContract(allJobs, ws); err != nil {
		return nil, err
	}
	if err := ValidateBatchProjectLimits(allJobs, ws, commandParams); err != nil {
		return nil, err
	}
	if err := validatePlanProducers(allJobs); err != nil {
		return nil, err
	}

	// Resolve the plan's finalizes relations before identities are stamped. It
	// attaches each consumer's producer, which is a cache-key input, so a key
	// computed outside a scheduler run — PrecomputeKeys for remote
	// negotiation, `putnami plan` — sees the same value execution does.
	// It also rejects a plan that puts one step in two relations' frontiers,
	// which has no execution: a step receives exactly one invocation locator.
	if err := ValidateInvocationFrontiers(allJobs); err != nil {
		return nil, err
	}

	jobmodel.AttachIdentities(allJobs)
	return allJobs, nil
}

func attachSelectedProjects(planned []*jobmodel.ScheduledJob, projects []*workspace.Project) {
	if len(planned) == 0 || len(projects) == 0 {
		return
	}
	selected := append([]*workspace.Project(nil), projects...)
	for _, job := range planned {
		job.SelectedProjects = selected
	}
}

// ResolvedRunSelection builds the job context contract's `selection` member
// from the facts the run's selection stage resolved: the mode it ran in, the
// baseline `--impacted` measured against and the tier that produced it, and the
// projects it finally selected.
//
// Project ids are sorted here, once, because the contract requires it and
// because two runs over one workspace must produce byte-identical documents.
// `scoped` is derived rather than passed: a narrowed run is scoped and the
// whole-workspace projection is not, and a caller that could disagree with that
// would be the second definition of "narrowed".
func ResolvedRunSelection(
	mode, baseline, baselineSource string,
	projects []*workspace.Project,
) *protocoljob.Selection {
	ids := make([]string, 0, len(projects))
	for _, project := range projects {
		if project != nil {
			ids = append(ids, project.ID)
		}
	}
	sort.Strings(ids)
	return &protocoljob.Selection{
		Mode:           mode,
		Scoped:         mode != protocoljob.SelectionModeAll,
		Baseline:       baseline,
		BaselineSource: baselineSource,
		ProjectIDs:     ids,
	}
}

// AttachRunSelection stamps the run's resolved selection onto every planned
// node.
//
// EVERY node, unlike attachSelectedProjects above, which stamps only the ones
// that run once for the workspace: a project-scoped task reporting on the
// workspace has to know the run was narrowed just as much as a workspace-scoped
// one does. It runs after the plan is final because the selection is a fact
// about the RUN, not about the node: identical on all of them.
//
// Nothing stamped here reaches a cache key: the key builder reads named job
// fields, and this is not one of them (TestCacheKeyIgnoresTheRunSelection).
func AttachRunSelection(planned []*jobmodel.ScheduledJob, selection *protocoljob.Selection) {
	if selection == nil {
		return
	}
	for _, job := range planned {
		if job != nil {
			job.Selection = selection
		}
	}
}

// primeEffectiveCommands records, before any pipeline expands, which of
// commands each project and the workspace run with each provider, and with
// what params, so a step condition that reads another command's availability
// answers the same whatever the order of commands. The facts are keyed by
// project and provider: a disabled or unmatched job, another provider's job
// and an unlisted project are not evidence.
func primeEffectiveCommands(
	ws *workspace.Workspace,
	commands []string,
	projects []*workspace.Project,
	extensions []*extension.ExtensionDescription,
	jobMap map[string][]*extension.JobDefinition,
	disabledJobSet, disabledExtSet map[string]bool,
	commandParams extension.ParamMap,
	cache *planCache,
) {
	record := func(key, command string, params extension.ParamMap) {
		if cache.effectiveCommands[key] == nil {
			cache.effectiveCommands[key] = make(map[string]bool)
		}
		cache.effectiveCommands[key][command] = true
		if cache.effectiveCommandParams[key] == nil {
			cache.effectiveCommandParams[key] = make(map[string]extension.ParamMap)
		}
		cache.effectiveCommandParams[key][command] = params
	}
	workspaceProject := WorkspaceOnceProject(ws)
	for _, cmdName := range commands {
		for _, jobDef := range matchWorkspaceOnceJobs(cmdName, jobMap, disabledJobSet, disabledExtSet) {
			ext := extension.FindExtensionByName(extensions, jobDef.ExtensionName)
			if ext == nil {
				continue
			}
			record(workspaceProject.ID+"\x00"+jobDef.ExtensionName, cmdName,
				mergeCommandParams(ws, workspaceProject, ext, cmdName, jobDef, commandParams))
		}
		for _, proj := range projects {
			for _, jobDef := range excludeWorkspaceOnceJobs(matchJobs(cmdName, proj, jobMap, disabledJobSet, disabledExtSet, ws.Root, cache)) {
				ext := extension.FindExtensionByName(extensions, jobDef.ExtensionName)
				if ext == nil {
					continue
				}
				record(proj.ID+"\x00"+jobDef.ExtensionName, cmdName,
					mergeCommandParams(ws, proj, ext, cmdName, jobDef, commandParams))
			}
		}
	}
}

func expandJob(
	ws *workspace.Workspace,
	proj *workspace.Project,
	ext *extension.ExtensionDescription,
	cmdName string,
	jobDef *extension.JobDefinition,
	commandParams extension.ParamMap,
	namespace bool,
	cache *planCache,
) ([]*jobmodel.ScheduledJob, error) {
	if len(jobDef.PipelineSteps) == 0 {
		plannedDef := jobDef
		if namespace {
			plannedDef = cloneJobDefinition(jobDef)
			plannedDef.InternalName = extension.NamespacedCommandJobName(cmdName, ext.Name)
			plannedDef.CommandName = cmdName
		}
		return []*jobmodel.ScheduledJob{{
			Project:   proj,
			Extension: ext,
			JobDef:    plannedDef,
		}}, nil
	}

	expanded, err := expandSteps(ws, proj, ext, cmdName, jobDef, nil, commandParams, namespace, cache)
	if err != nil {
		return nil, fmt.Errorf("expand pipeline for %s/%s: %w", proj.Name, cmdName, err)
	}

	planned := make([]*jobmodel.ScheduledJob, 0, len(expanded))
	for _, step := range expanded {
		s := step.Step
		planned = append(planned, &jobmodel.ScheduledJob{
			Project:   proj,
			Extension: ext,
			JobDef:    step.JobDef,
			Step:      &s,
		})
	}
	return planned, nil
}

// expandSteps expands steps of jobDef's pipeline for proj, or the whole
// pipeline when steps is nil: a unit, which a plan that keeps its units takes
// from the held ones when its key holds (unitMemo.expanded).
//
// Its params are merged in the order of the TS SDK's evalJobOptions, so
// plan-time `if` conditions see the full resolved params: workspace config
// defaults, manifest flag defaults, project options, CLI flags. A whole
// pipeline's params also answer under their aliases
// (cachekey.ProjectParamAliases); a subset, which an upstream reference
// emits, answers under its names alone.
func expandSteps(
	ws *workspace.Workspace,
	proj *workspace.Project,
	ext *extension.ExtensionDescription,
	cmdName string,
	jobDef *extension.JobDefinition,
	steps []extension.PipelineStep,
	commandParams extension.ParamMap,
	namespace bool,
	cache *planCache,
) ([]extension.ExpandedStep, error) {
	compute := func() ([]extension.ExpandedStep, error) {
		mergedParams := mergeCommandParams(ws, proj, ext, cmdName, jobDef, commandParams)
		expandSteps := steps
		if steps == nil {
			mergedParams, _ = cachekey.ProjectParamAliases(mergedParams)
			expandSteps = jobDef.PipelineSteps
		}
		opts := pipelineExpansionOptions(ws, proj, ext, namespace, cache)
		return extension.ExpandPipelineWithOptions(cmdName, jobDef, expandSteps, ext, mergedParams, opts)
	}
	if cache == nil || cache.units == nil {
		return compute()
	}
	return cache.units.expanded(cache, proj, ext, cmdName, jobDef, steps, commandParams, namespace, compute)
}

func excludeWorkspaceOnceJobs(jobDefs []*extension.JobDefinition) []*extension.JobDefinition {
	if len(jobDefs) == 0 {
		return nil
	}
	out := make([]*extension.JobDefinition, 0, len(jobDefs))
	for _, jobDef := range jobDefs {
		if jobDef.Activation == workspaceOnceActivation {
			continue
		}
		out = append(out, jobDef)
	}
	return out
}

func cloneJobDefinition(jobDef *extension.JobDefinition) *extension.JobDefinition {
	if jobDef == nil {
		return nil
	}
	clone := *jobDef
	return &clone
}

// WorkspaceOnceProject is the synthetic project a workspace-once job runs
// under: the workspace itself, rooted at ".".
func WorkspaceOnceProject(ws *workspace.Workspace) *workspace.Project {
	name := ws.Name
	if name == "" {
		name = "workspace"
	}
	return &workspace.Project{
		ID:   name,
		Name: name,
		Path: ".",
	}
}
