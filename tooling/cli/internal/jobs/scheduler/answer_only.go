package scheduler

import (
	"sync"

	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/tooling/cli/internal/store"
)

// A machine worker that could not hold the run it served settles it: once the
// run returned, it runs the same request again in the background so that it
// holds it (internal/machineproc). That run is answer-only. It computes every
// key and looks every task up as any run does, and it serves a task only from
// a local entry whose restore leaves the tree as it stands
// (TreeForecast.RestoreHolds). It executes no task, restores no output that
// differs, rewrites no build stamp and asks no remote cache: a task it cannot
// serve that way ends failed, unexecuted, and the run then holds nothing. So a
// settling run writes nothing in the workspace tree, and what it holds is what
// a run of the same request computes on the same tree.

// Settling is the optional half of HeldRuns a worker that settles implements:
// it says whether the run in root is the worker's own settling run.
type Settling interface {
	Settling(root string) bool
}

// settling says whether memory runs the plan in root as a settling run.
func settling(memory HeldRuns, root string) bool {
	s, ok := memory.(Settling)
	return ok && s.Settling(root)
}

// answerOnly is a settling run's guard: the forecast it asks whether serving a
// task writes the tree, and the reason the run refused everything, if any.
type answerOnly struct {
	mu       sync.Mutex
	forecast *TreeForecast
	refused  string
}

// newAnswerOnly is the guard of a settling run of s.
func newAnswerOnly(s *Scheduler) *answerOnly {
	return &answerOnly{forecast: NewTreeForecast(s.ws, s.cache, s.cfg.VersionInfo)}
}

// refuseAll makes every task of the run refuse: the run would write the tree
// before it computes a key (prepareRun).
func (a *answerOnly) refuseAll(reason string) {
	a.mu.Lock()
	if a.refused == "" {
		a.refused = reason
	}
	a.mu.Unlock()
}

// refusedAll is why every task refuses, or "".
func (a *answerOnly) refusedAll() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.refused
}

// restoreHolds says whether serving job from entry leaves the tree as it
// stands. The forecast is for one goroutine; the guard serializes it.
func (a *answerOnly) restoreHolds(job *jobmodel.ScheduledJob, entry *store.TaskEntry) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.forecast.RestoreHolds(job, entry)
}

// rewrittenStamps names the build stamps the run would rewrite before it
// computes a key.
func (a *answerOnly) rewrittenStamps(planned []*jobmodel.ScheduledJob) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, all := a.forecast.RewrittenStamps(planned)
	return all
}

// notAnswered is the terminal row of a task a settling run does not serve: it
// opens the task's row and ends it failed, unexecuted. Like an input
// selector's failure, it is no executed result: nothing records it in the
// store.
func (s *Scheduler) notAnswered(job *jobmodel.ScheduledJob, why string) *jobmodel.JobResult {
	// The worker records the first task its settling run did not serve, and
	// why: `putnami machine status` shows it.
	if memory := servedHeldRuns(); memory != nil && s.ws != nil {
		memory.Refused(s.ws.Root, "the settling run did not serve "+job.Key()+": "+why)
	}
	s.renderer.JobStart(job)
	return &jobmodel.JobResult{Status: string(jobmodel.TaskStatusFailed), Error: &jobmodel.JobError{Message: "not answered while settling: " + why}}
}

// refusesAll is the reason every task of a settling run refuses, or "" for
// any other run.
func (s *Scheduler) refusesAll() string {
	if s.answerOnly == nil {
		return ""
	}
	return s.answerOnly.refusedAll()
}

// refusedExecution is the result of an execution a settling run refuses: a
// last guard behind its lookups, which leave nothing to execute.
func refusedExecution() *jobmodel.JobResult {
	return &jobmodel.JobResult{Status: string(jobmodel.TaskStatusFailed), Error: &jobmodel.JobError{Message: "not answered while settling: a settling run executes no task"}}
}
