package cli

import (
	"context"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/abort"
	"go.putnami.dev/tooling/cli/internal/commands/doctor"
	"go.putnami.dev/tooling/cli/internal/engine"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/telemetry"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// This file is the TERMINAL ADAPTER over engine.Run: it
// translates a parsed command line into an engine.Request, supplies the two
// terminal-only seams (the telemetry observer and the command-scoped flag
// validation), and maps the engine's SessionResult onto a process exit code.
//
// Everything the run itself does — workspace and extension resolution, project
// selection, planning, the production preflight gate, lifecycle hooks, cache
// setup, scheduling, session recording, successful-run markers, profiling,
// opportunistic GC, exit-code derivation — lives in internal/engine.

// drainTelemetry is replaceable by tests so the run path can prove that an
// in-flight telemetry drain never delays command completion.
var drainTelemetry = telemetry.DrainContext

// runJobCommands runs the selected job commands through the engine. A hosted
// run reads the remote cache through hostedCache, and its session adopts
// hostedReporters, which the first-use bootstrap may have started before its
// first repository code. extensions are the dispatch extensions.
func (a *App) runJobCommands(ctx context.Context, parsed *ParsedArgs, cfg *wsproto.Config, wsRoot string, tc *telemetry.Client, interactive bool, hostedCache *engine.HostedRemoteCache, hostedReporters *engine.HostedReporters, extensions ...*extensionmodel.ExtensionDescription) int {
	// A verb typed alone whose declarer names a supervisor runs that
	// supervisor, which starts each member as a run of the verb through the
	// engine.
	if supervisor := supervisorOf(parsed, cfg, extensions); supervisor != nil {
		return a.runVerbSupervisor(ctx, parsed, cfg, wsRoot, supervisor, tc, interactive, extensions,
			os.Stdin, os.Stdout, os.Stderr)
	}
	req := terminalRequest(parsed, cfg, wsRoot, tc, interactive, extensions...)
	// --serve-env - reads the serve steps' environment from the process's
	// stdin, here and not in terminalRequest, which stays a pure mapping of the
	// command line. The document reaches Request.ServeProcessEnv only.
	if parsed.Global.ServeEnv != "" {
		env, err := readServeEnvStdin(os.Stdin)
		if err != nil {
			iox.Fprintf(os.Stderr, "putnami: %v\n", err)
			return engine.ExitUsage
		}
		req.ServeProcessEnv = env
	}
	// A supervised serve run's supervisor stops it and reports the stop, so the
	// first signal prints no interrupt notice on its serve log. A supervisor
	// killed outright stops it too: the run watches it.
	if engine.SupervisedServe(&parsed.Global) {
		abort.Supervise()
		var stopWatch context.CancelFunc
		ctx, stopWatch = abort.WatchSupervisor(ctx)
		defer stopWatch()
	}
	req.HostedRemoteCache = hostedCache
	req.HostedReporters = hostedReporters
	result, _ := engine.New().Run(ctx, req, nil)
	if again, ok := runAgainOnDrift(ctx, parsed, req, wsRoot, result, extensions, ciOrHosted(), os.Getenv("K_SERVICE") != "", engine.New().Run); ok {
		return again
	}
	return result.ExitCode
}

// runAgainOnDrift runs the command line once more when the first run stopped
// only on generated-output drift and refreshesOnDrift allows it.
// The second run is the same terminal request, which Run takes by value: it
// loads the workspace again, so it reads the refreshed contract, and its
// result is the command's. It records no second telemetry session start. ok
// is false when it did not run.
func runAgainOnDrift(ctx context.Context, parsed *ParsedArgs, req engine.Request, wsRoot string, first engine.SessionResult, extensions []*extensionmodel.ExtensionDescription, ci, cloudRun bool, run engineRun) (int, bool) {
	// The output the run rendered also follows PUTNAMI_OUTPUT and the
	// workspace's output setting, as the engine resolves it.
	global := parsed.Global
	engine.ApplyEnvOverrides(&global, req.Config)
	// An auto or text output on Cloud Run (cloudRun: K_SERVICE is set) renders
	// cloud-logging (autoDetectRenderer).
	if (global.Output == "" || global.Output == "text") && cloudRun {
		global.Output = "cloud-logging"
	}
	if ctx.Err() != nil || !refreshesOnDrift(&global, ci) || !runsAgainCommands(extensions, parsed.Commands) {
		return 0, false
	}
	refresh := driftOnlyFailure(first)
	if refresh == nil {
		return 0, false
	}
	if ws, err := workspace.Load(wsRoot); err == nil {
		refresh.clients = boundClients(ws, refresh.outputs, first.Plan)
	}
	reportDriftRefresh(os.Stderr, parsed.Commands, refresh)
	req.Observer = nil
	result, _ := run(ctx, req, nil)
	return result.ExitCode, true
}

// terminalRequest is the whole terminal→engine mapping, in one named place so
// another adapter's mapping can be compared against it rather than against a
// copy, so a claim that two entry paths agree is a claim about the shipping
// mapping and not about a restatement of it.
func terminalRequest(parsed *ParsedArgs, cfg *wsproto.Config, wsRoot string, tc *telemetry.Client, interactive bool, extensions ...*extensionmodel.ExtensionDescription) engine.Request {
	req := engine.Request{
		WorkspaceRoot: wsRoot,
		Config:        cfg,
		Commands:      parsed.Commands,
		Global:        parsed.Global,
		// The params a job sees, and every cache key and run marker derived from
		// them, stay a pure function of the raw job args — with ONE deliberate,
		// named synthesis: applyPublishDryRun below, mirroring the alias
		// adapter's buildExtensionCommandParams. The engine forwards this map,
		// it never rebuilds it.
		CommandParams: buildCommandParams(parsed.RawJobArgs),
		// Lifecycle hooks run for the terminal path only, for the same reason the
		// observer does: a later adapter must opt in deliberately.
		Hooks:                cfg.Hooks,
		Observer:             newSessionObserver(tc, parsed.OriginalArgs, interactive, reportsFirstServe(parsed)),
		ValidateCommandFlags: commandFlagValidator(parsed, os.Stderr),
		CommandParamRenames:  commandParamRenames(parsed),
		// The production doctor gate. Unlike the two seams above it is NOT
		// terminal-only: every adapter wires the same evaluator, because a build
		// that executes jobs must be gated whichever surface asked for it. It is
		// injected only so the engine stops importing internal/commands;
		// a nil gate fails a production run closed.
		Preflight: doctor.DoctorPreflight,
		// A terminal run returns once its result is durable locally; a
		// detached replay delivers its session reporting.
		DetachedReporting: true,
	}
	applyPublishDryRun(&req, parsed, extensions)
	return req
}

// applyPublishDryRun opts `putnami publish --dry-run`, or any command whose
// traits in extensions declare the registry side effect
// (extension.CommandPublishes), out of the plan-only preview so the publish
// jobs execute in their own declared dry-run mode:
// every publisher prints the artifact set it WOULD push (npm, Go module,
// docker) and the published-artifacts summary renders it, so executing is
// strictly more informative than the DAG preview — with zero registry side
// effects. A dry run only reads: each publisher asks its registry whether the
// member already exists at the planned version, and the engine fails the run
// on the answers once every job has ended (publication.MemberProbeReport).
//
// Three deliberate scope decisions:
//   - Exactly the single-command form. A mixed list (`build,publish`) keeps
//     the preview: executing build for real is not what --dry-run promised.
//   - The synthesized param goes INTO cache keys and run-marker keys (no
//     RunMarkerParams override) — the OPPOSITE of the alias adapter's choice,
//     re-derived per adapter: markers key on
//     (commands, params), and a dry-run publish must never satisfy the marker
//     or cache lookup a real publish would have written. The alias keeps its
//     markers clean because its synthesized params would fragment the same
//     logical command; here the fragmentation IS the safety.
//   - A task that never declared a dry-run flag cannot be trusted to
//     interpret the param; the engine excludes side-effecting jobs without
//     the declaration from the plan (dropUndryableSideEffectJobs), so nothing
//     publishes for real under --dry-run.
func applyPublishDryRun(req *engine.Request, parsed *ParsedArgs, extensions []*extensionmodel.ExtensionDescription) {
	if !parsed.Global.DryRun || len(parsed.Commands) != 1 || !extension.CommandPublishes(extensions, parsed.Commands[0]) {
		return
	}
	params := maps.Clone(req.CommandParams)
	params["dry-run"] = true
	req.CommandParams = params
	req.ExecutesUnderDryRun = true
}

// commandFlagValidator returns the command-scoped half of the single
// parse-and-validation pass. It runs inside the engine, after
// extension resolution and before selection, rather than in parseArgs, because
// only extension discovery knows which flags the selected tasks declare.
//
// Three usage errors, all printed to stderr:
//   - a flag two selected tasks declare INCOMPATIBLY cannot be bound at all,
//     so the error names the tasks;
//   - a flag NO selected task declares, and that is neither a CLI global nor a
//     core job flag, is refused, as a built-in command refuses it;
//   - a flag spelled both by its short alias and by its long name binds one
//     param twice, so the error names both spellings.
//
// No check rewrites RawJobArgs. The one rename of commandParams, a short
// alias to its long name, is commandParamRenames'.
func commandFlagValidator(parsed *ParsedArgs, stderr io.Writer) func(*extension.DiscoveryResult, GlobalFlags) error {
	return func(discovered *extension.DiscoveryResult, _ GlobalFlags) error {
		jobMap := extensionmodel.BuildJobMap(discovered.Extensions)
		if err := conflictingTaskFlags(parsed.Commands, jobMap, parsed.RawJobArgs); err != nil {
			printCommandError(stderr, err)
			return err
		}
		// The run consumes the release set when one of its commands does, as
		// the engine decides it (buildReleaseSetOptions).
		consumesReleaseSet := slices.ContainsFunc(parsed.Commands, func(command string) bool {
			return extension.CommandConsumesReleaseSet(discovered.Extensions, command)
		})
		declared := declaredTaskFlags(parsed.Commands, jobMap)
		if err := rejectUndeclaredFlags(strings.Join(parsed.Commands, ","), parsed.RawJobArgs,
			declared, consumesReleaseSet); err != nil {
			printCommandError(stderr, err)
			return err
		}
		if _, err := shortAliasRenames(parsed.RawJobArgs, declared); err != nil {
			printCommandError(stderr, err)
			return err
		}
		return nil
	}
}

// commandParamRenames returns the engine's CommandParamRenames seam for a job
// command: the long name of each short alias of a selected task's flag the
// command line spells, against the same flag surface commandFlagValidator
// validated. The validator has already refused a flag spelled both ways, so
// the error cannot occur here.
func commandParamRenames(parsed *ParsedArgs) func(*extension.DiscoveryResult) map[string]string {
	return func(discovered *extension.DiscoveryResult) map[string]string {
		declared := declaredTaskFlags(parsed.Commands, extensionmodel.BuildJobMap(discovered.Extensions))
		renames, _ := shortAliasRenames(parsed.RawJobArgs, declared)
		return renames
	}
}

// sessionObserver is the terminal adapter's implementation of the engine's
// telemetry seam. It is the ONLY observer in the tree: watch and
// lifecycle adapters pass nil, so routing them through the engine can never
// start reporting sessions from a surface that never reported before (the
// "never send before notice" rule).
//
// TrackSessionEnd deliberately does NOT live here — it stays once per process in
// runTerminalSession, which re-reads persisted consent first.
type sessionObserver struct {
	client      *telemetry.Client
	args        []string
	interactive bool
	// firstServe is whether a readiness claim reports the machine's first
	// serve as a success (reportsFirstServe).
	firstServe bool
}

// newSessionObserver returns the terminal observer, or a nil Observer when there
// is no telemetry client to report to. Returning the interface's nil value (not
// a typed nil) matters: the engine's no-op path is `observer == nil`.
func newSessionObserver(tc *telemetry.Client, args []string, interactive, firstServe bool) engine.Observer {
	if tc == nil {
		return nil
	}
	return &sessionObserver{client: tc, args: args, interactive: interactive, firstServe: firstServe}
}

// reportsFirstServe reports whether a run reports the outcome of the machine's
// first serve: a run of the serve command that executes, so not a --dry-run or
// --plan preview. Its first readiness claim reports a success (ServeReady).
// Its end without one reports a failure (runTerminalSession), except in a
// supervised member run: the supervisor owns the outcome of the whole system,
// so a member that fails reports nothing.
func reportsFirstServe(parsed *ParsedArgs) bool {
	return slices.Contains(parsed.Commands, telemetry.FirstRunServe) && !parsed.Global.DryRun && !parsed.Global.Plan
}

// reportsFirstServeFailure reports whether a run that ends with no readiness
// claim reports the machine's first serve as a failure.
func reportsFirstServeFailure(parsed *ParsedArgs) bool {
	return reportsFirstServe(parsed) && !engine.SupervisedServe(&parsed.Global)
}

// ServeReady reports the machine's first serve as a success, once a serve step
// of this run claimed readiness. A serve keeps running after it is ready, so
// a run that may send earlier events starts sending the success at once.
func (o *sessionObserver) ServeReady(ctx context.Context) {
	if o.firstServe && o.client.ReportFirstRun(telemetry.FirstRun{Command: telemetry.FirstRunServe, Success: true}) {
		startPreviousTelemetryDrain(ctx, o.client.CanDeliver())
	}
}

// RunPlanned records session:start once the plan exists. Earlier exits
// deliberately record only session:end because these plan-dependent counts do
// not exist.
func (o *sessionObserver) RunPlanned(ctx context.Context, plan engine.RunPlan) {
	startPreviousTelemetryDrain(ctx, o.client.DrainsInBackground())
	o.client.TrackSessionStart(telemetry.SessionStart{
		Commands:    plan.Commands,
		Declarers:   plan.Declarers,
		Projects:    plan.Projects,
		Jobs:        plan.Jobs,
		Flags:       telemetryFlagPresence(o.args),
		Interactive: o.interactive,
	})
}

// startPreviousTelemetryDrain starts a best-effort upload of events buffered
// by an earlier run. It is intentionally not joined: the sender has its own
// two-second timeout, and process exit abandons it rather than delaying the
// command's result. The current session flushes locally and is eligible to
// drain on the next run.
func startPreviousTelemetryDrain(ctx context.Context, allowed bool) {
	if !allowed {
		return
	}
	go func() {
		select {
		case <-ctx.Done():
			return
		default:
			drainTelemetry(ctx)
		}
	}()
}

// telemetryFlagPresence reports the allowlisted flags the user gave the CLI.
// Tokens past the passthrough separator are the job's, so they count for none.
func telemetryFlagPresence(args []string) telemetry.FlagPresence {
	var presence telemetry.FlagPresence
	for _, arg := range args[:passthroughCut(args)] {
		flag := strings.SplitN(arg, "=", 2)[0]
		switch flag {
		case "--impacted":
			presence.Impacted = true
		case "--coverage":
			presence.Coverage = true
		case "--output", "--json":
			presence.Output = true
		case "--no-cache":
			presence.NoCache = true
		case "--projects":
			presence.Projects = true
		case "--watch", "-w":
			presence.Watch = true
		}
	}
	return presence
}
