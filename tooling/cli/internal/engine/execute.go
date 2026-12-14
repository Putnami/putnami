package engine

import (
	"context"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	protocolcli "go.putnami.dev/protocol/cli"
	runner "go.putnami.dev/protocol/runner"
	runtimeproto "go.putnami.dev/protocol/runtime"
	"go.putnami.dev/tooling/cli/internal/artifactstore"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/hooks"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/remotecache"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/machine"
	"go.putnami.dev/tooling/cli/internal/output"
	"go.putnami.dev/tooling/cli/internal/profiler"
	"go.putnami.dev/tooling/cli/internal/runcredential"
	"go.putnami.dev/tooling/cli/internal/sessionrefs"
	"go.putnami.dev/tooling/cli/internal/sessionreporter"
	"go.putnami.dev/tooling/cli/internal/store"
	"go.putnami.dev/tooling/cli/internal/workspace"
	"go.putnami.dev/tooling/cli/internal/workspace_state"
)

// workloadModes reports whether the command set includes a command whose
// resolved traits in extensions declare the serve workload and one that
// declares the once workload. Both stream the child workload's output live.
func workloadModes(extensions []*extension.ExtensionDescription, commands []string) (serve, once bool) {
	for _, command := range commands {
		switch scheduler.CommandWorkload(extensions, command) {
		case extension.WorkloadServe:
			serve = true
		case extension.WorkloadOnce:
			once = true
		}
	}
	return serve, once
}

func executionRenderer(
	req *Request,
	sessStore *workspace_state.SessionStore,
	extensions []*extension.ExtensionDescription,
	sink EventSink,
	isServeMode, isRunMode bool,
) scheduler.Renderer {
	if sink != nil {
		return sink
	}
	noColor := req.Global.Color != nil && !*req.Global.Color
	// The live view replays the last coverage measured under a command of the
	// verification kind that the session names.
	verification := scheduler.CommandsOfKind(extensions, extension.CommandKindVerification)
	replayed := slices.DeleteFunc(slices.Clone(req.Commands), func(command string) bool {
		return !slices.Contains(verification, command)
	})
	var serveLog io.Writer
	if SupervisedServe(&req.Global) {
		serveLog = os.Stderr
	}
	return output.NewRenderer(output.Config{
		Output:  req.Global.Output,
		Command: strings.Join(req.Commands, ","),
		Verbose: req.Global.Verbose,
		Debug:   req.Global.Debug,
		Quiet:   req.Global.Quiet,
		NoColor: noColor,
		// A serve and a once workload both stream the child workload's output
		// live; once differs only in that it is one-shot (no forced watch — see
		// below).
		ServeMode: isServeMode || isRunMode,
		CoverageReplay: func() map[string]output.CoverageReplay {
			return sessStore.LatestValidationCoverage(replayed, nil)
		},
		// The live view orders its command columns by the merged vocabulary.
		VerbOrder: extension.MergeVocabulary(extensions, nil).VerbNames(),
		ServeLog:  serveLog,
		WorkspaceWarnings: func() []protocolcli.WorkspaceWarning {
			if req.latestWarnings != nil {
				return req.latestWarnings.Load().Envelope()
			}
			return req.workspaceWarnings.Envelope()
		},
	})
}

// SupervisedServe reports whether a run with these flags is a supervised serve
// run: a jsonl run that reads its serve steps' environment from stdin. Its
// stderr is the serve log, where it renders its tasks' text, so the supervisor
// keeps the workloads' output however much of it the bounded stream elides.
func SupervisedServe(g *GlobalFlags) bool {
	return g.ServeEnv != "" && g.Output == "jsonl"
}

func executionSessionRenderer(
	renderer scheduler.Renderer,
	session *workspace_state.Session,
	verbose bool,
) scheduler.Renderer {
	if session != nil {
		return output.WithSessionRecording(renderer, session, verbose)
	}
	// A machine stream without a real session must never advertise a synthetic
	// artifact id. This also covers intentional no-session lifecycle runs; text
	// and adapter renderers are unchanged by the fallback.
	return output.WithoutSessionArtifact(renderer)
}

// recordsReusedTasksByReference reports whether the run's session records a
// task a task-owned entry served by reference to that entry: only
// when every reader of the session resolves the reference in the workspace's
// own store. Every reporter resolves it, the log reporter included. A bound
// portable execution's sessions, nested ones included, travel to a machine
// whose store does not hold the entries, and a cache-verification run reads
// another store; each keeps every record. So does a run that reuses nothing.
func recordsReusedTasksByReference(req *Request, cache *store.CacheManager) bool {
	return cache != nil && req.CacheVerification == nil && !recordsSessionsWhole(req)
}

// recordsSessionsWhole reports whether this run, and every run its tasks
// spawn, records every record: a bound portable execution's sessions, nested
// ones included, travel to a machine whose store does not hold the entries.
// A nested run learns it from the execution-only environment its parent
// exported into the task (scheduler.RecordSessionsWholeEnv).
func recordsSessionsWhole(req *Request) bool {
	return req.Portable != nil || os.Getenv(scheduler.RecordSessionsWholeEnv) != ""
}

