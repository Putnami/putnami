package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	jobmodel "go.putnami.dev/cli/model/jobs"
	protocolcli "go.putnami.dev/protocol/cli"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/tooling/cli/internal/hooks"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/planner"
	"go.putnami.dev/tooling/cli/internal/store"
)

// runPreBuildHookFunc is the function used to invoke the preBuild hook
// subprocess. Overridable in tests to exercise the dedup/wait logic without
// actually spawning subprocesses.
var runPreBuildHookFunc = hooks.RunPreBuildHook

// ONE runner, 1..n work items.
//
// ONE lifecycle for every scheduled task; the size of the dispatch group is the
// only thing batching changes:
//
//	openTask     (per task) cache lookup / restore / claim, shared-execution
//	                        rendezvous
//	prepareTask  (per task) inside the group's task-output locks: output
//	                        preparation and emptying, version refresh, preBuild
//	                        hook, JobStart
//	runWorkItems (1..n)     the runner API: ONE shared subprocess for the whole
//	                        group, then PER-TASK re-execution of failures and
//	                        of a source-bound execution that moved its binding
//	closeTask    (per task) finalizeExecutedJob — run history, source-mutation
//	                        marking, task-owned capture, and the remote upload —
//	                        plus the scheduler-level wall
//
// A singleton dispatch is the n == 1 case of exactly that code, so there is no
// second lifecycle left to drift: a batch member's cache key, lease, hooks,
// capture model, entry format and finalization are the ones it would get alone.
// What a batch still shares is the SUBPROCESS (a measured win) and the
// CPU grant that bounds it.

// taskWork is one work item of a runner invocation: the plan node plus the
// per-task lifecycle state the scheduler holds from the moment its cache
// lookup said "miss" until its result is published.
type taskWork struct {
	job             *jobmodel.ScheduledJob
	cacheEnabled    bool
	cacheHash       string
	sourceInputHash string
	// sourceBinding is the binding of the project's own sources that the
	// last execution of a source-bound task was stamped with: read once its
	// stamp is final, and replaced when the task settles (source_bound.go).
	// The entry's store key binds it. sourceBindingStamped is false when the
	// stamp named none, and the execution then stores no entry.
	sourceBinding        string
	sourceBindingStamped bool
	release              func()
	started              time.Time
	// shared is this task's participation in a plan-level shared node, or nil
	// when the node has no content-identical peer. The LEADER publishes its
	// terminal result through it; a follower carries the adopted result below
	// and never spawns (see scheduler_shared.go).
	shared *sharedExecutionLease
	// sharedResult is the leader's result this follower adopts. Non-nil only
	// for a follower, and its presence is what replaces the subprocess.
	sharedResult *jobmodel.JobResult
	// drift is the pre-write snapshot of every declared output carrying a drift
	// policy, taken before the hook and the subprocess (task_drift.go). Nil when
	// the task polices nothing or adopts a leader's result.
	drift *driftReference
}

// executeJobGroup runs one dispatch group — a singleton or a batch — through
// the task lifecycle. Every per-task boundary (hit, coalesced result,
// preparation failure, cache entry, terminal row) stays individual; only the
// subprocess and its CPU grant are shared.
func (s *Scheduler) executeJobGroup(
	ctx context.Context,
	group []*jobmodel.ScheduledJob,
	mu *sync.Mutex,
	hashes map[string]string,
	results map[string]*jobmodel.JobResult,
	early func([]jobDone),
) []jobDone {
	if len(group) == 0 {
		return nil
	}
	var internalRunner InternalJobRunner
	var internalJob *jobmodel.ScheduledJob
	for _, job := range group {
		if runner := s.internalJobs[job.Key()]; runner != nil {
			internalRunner = runner
			internalJob = job
			break
		}
	}
	if internalRunner != nil && s.answerOnly != nil {
		// A settling run runs no framework-owned job either (answer_only.go).
		return []jobDone{{job: internalJob, result: s.notAnswered(internalJob, "a framework-owned job is not served from the cache")}}
	}
	if internalRunner != nil {
		if len(group) != 1 || internalJob != group[0] {
			failed := make([]jobDone, 0, len(group))
			for _, job := range group {
				failed = append(failed, jobDone{job: job, result: &jobmodel.JobResult{
					Status: "failed",
					Error:  &jobmodel.JobError{Message: "framework-owned jobs cannot share a physical dispatch"},
				}})
			}
			return failed
		}
		// Framework-owned nodes bypass cache, hooks, task context construction and
		// subprocess execution. Readiness and completion remain scheduler-owned,
		// so a failure blocks dependents exactly like an extension task failure.
		started := time.Now()
		s.renderer.JobStart(internalJob)
		mu.Lock()
		snapshot := make(map[string]*jobmodel.JobResult, len(results))
		for key, result := range results {
			snapshot[key] = result
		}
		mu.Unlock()
		result := internalRunner(ctx, snapshot)
		if result == nil {
			result = &jobmodel.JobResult{
				Status: "failed",
				Error:  &jobmodel.JobError{Message: "framework-owned job returned no result"},
			}
		}
		// The renderers see a framework-owned node's events under its own
		// identity, as they see an executed task's.
		for _, event := range result.Events {
			s.renderer.JobEvent(internalJob, event)
		}
		result.TaskWall = time.Since(started)
		return []jobDone{{job: internalJob, result: result}}
	}

	completed := make([]jobDone, 0, len(group))
	opened := make([]taskWork, 0, len(group))
	// The members that miss the cache take their CPU and memory between the
	// lookup and the lease claim (groupAdmission), before their locks, their
	// hooks and their preparation: a lease owner already holds the CPU it runs
	// on, and a worker waiting for CPU holds nothing another task or session
	// waits for. The reservation covers the members that execute and those not
	// yet looked up, and shrinks as members hit the cache, so a hit ends
	// holding none. A serve step reserves no CPU (groupResourceRequest).
	admission := newGroupAdmission(s, group)
	defer admission.release()
	for _, job := range group {
		item, terminal := s.openTask(ctx, job, mu, hashes, admission)
		admission.settle(job, item != nil && item.sharedResult == nil)
		if item == nil {
			completed = append(completed, terminal)
			continue
		}
		opened = append(opened, *item)
	}
	if len(opened) == 0 {
		return completed
	}
	// The members that hit the cache end now, before the subprocess of the
	// members that miss: their dependents never wait for a neighbor's run.
	if len(completed) > 0 && early != nil {
		early(completed)
		completed = make([]jobDone, 0, len(opened))
	}

	// The reservation now covers exactly the members that execute. When none
	// of them claimed a lease (no cache, or a lease wait that timed out), it is
	// taken here, still before their locks. A follower of a plan-level shared
	// node runs no subprocess and reserves nothing.
	if !admission.execute(ctx) {
		for i := range opened {
			result := spawnFailureResult(ctx, ctx.Err())
			result.CacheKey = opened[i].cacheHash
			result.TaskWall = time.Since(opened[i].started)
			completed = append(completed, s.abandonTask(opened[i], result))
		}
		return completed
	}
	reservesCPU := admission.reservesCPU()

	// Every member that reached execution takes its task-output locks here, in
	// ONE sorted acquisition for the whole group, after every lock-free wait of
	// openTask and before the first write on its behalf or read of a resource
	// another task writes. The hold spans preparation, the subprocess and its
	// retries, and closeTask's capture; the keys only a preparation needs end
	// with it (task_output_lock.go).
	lockJobs := make([]*jobmodel.ScheduledJob, len(opened))
	for i := range opened {
		lockJobs[i] = opened[i].job
	}
	lock := func(ctx context.Context) (context.Context, *outputLockHold, error) {
		// A follower of a plan-level shared node never batches, and it writes
		// nothing: it only captures what its leader wrote.
		if len(opened) == 1 && opened[0].sharedResult != nil {
			return s.lockFollowerOutputs(ctx, opened[0].job)
		}
		return s.lockTaskOutputs(ctx, lockJobs, s.preparationWritesProjectTree, true)
	}
	lockStarted := time.Now()
	ctx, outputs, err := lock(ctx)
	for i := range opened {
		s.waits.lockWait(opened[i].job, lockStarted)
	}
	if err != nil {
		for i := range opened {
			result := spawnFailureResult(ctx, err)
			result.CacheKey = opened[i].cacheHash
			result.TaskWall = time.Since(opened[i].started)
			completed = append(completed, s.abandonTask(opened[i], result))
		}
		return completed
	}
	defer outputs.release()
	// The source-bound tasks of one project take turns from their stamp
	// rewrite to their capture (source_bound_lock.go).
	defer s.lockSourceBoundProjects(lockJobs)()

	work := make([]taskWork, 0, len(opened))
	for i := range opened {
		item, terminal := s.prepareTask(ctx, opened[i], mu, hashes)
		if item == nil {
			completed = append(completed, terminal)
			continue
		}
		work = append(work, *item)
	}
	ctx = outputs.endPreparation(ctx)
	if len(work) == 0 {
		return completed
	}
	for i := range work {
		defer work[i].release()
	}
	// The capacity report counts the ceiling granted, wherever admission
	// charged CPU for it.
	granted := s.acquireGroupCPUBudget(work, reservesCPU)
	s.capacity.grant(granted)
	runs := s.runWorkItems(ctx, work)
	s.capacity.release(granted)
	s.resources.releaseCeiling(granted)
	for i := range work {
		completed = append(completed, s.closeTask(ctx, work[i], runs[work[i].job.Key()], mu, hashes))
	}
	return completed
}

