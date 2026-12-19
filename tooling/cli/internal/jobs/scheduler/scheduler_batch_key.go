package scheduler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/store"
)

// readyBatch returns the content identity used to group already-ready jobs,
// cached or not, together with the project cap that key folds (0 is unbounded). An empty key
// means the job keeps the historical singleton dispatch path. Returning both
// from one computation is what makes the cap a group is filled to the cap its
// key was computed with: a group only admits peers sharing the leader's key,
// so the leader's cap is the group's.
//
// The key reads the tree as it is when called: the job's input files and the
// content of its config files. Dispatch reads it through pendingBatch, which
// captures it when the job becomes ready.
func (s *Scheduler) readyBatch(job *jobmodel.ScheduledJob) (string, int) {
	fields, maxProjects, ok := s.batchFamily(job)
	if !ok {
		return "", 0
	}
	if len(job.JobDef.FilePatterns) > 0 {
		hasInputs, err := store.HasMatchingFiles(
			filepath.Join(s.ws.Root, job.Project.Path),
			job.JobDef.FilePatterns,
			cachekey.JobInputExpander(s.ws, job, s.commandParams, s.cache.InputResolver()),
		)
		if err != nil || !hasInputs {
			return "", 0
		}
	}
	configDigest, ok := s.batchConfigDigest(job)
	if !ok {
		// Batchability is tolerant: an unreadable declared config must never
		// make a previously valid singleton task fail.
		return "", 0
	}
	// The config digest keeps its place before the parameters, so the key
	// stays byte for byte the one a dispatch group was formed by.
	last := len(fields) - 1
	key := hashBatchFields(append(append(fields[:last:last], configDigest), fields[last]))
	if s.cfg.Debug {
		slog.Debug("scheduler batch candidate", "job", job.Key(), "batchKey", key, "maxProjects", maxProjects)
	}
	return key, maxProjects
}

// batchFamilyKey is the part of a job's batch key that the plan fixes: every
// field but the content of its config files and the presence of its inputs.
// Two jobs with different family keys never share a batch, so a job waits
// only for the peers of its family (scheduler_batch_verb.go). Empty means the
// job never batches.
func (s *Scheduler) batchFamilyKey(job *jobmodel.ScheduledJob) string {
	fields, _, ok := s.batchFamily(job)
	if !ok {
		return ""
	}
	return hashBatchFields(fields)
}