// recordByReference makes renderer record reused tasks by reference when the
// run's readers all resolve references (recordsReusedTasksByReference) and
// its session records through a renderer that does: the session directory dir
// first declares it, naming storeRoot, and the session pins what it references
// in that store when it ends. A session that cannot declare it records whole.
func recordByReference(req *Request, cache *store.CacheManager, renderer scheduler.Renderer, dir, storeRoot string) {
	if !recordsReusedTasksByReference(req, cache) || !output.RecordsByReference(renderer) {
		return
	}
	if sessionrefs.Declare(dir, storeRoot) != nil {
		return
	}
	local := store.NewLocalStore(storeRoot)
	output.RecordReusedTasksByReference(renderer, func(references []output.PinnedReference) error {
		results := make([]store.PinnedResult, len(references))
		for i, reference := range references {
			results[i] = store.PinnedResult{Key: reference.Key, Result: reference.Result}
		}
		return local.PinSession(dir, results)
	})
}

// execute runs the planned jobs (normal or watch mode) and owns everything that
// only happens around a real execution: the cache manager, the remote cache, the
// session file, the profiler, successful-run markers, opportunistic GC, and the
// exit-code derivation.
// recordedSessionDocument is the session.json this run records: the run view's
// own projection, plus the two AMBIENT facts that view cannot see.
//
// They are stamped here rather than derived inside machine.Run because neither
// is a property of the work. The parent session id comes from the process
// environment a parent CLI exported into the task that started this run, and
// the selection is the one the plan was computed from — machine.Run is handed
// results, not the request that selected them.
func recordedSessionDocument(
	run machine.Run,
	req *Request,
	sessionID string,
	scheduler, cache any,
) *protocolcli.SessionFile {
	document := run.SessionFile(req.Commands, scheduler, cache)
	document.ParentSessionID = protocolcli.ParentSessionFromEnv(sessionID)
	document.Selection = machine.SessionSelection(req.selection)
	requested := req.Global.Where
	if requested == "" {
		requested = "local"
	}
	document.Placement = &protocolcli.SessionPlacement{Requested: requested, Actual: "local"}
	if req.Portable != nil {
		// The executing side of a portable request IS the remote placement.
		document.Placement = &protocolcli.SessionPlacement{Requested: "remote", Actual: "remote"}
	}
	if req.Portable.frozen() {
		// The snapshot a frozen request runs in carries no Git history: the tree
		// and branch it records are the ones the submitter bound into the
		// request, which the provider materialized byte for byte. A version 2
		// request runs on a checkout, whose tree and branch the session records
		// as a local run's; it records no provenance, which names a source
		// snapshot the request does not have.
		source := req.Portable.Request.Source
		if source.Tree != nil {
			document.Tree = &protocolcli.SessionTree{Fingerprint: source.Tree.Fingerprint, Dirty: source.Tree.Dirty, HeadSHA: source.Tree.HeadSHA}
		}
		document.Git = &protocolcli.SessionGit{Branch: source.Git.Branch, Baseline: req.Portable.Request.Selection.Baseline}
		// Provenance is this engine's own statement of the request it executed,
		// from the request itself: the submitting side compares it with what it
		// submitted before adopting the imported session. It is observational
		// and reaches no task key; the digest excludes the negotiated capabilities
		// the provider echoed, so both sides compute the same identity.
		if inputDigest, err := runner.ExecutionInputDigest(req.Portable.Request); err == nil {
			document.Placement.Provenance = &protocolcli.SessionProvenance{
				SourceDigest: source.Digest, InputDigest: inputDigest, Submission: req.Portable.Request.Control.IdempotencyKey,
			}
		} else {
			// Never silent: an importer reads an absent block as an older
			// producer, so the reason the block is missing must be on record.
			iox.Fprintf(os.Stderr, "putnami: provenance not recorded: %v\n", err)
		}
	}
	return document
}

func (e *Engine) execute(
	ctx context.Context,
	req *Request,
	ws *workspace.Workspace,
	selectedProjects []*workspace.Project,
	discovered *extension.DiscoveryResult,
	planned []*scheduler.ScheduledJob,
	cache *store.CacheManager,
	sink EventSink,
	resultFinalizers ...func(map[string]*scheduler.JobResult),
) SessionResult {
	if !req.previewsOnly() {
		lease, err := store.AcquireScratch(req.WorkspaceRoot)
		if err != nil {
			iox.Fprintf(os.Stderr, "putnami: %v\n", err)
			return e.stopBeforeExecution(ctx, req, ws, discovered, selectedProjects, cache, sink, nil, ExitError, "putnami: "+err.Error())
		}
		defer func() { _ = lease.Close() }()
		// A hosted run executes with the cache provider it started before the
		// hooks, and fails here, before it records a session, when it cannot.
		// The provider stays open until the session has published its marker:
		// Engine.Run, or the adapter that shares it, closes a provider started
		// before the hooks, and execute the one it loaded here.
		remote, err := hostedRunRemoteCache(ctx, req, ws, discovered, cache)
		if err != nil {
			iox.Fprintf(os.Stderr, "putnami: %v\n", err)
			return e.stopBeforeExecution(ctx, req, ws, discovered, selectedProjects, cache, sink, nil, ExitError, "putnami: "+err.Error())
		}
		if remote != req.hostedRemote {
			defer remote.Close()
		}
		req.hostedRemote = remote
	}
	return e.executeSession(ctx, req, ws, selectedProjects, discovered, planned, cache, sink, resultFinalizers...)
}