// openTask is the read side of ONE task's lifecycle: cache lookup, restore or
// claim, and the shared-execution rendezvous. It returns a work item when the
// task must execute, or nil plus the terminal row when it must not — a cache
// hit — or nil plus a deferred mark for a consumer whose lazy producer has not
// run yet. It holds no task-output lock while it waits: a
// restore takes and releases its own (restoreDeclaredCacheHit), and the
// execution's locks are taken after it returns.
func (s *Scheduler) openTask(
	ctx context.Context,
	job *jobmodel.ScheduledJob,
	mu *sync.Mutex,
	hashes map[string]string,
	admission *groupAdmission,
) (*taskWork, jobDone) {
	started := time.Now()

	cacheEnabled := cachekey.IsCacheEnabled(job, s.bypass)
	lazy := s.invocations.lazyOpen(job)
	cacheHash, cachedResult, release := s.lookupRestoreOrClaim(ctx, job, cacheEnabled, mu, hashes, admission, lazy)
	if cachedResult != nil {
		cachedResult.CacheKey = cacheHash
		cachedResult.TaskWall = time.Since(started)
		return nil, jobDone{job: job, result: cachedResult}
	}
	// A consumer of a lazy relation that missed the cache before its producer
	// finished does not execute yet: it defers before it claims the key, and
	// the coordinator starts the producer and queues it again once the
	// producer finished (invocation_lazy.go). It opened no row.
	if lazy.deferMiss {
		release()
		s.invocations.recordMiss(job, cacheHash)
		return nil, jobDone{job: job, deferred: true}
	}

	// This task's own entry could not serve it. A plan-level shared node is the
	// second place its work may already exist: another command scheduled the
	// same manifest task over the same project with the same declared inputs.
	// The first member to arrive here leads and
	// executes; the rest wait for it and adopt its result.
	//
	// It is consulted AFTER the lookup on purpose. A member whose own entry hits
	// costs nothing and needs no peer, and it must not take the slot: a hit
	// spawns nothing, so a follower parked on it would be waiting for work that
	// is never going to happen.
	shared := s.enterSharedExecution(job)
	var sharedResult *jobmodel.JobResult
	if shared != nil && !shared.leader {
		// A follower never batches, so the reservation is its own: it gives
		// it back while its leader runs.
		admission.release()
		if s.onSharedFollowerWait != nil {
			s.onSharedFollowerWait(job)
		}
		sharedResult = adoptSharedResult(shared.await(ctx))
		shared.adopted = sharedResult != nil
	}
	return &taskWork{
		job:          job,
		cacheEnabled: cacheEnabled,
		cacheHash:    cacheHash,
		release:      release,
		started:      started,
		shared:       shared,
		sharedResult: sharedResult,
	}, jobDone{}
}

// abandonTask ends an opened task that will not execute: it releases the
// cache lease, opens the row and publishes result as the task's terminal
// result.
func (s *Scheduler) abandonTask(item taskWork, result *jobmodel.JobResult) jobDone {
	item.release()
	s.renderer.JobStart(item.job)
	// A leader that dies before its subprocess exists still owes its followers
	// an answer, or they wait for the run's whole duration.
	// The task's waits are on its result before a follower can copy it, and
	// adoptSharedResult drops them from the copy.
	s.waits.stampWaits(item.job, result)
	item.shared.publish(result)
	return jobDone{job: item.job, result: result}
}

// prepareTask is the pre-execution side of ONE task's lifecycle, run while the
// task holds its task-output locks: drift reference, output preparation and
// emptying, version refresh, preBuild hook, invocation arming and JobStart. It
// returns the work item to execute, or nil plus the terminal row of a
// preparation failure.
func (s *Scheduler) prepareTask(
	ctx context.Context,
	item taskWork,
	mu *sync.Mutex,
	hashes map[string]string,
) (*taskWork, jobDone) {
	job := item.job
	fail := func(err error) (*taskWork, jobDone) {
		return nil, s.abandonTask(item, &jobmodel.JobResult{
			Status: "failed",
			Error:  &jobmodel.JobError{Message: err.Error()},
			// The key was computed before preparation failed, and the record
			// names it like any other keyed verdict.
			CacheKey: item.cacheHash,
			TaskWall: time.Since(item.started),
		})
	}

	// The drift reference is taken here, after every way this task could still
	// be served without writing (a hit, an adopted result) and before anything
	// that writes on its behalf: the preBuild hook and the subprocess are both
	// the run, from the worktree's point of view (task_drift.go).
	if item.sharedResult == nil {
		item.drift = s.snapshotExecutedDrift(job)
	}

	// Detach a prior session's command-output symlink before an executing task
	// can write its declared subtree. The task-owned entry model never relinks a
	// whole command directory, so this is the only shared-output coordination
	// needed after the inferred-capture path is gone.
	if planner.DeclaresCommandOutput(job) {
		if err := s.ensureCommandOutputWritable(job); err != nil {
			return fail(fmt.Errorf("prepare command output: %w", err))
		}
	}

	// A task that executes starts from an empty owned directory, so its entry
	// holds only what this run wrote. The emptying comes after the
	// drift reference, which must see what the worktree held before the run,
	// and after the detach above, so no rename reaches through a link into the
	// store. It comes before everything that writes for this task: the stamp
	// refresh, the preBuild hook and the subprocess. A task that adopts a
	// leader's result executes nothing and captures the tree its leader wrote,
	// so it empties nothing; the planner never shares a task that declares a
	// command-output output, which its leader would not write.
	if item.sharedResult == nil {
		if err := s.emptyOwnedOutputs(job); err != nil {
			return fail(fmt.Errorf("empty declared outputs: %w", err))
		}
	}

	// This project is about to execute rather than reuse an existing artifact.
	// Bring its version metadata to this run's identity once. A stamp whose
	// identity already matches keeps its build time, as an all-hit project's
	// does, so a task that executes on every run rewrites no stamp.
	// A follower executes nothing, and its keys admit no write to the project
	// tree (lockFollowerOutputs): its leader refreshed the stamp and ran the
	// hook in this project.
	if item.sharedResult == nil {
		s.refreshVersionFile(job)

		// Run preBuild hook (once per extension+project pair)
		if err := s.runPreBuildHook(ctx, job); err != nil {
			return fail(fmt.Errorf("preBuild hook: %w", err))
		}
	}

	// A producer of an invocation-scoped resource is STARTING. Creating its
	// private scratch and publishing its lease here — after every way this task
	// could still fail to reach the subprocess, and before the subprocess exists
	// — is what makes "the finalizer runs whenever the producer started" the
	// same statement as "a lease exists on disk".
	if err := s.armInvocation(job, mu, hashes); err != nil {
		return fail(err)
	}

	s.renderer.JobStart(job)
	if item.cacheEnabled && cachekey.DeclaredSourceRewriter(job) {
		// cachekey.ComputeJobCacheHash already populated this exact memoized digest during
		// lookup. Keep the value across execution because another project's
		// source fixer may invalidate the shared memo concurrently.
		item.sourceInputHash, _ = sourceInputDigest(s.ws, job, s.commandParams, s.cache)
	}
	if item.sharedResult == nil && cachekey.TaskIsSourceBound(job) {
		// The stamp is written once per project per session, so it can name a
		// binding an earlier task of this run has moved. Bring it to the
		// current tree first, then read the binding the subprocess is about to
		// read, with or without the cache: settleSourceBinding compares it
		// with the tree the execution leaves. A follower does neither: it
		// adopts its leader's binding with the tree it captures.
		s.restampSourceBinding(job)
		item.sourceBinding, item.sourceBindingStamped = s.stampedSourceBinding(job)
	}
	return &item, jobDone{}
}

