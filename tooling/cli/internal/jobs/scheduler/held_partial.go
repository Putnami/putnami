package scheduler

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/store"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// A run on a tree changed since the run a machine worker holds is answered
// from the held record for each task the change does not reach, and computes
// the rest (held_answer.go answers an unchanged tree whole). The worker only
// says which paths of the worktree changed since the held run
// (internal/machineproc); this file decides, from the plan the run computed on
// the tree as it stands, which tasks those paths reach.
//
// A task is answered from its held result only when every one of these
// holds, and computed as any run computes it otherwise:
//
//   - the plan is the held one: the same jobs, in the same order, with the
//     same dependencies, in a workspace of the same identity and membership,
//     and no remote cache negotiates it, which keys every task;
//   - every changed path is one a planned key reads (KeyInputs.ReadsAny), and
//     none is a Putnami configuration file or a Git ignore or attributes
//     file: a path no key reads may still move what the run loaded and
//     planned, so the run then answers nothing from the record;
//   - the task was served from the local cache, its entry is still the one it
//     was served from (store.EntryWitness), and its toolchain field, its
//     project's metadata digest, the version its key embeds and its
//     extension's identity and implementation digest are the held ones;
//   - no changed path or build stamp the run rewrote can change a file its
//     key reads or which files it reads, no changed path a durable output it
//     declares, no directory the watcher does not enter holds a file its key
//     may read, and none of them can move a fact of the tree its key folds,
//     such as its candidate files;
//   - it consumes no invocation and runs once per project; no dependency its
//     key folds is computed, no computed task may write a file its key reads
//     (ChangeReach.WrittenBy), and, when it is source-bound, no computed task
//     may write in its project before its lookup.
//
// The answer is the one an unchanged run gives: the task's held result,
// replayed as a local hit, and its held key published for its dependents.

// ChangedTree is the optional half of HeldRuns a worker that answers a changed
// tree implements.
type ChangedTree interface {
	// TakeChanged returns, for the plan Take was last called for, the record
	// the held run's plan at the same position left, the paths of the
	// worktree that changed since that run and the directories of the
	// worktree its watcher does not enter, absolute; nil when the worker
	// offers none.
	TakeChanged(root string) (record any, changed, skipped []string)
	// Partial tells the worker how many tasks of the plan in root were
	// answered from the held record and how many were keyed, or why the
	// record answered none (reason is then not empty).
	Partial(root string, answered, keyed int, reason string)
}

// changedTreeOffer is what a worker offers a run on a changed tree.
type changedTreeOffer struct {
	held             *heldPlan
	changed, skipped []string
	memory           ChangedTree
}

// partialAnswer is the held result of a task the change does not reach, with
// the witness of the entry it was served from.
type partialAnswer struct {
	result    JobResult
	witness   store.EntryWitness
	artifacts map[string]string
}

// takeChangedTree is what memory offers the plan of root on a changed tree,
// or nil.
func takeChangedTree(memory HeldRuns, root string) *changedTreeOffer {
	c, ok := memory.(ChangedTree)
	if !ok {
		return nil
	}
	record, changed, skipped := c.TakeChanged(root)
	held, ok := record.(*heldPlan)
	if !ok || held == nil || len(changed) == 0 {
		return nil
	}
	return &changedTreeOffer{held: held, changed: changed, skipped: skipped, memory: c}
}

// maxChangedPaths bounds the changed paths a run weighs against its plan: a
// change wider than this is computed whole.
const maxChangedPaths = 256