// sessionRemoteCache returns the remote cache the session's scheduler runs
// with, or nil, and records it on req (Request.executionRemote). release closes
// the provider this call loaded, and does nothing for one it did not.
//
// The remote build cache is on when an extension declares the cache provider;
// the provider owns its configuration and says at initialize whether it serves
// the run. Local caching must be on for it to apply. Provider resolution
// happens before the run timer starts, so its cost is timed here and
// attributed to the cache stats — otherwise it is the invisible "before
// negotiate" overhead the session clock misses. The bearer is resolved lazily
// inside the first negotiate, so its cost falls within the run timer. A run
// that is not hosted reads the remote cache the bare selection loaded, if it
// did (Request.runRemote). A hosted run reads the remote cache execute
// resolved (hostedRunRemoteCache).
func sessionRemoteCache(
	ctx context.Context,
	req *Request,
	discovered *extension.DiscoveryResult,
	cache *store.CacheManager,
) (remote *remotecache.RemoteCache, release func()) {
	remote, release = req.hostedRemote, func() {}
	if cache != nil && !runcredential.Hosted() {
		setupStart := time.Now()
		var cacheNotice string
		remote, cacheNotice = req.runRemote.Load(ctx, req.WorkspaceRoot, discovered.Extensions, discovered, store.CacheTrust(req.Global.CacheTrust), launchCacheProvider, remoteCacheOptions()...)
		// A declared provider that cannot serve the run never degrades to
		// local-only silently — surface the one-line notice.
		if cacheNotice != "" {
			iox.Fprintln(os.Stderr, cacheNotice)
		}
		remote.RecordSetup(time.Since(setupStart))
		release = remote.Close
	}
	req.executionRemote = remote
	return remote, release
}

