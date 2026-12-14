// Package engine owns the job-run lifecycle: one workspace/config snapshot, one
// extension resolution, project selection, planning, the production preflight
// gate, lifecycle hooks, cache setup, scheduling, session recording,
// successful-run markers, profiling, and cleanup.
//
// It is the single composer of a run: the
// terminal CLI, extension aliases, watch, and lifecycle jobs are adapters over
// Engine.Run rather than hand-assembled copies of the same lifecycle. A staged
// migration moved the terminal path, the extension aliases, the workspace
// lifecycle jobs, and watch onto Engine.Run one at a time — which
// leaves exactly one scheduler construction and one planner call in the tree,
// both in this package. Several stages stay exported until a later cleanup
// privatizes them.
//
// Four seams are deliberate and load-bearing:
//
//   - Observer is the telemetry seam. The engine NEVER reports
//     telemetry itself; it hands an observation to an injected observer, and only
//     the terminal adapter supplies one. A nil observer is a total no-op, which is
//     what keeps watch/lifecycle from silently synthesizing user sessions when
//     they route through the engine (the rule: never send before notice).
//     The structural test in this package fails if internal/telemetry is ever
//     imported here.
//   - EventSink is the surface seam: the renderer that receives the run's task
//     events. A nil sink makes the engine build the default renderer for
//     Request.Global, at exactly the point the terminal path built it before.
//   - Request.Stdout is the human-notice seam: every notice the engine itself
//     prints ("No jobs matched", the plan table, the auto-selection line) goes
//     there instead of straight to os.Stdout, so an adapter that owns its
//     stdout, such as `cache verify` or watch, can discard them. seam_test.go
//     fails if a stage reaches for os.Stdout again.
//   - Request.Preflight is the production doctor gate, added as a seam. The
//     engine decides WHEN the gate runs (production
//     profile, real execution, between plan and execute); the adapter supplies
//     WHAT runs — always commands.DoctorPreflight — so this package no longer
//     imports internal/commands at all. It is the one seam where nil is not a
//     no-op: an unwired gate fails a production run closed.
package engine

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	protocolcli "go.putnami.dev/protocol/cli"
	features "go.putnami.dev/protocol/features"
	protocoljob "go.putnami.dev/protocol/job"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	"go.putnami.dev/tooling/cli/internal/git"
	"go.putnami.dev/tooling/cli/internal/hooks"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/inputresolve"
	"go.putnami.dev/tooling/cli/internal/jobs/planner"
	"go.putnami.dev/tooling/cli/internal/jobs/publication"
	"go.putnami.dev/tooling/cli/internal/jobs/remotecache"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/sessionreporter"
	"go.putnami.dev/tooling/cli/internal/specgate"
	"go.putnami.dev/tooling/cli/internal/store"
	"go.putnami.dev/tooling/cli/internal/watch"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// Exit codes. The taxonomy is owned by go.putnami.dev/protocol/cli; these
// package-local names alias the canonical constants so the engine and the CLI
// shell cannot drift apart.
const (
	ExitSuccess        = protocolcli.ExitSuccess
	ExitError          = protocolcli.ExitFailure
	ExitUsage          = protocolcli.ExitUsage
	ExitSignalReceived = protocolcli.ExitSignal
)

// EventSink receives the run's task events. It is exactly the scheduler's
// renderer contract, so an adapter that already owns a renderer (watch) can
// pass its own unchanged. A nil sink makes the engine build the default
// renderer from Request.Global.
type EventSink = scheduler.Renderer

// Observer receives the engine's run-lifecycle observations. It is the
// telemetry SEAM, not telemetry itself: the engine
// hands the observation over and keeps no reporting code of its own.
//
// Only the terminal adapter supplies an observer. Watch and lifecycle adapters
// pass nil, and a nil observer is a total no-op — no allocation, no
// buffer write — so routing a new surface through the engine can never start
// reporting sessions as a side effect. Adding an observer to a non-terminal
// adapter requires a new ADR and an explicit consent review.
//
// It is deliberately NOT a subscriber of the session event stream
// (internal/sessionstream). RunPlanned fires before execute creates the session,
// and for runs that never record one — a --dry-run preview and the outer
// --watch/serve loop — so the stream has no record at this point; and a watch
// loop records one session per rebuild, where a stream subscriber would report
// one session:start per file save, a consent incident.
type Observer interface {
	// RunPlanned is called once, after planning succeeds and the production
	// preflight gate has passed, immediately before execution starts. That is
	// where the terminal path recorded session:start before A3a, so the
	// observation point is unchanged.
	RunPlanned(ctx context.Context, plan RunPlan)
	// ServeReady is called once per run, on the first readiness claim of a
	// serve-workload step of the run or of one of its watch iterations. A run
	// whose steps never claim readiness never calls it.
	ServeReady(ctx context.Context)
}

// RunPlan is what the engine knows about a run at observation time. It
// deliberately carries only the requested commands, the extensions that declare
// them, and counts: flag presence, TTY interactivity, and every other
// CLI-shaped detail belongs to the adapter that owns the observer.
type RunPlan struct {
	Commands []string
	// Declarers maps each command of Commands to the sorted names of the loaded
	// extensions that declare it public. A command that no loaded extension
	// declares public has no entry.
	Declarers map[string][]string
	Projects  int
	Jobs      int
}

// notifyRunPlanned is the only place the engine touches an observer. A nil
// observer allocates nothing and calls nothing.
func notifyRunPlanned(ctx context.Context, observer Observer, plan func() RunPlan) {
	if observer == nil {
		return
	}
	observer.RunPlanned(ctx, plan())
}

