package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	protocolcli "go.putnami.dev/protocol/cli"
	doctor "go.putnami.dev/protocol/doctor"
	extensionproto "go.putnami.dev/protocol/extension"
	features "go.putnami.dev/protocol/features"
	protocoljob "go.putnami.dev/protocol/job"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/git"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/inputresolve"
	"go.putnami.dev/tooling/cli/internal/jobs/planner"
	"go.putnami.dev/tooling/cli/internal/jobs/rootshare"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/lockfile"
	"go.putnami.dev/tooling/cli/internal/runcredential"
	"go.putnami.dev/tooling/cli/internal/specgate"
	internalworkspace "go.putnami.dev/tooling/cli/internal/workspace"
)

// An unchanged run that a machine worker serves is answered from memory. The worker decides whether a request is answerable, from its
// journal and the witnesses the journal does not see (internal/machineproc),
// and the scheduler answers a plan from the record the held run's plan left
// (scheduler.HeldRuns). This file is the engine's half. A run that may be
// held keeps what its phases 1 to 3 computed: the loaded workspace, the
// discovered extensions, the selection, the plan, and the flags and
// parameters they resolved. A later run of the same request, decided
// answerable, takes them instead of computing them: it opens no file index
// or input record (which holds the release baselines too), and runs no
// workspace load, runtime synchronization, probe, selection or plan. Phase 4 runs as in any run, on
// the held values: the session is recorded by the usual machinery, and the
// scheduler answers the plan from its own record. A process that is no worker
// holds nothing, and every run computes.

// HeldRuns is the memory of the machine worker this process is, as the engine
// reads it. The worker installs it with ServeHeldRuns: the engine does not
// import the machine process, which implements this interface without naming
// it.
type HeldRuns interface {
	// TakeRun returns what the held run's engine run at the same position
	// computed, for the next engine run in the workspace at root, or nil: for
	// a run the worker did not decide answerable, once anything the decision
	// witnessed moved, and once anything of the run was computed.
	TakeRun(root string) any
	// KeepRun hands the worker what the engine run TakeRun was called for
	// computed, nil when it leaves nothing a later run may be answered with,
	// and whether it was answered from what TakeRun returned.
	KeepRun(root string, record any, skipped bool)
	// PeekRun returns what TakeRun would return now, under the same check of
	// what the decision witnessed, without taking the engine run's position.
	PeekRun(root string) any
	// Reused tells the worker whether the engine run in root took step from
	// what the held run computed (held) or computed it: "versions", the
	// version snapshot, and "finalizers", what the finalizers did.
	Reused(root, step string, held bool)
	// Witness is the stat of path as the worker's witnesses hold it, an
	// absent path's included. A run that may be held takes it of each path
	// its discovery probes for an extension, before discovery reads it.
	Witness(path string) string
}

// versionSnapshot is the version snapshot Engine.Run would read from Git now.
// In a machine worker, an engine run of a request the worker decided
// answerable takes the one the held run's engine run at the same position
// read, when that run read it itself: HEAD, the refs, the index's entries,
// Git's configuration and the worktree it reads are what the decision
// witnessed, and the worker checks them again before it offers it. Anything
// missing, and every run outside a worker, reads Git.
func versionSnapshot(req *Request) (*git.VersionInfo, error) {
	heldRuns.Lock()
	memory := heldRuns.memory
	heldRuns.Unlock()
	if memory == nil || req.WorkspaceRoot == "" || !req.mayHold() {
		return captureVersionSnapshot(req.WorkspaceRoot)
	}
	if held, ok := memory.PeekRun(req.WorkspaceRoot).(*heldRun); ok && held.complete && held.captured &&
		held.snapshot != nil && held.root == req.WorkspaceRoot {
		memory.Reused(req.WorkspaceRoot, "versions", true)
		snapshot := *held.snapshot
		return &snapshot, nil
	}
	memory.Reused(req.WorkspaceRoot, "versions", false)
	return captureVersionSnapshot(req.WorkspaceRoot)
}

// heldRuns is the memory ServeHeldRuns installed, nil outside a worker.
var heldRuns struct {
	sync.Mutex
	memory HeldRuns
}

// ServeHeldRuns installs the memory of the machine worker this process is.
// Only a worker calls it, before it serves its first run: a run in its own
// process, in CI or with the machine process off is never answered from
// memory.
func ServeHeldRuns(memory HeldRuns) {
	heldRuns.Lock()
	heldRuns.memory = memory
	heldRuns.Unlock()
}

