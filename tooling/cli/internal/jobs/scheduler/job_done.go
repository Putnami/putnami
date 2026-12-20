package scheduler

import (
	jobmodel "go.putnami.dev/cli/model/jobs"
)

// jobDone pairs a completed job with its result.
type jobDone struct {
	job    *jobmodel.ScheduledJob
	result *jobmodel.JobResult
	// deferred marks a consumer that missed the cache before its lazy
	// producer finished: it has no result yet, and the coordinator queues it
	// again once the producer did (invocation_lazy.go).
	deferred bool
}

// jobGroup is one scheduler dispatch. A singleton preserves the historical
// execution path; multiple jobs are an opportunistic same-key batch formed
// only from work that was already ready.
type jobGroup struct {
	jobs        []*jobmodel.ScheduledJob
	reservation resourceReservation
}

// jobGroupDone returns every original per-project result from one dispatch.
// The coordinator still completes DAG nodes, renderer rows, and session rows
// individually so batching never changes public job accounting.
type jobGroupDone struct {
	jobs        []jobDone
	reservation resourceReservation
	// partial marks the rows a worker sends before its group ends: the cache
	// hits and other terminal rows of a batch, before the subprocess of the
	// members that miss. The group stays in flight and keeps its reservation
	// until its final message.
	partial bool
}