// Request describes one run of the job lifecycle.
//
// Global is mutated during the run (project selection resolves --impacted into
// concrete IDs, applyEnvOverrides layers env/config onto the flags), which is
// why Run takes the Request by value: the caller's copy is never touched.
type Request struct {
	// WorkspaceRoot is the resolved workspace root; the engine loads the
	// workspace from it exactly once.
	WorkspaceRoot string
	// Config is the loaded workspace config.
	Config *wsproto.Config
	// Commands are the job commands to run, e.g. ["lint", "test", "build"].
	Commands []string
	// Global are the run-shaping flags.
	Global GlobalFlags
	// CommandParams are the job parameters passed to planning and scheduling.
	// The CLI derives them from the raw job args (buildCommandParams); a param
	// value's Go type is part of every cache key, so the engine only ever
	// forwards this map — it never rebuilds or rewrites it.
	CommandParams map[string]any
	// RunMarkerParams key the persisted successful-run state (last-build SHA and
	// remote run markers). Nil means "same as CommandParams", which is the
	// terminal path. They are a separate field because the extension-alias path
	// synthesizes extra job params (dry-run, output) that must not change the
	// marker key those runs look up.
	RunMarkerParams map[string]any
	// PlanExtension, when non-nil, narrows planning to one extension selected by
	// stable identity. The engine rebinds that identity to the post-before-hook
	// discovery result, then overlays the alias-only inherited flags onto the
	// freshly discovered flat command. This keeps lifecycle hooks authoritative:
	// a hook that updates an extension manifest cannot be bypassed by a stale
	// pre-hook ExtensionDescription captured during CLI dispatch.
	//
	// The extension-alias adapter is the only caller. Name and Command identify
	// the owner and flat command; InheritedFlags carries only group/subcommand
	// layers, so the fresh command's own flags remain the base layer.
	PlanExtension *PlanExtensionSelection
	// PlanExtensions, when non-nil, is the extension set the run PLANS against,
	// replacing the discovered one. Everything else — project selection's remote
	// run-marker lookup and the remote cache provider — still sees the full
	// discovered set, because those resolve a provider rather than dispatch a
	// command.
	//
	// The watch adapter uses this to freeze the extension set selected by the
	// outer run for every iteration. Extension aliases use PlanExtension instead
	// because their owner must be rebound after before-hooks.
	PlanExtensions []*extension.ExtensionDescription
	// WorkspaceLifecycle marks a WORKSPACE LIFECYCLE run — `putnami install`'s
	// workspace-install pass and `putnami upgrade`'s deps-upgrade pass — rather
	// than a user build. It was added when the private composition
	// in internal/commands/deps.go (its own planner call and scheduler, its own
	// dedup filter, no cache, no session) became an adapter over this engine; the
	// lifecycle adapter in internal/cli is the only caller.
	//
	// It changes exactly four things, each of which reproduces what that deleted
	// composition did:
	//
	//  1. The plan is deduplicated to ONE job per extension. A workspace-level job
	//     restores the workspace once per PROVIDER, not once per project, so a
	//     20-project workspace runs one `bun install` and not twenty.
	//  2. Plan-time disable lists are ignored. The old composition planned with
	//     nil disable lists: a workspace that disables a job for its BUILDS must
	//     still get its dependencies installed, and honoring the list here would
	//     silently turn `putnami install` into a no-op.
	//  3. An empty selection or an empty plan ends the run as a success-shaped
	//     no-op (Session stays nil) instead of a usage error, and a contract
	//     mismatch is reported without aborting. A lifecycle run is what REPAIRS
	//     the state those guards describe — telling `putnami install` to "run
	//     `putnami install`" would brick recovery on exactly the workspaces that
	//     need it. The adapter owns the reporting, which is why it also owns
	//     Request.Stdout here.
	//  4. No persisted run state: no session file, no successful-run marker, no
	//     opportunistic cache GC. Installing dependencies is not a build, and a
	//     recorded install session would silently become what `putnami sessions`
	//     reports as the latest run.
	//
	// The build cache stays off through the ordinary flag (Global.NoCache), not
	// through this field: lifecycle jobs are not cacheable work and the adapter
	// states that where every other adapter states it.
	WorkspaceLifecycle bool
	// CacheVerification selects the observation-only cache audit execution
	// policy. The adapter supplies an isolated store, while the engine keeps the
	// ordinary planner, key builder, scheduler, capture, and restore paths. Nil
	// preserves the normal lifecycle exactly.
	CacheVerification *CacheVerificationRequest
	// Portable binds this run to a bound execution request a runner provider
	// delivered (internal/runnerprovider.BoundRequestEnv). It is the typed
	// request decomposition for the EXECUTING side of portable execution:
	// placement resolution is skipped (this engine IS the remote) and the
	// recorded session states the remote placement. For a frozen version 1
	// request the selection stage plans exactly the frozen project ids and the
	// seam before execution refuses a re-planned graph that differs from the
	// expected plan; a version 2 request plans its checkout through the
	// ordinary stages (PortableExecution). Nil preserves the normal lifecycle
	// exactly. Only the bound-request adapter in internal/cli sets it.
	Portable *PortableExecution
	// EphemeralSession records the run's session file as usual but keeps it OUT of
	// the `latest` rotation. Set it when the run is not the user's build.
	//
	// `latest` names the user's last build: `putnami sessions inspect latest`
	// and every `--session latest` reader resolve it. `cache verify` is the
	// caller; session metadata has no origin field, so its audit run must not
	// take that slot.
	EphemeralSession bool
	// DetachedReporting lets the run return before its session reporting
	// delivered: it stops each reporter at its durable checkpoint and starts a
	// detached `sessions replay` for the rest, unless the run is hosted, runs
	// in CI or could not finalize its session. Only the terminal
	// job adapter sets it; every other adapter drains before it returns.
	DetachedReporting bool
	// startReplay starts a detached replay of a session. Nil starts
	// `sessions replay` with this executable; only tests replace it.
	startReplay replayLauncher
	// ExecutesUnderDryRun keeps --dry-run from short-circuiting into the engine's
	// plan-only preview, so the jobs actually run.
	//
	// Two callers, both forwarding the resolved value as a job param for the
	// task to interpret: the extension-alias adapter, when the subcommand's
	// effective flags declare a dry-run flag (buildExtensionCommandParams), and
	// the terminal adapter's `publish --dry-run` (applyPublishDryRun),
	// where dropUndryableSideEffectJobs excludes any side-effecting job that
	// never declared the flag. Previewing instead of running would silently
	// turn `putnami cloud deploy --dry-run` into a no-op. --plan stays the
	// plan-only preview on both paths.
	ExecutesUnderDryRun bool
	// ServeProcessEnv is the process environment of the run's serve-workload
	// steps, as `--serve-env -` read it from stdin: KEY=value entries a
	// supervisor owns (the port, the URLs of the workloads it runs with, a
	// CONFIG_DATA document), which may hold secrets. It is EXECUTION-ONLY: it
	// reaches the processes of the serve-workload steps (serveWorkloadSteps)
	// and nothing else, never a finite step, the job context, a param, a cache
	// key, a run marker, a session record or an output. The engine refuses a
	// run that sets Global.ServeEnv without a serve-workload step, hosted or
	// portable, or whose serve task declares one of the variables itself
	// (refuseInvalidServeEnv).
	ServeProcessEnv []string
	// WarningReport is the report the run's workspace load reports its
	// warnings into: a caller that reported a load of its own passes its
	// report, which writes and keeps each warning once, on the caller's writer.
	// Nil makes a report on stderr, which writes nothing under --quiet. A
	// report belongs to one command and serves one run at a time.
	WarningReport *workspace.WarningReport
	// watchIteration marks this request as ONE iteration of an outer watch/serve
	// loop. It suppresses the serve force-watch rule in execute(): the outer loop
	// already owns the replan policy, and without this marker a serve iteration
	// re-derives serve mode from Commands, re-enables Watch, and re-enters
	// runWatch — infinite recursion printing "[watch] starting..." forever
	// (introduced when routing iterations back through Engine.Run).
	//
	// UNEXPORTED on purpose: it is set only by the engine's own watch loop
	// (watchIterationRequest), never by an adapter, so it does not count against
	// the six-adapter-field cap A6 placed on this struct — a seventh
	// adapter-shaped field still requires typed policy/request decomposition.
	watchIteration bool
	// watchLoop runs the watch loop that runWatch enters. Nil runs
	// watch.RunWatch; only tests replace it, to read the loop's configuration.
	watchLoop func(context.Context, watch.SessionConfig) int
	// preparation accumulates the dependency-preparation stage's phase
	// attribution between the two places the stage runs —
	// phase 1c's command-scoped synchronization and phase 1d's per-provider probe
	// resolutions — and the scheduler, which publishes it on the session.
	//
	// UNEXPORTED for the same reason watchIteration is: it is engine-internal
	// plumbing between two of this package's own phases, not an adapter knob. An
	// adapter that builds a Request gets the attribution for free; nothing it can
	// set changes it.
	preparation *scheduler.PreparationReport
	// orchestration times the engine phases of this run; the scheduler
	// settles the run's orchestration report from it.
	orchestration *scheduler.OrchestrationClock
	// synchronizedExtensions are the extensions phase 1c synchronizes, whose
	// runtime toolchain resolutions the report after the run reads (Run). Nil
	// when the run ended before phase 1c.
	//
	// UNEXPORTED for the same reason preparation is: it is engine-internal
	// plumbing between two of this package's own phases.
	synchronizedExtensions []*extension.ExtensionDescription
	// inputResolver expands the input selectors of the run's tasks through the
	// extensions that list them, for change impact, every cache key, the
	// portable admission and key movement alike. Nil before phase 1d.
	//
	// UNEXPORTED for the same reason preparation is: it is engine-internal
	// plumbing between two of this package's own phases.
	inputResolver *inputresolve.Resolver
	// specGate carries the spec-verification record from the post-session
	// finalizer to execute's session-persistence block.
	//
	// UNEXPORTED for the same reason preparation is: it is engine-internal
	// plumbing between two of this package's own phases, and nothing an adapter
	// can set changes what the gate decided.
	specGate *specGateOutcome
	// selection is the run's RESOLVED project selection, written by the
	// selection stage and stamped onto every planned node so each job's context
	// document reports how this invocation chose its scope.
	//
	// UNEXPORTED for the same reason preparation is: it is engine-internal
	// plumbing between two of this package's own phases. An adapter supplies the
	// selection FLAGS through Global and gets the resolved answer for free;
	// nothing it can set overrides what selection actually resolved.
	selection *protocoljob.Selection
	// sessionRecorder forwards the session records a finalizer emits after
	// the session to the run's session event handler, which execution binds
	// before the scheduler starts. Unexported for the same reason preparation
	// is.
	sessionRecorder *lateSessionRecorder
	// confirmsReleaseSetHead is set when the run's release set builds no
	// member: none changed, or every changed one is reused from another
	// channel. The finalizer still releases the set. planning reads it to
	// accept an empty plan, which is then the session's complete answer.
	//
	// UNEXPORTED for the same reason preparation is: it is engine-internal
	// plumbing between two of this package's own phases.
	confirmsReleaseSetHead bool
	// runnerProvider is the reserved runner provider placement resolution found
	// at the run's only extension discovery, or nil when placement is local or
	// no extension declares the command. The seam between the final plan and
	// execution reads it; nothing else does, and it never reaches a key.
	//
	// UNEXPORTED for the same reason preparation is: it is engine-internal
	// plumbing between two of this package's own phases.
	runnerProvider *extension.ResolvedProvider
	// selectionEvidence is what the selection stage learned beyond the resolved
	// selection: requested mode, measured changed paths, printed notices. The
	// portable projection freezes it; nothing else reads it.
	//
	// UNEXPORTED for the same reason selection is.
	selectionEvidence selectionEvidence
	// noCacheProjects is the RESOLVED id set of --no-cache-projects: the
	// projects whose tasks refuse cache reuse while the rest of the run keeps
	// it. The selection stage writes it, because that is where the
	// workspace, the shared selector parser, and the usage-error exit already
	// live; execute hands it to the scheduler.
	//
	// UNEXPORTED for the same reason selection is: it is engine-internal
	// plumbing between two of this package's own phases. An adapter supplies
	// the selector through Global.NoCacheProjects and gets the resolved answer
	// for free.
	noCacheProjects map[string]bool
	// processCapabilityAuthorization is derived inside Engine.Run from the final
	// planned DAG and an in-memory runner contract. It is never adapter input,
	// manifest data, plan output, or session data.
	processCapabilityAuthorization *scheduler.ProcessCapabilityAuthorization
	// internalJobs carries framework-owned in-process runners for visible DAG
	// nodes added by this engine run. It is populated only after the final plan
	// is known and never exposed to adapters or manifests.
	internalJobs map[string]scheduler.InternalJobRunner
	// HostedRemoteCache is the remote cache a hosted run reads through when
	// its adapter shares one with the first-use bootstrap, which starts its
	// provider before the implicit install's first repository code. Nil gives
	// the run one of its own. The adapter closes it.
	HostedRemoteCache *HostedRemoteCache
	// HostedReporters are the reporters a hosted run hands the run credential
	// when its adapter shares them with the first-use bootstrap, which starts
	// them before the implicit install's first repository code. Nil gives the
	// run its own, started before its first hook. The adapter closes them.
	HostedReporters *HostedReporters
	// hostedRemote is the remote cache whose provider a hosted run started
	// before its first hook (HostedRemoteCache.Start), or nil. Every stage of
	// the run that reads the remote cache reads it through this one; execute
	// sets it to the cache the session runs with (hostedRunRemoteCache).
	hostedRemote *remotecache.RemoteCache
	// runRemote is the remote cache of a run that is not hosted, loaded at
	// most once (remotecache.RunRemoteCache), so the bare selection's
	// run-marker lookup and execute read it through one provider. Engine.Run
	// creates it and closes it; nil gives each stage its own.
	runRemote *remotecache.RunRemoteCache
	// executionRemote is the remote cache the session's scheduler runs with,
	// hosted or not, or nil; sessionRemoteCache sets it before the scheduler
	// starts. The spec gate's observation recovery reads it at gate time
	// (Request.executionRemoteEntries).
	executionRemote *remotecache.RemoteCache
	// Hooks are the workspace lifecycle hooks to run around the lifecycle. Nil
	// runs none: only the terminal adapter passes them today, for the same
	// reason Observer is injected.
	Hooks *wsproto.HooksConfig
	// Observer receives run observations. Nil is a total no-op.
	Observer Observer
	// Preflight is the production doctor gate the engine runs between plan and
	// execute, injected by the command layer.
	//
	// Unlike Observer and Hooks, nil is NOT a no-op: it fails the run closed
	// under the production profile and is ignored under every other one. See
	// PreflightGate.
	Preflight PreflightGate
	// ValidateCommandFlags, when non-nil, runs after extension resolution and
	// before project selection. It is the command-scoped half of the CLI's single
	// parse-and-validation pass, which cannot run any earlier
	// because only the resolved extensions know which flags the selected tasks
	// declare. A non-nil error aborts the run before selection; the callback owns
	// its own reporting.
	//
	// It receives the RESOLVED flags — env and config overrides already layered
	// on — because whether its deprecation notices print at all depends on the
	// resolved Quiet.
	ValidateCommandFlags func(*extension.DiscoveryResult, GlobalFlags) error
	// CommandParamRenames, when non-nil, runs right after ValidateCommandFlags
	// and answers which CommandParams keys move to another name.
	// It is where the CLI moves a param a flag's short alias spelled to the
	// flag's long name, which only the resolved extensions declare. Every later
	// stage, the cache keys and the run markers included, reads the renamed
	// params. A watch iteration leaves it nil: it forwards the outer run's
	// renamed params.
	CommandParamRenames func(*extension.DiscoveryResult) map[string]string
	// VersionSnapshot is the git-derived version state captured before any in-run
	// tree mutation. Nil makes the engine capture it itself at the start
	// of Run, before hooks — which is what the terminal path did.
	VersionSnapshot *git.VersionInfo
	// snapshotCaptured says Run read VersionSnapshot itself, from Git or from
	// a machine worker's held run (versionSnapshot), rather than take the
	// adapter's.
	snapshotCaptured bool
	// heldFinalizers is what the held run's finalizers did, for a run a
	// machine worker answers from it (answerHeld); answeredFinalizers replays
	// it when the scheduler answers the plan from the held record
	// (scheduler.SchedulerConfig.FinalizeAnswered), and finalizersReplayed
	// says it did.
	heldFinalizers     *heldFinalizers
	answeredFinalizers func(map[string]*scheduler.JobResult)
	finalizersReplayed bool
	// runStart is the tree state workspace.CaptureRunStart recorded for this run: the
	// uncommitted paths before the process wrote anything. Nil when none was
	// recorded.
	runStart []string
	// selectionCtx is the run's context while selection runs, so the runtime
	// comparison of an impacted selection stops with the run. Nil
	// outside Engine.lifecycle.
	selectionCtx context.Context
	// versions is resolved during serial planning and then read by execution
	// and evidence recovery. Each run, including a watch iteration, owns it.
	versions cachekey.RunVersions
	// versionsErr is why versions could not read a line from git, or nil. The
	// run proceeds either way (scheduler.BuildRunVersions); --debug prints it, so a
	// 0.0.0 stamp can be told apart from a line that is really untagged.
	versionsErr error
	// storeRoot is the run's store root, resolved once: the cache manager, the
	// store budget and every job's shared OCI layer cache read it. Engine.Run
	// resets it on each run.
	storeRoot *store.RunStoreRoot
	// ancestry is the bound commit's ancestry, read before the first hook by a
	// run that may publish (runAncestry), nil for every other run.
	//
	// UNEXPORTED for the same reason preparation is: Engine.Run reads it
	// itself, and nothing an adapter can set replaces it.
	ancestry *ancestrySnapshot
	// workspaceWarnings is the report of the warnings the run's workspace load
	// found: every result envelope the run writes carries them in
	// workspaceWarnings, under --quiet too, and the run returns them on
	// SessionResult.WorkspaceWarnings. Nil until the run loads the workspace.
	// The load sets it to WarningReport when the caller passes one.
	//
	// UNEXPORTED for the same reason preparation is: the engine sets it when
	// it loads the workspace.
	workspaceWarnings *workspace.WarningReport
	// latestWarnings holds the report of the latest workspace load of a watch
	// session. The session builds its renderer once, from the outer run: its
	// --output=json envelope reads the report of the iteration that ends, so a
	// warning the user fixed during the session leaves the next envelope. Nil
	// outside a watch session.
	//
	// UNEXPORTED for the same reason preparation is: the watch session sets it,
	// and nothing an adapter can set replaces it.
	latestWarnings *atomic.Pointer[workspace.WarningReport]
	// hold is what this run leaves the machine worker it runs in to hold: armed
	// before phase 1 when a later identical run could be answered from what
	// phases 1 to 3 compute, then completed or dropped at phase 4
	// (held_run.go). Nil outside a worker.
	//
	// UNEXPORTED for the same reason preparation is: the engine arms it, and
	// nothing an adapter can set replaces it.
	hold *heldRun
	// reload is, on a tree where only project configurations changed since
	// the run a machine worker holds, what the held run computed and the
	// workspace with those configurations read again (held_reload.go): phase
	// 1 takes them, and phase 3 plans from the held run's units. Nil
	// otherwise.
	reload *reloadedRun
	// planUnits are the units phase 3's plan used, which the hold keeps for a
	// later run on a changed tree. Nil when the run may not be held.
	planUnits *planner.Units
	// probeSnapshot is the snapshot of the probe's metadata inputs phase 1d
	// synchronized, empty when no provider binds: what a held run's phases
	// read of the worktree through the probe (heldRun.answersChanged).
	probeSnapshot *workspace.Snapshot
	// settling says the run is a machine worker's settling run (HeldSettling):
	// Run sets it before anything else.
	settling bool
	// Stdout receives the notices the ENGINE itself prints on the human stdout
	// stream: "No impacted projects found", "No projects matched", "No jobs
	// matched", the --plan table, the auto-selection line, and a blocked
	// production preflight's structured envelope. Nil means os.Stdout, which is
	// every terminal-shaped adapter.
	//
	// It exists for an adapter that owns its stdout: `cache verify` prints its
	// own document there, so a stray "Nothing to do." line would corrupt it.
	// Job output does NOT come through here — that is the EventSink seam.
	// Diagnostics on stderr are untouched: stderr is not a protocol channel for
	// any adapter.
	Stdout io.Writer
	// ErrorOut receives the one-line report of an error Run also returns: a
	// refused command, a hosted provider only a path extension declares, a
	// failed hook. Run reports every such error here, and returns it. Nil
	// means os.Stderr, which suits an adapter that discards the returned
	// error. An adapter that reports the returned error itself passes
	// io.Discard, so the error reaches the user once; an adapter that
	// propagates the error and leaves this nil reports it twice.
	// An error Run does not return, such as a second hook failure, always
	// goes to stderr.
	// Every other diagnostic stays on os.Stderr. Run fills a nil value in
	// before any write, so a helper called outside Run needs a writer.
	ErrorOut io.Writer
	// stageOut receives the diagnostics of the planning stages: os.Stderr,
	// which lifecycle tees into the cause of the stage that runs, so a stop
	// before execution reports what the stage wrote (stopBeforeExecution).
	stageOut io.Writer
}