// heldRun is what an engine run leaves a worker to hold.
//
// Its first half is the request as the adapter built it, before the run
// resolved anything, and the version snapshot the run took before its hooks:
// a later run is answered from the second half only when it asks the same.
// The worker's decision witnessed everything else phases 1 to 3 read: the
// request's environment, the worktree, Git and the Putnami home (holdPlanned
// drops a run that reads anything more).
//
// The second half is what phases 1 to 3 computed, and phase 4 reads. The
// worker holds it only from a run whose plan the scheduler answered from a
// record, so no task execution ever touched these values; phase 4 reads
// them, and a run in a worker is the only one that uses them.
type heldRun struct {
	root         string
	config       *wsproto.Config
	commands     []string
	params       extensionmodel.ParamMap
	markerParams extensionmodel.ParamMap
	flags        GlobalFlags
	hooks        *wsproto.HooksConfig
	detached     bool
	ephemeral    bool
	snapshot     *git.VersionInfo
	// captured says Engine.Run read the snapshot itself rather than take the
	// adapter's: only such a snapshot is reused in place of reading Git.
	captured bool
	// witnesses are the stats of each directory the run's discovery probed
	// for an extension, of the manifest and putnami.json there, present or
	// absent, each taken before discovery read it (witnessDiscovery). No
	// journal sees one outside the worktree, nor a link in its .putnami to a
	// stored one: the worker offers nothing of the held run once one moved.
	witnesses map[string]string

	run             *plannedRun
	resolved        GlobalFlags
	renamed         extensionmodel.ParamMap
	selection       *protocoljob.Selection
	evidence        selectionEvidence
	noCacheProjects map[string]bool
	versions        cachekey.RunVersions
	versionsErr     error
	// finalizers is what phase 4's finalizers did, which an answer replays,
	// or nil when it cannot (holdFinalizers).
	finalizers *heldFinalizers
	// stdout and stderr are what phases 1 to 3 printed that the answer prints
	// again: the engine's human notices, the probe's diagnostics and the
	// impacted selection's fallback explanation.
	stdout, stderr bytes.Buffer
	// complete says phase 4 took what phases 1 to 3 computed (holdPlanned).
	complete bool
	// reads is what phases 1 to 3 read of the worktree beyond the
	// configuration files, which a changed tree is weighed against
	// (heldRun.answersChanged); nil, with unreadable saying why, when it cannot be.
	reads      *planningReads
	unreadable string
	// activation stops the collection of what the plan's step activation
	// answers read, which a run that may be held starts before phase 1.
	activation func() *internalworkspace.ActivationReads
	// units are the per-project units the plan used (planner.Units), which a
	// run on a tree where only project configurations changed plans from.
	units *planner.Units
}

// run is the run between the before and after hooks. In a machine worker, an
// engine run that the worker offers what the held run's engine run at the
// same position computed, and that asks what that run asked, is answered from
// it (answerHeld); any other run runs its lifecycle, and leaves the worker
// what it computed when a later run may be answered with it. Outside a
// worker, it is the lifecycle.
func (e *Engine) run(ctx context.Context, req *Request, sink EventSink) (SessionResult, error) {
	heldRuns.Lock()
	memory := heldRuns.memory
	heldRuns.Unlock()
	if memory == nil || req.WorkspaceRoot == "" {
		return e.lifecycle(ctx, req, sink)
	}
	root := req.WorkspaceRoot
	var asked *heldRun
	if req.mayHold() {
		asked = &heldRun{
			root: root, config: req.Config, commands: req.Commands, params: req.CommandParams,
			markerParams: req.RunMarkerParams, flags: req.Global, hooks: req.Hooks,
			detached: req.DetachedReporting, ephemeral: req.EphemeralSession, snapshot: req.VersionSnapshot,
			captured: req.snapshotCaptured,
		}
	}
	// Every engine run takes and keeps, so the worker pairs the held run's
	// engine runs with this one's by position.
	if held, ok := memory.TakeRun(root).(*heldRun); ok && asked != nil && held.complete && held.asks(asked) {
		result, err := e.answerHeld(ctx, req, held, sink, false)
		var record any
		if err == nil && result.ExitCode == ExitSuccess {
			record = held
		}
		memory.Reused(root, "finalizers", req.finalizersReplayed)
		memory.KeepRun(root, record, true)
		reportSettleable(memory, root, req, true)
		return result, err
	}
	// On a changed tree, phases 1 to 3 are taken from the held run when no
	// changed path reaches them (heldRun.answersChanged). Its plan then executes
	// what the change reaches, so this run leaves the worker nothing of them
	// to hold: what a later run reuses was never touched by an execution.
	if c, ok := memory.(HeldChanged); ok && asked != nil {
		record, changed := c.TakeChangedRun(root)
		held, _ := record.(*heldRun)
		reason, probed, configs := "the worker offers no held run", "", []string(nil)
		if held != nil {
			// A lock change is weighed by what it moves (held_lock.go).
			var move lockfile.HostMove
			var base []byte
			changedBefore := changed
			changed, move, base = withoutLockMove(memory, root, changed)
			reason, probed, configs = held.answersChanged(asked, changed)
			// A step activation answer that read the lock is reached by its
			// change, whatever the change moved.
			if reason == "" && len(changed) < len(changedBefore) {
				if path := held.reads.activation.Reached(changedBefore); path != "" {
					reason = "a step activation answer read a changed path: " + path
				}
			}
			if store := toolchainStoreMoved(memory, root); reason == "" && (len(move.Toolchains) > 0 || store) {
				reason = "a project configuration changed with the toolchain pins"
				if len(configs) == 0 {
					reason = resolveMovedToolchains(ctx, req, held, base, store)
				}
			}
			// The probe answers again when the lock it read moved.
			lockMoved := move.Replan == "" && slices.Contains(changedBefore, lockPath(root))
			if reason == "" && probed == "" && lockMoved && held.reads.metadata.ReadsPath(lockfile.LockFilename) {
				probed = lockPath(root)
			}
		}
		if reason == "" && len(configs) > 0 {
			result, reloadReason, err := e.runReloaded(ctx, req, held, configs, sink)
			if reloadReason == "" {
				memory.Reused(root, "finalizers", false)
				memory.KeepRun(root, nil, true)
				reportSettleable(memory, root, req, true)
				return result, err
			}
			reason = reloadReason
		}
		if reason == "" && probed != "" {
			reason = e.reprobed(ctx, req, held, probed)
		}
		if reason == "" {
			if planning, ok := memory.(HeldPlanning); ok {
				planning.Planned(root, planFingerprint(held.run), true)
			}
			result, err := e.answerHeld(ctx, req, held, sink, true)
			memory.Reused(root, "finalizers", false)
			memory.KeepRun(root, nil, true)
			reportSettleable(memory, root, req, true)
			return result, err
		}
		if record != nil {
			c.Replanned(root, reason)
		}
	}
	req.hold = asked
	if asked != nil {
		asked.activation = internalworkspace.CollectActivationReads()
		defer asked.activation()
	}
	result, err := e.lifecycle(ctx, req, sink)
	var record any
	shaped := req.hold != nil && req.hold.complete
	if shaped && err == nil && result.ExitCode == ExitSuccess {
		record = req.hold
	}
	req.hold = nil
	if asked != nil {
		memory.Reused(root, "finalizers", false)
	}
	memory.KeepRun(root, record, false)
	reportSettleable(memory, root, req, shaped)
	return result, err
}