// hashBatchFields hashes the fields of a batch key, each one closed by a zero
// byte.
func hashBatchFields(fields []string) string {
	h := sha256.New()
	for _, field := range fields {
		_, _ = h.Write([]byte(field))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// batchFamily returns the fields of a job's batch key that the plan fixes,
// with the project cap they fold, and whether the job batches at all.
func (s *Scheduler) batchFamily(job *jobmodel.ScheduledJob) ([]string, int, bool) {
	if s.cfg.CacheVerification {
		return nil, 0, false
	}
	if job == nil || job.JobDef == nil || job.Extension == nil ||
		job.Project == nil || job.JobDef.Batchable == nil ||
		strings.TrimSpace(job.JobDef.Batchable.Tool) == "" {
		return nil, 0, false
	}
	// A member of a plan-level shared node never batches. A batch opens
	// every member's task BEFORE running any of them, so a
	// follower and its leader landing in one dispatch group would park the
	// follower on a leader that cannot start until the follower's own open
	// returns. Two members of one shared node share a project and would already
	// be rejected by batchProjectOverlaps; this states the rule where the
	// grouping decision is made instead of relying on that coincidence.
	if job.SharedExecutionID != "" {
		return nil, 0, false
	}
	// A job whose key embeds a version never batches: a batch is one job
	// context, which carries the leader's version only, so a member would
	// stamp the leader's version into its own output
	// (doc/adr/a-batched-artifact-task-keys-each-project-alone.md).
	if cachekey.KeyEmbedsVersion(job, cachekey.ParamHasVersionVar(
		cachekey.TaskCacheParamsWith(s.ws, job, s.commandParams, false))) {
		return nil, 0, false
	}
	if maxWorkers := job.JobDef.Batchable.MaxWorkers; maxWorkers > 0 &&
		s.workerCount > maxWorkers {
		return nil, 0, false
	}

	// The parameter bag the job context delivers (BuildJobContext assigns the
	// same cachekey.DeliveredJobParams to its Params), without building the
	// rest of the context.
	//
	// A delegated task (its cache off) leaves out the project's own layers of
	// its extension: the stack reads each member's from its project file,
	// and a sync writes them per project, such
	// as the file patterns of the project's depth. Folding them would split
	// one verb into one command per project.
	paramsJob := job
	if cfg := job.Project.Config; !job.JobDef.Cache && cfg != nil && cfg.Options != nil {
		own := *cfg
		own.Options = maps.Clone(cfg.Options)
		delete(own.Options, job.Extension.Name)
		delete(own.Options, job.Extension.Name+":"+jobmodel.JobCommandName(job))
		project := *job.Project
		project.Config = &own
		copied := *job
		copied.Project = &project
		paramsJob = &copied
	}
	delivered := cachekey.DeliveredJobParams(paramsJob, s.taskParams, cachekey.JobConfigDefaults(s.ws, job))
	params, err := json.Marshal(delivered)
	if err != nil {
		return nil, 0, false
	}
	// A workspace may replace the manifest's static cap through the parameter
	// the policy names. The key folds the resolved cap in the static cap's
	// place, so an unset option keeps today's key byte for byte and two caps
	// never share a batch. A cap of 1, or a value the plan refuses, keeps
	// singleton dispatch. planner.ValidateBatchProjectLimits reads the same bag.
	maxProjects, batches, err := cachekey.BatchProjectLimit(job.JobDef.Batchable, delivered)
	if err != nil || !batches {
		return nil, 0, false
	}

	return []string{
		job.Extension.Name,
		job.Extension.Version,
		cachekey.CacheTaskName(job),
		job.JobDef.Traits.SideEffects,
		job.JobDef.Batchable.Tool,
		strconv.Itoa(maxProjects),
		strconv.Itoa(job.JobDef.Batchable.MaxWorkers),
		job.JobDef.Command,
		stringSliceKey(job.JobDef.Args),
		job.JobDef.Cwd,
		stringMapKey(job.JobDef.Env),
		invocationBatchKey(job),
		toolchain.CacheToolchainVersion(job),
		string(params),
	}, maxProjects, true
}

// readyBatchResult is a pending job's batch key and the project cap it folds.
type readyBatchResult struct {
	key         string
	maxProjects int
}

// pendingBatch returns a pending job's batch key and cap, computed once.
//
// The key is computed once, when queueReady admits the job; a dispatch scan
// only reads it. It captures the tree at that moment: a file written afterwards
// does not regroup a pending job. Grouping only decides which ready jobs share
// a subprocess: each member's cache key is computed on its own.
func (s *Scheduler) pendingBatch(job *jobmodel.ScheduledJob) (string, int) {
	s.pendingBatchMu.Lock()
	defer s.pendingBatchMu.Unlock()
	if result, ok := s.pendingBatches[job]; ok {
		return result.key, result.maxProjects
	}
	key, maxProjects := s.readyBatch(job)
	if s.pendingBatches == nil {
		s.pendingBatches = make(map[*jobmodel.ScheduledJob]readyBatchResult)
	}
	s.pendingBatches[job] = readyBatchResult{key: key, maxProjects: maxProjects}
	return key, maxProjects
}

func (s *Scheduler) batchConfigDigest(job *jobmodel.ScheduledJob) (string, bool) {
	policy := job.JobDef.Batchable
	if policy == nil {
		return "", false
	}

	projRoot := filepath.Join(s.ws.Root, job.Project.Path)
	vars := extensionmodel.BuildTemplateVars(
		s.ws.Root,
		projRoot,
		cachekey.JobExtensionRoot(s.ws, job),
		cachekey.CommandOutputDir(s.ws.Root, job.Project.Path, jobmodel.JobCommandName(job)),
	)
	for _, candidate := range policy.ConfigFiles {
		path := extensionmodel.ExpandTemplateVars(candidate, vars)
		if !filepath.IsAbs(path) {
			path = filepath.Join(projRoot, path)
		}
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return "", false
		}
		if !info.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return "", false
		}
		// Qualify identical bytes by their resolved source. Relative imports and
		// other config-local paths can make two copied files behave differently;
		// the common optimization target is projects sharing this exact root
		// config file.
		h := sha256.New()
		_, _ = h.Write([]byte(filepath.Clean(path)))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(data)
		return hex.EncodeToString(h.Sum(nil)), true
	}

	// A task may intentionally have no config candidates. Keep that a stable
	// identity rather than disabling batching.
	return "none", true
}

func stringSliceKey(values []string) string {
	data, _ := json.Marshal(values)
	return string(data)
}

func stringMapKey(values map[string]string) string {
	data, _ := json.Marshal(values)
	return string(data)
}