// CacheVerificationRequest contains the one execution override the verifier
// needs. StoreRoot is a temporary, command-owned namespace; it never changes a
// key, only where the existing key is looked up and published.
type CacheVerificationRequest struct {
	StoreRoot string
}

// PlanExtensionSelection identifies one extension-owned command without
// retaining a pre-hook extension description.
type PlanExtensionSelection struct {
	Name           string
	Command        string
	InheritedFlags map[string]extension.FlagDefinition
}

// stdout returns the run's human-notice stream. It is the ONLY place the engine
// resolves a default stdout, so an adapter that supplies one cannot be bypassed
// by a stage that reaches for os.Stdout directly.
func (r *Request) stdout() io.Writer {
	out := r.Stdout
	if out == nil {
		out = os.Stdout
	}
	// What phases 1 to 3 print here, a worker prints again when it answers a
	// later identical run without them (Request.hold).
	return r.hold.notices(out, false)
}

// runMarkerParams returns the params that key persisted successful-run state.
func (r *Request) runMarkerParams() map[string]any {
	if r.RunMarkerParams != nil {
		return r.RunMarkerParams
	}
	return r.CommandParams
}

// planExtensions returns the extension set the run plans against. A stable
// single-extension selection is rebound to the current discovery result first;
// a frozen set supplied by watch comes next; otherwise every extension is used.
func (r *Request) planExtensions(discovered *extension.DiscoveryResult) []*extension.ExtensionDescription {
	if selection := r.PlanExtension; selection != nil {
		fresh := extension.FindExtensionByName(discovered.Extensions, selection.Name)
		if fresh == nil {
			return nil
		}
		job := fresh.Jobs[selection.Command]
		if job == nil || len(selection.InheritedFlags) == 0 {
			return []*extension.ExtensionDescription{fresh}
		}

		jobCopy := *job
		jobCopy.Flags = extension.MergeFlagLayers(job.Flags, selection.InheritedFlags)

		extensionCopy := *fresh
		extensionCopy.Jobs = make(map[string]*extension.JobDefinition, len(fresh.Jobs))
		maps.Copy(extensionCopy.Jobs, fresh.Jobs)
		extensionCopy.Jobs[selection.Command] = &jobCopy
		return []*extension.ExtensionDescription{&extensionCopy}
	}
	if r.PlanExtensions != nil {
		return r.PlanExtensions
	}
	return discovered.Extensions
}