// answerUnreached decides, once prepareRun wrote the build stamps and before
// any task starts, which tasks of the run the change does not reach, and
// serves their entries again as a hit's lookup does. It tells the worker how
// many tasks it answered and how many the run keys.
func (s *Scheduler) answerUnreached() {
	offer := s.changedTree
	if offer == nil || s.ws == nil {
		return
	}
	answers, reason := s.unreached(offer)
	if len(answers) > 0 {
		witnesses := make([]store.EntryWitness, 0, len(answers))
		keys := slices.Sorted(maps.Keys(answers))
		for _, key := range keys {
			witnesses = append(witnesses, answers[key].witness)
		}
		moved, stamp := s.cache.ServeWitnessed(witnesses)
		if moved >= 0 {
			answers, reason = nil, "a served task's cache entry moved: "+keys[moved]
		} else {
			stampLastUse(stamp)
		}
	}
	s.partial = answers
	offer.memory.Partial(s.ws.Root, len(answers), len(s.planned)-len(answers), reason)
}

// unreached returns the held answer of each task offer's change does not
// reach, or nil and why the record answers none.
func (s *Scheduler) unreached(offer *changedTreeOffer) (map[string]partialAnswer, string) {
	held := offer.held
	switch {
	case s.cache == nil || !s.holdable():
		return nil, "the run may not be answered"
	case s.remote != nil:
		// The remote negotiation keys every task of the plan before any runs.
		return nil, "a remote cache keys the whole plan"
	case len(offer.changed) > maxChangedPaths:
		return nil, "the change is wider than the run weighs"
	case !held.matches(s.planned):
		return nil, "the plan differs from the held one"
	}
	identity, membership, ok := workspaceIdentity(s.ws, s.planned)
	if !ok || identity != held.identity || membership != held.membership {
		return nil, "the workspace's identity or membership moved"
	}
	for _, path := range offer.changed {
		if planningFile(path) {
			return nil, "a configuration file changed: " + path
		}
	}
	reached, reach, reason := s.reachedBy(offer)
	if reason != "" {
		return nil, reason
	}

	witnesses := make(map[string]store.EntryWitness, len(held.served))
	for i, key := range held.served {
		witnesses[key] = held.entries[i]
	}
	answers := make(map[string]partialAnswer, len(s.planned))
	// A source-bound task's binding covers its project's tracked files and
	// the untracked ones Git does not ignore, those under a directory the
	// watcher does not enter included.
	touched := append(slices.Clone(offer.changed), s.unignored(offer.skipped, held)...)
	// The plan matches the record, so job i is the job the record holds at i.
	for i, job := range s.planned {
		key := job.Key()
		heldResult, witness := held.result.Results[key], witnesses[key]
		if reached[key] || heldResult == nil || heldResult.Reuse != ReuseLocalCache || !witness.Sound() ||
			!s.answerable(job, touched) || toolchain.CacheToolchainVersion(job) != held.toolchains[i] {
			continue
		}
		if identity, ok := jobIdentity(s.ws, job, s.commandParams, s.cfg.VersionInfo, s.cache); !ok || identity != held.meta[i] {
			continue
		}
		answers[key] = partialAnswer{result: *heldResult, witness: witness, artifacts: held.artifacts[key]}
	}
	s.computeDependents(answers, reach)
	if len(answers) == 0 {
		return nil, "the change reaches every task"
	}
	return answers, ""
}

// reachedBy returns, by job key, the tasks offer's change reaches: those whose
// key a changed path, a build stamp the run rewrote or a directory the
// watcher does not enter can move, or whose declared outputs a changed path
// can touch. It returns why the run answers nothing when a changed path is
// one no key reads, which may move what the run loaded and planned instead.
func (s *Scheduler) reachedBy(offer *changedTreeOffer) (map[string]bool, *cachekey.ChangeReach, string) {
	reached, reach, claimed := s.reachedByPaths(offer.changed, nil, offer.skipped)
	for i, path := range offer.changed {
		if !claimed[i] {
			return nil, nil, "a changed path no key reads: " + path
		}
	}
	return reached, reach, ""
}

