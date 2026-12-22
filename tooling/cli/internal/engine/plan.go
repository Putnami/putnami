package engine

import (
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"go.putnami.dev/cli/model/extension"
	modeljobs "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/cli/model/workspace"
	protocolcli "go.putnami.dev/protocol/cli"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/commandmeta"
	internalextension "go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/planner"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/output"
	"go.putnami.dev/tooling/cli/internal/store"
	internalworkspace "go.putnami.dev/tooling/cli/internal/workspace"
)

// buildPlan creates the execution plan from commands, projects, and extensions.
//
// Unexported later, together with selectProjects and printPlan: they were left
// exported only while adapters were still being migrated onto Engine.Run.
// Planning is an engine STAGE, not a service other packages call — an adapter
// that could plan on its own could fork the lifecycle again, which is exactly
// the duplication class the engine closes.
//
// extensions is the PLANNING scope: the providers whose jobs this plan may
// contain. discovered is what discovery loaded and skipped. The
// missing-extension guards read discovered, not the planning scope, because
// they ask whether a configured extension LOADED. The planning scope is
// narrower on purpose in two places: the alias adapter plans one extension,
// and a release-set publish that changes no member keeps only the providers
// of the verification commands, without their publish jobs. A loaded
// extension that serves none of the selected commands, such as an
// agent-content extension that declares no command, leaves that scope while
// it is installed. Read against the planning scope, the guards reported it
// "not installed" and failed every run that republished an unchanged tree.
// The skip records let the guards name the ROOT CAUSE instead of the blanket
// `putnami install` hint — see reportMissingExtensions. A nil discovered,
// which only a test that plans without discovery passes, makes the planning
// scope stand for what loaded.
func buildPlan(
	req *Request,
	ws *workspace.Workspace,
	selectedProjects []*workspace.Project,
	extensions []*extension.ExtensionDescription,
	discovered *internalextension.DiscoveryResult,
) ([]*modeljobs.ScheduledJob, int) {
	if req.stageOut == nil {
		req.stageOut = os.Stderr
	}
	loaded, skipped := extensions, []extension.SkippedExtension(nil)
	if discovered != nil {
		loaded, skipped = discovered.Extensions, discovered.Skipped
	}
	missingExtensions := func() []string {
		return missingRegistryExtensions(req.Config, loaded, discovered.MissingDependencies()...)
	}
	var disabledJobs, disabledExts []string
	// A lifecycle run plans against every provider (Request.WorkspaceLifecycle
	// note 2): the workspace's disable lists describe its BUILDS, and applying
	// them here would let a workspace that disables a job silently skip restoring
	// its dependencies.
	if req.Config != nil && req.Config.Disable != nil && !req.WorkspaceLifecycle {
		disabledJobs = req.Config.Disable.Jobs
		disabledExts = req.Config.Disable.Extensions
	}

	contractErrors := extension.ValidateContracts(extensions)
	if len(contractErrors) > 0 {
		for _, ce := range contractErrors {
			iox.Fprintf(req.stageOut, "putnami: contract error: %s\n", ce.Error())
		}
		// Reported but never fatal for a lifecycle run: `putnami install` /
		// `putnami upgrade` are how an incompatible extension gets replaced, so
		// blocking them on the mismatch removes the only repair path.
		if !req.Global.ContinueOnErr && !req.WorkspaceLifecycle {
			return nil, ExitUsage
		}
	}

	if req.Global.Debug {
		iox.Fprintf(req.stageOut, "[debug] selected projects: %d, commands: %v\n", len(selectedProjects), req.Commands)
		for _, p := range selectedProjects {
			iox.Fprintf(req.stageOut, "[debug]   project: %s (path: %s, tags: %v)\n", p.Name, p.Path, p.Tags)
		}
		jobMap := extension.BuildJobMap(extensions)
		for _, cmd := range req.Commands {
			defs := jobMap[cmd]
			iox.Fprintf(req.stageOut, "[debug] jobMap[%s]: %d definitions\n", cmd, len(defs))
			for _, d := range defs {
				iox.Fprintf(req.stageOut, "[debug]   from ext: %s, activation: %v, channel: %s\n", d.ExtensionName, d.ActivationFiles, d.Channel)
			}
		}
	}

	// The measured diff, nil without one: a step that gates on or binds the
	// changed files plans and keys from it.
	planned, err := planRun(req, ws, selectedProjects, extensions, disabledJobs, disabledExts)
	if err != nil {
		iox.Fprintf(req.stageOut, "putnami: plan: %v\n", err)
		return nil, ExitError
	}
	// The plan's step activation answers are kept with their witnesses for
	// the next run, as the probe's are; a `--plan` or a
	// preview-only `--dry-run` records none.
	internalworkspace.SaveActivationWitnesses(ws.Root, internalworkspace.SnapshotWritePolicy{
		Plan:   req.Global.Plan,
		DryRun: req.previewsOnly(),
	})
	// The plan records its own warnings on the workspace, such as shared
	// executions it had to drop. The run reports them with the warnings of its
	// load, on the same stream and in the same envelope member.
	req.workspaceWarnings.Report(ws)
	// A packaging command that packages nothing for a selected project fails
	// for a project the caller named and warns for any other, before the
	// empty-plan notice below, whose hint would name no channel.
	// A refusal fails the run before anything runs; a warning is written now,
	// kept in the envelope and repeated after the run for a reader of the end.
	refusals, warnings := planner.ChannelGapMessages(
		planner.InactiveChannels(ws, req.Commands, selectedProjects, extensions, req.CommandParams, disabledJobs, disabledExts),
		req.selectionEvidence.namedProjects)
	for _, refusal := range refusals {
		iox.Fprintf(req.stageOut, "putnami: %s\n", refusal)
	}
	if len(refusals) > 0 {
		return nil, ExitUsage
	}
	for _, warning := range warnings {
		// A watch iteration plans the cached workspace again, and a
		// release-set run plans twice: each warning is recorded once.
		if slices.Contains(ws.WarningMessages(), warning) {
			continue
		}
		ws.AddWarning(workspace.WarningCodePackageChannelsOff, warning)
		if !machineOutputRequested(req) && !req.Global.Quiet {
			req.selectionEvidence.closingNotes += "putnami: warning: " + warning + "\n"
		}
	}
	req.workspaceWarnings.Report(ws)
	// An --impacted selection can hold a project for the tasks of a changed
	// extension only; the planner plans the project whole, and the narrowing
	// happens here, on the plan, where the predecessor closure is visible.
	planned = narrowToTaskScopes(ws, planned, req.selectionEvidence.taskScopes, commandsWithAKind(extensions))
	if len(planned) == 0 {
		// A lifecycle run reports its own, job-specific no-op ("No jobs matched for
		// deps install.") and tells "no extension provides this job" from "the job
		// matched no project" itself, so it returns before both the generic notice
		// and the missing-extension escalation below — which would advise `putnami
		// install` in the middle of `putnami install`.
		if req.WorkspaceLifecycle {
			return nil, ExitSuccess
		}
		// A broken extension install (e.g. integrity-mismatched remote
		// extensions) leaves the workspace with no jobs to run. Without this
		// guard that surfaces as a success-shaped "No jobs matched" no-op —
		// even under --impacted, which returns success — so CI reads green on a
		// workspace that never actually ran lint/test/build.
		if missing := missingExtensions(); len(missing) > 0 {
			reportMissingExtensions(req.stageOut, missing, skipped, "")
			return nil, ExitError
		}
		// A release set that builds no member is released by the finalizer
		// alone. A publish-only session, or a gate that selected nothing,
		// then leaves no job to plan: the empty plan is the whole session, not
		// a selection that matched nothing, so it goes on to execute.
		if req.confirmsReleaseSetHead {
			return nil, ExitSuccess
		}
		if !machineOutputRequested(req) {
			iox.Fprintln(req.stdout(), "  No jobs matched. Nothing to do.")
		}
		// A workspace-once job matched and every one of its steps is inactive:
		// the run has nothing to do, which is not a selection that matched
		// nothing.
		if req.Global.Impacted || planner.ServesWorkspaceOnce(req.Commands, extensions, disabledJobs, disabledExts) {
			return nil, ExitSuccess
		}
		// Same contract as the empty-selection guard in selection.go: the stdout
		// notice above is the human presentation and machine output suppresses
		// it, so the explanation goes to stderr.
		// The counts are what separate the two ways to plan nothing —
		// no extension served the command, or none of the selected projects
		// activated a job — which a caller cannot tell from exit 2 alone.
		iox.Fprintf(req.stageOut,
			"putnami: no job matched command(s) %s over %d selected project(s) (%s) from %d loaded extension(s)\n",
			strings.Join(req.Commands, ","), len(selectedProjects),
			summarizeProjectIDs(selectedProjects), len(extensions))
		// A loaded extension serves the command, but a selected project plans
		// its jobs only once it uses that extension: name it and the fix.
		for _, unused := range planner.UnusedExtensions(req.Commands, selectedProjects, extensions, disabledJobs, disabledExts) {
			subject, verb, owner := "project", "does", "its"
			if len(unused.Projects) > 1 {
				subject, verb, owner = "projects", "do", "their"
			}
			iox.Fprintf(req.stageOut, "putnami: %s serves %s and the %s %s %s not use it: add %q to \"extensions\" in %s putnami.json\n",
				unused.Name, strings.Join(unused.Commands, ","), subject, summarizeProjectIDs(unused.Projects), verb, unused.Name, owner)
		}
		return nil, ExitUsage
	}

	// Defense-in-depth beyond the zero-jobs guard above: a *selected* command can
	// contribute zero jobs because the configured registry extension that serves
	// it failed to load, and the step silently vanishes while the run reports
	// success. An unloaded extension exposes no manifest, so detect the symptom —
	// a selected command that produced no jobs AND that no loaded extension
	// declares — and fail only while a required extension is missing. A command a
	// loaded extension declares but that matched no selected project is a
	// legitimate no-op and does not trip this.
	if missing := missingExtensions(); len(missing) > 0 {
		if starved := selectedCommandsWithoutJobs(req.Commands, planned, extensions); len(starved) > 0 {
			reportMissingExtensions(req.stageOut, missing, skipped,
				"selected command(s) produced no jobs because their extension failed to load: "+strings.Join(starved, ", "))
			return nil, ExitError
		}
	}

	// The plan is final; the last question is whether the run can ever serve it.
	// A task claiming more units of a named resource than --resource declared
	// exists would sit in the pending queue forever, so it is refused HERE, with
	// the resource and both amounts named, rather than at admission time.
	if err := scheduler.ValidateResourceBudgets(planned, req.Global.ResourceBudgets); err != nil {
		iox.Fprintf(req.stageOut, "putnami: %v\n", err)
		return nil, ExitUsage
	}

	// Runtime synchronization left a task toolchain the lock does not satisfy
	// unresolved. A planned job that requires one fails the run here, before
	// any job runs or is keyed, and a run that planned none goes on.
	if err := scheduler.RequirePlannedRuntimeToolchains(ws, planned); err != nil {
		iox.Fprintf(req.stageOut, "putnami: synchronize extension runtimes: %v\n", err)
		return nil, ExitError
	}

	return planned, ExitSuccess
}

