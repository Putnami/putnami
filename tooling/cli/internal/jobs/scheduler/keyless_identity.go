package scheduler

import (
	"sync"

	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
)

// dependencyKeys answers the map job's key reads its dependencies' keys from:
// the keys this run published into hashes, read under mu, and for each
// keyless dependency what it stands for (cachekey.KeylessResolver). A keyless
// identity is the one memoized when its job started (memoizeKeylessIdentity),
// else, for a lazy producer that is parked or a job not started yet, computed
// when a dependent first asks, as PrecomputeKeys computes it before anything runs.
// A keyless identity that cannot be computed is the error of job's key.
func (s *Scheduler) dependencyKeys(job *jobmodel.ScheduledJob, mu *sync.Mutex, hashes map[string]string) (map[string]string, error) {
	return s.keylessResolver(mu, hashes).View(job)
}

func (s *Scheduler) keylessResolver(mu *sync.Mutex, hashes map[string]string) cachekey.KeylessResolver {
	return cachekey.KeylessResolver{
		ByKey: s.byKey,
		Published: func(key string) (string, bool) {
			mu.Lock()
			defer mu.Unlock()
			value, ok := hashes[key]
			return value, ok
		},
		WithoutKey: func(key string) bool {
			_, ok := s.withoutKey.Load(key)
			return ok
		},
		Identity: func(key string) (string, bool, error) {
			if !s.keyless[key] {
				return "", false, nil
			}
			return s.keylessIdentity(key, mu, hashes)
		},
	}
}

// memoizeKeylessIdentity computes, as a keyless job a cacheable key reads
// starts, its identity from the bytes it reads before it writes any output,
// the state PrecomputeKeys keyed. An identity that cannot be computed is
// memoized too: the key of each dependent that reads it fails with it, and the
// keyless job itself runs, as it keys nothing.
func (s *Scheduler) memoizeKeylessIdentity(job *jobmodel.ScheduledJob, mu *sync.Mutex, hashes map[string]string) {
	if s.keyless[job.Key()] {
		_, _, _ = s.keylessIdentity(job.Key(), mu, hashes)
	}
}

// keylessIdentity is the identity of the keyless job at key, computed once
// per run, or why it cannot be computed, also once per run.
func (s *Scheduler) keylessIdentity(key string, mu *sync.Mutex, hashes map[string]string) (string, bool, error) {
	s.keylessMu.Lock()
	memo, ok := s.keylessMemo[key]
	s.keylessMu.Unlock()
	if ok {
		return memo.identity, memo.identity != "", memo.err
	}
	job := s.byKey[key]
	if job == nil || s.cache == nil {
		return "", false, nil
	}
	var computed keylessMemo
	view, err := s.dependencyKeys(job, mu, hashes)
	if err == nil {
		computed.identity, err = cachekey.ComputeJobCacheHash(s.ws, job, s.commandParams, s.cfg.VersionInfo, s.cache, view)
	}
	if err != nil {
		computed = keylessMemo{err: err}
	}
	s.keylessMu.Lock()
	if memo, ok := s.keylessMemo[key]; ok {
		computed = memo
	} else {
		s.keylessMemo[key] = computed
	}
	s.keylessMu.Unlock()
	return computed.identity, computed.identity != "", computed.err
}

// keylessMemo is a keyless job's identity, or why it cannot be computed.
type keylessMemo struct {
	identity string
	err      error
}