// plannedCeiling returns one job's fixed pre-dispatch recommendation and the
// ceiling its subprocess may use. prepareScheduling plans every scheduled job,
// so the recompute is only for a job that reached execution without a plan; it
// reproduces the same deterministic inputs rather than inventing a fallback.
// A missing class entry reads as zero, which max leaves alone.
func (s *Scheduler) plannedCeiling(job *jobmodel.ScheduledJob) (cpuRecommendation, int) {
	classBudget := s.batchCPUBudgetByJob[job.Key()]
	if plan, ok := s.resourcePlanByJob[job.Key()]; ok {
		return plan.recommendation, max(plan.ceiling, classBudget)
	}
	recommendation := s.cpuAlloc.recommend(
		job.EffectiveCPUWeight(),
		job.ExpectedCPUWorkMs,
		float64(job.ExpectedWallMs),
		job.HistoricalCPUCeiling,
		s.criticalityCeilingByJob[job.Key()],
	)
	return recommendation, max(recommendation.budget, classBudget)
}

// acquireGroupCPUBudget takes the ONE CPU ceiling the work items share and
// stamps it on every member. When the execution reserves CPU (reservesCPU), it
// answers that ceiling, which the caller hands back to releaseCeiling once the
// subprocess ends, and zero otherwise. A task with history is granted its
// planned ceiling, raised to the CPUs the running ceilings leave free
// (resourcePool.grantCeiling). A task with no history, or a batch with such a
// member, keeps its planned ceiling, the whole machine. An execution that
// reserves no CPU keeps its planned ceiling.
//
// The ceiling stays group-scoped for a batch, deliberately:
// what a budget bounds is a SUBPROCESS — it is exported as PUTNAMI_CPU_BUDGET
// and, for Go tooling, as GOMAXPROCS — and a batch is one subprocess. Splitting
// it per member would either hand n budgets to a single process tree (each of
// which it would read as its whole allowance) or shrink the shared tool to one
// member's share of the machine while it does n members' work. Every compatible
// planned member instead receives its class's fixed maximum recommendation, so
// the shared tool has enough threads for its most demanding member without
// making physical concurrency depend on runtime group membership.
func (s *Scheduler) acquireGroupCPUBudget(work []taskWork, reservesCPU bool) int {
	if s.cpuAlloc == nil || len(work) == 0 {
		return 0
	}
	// Every grant takes what the running ceilings leave free
	// (resourcePool.grantCeiling).
	grant := func(budget int, cold bool) int {
		budget = min(max(budget, 1), s.cpuAlloc.totalCPU)
		if !reservesCPU {
			return budget
		}
		return s.resources.grantCeiling(budget, cold)
	}
	granted := func(budget int) int {
		if reservesCPU {
			return budget
		}
		return 0
	}
	key := work[0].job.Key()
	if len(work) == 1 {
		job := work[0].job
		recommendation, budget := s.plannedCeiling(job)
		budget = grant(budget, !recommendation.fromHistory)
		job.CPUBudget = s.cpuAlloc.recordGrant(key, job.EffectiveCPUWeight(), job.ExpectedCPUWorkMs, budget)
		job.CPUBudgetHistoryEligible = recommendation.fromHistory
		job.CPUBudgetUnweightedCeiling = recommendation.unweightedCeiling
		return granted(job.CPUBudget)
	}

	weight := 0.0
	weightedWork := 0.0
	budget := 0
	cold := false
	key += "#batch"
	// A batch is one subprocess with one tool-native thread pool. Take the fixed
	// class ceiling (defensively, the max of every member's class) rather than
	// summing the runtime cohort, whose membership varies with cache hits and
	// dependency timing.
	for i := range work {
		job := work[i].job
		memberWeight := job.EffectiveCPUWeight()
		weight += memberWeight
		weightedWork += memberWeight * job.ExpectedCPUWorkMs
		memberRecommendation, memberBudget := s.plannedCeiling(job)
		budget = max(budget, memberBudget)
		cold = cold || !memberRecommendation.fromHistory
	}
	budget = grant(budget, cold)
	expectedCPU := 0.0
	if weight > 0 {
		expectedCPU = weightedWork / weight
	}
	budget = s.cpuAlloc.recordGrant(key, weight, expectedCPU, budget)
	for i := range work {
		work[i].job.CPUBudget = budget
		// The shared class ceiling is not evidence that any one member needs that
		// concurrency when it next runs alone.
		work[i].job.CPUBudgetHistoryEligible = false
		work[i].job.CPUBudgetUnweightedCeiling = 0
	}
	return granted(budget)
}

// taskRun is what the runner returns for ONE work item: the result its last
// execution produced and the instant that execution finished. The instant is
// per item rather than per group so a member that needed no retry is not
// charged for a batch-mate's, which would inflate exactly the walls B5b
// measures the batching economics from.
type taskRun struct {
	result *jobmodel.JobResult
	ranAt  time.Time
}