// previewsOnly reports whether --dry-run means "print the plan and stop" for
// this run. It does unless the adapter forwards --dry-run as a task parameter
// the extension itself interprets, so the jobs have to execute (see
// Request.ExecutesUnderDryRun). Every stage that asks "does
// this run actually execute?" reads this, not Global.DryRun.
func (r *Request) previewsOnly() bool {
	return r.Global.DryRun && !r.ExecutesUnderDryRun
}

// SessionResult is what a run produced.
type SessionResult struct {
	// ExitCode is the process exit code for the run. It is always authoritative,
	// including when Run returns a nil error (a failed build is a result, not an
	// engine error).
	ExitCode int
	// Session is the canonical reduction of the run, or nil when no scheduler ran
	// (--plan, --dry-run, watch mode, an aborted-before-execution stage).
	Session *scheduler.SessionResult
	// Results are the raw job results, keyed by job key. Nil when nothing ran.
	Results map[string]*scheduler.JobResult
	// Plan is the scheduled plan, or nil when planning did not complete.
	Plan []*scheduler.ScheduledJob
	// Projects are the selected projects, or nil when selection did not complete.
	Projects []*workspace.Project
	// WorkspaceWarnings are every warning the run's report holds, in order:
	// those the caller's Request.WarningReport already held, then the new ones
	// of the run's workspace load. Nil when there are none, or when the run
	// ended before it loaded the workspace. The run's report already wrote
	// them: a command that writes its own result envelope carries them in
	// workspaceWarnings.
	WorkspaceWarnings []workspace.Warning
	// ancestry is the snapshot the run read before its first hook, or nil
	// (Request.ancestry).
	ancestry *ancestrySnapshot
}

// Engine runs the job lifecycle. It is stateless today; the type exists so
// adapters depend on a value they can substitute in tests rather than on
// package-level functions.
type Engine struct{}

// New returns an Engine.
func New() *Engine { return &Engine{} }

// Run executes one job-command lifecycle: version stamp, before hooks,
// workspace + extension resolution, command-flag validation, project selection,
// planning, production preflight, observation, execution, after hooks.
//
// SessionResult.ExitCode is always the process exit code. The error is non-nil
// only for the stages that own an error value (the command-flag validation
// callback and lifecycle hooks); every other failure is already reported on the
// terminal streams and carried by ExitCode. Adapters that need richer errors get
// them when they migrate (A3b/A4/A5a/A5b).
func (e *Engine) Run(ctx context.Context, request Request, sink EventSink) (SessionResult, error) {
	ctx = sessionreporter.Capture(ctx)
	// App.Run captures before its pre-discovery/bootstrap work. Capture again at
	// this public engine boundary for tests/adapters that invoke it directly,
	// before version discovery or repository lifecycle hooks can spawn.
	ctx = scheduler.CaptureProcessCapabilities(ctx)
	req := &request
	// The run's orchestration report counts from here: the processes the
	// version snapshot, the hooks and the providers start are the run's too.
	req.orchestration = scheduler.NewOrchestrationClock()
	// The toolchain probe answers kept in memory last for this run alone: a
	// later run in the same process reads the records the probes left, or
	// probes again.
	toolchain.ForgetProbeAnswers()
	req.versions, req.versionsErr = nil, nil
	req.storeRoot = &store.RunStoreRoot{}
	// A machine worker's settling run records no session, reports nothing,
	// asks no remote cache, publishes no run marker and runs no hook, and its
	// scheduler executes no task (HeldSettling, scheduler.Settling).
	heldRuns.Lock()
	settling, isSettling := heldRuns.memory.(HeldSettling)
	heldRuns.Unlock()
	req.settling = isSettling && req.WorkspaceRoot != "" && settling.Settling(req.WorkspaceRoot)
	if req.ErrorOut == nil {
		req.ErrorOut = os.Stderr
	}
	if req.stageOut == nil {
		req.stageOut = os.Stderr
	}
	// A version 2 bound request names the selection this engine resolves; it
	// binds onto the selection flags before any stage reads them.
	req.Portable.bindSelection(&req.Global)

	// The version stamp reflects the tree as the user left it, so it is captured
	// BEFORE the before-hooks and any codegen job runs. Computing it afterwards
	// would fold putnami-driven, in-run tree changes into a false "-<dirtyhash>"
	// suffix on an otherwise clean checkout.
	// A run PUTNAMI_SOURCE_REVISION binds to a commit whose version cannot be
	// read fails here, before any hook or job, instead of running with no
	// version (captureVersionSnapshot explains why).
	// A machine worker may answer it from the held run (versionSnapshot).
	// The run's file index and input record are opened before it reads the
	// version snapshot: the Git reads the record holds are answered from it. The release baselines a run read are answered
	// to the next run while the commits they name hold, from the input record's release-baseline table. Both are saved
	// once the run, its after hooks included, returned.
	if req.WorkspaceRoot != "" {
		// The workspace snapshot and the input hashes read a file's digest through
		// the workspace's file index (internal/fileindex): a file whose stat it
		// recorded is not read again. The configuration loaders take a file's
		// bytes from it the same way. What the run recorded is saved at its end. A
		// run that only plans (`--plan`, a preview-only `--dry-run`) reads the
		// index and writes nothing.
		open := fileindex.Open
		if req.Global.Plan || req.previewsOnly() {
			open = fileindex.OpenReadOnly
		}
		index := open(fileindex.Path(req.WorkspaceRoot), fileindex.ExecutableIdentity())
		// The configuration this process read before the run, through the
		// read-only index the CLI opens at its start, is recorded by the run's.
		index.Adopt(fileindex.Current())
		restoreIndex := fileindex.Use(index)
		restoreConfigReader := wsproto.UseConfigReader(fileindex.ReadFile)
		// The input digests of cache keys are answered from the workspace's
		// input record while their witnesses hold, under
		// the same rule: a run that only plans reads it and writes nothing.
		var record *fileindex.Record
		if req.Global.Plan || req.previewsOnly() {
			record = fileindex.OpenRecordReadOnly(fileindex.RecordPath(req.WorkspaceRoot), fileindex.RecordIdentity(), time.Now().UnixNano())
		} else {
			record = fileindex.OpenRecord(fileindex.RecordPath(req.WorkspaceRoot), fileindex.RecordIdentity())
		}
		// A record whose sampled answer differed from a collection is
		// discarded: the run's result carries it from then on, and the run
		// writes it once, after it rendered.
		record.OnDiscard(func(reason string) {
			req.workspaceWarnings.Keep(workspace.Warning{
				Code:    "cache.input_record_discarded",
				Message: reason + "; the input record is discarded and every input digest is collected",
			})
		})
		// A machine worker checks a sampled answer once the run that used it
		// returned; one that differed discarded the record then, and the
		// next run, which starts from the empty record, says so.
		// A settling run leaves that notice to the next run the user makes.
		reason := ""
		if !req.settling {
			reason = fileindex.TakeDeferredDiscard(fileindex.RecordPath(req.WorkspaceRoot))
		}
		if reason != "" {
			req.workspaceWarnings.Keep(workspace.Warning{
				Code:    "cache.input_record_discarded",
				Message: reason + "; the input record was discarded once the previous run returned, and every input digest is collected",
			})
		}
		restoreRecord := fileindex.UseRecord(record)
		restoreReads := git.UseHeldReads(record)
		defer func() {
			restoreReads()
			restoreRecord()
			restoreConfigReader()
			restoreIndex()
			// A worker that reports what a run read is told what the file
			// index answered and read (heldReading).
			heldRuns.Lock()
			reading, _ := heldRuns.memory.(heldReading)
			heldRuns.Unlock()
			if reading != nil && req.WorkspaceRoot != "" {
				reading.FileReads(req.WorkspaceRoot, int(index.Hits()), int(index.Reads()))
			}
			if req.Global.Debug {
				iox.Fprintf(os.Stderr, "[debug] file index: %d digests answered, %d files read\n", index.Hits(), index.Reads())
				iox.Fprintf(os.Stderr, "[debug] input record: %d values answered, %d computed\n", record.Answered(), record.Computed())
			}
			if err := index.Save(); err != nil && req.Global.Debug {
				iox.Fprintf(os.Stderr, "[debug] file index: %v\n", err)
			}
			if err := record.Save(); err != nil && req.Global.Debug {
				iox.Fprintf(os.Stderr, "[debug] input record: %v\n", err)
			}
			req.workspaceWarnings.Flush()
		}()
	}
	if req.VersionSnapshot == nil {
		snapshot, err := versionSnapshot(req)
		if err != nil {
			iox.Fprintf(req.ErrorOut, "putnami: %v\n", err)
			return SessionResult{ExitCode: ExitError}, err
		}
		req.VersionSnapshot, req.snapshotCaptured = snapshot, true
	}
	// A command whose jobs declare side effects, such as a publish or a
	// deploy, states which commit it ships. Where Git does not manage the
	// workspace root there is none, so a run that executes stops here, before
	// any hook, job or remote call. A selected command whose extension is not
	// installed is reported instead (reportRepositoryRefusal).
	if discovered, err := requireRepository(req); err != nil {
		return SessionResult{ExitCode: ExitError}, reportRepositoryRefusal(req, discovered, err)
	}

	// A run that may publish reads its bound commit's ancestry here, before
	// the first hook runs repository code that could rewrite refs or replace
	// objects (ancestrySnapshot). The snapshot an adapter read at process
	// start for the same workspace, before its bootstrap or install ran any
	// repository code, is that read (runAncestry).
	req.ancestry = runAncestry(ctx, req)

	// An --impacted selection leaves out the files this run writes before it
	// selects. The adapter recorded the tree before its first-use bootstrap;
	// a caller that did not is recorded here, before the first hook.
	ctx = workspace.CaptureRunStart(ctx, req.WorkspaceRoot, req.Global.Impacted)
	req.runStart = workspace.RunStartFrom(ctx)

	// Hook verbosity is resolved once, here, from the flags as parsed. The run
	// stages layer env/config overrides onto Global later (applyEnvOverrides);
	// re-reading it for the after-hooks would make a PUTNAMI_VERBOSE run print
	// hook output for one half of the pair and not the other.
	verbose := req.Global.Verbose || req.Global.Debug

	// A hosted run starts its cache provider before the first hook, because
	// no process that starts after repository code receives the run
	// credential. The first-use bootstrap may have started it already, before
	// the implicit install's first repository code: the run then reads the
	// remote cache through that provider and starts none.
	hosted := req.HostedRemoteCache
	if hosted == nil {
		hosted = &HostedRemoteCache{}
		defer hosted.Close()
	}
	hostedRemote, err := hosted.Start(ctx, req)
	if err != nil {
		iox.Fprintf(req.ErrorOut, "putnami: %v\n", err)
		return SessionResult{ExitCode: protocolcli.ExitCodeForError(err)}, err
	}
	req.hostedRemote = hostedRemote
	req.runRemote = &remotecache.RunRemoteCache{}
	defer req.runRemote.Close()
	// Its reporters start before the first hook too, so that each can hold
	// the run credential; the session's reporting adopts them.
	if req.HostedReporters == nil {
		req.HostedReporters = &HostedReporters{}
		defer req.HostedReporters.Close()
	}
	req.HostedReporters.Start(ctx, req)

	if req.settling && hooksConfigured(req.Hooks, req.Commands) {
		// A settling run runs no hook: one configured since the run it
		// settles refuses it, and the worker records why.
		if refused, ok := settling.(interface{ Refused(root, reason string) }); ok {
			refused.Refused(req.WorkspaceRoot, "the settling run would run a hook")
		}
		return SessionResult{ExitCode: ExitError}, nil
	}
	if err := runBeforeHooks(ctx, req, verbose); err != nil {
		return SessionResult{ExitCode: ExitError}, err
	}
	// The hooks are repository code: a stat the record took before them may
	// have moved.
	fileindex.CurrentRecord().ForgetAll()

	result, runErr := e.run(ctx, req, sink)
	// Every return path of the run, after the workspace load or before it,
	// carries what the load reported.
	result.WorkspaceWarnings = req.workspaceWarnings.Warnings()
	// A workspace-install run starts without a pinned toolchain it may install
	// itself, so runtime synchronization logs that at debug level only. Once
	// the run ended, however it ended, say whether the toolchain is there: a
	// run that plans no job installs nothing, and its warning must not be
	// lost. The report reads the extensions synchronization resolved and those
	// the plan's jobs carry, which differ when the run plans a copy of one
	// (Request.PlanExtension). A run that ended before synchronization has
	// nothing to report.
	if req.synchronizedExtensions != nil {
		toolchain.ReportProvisionedRuntimeToolchains(ctx, req.WorkspaceRoot, req.synchronizedExtensions, result.Plan, req.Commands)
	}

	// After hooks run even if jobs failed.
	// The first after-hook error is the one Run returns, unless the run already
	// failed: then no hook error is returned and each one is reported on stderr.
	hookOut := req.ErrorOut
	if runErr != nil {
		hookOut = os.Stderr
	}
	code, hookErr := runAfterHooks(ctx, req, verbose, result.ExitCode, hookOut)
	result.ExitCode, result.ancestry = code, req.ancestry
	if runErr == nil {
		runErr = hookErr
	}
	return result, runErr
}