// executeSession runs while execute holds the scratch generation across task
// gaps, capture, and watch iterations. Read-only previews never acquire it.
func (e *Engine) executeSession(
	ctx context.Context,
	req *Request,
	ws *workspace.Workspace,
	selectedProjects []*workspace.Project,
	discovered *extension.DiscoveryResult,
	planned []*scheduler.ScheduledJob,
	cache *store.CacheManager,
	sink EventSink,
	resultFinalizers ...func(map[string]*scheduler.JobResult),
) SessionResult {
	wsRoot := req.WorkspaceRoot
	extensions := discovered.Extensions
	// Watch re-plans every iteration, so it must plan against the same set the
	// first plan used — otherwise an extension alias would widen to every
	// extension the moment it entered the watch loop.
	planExtensions := req.planExtensions(discovered)
	isServeMode, isRunMode := workloadModes(extensions, req.Commands)
	// Retention comes from the merged workspace config (`sessions.keep`), the
	// same document store.ConfigFromWorkspace reads below. Only Prune consults
	// it; every read-only caller keeps the default constructor.
	sessStore := workspace_state.NewSessionStoreWithRetention(wsRoot, workspace_state.RetentionFromWorkspace(req.Config))

	if req.previewsOnly() {
		iox.Fprintf(os.Stderr, "putnami: dry-run mode — showing plan only\n")
		// Only the human table has a cache column: a machine preview keys
		// nothing.
		var cacheStates map[string]string
		if !machineOutputRequested(req) {
			cacheStates = dryRunCacheStates(req, ws, planned)
		}
		return SessionResult{ExitCode: renderPlan(req, planned, selectedProjects, cacheStates)}
	}

	// Serve-workload commands run in watch mode (auto-restart on file changes)
	// unless --no-watch turned the command's own watch flag off.
	if forcesServeWatch(req, isServeMode) {
		req.Global.Watch = true
	}

	// --watch: hand over to the replan policy. Every iteration comes back through
	// Engine.Run (watch.go), so nothing below this point is watch's lifecycle —
	// the iteration builds its own cache manager, scheduler config and session.
	if req.Global.Watch {
		// The renderer below lives as long as the session: its envelope reads
		// the load of the latest iteration (Request.latestWarnings).
		req.latestWarnings = &atomic.Pointer[workspace.WarningReport]{}
		req.latestWarnings.Store(req.workspaceWarnings)
		return e.runWatch(ctx, req, ws, selectedProjects, planExtensions,
			executionRenderer(req, sessStore, extensions, sink, isServeMode, isRunMode), isServeMode)
	}

	// The cache manager arrives from Engine.lifecycle, which builds it before
	// planning so this execution and a release-set publish's selection keys
	// share one memoized file-hash pass. It is built even under --no-cache:
	// the memo is not a cache of RESULTS.
	//
	// --no-cache drops it for everything below that means "reuse is allowed" —
	// the remote cache and the opportunistic store GC, both gated on `cache !=
	// nil`. The SCHEDULER keeps it: the flag resolves into the per-job bypass
	// (cachekey.NewCacheBypass), which refuses every lookup, restore, lease,
	// publication and failure replay, while the scheduler still needs the local
	// store for the one write a bypassed run may make: deleting a recorded
	// failure its own SUCCESS has disproved.
	schedulerCache := cache
	if req.Global.NoCache {
		cache = nil
	}

	// Version info, computed once for all jobs from the pre-suspend snapshot.
	versionInfo := req.runVersions(ws)

	// Build scheduler config
	firstGenerationFails, firstGenerationTrackedOnly := scheduler.FirstGenerationPolicy(cachekey.InCI(), runcredential.Hosted())
	schedCfg := scheduler.SchedulerConfig{
		FirstGenerationFails:       firstGenerationFails,
		FirstGenerationTrackedOnly: firstGenerationTrackedOnly,
		DriftWarns:                 scheduler.DriftWarnsInServe(isServeMode, cachekey.InCI(), runcredential.Hosted(), req.Global.FailOnDrift),

		MaxParallel:       req.Global.MaxParallel,
		MaxParallelMode:   req.Global.MaxParallelMode,
		ResourceBudgets:   req.Global.ResourceBudgets,
		CPUBudgetPolicy:   req.Global.CPUBudgetPolicy,
		ContinueOnError:   req.Global.ContinueOnErr,
		Retry:             req.Global.Retry,
		NoCache:           req.Global.NoCache,
		StoreRoot:         req.storeRoot.Resolve(req.WorkspaceRoot),
		NoCacheProjects:   req.noCacheProjects,
		RetryFailed:       req.Global.RetryFailed,
		Debug:             req.Global.Debug,
		CacheVerification: req.CacheVerification != nil,
		VersionInfo:       versionInfo,
		// The serve-workload steps announce their process group, and only they
		// receive the supervisor's environment (Request.ServeProcessEnv).
		ServeSteps:      serveWorkloadSteps(planned, selectedProjects),
		ServeProcessEnv: req.ServeProcessEnv,
		// An iteration of the serve watch loop: the loop owns every restart
		// of the serve steps (protocolcli.ServeRestartsEnv).
		ServeRestartedByWatch: req.watchIteration && isServeMode,
		// Phase 1c/1d's runtime-preparation attribution rides to the session
		// recorder here. The scheduler never adds to it; it only publishes it.
		Preparation:   req.preparation,
		Orchestration: req.orchestration,
	}
	// A run whose sessions travel elsewhere tells the runs it spawns.
	schedCfg.RecordSessionsWhole = recordsSessionsWhole(req)
	attachResultFinalizers(&schedCfg, resultFinalizers)
	schedCfg.FinalizeAnswered = req.answeredFinalizers

	// Normal (non-watch) execution
	var session *workspace_state.Session
	var sessionCreateErr error
	// A lifecycle run records no session (Request.WorkspaceLifecycle note 4):
	// `putnami install` is not a build, and a recorded install session would
	// become what `putnami sessions show` reads as the latest run.
	// Nor does a machine worker's settling run: it is no run of the user's,
	// and no reporter is told of it (Request.settling).
	if !req.WorkspaceLifecycle && !req.settling {
		session, sessionCreateErr = sessStore.Create()
		if sessionCreateErr != nil && req.Global.Debug {
			iox.Fprintf(os.Stderr, "[debug] session create failed: %v\n", sessionCreateErr)
		}
		if session != nil && !req.Portable.frozen() {
			// Here, and nowhere later: the recorded fingerprint must describe the
			// tree this run's tasks CONSUME, and the first of them has not started
			// yet. A capture taken at finalize would describe what the run
			// produced — the tree after `lint --fix` rewrote a file — which is a
			// different claim, and not the one a consumer asking "was this gate run
			// on the code I am looking at?" needs. A frozen portable execution records
			// the submitter's bound tree instead (recordedSessionDocument): its
			// snapshot has no history, and a parent directory's repository is not
			// its tree.
			session.CaptureTree(wsRoot)
		}
	}

	if session != nil {
		// Captured before the first task, like the tree above; it covers every
		// project, not the selection (workspace_state.DeclarationDigest).
		session.CaptureDeclarations(wsRoot, ws.ProjectPaths())

		// Every task subprocess of this run learns which session spawned it, so a
		// CLI a task invokes records itself as nested instead of looking like a
		// second gate. The scheduler delivers it on the execution-only channel
		// (jobProcessEnv): a session id is unique per run, so a value of it
		// reaching a cache key would make every task in the workspace miss
		// forever.
		schedCfg.SessionID = session.ID

		// The recorded plan snapshot is the versioned v2 document, and only that:
		// it was written behind an opt-in, later made the default, and the v1
		// writer was then deleted. Sessions ALREADY on disk stay readable —
		// internal/commands/sessions_helpers.go keeps the v1 reader.
		_ = session.WritePlanV2(machine.SessionPlanFile(session.ID, req.Commands, planned))
	}
	// The surface seam: an adapter that owns a renderer passes it, everyone else
	// gets the one the resolved flags ask for. Session attachment happens after
	// plan recording so every real renderer — terminal, machine, or cloud —
	// feeds the same complete sanitized events.jsonl artifact. A machine renderer
	// shares that recorder with its bounded live selector; other renderers are
	// wrapped without changing their display behavior.
	renderer := executionSessionRenderer(
		executionRenderer(req, sessStore, extensions, sink, isServeMode, isRunMode),
		session, req.Global.Verbose || req.Global.Debug,
	)
	// The session declares that it records by reference before any reporter
	// opens its checkpoint: the reporters choose their framing by it.
	if session != nil {
		recordByReference(req, cache, renderer, session.Dir(), schedCfg.StoreRoot)
	}
	reporter := startSessionReporting(ctx, req, ws, discovered, session)

	prof := profiler.New(req.Global.TraceProfile != "")

	// The scheduler's end-of-run Stop leaves the provider session open so the
	// post-run success marker (recordSuccessfulBuild, below) can still reach it.
	// Release it after this function returns and the marker is published.
	remote, releaseRemote := (*remotecache.RemoteCache)(nil), func() {}
	if !req.settling {
		remote, releaseRemote = sessionRemoteCache(ctx, req, discovered, cache)
	}
	defer releaseRemote()

	// Wire scheduler/recovery audit signals into the v2 artifact and profiler.
	// Canonical task ends are recorded by renderer.JobComplete, so the recorder
	// ignores the scheduler's legacy job:end projection.
	var sessionEvents scheduler.SessionEventHandler
	if session != nil || prof.IsEnabled() {
		sessionEvents = func(record scheduler.SessionRecord) {
			if recorder, ok := renderer.(interface {
				RecordSessionEvent(scheduler.SessionRecord)
			}); ok {
				recorder.RecordSessionEvent(record)
			}
			if prof.IsEnabled() {
				recordProfilerSessionEvent(prof, record)
			}
		}
	}
	// A finalizer's session records, such as the evidence warnings, reach the
	// same handler after the session.
	if req.sessionRecorder != nil {
		req.sessionRecorder.handler = sessionEvents
	}

	// The single execution site of the whole CLI: construction,
	// remote-cache wiring and session wiring are one call, so no adapter can
	// hold a half-configured scheduler.
	// Framework resource/cache globals shape extension execution but not its
	// content identity. Deliver only selected overrides through the task context
	// while keeping Request.CommandParams unchanged for cache keys and markers.
	extensionParams := make(extension.ParamMap, 3)
	if req.Global.MaxParallel > 0 {
		extensionParams["max-parallel"] = strconv.Itoa(req.Global.MaxParallel)
	} else if req.Global.MaxParallelMode != "" {
		extensionParams["max-parallel"] = req.Global.MaxParallelMode
	}
	if req.Global.NoCache && req.Global.NoCacheExplicit {
		// Only a --no-cache the USER typed is forwarded. The host also
		// sets NoCache for itself — every lifecycle job, every non-serve watch
		// iteration — and that choice is about how the HOST runs the job, not an
		// instruction to the extension: forwarding it made the Cloud extension's
		// workspace-install read `cache: false` and skip writing
		// .putnami/cache.json.
		//
		// Both spellings of one fact. `no-cache` is the framework's own
		// name for the global; `cache: false` is what an SDK flag parser produces
		// from a `--no-cache` token (tooling/extension-sdk/cli.ParseFlags) and
		// therefore the only name a manifest-declared `cache` boolean reads. The
		// host consumes the token before the extension can parse it, so it has to
		// deliver the value under the name the extension asks for; delivering only
		// `no-cache` is how an explicit `--no-cache` ran WARM inside the extension.
		// Both stay OUT of cache keys and run markers: ExtensionParams is the
		// execution-only overlay (RunRequest.ExtensionParams), which is also why
		// this is not gated on a declared flag surface the way the interactive
		// path's copy is — the overlay is run-wide, and a task that never declared
		// `cache` ignores it exactly as it already ignores `no-cache`.
		extensionParams["no-cache"] = true
		extensionParams["cache"] = false
	}

	// StoreBudget is the in-run half of the store budget;
	// boundMachineCachesAfterRun holds the post-build half, and both are off
	// with caching (a nil cache, or a relocated verification store, arms no
	// budget). It is armed in this literal, as the run starts: its creation is
	// the run's protection boundary, and an in-run collection pass spares every
	// entry used at or after it.
	result := scheduler.RunPlan(ctx, scheduler.RunRequest{
		Workspace:                      ws,
		Reloaded:                       req.reload.plan(),
		Plan:                           planned,
		CommandParams:                  req.CommandParams,
		ExtensionParams:                extensionParams,
		Config:                         schedCfg,
		Renderer:                       renderer,
		Cache:                          schedulerCache,
		Remote:                         schedulerRemote(remote),
		StoreBudget:                    store.NewRunBudget(wsRoot, req.storeRoot.Resolve(req.WorkspaceRoot), store.ConfigFromWorkspace(req.Config), cache.Store()),
		SessionEvents:                  sessionEvents,
		OpeningSessionEvents:           req.selectionEvidence.openingEvents,
		ProcessCapabilityAuthorization: req.processCapabilityAuthorization,
		InternalJobs:                   req.internalJobs,
	})
	if recordErr := output.SessionRecordingError(renderer); recordErr != nil {
		iox.Fprintf(os.Stderr, "putnami: session recording incomplete: %v\n", recordErr)
	}

	if prof.IsEnabled() {
		if err := prof.Write(req.Global.TraceProfile); err != nil {
			iox.Fprintf(os.Stderr, "putnami: write profile: %v\n", err)
		} else if req.Global.Verbose {
			iox.Fprintf(os.Stderr, "  Profile written to %s\n", req.Global.TraceProfile)
		}
	}

	// A supervised serve run's stderr is its serve log, which carries its tasks
	// alone: the supervisor reports its own session, so the run-level reports
	// below stay off it. The session document still records the tuning and
	// the cache summary.
	if !SupervisedServe(&req.Global) {
		// Surface the scheduler tuning decision and DAG wait metrics.
		// Verbose/debug summarize the selected parallelism; debug and
		// --trace-profile add the critical path and ready wait so profiling
		// needs no external trace analysis.
		reportSchedulerTuning(os.Stderr, &req.Global, result.Tuning)

		// Surface the remote build cache's payoff (hits, time saved vs spent).
		// The summary is the only signal that the cache helped, so it shows
		// whenever the cache did work, not just under verbose.
		reportCacheSummary(os.Stderr, &req.Global, result.Cache)

		// Where the run's orchestration time and CPU went, under the same
		// switches as the critical path. It is information: it fails nothing.
		reportOrchestration(os.Stderr, &req.Global, result)

		// The size of the change and the mixed-intent warning come last, where
		// a reader of the gate looks for its outcome. Both are information: the
		// exit code is the run's alone.
		iox.Fprint(os.Stderr, req.selectionEvidence.closingNotes)
	}

	// A run with a result that names an unavailable service, such as a test
	// run that skipped its database suites, records no successful-run marker:
	// the marker claims that everything the command covers passed at HEAD, so
	// a later bare run, once the service answers, would select only what
	// changed since and never run those suites.
	unavailable := slices.ContainsFunc(slices.Collect(maps.Values(result.Results)), cachekey.ResultNamesUnavailableService)
	if result.Success && !req.settling && shouldRecordSuccessfulBuild(req) && !unavailable {
		recordSuccessfulBuild(sessStore, ws, wsRoot, req.Commands, req.runMarkerParams(), req.Global.Debug, remote, observedRunMarkerSHA(req))
	}

	if session != nil {
		// The recorded session is the v2 document, and only that.
		// cacheSummary keeps the local-only run's typed-nil snapshot out of the
		// any-typed member, which would otherwise defeat omitempty and write
		// "cache": null instead of omitting it.
		run := machine.RunOfTasks(result.Session, result.Tasks)
		finalizeErr := session.FinalizeV2WithCoverage(
			recordedSessionDocument(run, req, session.ID, result.Tuning, cacheSummary(result.Cache)),
			wsRoot, req.Global.Baseline, req.CommandParams,
			planned, result.Results, result.Session, versionInfo.Primary())
		// The spec gate's decided record, persisted beside the session
		// documents so `specs verify --session` replays what the finalizer
		// decided. It is written before reporting ends, so the session
		// reporter sends it after the event stream. Best-effort like
		// everything here: the sanction already happened inside the
		// reduction, so losing the audit file never changes the verdict.
		if req.specGate != nil {
			_ = session.WriteSpecVerification(req.specGate.record)
		}
		finishSessionReporting(ctx, req, reporter, session, finalizeErr)
		// `latest` names the user's last build, and every `--session latest`
		// reader resolves it. An adapter whose runs are not the user's build must
		// therefore stay OUT of the rotation, or an audit run landing after a
		// human's build silently becomes the session those readers open — and
		// session metadata carries no origin field, so nobody can tell
		// afterwards. The session itself is still written and still listed by
		// `putnami sessions`; only the pointer is withheld.
		if !req.EphemeralSession {
			_ = sessStore.UpdateLatest(session)
		}
		_ = sessStore.Prune()
		// The run's contracted bilan, synthesized from the same run
		// view the session was written from and recorded beside it. It comes last
		// and is best-effort like FinalizeV2 above: the report is a projection,
		// never an input, so a missing one is a missing file and never a failed run.
		_ = writeRunReport(wsRoot, session, run, req, result.Tuning, result.Cache)
	}

	if !req.settling {
		boundMachineCachesAfterRun(req, ws, extensions, cache != nil)
	}

	return SessionResult{
		ExitCode: sessionExitCode(result.Session, func() (int, bool) {
			// A once-workload command forwards the workload's exact exit code so
			// callers can assert specific gate codes (e.g. a migration returning 3).
			// Its job reports it in its result data; the generic failure code stands
			// when a build step failed before the workload ran.
			if !isRunMode {
				return 0, false
			}
			return runForwardedExitCode(planned, result.Results)
		}),
		Session: result.Session,
		Results: result.Results,
	}
}

