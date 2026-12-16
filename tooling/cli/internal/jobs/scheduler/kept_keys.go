package scheduler

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"

	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/store"
)

// A run in its own process, in CI, on a cold machine or with the machine
// process off, keys only the tasks a change reaches. The other tasks are
// looked up at the keys the run before it computed, which it keeps on disk
// (cachekey.KeptRun) with two witnesses:
//
//   - the tree: the stats of the worktree's files, taken when that run
//     started, before it keyed anything. The paths whose stat moved since,
//     appeared or went away are the change, which the run weighs against its
//     plan as a run on a changed tree a machine worker serves weighs the
//     journal's (held_partial.go): a task whose key reads one of them, whose
//     dependency the run keys, or which a task the run executes before it may
//     write a file of, is keyed.
//   - the context: everything else the key folds, derived again with no file
//     read (cachekey.ComputeJobContextKey). A task whose context moved, a
//     dependency's key, a parameter, an environment variable, a version or an
//     extension's implementation, is keyed.
//
// A kept key is then the key the run would compute: the same derivation over
// the same files. The task is looked up at it, and served or executed, as at
// a key it computed.
//
// What the tree witness does not see keys every task it concerns: a stat
// taken less than the file index's margin after the file's times (it could
// hide a rewrite in the same tick), a directory the machine watcher does not
// enter either, a change wider than a run weighs, and a Putnami configuration
// or Git rules file. A task keyed on the Git candidate cut, which Git's
// configuration outside the worktree can move, is always keyed.

// keptState is the scheduler's half of the kept keys: what the run took
// before it keyed anything, the kept keys it may look tasks up at, and what
// it computed for the run after it.
type keptState struct {
	keptRun    *cachekey.KeptRun
	kept       map[string]cachekey.KeptKey
	keptStamps map[string]cachekey.KeptStamp
	keptMu     sync.Mutex
	keptNext   map[string]cachekey.KeptKey
}

// openKept takes, for a run in its own process that may hold, the snapshot
// of the worktree and what the run before kept for its plan.
func (s *Scheduler) openKept(req RunRequest) {
	if !holdable(req) {
		return
	}
	if run := cachekey.OpenKeptRun(req.Workspace.Root, req.Plan); run != nil {
		s.keptRun, s.keptNext = run, map[string]cachekey.KeptKey{}
	}
}

// decideKept decides, once prepareRun wrote the build stamps and before any
// task starts or a remote cache negotiates, which tasks the run may look up
// at their kept key, when their context holds; the negotiation takes the same
// keys. It decides nothing in a run a machine worker serves, which weighs its
// journal instead.
func (s *Scheduler) decideKept() {
	k := s.keptRun
	if k == nil || s.changedTree != nil || s.answerOnly != nil || !s.holdable() {
		return
	}
	// The build stamps every run writes before it keys anything are weighed
	// by what their keys read of them: a stamp whose tree fields or
	// invocation fields moved since the kept run wrote it, whichever run
	// rewrote it since, reaches the keys that read them, as a run on a
	// changed tree weighs what prepareRun rewrote.
	stamps := map[string]bool{}
	s.keptStamps = map[string]cachekey.KeptStamp{}
	for _, job := range s.planned {
		if job == nil || job.Project == nil {
			continue
		}
		path := filepath.Join(s.ws.Root, job.Project.Path, filepath.FromSlash(versionStampRelPath))
		if stamps[path] {
			continue
		}
		stamps[path] = true
		now := cachekey.KeptStamp{
			Tree:  store.VersionStampDigest(path, store.VersionStampNonTreeFields),
			Asset: store.VersionStampDigest(path, store.VersionStampInvocationFields),
		}
		s.keptStamps[path] = now
		held, ok := k.HeldStamps[path]
		if !ok || now.Tree == nil || !bytes.Equal(held.Tree, now.Tree) {
			s.movedStamps = append(s.movedStamps, path)
		}
		if !ok || now.Asset == nil || !bytes.Equal(held.Asset, now.Asset) {
			s.writtenStamps = append(s.writtenStamps, path)
		}
	}
	if k.Held == nil {
		return
	}
	defer func() {
		if s.remote != nil {
			s.remote.SetKeptKeys(s.kept)
		}
	}()
	changed := slices.DeleteFunc(slices.Clone(k.Changed), func(path string) bool { return stamps[path] })
	if len(changed) > maxChangedPaths {
		return
	}
	for _, path := range changed {
		if planningFile(path) {
			return
		}
	}
	// A changed path no key reads may still move what the run loaded, as a
	// run on a changed tree a machine worker serves weighs it: the run keys
	// every task. A symbolic link either snapshot holds is weighed apart, as a
	// tree changed at its own path whatever stands there now, which reaches
	// every key that reads it or below it; a link no key reads moves nothing
	// a run loads, unless it is a Putnami configuration or Git rules file.
	for _, link := range k.Links {
		if planningFile(link) {
			return
		}
	}
	reached, reach, claimed := s.reachedByPaths(changed, k.Links, k.Skipped)
	if slices.Contains(claimed, false) {
		return
	}
	candidates := map[string]partialAnswer{}
	for _, job := range s.planned {
		key := job.Key()
		if _, held := k.Held[key]; !held || reached[key] || !s.keepable(job) || !reach.ReadsWithin(job, s.ws.Root) {
			continue
		}
		candidates[key] = partialAnswer{}
	}
	s.computeDependents(candidates, reach)
	s.kept = make(map[string]cachekey.KeptKey, len(candidates))
	for key := range candidates {
		s.kept[key] = k.Held[key]
	}
}