// dedupePlanByExtension keeps the FIRST scheduled job of each extension and
// drops the rest, which is what makes a workspace-level lifecycle job run once
// per provider instead of once per project (Request.WorkspaceLifecycle note 1).
// planner.Plan is deterministic, so "first" is a stable choice.
//
// It allocates a new slice rather than filtering in place: the pre-A5a
// composition reused the planned slice's backing array (planned[:0]), which is
// safe only while nothing else holds the plan — and the engine hands the plan
// back on SessionResult.Plan.
func dedupePlanByExtension(planned []*modeljobs.ScheduledJob) []*modeljobs.ScheduledJob {
	seen := make(map[string]bool, len(planned))
	deduped := make([]*modeljobs.ScheduledJob, 0, len(planned))
	for _, j := range planned {
		if j == nil {
			continue
		}
		// A job with no extension cannot be attributed to a provider, so it is
		// KEPT rather than deduped away: dropping planned work silently is the
		// failure mode this function must never have.
		if j.Extension == nil {
			deduped = append(deduped, j)
			continue
		}
		if seen[j.Extension.Name] {
			continue
		}
		seen[j.Extension.Name] = true
		deduped = append(deduped, j)
	}
	return deduped
}

// reportMissingExtensions writes to out the missing-extension guard's message, naming
// each missing extension's ROOT CAUSE when discovery recorded one.
//
// The distinction matters since the require-v3 flip:
// before it, a configured extension went missing because it was not installed,
// and `putnami install` was the remedy. Now the common cause is an extension
// that IS installed and simply loads below the current contract — for which
// installing again changes nothing, and the actual remedy (`putnami extensions
// update` / re-package) is inside the skip record's Reason. That reason was
// printed only under --debug (engine/workspace.go), so the user saw the one
// hint that could not help them. A missing extension WITHOUT a skip record is
// still genuinely absent, so the install hint is printed for exactly those.
//
// detail, when non-empty, is the guard-specific line printed before the causes.
func reportMissingExtensions(out io.Writer, missing []string, skipped []extension.SkippedExtension, detail string) {
	reasons := make([]error, len(missing))
	explained := 0
	for i, name := range missing {
		if reason, ok := skipReasonFor(name, skipped); ok {
			reasons[i] = reason
			explained++
		}
	}

	// The headline states which of the two failures this is, because they have
	// opposite remedies. "not installed" over an extension the loader REJECTED
	// would send the user to `putnami install`, which reinstalls the same
	// unloadable bytes.
	headline := "required extensions are not installed"
	if explained == len(missing) {
		headline = "required extensions did not load"
	}
	iox.Fprintf(out, "putnami: %s: %s\n", headline, strings.Join(missing, ", "))
	if detail != "" {
		iox.Fprintf(out, "  %s\n", detail)
	}
	for i, name := range missing {
		if reasons[i] != nil {
			iox.Fprintf(out, "  %s was found but not loaded: %v\n", name, reasons[i])
		}
	}
	if explained < len(missing) {
		iox.Fprintln(out, "  run `putnami install` and resolve any integrity/lock errors above before retrying")
	}
}