// reachedByPaths returns, by job key, the tasks a change of changed, absolute
// paths, or of links, symbolic links that may have changed with everything
// they lead to and are weighed as trees whatever stands at their path now,
// paths, reaches, with skipped the directories no journal or snapshot saw
// below; and, for each changed path, whether a key reads it.
func (s *Scheduler) reachedByPaths(changed, links, skipped []string) (map[string]bool, *cachekey.ChangeReach, []bool) {
	inputs := cachekey.KeyInputs{Workspace: s.ws, CommandParams: s.commandParams, Resolver: s.cache.InputResolver()}
	// Every path the run weighs: the changed ones, each a tree when it is a
	// directory or no longer exists, and the build stamps whose tree fields
	// the run rewrote before it keys anything; and, apart, every directory
	// the watcher does not enter, which no journal names a write below and a
	// key reads only through a pattern that enters it. A generate asset reads
	// more of a stamp, so it weighs writtenStamps.
	weighed := slices.Concat(changed, links, s.movedStamps)
	trees := make([]bool, len(weighed))
	for i, path := range weighed {
		if i >= len(changed) && i < len(changed)+len(links) {
			trees[i] = true
			continue
		}
		info, err := os.Lstat(path)
		trees[i] = err != nil || info.IsDir() || info.Mode()&os.ModeSymlink != 0
	}
	reach := cachekey.NewChangeReach(inputs, weighed, trees, skipped)
	roots := s.outputRoots()
	claimed := make([]bool, len(changed))
	reached := make(map[string]bool, len(s.planned))
	for _, job := range s.planned {
		if job == nil || job.JobDef == nil || job.Project == nil {
			continue
		}
		indexes := reach.Reached(job)
		for _, i := range indexes {
			if i < len(claimed) {
				claimed[i] = true
			}
		}
		if len(indexes) > 0 || cachekey.OutputsReachedBy(roots, job, changed) || s.assetsRead(job, s.writtenStamps) ||
			s.treeFactReached(job, append(slices.Clone(weighed), skipped...)) {
			reached[job.Key()] = true
		}
	}
	return reached, reach, claimed
}

// computeDependents removes from answers, until none is left to remove, each
// task whose key folds the key of a task the run computes; each task a
// computed task ordered before it, through its dependencies or its
// serialization edges, may write a file of (ChangeReach.WrittenBy), since
// every run keys that task after the write; and each source-bound task of a
// project a computed task may write in, whose binding that write moves
// (projectWriters). A
// computed task not ordered before a reader may run after the reader keys,
// in any run.
func (s *Scheduler) computeDependents(answers map[string]partialAnswer, reach *cachekey.ChangeReach) {
	if len(answers) == 0 {
		return
	}
	jobs := cachekey.JobsByKey(s.planned)
	ancestors := orderedAncestors(s.planned)
	projectWriters := s.projectWriters(ancestors)
	computed := func(key string) bool {
		_, answered := answers[key]
		return !answered
	}
	// Whether a computed writer may write a file a reader's key reads is
	// asked once per pair.
	writes := map[[2]string]bool{}
	written := func(writer, reader string) bool {
		pair := [2]string{writer, reader}
		if known, ok := writes[pair]; ok {
			return known
		}
		writes[pair] = reach.WrittenBy(jobs[writer], jobs[reader])
		return writes[pair]
	}
	for changed := true; changed; {
		changed = false
		for _, job := range s.planned {
			key := job.Key()
			if computed(key) {
				continue
			}
			before := func(writer string) bool { return computed(writer) && written(writer, key) }
			if slices.ContainsFunc(cachekey.CacheKeyDependencies(job), computed) || slices.ContainsFunc(ancestors(key), before) ||
				(cachekey.TaskIsSourceBound(job) && slices.ContainsFunc(projectWriters(job), computed)) {
				delete(answers, key)
				changed = true
			}
		}
	}
}