// boundMachineCachesAfterRun is the post-run half of every machine cache's
// budget: the build store, the artifact store and each extension's own
// language caches. The build store's in-run half is RunRequest.StoreBudget;
// this pass also records the usage the next run's in-run budget starts from.
// cachingOn is false under --no-cache.
func boundMachineCachesAfterRun(req *Request, ws *workspace.Workspace, extensions []*extension.ExtensionDescription, cachingOn bool) {
	// Opportunistically bound the shared global store's disk use. Throttled to
	// at most once per machine per hour, non-blocking (it never waits for a busy
	// store), and best-effort. While it evicts from a store it holds that
	// store's exclusive lock, in sections of about 200 ms, and other sessions'
	// lookups, publishes and restores on it wait for those. Skipped when caching
	// is disabled (the user opted out).
	if cachingOn {
		store.MaybeOpportunisticGC(req.WorkspaceRoot, store.ConfigFromWorkspace(req.Config))
		artifactstore.MaybeOpportunisticGC(store.ResolveArtifactStoreRoot(req.WorkspaceRoot))
	}
	// A lifecycle run triggers no opportunistic machine-cache collection on exit
	// (Request.WorkspaceLifecycle note 4): `putnami install` populates those
	// caches, and GC-ing them on the way out is both new behavior and the wrong
	// moment for it.
	if !req.WorkspaceLifecycle {
		// The language caches remain active even when Putnami's action cache is
		// disabled, so they are bounded independently — but core no longer knows
		// which caches those are. It knows only which extensions declare a
		// `cache-gc` command. Throttled to at most once
		// per extension per hour and started detached, so a finishing run never
		// waits on a cache walk.
		hooks.MaybeOpportunisticCacheGC(ws, extensions, hooks.OpportunisticCacheGCInterval)
	}
}

