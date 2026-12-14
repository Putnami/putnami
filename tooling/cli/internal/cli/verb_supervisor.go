package cli

import (
	"context"
	"io"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	protocoljob "go.putnami.dev/protocol/job"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/cmderr"
	"go.putnami.dev/tooling/cli/internal/engine"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	"go.putnami.dev/tooling/cli/internal/git"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/planner"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/telemetry"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// A verb may name its supervisor: a command of
// the extension that declares the verb, which runs the verb's invocation. The
// CLI hands it the verb typed alone and runs it once as an interactive
// command, the way it runs an interactive subcommand of a group, with a job
// context that names the projects it supervises. Each member the supervisor
// starts is an ordinary run of the verb with --serve-env, which plans through
// the engine, as does the verb combined with other commands.

// verbSupervisor is the supervisor a command line hands its verb to.
type verbSupervisor struct {
	verb      string
	extension *extensionmodel.ExtensionDescription
	command   string
	job       *extensionmodel.JobDefinition
}

// SupervisorEnv is the variable the launch of a verb's supervisor sets to the
// verb in the supervisor's environment (scheduler.SupervisorEnv).
const SupervisorEnv = scheduler.SupervisorEnv

// supervisorOf returns the supervisor of the command line's verb, or nil when
// the command line plans through the engine: several commands, a supervised
// member run (--serve-env), or a verb whose declarer names no supervisor, or
// whose supervisor the workspace disables. A supervisor that names no command
// of its extension never loads (protocol validation), and is ignored here.
func supervisorOf(parsed *ParsedArgs, cfg *wsproto.Config, extensions []*extensionmodel.ExtensionDescription) *verbSupervisor {
	if len(parsed.Commands) != 1 || parsed.Global.ServeEnv != "" {
		return nil
	}
	verb := parsed.Commands[0]
	owner, command, ok := extensionmodel.MergeVocabulary(extensions, nil).Supervisor(verb)
	if !ok {
		return nil
	}
	ext := extensionmodel.FindExtensionByName(extensions, owner)
	if ext == nil || ext.Jobs[command] == nil {
		return nil
	}
	// A workspace that disables the declaring extension, or the supervisor's
	// command, plans the verb as it would without one.
	if cfg != nil && cfg.Disable != nil &&
		(slices.Contains(cfg.Disable.Extensions, owner) || slices.Contains(cfg.Disable.Jobs, command) ||
			slices.Contains(cfg.Disable.Jobs, owner+":"+command)) {
		return nil
	}
	return &verbSupervisor{verb: verb, extension: ext, command: command, job: ext.Jobs[command]}
}

// flags returns the flag surface of the supervised invocation: the flags of
// every job of the verb, under the supervisor's own, which win a shared name.
func (s *verbSupervisor) flags(extensions []*extensionmodel.ExtensionDescription) map[string]extensionmodel.FlagDefinition {
	flags := map[string]extensionmodel.FlagDefinition{}
	for _, job := range extensionmodel.BuildJobMap(extensions)[s.verb] {
		maps.Copy(flags, job.Flags)
	}
	maps.Copy(flags, s.job.Flags)
	return flags
}

// runVerbSupervisor runs the supervisor of the command line's verb as an
// interactive command, and records the session's telemetry the way an engine
// run of the verb records it.
func (a *App) runVerbSupervisor(
	ctx context.Context,
	parsed *ParsedArgs,
	cfg *wsproto.Config,
	wsRoot string,
	supervisor *verbSupervisor,
	tc *telemetry.Client,
	interactive bool,
	extensions []*extensionmodel.ExtensionDescription,
	stdin io.Reader,
	stdout, stderr io.Writer,
) int {
	verb := supervisor.verb
	flags := supervisor.flags(extensions)
	if refuseSupervisedInvocation(stderr, parsed.Global, verb, supervisor.job.Flags, os.Getenv(SupervisorEnv)) {
		return ExitUsage
	}
	if err := rejectUndeclaredFlags(verb, parsed.RawJobArgs, flags, false); err != nil {
		printCommandError(stderr, err)
		return ExitUsage
	}
	if _, err := shortAliasRenames(parsed.RawJobArgs, flags); err != nil {
		printCommandError(stderr, err)
		return ExitUsage
	}
	engine.ApplyEnvOverrides(&parsed.Global, cfg)
	commandParams := supervisorParams(parsed, flags)

	ws, err := workspace.Load(wsRoot)
	if err != nil {
		iox.Fprintf(stderr, "putnami: load workspace: %v\n", err)
		return ExitError
	}
	if err := refuseMisplacedSelector(verb, parsed.RawJobArgs, flags, projectNamer(ws)); err != nil {
		printCommandError(stderr, err)
		return ExitUsage
	}
	warnings := launchWarnings(ws, parsed.Global.Quiet, stderr)
	if supervisor.extension.Runtime != nil && supervisor.extension.RuntimeExecutable == "" {
		if err := scheduler.SynchronizeExtensionRuntimes(
			ctx, ws, []*extensionmodel.ExtensionDescription{supervisor.extension}, nil); err != nil {
			iox.Fprintf(stderr, "putnami: prepare the %s runtime: %v\n", supervisor.extension.Name, err)
			return ExitError
		}
	}
	sets, selected, err := resolveSupervisedSets(ws, cfg, verb, &parsed.Global, extensions, commandParams)
	if err != nil {
		iox.Fprintf(stderr, "putnami: %v\n", err)
		return exitCodeForError(err)
	}
	invocationDir, err := os.Getwd()
	if err != nil {
		iox.Fprintf(stderr, "putnami: resolve the current directory: %v\n", err)
		return ExitError
	}

	jobDef := *supervisor.job
	jobDef.Flags = flags
	jobDef.Args = append(append([]string{}, jobDef.Args...), parsed.RawJobArgs...)
	mode := protocoljob.SelectionModeAll
	if strings.TrimSpace(parsed.Global.Projects) != "" && parsed.Global.Projects != "*" ||
		parsed.Global.FilterTag != "" || parsed.Global.ExcludeTag != "" || parsed.Global.Exclude != "" {
		mode = protocoljob.SelectionModeProjects
	}
	job := &jobmodel.ScheduledJob{
		Project:           workspaceOnceProject(ws),
		Extension:         supervisor.extension,
		JobDef:            &jobDef,
		Selection:         planner.ResolvedRunSelection(mode, "", "", selected),
		SelectedProjects:  selected,
		InvocationDir:     invocationDir,
		WorkspaceWarnings: warnings,
		Supervisor:        sets,
	}
	// The globals an interactive command reads from its params, as the
	// interactive launch of a group's subcommand hands them over.
	addSupervisorRunParams(commandParams, &parsed.Global)
	for _, name := range negatedGlobalFlagNames(parsed.OriginalArgs, flags) {
		commandParams[name] = false
	}
	if parsed.Global.Projects != "" {
		commandParams["projects"] = parsed.Global.Projects
	}
	if parsed.Global.All {
		commandParams["all"] = true
	}
	// The deployment profile keeps its meaning:
	// the supervisor passes it to the member runs it starts, whose engine
	// applies it, the production preflight included.
	if parsed.Global.EnvProfile != "" {
		commandParams["profile"] = parsed.Global.EnvProfile
	}
	addOutputGlobalParams(commandParams, &parsed.Global)

	versions, tree, err := interactiveCommandVersions(ws, verb, "", func(ws *workspacemodel.Workspace) (cachekey.RunVersions, *git.VersionInfo, error) {
		record := fileindex.OpenRecord(fileindex.RecordPath(wsRoot), fileindex.RecordIdentity())
		restoreRecord, restoreReads := fileindex.UseRecord(record), git.UseHeldReads(record)
		defer func() {
			restoreReads()
			restoreRecord()
			_ = record.Save()
		}()
		return engine.BuildVersionInfo(ws)
	})
	if err != nil {
		iox.Fprintf(stderr, "putnami: %v\n", err)
		return ExitError
	}
	if tc != nil {
		startPreviousTelemetryDrain(ctx, tc.DrainsInBackground())
		tc.TrackSessionStart(telemetry.SessionStart{
			Commands:    parsed.Commands,
			Declarers:   extension.PublicDeclarers(parsed.Commands, extensions),
			Projects:    len(sets.Selected),
			Jobs:        1,
			Flags:       telemetryFlagPresence(parsed.OriginalArgs),
			Interactive: interactive,
		})
	}
	return runInteractiveExtensionCommand(
		ctx, ws, job, verb, commandParams, versions,
		hostRPCBinding{root: wsRoot, config: cfg, extensions: extensions, tree: tree},
		[]string{SupervisorEnv + "=" + verb},
		stdin, stdout, stderr,
	)
}

// supervisorParams are the params of a supervised invocation: those of the
// words before the passthrough separator only. The words after it are the
// supervisor's arguments as typed, which it hands on; read as params they
// would set the supervisor's own flags, so `putnami serve <p> -- --x` would
// turn on an --x the user meant for the jobs.
func supervisorParams(parsed *ParsedArgs, flags map[string]extensionmodel.FlagDefinition) extensionmodel.ParamMap {
	before := *parsed
	before.RawJobArgs = parsed.RawJobArgs[:passthroughCut(parsed.RawJobArgs)]
	return buildExtensionCommandParams(&before, flags)
}

// projectNamer reports whether a word names a project of ws by its name or
// its id.
func projectNamer(ws *workspacemodel.Workspace) func(string) bool {
	return func(word string) bool {
		for _, project := range ws.Projects {
			if project != nil && (project.Name == word || project.ID == word) {
				return true
			}
		}
		return false
	}
}

// addSupervisorRunParams hands the supervisor the globals every member run
// takes: --no-cache, and --fail-on-drift, without which a member run on this
// machine warns on drift and serves (scheduler.DriftWarnsInServe).
func addSupervisorRunParams(commandParams extensionmodel.ParamMap, global *GlobalFlags) {
	if global.NoCache {
		commandParams["no-cache"] = true
	}
	if global.FailOnDrift {
		commandParams["fail-on-drift"] = true
	}
}

// refuseSupervisedInvocation refuses, before anything loads, what a
// supervised invocation cannot honor, and says why on stderr. The preview
// flags follow the interactive rules (refuseUnhonoredPreview): a supervisor has
// no plan to preview, and it learns of a dry run only through a dry-run flag its
// own command declares: supervisorFlags are the supervisor command's flags, not
// those of the verb's jobs, which never run here. inherited is the
// SupervisorEnv value the process inherited.
func refuseSupervisedInvocation(stderr io.Writer, global GlobalFlags, verb string, supervisorFlags map[string]extensionmodel.FlagDefinition, inherited string) bool {
	_, declaresDryRun := supervisorFlags["dry-run"]
	switch {
	case inherited == verb:
		iox.Fprintf(stderr, "putnami: `putnami %s` is refused inside its own supervisor: a member run passes --serve-env\n", verb)
	case global.Impacted:
		iox.Fprintf(stderr, "putnami: --impacted is refused on `putnami %s`: a running system is not a diff; name projects or a tag instead\n", verb)
	case global.Plan:
		iox.Fprintf(stderr, "putnami: --plan is refused on `putnami %s`: its supervisor has no plan to preview\n", verb)
	case global.DryRun && !declaresDryRun:
		iox.Fprintf(stderr, "putnami: --dry-run is refused on `putnami %s`: its supervisor does not declare it, so it would run for real\n", verb)
	default:
		return false
	}
	return true
}

// resolveSupervisedSets resolves the serveable, selected and excluded
// projects of a supervised invocation, and the
// selected projects themselves, ordered by id.
//
//   - Serveable: every project for which the planner plans a step of the verb
//     when the project is named directly, whatever the default tag
//     exclusions.
//   - Selected: with no selector, the projects the verb with --all plans a
//     step for, under the same --tag, --exclude-tag and --exclude, from the
//     whole workspace whatever the current directory; with --projects or a
//     positional, what the selector resolves to under the same flags.
//   - Excluded: the projects --exclude names.
func resolveSupervisedSets(
	ws *workspacemodel.Workspace,
	cfg *wsproto.Config,
	verb string,
	global *GlobalFlags,
	extensions []*extensionmodel.ExtensionDescription,
	commandParams extensionmodel.ParamMap,
) (*protocoljob.Supervisor, []*workspacemodel.Project, error) {
	var disabledJobs, disabledExtensions, defaultExcludeTags []string
	if cfg != nil && cfg.Disable != nil {
		disabledJobs, disabledExtensions, defaultExcludeTags = cfg.Disable.Jobs, cfg.Disable.Extensions, cfg.Disable.Tags
	}
	serveable, err := planner.ProjectsPlanning(ws, verb, ws.Projects, extensions, commandParams, disabledJobs, disabledExtensions)
	if err != nil {
		return nil, nil, err
	}
	serveableIDs := projectIDs(serveable)

	// A selector names projects directly by the engine's rule (directTarget in
	// engine/selection.go): --all and the current-directory spelling "." do
	// not, and no selector reads the whole workspace whatever the current
	// directory.
	selector := strings.TrimSpace(global.Projects)
	direct := !global.All && selector != "" && selector != "."
	if selector == "" {
		selector = "*"
	}
	selected := workspacemodel.FilterProjects(ws, workspacemodel.FilterOptions{
		Projects:           selector,
		FilterTag:          global.FilterTag,
		ExcludeTag:         global.ExcludeTag,
		Exclude:            global.Exclude,
		DefaultExcludeTags: defaultExcludeTags,
		DirectTarget:       direct,
		ScopeIndex:         ws.ScopeIndex,
	})
	// A selection that matches nothing is the engine's usage error, in the
	// engine's words, not an empty system.
	if len(selected) == 0 {
		return nil, nil, cmderr.Usagef("no project matched %s; the workspace resolved %d project(s)",
			engine.DescribeProjectSelection(*global), len(ws.Projects))
	}
	if !direct {
		selected = slices.DeleteFunc(slices.Clone(selected), func(project *workspacemodel.Project) bool {
			_, found := slices.BinarySearch(serveableIDs, project.ID)
			return !found
		})
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].ID < selected[j].ID })
	excludedNames := map[string]bool{}
	for _, name := range strings.Split(global.Exclude, ",") {
		if name = strings.TrimSpace(name); name != "" {
			excludedNames[name] = true
		}
	}
	excluded := []string{}
	for _, project := range ws.Projects {
		if project != nil && (excludedNames[project.Name] || excludedNames[project.ID]) {
			excluded = append(excluded, project.ID)
		}
	}
	sort.Strings(excluded)
	excluded = slices.Compact(excluded)

	return &protocoljob.Supervisor{
		Verb:      verb,
		Serveable: serveableIDs,
		Selected:  projectIDs(selected),
		Excluded:  excluded,
	}, selected, nil
}