// skipReasonFor finds the discovery skip record for a configured extension
// name. A skip is matched on either field it can carry the name in: Ref is the
// reference discovery was resolving (the config key), Name the manifest's own
// name — a manifest that fails to load may yield only one of the two.
func skipReasonFor(name string, skipped []extension.SkippedExtension) (error, bool) {
	for _, s := range skipped {
		if s.Reason == nil {
			continue
		}
		if s.Ref == name || s.Name == name {
			return s.Reason, true
		}
	}
	return nil, false
}

// missingRegistryExtensions returns the workspace-declared registry extensions
// (named like "@scope/name") that are neither loaded nor explicitly disabled,
// with each of dependencies, the graph's dependencies that did not load
// (DiscoveryResult.MissingDependencies), that is not disabled.
// extensions must be what discovery loaded, never a planning scope: an
// extension the plan leaves out on purpose is not missing (see buildPlan).
// A non-empty result means the declared toolchain is not installed, so a run
// that planned zero jobs is a broken install rather than a legitimate no-op.
func missingRegistryExtensions(cfg *wsproto.Config, extensions []*extension.ExtensionDescription, dependencies ...string) []string {
	if cfg == nil {
		return nil
	}
	loaded := make(map[string]bool, len(extensions))
	for _, ext := range extensions {
		if ext != nil {
			loaded[ext.Name] = true
		}
	}
	disabled := make(map[string]bool)
	if cfg.Disable != nil {
		for _, name := range cfg.Disable.Extensions {
			disabled[name] = true
		}
	}
	var missing []string
	for name := range cfg.Extensions.List {
		// Only registry refs are resolvable by name here; local path refs
		// (./foo, /foo) load under their manifest name, so skip them.
		if !strings.HasPrefix(name, "@") {
			continue
		}
		if loaded[name] || disabled[name] {
			continue
		}
		missing = append(missing, name)
	}
	for _, name := range dependencies {
		if !loaded[name] && !disabled[name] && !slices.Contains(missing, name) {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return missing
}

// UndeclaredCommandsError is the usage error of a run of requested whose
// undeclared commands no loaded extension declares as a job. When each of
// them sits close to a job command of jobCommands or to a core command, it
// names them as unknown with their closest commands and suggests the
// corrected command line (commandmeta.MistypedCommands). Otherwise it names
// the undeclared commands, comma-joined in the order given, and how to add an
// extension. Help returns it for the help of such a command, so both say the
// same thing.
func UndeclaredCommandsError(requested, undeclared, jobCommands []string) error {
	if err := commandmeta.MistypedCommands(requested, undeclared, jobCommands); err != nil {
		return err
	}
	return protocolcli.Usagef(
		"no extension of this workspace declares %s; name a language extension in putnami.workspace.json, then run: putnami extensions install",
		strings.Join(undeclared, ", "))
}

// refuseUndeclaredCommands returns the error of a run that names a command no
// loaded extension declares as a job, or nil. The core declares no job
// command, so this is where every entry point that runs jobs (a terminal run,
// impact-plan, cache verify, compose) learns that a command does
// not exist in the workspace: once, after extension discovery and before
// selection.
//
// A workspace lifecycle run plans its own jobs against every provider, so it
// is never refused here. When a configured registry extension or a dependency
// did not load, the missing-extension guards of planning name it and its
// remedy instead. When another extension did not load, the run cannot know
// whether it declares the command, so the error names it and why it did not
// load rather than call the command undeclared.
func refuseUndeclaredCommands(req *Request, discovered *internalextension.DiscoveryResult) error {
	if req.WorkspaceLifecycle || discovered == nil {
		return nil
	}
	jobs := extension.BuildJobMap(discovered.Extensions)
	var undeclared []string
	for _, command := range req.Commands {
		if _, declared := jobs[command]; !declared && !slices.Contains(undeclared, command) {
			undeclared = append(undeclared, command)
		}
	}
	if len(undeclared) == 0 {
		return nil
	}
	if len(missingRegistryExtensions(req.Config, discovered.Extensions, discovered.MissingDependencies()...)) > 0 {
		return nil
	}
	if len(discovered.Skipped) == 0 {
		return UndeclaredCommandsError(req.Commands, undeclared, slices.Sorted(maps.Keys(jobs)))
	}
	reasons := make([]string, 0, len(discovered.Skipped))
	for _, skip := range discovered.Skipped {
		name := skip.Name
		if name == "" {
			name = skip.Ref
		}
		reasons = append(reasons, fmt.Sprintf("extension %s did not load: %v", name, skip.Reason))
	}
	return fmt.Errorf("no loaded extension declares %s; %s", strings.Join(undeclared, ", "), strings.Join(reasons, "; "))
}

// selectedCommandsWithoutJobs returns the selected commands that contributed no
// jobs to the plan AND that no loaded extension even declares. Such a command
// has lost its provider — nothing loaded serves it and the plan scheduled
// nothing for it — which, paired with a missing required extension, is the
// observable symptom of a configured+locked extension that failed to load.
// A command a loaded extension declares but that merely matched no
// selected project is a legitimate no-op and is excluded.
func selectedCommandsWithoutJobs(commands []string, planned []*modeljobs.ScheduledJob, extensions []*extension.ExtensionDescription) []string {
	plannedCommands := make(map[string]bool, len(planned))
	for _, job := range planned {
		if job == nil {
			continue
		}
		plannedCommands[job.CommandName()] = true
	}
	jobMap := extension.BuildJobMap(extensions)
	var starved []string
	seen := make(map[string]bool, len(commands))
	for _, cmd := range commands {
		if plannedCommands[cmd] || len(jobMap[cmd]) > 0 || seen[cmd] {
			continue
		}
		seen[cmd] = true
		starved = append(starved, cmd)
	}
	sort.Strings(starved)
	return starved
}

// printPlan renders the execution plan onto the run's human-notice stream
// (Request.stdout). It takes the writer rather than reaching for os.Stdout so
// an adapter that owns its stdout cannot receive a table there.
//
// selected is the project set selection resolved, which the plan may exceed:
// a job that declares a `^step` need pulls that step in for every unselected
// dependency (planner_deps.go). The footer separates the two, because one
// number that covers both changes with the command set for the same diff and
// reads as "--impacted selected 106 projects" when it selected 72.
func printPlan(w io.Writer, planned []*modeljobs.ScheduledJob, selected []*workspace.Project, cacheStates map[string]string) {
	// Group by project
	type projectGroup struct {
		name string
		jobs []*modeljobs.ScheduledJob
	}
	groups := make(map[string]*projectGroup)
	var order []string
	for _, j := range planned {
		name := j.Project.Name
		g, ok := groups[name]
		if !ok {
			g = &projectGroup{name: name}
			groups[name] = g
			order = append(order, name)
		}
		g.jobs = append(g.jobs, j)
	}

	iox.Fprintln(w)
	for _, name := range order {
		g := groups[name]
		iox.Fprintf(w, "  %s\n", name)
		for _, j := range g.jobs {
			// A plan-only --dry-run says what the store would do with the job
			// (dryRunCacheStates). Without those answers (--plan, or keys that
			// could not be computed) MISS means "cacheable, and this plan has
			// no entry for it yet". A job that cannot consult the cache at all —
			// no task declaration, cache disabled on the task or on the step —
			// is NO-CACHE, so a cold cache and a structurally uncacheable task
			// stop looking identical. CanUseCache already covers JobDef.Cache.
			cache, answered := cacheStates[j.Key()]
			if !answered {
				cache = cacheMiss
				if !modeljobs.CanUseCache(j) {
					cache = cacheNone
				}
			}
			deps := ""
			if len(j.DependsOn) > 0 {
				deps = fmt.Sprintf("  [deps: %s]", strings.Join(j.DependsOn, ", "))
			}
			if len(j.SerializeAfter) > 0 {
				deps += fmt.Sprintf("  [after: %s]", strings.Join(j.SerializeAfter, ", "))
			}
			// The plan-level shared node this job belongs to, when it has one:
			// the nodes carrying the same tag are content-identical work several
			// commands scheduled, and exactly one of them will spawn a
			// subprocess.
			if shared := j.SharedExecution(); shared != "" {
				deps += fmt.Sprintf("  [%s]", shared)
			}
			iox.Fprintf(w, "    %-30s  %s%s\n", displayJobName(j), cache, deps)
		}
		iox.Fprintln(w)
	}

	m := modeljobs.ComputePlanMetrics(planned)
	// The project count covers every project that owns a planned job. When the
	// plan pulled dependencies in, say how many of them are the selection and
	// how many are those builds; when it pulled none, print the footer this
	// table has always printed. The selected side counts only projects that
	// planned at least one job, so it never exceeds what the plan holds.
	planning := make(map[string]bool, len(planned))
	for _, j := range planned {
		if j.Project != nil {
			planning[j.Project.ID] = true
		}
	}
	selectedWithJobs := 0
	for _, p := range selected {
		if p != nil && planning[p.ID] {
			selectedWithJobs++
		}
	}
	projects := fmt.Sprintf("%d projects", m.Projects)
	if dependencyBuilds := m.Projects - selectedWithJobs; dependencyBuilds > 0 {
		projects = fmt.Sprintf("%s (%d selected · %d dependency builds)", projects, selectedWithJobs, dependencyBuilds)
	}
	iox.Fprintf(w, "  %d jobs  ·  %d edges  ·  %s\n", m.Jobs, m.Edges, projects)
	if cacheStates != nil {
		iox.Fprintf(w, "  cache: %s\n", summarizeCacheStates(planned, cacheStates))
	}
	if cmds := m.CommandsSorted(); len(cmds) > 0 {
		parts := make([]string, len(cmds))
		for i, c := range cmds {
			parts[i] = fmt.Sprintf("%s %d", c, m.ByCommand[c])
		}
		iox.Fprintf(w, "  by command: %s\n", strings.Join(parts, ", "))
	}
	iox.Fprintln(w)
}

// renderPlan selects the preview surface once for both --plan and plan-only
// --dry-run. Explicit JSON modes receive a typed plan verdict; every human mode
// receives the table, whose cache column a plan-only --dry-run fills. A
// preview never constructs a renderer or session because no task executed and
// no session artifact exists.
//
// cacheStates is what dryRunCacheStates answered for a plan-only --dry-run,
// nil for --plan: the human table then reads it in its cache column.
func renderPlan(req *Request, planned []*modeljobs.ScheduledJob, selected []*workspace.Project, cacheStates map[string]string) int {
	written, err := output.WritePreviewPlan(
		req.stdout(), req.Global.Output, strings.Join(req.Commands, ","), planned, req.workspaceWarnings.Envelope(),
	)
	if err != nil {
		iox.Fprintf(os.Stderr, "putnami: render plan: %v\n", err)
		return ExitError
	}
	if !written {
		printPlan(req.stdout(), planned, selected, cacheStates)
	}
	return ExitSuccess
}

// summarizeProjectIDsLimit bounds the empty-plan diagnostic's project list,
// which goes to a CI log; the count precedes the list.
const summarizeProjectIDsLimit = 10

func summarizeProjectIDs(projects []*workspace.Project) string {
	ids := make([]string, 0, min(len(projects), summarizeProjectIDsLimit))
	for _, project := range projects {
		if project == nil {
			continue
		}
		if len(ids) == summarizeProjectIDsLimit {
			return strings.Join(ids, ", ") + ", …"
		}
		ids = append(ids, project.ID)
	}
	if len(ids) == 0 {
		return "none"
	}
	return strings.Join(ids, ", ")
}

// machineOutputRequested includes structured execution as well as previews.
// Empty selections use typed records; human notices would corrupt the stream.
func machineOutputRequested(req *Request) bool {
	return protocolcli.OutputMode(req.Global.Output).IsStructured()
}

func displayJobName(job *modeljobs.ScheduledJob) string {
	name := job.DisplayName()
	if job.PlanName() != name && job.Extension != nil && job.Extension.Name != "" {
		return name + " (" + job.Extension.Name + ")"
	}
	return name
}

// PlanSnapshot, the v1 plan.json projection, was deleted here
// together with the v1 session writer it fed. A recorded plan is the versioned
// cli.SessionPlanFile (machine.SessionPlanFile) now, and the readers keep a v1
// fallback for snapshots already on disk.

// dropUndryableSideEffectJobs is the safety half of `publish --dry-run`:
// when the TERMINAL adapter opts a run into execution with a
// synthesized dry-run param (applyPublishDryRun), only tasks that DECLARE a
// dry-run flag can be trusted to interpret it — a registry- or
// cloud-side-effecting task without the declaration would drop the unknown
// param and publish for real. Those jobs are excluded from the plan, loudly,
// together with any job that functionally depends on an excluded one.
//
// Side-effect-free jobs (build, package) keep running: the publishers'
// dry-run output is computed from real local artifacts, and the cache makes
// them cheap.
//
// Two deliberate exclusions from the condition:
//   - PlanExtension != nil (the alias adapter) is exempt — the alias gates the
//     param on the command's own group⊕subcommand flag surface, which the
//     planned JobDef does not carry, so this filter would misread a correctly
//     gated alias job as undeclared.
//   - Global.DryRun is never read — every "does this run execute?" decision
//     stays previewsOnly's (request_seams_test pins that); this decides which
//     jobs are SAFE inside a run that is already executing, from the
//     synthesized param itself.
func dropUndryableSideEffectJobs(req *Request, planned []*modeljobs.ScheduledJob) []*modeljobs.ScheduledJob {
	if !req.ExecutesUnderDryRun || req.PlanExtension != nil {
		return planned
	}
	if dryRun, ok := req.CommandParams["dry-run"].(bool); !ok || !dryRun {
		return planned
	}

	excluded := make(map[string]string, 4) // job key → reason
	for _, job := range planned {
		if job == nil || job.JobDef == nil || job.JobDef.Traits.SideEffects == "" {
			continue
		}
		if jobDeclaresDryRun(job) {
			continue
		}
		excluded[job.Key()] = job.JobDef.Traits.SideEffects + " side effects, no declared dry-run flag"
	}
	if len(excluded) == 0 {
		return planned
	}

	// Cascade over functional dependencies until stable: a kept job must never
	// wait on an excluded one.
	for changed := true; changed; {
		changed = false
		for _, job := range planned {
			key := job.Key()
			if _, gone := excluded[key]; gone {
				continue
			}
			for _, dep := range job.DependsOn {
				if _, gone := excluded[dep]; gone {
					excluded[key] = "depends on an excluded job"
					changed = true
					break
				}
			}
		}
	}

	kept := make([]*modeljobs.ScheduledJob, 0, len(planned)-len(excluded))
	dropped := make([]string, 0, len(excluded))
	for _, job := range planned {
		if reason, gone := excluded[job.Key()]; gone {
			dropped = append(dropped, job.Key()+" ("+reason+")")
			continue
		}
		kept = append(kept, job)
	}
	if !req.Global.Quiet {
		iox.Fprintf(os.Stderr, "putnami: --dry-run: excluded %d job(s) that cannot run safely without a declared dry-run flag:\n  %s\n",
			len(dropped), strings.Join(dropped, "\n  "))
	}
	return kept
}

// jobDeclaresDryRun reports whether a job can consume the synthesized dry-run
// parameter. Pipeline steps intentionally do not carry CLI flags; they inherit
// their flag surface from the command that expanded them.
func jobDeclaresDryRun(job *modeljobs.ScheduledJob) bool {
	if _, declared := job.JobDef.Flags["dry-run"]; declared {
		return true
	}
	if job.Extension == nil {
		return false
	}
	command := job.Extension.Jobs[job.CommandName()]
	if command == nil {
		return false
	}
	_, declared := command.Flags["dry-run"]
	return declared
}

// The cache column of a plan-only --dry-run says, for each planned job, what
// the run would do with it on this machine's store as it stands.
const (
	// cacheHit: the local store holds the job's entry at the key the run
	// computes for it, so the run serves it without executing it.
	cacheHit = "HIT"
	// cacheFailureHit: the store holds no entry but a recorded failure at
	// that key, which the run replays without executing the task.
	cacheFailureHit = "HIT (failure)"
	// cacheMiss: the key is known and the store holds nothing at it, so the
	// run executes the job.
	cacheMiss = "MISS"
	// cacheNone: the job cannot consult the cache, or this run bypasses it.
	cacheNone = "NO-CACHE"
	// cacheUnknown prefixes a job whose key the run computes only once a task
	// planned before it ran: what follows names that task.
	cacheUnknown = "UNKNOWN"
)

// dryRunCacheStates answers the cache column of a plan-only --dry-run: by job
// key, HIT, HIT (failure), MISS, NO-CACHE, or UNKNOWN with the task the
// answer waits for.
//
// It computes the keys with the function, versions, bypass and source-bound
// store keys the run's remote negotiation and key trace use
// (cachekey.PrecomputeKeys), on the tree as it stands, and reads the local
// store through a read-only handle, so the dry run writes nothing there. A
// key is the run's own only when nothing the run does before the job starts
// can move it: a planned task that may write a file the key reads, a
// producer whose artifact digest the key folds, or a key that folds such a
// key (cachekey.PlanKeyMovement); for a source-bound task, any planned task
// that may write in its project, which moves the binding its entry is
// looked up at; and the build stamps the run rewrites before it keys
// anything (scheduler.TreeForecast.RewrittenStamps). A writer or producer
// moves nothing when it is a known hit whose restore leaves the tree as it
// stands (scheduler.TreeForecast.RestoreHolds), since a hit publishes the
// digest its entry recorded, the one the precompute folded. Any other such
// job is UNKNOWN, naming what it waits for. The remote cache is not asked:
// starting its provider warms the local store, which a preview never does.
//
// A failure to key the plan is reported once on stderr and leaves the table
// without a cache column (nil).
func dryRunCacheStates(req *Request, ws *workspace.Workspace, planned []*modeljobs.ScheduledJob) map[string]string {
	if ws == nil || len(planned) == 0 {
		return nil
	}
	bypass := cachekey.NewCacheBypass(planned, req.Global.NoCache, req.noCacheProjects)
	states := make(map[string]string, len(planned))
	if bypass.All {
		for _, job := range planned {
			states[job.Key()] = cacheNone
		}
		return states
	}
	cache := newPreviewCacheManager(req, ws)
	entryKeys := scheduler.SourceBoundEntryKeys(ws)
	versions := req.runVersions(ws)
	keys, err := cachekey.PrecomputeKeys(ws, planned, req.CommandParams, versions, cache, bypass,
		cachekey.AtEntryKeys(entryKeys))
	if err != nil {
		iox.Fprintf(os.Stderr, "putnami: dry run: the cache keys could not be computed, so the plan shows no cache column: %v\n", err)
		return nil
	}
	inputs := cachekey.KeyInputs{Workspace: ws, CommandParams: req.CommandParams, Resolver: cache.InputResolver()}
	movement := cachekey.PlanKeyMovement(inputs, planned)
	forecast := scheduler.NewTreeForecast(ws, cache, versions)
	// The run rewrites a build stamp that does not match this build before it
	// computes any key (prepareRun): a key that reads one, through a file
	// pattern that sees its tree fields or a generate asset that sees it all,
	// is the run's only once it is written.
	waits := map[string]string{}
	if moved, all := forecast.RewrittenStamps(planned); len(all) > 0 {
		for _, job := range planned {
			if _, keyed := keys[job.Key()]; !keyed || job.Project == nil {
				continue
			}
			reads := inputs.ReadsAny(job, moved)
			// A generate asset reads the stamp it names, or every file under
			// the directory it names, whole, for this job and for each producer
			// of an invocation it consumes, whose key this key folds.
			for owner := job; owner != nil && !reads; owner = owner.InvocationProducer {
				for _, asset := range cachekey.GenerateAssetFiles(ws, owner) {
					for _, stamp := range all {
						reads = reads || stamp == asset || strings.HasPrefix(stamp, asset+string(filepath.Separator))
					}
				}
			}
			if reads {
				waits[job.Key()] = "the build stamps this run rewrites first"
			}
		}
	}
	// A source-bound task's entry is looked up at its key bound to its
	// project's source binding, which any write in the project moves
	// (cachekey.SourceBoundEntryKey). Its key does not read those writes, so
	// the key movement does not name them: every planned job that may write
	// in the project is one more writer of that task. A job that declares no
	// output may write anywhere, and a source rewriter is counted wherever it
	// rewrites.
	for _, bound := range planned {
		if _, keyed := keys[bound.Key()]; !keyed || !cachekey.TaskIsSourceBound(bound) || bound.Project == nil {
			continue
		}
		root := filepath.Join(ws.Root, bound.Project.Path) + string(filepath.Separator)
		for _, writer := range planned {
			if writer == bound {
				continue
			}
			writes := !modeljobs.UsesDeclaredCapture(writer) || cachekey.WritesWorkspaceSources(writer)
			paths := append(cachekey.DeclaredOutputPaths(cachekey.WorkspaceRoots{Root: ws.Root}, writer, &modeljobs.JobResult{}),
				cachekey.RewrittenFilePaths(ws.Root, writer)...)
			// A source rewriter rewrites anywhere in its own project.
			if cachekey.RewritesSourcesAnywhere(writer) && writer.Project != nil {
				paths = append(paths, filepath.Join(ws.Root, writer.Project.Path))
			}
			for _, path := range paths {
				writes = writes || strings.HasPrefix(path+string(filepath.Separator), root) || strings.HasPrefix(root, path+string(filepath.Separator))
			}
			if writes {
				movement.Writers[bound.Key()] = append(movement.Writers[bound.Key()], writer.Key())
			}
		}
	}
	return classifyCacheStates(planned, keys, movement, waits, bypass, cacheLookup{
		hit: func(job *modeljobs.ScheduledJob, key string) bool {
			present, err := cachekey.CacheEntryPresentAt(cache, job, key, entryKeys)
			if err != nil || !present {
				return false
			}
			// A source rewriter's entry that recorded a rewrite is never
			// served: the run executes the task (restoreDeclaredCacheHit).
			if cachekey.DeclaredSourceRewriter(job) {
				entryKey, _ := entryKeys(job, key)
				entry, err := cache.LookupTaskEntry(entryKey)
				return err == nil && entry != nil && !entry.ResultHead.SourceMutated
			}
			return true
		},
		failure: func(job *modeljobs.ScheduledJob, key string) bool {
			// The run replays no recorded failure for a source-bound task, nor
			// under --retry-failed (replayFailedEntry).
			if req.Global.RetryFailed || cachekey.TaskIsSourceBound(job) {
				return false
			}
			return cache.LookupTaskFailure(key) != nil
		},
		holds: func(job *modeljobs.ScheduledJob, key string) bool {
			entryKey, ok := entryKeys(job, key)
			if !ok {
				return false
			}
			entry, err := cache.LookupTaskEntry(entryKey)
			return err == nil && forecast.RestoreHolds(job, entry)
		},
	})
}

// cacheLookup is what classifyCacheStates asks the store: whether it holds a
// job's entry at a key, and whether it holds a failure the run would replay.
type cacheLookup struct {
	hit     func(job *modeljobs.ScheduledJob, key string) bool
	failure func(job *modeljobs.ScheduledJob, key string) bool
	// holds is whether serving a hit at key would leave the tree as it
	// stands (scheduler.TreeForecast.RestoreHolds).
	holds func(job *modeljobs.ScheduledJob, key string) bool
}

// classifyCacheStates labels every planned job from its precomputed key, the
// plan's key movement and the store.
//
// A job keeps the key precomputed for it when nothing the run does before it
// starts can move that key. The jobs that keep theirs are the largest set in
// which every job whose key may move (movement.Moving) has, within the set,
// only writers that are hits whose restore leaves the tree as it stands,
// only artifact producers that are hits, and only key dependencies. That set
// is sound whatever the schedule: until a job outside it starts, every job
// that ran was a hit that wrote nothing a key reads, or wrote only paths no
// key in the set reads, so each job of the set starts on the tree and the
// upstream keys and digests its precomputed key read. It is computed by
// removing, until none is left, a job that breaks the rule; writers may
// form cycles, which a walk in dependency order would not resolve.
func classifyCacheStates(
	planned []*modeljobs.ScheduledJob,
	keys map[string]string,
	movement cachekey.KeyMovement,
	waits map[string]string,
	bypass cachekey.CacheBypass,
	lookup cacheLookup,
) map[string]string {
	byKey := cachekey.JobsByKey(planned)
	cacheable := func(job *modeljobs.ScheduledJob) bool {
		_, keyed := keys[job.Key()]
		return keyed && cachekey.IsCacheEnabled(job, bypass)
	}
	hits := make(map[string]bool, len(planned))
	for _, job := range planned {
		if job != nil && cacheable(job) && lookup.hit(job, keys[job.Key()]) {
			hits[job.Key()] = true
		}
	}
	holds := make(map[string]bool)
	heldTree := func(key string) bool {
		held, asked := holds[key]
		if !asked {
			held = lookup.holds(byKey[key], keys[key])
			holds[key] = held
		}
		return held
	}

	// waitsFor names, for each job that cannot keep its key, the job it waits
	// for, and whether that job is the cause itself: a job that executes,
	// or a hit whose restore rewrites what the key reads, rather than one that
	// waits in turn. A job absent from it keeps its key.
	waitsFor := make(map[string]cacheWait)
	kept := func(key string) bool {
		_, waits := waitsFor[key]
		return !waits
	}
	// waitOn answers whether a job may keep its key while key is upstream of
	// it, and what it waits for when not. needsHold adds that a hit must also
	// leave the tree as it stands, as a writer must.
	waitOn := func(key string, needsHold bool) (cacheWait, bool) {
		switch {
		case byKey[key] == nil:
			return cacheWait{}, false
		case !kept(key):
			return cacheWait{job: key}, true
		case !hits[key] || (needsHold && !heldTree(key)):
			return cacheWait{job: key, cause: true}, true
		}
		return cacheWait{}, false
	}
	// after reports whether writer starts only once job ended: job is among
	// its scheduling predecessors, directly or through others. Such a writer
	// cannot move job's key, which the key movement counts whatever the
	// schedule.
	predecessors := make(map[string]map[string]bool, len(planned))
	var closure func(key string) map[string]bool
	closure = func(key string) map[string]bool {
		if found, done := predecessors[key]; done {
			return found
		}
		found := map[string]bool{}
		predecessors[key] = found
		if job := byKey[key]; job != nil {
			for _, predecessor := range job.SchedulingPredecessors() {
				found[predecessor] = true
				maps.Copy(found, closure(predecessor))
			}
		}
		return found
	}
	after := func(writer, job string) bool { return closure(writer)[job] }
	breaks := func(job *modeljobs.ScheduledJob) (cacheWait, bool) {
		key := job.Key()
		for _, writer := range movement.Writers[key] {
			if after(writer, key) {
				continue
			}
			if byKey[writer] == nil {
				return cacheWait{job: writer, cause: true}, true
			}
			if wait, waits := waitOn(writer, true); waits {
				return wait, true
			}
		}
		for owner := job; owner != nil; owner = owner.InvocationProducer {
			for _, input := range owner.ArtifactInputs {
				for _, producer := range input.Producers {
					if wait, waits := waitOn(producer.Key, false); waits {
						return wait, true
					}
				}
			}
		}
		for _, dependency := range cachekey.CacheKeyDependencies(job) {
			if byKey[dependency] != nil && !kept(dependency) {
				return cacheWait{job: dependency}, true
			}
		}
		return cacheWait{}, false
	}
	// A job waits for what waits names before any other rule applies.
	for key, cause := range waits {
		waitsFor[key] = cacheWait{job: cause, cause: true}
	}
	// Every job is checked, not only those the key movement names: a key
	// may fold an artifact through the producer of an invocation it consumes.
	for changed := true; changed; {
		changed = false
		for _, job := range planned {
			if job == nil || !kept(job.Key()) {
				continue
			}
			if waited, broken := breaks(job); broken {
				waitsFor[job.Key()] = waited
				changed = true
			}
		}
	}

	states := make(map[string]string, len(planned))
	for _, job := range planned {
		if job == nil {
			continue
		}
		key := job.Key()
		switch {
		case !cacheable(job):
			states[key] = cacheNone
		case !kept(key):
			// The job the wait leads to: following the jobs that wait in
			// turn, the first that is the cause itself, or around a cycle of
			// jobs that each wait in turn, the last reached before it closes.
			seen := map[string]bool{key: true}
			wait := waitsFor[key]
			for !wait.cause && !seen[wait.job] {
				next, waits := waitsFor[wait.job]
				if !waits {
					break
				}
				seen[wait.job] = true
				wait = next
			}
			// A wait that leads back to the job itself names what it waits
			// for directly.
			if wait.job == key {
				wait = waitsFor[key]
			}
			// Named as the table lists it: its project, then its task.
			name := wait.job
			if waited := byKey[wait.job]; waited != nil && waited.Project != nil {
				name = waited.Project.Name + " " + displayJobName(waited)
			}
			states[key] = cacheUnknown + ": depends on " + name
		case hits[key]:
			states[key] = cacheHit
		case lookup.failure(job, keys[key]):
			states[key] = cacheFailureHit
		default:
			states[key] = cacheMiss
		}
	}
	return states
}

// cacheWait is what a job that cannot keep its key waits for: job, and
// whether job is the cause itself (it executes, or its restore rewrites what
// the key reads) or waits in turn.
type cacheWait struct {
	job   string
	cause bool
}

// newPreviewCacheManager is newRunCacheManager on a read-only handle of the
// same store: the keys it computes read the same inputs through the same
// resolver, and its lookups write nothing (store.NewReadOnlyLocalStore).
func newPreviewCacheManager(req *Request, ws *workspace.Workspace) *store.CacheManager {
	storeRoot := req.storeRoot.Resolve(req.WorkspaceRoot)
	if req.CacheVerification != nil && req.CacheVerification.StoreRoot != "" {
		storeRoot = req.CacheVerification.StoreRoot
	}
	cache := store.NewCacheManager(store.NewReadOnlyLocalStore(storeRoot))
	if req.VersionSnapshot != nil {
		cache.RecordManagedRoot(ws.Root)
	}
	if req.inputResolver != nil {
		cache.SetInputResolver(req.inputResolver)
	}
	if req.rootShares != nil {
		cache.SetRootShareResolver(req.rootShares)
	}
	return cache
}

// summarizeCacheStates counts the planned jobs by cache state, in the order
// a reader acts on them: what runs, what is served, what waits for a run.
func summarizeCacheStates(planned []*modeljobs.ScheduledJob, states map[string]string) string {
	counts := map[string]int{}
	for _, job := range planned {
		state := states[job.Key()]
		if strings.HasPrefix(state, cacheUnknown) {
			state = cacheUnknown
		}
		counts[state]++
	}
	parts := make([]string, 0, 5)
	for _, state := range []struct{ state, label string }{
		{cacheMiss, "miss"}, {cacheHit, "hit"}, {cacheFailureHit, "failure replayed"},
		{cacheUnknown, "unknown until an upstream task runs"}, {cacheNone, "no cache"},
	} {
		if counts[state.state] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[state.state], state.label))
		}
	}
	return strings.Join(parts, " · ")
}

// planRun is the plan of the run. A run a machine worker may hold keeps the
// units of its plan (planner.PlanWithUnits); a run on a tree where only
// project configurations changed takes the held run's units whose keys hold.
// The plan is the one planner.Plan computes either way.
func planRun(
	req *Request,
	ws *workspace.Workspace,
	selectedProjects []*workspace.Project,
	extensions []*extension.ExtensionDescription,
	disabledJobs, disabledExts []string,
) ([]*modeljobs.ScheduledJob, error) {
	var held *planner.Units
	if req.reload != nil {
		held = req.reload.held.units
	}
	if held == nil && req.hold == nil {
		return planner.Plan(ws, req.Commands, selectedProjects, extensions, req.CommandParams, disabledJobs, disabledExts,
			req.selectionEvidence.changedPaths)
	}
	planned, units, err := planner.PlanWithUnits(held, ws, req.Commands, selectedProjects, extensions, req.CommandParams,
		disabledJobs, disabledExts, req.selectionEvidence.changedPaths)
	if err == nil {
		req.planUnits = units
		if req.reload != nil {
			req.reload.units = units
		}
	}
	return planned, err
}