// HeldSettling is the optional half of HeldRuns that a worker which settles
// implements. A worker that could not hold the run it served (the run executed
// tasks, or the tree had changed) settles it once the run returned: it runs
// the same request again in the background, answer-only, and holds that run
// (internal/machineproc). Settling says whether the engine run in root is part
// of that settling run; Settleable tells the worker whether an engine run of
// the request it serves had the shape a held run has (holdPlanned), with no
// hook, so that settling it may hold it and runs nothing but lookups.
type HeldSettling interface {
	Settling(root string) bool
	Settleable(root string, ok bool)
}

// heldReading is the optional half of HeldRuns a worker that reports what a
// run read implements: FileReads hands it what the engine run's file index
// answered from its record and what it read, which `putnami machine status`
// shows and the machine process's tests hold.
type heldReading interface {
	FileReads(root string, digests, reads int)
}

// reportSettleable tells memory whether the engine run of req had a held
// run's shape, with no hook configured. A workspace lifecycle run, the
// first-use install a job command runs before its own engine run, tells
// nothing: a settling run installs nothing (App.Run), and an install the next
// run of the user's makes writes the worktree, which withdraws what the
// worker holds.
func reportSettleable(memory HeldRuns, root string, req *Request, shaped bool) {
	if req.WorkspaceLifecycle {
		return
	}
	if s, ok := memory.(HeldSettling); ok {
		s.Settleable(root, shaped && !hooksConfigured(req.Hooks, req.Commands))
	}
}

// hooksConfigured says whether hooks runs a command around a run of commands:
// a CLI hook, or a hook of one of commands. A settling run runs none, so a
// run that has one is never settled.
func hooksConfigured(hooks *wsproto.HooksConfig, commands []string) bool {
	if hooks == nil {
		return false
	}
	phases := []*wsproto.HookPhaseConfig{hooks.CLI}
	for _, command := range commands {
		phases = append(phases, hooks.Commands[command])
	}
	for _, phase := range phases {
		if phase != nil && (len(phase.Before) > 0 || len(phase.After) > 0) {
			return true
		}
	}
	return false
}

// Witnesses are the stats of the extension manifests and roots the run's
// discovery read, which the worker checks before it offers the held run.
func (h *heldRun) Witnesses() map[string]string { return h.witnesses }

// witnessDiscovery takes into the hold of a run that may be held what
// extension.WitnessProbes took while discovery ran, probes: the stat of each
// directory discovery probed for an extension, and of the manifest and
// putnami.json there, each taken before discovery read it, and taken also
// where no extension lies, so one that arrives there later moves it. A path
// keeps its first stat. A run whose discovery loaded or skipped an extension
// none of those stats witnesses is not held: a stat taken now, after the
// read, would vouch for what the read may not have seen. Nor is a run that
// discovered a local-source extension outside the workspace's own path
// extensions whose runtime is prepared from its inputs: the runtime's digest
// reads those inputs, which no witness covers.
func (req *Request) witnessDiscovery(discovered *extension.DiscoveryResult, probes map[string]string) {
	heldRuns.Lock()
	memory := heldRuns.memory
	heldRuns.Unlock()
	h := req.hold
	if memory == nil || h == nil || h.complete || discovered == nil {
		return
	}
	roots := make([]string, 0, len(discovered.Extensions)+len(discovered.Skipped))
	for _, ext := range discovered.Extensions {
		if ext == nil {
			continue
		}
		if ext.LocalSource && ext.Runtime != nil && ext.Runtime.Prepare != nil &&
			!extension.WorkspacePathExtension(req.WorkspaceRoot, ext) {
			req.hold = nil
			return
		}
		roots = append(roots, ext.Path)
	}
	for _, skipped := range discovered.Skipped {
		roots = append(roots, skipped.Path)
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		for _, path := range []string{filepath.Join(root, extensionproto.ManifestFilename), filepath.Clean(root)} {
			if _, ok := probes[path]; !ok {
				req.hold = nil
				return
			}
		}
	}
	if h.witnesses == nil {
		h.witnesses = make(map[string]string, len(probes))
	}
	for path, witness := range probes {
		if _, ok := h.witnesses[path]; !ok {
			h.witnesses[path] = witness
		}
	}
}