// runWorkItems is THE runner API: it executes 1..n work items and returns one
// taskRun per item, keyed by job key.
//
// # Retry semantics
//
// Attempt 1 is the SHARED invocation — one subprocess for the whole group.
// Every retry is PER TASK and SOLO: only the members whose own result failed
// re-execute, each on its own plan node, with its own per-task deadline and its
// own live event stream. The whole-batch retry this replaces was wrong in three
// independent ways:
//
//   - it re-ran members that had already succeeded, which is both wasted work
//     and a chance to turn a green member red on a later attempt;
//   - it could not retry a member that failed INSIDE a successful aggregate (a
//     project with lint errors), so `--retry` meant something different
//     depending on whether a task happened to be batched — the exact
//     solo↔batch divergence this slice removes;
//   - a retried batch re-entered the alternate path, so a member that passed on
//     attempt 2 was stored from a slice of an aggregate rather than from its own
//     execution.
//
// The cost of the change is bounded and only on the failure path: with the
// default --retry=0 there are no retries at all and this is byte-identical to
// before, and a leader that dies with --retry=n costs at most n solo attempts
// per member instead of n batches. Everything else in the task's lifecycle
// (lease, hooks, capture model, entry) is already open and is NOT redone: a
// retry is another attempt inside one task, exactly as in the singleton path.
func (s *Scheduler) runWorkItems(ctx context.Context, work []taskWork) map[string]taskRun {
	results := s.runSharedAttempt(ctx, work)
	sharedEnded := time.Now()

	// File the shared attempt's physical execution BEFORE any retry can replace
	// the result that carries it. A batch contributes one entry (every member
	// holds the same execution), and it stays in the ledger even when the split
	// failed and all n members go on to re-execute solo — that subprocess ran,
	// and the run's cost includes it whether or not a surviving record still
	// names it.
	for i := range work {
		s.executions.record(results[work[i].job.Key()])
	}

	maxAttempts := s.cfg.Retry + 1
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	runs := make(map[string]taskRun, len(work))
	for i := range work {
		key := work[i].job.Key()
		run := taskRun{result: results[key], ranAt: sharedEnded}
		for attempt := 1; attempt < maxAttempts; attempt++ {
			// An adopted result has no attempt of its own to repeat: retrying it
			// would spawn the subprocess the shared node exists to avoid, and the
			// leader has already applied this run's retry budget to the identical
			// work.
			if work[i].sharedResult != nil {
				break
			}
			if run.result == nil || run.result.Status != "failed" || ctx.Err() != nil {
				break
			}
			// A retry is another execution, so it starts from an empty owned
			// directory like the first attempt: what the failed attempt wrote is
			// not the output of the one that follows. A retry that cannot be
			// given that directory is not attempted, and the task keeps the
			// failure it already has.
			if err := s.emptyOwnedOutputs(work[i].job); err != nil {
				slog.Warn("retry not attempted: cannot empty declared outputs",
					"project", work[i].job.Project.Name, "job", work[i].job.JobDef.Name, "error", err)
				break
			}
			run.result = retainFirstEventLatency(run.result, s.runTaskAttempt(ctx, work[i].job, nil))
			// Each retry is another physical execution. The task record will name
			// only the final one, so recording here is what keeps the superseded
			// attempts' wall, CPU and RSS in the run's cost.
			s.executions.record(run.result)
			run.ranAt = time.Now()
		}
		// A source-bound execution that moved its own project's binding
		// executes once more at the binding it left, and work[i] takes the
		// binding of that execution, which closeTask stores the entry at.
		s.settleSourceBinding(ctx, &work[i], &run)
		runs[key] = run
	}
	return runs
}

// runSharedAttempt performs the ONE subprocess invocation the group shares.
//
// n == 1 is the ordinary singleton spawn, streaming its events live. n > 1
// spawns the batch leader and splits its typed wire back onto the members
// (scheduler_batch_exec.go); either way the caller receives one result per work
// item and cannot tell which shape produced it.
func (s *Scheduler) runSharedAttempt(ctx context.Context, work []taskWork) map[string]*jobmodel.JobResult {
	if len(work) == 1 {
		// A follower of a plan-level shared node already holds the result its
		// leader produced. This is the ONE place the subprocess is skipped; every
		// other step of the lifecycle — lease, hooks, capture, entry, session row
		// — runs exactly as it would for a task that executed.
		if work[0].sharedResult != nil {
			s.replayResultEvents(work[0].job, work[0].sharedResult)
			return map[string]*jobmodel.JobResult{work[0].job.Key(): work[0].sharedResult}
		}
		return map[string]*jobmodel.JobResult{work[0].job.Key(): s.runTaskAttempt(ctx, work[0].job, nil)}
	}
	return s.runBatchAttempt(ctx, work)
}

// runTaskAttempt is ONE ordinary subprocess attempt for ONE task: the job's own
// definition, its own per-task deadline, its own live event stream. It is what
// a singleton dispatch runs and what a failed batch member re-executes as.
//
// render receives the attempt's live events, after redaction; nil renders them
// as they arrive.
func (s *Scheduler) runTaskAttempt(ctx context.Context, job *jobmodel.ScheduledJob, render jobmodel.EventHandler) *jobmodel.JobResult {
	if s.answerOnly != nil {
		// A settling run executes nothing (answer_only.go): a finalizer, which
		// reaches here without a lookup, included.
		return refusedExecution()
	}
	if render == nil {
		render = func(event jobmodel.RawJobEvent) { s.renderer.JobEvent(job, event) }
	}
	ctx = s.processCapabilities.contextForJob(ctx, job)
	if s.cfg.ServeSteps[job.Key()] {
		ctx = withServeStep(ctx)
	}
	var before cachekey.VerificationTreeSnapshot
	var observationErr error
	if s.cfg.CacheVerification {
		before, observationErr = cachekey.SnapshotJobWorkspaceTree(s.ws, job)
	}
	result, err := runJob(
		ctx,
		s.ws,
		job,
		s.taskParams,
		s.commandDefaults(job),
		s.cfg.VersionInfo,
		s.jobProcessEnvFor(job),
		s.invocations.eventSink(job, render),
	)
	if err != nil {
		result = spawnFailureResult(ctx, err)
	}
	if s.cfg.CacheVerification {
		after, err := cachekey.SnapshotJobWorkspaceTree(s.ws, job)
		if observationErr == nil {
			observationErr = err
		}
		if observationErr != nil {
			result.VerificationError = observationErr.Error()
		} else {
			result.VerificationWrites = cachekey.DiffVerificationTreeSnapshots(before, after)
		}
	}
	return result
}

