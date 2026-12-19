package scheduler

import (
	"strings"
	"sync"

	jobmodel "go.putnami.dev/cli/model/jobs"
)

// A batch verb runs as one tool command.
//
// A batchable task's tasks do not become ready together: each waits for its
// own project's prerequisites, and those end at different times. Grouping
// only the peers that are ready at one moment starts one tool command per
// wave of prerequisites. Two tasks wait for their peers:
//
//   - A delegated tool's task, whose cache is off: one call over every
//     project of the verb is what makes a warm run as fast as the tool alone.
//   - A task whose policy declares waitsForPeers: its tool repeats work that
//     a concurrent call of it does at the same time. Two concurrent `go test`
//     processes on an empty build cache compile the same standard packages.
//
// A peer is a task of the same verb: the same batch family, the part of the
// batch key that the plan fixes (batchFamilyKey). A task never waits for a
// task it can never share a command with. A task is of the verb's FIRST WAVE
// when no task of its verb is among its transitive prerequisites; the first
// wave is what one command can run, since a later task waits for an earlier
// one's result. A ready first-wave task waits while a first-wave peer is not
// ready yet, and the coordinator dispatches other work meanwhile. It never
// waits when nothing else that ends is in flight: then no completion could
// make a peer ready (takeAdmissiblePendingGroup). A serve runs until
// interrupted, so it does not count.
//
// A cache hit waits for its peers like any member, but once its group is
// dispatched it ends when the worker has opened every member, before the
// subprocess of the members that miss (executeJobGroup): a hit never waits
// for its group's run. Its named resource claims stay with the group until
// the group ends.
//
// No deadlock follows from the wait. A first-wave peer depends on no task of
// its verb, so its readiness never needs the waiting task to run; and a wait
// never outlives the work in flight that ends, so two verbs waiting on each
// other's tasks run once that work is done.

// waitsForPeers reports whether a job's batch waits for its first-wave peers:
// a batchable job whose cache is off, or whose policy declares waitsForPeers.
func waitsForPeers(job *jobmodel.ScheduledJob) bool {
	if job == nil || job.JobDef == nil || job.Extension == nil || job.JobDef.Batchable == nil ||
		strings.TrimSpace(job.JobDef.Batchable.Tool) == "" {
		return false
	}
	return !job.JobDef.Cache || job.JobDef.Batchable.WaitsForPeers
}

// verbWaves tracks, for each batch verb, the first-wave tasks that are not
// ready yet. Only the coordinator mutates it; the lock keeps a test or a
// future reader safe.
type verbWaves struct {
	mu sync.Mutex
	// verbs maps a first-wave job's key to its verb.
	verbs map[string]string
	// unready maps a verb to the keys of its first-wave jobs not ready yet.
	unready map[string]map[string]bool
	// serving counts the dispatched jobs that serve a workload until
	// interrupted: their completion never comes, so a wait must not count on
	// it.
	serving int
	// serveSteps names, by job key, the plan's long-running serve steps
	// (SchedulerConfig.ServeSteps), never the finite steps of a serve
	// pipeline.
	serveSteps map[string]bool
}

// track records jobs dispatched (delta 1) or completed (delta -1), counting
// those that serve a workload.
func (w *verbWaves) track(jobs []*jobmodel.ScheduledJob, delta int) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, job := range jobs {
		if job != nil && w.serveSteps[job.Key()] {
			w.serving += delta
		}
	}
}

// serves is the number of dispatched jobs that serve a workload.
func (w *verbWaves) serves() int {
	if w == nil {
		return 0
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.serving
}

// newVerbWaves derives the first wave of each batch verb of the plan; family
// answers a job's batch family, empty when it never batches. A plan with no
// job that waits for its peers answers nil, and costs one pass.
func newVerbWaves(jobs []*jobmodel.ScheduledJob, serveSteps map[string]bool, family func(*jobmodel.ScheduledJob) string) *verbWaves {
	byKey := make(map[string]*jobmodel.ScheduledJob, len(jobs))
	// verbs holds the verb of each job that waits for its peers.
	verbs := map[string]string{}
	for _, job := range jobs {
		byKey[job.Key()] = job
		if !waitsForPeers(job) {
			continue
		}
		if key := family(job); key != "" {
			verbs[job.Key()] = key
		}
	}
	if len(verbs) == 0 {
		return nil
	}
	batchVerb := func(job *jobmodel.ScheduledJob) (string, bool) {
		if job == nil {
			return "", false
		}
		verb, ok := verbs[job.Key()]
		return verb, ok
	}
	// ancestors memoizes, per job key, the batch verbs among the job's
	// transitive prerequisites.
	ancestors := make(map[string]map[string]bool, len(jobs))
	var verbsAbove func(key string) map[string]bool
	verbsAbove = func(key string) map[string]bool {
		if seen, ok := ancestors[key]; ok {
			return seen
		}
		// A cycle never reaches the scheduler (ValidatePlanDAG refuses it);
		// the placeholder only keeps a corrupt plan from recursing forever.
		ancestors[key] = nil
		var out map[string]bool
		job := byKey[key]
		if job == nil {
			return nil
		}
		for _, pred := range job.SchedulingPredecessors() {
			above := verbsAbove(pred)
			verb, isVerb := batchVerb(byKey[pred])
			if len(above) == 0 && !isVerb {
				continue
			}
			if out == nil {
				out = make(map[string]bool, len(above)+1)
			}
			for v := range above {
				out[v] = true
			}
			if isVerb {
				out[verb] = true
			}
		}
		ancestors[key] = out
		return out
	}
	w := &verbWaves{verbs: map[string]string{}, unready: map[string]map[string]bool{}, serveSteps: serveSteps}
	for _, job := range jobs {
		verb, ok := batchVerb(job)
		if !ok || verbsAbove(job.Key())[verb] {
			continue
		}
		key := job.Key()
		w.verbs[key] = verb
		if w.unready[verb] == nil {
			w.unready[verb] = map[string]bool{}
		}
		w.unready[verb][key] = true
	}
	return w
}

// ready records that a job left the unready state: it was queued, or skipped.
func (w *verbWaves) ready(job *jobmodel.ScheduledJob) {
	if w == nil || job == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	key := job.Key()
	if verb, ok := w.verbs[key]; ok {
		delete(w.unready[verb], key)
	}
}

// waits reports whether a ready job waits for a first-wave peer of its verb
// that is not ready yet.
func (w *verbWaves) waits(job *jobmodel.ScheduledJob) bool {
	if w == nil || job == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	verb, ok := w.verbs[job.Key()]
	if !ok {
		return false
	}
	for key := range w.unready[verb] {
		if key != job.Key() {
			return true
		}
	}
	return false
}

// withoutWaiting answers the pending queue with its first job that does not
// wait for its verb's peers moved to the front, and whether there is one; the
// rest keeps its order. Only a job that batches at all waits: one the batch key
// keeps alone, such as a cache-verification run, runs at once.
func (s *Scheduler) withoutWaiting(pending []*jobmodel.ScheduledJob) ([]*jobmodel.ScheduledJob, bool) {
	for i, job := range pending {
		if s.verbWaves != nil {
			if key, _ := s.pendingBatch(job); key != "" && s.verbWaves.waits(job) {
				continue
			}
		}
		if i == 0 {
			return pending, true
		}
		reordered := make([]*jobmodel.ScheduledJob, 0, len(pending))
		reordered = append(reordered, job)
		reordered = append(reordered, pending[:i]...)
		return append(reordered, pending[i+1:]...), true
	}
	return pending, false
}