// projectWriters returns, for a source-bound job of the plan, the planned
// jobs that may write in its project before its lookup, as the dry run
// counts them: one that declares a durable output at or above the project's
// directory, and one that may write anywhere it reads (a source rewriter, or
// a job that declares no output) when it is ordered before the job. The
// binding moves only with a write in the project.
func (s *Scheduler) projectWriters(ancestors func(string) []string) func(bound *ScheduledJob) []string {
	roots := s.outputRoots()
	type writes struct {
		key      string
		anywhere bool
		paths    []string
	}
	all := make([]writes, 0, len(s.planned))
	for _, writer := range s.planned {
		if writer == nil || writer.Project == nil {
			continue
		}
		all = append(all, writes{
			key:      writer.Key(),
			anywhere: !usesDeclaredCapture(writer) || cachekey.RewritesSourcesAnywhere(writer),
			paths: append(cachekey.DeclaredOutputPaths(roots, writer, &JobResult{}),
				cachekey.RewrittenFilePaths(s.ws.Root, writer)...),
		})
	}
	byProject := map[string][]string{}
	return func(bound *ScheduledJob) []string {
		root := filepath.Join(s.ws.Root, bound.Project.Path) + string(filepath.Separator)
		declared, ok := byProject[root]
		if !ok {
			for _, w := range all {
				for _, path := range w.paths {
					if strings.HasPrefix(path+string(filepath.Separator), root) || strings.HasPrefix(root, path+string(filepath.Separator)) {
						declared = append(declared, w.key)
						break
					}
				}
			}
			byProject[root] = declared
		}
		// A writer that runs after the task, one of its dependents, moves
		// nothing it looked up.
		writers := slices.DeleteFunc(slices.Clone(declared), func(key string) bool {
			return key == bound.Key() || slices.Contains(ancestors(key), bound.Key())
		})
		before := ancestors(bound.Key())
		for _, w := range all {
			if w.anywhere && slices.Contains(before, w.key) && !slices.Contains(writers, w.key) {
				writers = append(writers, w.key)
			}
		}
		return writers
	}
}

// orderedAncestors returns, for a job of planned, the jobs that end before it
// starts in every run: those that precede it through dependencies and
// serialization edges, sorted.
func orderedAncestors(planned []*ScheduledJob) func(key string) []string {
	edges := make(map[string][]string, len(planned))
	for _, job := range planned {
		if job != nil {
			edges[job.Key()] = append(slices.Clone(job.DependsOn), job.SerializeAfter...)
		}
	}
	ancestors := map[string][]string{}
	var of func(key string, visiting map[string]bool) []string
	of = func(key string, visiting map[string]bool) []string {
		if list, ok := ancestors[key]; ok {
			return list
		}
		if visiting[key] {
			return nil
		}
		visiting[key] = true
		set := map[string]bool{}
		for _, predecessor := range edges[key] {
			set[predecessor] = true
			for _, ancestor := range of(predecessor, visiting) {
				set[ancestor] = true
			}
		}
		ancestors[key] = slices.Sorted(maps.Keys(set))
		return ancestors[key]
	}
	return func(key string) []string { return of(key, map[string]bool{}) }
}

// treeFactReached says whether a change of any of paths, absolute, may move a
// fact of the tree job's key folds: the workspace's candidate files on any
// change, its candidate files on one under the
// directories they cover, its tracked files or ignored directories on one
// under its own directory.
func (s *Scheduler) treeFactReached(job *ScheduledJob, paths []string) bool {
	under := func(directories ...string) bool {
		for _, directory := range directories {
			dir := filepath.Join(s.ws.Root, filepath.FromSlash(directory))
			for _, path := range paths {
				if path == dir || strings.HasPrefix(path, dir+string(filepath.Separator)) {
					return true
				}
			}
		}
		return false
	}
	for _, name := range cachekey.TreeFactInputs {
		if !cachekey.DeclaresRuntimeInput(job, name) {
			continue
		}
		switch name {
		case extensionproto.RuntimeInputCandidateFiles:
			if under(cachekey.CandidateDirectories(s.ws, job)...) {
				return true
			}
		case extensionproto.RuntimeInputIgnoredDirectories, extensionproto.RuntimeInputTrackedFiles:
			if under(cachekey.TreeDirectory(job)) {
				return true
			}
		case extensionproto.RuntimeInputRepository:
			// Whether the workspace is a work tree, has a commit or is
			// shallow: Git's state, which the worker witnesses outside the
			// worktree and a change of it computes the whole tree.
		default:
			return true
		}
	}
	return false
}