// heldFinalizers is what the finalizers of a held run did: in a run that may
// be held, the spec gate is the only finalizer held (holdPlanned drops a run
// with a publication guard, a release set or a publish; the evidence verdict
// is run again, replay), and gate says it was attached, with the record it
// collected (nil when it had nothing to evaluate). Its warnings and sanctions
// are functions of that record and the results, which an answer holds equal.
type heldFinalizers struct {
	gate   bool
	record *features.SpecVerificationRecord
}

// holdFinalizers is what a run that may be held holds of what its finalizers
// did, or nil when an answer could not replay it: a finalizer other than the
// spec gate and the evidence verdict (onlyGate is false), a gate whose
// collection failed or never ran, one whose verdicts read the clock (a
// rolling window goes stale with time), and one whose recovery read a cache
// entry, which the store or the remote cache answered and no witness of the
// decision covers. Everything else the gate read is the held run's
// workspace, plan and results.
func holdFinalizers(onlyGate, gate bool, outcome *specGateOutcome, recovery *cachedObservationRecovery) *heldFinalizers {
	switch {
	case !onlyGate:
		return nil
	case !gate:
		return &heldFinalizers{}
	case outcome == nil || !outcome.collected || outcome.clock || (recovery != nil && recovery.plans.Load() > 0):
		return nil
	}
	return &heldFinalizers{gate: true, record: outcome.record}
}

// replay is what an answered run's finalizers do when the scheduler answers
// its plan from the held record: the spec gate's held record, with this
// run's time, its warnings and sanctions applied to the answered results as
// the gate applied them, and the record written beside the session as any
// gate's is. The evidence verdict, nil when the run attached none, then runs
// on the answered results as it runs after the gate in any run: it reads
// those results and the fragment files their tasks left in the worktree,
// which the worker's journal covers.
func (h *heldFinalizers) replay(req *Request, evidenceVerdict func(map[string]*jobmodel.JobResult)) func(map[string]*jobmodel.JobResult) {
	return func(results map[string]*jobmodel.JobResult) {
		req.finalizersReplayed = true
		if h.gate {
			var record *features.SpecVerificationRecord
			if h.record != nil {
				copied := *h.record
				copied.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
				record = &copied
			}
			req.specGate.record, req.specGate.collected = record, true
			req.specGate.applied = sanctionSpecGate(record, results, specgate.ChecksDetail(req.Global.Output, req.Global.Verbose || req.Global.Debug))
		}
		if evidenceVerdict != nil {
			evidenceVerdict(results)
		}
	}
}

// mayHold says whether a run of req's shape may be held at all: one that
// executes its plan, once, in this process, with the cache on and no debug
// output that an answer would not print again.
func (req *Request) mayHold() bool {
	g := req.Global
	return !req.WorkspaceLifecycle && req.CacheVerification == nil &&
		req.PlanExtension == nil && req.PlanExtensions == nil && !req.watchIteration &&
		len(req.ServeProcessEnv) == 0 && !req.ExecutesUnderDryRun && !runcredential.Hosted() &&
		!g.Plan && !g.DryRun && !g.Watch && !g.Debug && !g.NoCache && g.ServeEnv == ""
}

// asks says whether asked, the request of a later run, asks what h was asked:
// the same workspace, configuration, commands, parameters, flags and hooks,
// with the same version snapshot, read the same way.
func (h *heldRun) asks(asked *heldRun) bool {
	return h.root == asked.root && slices.Equal(h.commands, asked.commands) &&
		h.detached == asked.detached && h.ephemeral == asked.ephemeral && h.captured == asked.captured &&
		reflect.DeepEqual(h.flags, asked.flags) && reflect.DeepEqual(h.params, asked.params) &&
		reflect.DeepEqual(h.markerParams, asked.markerParams) && reflect.DeepEqual(h.hooks, asked.hooks) &&
		reflect.DeepEqual(h.config, asked.config) && reflect.DeepEqual(h.snapshot, asked.snapshot)
}

// holdPlanned completes the run's hold with what phases 1 to 3 computed, or
// drops it. It drops a run whose phases read what the worker's decision does
// not witness: a release set's channels, the successful-run markers a bare selection reads, a production preflight. It
// drops one whose phase 4 an answer would not replay as it ran: a
// framework-owned job, a capability authorization, the publication guard's
// failure, a workload that streams or watches. And it drops one that prints
// debug output or refuses the cache.
func (req *Request) holdPlanned(run *plannedRun) {
	h := req.hold
	if h == nil {
		return
	}
	serve, once := workloadModes(run.discovered.Extensions, req.Commands)
	options := run.options
	if run.releaseSet != nil || options.Publishes || options.PlannedPublish ||
		options.ConsumesReleaseSet || len(run.unpublished) > 0 || len(run.unannounced) > 0 ||
		len(req.internalJobs) > 0 || req.processCapabilityAuthorization != nil || req.confirmsReleaseSetHead ||
		req.Global.AutoSelected || req.Global.Debug || req.Global.NoCache || serve || once ||
		doctor.Profile(req.Global.EnvProfile) == doctor.ProfileProduction {
		req.hold = nil
		return
	}
	h.run, h.resolved, h.renamed = run, req.Global, req.CommandParams
	h.selection, h.evidence, h.noCacheProjects = req.selection, req.selectionEvidence, req.noCacheProjects
	h.versions, h.versionsErr = req.versions, req.versionsErr
	h.units = req.planUnits
	var activation *internalworkspace.ActivationReads
	if h.activation != nil {
		activation = h.activation()
	}
	h.reads, h.unreadable = collectPlanningReads(run, req.probeSnapshot, activation)
	h.complete = true
	heldRuns.Lock()
	planning, ok := heldRuns.memory.(HeldPlanning)
	heldRuns.Unlock()
	if ok {
		planning.Planned(req.WorkspaceRoot, planFingerprint(run), false)
	}
}