// lifecycle is the run proper, between the before and after hooks: phases
// 1 to 3 compute what phase 4 executes. A machine worker may answer a run
// without it (run).
func (e *Engine) lifecycle(ctx context.Context, req *Request, sink EventSink) (SessionResult, error) {
	// Each phase below records its wall on the run's orchestration report.
	clock := req.orchestration
	phaseStarted := time.Now()
	// Phase 1: load the workspace and resolve extensions — once per run.
	ws, discovered, code, err := loadRunWorkspace(req)
	if code != ExitSuccess {
		return SessionResult{ExitCode: code}, err
	}
	// cause holds what the planning stage that runs wrote to stderr, and is
	// emptied before each stage, so a stop reports its own stage's words.
	var cause bytes.Buffer
	req.stageOut = io.MultiWriter(req.stageOut, &cause)
	// The dependency fetch of a hosted install sees only the extensions
	// installed from the artifact store: no path extension starts beside the
	// job credential.
	discovered = scheduler.CredentialedFetchView(ctx, req.WorkspaceRoot, discovered)
	extensions := discovered.Extensions

	// Phase 1b: the command-scoped half of the single parse-and-validation pass.
	if req.ValidateCommandFlags != nil {
		if err := req.ValidateCommandFlags(discovered, req.Global); err != nil {
			return e.stopBeforeExecution(ctx, req, ws, discovered, nil, nil, sink,
				nil, protocolcli.ExitCodeForError(err), err.Error()), err
		}
	}
	// The renamed params are a new map: an adapter's own map stays as it was.
	if req.CommandParamRenames != nil {
		if renames := req.CommandParamRenames(discovered); len(renames) > 0 {
			params := maps.Clone(req.CommandParams)
			for from, to := range renames {
				if value, ok := req.CommandParams[from]; ok {
					delete(params, from)
					params[to] = value
				}
			}
			req.CommandParams = params
		}
	}

	// Phase 1b': the committed verification policy (options.sdd.verification)
	// is validated for the whole workspace before anything executes. The policy
	// decides whether a run may fail, so an unknown domain or value anywhere is
	// an invalid-config stop, never a silent fallback (no runtime weakener
	// exists, which makes the committed spelling the only one).
	if err := specgate.ValidatePolicy(ws); err != nil {
		iox.Fprintf(req.ErrorOut, "putnami: %v\n", err)
		return e.stopBeforeExecution(ctx, req, ws, discovered, nil, nil, sink,
			nil, protocolcli.ExitCodeForError(err), "putnami: "+err.Error()), err
	}

	// Phase 1c: synchronize extension runtimes before project selection,
	// planning, scheduler setup, and every task-scoped timeout. This is the
	// generic extension-resolution boundary: job invocation only consumes the
	// resolved executable and never owns preparation.
	//
	// Independent extension runtimes synchronize CONCURRENTLY inside the stage
	// and the stage reports where its time went; the
	// report is created here so phase 1d's probe-driven resolutions land in the
	// same accounting, and is handed to the scheduler in phase 4 to publish.
	//
	// The toolchain report after the run reads the extensions synchronized
	// here (Request.synchronizedExtensions), including after a failed
	// synchronization.
	//
	// The path-extension fetch of a hosted install plans only the extensions
	// the dependency fetch left out.
	planningExtensions := scheduler.PathExtensionFetchPlan(ctx, req.WorkspaceRoot, req.planExtensions(discovered))
	req.preparation, req.synchronizedExtensions = &scheduler.PreparationReport{}, planningExtensions
	clock.Phase(protocolcli.OrchestrationPhaseWorkspaceLoad, phaseStarted)
	phaseStarted = time.Now()
	if req.reload != nil {
		// The held run synchronized these runtimes, and no changed path is
		// an extension's source: they are the ones it planned with.
		planningExtensions = req.reload.held.run.extensions
		req.synchronizedExtensions = planningExtensions
	} else {
		err = scheduler.SynchronizeExtensionRuntimesForCommands(ctx, ws, planningExtensions, req.Commands, req.preparation)
	}
	clock.Phase(protocolcli.OrchestrationPhaseRuntimeSync, phaseStarted)
	if err != nil {
		iox.Fprintf(os.Stderr, "putnami: synchronize extension runtimes: %v\n", err)
		return e.stopBeforeExecution(ctx, req, ws, discovered, nil, nil, sink,
			nil, ExitError, "putnami: synchronize extension runtimes: "+err.Error()), nil
	}

	// Phase 1d: synchronize the workspace probe — SNAPSHOT FIRST. When the
	// persisted index still describes the tree, this phase starts no extension
	// process and prepares no runtime; when a declared metadata input moved, it
	// starts exactly one process per provider that owns the change. It runs
	// after runtime synchronization so a provider that IS demanded by this
	// command is already resolved, and before selection so the provider view is
	// in place for everything that reads the workspace.
	phaseStarted = time.Now()
	cause.Reset()
	code = synchronizeWorkspaceProbe(ctx, req, ws, discovered)
	clock.Phase(protocolcli.OrchestrationPhaseProbe, phaseStarted)
	if code != ExitSuccess {
		return e.stopBeforeExecution(ctx, req, ws, discovered, nil, nil, sink,
			nil, code, cmp.Or(strings.TrimSpace(cause.String()), fmt.Sprintf(stageStopFormat, "the workspace probe", code))), nil
	}
	phaseStarted = time.Now()
	// One resolver answers the run's input selectors from here on. The
	// descriptions phase 1c prepared come first, so an extension it prepared
	// is not prepared again; any other one is prepared on its first call.
	req.inputResolver = inputresolve.New(ctx, ws, append(slices.Clone(planningExtensions), extensions...), req.preparation)

	// Phase 2: select and filter projects. The resolved extensions go with it:
	// auto-selection's speculative run-marker lookup resolves its cache provider
	// from them, so dropping them here would silently demote every bare command
	// to the local-marker-only path.
	// A release-set channel cannot tolerate --impacted's ordinary convenience
	// fallback to every project: widening here would republish unchanged
	// upstreams and make the release-set claim false. The mode is derived from
	// the already-parsed request and enforced before selection resolves.
	//
	// Channel-backed --impacted, --all, and tagged publication let the
	// COORDINATOR decide which projects the run PUBLISHES, and only that: the
	// commands sharing the session keep the selection the caller asked for.
	// Both selections are resolved here, before the coordinator's override.
	cause.Reset()
	if code := applyStandaloneBaseline(req, ws); code != ExitSuccess {
		return e.stopBeforeExecution(ctx, req, ws, discovered, nil, nil, sink,
			nil, code, cmp.Or(strings.TrimSpace(cause.String()), fmt.Sprintf(stageStopFormat, "the baseline", code))), nil
	}
	// Both selections below may compare extension runtimes: they
	// stop with the run.
	req.selectionCtx = ctx
	cause.Reset()
	releaseSetOptions, verification, verificationEvidence, code := resolveReleaseSetSelections(req, ws, extensions...)
	if code != ExitSuccess {
		return e.stopBeforeExecution(ctx, req, ws, discovered, nil, nil, sink,
			publication.ReleaseSetCoordinatorJob(), code, cmp.Or(strings.TrimSpace(cause.String()), fmt.Sprintf(stageStopFormat, "the release-set selection", code))), nil
	}
	if deployNarrowsToChannelMembers(req, releaseSetOptions) {
		req.Global.ImpactedStrict = true
	}
	cause.Reset()
	selectedProjects, code := selectProjects(req, ws, extensions...)
	clock.Phase(protocolcli.OrchestrationPhaseSelection, phaseStarted)
	if code != ExitSuccess {
		return e.stopBeforeExecution(ctx, req, ws, discovered, nil, nil, sink,
			nil, code, cmp.Or(strings.TrimSpace(cause.String()), fmt.Sprintf(stageStopFormat, "project selection", code))), nil
	}
	phaseStarted = time.Now()

	// The cache manager is built HERE, not in execute, and unconditionally.
	// Two computations need it: the execution keys of this run, and the
	// selection keys a release-set publish derives below. Sharing one manager
	// makes them share one memoized file-hash pass over the tree instead of
	// walking it twice. Under --no-cache it is still built — the memo is not a
	// cache of results — and execute drops it before anything consumes it as one.
	cacheManager := newRunCacheManager(req, ws)

	// Phase 3: build the execution plan. The alias adapter narrows the extension
	// set here and only here, so `putnami <group> <sub>` still plans exactly the
	// one extension's flat command it names.
	//
	// A release-set publish needs one selection fingerprint per member BEFORE
	// the plan it will actually run exists: the fingerprint is the identity of
	// the member's package task, and which members are republished decides which
	// package tasks the run plans at all. So this first plan is the KEYING plan,
	// and the run's own plan is rebuilt below from the projects and extensions
	// the coordinator leaves. It is never filtered in place: a narrowed plan
	// would key a different task graph than it measured.
	cause.Reset()
	planned, code := buildPlan(req, ws, selectedProjects, planningExtensions, discovered)
	if code == ExitSuccess && refusesUnauthorizedPublication(req, releaseSetOptions, planned) {
		code = ExitError
	}
	if code != ExitSuccess {
		return e.stopBeforeExecution(ctx, req, ws, discovered, selectedProjects, cacheManager, sink,
			nil, code, cmp.Or(strings.TrimSpace(cause.String()), fmt.Sprintf(stageStopFormat, "planning", code))), nil
	}

	// Every release-set publish resolves every listed channel exactly once
	// after selection and before package planning: an existing head is that
	// channel's CAS expectation, the first one is the plan's baseline, and an
	// empty channel is a null head. Every later stage retains that immutable
	// answer and never resolves a channel again.
	preparation, err := publication.PrepareReleaseSetRun(
		ctx, releaseSetOptions, ws, selectedProjects, verification, planningExtensions, discovered,
		planned, req.CommandParams, cacheManager, req.selection, releaseSetOptions.ConsumesReleaseSet,
	)
	if err != nil {
		iox.Fprintf(os.Stderr, "putnami: release-set publish: %v\n", err)
		return e.stopBeforeExecution(ctx, req, ws, discovered, selectedProjects, cacheManager, sink,
			publication.ReleaseSetCoordinatorJob(), protocolcli.ExitCodeForError(err), "putnami: release-set publish: "+err.Error()), nil
	}
	// sessionProjects is the selection as the SESSION made it, bound before the
	// next statement narrows selectedProjects to the owners of the release-set
	// plan's members. The publication guard below reads THIS list, so a project
	// that declares a publish channel and owns no member still has its missing
	// publish step seen; every other stage reads the narrowed one. A deploy
	// session widens instead, and every project it adds owns a member the
	// coordinator accounts for.
	releaseSetRun, sessionProjects := preparation.Run, selectedProjects
	if releaseSetRun != nil {
		selectedProjects, planningExtensions = preparation.Projects, preparation.Extensions
		req.selection, req.confirmsReleaseSetHead = preparation.Selection, preparation.ConfirmsHead
		adoptVerificationEvidence(req, preparation, verificationEvidence)
		cause.Reset()
		planned, code = buildPlan(req, ws, selectedProjects, planningExtensions, discovered)
		if code != ExitSuccess {
			return e.stopBeforeExecution(ctx, req, ws, discovered, selectedProjects, cacheManager, sink,
				nil, code, cmp.Or(strings.TrimSpace(cause.String()), fmt.Sprintf(stageStopFormat, "planning", code))), nil
		}
	}

	// Every node, not just the workspace-scoped ones that carry
	// SelectedProjects: a project-scoped task that reports on the workspace has
	// to know the run was narrowed just as much as a workspace-scoped one does.
	planner.AttachRunSelection(planned, req.selection)
	// A dependent command can expand publish only after planning. Prepare its
	// release set from that exact relation-local project selection; unlike an
	// explicit publish, the outer deploy plan must remain intact and therefore
	// is never globally narrowed through ScopePlanning.
	//
	// The same seam binds the workload contract of a deploy that names an
	// environment: ONE provider resolve for the whole environment, the
	// workloads its rules select out of this run's selection, and the members
	// of the set each of them owns. A session that also publishes leaves the
	// set to the barrier below, which completes every contract from the
	// snapshot it has just released.
	releaseSetRun, err = publication.PrepareDependentRun(ctx, releaseSetRun, preparation.Options,
		publication.BuildDeployOptions(releaseSetOptions.ConsumesReleaseSet, req.WorkspaceRoot, req.CommandParams), ws, planned, discovered)
	if err != nil {
		iox.Fprintf(os.Stderr, "putnami: %v\n", err)
		result := e.stopBeforeExecution(ctx, req, ws, discovered, selectedProjects, cacheManager, sink,
			publication.ReleaseSetCoordinatorJob(), protocolcli.ExitCodeForError(err), "putnami: "+err.Error())
		result.Plan = planned
		return result, nil
	}
	if releaseSetRun != nil {
		planned, req.internalJobs, err = attachReleaseSet(req, releaseSetRun, planned)
		if err != nil {
			iox.Fprintf(os.Stderr, "putnami: release-set publish: %v\n", err)
			result := e.stopBeforeExecution(ctx, req, ws, discovered, selectedProjects, cacheManager, sink,
				publication.ReleaseSetCoordinatorJob(), ExitError, "putnami: release-set publish: "+err.Error())
			result.Plan = planned
			return result, nil
		}
	}
	if req.WorkspaceLifecycle {
		planned = dedupePlanByExtension(planned)
		// A lifecycle run that planned nothing is a no-op its ADAPTER reports (see
		// Request.WorkspaceLifecycle). Executing the empty plan instead would hand
		// back a success-shaped session for work that never happened, and the
		// adapter reads "Session == nil" as exactly that no-op.
		if len(planned) == 0 {
			return SessionResult{ExitCode: ExitSuccess, Projects: selectedProjects}, nil
		}
	}

	// Under an executing dry-run, exclude side-effecting jobs that never
	// declared the dry-run flag they would have to interpret — BEFORE
	// the publication guard below, so a dropped publish step surfaces as the
	// existing actionable unpublished-channels failure instead of publishing.
	planned = dropUndryableSideEffectJobs(req, planned)

	// A supervisor's environment must reach a serve-workload step of this plan,
	// and nothing it declares may silently replace it (refuseInvalidServeEnv).
	cause.Reset()
	if refuseInvalidServeEnv(req, planned, serveWorkloadSteps(planned, selectedProjects), req.stageOut) {
		result := e.stopBeforeExecution(ctx, req, ws, discovered, selectedProjects, cacheManager, sink,
			nil, ExitUsage, cmp.Or(strings.TrimSpace(cause.String()), fmt.Sprintf(stageStopFormat, "the serve environment", ExitUsage)))
		result.Plan = planned
		return result, nil
	}

	// A repository can declare side-effect traits and dependency edges, so the
	// trait alone never carries authority. Build an opaque proof from the exact
	// final plan and the runner-owned AFTER contract; the scheduler will still
	// require successful terminal results before granting a job.
	req.processCapabilityAuthorization, err = scheduler.PrepareProcessCapabilityAuthorization(
		ctx, planned, !req.Global.Plan && !req.previewsOnly(),
	)
	if err != nil {
		iox.Fprintf(os.Stderr, "putnami: cloud capability authorization: %v\n", err)
		return SessionResult{ExitCode: ExitError, Plan: planned, Projects: selectedProjects}, nil
	}

	// Detect a publish that leaves a declared publish channel with no publish step.
	// Computed from the plan against the pre-scope selection, and reported at
	// the end so it is the last thing seen. Release-set members are left to
	// the coordinator, which already fails the plan when a selected member has
	// no publish step; a no-impact release keeps every member project for
	// verification but plans no publish job, and must not read as missing
	// publish steps. A project the release-set plan never announced is not
	// coordinated by anything, so it is reported even though scoping dropped
	// it.
	unpublished, unannounced := unpublishedProjects(releaseSetOptions.Publishes, req.CommandParams, sessionProjects, planned, releaseSetRun.MemberProjectIDs())

	// --plan: show the plan and exit.
	if req.Global.Plan {
		code := renderPlan(req, planned, selectedProjects, nil)
		reportUnpublishedProjects(unpublished, unannounced, discovered.Skipped, req.Global, false)
		return SessionResult{ExitCode: code, Plan: planned, Projects: selectedProjects}, nil
	}

	// Production preflight gate: under --profile production, an unwaived
	// high/critical doctor finding aborts here, between plan and execute, BEFORE
	// any job runs.
	if code, blocked := runProductionPreflight(req, selectedProjects); blocked {
		return SessionResult{ExitCode: code, Plan: planned, Projects: selectedProjects}, nil
	}

	// The portable seam: a run whose placement resolved to a runner
	// provider leaves the engine HERE, with its final plan and the selection it
	// was computed from, and comes back as an imported canonical session; the
	// executing side of that same seam proves its re-planned graph equals the
	// expected one before anything is scheduled. It sits after the preflight so
	// a blocked run transfers nothing, and before the release-set handoff so no
	// publication capability is ever armed for a request that leaves.
	if result, handled := e.portableSeam(ctx, req, ws, discovered, planned, releaseSetRun); handled {
		result.Projects = selectedProjects
		return result, nil
	}

	// Arm publication only after final plan authorization and production checks.
	if err := publication.HandoffReleaseSetPlan(ctx, releaseSetRun, planned, !req.previewsOnly()); err != nil {
		iox.Fprintf(os.Stderr, "putnami: release plan capability handoff: %v\n", err)
		return SessionResult{ExitCode: ExitError, Plan: planned, Projects: selectedProjects}, nil
	}

	clock.Phase(protocolcli.OrchestrationPhasePlan, phaseStarted)

	// Phase 4: execute what phases 1 to 3 computed. A machine worker holds it,
	// to answer a later identical run without them (held_run.go).
	computed := &plannedRun{
		ws: ws, discovered: discovered, extensions: planningExtensions, projects: selectedProjects, planned: planned,
		releaseSet: releaseSetRun, options: releaseSetOptions, unpublished: unpublished, unannounced: unannounced,
	}
	req.holdPlanned(computed)
	if req.reload != nil {
		req.reload.run = computed
	}
	return e.executePlanned(ctx, req, computed, cacheManager, sink), nil
}