// assetsRead reports whether a generate asset job's key reads, or the key of
// a producer of an invocation it consumes, is one of paths or holds one.
func (s *Scheduler) assetsRead(job *ScheduledJob, paths []string) bool {
	for owner := job; owner != nil; owner = owner.InvocationProducer {
		for _, asset := range cachekey.GenerateAssetFiles(s.ws, owner) {
			for _, path := range paths {
				if path == asset || strings.HasPrefix(path, asset+string(filepath.Separator)) {
					return true
				}
			}
		}
	}
	return false
}

// unignored are the directories of dirs that Git did not ignore whole both
// when held ran and now: a source binding lists no file below one it ignores
// (putnamigit.SourceBinding), and one ignored at both reads held no file
// either binding lists. Git also lists a directory whose every file is
// ignored, a state of its content the watcher does not see change, hence
// both reads. A run that cannot read what Git ignores keeps them all.
func (s *Scheduler) unignored(dirs []string, held *heldPlan) []string {
	if len(dirs) == 0 || !slices.ContainsFunc(s.planned, cachekey.TaskIsSourceBound) {
		return nil
	}
	ignored, err := s.tree.Ignored()
	if err != nil || !held.ignoredRead {
		return dirs
	}
	ignoredIn := func(list []string, rel string) bool {
		return slices.ContainsFunc(list, func(ignored string) bool {
			ignored = strings.TrimSuffix(ignored, "/")
			return rel == ignored || strings.HasPrefix(rel, ignored+"/")
		})
	}
	var kept []string
	for _, dir := range dirs {
		rel, err := filepath.Rel(s.ws.Root, dir)
		if err != nil || !ignoredIn(ignored, filepath.ToSlash(rel)) || !ignoredIn(held.ignored, filepath.ToSlash(rel)) {
			kept = append(kept, dir)
		}
	}
	return kept
}

// heldIgnored are the directories Git ignores whole, read for the record a
// machine worker holds of a plan with a source-bound task, and whether they
// were read: outside a worker, and for a plan without one, nothing is read.
func (s *Scheduler) heldIgnored() ([]string, bool) {
	if s.servedEntries == nil || s.tree == nil || !slices.ContainsFunc(s.planned, cachekey.TaskIsSourceBound) {
		return nil, false
	}
	ignored, err := s.tree.Ignored()
	return ignored, err == nil
}

// answerable says whether job's shape lets the run answer it from its held
// result: a cacheable task of one project that consumes no invocation, and is
// not source-bound in a project changed touches. A consumer of an artifact
// folds its producer's digest: it is answered only with its producer, which
// publishes the held digest again (computeDependents).
func (s *Scheduler) answerable(job *ScheduledJob, changed []string) bool {
	if job == nil || job.JobDef == nil || job.Project == nil || !cachekey.IsCacheEnabled(job, s.bypass) ||
		job.InvocationProducer != nil || len(job.SelectedProjects) > 0 {
		return false
	}
	if cachekey.TaskIsSourceBound(job) {
		project := filepath.Join(s.ws.Root, job.Project.Path)
		for _, path := range changed {
			if path == project || strings.HasPrefix(path, project+string(filepath.Separator)) {
				return false
			}
		}
	}
	return true
}

// holdable is holdable for the scheduler's own request.
func (s *Scheduler) holdable() bool {
	return s.ws != nil && s.cache != nil && !s.cfg.NoCache && !s.cfg.CacheVerification &&
		len(s.cfg.ServeSteps) == 0 && len(s.internalJobs) == 0
}