// HeldPlanning is the optional half of HeldRuns a worker that checks a plan
// taken from the held run on a changed tree implements: Planned hands it the
// fingerprint of each plan an engine run hands the scheduler, taken from the
// held run (reused) or computed by a run that may be held. The settling run
// that follows a reused plan plans the tree itself, and a fingerprint that
// differs withdraws everything the worker holds.
//
// Reprobed tells it which providers the probe asked again on a changed tree
// before the engine run took the held phases (reprobed).
type HeldPlanning interface {
	Planned(root, fingerprint string, reused bool)
	Reprobed(root string, providers []string)
}

// planFingerprint is the digest of what run's phases 1 to 3 computed that a
// key or an execution reads: the workspace identity, and each planned job's
// key, dependencies, ordering, definition and step, its extension's identity
// and runtime digest, and its project's metadata digest.
func planFingerprint(run *plannedRun) string {
	h := sha256.New()
	if run.ws != nil {
		iox.Fprint(h, run.ws.IdentityDigest()+"\x00")
	}
	for _, job := range run.planned {
		if job == nil {
			continue
		}
		definition, err := json.Marshal(struct {
			Key            string
			DependsOn      []string
			SerializeAfter []string
			Def            any
			Step           any
		}{job.Key(), job.DependsOn, job.SerializeAfter, job.JobDef, job.Step})
		if err != nil {
			// A plan whose jobs do not encode has no fingerprint two runs can
			// share: a settling run then never finds it equal.
			return "unencodable: " + err.Error()
		}
		h.Write(definition)
		if job.Extension != nil {
			iox.Fprint(h, "\x00"+job.Extension.Name+"@"+job.Extension.Version+"\x00"+job.Extension.RuntimeDigest)
		}
		if job.Project != nil && run.ws != nil {
			iox.Fprint(h, "\x00"+run.ws.MetadataDigestFor(job.Project))
		}
		iox.Fprint(h, "\x01")
	}
	return hex.EncodeToString(h.Sum(nil))
}

// notices returns w, which also records what is written to it into the hold
// while phases 1 to 3 run: into its stderr when stderr is set, its stdout
// otherwise. A nil or complete hold records nothing.
func (h *heldRun) notices(w io.Writer, stderr bool) io.Writer {
	if h == nil || h.complete {
		return w
	}
	if stderr {
		return io.MultiWriter(w, &h.stderr)
	}
	return io.MultiWriter(w, &h.stdout)
}

// answerHeld runs req from what held computed. It opens no file index or
// input record, which an answer reads nothing through and so would not save,
// and runs no workspace load, runtime synchronization, probe,
// selection or plan. It prints what a run of its own prints before phase 4
// (the workspace's warnings, the command-scoped flag validation, the held
// notices), sets on req what phases 1 to 3 resolved, and runs phase 4 on the
// held values.
//
// On a changed tree (changed), it reads the versions again from this run's
// version snapshot, whose dirty hash folds the change, and its finalizers
// run, since the scheduler computes the tasks the change reaches.
func (e *Engine) answerHeld(ctx context.Context, req *Request, held *heldRun, sink EventSink, changed bool) (SessionResult, error) {
	run := held.run
	ApplyEnvOverrides(&req.Global, req.Config)
	reportWorkspaceWarnings(req, run.ws)
	defer req.workspaceWarnings.Flush()
	if req.ValidateCommandFlags != nil {
		if err := req.ValidateCommandFlags(run.discovered, req.Global); err != nil {
			return SessionResult{ExitCode: protocolcli.ExitCodeForError(err)}, err
		}
	}
	req.Global, req.CommandParams = held.resolved, held.renamed
	req.selection, req.selectionEvidence, req.noCacheProjects = held.selection, held.evidence, held.noCacheProjects
	req.versions, req.versionsErr = held.versions, held.versionsErr
	req.heldFinalizers = held.finalizers
	if changed {
		req.versions, req.versionsErr, req.heldFinalizers = nil, nil, nil
	}
	// The answer prepares nothing before phase 4, and what phase 4 prepares
	// it reports. Its input selectors resolve under this run's context.
	req.preparation, req.synchronizedExtensions = &scheduler.PreparationReport{}, run.extensions
	req.inputResolver = inputresolve.New(ctx, run.ws, append(slices.Clone(run.extensions), run.discovered.Extensions...), req.preparation)
	req.rootShares = rootshare.New(ctx, run.ws, append(slices.Clone(run.extensions), run.discovered.Extensions...), req.preparation)
	req.rootShares.Watch(adoptedProbeAnswers(req))
	iox.Fprint(os.Stderr, held.stderr.String())
	iox.Fprint(req.stdout(), held.stdout.String())
	// The settings a toolchain declares follow the environment and its own
	// configuration files, which no witness of the hold sees: ask them again
	// before phase 4 keys the held plan.
	toolchain.RefreshRuntimeToolchainSettings(ctx, run.ws.Root, run.extensions, run.planned, os.Environ())
	return e.executePlanned(ctx, req, run, newRunCacheManager(req, run.ws), sink), nil
}