// takePendingGroup preserves the pending queue's longest-first order before
// considering complete batches. If its first job has compatible peers that are
// already ready, they may share one invocation. A lone batch candidate can
// still yield to ordinary work that may unblock a peer, but a later batch must
// never jump ahead of an earlier long pole or dependency-unblocking job.
func (s *Scheduler) takePendingGroup(pending []*jobmodel.ScheduledJob) (jobGroup, []*jobmodel.ScheduledJob) {
	if len(pending) == 0 {
		return jobGroup{}, pending
	}

	first := pending[0]
	// Every candidate must share the leader's key, which folds the resolved
	// cap, so the cap returned with that key is the group's cap.
	key, maxProjects := s.pendingBatch(first)
	if key == "" {
		return jobGroup{jobs: []*jobmodel.ScheduledJob{first}}, pending[1:]
	}

	group := jobGroup{jobs: []*jobmodel.ScheduledJob{first}}
	selected := make([]bool, len(pending))
	selected[0] = true
	admitsClaim := s.batchClaimAdmitter(first)
	if maxProjects > 0 {
		// Pending is longest-first. For bounded groups, pair a long pole with
		// the shortest compatible peers so several long tasks do not become
		// one straggling subprocess.
		for j := len(pending) - 1; j > 0 && len(group.jobs) < maxProjects; j-- {
			candidate := pending[j]
			if candidateKey, _ := s.pendingBatch(candidate); candidateKey != key || batchProjectOverlaps(candidate, group.jobs) || !admitsClaim(candidate) {
				continue
			}
			group.jobs = append(group.jobs, candidate)
			selected[j] = true
		}
	} else {
		for j := 1; j < len(pending); j++ {
			candidate := pending[j]
			if candidateKey, _ := s.pendingBatch(candidate); candidateKey != key || batchProjectOverlaps(candidate, group.jobs) || !admitsClaim(candidate) {
				continue
			}
			group.jobs = append(group.jobs, candidate)
			selected[j] = true
		}
	}

	if len(group.jobs) > 1 {
		return group, pendingWithout(pending, selected)
	}

	// Avoid launching a batch candidate alone while useful ordinary work is
	// ready. That work may be the last prerequisite for a compatible peer. This
	// is not a coalescing wait: a worker still receives work immediately.
	//
	// The candidate does NOT yield to work carrying a strictly shorter
	// critical path. Yielding bets that a future batch beats dispatching the
	// candidate alone, and that bet cannot pay off when the candidate's own
	// chain bounds the session: every peer the wait could recruit finishes
	// inside a shorter chain, so the wait only delays the session's long pole.
	// Measured on this repo's l,t,b --all gate, the CLI test suite — ready at
	// t=0, longest chain of the whole plan — sat queued for ~30s while every
	// short-chain micro-job drained ahead of it through this loop. With a cold
	// stats store every CriticalPathMs is zero and the historical yield-to-any
	// behavior is unchanged.
	for i := 1; i < len(pending); i++ {
		if candidateKey, _ := s.pendingBatch(pending[i]); candidateKey != "" {
			continue
		}
		if pending[i].CriticalPathMs < first.CriticalPathMs {
			continue
		}
		return jobGroup{jobs: []*jobmodel.ScheduledJob{pending[i]}}, removePendingAt(pending, i)
	}

	// There is no idle coalescing window when only batch candidates remain.
	return group, pending[1:]
}

func pendingWithout(pending []*jobmodel.ScheduledJob, selected []bool) []*jobmodel.ScheduledJob {
	rest := make([]*jobmodel.ScheduledJob, 0, len(pending))
	for i, job := range pending {
		if i >= len(selected) || !selected[i] {
			rest = append(rest, job)
		}
	}
	return rest
}

func removePendingAt(pending []*jobmodel.ScheduledJob, index int) []*jobmodel.ScheduledJob {
	rest := make([]*jobmodel.ScheduledJob, 0, len(pending)-1)
	rest = append(rest, pending[:index]...)
	return append(rest, pending[index+1:]...)
}

// batchProjectOverlaps keeps parent/child project roots out of the same tool
// invocation. Passing both roots would process child files twice and make
// per-project diagnostic/cache attribution ambiguous.
func batchProjectOverlaps(candidate *jobmodel.ScheduledJob, group []*jobmodel.ScheduledJob) bool {
	if candidate == nil || candidate.Project == nil {
		return true
	}
	candidatePath := filepath.Clean(candidate.Project.Path)
	for _, existing := range group {
		if existing == nil || existing.Project == nil {
			return true
		}
		if projectPathsOverlap(candidatePath, filepath.Clean(existing.Project.Path)) {
			return true
		}
	}
	return false
}

func projectPathsOverlap(a, b string) bool {
	if a == b {
		return true
	}
	for _, pair := range [][2]string{{a, b}, {b, a}} {
		rel, err := filepath.Rel(pair[0], pair[1])
		if err == nil && rel != ".." && !filepath.IsAbs(rel) &&
			!strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// invocationBatchKey isolates a consumer of an invocation-scoped resource from
// every job that is not the SAME relation's consumer.
//
// A batch is one subprocess with one job context, so the whole group receives
// the leader's `invocation` member and, through it, the leader's private
// artifact root. Two jobs may only share that when they would have received it
// identically — which, since a relation belongs to exactly one project's
// pipeline, means never sharing at all. Batching a provisioned consumer with an
// unprovisioned peer would either hand the peer a database it never declared or
// silently run the provisioned project's tests against nothing.
//
// The producer's plan key is the discriminator because it is stamped at PLAN
// time (planner.ResolveInvocationRelations), long before the locator exists: a
// batch key computed at dispatch must not depend on whether the producer has
// already run.
func invocationBatchKey(job *jobmodel.ScheduledJob) string {
	if job == nil || job.InvocationProducer == nil {
		return ""
	}
	return job.InvocationProducer.Key()
}