// plannedRun is what phases 1 to 3 of a run computed, and phase 4 executes:
// the loaded workspace, the discovered extensions and those the run plans
// against, the selected projects, the final plan, the release set and its
// options, and what the publication guard found. A machine worker holds it
// (heldRun).
type plannedRun struct {
	ws          *workspace.Workspace
	discovered  *extension.DiscoveryResult
	extensions  []*extension.ExtensionDescription
	projects    []*workspace.Project
	planned     []*scheduler.ScheduledJob
	releaseSet  *publication.ReleaseSetRun
	options     publication.ReleaseSetOptions
	unpublished []unservedProject
	unannounced []string
}

// executePlanned is phase 4: it observes the run, attaches the session's
// finalizers, executes the plan and applies the publication guard.
func (e *Engine) executePlanned(ctx context.Context, req *Request, run *plannedRun, cacheManager *store.CacheManager, sink EventSink) SessionResult {
	// Observe the run after the plan is complete: the plan-dependent counts do
	// not exist before this point, which is why earlier exits are unobserved.
	notifyRunPlanned(ctx, req.Observer, func() RunPlan {
		return RunPlan{
			Commands:  req.Commands,
			Declarers: extension.PublicDeclarers(req.Commands, run.discovered.Extensions),
			Projects:  len(run.projects),
			Jobs:      len(run.planned),
		}
	})
	if observer := req.Observer; observer != nil {
		runCtx := ctx
		ctx = scheduler.WithServeReadyHook(ctx, func() { observer.ServeReady(runCtx) })
	}

	fatalUnpublished := len(run.unpublished) > 0 && !req.previewsOnly()
	var finalizers []func(map[string]*scheduler.JobResult)
	if fatalUnpublished {
		finalizers = append(finalizers, unpublishedFailure(run.unpublished, run.unannounced, run.discovered.Skipped))
	}
	req.specGate = &specGateOutcome{}
	// The gate's cache-recovery source reuses THIS run's cache manager, so the
	// memoized file-hash pass built for the execution keys is the one a recovery
	// lookup keys against; a second manager would walk the tree again. It also
	// reuses THIS run's plan, which answers every candidate the run selected. On a local
	// miss it asks the remote cache the session executes with, under the run's
	// context. The gate attaches when the session names a command of the
	// verification kind in any discovered extension.
	recovery := runObservationRecovery(ctx, req, run.ws, run.extensions, cacheManager, run.planned, run.projects)
	gate := specGateFinalizer(req, run.ws, run.planned,
		scheduler.CommandsOfKind(run.discovered.Extensions, extension.CommandKindVerification),
		recovery,
		&projectionProducerPlan{req: req, ws: run.ws, projects: run.projects, extensions: run.discovered.Extensions, skipped: run.discovered.Skipped},
		req.specGate)
	if gate != nil {
		finalizers = append(finalizers, gate)
	}
	// The evidence verdict reads the finding fragments every result carries,
	// run or restored, and fails the run on the selected projects' errors.
	var evidenceVerdict func(map[string]*scheduler.JobResult)
	var summary *specgate.SummaryPrinter
	if run.ws != nil {
		recorder := &lateSessionRecorder{}
		req.sessionRecorder = recorder
		// A text run states what its checks found in a short summary after
		// the evidence verdict; the detail lines go to stderr only with
		// --verbose, or for a machine output, as they always did.
		g := req.Global
		summary = &specgate.SummaryPrinter{Planned: run.planned, Out: os.Stderr,
			Checks: scheduler.CommandsOfKind(run.discovered.Extensions, extension.CommandKindCriteria),
			Output: g.Output, Verbose: g.Verbose || g.Debug, Quiet: g.Quiet,
			Spec: func() *features.SpecVerificationRecord {
				if gate := req.specGate; gate != nil && gate.applied {
					return gate.record
				}
				return nil
			}}
		evidenceVerdict = summary.After(specgate.EvidenceVerdictFinalizer(run.ws, run.planned, req.selection,
			specgate.ChecksDetail(g.Output, g.Verbose || g.Debug),
			func(record scheduler.SessionRecord) {
				if recorder.handler != nil {
					recorder.handler(record)
				}
			}, summary.Observe))
		finalizers = append(finalizers, evidenceVerdict)
	}
	ctx, finalizers, closeOutboxes, err := releaseSetExecution(ctx, req, run.releaseSet, run.options.Publishes, finalizers)
	if err != nil {
		iox.Fprintf(os.Stderr, "putnami: release-set publish: %v\n", err)
		result := e.stopBeforeExecution(ctx, req, run.ws, run.discovered, run.projects, cacheManager, sink,
			publication.ReleaseSetCoordinatorJob(), ExitError, "putnami: release-set publish: "+err.Error())
		result.Plan = run.planned
		return result
	}
	defer closeOutboxes()
	// In a machine worker, what the finalizers did is held with what phases 1
	// to 3 computed, and an answered run whose plan the scheduler answers
	// replays it rather than run them, when the spec gate is the only one
	// besides the evidence verdict, which the answer runs on the answered
	// results as any run does.
	others := 0
	for _, finalize := range finalizers {
		if finalize != nil {
			others++
		}
	}
	if gate != nil {
		others--
	}
	if evidenceVerdict != nil {
		others--
	}
	onlyGate := others == 0
	req.answeredFinalizers = nil
	if held := req.heldFinalizers; held != nil && onlyGate && held.gate == (gate != nil) {
		req.answeredFinalizers = held.replay(req, evidenceVerdict)
	}
	result := e.execute(ctx, req, run.ws, run.projects, run.discovered, run.planned, cacheManager, sink, finalizers...)
	// The checks summary comes after the renderer's recap: a live terminal
	// clears its last frame when it finishes, which would erase it.
	summary.Print()
	if h := req.hold; h != nil && h.complete {
		h.finalizers = holdFinalizers(onlyGate, gate != nil, req.specGate, recovery)
	}
	result.Plan, result.Projects = run.planned, run.projects
	if len(run.unpublished) > 0 {
		reportUnpublishedProjects(run.unpublished, run.unannounced, run.discovered.Skipped, req.Global, fatalUnpublished)
		result.ExitCode = publicationGuardExitCode(result.ExitCode, run.unpublished, fatalUnpublished)
	}
	return result
}