// A run on a tree changed since the run a machine worker holds takes what the
// held run's phases 1 to 3 computed (the loaded workspace, the discovered
// extensions, the selection and the plan) when no changed path can move them,
// and computes them otherwise (held_run.go answers an unchanged run whole).
// Phase 4 then runs as in any run, on the held plan: the scheduler keys and
// looks up only the tasks the change reaches (scheduler/held_partial.go).
//
// Phases 1 to 3 read, inside the worktree, only:
//
//   - the Putnami configuration files (`putnami.workspace.json`, each
//     `putnami.json`, extension manifests, the lock), and Git's ignore and
//     attributes files, through Git: any path whose name starts with
//     `putnami.`, or is `.gitignore` or `.gitattributes`;
//   - the contract documents a contract binding reads, `schema/openapi.json`;
//   - the probe's metadata inputs, which its snapshot records
//     (internalworkspace.Snapshot.ReadsPath);
//   - what the plan's step activation answers read, which their witnesses
//     record (internalworkspace.ActivationReads);
//   - the sources of the extensions the run discovered in the worktree, and
//     the local module replacements of those whose runtime is prepared from
//     them, which runtime synchronization and the probe's implementation
//     identity read;
//   - Git, for the selection and the version snapshot.
//
// A changed path that is no regular file is a directory, a link or a removed
// entry, which may move a listing any of them read. A selection that reads
// the change (--impacted, a bare command) reads Git. The version snapshot is
// read again on every changed tree: its dirty hash folds the change, and the
// versions the run keys with are resolved from it again. The worker witnesses
// Git's refs, index and configuration outside the worktree: a move there
// computes the run whole.
//
// A run in its own process computes phases 1 to 3 from the same files, so it
// plans what the worker reuses: the machine process decides no key.

// HeldChanged is the optional half of HeldRuns a worker that answers a
// changed tree implements.
type HeldChanged interface {
	// TakeChangedRun returns, for the engine run TakeRun was last called for,
	// what the held run's engine run at the same position computed and the
	// paths of the worktree that changed since that run, absolute; nil when
	// the worker offers none.
	TakeChangedRun(root string) (record any, changed []string)
	// Replanned tells the worker why the engine run in root loaded and
	// planned on a changed tree it was offered the held run for.
	Replanned(root, reason string)
}

// planningReads is what a held run's phases 1 to 3 read of the worktree
// beyond the configuration files every run reads, collected while they ran.
type planningReads struct {
	// metadata is the probe's snapshot of its metadata inputs.
	metadata *internalworkspace.Snapshot
	// activation is what the plan's step activation answers read.
	activation *internalworkspace.ActivationReads
	// roots are the directories of the discovered extensions inside the
	// worktree, and the local module replacements of those whose runtime is
	// prepared from their sources.
	roots []string
}

// collectPlanningReads is what holdPlanned keeps of what run's phases 1 to 3
// read, or nil and why a changed tree cannot be weighed against them.
func collectPlanningReads(run *plannedRun, snapshot *internalworkspace.Snapshot, activation *internalworkspace.ActivationReads) (*planningReads, string) {
	if activation == nil || activation.Unwitnessed() {
		return nil, "a step activation answer read the tree without a witness"
	}
	if snapshot == nil {
		return nil, "the probe left no snapshot of its metadata inputs"
	}
	reads := &planningReads{metadata: snapshot, activation: activation}
	var extensions []*extensionmodel.ExtensionDescription
	if run.discovered != nil {
		extensions = append(extensions, run.discovered.Extensions...)
		for _, skipped := range run.discovered.Skipped {
			if skipped.Path != "" {
				reads.roots = append(reads.roots, filepath.Clean(skipped.Path))
				reads.roots = append(reads.roots, linkTargets(skipped.Path)...)
			}
		}
	}
	extensions = append(extensions, run.extensions...)
	for _, ext := range extensions {
		if ext == nil || ext.Path == "" {
			continue
		}
		// An extension reached through a directory link is read where the
		// link leads, which is the path the worker names when it changes.
		reads.roots = append(reads.roots, filepath.Clean(ext.Path))
		reads.roots = append(reads.roots, linkTargets(ext.Path)...)
		if ext.LocalSource && ext.Runtime != nil && ext.Runtime.Prepare != nil {
			replacements, err := cachekey.RuntimeReplacementClosure(ext.Path)
			if err != nil {
				return nil, "the local module replacements of extension " + ext.Name + " cannot be read"
			}
			for _, replacement := range replacements {
				reads.roots = append(reads.roots, filepath.Clean(replacement.Root))
			}
		}
	}
	slices.Sort(reads.roots)
	reads.roots = slices.Compact(reads.roots)
	return reads, ""
}

// linkTargets is where path leads, resolved, and the same directory spelled
// through the nearest ancestor of path that leads to an ancestor of it. The
// worker names a changed path as the worktree's root spells it, which may run
// through a link above the root, as /var does on macOS: a link
// tools/linked -> linked-src in /var/ws leads to /private/var/ws/tools/linked-src,
// which the worker names /var/ws/tools/linked-src. A path that does not
// resolve has none.
func linkTargets(path string) []string {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil
	}
	targets := []string{resolved}
	for dir := filepath.Dir(filepath.Clean(path)); ; dir = filepath.Dir(dir) {
		physical, err := filepath.EvalSymlinks(dir)
		if err != nil {
			break
		}
		if rel, err := filepath.Rel(physical, resolved); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			if spelled := filepath.Join(dir, rel); spelled != resolved {
				targets = append(targets, spelled)
			}
			break
		}
		if parent := filepath.Dir(dir); parent == dir {
			break
		}
	}
	return targets
}