// closeTask is the write side of ONE task's lifecycle: publication through
// finalizeExecutedJob and the scheduler-level wall.
//
// The wall is measured from run.ranAt — when THIS task's execution finished —
// rather than from "now", so member k's wall is free of members 0..k-1's
// finalization and a batch member's reported wall stays comparable to the same
// task's wall when it runs alone. item.started precedes every attempt's spawn
// and run.ranAt follows every attempt's return, so the wall contains the
// startup latency the result carries.
func (s *Scheduler) closeTask(
	ctx context.Context,
	item taskWork,
	run taskRun,
	mu *sync.Mutex,
	hashes map[string]string,
) jobDone {
	finalizeStarted := time.Now()
	result := run.result
	if result != nil {
		// Confinement runs BEFORE publication: a sensitive path or its bytes must
		// never reach the cache entry, the session record, or the renderer's
		// completion row, and the producer's declared artifacts must exist before
		// the frontier is allowed to consume them.
		//
		// VALIDATION FIRST. provisioned is what derives the needles, from the
		// artifacts the task just wrote, so running the guard ahead of it matched
		// the PRODUCER's own result — its error, its data, its events — against an
		// empty set and published whatever it had echoed. Ordering it after is the
		// only way the producer is guarded with the needles derived from what it
		// produced.
		cause := s.invocations.provisioned(item.job, result)
		result = s.invocations.guardResult(item.job, result)
		// The producer's live stream was withheld until this moment for the same
		// reason; it is redacted with the same needle set and released now, after
		// the guard has read the events it shares its payload maps with.
		s.invocations.releaseProducerEvents(item.job, func(event jobmodel.RawJobEvent) {
			s.renderer.JobEvent(item.job, event)
		})
		// Producer replay observes the complete spooled stream, including events
		// omitted from bounded JobResult.Events. Fold its leak side channel into
		// the verdict before any cache/session/result publication.
		result = s.invocations.guardResult(item.job, result)
		if cause != nil && (result.Error == nil || result.Error.Code != extensionproto.FailureSensitiveLeakDetected) {
			result.Status = "failed"
			result.Error = cause
		}
	}
	if result == nil {
		// Unreachable by construction: a split that cannot name every member
		// fails the whole group instead (sharedFailureResults). Kept so a future
		// runner shape cannot silently publish a nil row.
		result = &jobmodel.JobResult{
			Status: "failed",
			Error:  &jobmodel.JobError{Message: "runner returned no result for " + item.job.Key()},
		}
	}
	if item.sharedResult == nil && cachekey.TaskIsSourceBound(item.job) {
		// The entry is stored at a key that binds the binding the outputs
		// embed, so a later run finds it only at that binding.
		result.SourceBinding, result.SourceBindingStamped = item.sourceBinding, item.sourceBindingStamped
	}
	result = s.finalizeExecutedJob(
		ctx, item.job, result, item.cacheEnabled, item.cacheHash, item.sourceInputHash, item.shared, mu, hashes)
	// Drift is judged AFTER publication on purpose: the entry holds the
	// successful run the task did, and the failure cache never sees a verdict
	// that depends on the worktree rather than on the key (task_drift.go). A
	// follower adopts its leader's already-judged result.
	if item.sharedResult == nil {
		result = s.judgeExecutedDrift(item.job, result, item.drift)
	}
	result.CacheKey = item.cacheHash
	result.TaskWall = run.ranAt.Sub(item.started) + time.Since(finalizeStarted)
	// The leader of a plan-level shared node releases its followers here, once
	// its outputs are on disk, its entry is published and its result is final —
	// so a follower captures the same tree the leader was cached from and can
	// never observe a half-written one. Non-leaders and unshared tasks no-op.
	// The task's waits are on its result before a follower can copy it, and
	// adoptSharedResult drops them from the copy.
	s.waits.stampWaits(item.job, result)
	item.shared.publish(result)
	return jobDone{job: item.job, result: result}
}

// spawnFailureResult classifies a RunJob error that never produced a result: a
// cancellation that is not a deadline is the session being cut short, anything
// else is this task failing.
func spawnFailureResult(ctx context.Context, err error) *jobmodel.JobResult {
	if ctx.Err() != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &jobmodel.JobResult{Status: "canceled"}
	}
	// TimedOut marks the deadline structurally so no consumer has to read the
	// message: a timeout is a function of host load, not of the cache key, and
	// the failure cache must never pin one as this key's verdict.
	return &jobmodel.JobResult{
		Status:   "failed",
		TimedOut: errors.Is(ctx.Err(), context.DeadlineExceeded),
		Error:    &jobmodel.JobError{Message: err.Error()},
	}
}

// retainFirstEventLatency carries the FIRST attempt's startup latency onto a
// retry's result. The measurement answers "how long did this task take to say
// anything", which the first attempt already answered; the singleton retry loop
// has always kept it and a per-task batch retry must not report differently.
func retainFirstEventLatency(previous, next *jobmodel.JobResult) *jobmodel.JobResult {
	if previous != nil && previous.FirstEventObserved && next != nil {
		next.SpawnToFirstEvent = previous.SpawnToFirstEvent
		next.FirstEventObserved = true
	}
	return next
}

// jobProcessEnv returns the run-level environment every job subprocess of this
// run receives on top of its own: this run's session id, and — when a remote
// cache is in force — the provider's object-cache socket and the resolved trust
// policy (protocol/cache ObjectCacheSocketEnv, CacheTrustEnv).
//
// It is RUN-level on purpose — the same values for every job — and
// execution-only: it reaches cmd.Env and nothing else, so it cannot move a cache
// key, a run marker, or the task params a job's identity is computed from.
//
// The two groups have DIFFERENT gates, and the difference matters. The cache
// entries are withheld under --no-cache, because a run that consults no cache
// must not hand its jobs a cache to consult either. The session id is not: it
// describes who spawned the process, a fact that stays true however the run is
// cached, and gating it would make nested runs invisible to accounting exactly
// on the uncached runs whose cost is worth the most.
//
// Withholding means ABSENT in the job, not "whatever this process inherited":
// buildJobInvocation strips the outer run's pair from os.Environ before
// appending this slice, so a nested --no-cache run never hands its jobs its
// parent's socket.
func (s *Scheduler) jobProcessEnv() []string {
	var env []string
	if s.cfg.SessionID != "" {
		env = append(env, protocolcli.ParentSessionEnv+"="+s.cfg.SessionID)
	}
	if s.remote != nil && !s.cfg.NoCache {
		env = append(env, s.remote.ObjectCacheJobEnv()...)
	}
	return env
}

// jobProcessEnvFor is jobProcessEnv for one job, plus ServeProcessEnv when the
// job is one of the run's serve-workload steps (SchedulerConfig.ServeSteps).
// The serve entries come last, after the run-level ones, and a finite step
// never receives them. Inside a serve watch loop a serve step also receives
// protocolcli.ServeRestartsEnv, before the supervisor's entries. The batch
// attempt keeps jobProcessEnv: a serve step is never batched, and a step that
// does not receive the entries fails closed.
func (s *Scheduler) jobProcessEnvFor(job *jobmodel.ScheduledJob) []string {
	env := s.jobProcessEnv()
	if job == nil || !s.cfg.ServeSteps[job.Key()] {
		return env
	}
	if s.cfg.ServeRestartedByWatch {
		env = append(env, protocolcli.ServeRestartsEnv+"="+protocolcli.ServeRestartsWatch)
	}
	return append(env, s.cfg.ServeProcessEnv...)
}

// commandDefaults resolves the workspace config defaults for a job's command.
func (s *Scheduler) commandDefaults(job *jobmodel.ScheduledJob) map[string]any {
	if s.ws == nil || s.ws.Config == nil {
		return map[string]any{}
	}
	return s.ws.Config.GetCommandDefaults(jobmodel.JobCommandName(job), job.Extension.Name)
}