// projectIDs returns the ids of projects, sorted and free of duplicates, as
// an empty list rather than nil: an empty set is an answer.
func projectIDs(projects []*workspacemodel.Project) []string {
	ids := []string{}
	for _, project := range projects {
		if project != nil {
			ids = append(ids, project.ID)
		}
	}
	sort.Strings(ids)
	return slices.Compact(ids)
}

// refuseMisplacedSelector refuses a word that a declared boolean flag of the
// supervised invocation would take as its value when the word is no boolean.
// The selector is promoted from the first word only, so `putnami serve --race
// <project>` binds the project to --race and selects nothing, which serves
// the whole workspace; a supervisor that reads its own flags from the params
// would also read a reset or a watch the user never asked for. Words after
// "--" belong to the jobs and are left alone. The refusal names the project
// first only when the word reads as a selector (looksLikeSelector); any other
// word is said to be no boolean.
func refuseMisplacedSelector(verb string, rawArgs []string, flags map[string]extensionmodel.FlagDefinition, isProject func(string) bool) error {
	shorts := shortAliasTargets(flags)
	for i := 0; i < len(rawArgs); i++ {
		arg := rawArgs[i]
		if arg == "--" {
			return nil
		}
		if !takesNextAsValue(rawArgs, i) {
			continue
		}
		name := strings.TrimLeft(arg, "-")
		if long, ok := shorts[name]; ok && !strings.HasPrefix(arg, "--") {
			name = long
		}
		definition, declared := flags[name]
		if !declared || definition.Type != "boolean" {
			continue
		}
		word := rawArgs[i+1]
		if isBooleanWord(word) {
			i++
			continue
		}
		if looksLikeSelector(word, isProject) {
			return cmderr.Usagef("%q follows the switch %s, which takes no such value: write the project first, `putnami %s %s <flags>`, or select it with --projects",
				word, arg, verb, word)
		}
		return cmderr.Usagef("%q is not a boolean for the switch %s (true, false, 1, 0, yes, no, on, off); write %s alone, or %s=<boolean>",
			word, arg, arg, arg)
	}
	return nil
}

// looksLikeSelector reports whether word reads as a project selector: a
// workspace path or an alias (/…, @…, ./…), a wildcard, or the name or id of
// a project.
func looksLikeSelector(word string, isProject func(string) bool) bool {
	if strings.HasPrefix(word, "/") || strings.HasPrefix(word, "@") || strings.HasPrefix(word, "./") ||
		strings.Contains(word, "*") {
		return true
	}
	return isProject != nil && isProject(word)
}

// isBooleanWord reports whether word is a value the job context's params read
// as a boolean (job.Params.Bool).
func isBooleanWord(word string) bool {
	switch word {
	case "true", "1", "yes", "on", "false", "0", "no", "off":
		return true
	}
	return false
}