// planningFile says whether a change of path may move what a run loads and
// plans rather than what a task reads: a Putnami configuration file, or a
// file that changes which files Git lists.
func planningFile(path string) bool {
	name := filepath.Base(path)
	return strings.HasPrefix(name, "putnami.") || name == ".gitignore" || name == ".gitattributes"
}

// workspaceIdentity is the workspace's identity digest and, when a job of
// planned keys on the Git candidate cut, the digest of its membership; ok is
// false when that digest cannot be computed.
func workspaceIdentity(ws *workspace.Workspace, planned []*ScheduledJob) (identity, membership string, ok bool) {
	if ws == nil {
		return "", "", false
	}
	if slices.ContainsFunc(planned, cachekey.KeysOnCandidateCut) {
		digest, err := cachekey.WorkspaceMembershipDigest(ws)
		if err != nil {
			return "", "", false
		}
		membership = digest
	}
	return ws.IdentityDigest(), membership, true
}

// jobIdentity is what job's key folds of the run that the changed paths do
// not witness: its project's metadata digest, the version its key embeds and
// its extension's identity and implementation digest, which reads the
// extension's sources wherever they lie. ok is false when the digest cannot
// be read.
func jobIdentity(ws *workspace.Workspace, job *ScheduledJob, commandParams extension.ParamMap, versions cachekey.RunVersions, cache *store.CacheManager) (string, bool) {
	if ws == nil || job == nil || job.Project == nil || job.Extension == nil {
		return "", false
	}
	implementation, err := cachekey.ExtensionImplementationDigest(ws, job, cache)
	if err != nil {
		return "", false
	}
	return strings.Join([]string{
		ws.MetadataDigestFor(job.Project), cachekey.EmbeddedVersion(ws, job, commandParams, versions),
		job.Extension.Name, job.Extension.Version, implementation,
	}, "\x00"), true
}

// splitAnswered moves from pending to released each job the run answers from
// its held result, which queueReady then completes in line.
func (s *Scheduler) splitAnswered(pending, released []*ScheduledJob) ([]*ScheduledJob, []*ScheduledJob) {
	if len(s.partial) == 0 {
		return pending, released
	}
	kept := pending[:0]
	for _, job := range pending {
		if _, answered := s.partial[job.Key()]; answered {
			released = append(released, job)
		} else {
			kept = append(kept, job)
		}
	}
	return kept, released
}

// completeAnswered completes job in line when the run answers it from its
// held result, as a hit completes once a worker returned it: its row, its
// result and its job end. Every dependency its key folds was answered before
// it, so none failed.
func (s *Scheduler) completeAnswered(job *ScheduledJob, results map[string]*JobResult, mu *sync.Mutex, totalCompleted *int) bool {
	result := s.answerPartial(job, time.Now(), mu, s.partialHashes)
	if result == nil {
		return false
	}
	*totalCompleted++
	mu.Lock()
	results[job.Key()] = result
	mu.Unlock()
	s.renderer.JobComplete(job, result)
	s.emitSessionJobEnd(job, result)
	return true
}

// answerPartial answers job from its held result when the change does not
// reach it: it publishes the held key for its dependents and replays the
// result as a local hit does. It returns nil for any other job.
func (s *Scheduler) answerPartial(job *ScheduledJob, started time.Time, mu *sync.Mutex, hashes map[string]string) *JobResult {
	answer, ok := s.partial[job.Key()]
	if !ok {
		return nil
	}
	result := answer.result
	mu.Lock()
	for port, digest := range answer.artifacts {
		hashes[cachekey.ArtifactDigestKey(job.Key(), port)] = digest
	}
	hashes[job.Key()] = result.CacheKey
	mu.Unlock()
	for port, digest := range answer.artifacts {
		s.witnessArtifact(job, port, digest)
	}
	s.witnessServed(job, answer.witness)
	s.replayCacheEvents(job, &result)
	s.cacheStats.RecordLocalHit()
	result.TaskWall = time.Since(started)
	return &result
}
