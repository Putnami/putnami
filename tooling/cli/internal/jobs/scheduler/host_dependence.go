package scheduler

import (
	"sync"

	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
)

// hostDependence is the run's record of the tasks whose verdict rests on the
// state of the host that ran them (JobResult.HostDependence), by job key.
//
// Such a task publishes no key (cachekey.IsCacheableResult), so a dependent
// would compute its own key WITHOUT it: the dependent of a test run that
// skipped its database suites would then be served, on a later run against
// changed upstream content, the entry it stored against the earlier content.
// A dependent therefore inherits the dependence instead: it neither reads nor
// writes the cache in this run, and its own result carries the dependence on
// to its dependents, as a --no-cache-projects bypass closes over its
// dependents (cachekey.NewCacheBypass).
type hostDependence struct {
	mu    sync.Mutex
	byKey map[string]string
}

// record notes the dependence result carries, if any.
func (h *hostDependence) record(job *ScheduledJob, result *JobResult) {
	if job == nil || result == nil || result.HostDependence == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.byKey == nil {
		h.byKey = make(map[string]string)
	}
	h.byKey[job.Key()] = result.HostDependence
}

// inherited is the dependence job takes from its cache-key dependencies
// (cachekey.CacheKeyDependencies) that this run recorded one for, naming the
// first such dependency; empty when none did.
func (h *hostDependence) inherited(job *ScheduledJob) string {
	if job == nil {
		return ""
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, dependency := range cachekey.CacheKeyDependencies(job) {
		if _, ok := h.byKey[dependency]; ok {
			return "its dependency " + dependency + " rests on the host's state"
		}
	}
	return ""
}