// cacheSummary is the v2 session document's cache member. The branch is the
// point: boxing a local-only run's typed-nil snapshot into an any-typed member
// defeats omitempty and records "cache": null instead of omitting it, so the
// nil has to be returned untyped. (The v1 session writer guarded the same trap
// with a conditional SetCache call; both it and that path are deleted, and this
// is the one guard left.)
func cacheSummary(cache *scheduler.CacheStatsSnapshot) any {
	if cache == nil {
		return nil
	}
	return cache
}

// sessionExitCode derives the process exit code from the canonical reduction.
// It is the single derivation: the run verdict it reads is
// SessionResult.Success, the same strict predicate that decides
// SchedulerResult.Success and the recorded session's stats.
//
// forwarded supplies `putnami run`'s workload code, consulted only once the run
// is already a failure.
//
// An ABORT wins over a failure here: the process code has to say "someone
// stopped this" (130) rather than bucket a killed run with a genuine build
// failure. The v2 envelope agrees — status "aborted", exitCode 130 — while still
// counting and listing the failures the run collected (machine.Run.Summary):
// one reduction, one precedence, on both the process and the wire.
func sessionExitCode(session *scheduler.SessionResult, forwarded func() (int, bool)) int {
	if session.Aborted {
		return ExitSignalReceived
	}
	if session.Success() {
		return ExitSuccess
	}
	if forwarded != nil {
		if code, ok := forwarded(); ok {
			return code
		}
	}
	return ExitError
}