// finalizeExecutedJob applies the per-project history, source-mutation, cache
// publication, and remote-upload semantics after a real execution. It is
// reached through closeTask by EVERY executed task, batched or not, with that
// task's own result — so a batch member publishes the same task-owned entry
// and remote upload it would have published alone.
func (s *Scheduler) finalizeExecutedJob(
	ctx context.Context,
	job *jobmodel.ScheduledJob,
	result *jobmodel.JobResult,
	cacheEnabled bool,
	cacheHash string,
	sourceInputHash string,
	shared *sharedExecutionLease,
	mu *sync.Mutex,
	hashes map[string]string,
) *jobmodel.JobResult {
	// A real task may update tracked source bytes even when those sidecars cannot
	// be declared as task-owned outputs (Go describe/generate are the canonical
	// examples). The next version-stamp refresh must therefore recompute this
	// project's binding rather than reuse the pre-execution value.
	s.invalidateCapabilitySourceBindingsForProject(job)

	// Fold the execution into the run history so future runs can boost tasks
	// that are CPU-unbalanced against their same-named peers and dispatch
	// long poles first. Only successful real executions teach the store.
	s.taskStats.record(job, result)

	// The task wrote its declared outputs, whatever its verdict. Every memoized
	// input digest those paths can move is dropped before its result is
	// published, so a task that reads them keys the bytes it reads
	// (cachekey/key_movement.go).
	s.invalidateWritten(cachekey.DeclaredOutputPaths(s.outputRoots(), job, result))

	// A task that may have rewritten the worktree's sources invalidates the
	// memoized input digests for every later job, whatever its verdict: a fix
	// that wrote some files and then failed still moved them, and the readers
	// the planner orders after it must key the bytes it left. A task that
	// declares only the files it rewrites, as a tidy does, invalidates those
	// files alone: every other stamp and the cut elsewhere stay served from
	// memory, as the key movement already trusts that declaration
	// (cachekey/key_movement.go). When caching is active and it succeeded,
	// recompute its keyed project-source digest: only unchanged source bytes
	// prove that a stored green verdict can be reused without skipping edits.
	if cachekey.RewritesSourceTree(job) && s.cache != nil {
		if cachekey.RewritesSourcesAnywhere(job) {
			s.invalidateEverything()
		} else {
			s.invalidateWritten(cachekey.RewrittenFilePaths(s.ws.Root, job))
		}
		if result.Status == "success" && cacheEnabled && cacheHash != "" {
			afterSourceHash, err := sourceInputDigest(s.ws, job, s.commandParams, s.cache)
			result.SourceMutated = sourceInputHash == "" || err != nil ||
				afterSourceHash == "" || afterSourceHash != sourceInputHash
		}
	}

	// Publish this task's IDENTITY for its dependents, whether or not this run
	// may read or write an entry at it. A bypassed job's dependents are bypassed
	// too (NewCacheBypass walks the cache-key closure), so this can only ever
	// feed another bypassed key — and without it a --no-cache run would derive a
	// different key for the same inputs, which is the address the forget below
	// has to name to be worth anything.
	if cacheHash != "" && cachekey.IsCacheableResult(job, result) {
		mu.Lock()
		hashes[job.Key()] = cacheHash
		mu.Unlock()
	}

	// Cache store (on success, or a deterministic in-job skip) always publishes
	// a task-owned entry, unless the result names an unavailable service. cachekey.IsCacheEnabled admits only usesDeclaredCapture jobs.
	// The entry key is the cache key, except for a source-bound task: its key
	// also binds the binding the execution was stamped with, and a stamp that
	// named none stores nothing (source_bound.go).
	//
	// A follower of a shared node stores only the file set its leader stored
	// (scheduler_shared.go), and the leader records that set for it before it
	// publishes its result.
	entryKey := s.executedEntryKey(job, cacheEnabled, cacheHash, result)
	expect, storable := shared.expectedCapture()
	if storable && cacheEnabled && s.cache != nil && entryKey != "" && cachekey.IsCacheableResult(job, result) &&
		!cachekey.ResultNamesUnavailableService(result) {
		entry := s.storeDeclaredEntry(job, result, entryKey, expect)
		shared.recordCapture(entry)
		if entry != nil && !result.SourceMutated && s.remote != nil {
			s.remote.UploadTaskEntry(ctx, entryKey, job, s.cache)
		}
	}

	// The negative side of the same publication: record a failure this key's
	// inputs fully explain, or delete the one a success at this key has just
	// disproved. Local only — the record has no remote address to travel to.
	s.recordExecutedOutcome(job, result, cacheEnabled, cacheHash)

	// The artifacts a planned consumer binds are published from the files the
	// task left, before any dependent starts (artifact_digests.go). An in-job
	// skip publishes them too, cached or not: a consumer keys on the bytes it
	// reads, and a skip whose result is not cacheable, which publishes no key,
	// would otherwise leave its consumer folding a fixed value for them.
	if result.Status == "success" || cachekey.IsCacheableResult(job, result) || inJobSkip(result) {
		s.publishArtifactDigests(job, result, nil, mu, hashes)
	}

	return result
}

// lookupRestoreOrClaim handles the complete read side before openTask mutates
// outputs or starts hooks: local lookup, remote restoration, then per-key lease
// ownership for a genuine miss. The returned release is always non-nil.
func (s *Scheduler) lookupRestoreOrClaim(
	ctx context.Context,
	job *jobmodel.ScheduledJob,
	cacheEnabled bool,
	mu *sync.Mutex,
	hashes map[string]string,
	admission *groupAdmission,
	lazy lazyMiss,
) (string, *jobmodel.JobResult, func()) {
	noop := func() {}
	if s.answerOnly != nil {
		if reason := s.refusesAll(); reason != "" {
			return "", s.notAnswered(job, reason), noop
		}
		if s.cache == nil || !cacheEnabled {
			return "", s.notAnswered(job, "the task cannot be served from the cache"), noop
		}
	}
	if s.cache == nil {
		if err := cachekey.ValidateUnkeyedInputSelectors(s.ws, job, s.commandParams, s.cache.InputResolver()); err != nil {
			s.renderer.JobStart(job)
			return "", &jobmodel.JobResult{Status: string(jobmodel.TaskStatusFailed), Error: &jobmodel.JobError{Message: err.Error()}}, noop
		}
		return "", nil, noop
	}

	// cachekey.ComputeJobCacheHash only mixes in the keys of this job's direct
	// dependencies, and what a keyless one stands for, so dependencyKeys
	// reads just those entries rather than the whole (growing) hashes map.
	hashCopy, dependencyErr := s.dependencyKeys(job, mu, hashes)
	// A keyless dependency whose identity cannot be computed fails the key
	// of every cacheable job that reads it, as the key's own error would.
	failedDependency := func() (string, *jobmodel.JobResult, func()) {
		if failed := s.keyFailure(job, dependencyErr); failed != nil {
			return "", failed, noop
		}
		return "", nil, noop
	}

	// A BYPASSED task (--no-cache, or --no-cache-projects over its closure) is
	// refused every entry, but it still has an IDENTITY, and this is where it
	// is computed. finalizeExecutedJob needs it for the only two things a
	// bypassed run may do with a key: publish it for the (also bypassed)
	// dependents that fold it into their own, and delete a recorded failure
	// that this run's SUCCESS has just disproved — see recordExecutedOutcome
	// for why deleting is the one store write a bypass permits.
	//
	// A task that CANNOT use the cache has no identity and nothing to forget,
	// so it keeps the empty key and the whole path stays a no-op. The
	// computation is deliberately NOT recorded in CacheStats: nothing was
	// served, and a bypassed run must not report cache wall it never spent
	// serving anything.
	if !cacheEnabled {
		if !jobmodel.CanUseCache(job) {
			if err := cachekey.ValidateUnkeyedInputSelectors(s.ws, job, s.commandParams, s.cache.InputResolver()); err != nil {
				s.renderer.JobStart(job)
				return "", &jobmodel.JobResult{Status: string(jobmodel.TaskStatusFailed), Error: &jobmodel.JobError{Message: err.Error()}}, noop
			}
			s.memoizeKeylessIdentity(job, mu, hashes)
			return "", nil, noop
		}
		if dependencyErr != nil {
			return failedDependency()
		}
		keyStarted := time.Now()
		hash, err := cachekey.ComputeJobCacheHash(s.ws, job, s.commandParams, s.cfg.VersionInfo, s.cache, hashCopy)
		s.waits.key(job, keyStarted)
		if err != nil {
			if failed := s.keyFailure(job, err); failed != nil {
				return "", failed, noop
			}
			return "", nil, noop
		}
		return hash, nil, noop
	}
	if dependencyErr != nil {
		return failedDependency()
	}
	s.lookups.Add(1)
	return s.lookupDeclaredEntry(ctx, job, hashCopy, mu, hashes, admission, lazy)
}