// changedConfiguration names the first of changed, absolute paths of the
// worktree at root, that can move what a run loads before it plans, with why,
// or "" when none can: a path outside the worktree, one that is no regular
// file (a directory, a link, a removed entry, which can move a listing), a
// Putnami configuration file or one of Git's ignore and attributes files, a
// contract document, or a path under one of roots, the directories of the
// extensions the run discovered in the worktree. App.Run weighs its held
// dispatch with it (cli.takeHeldDispatch), and the engine its held phases.
func changedConfiguration(root string, changed, roots []string) string {
	if len(changed) == 0 {
		return "the worker named no changed path"
	}
	for _, path := range changed {
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return "a changed path lies outside the workspace: " + path
		}
		// A removed path may have been a link to a directory, which a
		// project's includes may name: only a file written in place is weighed
		// by its name below.
		info, err := os.Lstat(path)
		switch {
		case err != nil || !info.Mode().IsRegular():
			return "a changed path is no regular file: " + path
		case strings.HasPrefix(filepath.Base(path), "putnami.") || filepath.Base(path) == ".gitignore" || filepath.Base(path) == ".gitattributes":
			return "a configuration file changed: " + path
		case filepath.Base(path) == "openapi.json" && filepath.Base(filepath.Dir(path)) == "schema":
			return "a contract document changed: " + path
		}
		for _, dir := range roots {
			if path == dir || strings.HasPrefix(path, dir+string(filepath.Separator)) {
				return "a source of an extension changed: " + path
			}
		}
	}
	return ""
}

// ChangedDispatchConfiguration is changedConfiguration for what App.Run
// loads before it dispatches: the workspace's configuration and the
// extensions discovery found, which read no project's own putnami.json
// outside an extension's directory, roots.
func ChangedDispatchConfiguration(root string, changed, roots []string) string {
	configs, others := projectConfigurations(root, changed, roots)
	if len(configs) > 0 && len(others) == 0 {
		return ""
	}
	return changedConfiguration(root, others, roots)
}

// answersChanged says why h cannot answer phases 1 to 3 of asked on a tree
// changed by changed, or "" when it can: asked asks what h was asked but the
// version snapshot, whose commit and branch are the held ones, its selection
// reads no change, and no changed path reaches what its phases read: none is
// a configuration file (changedConfiguration) or a path a step activation
// answer read. probed names the first changed path that is a metadata input
// of the probe, which the probe answers again before the held phases are
// taken (reprobed); "" when none is.
//
// configs are the changed paths that are a project's putnami.json, which
// reach the held load and plan only through the projects they configure: when
// no other changed path reaches what the phases read, the run reads them
// again and plans from the held units (held_reload.go). With configs, reason
// is "" and probed is not weighed: the run probes as any run does.
func (h *heldRun) answersChanged(asked *heldRun, changed []string) (reason, probed string, configs []string) {
	switch {
	case !h.complete:
		return "the held run left nothing its phases computed", "", nil
	case h.root != asked.root || !slices.Equal(h.commands, asked.commands) ||
		h.detached != asked.detached || h.ephemeral != asked.ephemeral || h.captured != asked.captured ||
		!reflect.DeepEqual(h.flags, asked.flags) || !reflect.DeepEqual(h.params, asked.params) ||
		!reflect.DeepEqual(h.markerParams, asked.markerParams) || !reflect.DeepEqual(h.hooks, asked.hooks) ||
		!reflect.DeepEqual(h.config, asked.config):
		return "the request differs from the held one", "", nil
	case h.snapshot == nil || asked.snapshot == nil || h.snapshot.SHA != asked.snapshot.SHA ||
		h.snapshot.Branch != asked.snapshot.Branch || h.snapshot.Line != asked.snapshot.Line:
		return "the version snapshot names another commit", "", nil
	case h.flags.Impacted || h.resolved.Impacted || h.resolved.AutoSelected || h.evidence.changedPaths != nil:
		return "the selection reads the change", "", nil
	}
	reads := h.reads
	if reads == nil {
		if h.unreadable == "" {
			return "the held run recorded nothing of what its phases read", "", nil
		}
		return h.unreadable, "", nil
	}
	configs, others := projectConfigurations(h.root, changed, reads.roots)
	if len(configs) > 0 && h.units == nil {
		return "a project configuration changed, and the held run kept no units of its plan: " + configs[0], "", nil
	}
	if len(others) > 0 {
		if reason := changedConfiguration(h.root, others, reads.roots); reason != "" {
			return reason, "", nil
		}
	}
	if path := reads.activation.Reached(changed); path != "" {
		return "a step activation answer read a changed path: " + path, "", nil
	}
	for _, path := range others {
		rel, _ := filepath.Rel(h.root, path)
		if reads.metadata.ReadsPath(filepath.ToSlash(rel)) {
			return "", path, configs
		}
	}
	return "", "", configs
}

// projectConfigurations splits changed, absolute paths of the worktree at
// root, into the regular files named putnami.json outside the directories
// of the extensions the run discovered, roots, which may configure a project,
// and the others. A path that is no regular file stays with the others,
// which changedConfiguration weighs.
func projectConfigurations(root string, changed, roots []string) (configs, others []string) {
	for _, path := range changed {
		rel, err := filepath.Rel(root, path)
		outside := err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel)
		if filepath.Base(path) != wsproto.ConfigFilename || outside || slices.ContainsFunc(roots, func(dir string) bool {
			return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
		}) {
			others = append(others, path)
			continue
		}
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
			others = append(others, path)
			continue
		}
		configs = append(configs, path)
	}
	return configs, others
}