func attachResultFinalizers(schedCfg *scheduler.SchedulerConfig, resultFinalizers []func(map[string]*scheduler.JobResult)) {
	if len(resultFinalizers) == 0 {
		return
	}
	schedCfg.FinalizeResults = func(results map[string]*scheduler.JobResult) {
		for _, finalize := range resultFinalizers {
			if finalize != nil {
				finalize(results)
			}
		}
	}
}

// runForwardedExitCode returns the first non-zero exit code reported by the
// workload of a job whose resolved traits declare the once workload, so the
// CLI process can exit with it. It returns (0, false) when no such workload
// reported a non-zero code (e.g. an upstream build step failed before the
// workload ran), leaving the caller to use the generic failure code.
func runForwardedExitCode(planned []*scheduler.ScheduledJob, results map[string]*scheduler.JobResult) (int, bool) {
	for _, job := range planned {
		if job == nil || job.JobDef == nil || job.JobDef.Traits.Workload != extension.WorkloadOnce {
			continue
		}
		res, ok := results[job.Key()]
		if !ok || res == nil || res.Data == nil {
			continue
		}
		raw, ok := res.Data["exit-code"]
		if !ok {
			continue
		}
		if code := exitCodeFromData(raw); code != 0 {
			return code, true
		}
	}
	return 0, false
}