// cacheCoalescer is the three store operations the claim-or-wait loop needs,
// so every task-owned entry shares one implementation of lease semantics.
type cacheCoalescer interface {
	claim(hash string, estimatedCost time.Duration) (bool, func())
	wait(ctx context.Context, hash string, timeout time.Duration) error
	// restore consumes an entry the lease winner published, or returns nil when
	// there is none this job can use.
	restore(ctx context.Context, hash string) *jobmodel.JobResult
}

// coalesceMiss turns a production cache miss into claim-or-wait. A lease
// winner proceeds with execution and holds the returned release function until
// the task lifecycle has either published or abandoned the result. A loser consumes the
// winner's atomically-published entry; expiry retries the claim so exactly one
// waiter takes over, while timeout, cancellation, or storage errors preserve the
// previous reliable behavior by falling through to independent execution.
func (s *Scheduler) coalesceMiss(
	ctx context.Context,
	job *jobmodel.ScheduledJob,
	hash string,
	coalescer cacheCoalescer,
	admission *groupAdmission,
) (*jobmodel.JobResult, func()) {
	noop := func() {}
	estimatedCost := time.Duration(job.ExpectedWallMs) * time.Millisecond
	waitDeadline := time.Now().Add(s.cacheLeaseWaitTimeout(job))

	for ctx.Err() == nil {
		// The CPU comes before the lease: an owner never waits for CPU while
		// another task or session waits for its lease (groupAdmission).
		if !admission.acquire(ctx) {
			return nil, noop
		}
		winner, release := coalescer.claim(hash, estimatedCost)
		if winner {
			admission.pin()
			return nil, release
		}
		admission.yield()

		remaining := time.Until(waitDeadline)
		if remaining <= 0 {
			return nil, noop
		}
		if s.onCacheLeaseWait != nil {
			s.onCacheLeaseWait(job)
		}
		waitStarted := time.Now()
		err := coalescer.wait(ctx, hash, remaining)
		s.waits.lockWait(job, waitStarted)
		if err == nil {
			restoreStarted := time.Now()
			result := coalescer.restore(ctx, hash)
			if result != nil {
				s.waits.restore(job, restoreStarted)
				// The entry was absent when this scheduler arrived and was
				// published by the lease owner while we waited. Keep the stored
				// execution status for DAG semantics, but report the reuse as
				// coalesced rather than as an ordinary warm-cache hit.
				result.MarkReuse(jobmodel.ReuseCoalesced)
				return result, noop
			}
			// The winner reported a publish but its entry is unavailable or cannot
			// satisfy this job. Computing locally is the bounded reliability fallback.
			return nil, noop
		}
		if !errors.Is(err, store.ErrLeaseExpired) {
			return nil, noop
		}
	}

	return nil, noop
}

// cacheLeaseWaitTimeout bounds coalescing by the same subprocess timeout the
// owner receives, expanded for configured retries. A crashed owner normally
// wakes waiters much earlier through the lease TTL; this ceiling handles a live
// but wedged owner and keeps coordination strictly best-effort.
func (s *Scheduler) cacheLeaseWaitTimeout(job *jobmodel.ScheduledJob) time.Duration {
	timeoutMs := DefaultTimeoutMs
	if resolved := job.EffectiveTimeoutMs(); resolved > 0 {
		timeoutMs = resolved
	}
	attempts := s.cfg.Retry + 1
	if attempts < 1 {
		attempts = 1
	}
	return time.Duration(boundedDeadlineMs(timeoutMs, attempts)) * time.Millisecond
}

// replayCacheEvents reproduces a cold run's renderer sequence for a cache hit:
// job:start followed by a job:event for each report-relevant record captured
// from the cached execution (result, metrics, diagnostics, summaries, meta,
// artifacts — the set retained by cacheResultEventType). Without this, a warm
// run emitted only job:start and a cache-hit job:end, silently dropping the
// result event that carries testSummary/coverageSummary from the JSONL stream.
// The captured events are display/report-only on every renderer
// (LiveRenderer.JobEvent mutates only display state; metric/diagnostic counters
// are folded in JobComplete's captureMetrics, so replaying does not double
// count), so this stays a faithful, side-effect-free replay.
//
// Cache keys do not include the CLI version, so entries written before result
// events were captured survive an upgrade with result.Data but no cached
// result event. When the replayed set lacks one, cachekey.SynthesizeResultEvent rebuilds
// it from the restored result so those legacy warm streams still carry
// testSummary/coverageSummary and fold like a cold run — emitted last, matching
// the order a cold subprocess streams its result event.
func (s *Scheduler) replayCacheEvents(job *jobmodel.ScheduledJob, result *jobmodel.JobResult) {
	s.renderer.JobStart(job)
	s.replayResultEvents(job, result)
}

// replayResultEvents emits a reused result's captured events as this job's own,
// without opening the job — the half of replayCacheEvents a caller that has
// already emitted job:start needs.
//
// A follower of a plan-level shared node is that caller: it went through
// openTask like any executing task and has already been
// started, but its "execution" was another node's, so its stream has to be
// replayed the way a cache hit's is or the renderers see a task that completed
// having said nothing.
//
// The events the entry that result.EntryRecords names supplied reach the
// renderers marked FromCacheEntry, so a session recorder can tell them from
// the events this run added.
func (s *Scheduler) replayResultEvents(job *jobmodel.ScheduledJob, result *jobmodel.JobResult) {
	if result == nil {
		return
	}
	fromEntry := 0
	if result.EntryRecords != nil {
		fromEntry = result.EntryRecords.Events
	}
	sawResult := false
	for i, ev := range result.Events {
		if ev.Type == jobmodel.EventTypeResult {
			sawResult = true
		}
		ev.FromCacheEntry = i < fromEntry
		s.renderer.JobEvent(job, ev)
	}
	if !sawResult {
		if ev, ok := cachekey.SynthesizeResultEvent(result); ok {
			s.renderer.JobEvent(job, ev)
		}
	}
}

// refreshVersionFile brings the build stamp of job's project to this run's
// identity, once per project and session, before the first task of the
// project that executes. It writes only when the stamp's identity differs
// from the run's: its source binding moved since prepareRun, or no stamp is
// there. A matching stamp keeps its bytes, build time included.
// buildTime is read only as information, by a workload's /version answer and
// the TypeScript getBuildInfo(). No key over a plain file pattern or a generate
// asset holds it (store.versionStampInvocationFields); a raw git: input over a
// stamp Git does not ignore does, and moves only when the identity does.
func (s *Scheduler) refreshVersionFile(job *jobmodel.ScheduledJob) {
	if job == nil || job.Project == nil {
		return
	}
	s.versionFilesMu.Lock()
	defer s.versionFilesMu.Unlock()
	if s.versionFiles[job.Project.Path] {
		return
	}
	s.versionFiles[job.Project.Path] = true
	started := time.Now()
	spawned := generateVersionFilesAtWithSourceBindings(
		s.ws, []*jobmodel.ScheduledJob{job}, s.cfg.VersionInfo, s.versionBuildTime, true, s.capabilitySourceBindings,
	)
	s.cacheStats.RecordLocalBindings(started, time.Now(), spawned)
}