// releaseSetExecution prepares the release set's part of the execution. It
// appends the publish finalizers after every session gate (publishFinalizers),
// and returns the context that carries the private outboxes of a
// publication-v1 run's publication jobs, and the function that removes them
// when the run ends.
func releaseSetExecution(ctx context.Context, req *Request, run *publication.ReleaseSetRun, publishes bool, finalizers []func(map[string]*scheduler.JobResult)) (context.Context, []func(map[string]*scheduler.JobResult), func(), error) {
	finalizers = append(finalizers, publishFinalizers(ctx, req, run, publishes)...)
	ctx, closeOutboxes, err := run.PublicationContext(ctx)
	return ctx, finalizers, closeOutboxes, err
}

// attachReleaseSet adds the release set's nodes to the plan, and returns the
// plan with the in-process runners of those nodes. A run that publishes
// through a publication-v1 provider first binds what open sends: its plan
// tuple and the ancestry snapshot the run read before any repository code ran.
func attachReleaseSet(req *Request, run *publication.ReleaseSetRun, planned []*scheduler.ScheduledJob) ([]*scheduler.ScheduledJob, map[string]scheduler.InternalJobRunner, error) {
	planned, err := run.AttachPlan(planned)
	if err != nil {
		return planned, nil, err
	}
	var ancestry publication.AncestryReader
	if req.ancestry != nil {
		ancestry = req.ancestry
	}
	var barrier []string
	if invocation := req.Portable.invocation(); invocation != nil && invocation.Publication != nil {
		barrier = invocation.Publication.Barrier
	}
	if err := run.BindPublication(ancestry, barrier); err != nil {
		return planned, nil, err
	}
	return run.AttachBarrier(planned)
}

