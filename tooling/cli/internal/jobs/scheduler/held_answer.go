package scheduler

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/store"
)

// An unchanged run that a machine worker serves is answered from memory. The worker decides whether a request is answerable, from its
// journal and the witnesses the journal does not see (internal/machineproc);
// this file is the scheduler's half. A plan whose every task was served from
// the local cache or skipped leaves the worker a record of its result, and a
// later run the worker decided answerable is answered from that record when it
// plans the same jobs: no prune, no key, no lookup, no restore, no worker and
// no task stats, only what a local-cache hit emits to the renderer, task by
// task. It answers only while the store holds the very entry each task the
// held run served from the local cache was served from, which the record
// witnesses (store.EntryWitness), and serves those entries again as a hit
// does, stamping their last use. A process that is no worker holds nothing,
// and every plan runs.

// HeldRuns is the memory of the machine worker this process is. The worker
// installs it with ServeHeldRuns: the scheduler does not import the machine
// process, which implements this interface without naming it.
type HeldRuns interface {
	// Take returns the record the worker holds for the next plan the current
	// run executes in the workspace at root, or nil: for a run the worker did
	// not decide answerable, past the plans the held run executed, and once a
	// plan of the run was computed rather than answered.
	Take(root string) any
	// Keep hands the worker what the plan Take was called for leaves to hold,
	// nil when it leaves nothing a later run may be answered with, and
	// whether it was answered from the record Take returned.
	Keep(root string, record any, answered bool)
	// Refused tells the worker why the record Take returned answered no plan
	// although the plan was the one it holds: an entry a task of the held run
	// was served from moved since. The plan then runs, and Keep follows.
	Refused(root, reason string)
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

// servedHeldRuns is the memory ServeHeldRuns installed, or nil.
func servedHeldRuns() HeldRuns {
	heldRuns.Lock()
	defer heldRuns.Unlock()
	return heldRuns.memory
}

// runOrAnswer answers req from the record memory offers for it when that
// record holds the same plan, runs the plan otherwise, and hands memory what
// the plan leaves to hold. A nil memory, outside a worker, runs the plan.
func runOrAnswer(ctx context.Context, req RunRequest, memory HeldRuns, run func(*changedTreeOffer) *SchedulerResult) *SchedulerResult {
	if memory == nil || req.Workspace == nil {
		return run(nil)
	}
	root := req.Workspace.Root
	result, record, refused := answerHeld(ctx, req, memory.Take(root))
	if result != nil {
		memory.Keep(root, record, true)
		return result
	}
	if refused != "" {
		memory.Refused(root, refused)
	}
	result = run(takeChangedTree(memory, root))
	if counting, ok := memory.(HeldCounting); ok && result != nil {
		counting.Looked(root, result.lookups)
	}
	memory.Keep(root, holdRecord(req, result), false)
	return result
}

// HeldCounting is the optional half of HeldRuns a worker that reports what a
// run looked up implements: Looked hands it, for a plan the scheduler ran, how
// many tasks it looked up in the store, which `putnami machine status` shows
// and the machine process's tests hold. A task answered from a held record is
// not looked up, and a plan answered whole reports nothing.
type HeldCounting interface {
	Looked(root string, lookups int)
}

// witnessServed records the witness of the entry job's local hit read, for
// the record a worker holds of the plan (holdRecord); outside a worker it
// records nothing.
func (s *Scheduler) witnessServed(job *jobmodel.ScheduledJob, witness store.EntryWitness) {
	if s.servedEntries == nil {
		return
	}
	s.servedEntriesMu.Lock()
	s.servedEntries[job.Key()] = witness
	s.servedEntriesMu.Unlock()
}

// heldPlan is what a plan leaves for the worker to hold: the jobs it planned,
// in plan order, its result, and the witness of each entry a task of it was
// served from. Results and Session are copies, so what the engine does with
// the result it was handed never reaches a later answer.
type heldPlan struct {
	keys []string
	deps [][]string
	// baselines are, in plan order, the impacted baseline whose change
	// history each job reads (cachekey.ChangeHistoryBaseline), "" for a job
	// that reads none. The worker witnesses the history of a baseline, Git's
	// refs and objects, but not which baseline a bare run's selection reads
	// from the successful-run markers under .putnami: a plan whose job reads
	// another baseline is another plan.
	baselines []string
	// toolchains are the toolchain fields of the jobs' keys with their
	// environment identity, in plan order (heldWitness): the settings a
	// toolchain declares, the machine files and the PATH programs a catalog
	// names follow the machine outside the worktree, which no witness of the
	// hold sees, so a refreshed answer that moved one refuses the record.
	toolchains []string
	result     SchedulerResult
	// entries are the witnesses of the entries the tasks served from the
	// local cache were read from, and served those tasks' keys, in plan order.
	entries []store.EntryWitness
	served  []string
	// identity is the workspace's identity digest and membership the digest
	// of its membership, "" unless a job keys on the Git candidate cut; meta
	// is, per job in plan order, its project's metadata digest and the
	// version its key embeds. A run on a changed tree answers a task from the
	// record only while they hold (held_partial.go).
	identity, membership string
	meta                 []string
	// defs and closures are, per job in plan order, the digest of its
	// definition (jobDefinition) and the identity of its dependency closure
	// (closureIdentity), which a plan reloaded from held units is weighed
	// against (held_partial.go).
	defs, closures []string
	// artifacts are the artifact digests each task published for its
	// consumers, by job key and port.
	artifacts map[string]map[string]string
	// ignored are the directories Git ignored whole when the run read its
	// tree, read only when ignoredRead (Scheduler.heldIgnored).
	ignored     []string
	ignoredRead bool
}

// holdRecord is the record of a plan a later run may be answered with, or nil.
// Only a plan that executed nothing leaves one: every task served from the
// local cache or skipped, the run successful and not cut short. A plan the
// held path cannot replay as it ran leaves none either: a framework-owned
// job, a serve step, or a run that refuses the cache or verifies it. Nor does
// a plan with a task served from the local cache whose entry its lookup did
// not witness: one read less than the file index's margin after it was
// written, or that moved while it was read (store.EntryWitness).
//
// It returns an untyped nil, never a nil *heldPlan, so the worker can tell a
// plan that left nothing from one that left a record.
func holdRecord(req RunRequest, result *SchedulerResult) any {
	if !holdable(req) || result == nil || !result.Success || result.Outcome.Aborted ||
		result.Session == nil || result.Tuning == nil || len(result.Results) != len(req.Plan) {
		return nil
	}
	held := &heldPlan{
		keys:       make([]string, len(req.Plan)),
		deps:       make([][]string, len(req.Plan)),
		baselines:  make([]string, len(req.Plan)),
		toolchains: make([]string, len(req.Plan)),
		meta:       make([]string, len(req.Plan)),
		defs:       make([]string, len(req.Plan)),
		closures:   make([]string, len(req.Plan)),
		result:     *result,
	}
	closures := map[string]string{}
	identity, membership, ok := workspaceIdentity(req.Workspace, req.Plan)
	if !ok {
		return nil
	}
	held.identity, held.membership = identity, membership
	held.artifacts = make(map[string]map[string]string, len(result.artifacts))
	for key, ports := range result.artifacts {
		held.artifacts[key] = maps.Clone(ports)
	}
	held.result.Results = make(map[string]*jobmodel.JobResult, len(result.Results))
	held.result.served, held.result.artifacts = nil, nil
	held.ignored, held.ignoredRead = result.ignored, result.ignoredRead
	held.result.ignored, held.result.ignoredRead = nil, false
	for i, job := range req.Plan {
		if job == nil {
			return nil
		}
		key := job.Key()
		r := result.Results[key]
		if r == nil {
			return nil
		}
		// A task that executed is answered by executing it: only a local hit,
		// or a task that never ran, replays as it ran.
		served := r.Reuse == jobmodel.ReuseLocalCache || (r.Reuse == jobmodel.ReuseNone && r.Status == string(jobmodel.TaskStatusSkipped))
		if !served {
			return nil
		}
		// A local hit is answered only while the store holds the entry it
		// read: with no witness of it, nothing answers it.
		if r.Reuse == jobmodel.ReuseLocalCache {
			witness, ok := result.served[key]
			if !ok || !witness.Sound() {
				return nil
			}
			held.entries = append(held.entries, witness)
			held.served = append(held.served, key)
		}
		copied := *r
		held.result.Results[key] = &copied
		held.keys[i], held.deps[i] = key, slices.Clone(job.DependsOn)
		held.baselines[i] = cachekey.ChangeHistoryBaseline(job)
		held.toolchains[i] = heldWitness(req.Cache, req.Workspace, job)
		identity, ok := jobIdentity(req.Workspace, job, req.CommandParams, req.Config.VersionInfo, req.Cache)
		if !ok {
			return nil
		}
		held.meta[i] = identity
		held.defs[i], held.closures[i] = jobDefinition(job), closureIdentity(req.Workspace, job, closures)
	}
	session := *result.Session
	held.result.Session = &session
	return held
}

// holdable says whether a run of req may hold or be answered at all.
func holdable(req RunRequest) bool {
	cfg := req.Config
	return req.Workspace != nil && req.Cache != nil && !cfg.NoCache && !cfg.CacheVerification &&
		len(cfg.ServeSteps) == 0 && len(req.InternalJobs) == 0
}

// matches says whether planned is the plan the record holds: the same jobs,
// in the same order, with the same dependencies, each reading the change
// history of the same baseline.
func (h *heldPlan) matches(planned []*jobmodel.ScheduledJob) bool {
	if len(planned) != len(h.keys) || len(planned) != len(h.baselines) {
		return false
	}
	for i, job := range planned {
		if job == nil || job.Key() != h.keys[i] || !slices.Equal(job.DependsOn, h.deps[i]) ||
			cachekey.ChangeHistoryBaseline(job) != h.baselines[i] {
			return false
		}
	}
	return true
}

// movedToolchain names the first job of planned whose toolchain field or
// environment identity (heldWitness) differs from the one the record held,
// or "". The plan matches the record, so job i is the job the record holds
// at i.
func (h *heldPlan) movedToolchain(cache *store.CacheManager, ws *workspacemodel.Workspace, planned []*jobmodel.ScheduledJob) string {
	for i, job := range planned {
		if i < len(h.toolchains) && heldWitness(cache, ws, job) != h.toolchains[i] {
			return job.Key()
		}
	}
	return ""
}

// heldWitness is what a held answer compares of job beyond the worktree: its
// toolchain field and the identity of its environment, the machine files and
// PATH programs its catalog names included. It reads the identity of the run
// of cache (cachekey.RunJobEnvironment): the one job's key folded when the
// run keyed it, otherwise one computed once for the run's jobs that share
// their inputs.
func heldWitness(cache *store.CacheManager, ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob) string {
	_, identity, err := cachekey.RunJobEnvironment(cache, ws, job)
	if err != nil {
		identity = "error: " + err.Error()
	}
	return toolchain.CacheToolchainVersion(job) + "\x00" + identity
}

// answerHeld answers req from offered, the record the worker holds for this
// plan, and returns the result with the record to keep holding; it returns a
// nil result, and the plan runs, when offered is no record, the run may not be
// answered, or the plan differs from the held one. It returns a nil result
// and why when an entry a task of the held run was served from moved since:
// evicted by a collection or a clean, or published again by another run. The
// answer reports each such task served from the local cache, so it first
// checks every entry's witness and serves the entries again as a hit's lookup
// does, stamping their last use, before it renders anything.
//
// The renderer and the session recorder see what a local-cache hit makes them
// see, task by task in plan order: the job's start, the held result's events
// replayed as a restore replays them, its completion and its job:end record,
// between the run's opening and its Finish. The session is therefore recorded
// by the same machinery as a run that looked every task up. The result is the
// held one, with the current times: this run's wall, its orchestration
// report and its preparation.
func answerHeld(ctx context.Context, req RunRequest, offered any) (*SchedulerResult, any, string) {
	held, ok := offered.(*heldPlan)
	if !ok || held == nil || ctx.Err() != nil || !holdable(req) || !held.matches(req.Plan) {
		return nil, nil, ""
	}
	if moved := held.movedToolchain(req.Cache, req.Workspace, req.Plan); moved != "" {
		return nil, nil, "a toolchain's settings or a machine input moved: " + moved
	}
	start := time.Now()
	moved, stamp := req.Cache.ServeWitnessed(held.entries)
	if moved >= 0 {
		return nil, nil, "a served task's cache entry moved: " + held.served[moved]
	}
	// The served entries' last use is stamped once the answer returned: the
	// witnesses just checked keep the answer sound, and a late stamp can only
	// cost a later miss.
	defer stampLastUse(stamp)
	s := &Scheduler{
		planned:              req.Plan,
		cfg:                  req.Config,
		renderer:             req.Renderer,
		onSessionEvent:       req.SessionEvents,
		openingSessionEvents: req.OpeningSessionEvents,
	}
	decision := held.result.Tuning.Parallel
	if reporter, ok := s.renderer.(publishConcurrencyReporter); ok {
		configuredCap := decision.Workers
		if s.cfg.MaxParallel > 0 {
			configuredCap = s.cfg.MaxParallel
		}
		reporter.SetPublishConcurrency(configuredCap)
	}
	s.resetSessionJobEnds()
	s.renderer.Start(s.planned)
	s.emitSchedulerSummary(decision)
	results := make(map[string]*jobmodel.JobResult, len(held.result.Results))
	for _, job := range s.planned {
		answer := *held.result.Results[job.Key()]
		result := &answer
		results[job.Key()] = result
		s.renderer.JobStart(job)
		// A task that never ran said nothing; a restored one replays what its
		// entry captured, as replayCacheEvents does.
		if result.Reuse != jobmodel.ReuseNone {
			s.replayResultEvents(job, result)
		}
		s.renderer.JobComplete(job, result)
		s.emitSessionJobEnd(job, result)
	}
	answered := maps.Clone(results)
	// What the held run's finalizers did is replayed when the engine holds
	// it; otherwise they run on the answered results.
	finalize := s.cfg.FinalizeResults
	if s.cfg.FinalizeAnswered != nil {
		finalize = s.cfg.FinalizeAnswered
	}
	if finalize != nil {
		finalize(results)
	}
	outcome := held.result.Outcome
	outcome.Duration = time.Since(start)
	outcome.Orchestration = s.cfg.Orchestration.Snapshot()
	cut := resolveSessionOutcome(ctx)
	outcome.Aborted, outcome.AbortedBy = cut.Aborted, cut.AbortedBy
	// Every task is projected once, after the finalizers, as finalizeRun does.
	tasks := jobmodel.RunTasks(s.planned, results)
	outcome.Tasks = tasks
	s.renderer.Finish(results, outcome)

	session := *held.result.Session
	record := any(held)
	// A finalizer that amended a row, or a signal that cut the answer short,
	// makes this run's verdict differ from the held one: it is reduced from
	// what it holds now, as a run that computed would be, and holds nothing.
	if cut.Aborted || !maps.Equal(answered, results) {
		reduced := jobmodel.ReduceSchedulerTasks(tasks, outcome, outcome.Duration, held.result.Cache)
		reduced.Executions, reduced.Environment = session.Executions, session.Environment
		session = *reduced
		record = nil
	}
	session.Duration = outcome.Duration
	session.Orchestration = outcome.Orchestration
	session.Preparation = s.cfg.Preparation.Snapshot()
	return &SchedulerResult{
		Results:  results,
		Success:  session.Success(),
		Outcome:  outcome,
		Duration: outcome.Duration,
		Tuning:   held.result.Tuning,
		Cache:    held.result.Cache,
		Session:  &session,
		Tasks:    tasks,
	}, record, ""
}

// stampLastUse runs an answer's last-use stamping once the answer returned,
// off its critical path. Tests run it in place.
var stampLastUse = func(stamp func()) { go stamp() }