// restampRestoredVersionStamp puts THIS run's build stamp back after a cache hit
// replaced a project's .gen subtree with a stored one.
//
// A generation entry is keyed on its content inputs rather than on
// the commit, so one entry is legitimately reused across revisions — and the
// .gen/version.json it carries names the revision that PRODUCED it. Leaving that
// stamp standing means `putnami deploy` reads <workload>/.gen/version.json
// and ships the previous commit's identity under the new release tag. Doing the
// re-stamp here, at the single convergence point of the local, remote and
// coalesced restores (see lookupDeclaredEntry) and BEFORE the hit is published,
// is what makes "the stamp reports the current SHA" hold on all three legs
// instead of on whichever one a fix happened to be written for.
//
// preserveMatching is TRUE, and that is what keeps that class of stale stamp
// shut. When every
// identity field already matches — re-running the same commit, the ordinary case
// — the restored file is left byte-for-byte alone, so buildTime does not churn.
// When it differs, the rewrite lands on exactly the identity
// preserveMatchingVersionFiles seeded before ANY key was computed. Either way the
// run ends holding the identity every key computed in this run hashed. A
// digest memoized from the stamp the restore put back can still be stale, so
// the caller drops the digests of the stamp whenever this call rewrote it.
//
// It deliberately does NOT claim the versionFiles slot refreshVersionFile owns:
// this write serves a project that reused an artifact, and the first task of
// the project that executes still brings the stamp to the run's identity.
//
// The mutex serializes this writer against refreshVersionFile, but a cache-key
// READ of the stamp takes no lock, so between the materialize and this call a
// stale identity is briefly on disk. Nothing in the same project can observe it:
// serializeWriteResources puts every declared READER of the `gen` resource
// either after the writer it derives from or before the first writer, so a gen
// reader never runs concurrently with the gen restore, and the restore drops the
// memoized digests of the paths it rewrote only after this call, so no digest
// of the stale stamp outlives the restore. Widening the window would mean
// giving the stamp a lock every key computation has to take, which is a cost
// paid on every task to close a window nothing reaches.
//
// It returns the stamp's path when it rewrote the stamp, so the restore drops
// the digests of the stamp it replaced even when the restore wrote no output.
func (s *Scheduler) restampRestoredVersionStamp(job *jobmodel.ScheduledJob, entry *store.TaskEntry) string {
	if job == nil || job.Project == nil || !restoreReplacesVersionStamp(entry) {
		return ""
	}
	s.versionFilesMu.Lock()
	defer s.versionFilesMu.Unlock()
	stamp := ""
	if s.ws != nil {
		stamp = filepath.Join(s.ws.Root, job.Project.Path, filepath.FromSlash(versionStampRelPath))
	}
	before, beforeErr := os.Lstat(stamp)
	started := time.Now()
	spawned := generateVersionFilesAtWithSourceBindings(
		s.ws, []*jobmodel.ScheduledJob{job}, s.cfg.VersionInfo, s.versionBuildTime, true, s.capabilitySourceBindings,
	)
	s.cacheStats.RecordLocalBindings(started, time.Now(), spawned)
	after, afterErr := os.Lstat(stamp)
	if stamp == "" || (beforeErr == nil && afterErr == nil && os.SameFile(before, after) &&
		before.ModTime().Equal(after.ModTime()) && before.Size() == after.Size()) ||
		(beforeErr != nil && afterErr != nil) {
		return ""
	}
	return stamp
}

// emitSessionJobEnd emits a session event for job completion.
func (s *Scheduler) emitSessionJobEnd(job *jobmodel.ScheduledJob, result *jobmodel.JobResult) {
	if s.onSessionEvent == nil {
		return
	}
	s.sessionEndedMu.Lock()
	if s.sessionEnded[job.Key()] {
		s.sessionEndedMu.Unlock()
		return
	}
	if s.sessionEnded == nil {
		s.sessionEnded = make(map[string]bool)
	}
	s.sessionEnded[job.Key()] = true
	s.sessionEndedMu.Unlock()

	// One projection, two representations: the typed task the in-process
	// consumers read and the untyped payload events.jsonl persists, the latter
	// derived from the former so they cannot drift.
	task := jobmodel.TaskSummaryOf(job, result)
	s.onSessionEvent(jobmodel.SessionRecord{
		JobKey: job.Key(),
		Type:   jobmodel.SessionRecordJobEnd,
		Data:   JobEndPayload(&task, job.CPUBudget),
		Task:   &task,
	})
}

// JobEndPayload renders a task's terminal result as the untyped job:end payload
// events.jsonl persists. It is the ONLY producer of that shape.
//
// The key set and the value types are a wire contract:
// internal/commands/sessions/sessions_helpers.go reads "duration", "cache" and "coalesced"
// off a recorded session, and workspace_state projects the rest into
// session.json's job table. TestJobEndPayload_PinsTheRecordedWire pins them.
func JobEndPayload(task *jobmodel.TaskResult, cpuBudget int) map[string]any {
	data := map[string]any{
		"project":    task.Project,
		"job":        task.Job,
		"taskKind":   task.TaskKind,
		"extension":  task.Extension,
		"status":     string(task.Status),
		"outcome":    task.Outcome(),
		"duration":   task.Timing.Duration.Milliseconds(),
		"taskWallMs": task.Timing.TaskWall.Milliseconds(),
		"cache":      task.Reuse.CacheHit(),
		"coalesced":  task.Reuse == jobmodel.ReuseCoalesced,
	}
	if task.Timing.FirstEventObserved {
		data["spawnToFirstEventMs"] = task.Timing.SpawnToFirstEvent.Milliseconds()
	}
	if cpuBudget > 0 {
		data["cpuBudget"] = cpuBudget
	}
	if task.Timing.CPUTime > 0 {
		data["cpuTimeMs"] = task.Timing.CPUTime.Milliseconds()
	}
	// The physical execution this logical row came out of. Batch members carry
	// the SAME id, so a reader of this log can de-duplicate a batch's cost
	// instead of adding one copy of it per member; it is
	// absent for a row that spawned nothing. Additive: every key above keeps its
	// name, type and meaning.
	if task.Execution != nil && task.Execution.ID != "" {
		data["executionId"] = task.Execution.ID
	}
	if task.Error != nil {
		data["error"] = task.Error.Message
	}
	return data
}

// runPreBuildHook runs the extension's preBuild hook for a job at most once
// per extension+project pair. Concurrent callers with the same key block until
// the in-flight run completes and observe the same error (so a failed hook
// fails every dependent job instead of being silently skipped). The hook runs
// inside its task's preparation hold and receives the held task-output lock
// ids ctx carries, so a nested session it starts never waits for its own task.
//
// A job of a hosted install's dependency fetch (WithDependencyFetch) runs no
// preBuild hook: a fetch runs no workspace code, and a hook is repository code
// that would run while another extension's fetch holds the job credential.
func (s *Scheduler) runPreBuildHook(ctx context.Context, job *jobmodel.ScheduledJob) error {
	if job.Extension.Hooks == nil || job.Extension.Hooks.PreBuild == nil || dependencyFetch(ctx) {
		return nil
	}

	hookKey := preBuildHookKey(job)

	s.hooksMu.Lock()
	slot, exists := s.hookSlots[hookKey]
	if !exists {
		slot = &hookSlot{done: make(chan struct{})}
		s.hookSlots[hookKey] = slot
	}
	s.hooksMu.Unlock()

	if !exists {
		_, slot.err = runPreBuildHookFunc(ctx, s.ws, job.Extension, job.Project, s.cfg.Debug, heldOutputLocksHookEnv(ctx))
		close(slot.done)
		return slot.err
	}

	select {
	case <-slot.done:
		return slot.err
	case <-ctx.Done():
		return ctx.Err()
	}
}