// publishFinalizers returns the finalizers a publish session ends with, in
// order.
//
// The first reads the registry probes of a dry-run publish once, after every
// job, and is nil for any other run. publishes is whether a command of the run
// declares the registry side effect (ReleaseSetOptions.Publishes). The dry-run
// parameter the jobs receive selects it, as it selects the release-set mode: a
// preview executes no job and runs no finalizer.
//
// The release-set coordinator comes last. It sees the synthetic failure of a
// session gate or of the probe report, and publishes no successful outcome
// after one. A run whose deploy barrier releases the set has no release
// finalizer.
func publishFinalizers(ctx context.Context, req *Request, releaseSetRun *publication.ReleaseSetRun, publishes bool) []func(map[string]*scheduler.JobResult) {
	dryRun, _ := req.CommandParams["dry-run"].(bool)
	finalizers := []func(map[string]*scheduler.JobResult){publication.MemberProbeReport{
		Run: releaseSetRun, Publishes: publishes, DryRun: dryRun, Quiet: req.Global.Quiet, Out: os.Stderr,
	}.Finalizer()}
	if release := releaseSetRun.Finalizer(ctx); release != nil {
		finalizers = append(finalizers, release)
	}
	return finalizers
}

// buildReleaseSetOptions reads the publication-shaping parameters this run was
// invoked with and resolves the release-set mode from them. The parameters are
// only ever read here, so nothing downstream re-derives a channel or a
// visibility from the raw map. The run publishes when one of its commands
// declares the registry side effect in extensions (extension.CommandPublishes),
// and consumes the release set when one of them does
// (extension.CommandConsumesReleaseSet).
func buildReleaseSetOptions(
	req *Request, ws *workspace.Workspace, extensions ...*extension.ExtensionDescription,
) (publication.ReleaseSetOptions, error) {
	channel, _ := req.CommandParams["channel"].(string)
	baselineChannel, _ := req.CommandParams["baseline-channel"].(string)
	inheritChannel, _ := req.CommandParams["inherit-channel"].(string)
	reuseChannel, _ := req.CommandParams["reuse-channel"].(string)
	reuseSourceRevision, _ := req.CommandParams["reuse-source-revision"].(string)
	visibility, _ := req.CommandParams["visibility"].(string)
	scope, _ := req.CommandParams["scope"].(string)
	dryRun, _ := req.CommandParams["dry-run"].(bool)
	return publication.BuildReleaseSetOptions(publication.ReleaseSetRequest{
		Commands: req.Commands, WorkspaceRoot: req.WorkspaceRoot,
		Publishes: slices.ContainsFunc(req.Commands, func(command string) bool {
			return extension.CommandPublishes(extensions, command)
		}),
		ConsumesReleaseSet: slices.ContainsFunc(req.Commands, func(command string) bool {
			return extension.CommandConsumesReleaseSet(extensions, command)
		}),
		Channel: channel, BaselineChannel: baselineChannel, InheritChannel: inheritChannel,
		ReuseChannel: reuseChannel, ReuseSourceRevision: reuseSourceRevision,
		Visibility: visibility, Scope: scope, DryRun: dryRun,
		Impacted: req.Global.Impacted, All: req.Global.All,
		Versions: req.runVersions(ws),
	})
}

// refusesUnauthorizedPublication refuses a bound request that carries no
// invocation.publication when its keying plan may publish: a planned task with
// declared registry or cloud effects (scheduler.HasExternalEffects), or a
// release-set publication the request enables. It runs before the release-set
// preparation and every later stage that can start a provider, so a gate-only
// request starts none. It prints the refusal and reports whether it refused.
func refusesUnauthorizedPublication(req *Request, options publication.ReleaseSetOptions, planned []*scheduler.ScheduledJob) bool {
	if req.stageOut == nil {
		req.stageOut = os.Stderr
	}
	if invocation := req.Portable.invocation(); invocation == nil || invocation.Publication != nil {
		return false
	}
	var err error
	for _, job := range planned {
		if scheduler.HasExternalEffects(job) {
			err = fmt.Errorf("runner: plan task %s publishes, but the request carries no invocation.publication", job.TypedIdentity().Key)
			break
		}
	}
	if err == nil && publication.RequestedReleaseSetMode(options) != publication.ReleaseSetDisabled {
		err = errors.New("runner: the request starts a release-set publication, but carries no invocation.publication")
	}
	if err == nil {
		return false
	}
	iox.Fprintf(req.stageOut, "putnami: portable execution refused: %v\n", err)
	return true
}

// deployNarrowsToChannelMembers reports whether an --impacted run of a
// release-set consumer must resolve STRICTLY. A channel-backed consumer names
// the members it deploys, so the ordinary convenience fallback to every project
// would deploy workloads the channel never released.
func deployNarrowsToChannelMembers(req *Request, options publication.ReleaseSetOptions) bool {
	return req.Global.Impacted && len(options.Channels) > 0 && options.ConsumesReleaseSet
}

// runBeforeHooks runs the CLI and command "before" lifecycle hooks. A failure
// aborts the run before any workspace state is touched.
//
// req.WorkspaceRoot is the directory the hook commands run in, so a relative
// hook path means the same thing whichever subdirectory the user invoked from.
func runBeforeHooks(ctx context.Context, req *Request, verbose bool) error {
	if req.Hooks == nil {
		return nil
	}
	if err := hooks.RunCLIHooks(ctx, req.Hooks, "before", req.WorkspaceRoot, verbose); err != nil {
		iox.Fprintf(req.ErrorOut, "putnami: %v\n", err)
		return err
	}
	if err := hooks.RunCommandHooks(ctx, req.Hooks, "before", req.Commands, req.WorkspaceRoot, verbose); err != nil {
		iox.Fprintf(req.ErrorOut, "putnami: %v\n", err)
		return err
	}
	return nil
}

// abortCleanupBudget bounds the after-hooks when the run was already aborted.
// A package variable so tests can shrink it; hooks.AbortCleanupBudget carries
// the reasoning for its value.
var abortCleanupBudget = hooks.AbortCleanupBudget

// runAfterHooks runs the command and CLI "after" lifecycle hooks. They run even
// when the jobs failed, and a hook failure can only turn a success into a
// failure — never mask a code the run already produced.
//
// They also run when the run was ABORTED. An after-hook is the workspace's
// cleanup edge — releasing a lock, tearing down a container, restoring a
// checkout — and cleanup that only happens on the happy path is not cleanup. So
// once the run context is done, the remaining after-hooks are detached from it
// with context.WithoutCancel; passing the canceled context straight through
// would kill every after-hook on the first Ctrl-C.
//
// Detaching is paired with a hard bound: both after-hook calls share ONE
// abortCleanupBudget, well inside the 10s deadline cmd/putnami's signal handler
// gives the whole shutdown, so a cleanup hook that ignores cancellation cannot
// make Ctrl-C feel unresponsive.
func runAfterHooks(ctx context.Context, req *Request, verbose bool, code int, returnedOut io.Writer) (int, error) {
	if req.Hooks == nil {
		return code, nil
	}

	// Cancellation can arrive BETWEEN the command and CLI hook groups, not only
	// before this function starts. Resolve the context immediately before each
	// group so cleanup that remains after that transition still gets its bounded
	// chance to run. The detached context is created once and shared by every
	// group that observes the aborted run.
	var cleanupCtx context.Context
	var cleanupCancel context.CancelFunc
	contextForHooks := func() context.Context {
		if ctx.Err() == nil {
			return ctx
		}
		if cleanupCtx == nil {
			cleanupCtx, cleanupCancel = context.WithTimeout(context.WithoutCancel(ctx), abortCleanupBudget)
		}
		return cleanupCtx
	}
	defer func() {
		if cleanupCancel != nil {
			cleanupCancel()
		}
	}()

	// Only the first hook error is returned, so only it goes to returnedOut;
	// every later one has no other report and goes to stderr.
	var firstErr error
	report := func(err error) {
		out := io.Writer(os.Stderr)
		if firstErr == nil {
			out, firstErr = returnedOut, err
		}
		iox.Fprintf(out, "putnami: hook after error: %v\n", err)
		if code == ExitSuccess {
			code = ExitError
		}
	}
	if err := hooks.RunCommandHooks(contextForHooks(), req.Hooks, "after", req.Commands, req.WorkspaceRoot, verbose); err != nil {
		report(err)
	}
	if err := hooks.RunCLIHooks(contextForHooks(), req.Hooks, "after", req.WorkspaceRoot, verbose); err != nil {
		report(err)
	}
	return code, firstErr
}

// lateSessionRecorder holds the session event handler execution binds, so a
// finalizer's record reaches it; a run that records no session leaves it nil
// and the record is dropped.
type lateSessionRecorder struct {
	handler scheduler.SessionEventHandler
}