// exitCodeFromData coerces a JSONL result-data value (decoded as float64 for
// numbers) into an int exit code.
func exitCodeFromData(raw any) int {
	switch v := raw.(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	default:
		return 0
	}
}

// A run that stops after it loaded the workspace and before its plan executes
// still records a session when a session reporter or a machine output reads
// it: the session holds one failed step that carries the message the run
// wrote on stderr, so a reader of the session names the cause. The step runs
// in-process, keys nothing and stores no cache entry, and the run keeps the
// exit code it had. A stop of the release-set preparation is reported as the
// coordinator (publication.ReleaseSetCoordinatorJob), whose work it is; any
// other stop as a plan step (stopBeforeExecution).

// EarlyStopDiagnosticCode is the code of the diagnostic the failed step of an
// early stop carries.
const EarlyStopDiagnosticCode = "cli.run_stopped_before_execution"

// earlyStopPlanKind is the task kind of the step that stands for a planning
// stage that stopped the run.
const earlyStopPlanKind = "plan"

// stageStopFormat is the message of a planning stage that stopped the run
// without writing a cause: the stage, then the exit code.
const stageStopFormat = "%s stopped the run with exit code %d"

// earlyStopProject is the internal project of a planning stop. Its ID names
// no workspace project, whose IDs start with "/".
var earlyStopProject = &workspace.Project{ID: "putnami", Name: "putnami", Path: ".putnami/internal/plan"}

var earlyStopExtension = &extension.ExtensionDescription{Name: "@putnami/cli", Version: "internal"}

// stopBeforeExecution returns the result of a run that stops before its plan
// executes, with exit code code. When a session reporter or a machine output
// reads the run, and the run records sessions at all, it first executes a
// session whose one step is job, failed with message, without the scratch
// lease and without any cache, so it also reports a failure to take either
// (Engine.execute). A nil job is the step
// of a planning stage: <command>~plan of the internal project putnami, of
// kind plan, for the first command the run names.
func (e *Engine) stopBeforeExecution(
	ctx context.Context,
	req *Request,
	ws *workspace.Workspace,
	discovered *extension.DiscoveryResult,
	projects []*workspace.Project,
	cache *store.CacheManager,
	sink EventSink,
	job *scheduler.ScheduledJob,
	code int,
	message string,
) SessionResult {
	stopped := SessionResult{ExitCode: code, Projects: projects}
	if ws == nil || discovered == nil || req.WorkspaceLifecycle || req.settling || req.previewsOnly() || req.Global.Watch {
		return stopped
	}
	if !machineOutputRequested(req) && len(sessionreporter.Selected(ctx)) == 0 {
		return stopped
	}
	if cache == nil {
		cache = newRunCacheManager(req, ws)
	}
	if job == nil {
		command := "run"
		if len(req.Commands) > 0 {
			command = req.Commands[0]
		}
		job = &scheduler.ScheduledJob{
			Project:   earlyStopProject,
			Extension: earlyStopExtension,
			JobDef: &extension.JobDefinition{
				ExtensionName: earlyStopExtension.Name,
				Name:          command + "~plan",
				CommandName:   command,
				Kind:          earlyStopPlanKind,
				Cache:         false,
			},
		}
	}
	req.internalJobs = map[string]scheduler.InternalJobRunner{
		job.Key(): func(context.Context, map[string]*scheduler.JobResult) *scheduler.JobResult {
			return &scheduler.JobResult{
				Status: "failed",
				Error:  &scheduler.JobError{Message: message},
				Events: []scheduler.RawJobEvent{{
					Version: runtimeproto.MaxKnownProtocolVersion,
					Type:    scheduler.EventTypeDiagnostic,
					Message: message,
					Data: map[string]any{
						"severity": string(runtimeproto.SeverityError),
						"message":  message,
						"code":     EarlyStopDiagnosticCode,
						"phase":    earlyStopPlanKind,
					},
				}},
			}
		},
	}
	// The session neither takes the scratch lease nor reads a cache, local or
	// remote: its one step writes no output and keys nothing, so a stop of
	// either still reaches the session store and the reporter.
	req.Global.NoCache = true
	result := e.executeSession(ctx, req, ws, projects, discovered, []*scheduler.ScheduledJob{job}, cache, sink)
	result.ExitCode, result.Projects = code, projects
	return result
}