// reprobed says why the probe, answered again on held's workspace after a
// change of its metadata input probed, moves what held's phases computed, or
// "" when it answers what it answered then: the same workspace identity, the
// same projects with the same metadata digests, and each provider's same
// answer. The probe starts one process per provider whose inputs the change
// moved, as any run's does (workspace.Synchronize); a run whose probe answers
// differently loads and plans.
func (e *Engine) reprobed(ctx context.Context, req *Request, held *heldRun, probed string) string {
	run, before := held.run, held.reads.metadata
	outcome, err := internalworkspace.Synchronize(internalworkspace.SyncRequest{
		Context:   ctx,
		Workspace: run.ws,
		Providers: WorkspaceProviderBindings(ctx, run.ws, run.ws.Root, run.discovered, &scheduler.PreparationReport{}),
		Reason:    probeReasonFor(req),
	})
	if err != nil || outcome == nil || outcome.Snapshot == nil {
		return "a metadata input of the probe changed, and the probe did not answer again: " + probed
	}
	heldRuns.Lock()
	planning, ok := heldRuns.memory.(HeldPlanning)
	heldRuns.Unlock()
	if ok {
		planning.Reprobed(held.root, outcome.Probed)
	}
	after := outcome.Snapshot
	same := after.IdentityDigest == before.IdentityDigest && len(after.Projects) == len(before.Projects) &&
		len(after.Providers) == len(before.Providers)
	for i := 0; same && i < len(after.Projects); i++ {
		a, b := after.Projects[i], before.Projects[i]
		same = a.ID == b.ID && a.Path == b.Path && a.Name == b.Name && a.MetadataDigest == b.MetadataDigest
	}
	for i := 0; same && i < len(after.Providers); i++ {
		same = after.Providers[i].Extension == before.Providers[i].Extension && after.Providers[i].Digest == before.Providers[i].Digest
	}
	if !same {
		return "a metadata input of the probe changed, and the probe answered differently: " + probed
	}
	return ""
}

// A run on a tree where project configurations changed since the run a
// machine worker holds, and nothing else its phases 1 to 3 read, reads those
// configurations again and plans again only the units they reach
// (doc/adr/a-warm-change-reuses-the-held-plan-when-no-changed-path-reaches-it.md):
//
//   - load: the workspace is the held one with the changed configurations
//     read again (internalworkspace.ReloadProjects), and the discovered
//     extensions and their synchronized runtimes are the held ones, since no
//     changed path is an extension's source or the workspace's configuration;
//   - probe: the probe synchronizes as any run's does, since a provider may
//     read a project's configuration itself;
//   - selection: as any run selects, in memory;
//   - plan: the units whose keys hold are the held ones (planner.PlanWithUnits),
//     and assembly runs whole over them, so the plan is the one a cold run
//     computes.
//
// Phase 4 then runs as in any run. Like a run that took the held phases on a
// changed tree, it leaves the worker nothing of them to hold, and the worker
// settles it. A change ReloadProjects cannot read alone plans the whole run.

// HeldReloading is the optional half of HeldRuns a worker that reports a
// reloaded run implements: Reloaded hands it the project configurations the
// engine run in root read again, and the units its plan computed and took
// from the held run.
type HeldReloading interface {
	Reloaded(root string, configurations int, computed []string, unitsComputed, unitsReused int)
}

// reloadedRun is what a run on a tree where only project configurations
// changed takes from the held run, with the workspace those configurations
// make.
type reloadedRun struct {
	held    *heldRun
	ws      *workspacemodel.Workspace
	configs []string
	// units are the units the run's plan used, nil until it planned.
	units *planner.Units
	// run is what the run's phases 1 to 3 computed, nil until they did.
	run *plannedRun
}

// plan is how the run's plan was planned from the held units, which the
// scheduler weighs the held record against; nil for a run that planned none
// from them.
func (r *reloadedRun) plan() *scheduler.ReloadedPlan {
	if r == nil || r.units == nil {
		return nil
	}
	return &scheduler.ReloadedPlan{Configurations: r.configs, Projects: r.units.Computed()}
}

// runReloaded runs req on held's phases with configs, the changed project
// configurations, read again; reason says why it cannot, and the caller then
// loads and plans the run.
func (e *Engine) runReloaded(ctx context.Context, req *Request, held *heldRun, configs []string, sink EventSink) (SessionResult, string, error) {
	ws, err := internalworkspace.ReloadProjects(held.run.ws, configs)
	if err != nil {
		return SessionResult{}, "a changed project configuration cannot be read alone: " + err.Error(), nil
	}
	reload := &reloadedRun{held: held, ws: ws, configs: configs}
	req.reload, req.hold = reload, nil
	defer func() { req.reload = nil }()
	result, err := e.lifecycle(ctx, req, sink)
	heldRuns.Lock()
	memory := heldRuns.memory
	heldRuns.Unlock()
	if reporting, ok := memory.(HeldReloading); ok {
		computed, reused := reload.units.Counts()
		reporting.Reloaded(held.root, len(configs), reload.units.Computed(), computed, reused)
	}
	// The settling run that follows plans the tree itself: a plan whose
	// fingerprint differs from this one withdraws what the worker holds.
	if planning, ok := memory.(HeldPlanning); ok && reload.run != nil {
		planning.Planned(held.root, planFingerprint(reload.run), true)
	}
	return result, "", err
}