// keepable says whether job's key may be kept: a cacheable task of one
// project that consumes no invocation and is not keyed on the Git candidate
// cut, whose candidates Git's configuration outside the worktree can move.
func (s *Scheduler) keepable(job *jobmodel.ScheduledJob) bool {
	return job != nil && job.JobDef != nil && job.Project != nil && cachekey.IsCacheEnabled(job, s.bypass) &&
		job.InvocationProducer == nil && len(job.SelectedProjects) == 0 && !cachekey.KeysOnCandidateCut(job)
}

// keyOf returns job's key: its kept key when the run decided it may keep it
// and its context holds, the key it computes otherwise. It records the key's
// context for the run after it.
func (s *Scheduler) keyOf(job *jobmodel.ScheduledJob, hashes map[string]string) (string, error) {
	if s.keptRun == nil {
		return cachekey.ComputeJobCacheHash(s.ws, job, s.commandParams, s.cfg.VersionInfo, s.cache, hashes)
	}
	key, context, err := cachekey.KeyKeptOrComputed(s.kept, s.ws, job, s.commandParams, s.cfg.VersionInfo, s.cache, hashes)
	if err != nil {
		return "", err
	}
	if context != "" && key != "" {
		s.keptMu.Lock()
		s.keptNext[job.Key()] = cachekey.KeptKey{Context: context, Key: key}
		s.keptMu.Unlock()
	}
	return key, nil
}

// keyFailure is the result of job, whose key failed with err: the task
// fails before it runs, with err, or with the input selector error that
// explains it, and is neither executed unkeyed nor served from the cache.
// It is nil for the one failure a key tolerates (cachekey.RunsWithoutKey):
// the task then runs without the cache, and the run says so once. A run that
// only answers from memory serves no task whose key failed, and records why
// (notAnswered).
func (s *Scheduler) keyFailure(job *jobmodel.ScheduledJob, err error) *jobmodel.JobResult {
	if !errors.Is(err, store.ErrInputSelector) {
		if semanticErr := cachekey.ValidateUnkeyedInputSelectors(s.ws, job, s.commandParams, s.cache.InputResolver()); semanticErr != nil {
			err = semanticErr
		} else if cachekey.RunsWithoutKey(err) {
			if s.answerOnly != nil {
				return s.notAnswered(job, "the task has no key: "+err.Error())
			}
			s.withoutKey.Store(job.Key(), true)
			s.uncachedNotice.Do(func() {
				iox.Fprintf(os.Stderr, "putnami: %s runs without the cache, as every task whose key reads Git here and every task whose key reads theirs: %v\n", job.Key(), err)
			})
			return nil
		}
	}
	if s.answerOnly != nil {
		return s.notAnswered(job, "the task's key failed: "+err.Error())
	}
	s.renderer.JobStart(job)
	return &jobmodel.JobResult{Status: string(jobmodel.TaskStatusFailed), Error: &jobmodel.JobError{Message: err.Error()}}
}

// saveKept keeps what a successful run computed for the run after it: the
// snapshot it started from and the key and context of each task it looked
// up.
func (s *Scheduler) saveKept(result *SchedulerResult) {
	if s.keptRun == nil || result == nil || !result.Success || result.Outcome.Aborted {
		return
	}
	s.keptMu.Lock()
	keys := s.keptNext
	s.keptMu.Unlock()
	_ = s.keptRun.Keep(keys, s.keptStamps)
}
