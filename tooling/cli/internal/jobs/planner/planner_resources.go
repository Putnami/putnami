package planner

import (
	"slices"
	"sort"
	"strings"

	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
)

// serializeWriteResources adds write-serialization edges (ScheduledJob.SerializeAfter)
// between jobs whose declared resource accesses conflict, so two jobs never write
// the same resource concurrently and no reader observes a partial or overwritten
// version of what it consumes.
//
// Tasks declare the resources they touch with `writes` / `reads` in the manifest
// (e.g. a shared .gen tree). This replaces the hard-coded heuristic that ordered
// every non-build generate step after the whole build command: serialization now
// follows declared conflicts, so independent and read-only steps (lint checks,
// jobs that touch unrelated outputs) run as early as their functional
// dependencies allow.
//
// For each resource the writers are ordered into blocks. A reader joins the block
// of the writer it functionally derives from (its nearest writer ancestor), so it
// observes that writer's output. Blocks are then serialized end-to-end: a
// writer waits for every earlier writer AND every reader of an earlier block
// before overwriting, through a direct edge to each, so removing any planned
// job later never leaves two of the jobs that remain unordered. Readers in the
// same block share no edges, so they still run in parallel. Functional
// dependencies (DependsOn) are never modified.
//
// The edges of one resource are not all consistent with one topological order:
// a reader joins the block of its writer ancestor, not of its position, so a
// later writer can wait for a reader that comes after it in that order. Each
// resource is ordered on its own, so two resources can order two jobs opposite
// ways and close a cycle. ValidatePlanDAG rejects such a plan.
//
// leaders maps each shared-execution follower to its leader. A follower writes
// nothing to the tree: it captures what its leader wrote. It joins its leader's
// place in the write order, and the readers of that block wait for it.
//
// ordered holds the order-only edges the plan carries before this pass, keyed
// by the waiting job, such as the edges that order a step dependency's
// dependent after the other leaves of the command (resolveCommandDeps). A job
// ordered after a writer observes what it wrote, as a functional dependent
// does, so these edges join the functional graph here: in the topological
// order and in the writer a reader derives from. Without them a later writer
// would wait for a reader already ordered after it, and close a cycle.
func serializeWriteResources(jobs []*jobmodel.ScheduledJob, leaders map[string]string, ordered map[string][]string) {
	pos, ok := functionalTopoOrder(jobs, leaders, ordered)
	if !ok {
		// The functional graph has a cycle; ValidatePlanDAG reports it. Adding
		// edges on an inconsistent order could only make the diagnosis worse.
		return
	}

	inPlan := make(map[string]bool, len(jobs))
	for _, job := range jobs {
		inPlan[job.Key()] = true
	}
	functionalDeps := make(map[string][]string, len(jobs))
	for _, job := range jobs {
		for _, dep := range job.DependsOn {
			if inPlan[dep] {
				functionalDeps[job.Key()] = append(functionalDeps[job.Key()], dep)
			}
		}
		// A follower observes what its leader wrote, so a reader that derives
		// from the follower derives from the leader's write.
		if leader := leaders[job.Key()]; inPlan[leader] {
			functionalDeps[job.Key()] = append(functionalDeps[job.Key()], leader)
		}
		for _, predecessor := range ordered[job.Key()] {
			if inPlan[predecessor] {
				functionalDeps[job.Key()] = append(functionalDeps[job.Key()], predecessor)
			}
		}
	}

	type group struct {
		resource  string
		writers   map[string]bool
		followers map[string][]string
		readers   []string
	}
	groups := make(map[string]*group)
	ensure := func(ck, resource string) *group {
		g := groups[ck]
		if g == nil {
			g = &group{resource: resource, writers: make(map[string]bool), followers: make(map[string][]string)}
			groups[ck] = g
		}
		return g
	}

	// Group every resource access by its conflict key. A job that both reads and
	// writes a resource is treated purely as a writer (writers are exclusive).
	// A follower writes nothing to the tree: it adopts its leader's result, and
	// it takes its leader's place in the write order instead of a place of its
	// own. Its leader is the same task over the same project, so it writes the
	// same resources.
	//
	// A job that runs once for the workspace (it carries the selected projects)
	// reads a project-scoped resource of every project, not of the synthetic
	// workspace project it runs under: its read joins the group of that
	// resource in every project, so it is ordered against each project's
	// writers as that project's own reader would be.
	projectGroups := make(map[string][]string)
	type spanningRead struct{ job, resource string }
	var spanning []spanningRead
	// fixers holds the jobs that fix their project's sources in place: a
	// formatter or a lint fix, which writes the source-fixes resource.
	fixers := make(map[string]bool)
	for _, job := range jobs {
		key := job.Key()
		written := make(map[string]bool)
		// A task that declares it rewrites files of its project in place
		// (declares.rewrites) writes one project-scoped resource per file, so
		// the tasks that rewrite one file run one at a time.
		writes := job.JobDef.Writes
		if rewrites := cachekey.DeclaredRewrites(job); len(rewrites) > 0 {
			writes = append(make([]extension.ResourceRef, 0, len(writes)+len(rewrites)), writes...)
			for _, rel := range rewrites {
				writes = append(writes, extension.ResourceRef{ID: rewrittenFileResource + rel})
			}
		}
		for _, ref := range writes {
			if ref.ID == extension.ResourceIDSourceFixes && ref.EffectiveScope() != extension.ResourceScopeWorkspace {
				fixers[key] = true
			}
			ck := ResourceConflictKey(job.Project.ID, ref)
			if written[ck] {
				continue
			}
			written[ck] = true
			if groups[ck] == nil && ref.EffectiveScope() != extension.ResourceScopeWorkspace {
				projectGroups[ref.ID] = append(projectGroups[ref.ID], ck)
			}
			if leader, ok := leaders[key]; ok {
				ensure(ck, ref.ID).followers[leader] = append(ensure(ck, ref.ID).followers[leader], key)
				continue
			}
			ensure(ck, ref.ID).writers[key] = true
		}
		for _, ref := range job.JobDef.Reads {
			ck := ResourceConflictKey(job.Project.ID, ref)
			if written[ck] {
				continue
			}
			// source-fixes is write-only: a read of it would wait for the fixers
			// that the run's source readers already wait behind, a cycle, and
			// validatePlanContract refuses it naming the task instead.
			if ref.ID == extension.ResourceIDSourceFixes {
				continue
			}
			if ref.EffectiveScope() != extension.ResourceScopeWorkspace && len(job.SelectedProjects) > 0 {
				spanning = append(spanning, spanningRead{job: key, resource: ref.ID})
				continue
			}
			if groups[ck] == nil && ref.EffectiveScope() != extension.ResourceScopeWorkspace {
				projectGroups[ref.ID] = append(projectGroups[ref.ID], ck)
			}
			g := ensure(ck, ref.ID)
			g.readers = append(g.readers, key)
		}
	}
	for _, read := range spanning {
		for _, ck := range projectGroups[read.resource] {
			groups[ck].readers = append(groups[ck].readers, read.job)
		}
	}
	if len(groups) == 0 {
		return
	}

	edges := make(map[string]map[string]bool)
	addEdge := func(pred, succ string) {
		if pred == "" || pred == succ {
			return
		}
		if edges[succ] == nil {
			edges[succ] = make(map[string]bool)
		}
		edges[succ][pred] = true
	}

	groupKeys := make([]string, 0, len(groups))
	for ck := range groups {
		groupKeys = append(groupKeys, ck)
	}
	sort.Strings(groupKeys)

	for _, ck := range groupKeys {
		g := groups[ck]
		if len(g.writers) == 0 {
			// Nobody writes this resource in the plan, so its readers observe a
			// static tree and never conflict — they all run in parallel.
			continue
		}

		writerKeys := make([]string, 0, len(g.writers))
		for w := range g.writers {
			writerKeys = append(writerKeys, w)
		}
		sort.Slice(writerKeys, func(i, j int) bool {
			if pos[writerKeys[i]] != pos[writerKeys[j]] {
				return pos[writerKeys[i]] < pos[writerKeys[j]]
			}
			return writerKeys[i] < writerKeys[j]
		})

		// Assign each reader to the writer block it derives from: the writer with
		// the highest topological position among its functional ancestors. Readers
		// with no writer ancestor read the pre-existing tree (epoch zero), except
		// the readers of the source tree, which read it as its rewriters leave it.
		blockReaders := make(map[string][]string)
		var epochZeroReaders []string
		nearestAncestorWriter := ancestorWriters(g.writers, functionalDeps, pos)
		for _, r := range g.readers {
			if w := nearestAncestorWriter(r); w != "" {
				blockReaders[w] = append(blockReaders[w], r)
			} else {
				epochZeroReaders = append(epochZeroReaders, r)
			}
		}
		// The readers of a project's source tree that derive from no writer run
		// after the writers that fix it in place, a lint fix or a formatter
		// (the writers of source-fixes), so one run checks the tree it leaves:
		// read before a fix, a type check or a test passes on files the run
		// then changes, and the run reports a success the tree it leaves does
		// not hold. Such a reader joins the block of the last writer of the
		// leading run of fixers that do not derive from it. A writer that waits
		// for it, such as a fix that runs after the client generation it
		// depends on, must still find it done, and a writer that does not fix
		// the sources in place, such as a publish that records its config,
		// keeps the reader before it, as do the writers after it. The reader
		// derives from none of those fixers, so a direct edge orders it after
		// each, and a pass that later removes one of them leaves it ordered.
		// Only a project's own sources are ordered so: a workspace-scoped
		// resource of the same id keeps its readers before its writers.
		if g.resource == extension.ResourceIDSources && strings.HasPrefix(ck, "proj::") {
			var before []string
			for _, r := range epochZeroReaders {
				block := -1
				for i, w := range writerKeys {
					if !fixers[w] || functionallyReaches(w, r, functionalDeps) {
						break
					}
					block = i
				}
				if block < 0 {
					before = append(before, r)
					continue
				}
				blockReaders[writerKeys[block]] = append(blockReaders[writerKeys[block]], r)
				for _, w := range writerKeys[:block+1] {
					addEdge(w, r)
				}
			}
			epochZeroReaders = before
		}

		// Serialize the blocks. Each writer waits directly for every access
		// before it: the epoch-zero readers, every earlier writer and the readers
		// of every earlier block. The edges the previous writer already implies
		// are kept on purpose. A pass that removes planned jobs after this one,
		// such as a release-set scope that drops the package steps it does not
		// publish, strips the edges to the jobs it removes, and the writers it
		// keeps must stay ordered without the writer in between. A writer's
		// followers take its place and wait for the same accesses.
		preceding := append([]string(nil), epochZeroReaders...)
		for _, w := range writerKeys {
			unit := append([]string{w}, g.followers[w]...)
			for _, member := range unit {
				for _, p := range preceding {
					addEdge(p, member)
				}
			}
			waitForFollowers(g.followers[w], blockReaders[w], functionalDeps, addEdge)
			preceding = append(preceding, unit...)
			preceding = append(preceding, blockReaders[w]...)
		}
	}

	for _, job := range jobs {
		preds := edges[job.Key()]
		if len(preds) == 0 {
			continue
		}
		// Drop edges already implied by a functional dependency so SerializeAfter
		// only records ordering that DependsOn does not.
		functional := make(map[string]bool, len(job.DependsOn))
		for _, d := range job.DependsOn {
			functional[d] = true
		}
		extra := make([]string, 0, len(preds))
		for p := range preds {
			if functional[p] {
				continue
			}
			extra = append(extra, p)
		}
		if len(extra) == 0 {
			continue
		}
		job.SerializeAfter = jobmodel.DedupeSorted(append(job.SerializeAfter, extra...))
	}

	// A task that may rewrite any source it reads (mutatesSources or the
	// sources resource) may rewrite the files a task of its project names in
	// declares.rewrites, so the two must not run together. Each is a unit with
	// the followers that share its execution. When the plan already orders a
	// member of one unit after a member of the other, and not the other way,
	// or else orders the two leaders, every member of the later unit waits
	// directly for every member of the earlier one, so a pass that removes a
	// job in between keeps them ordered; when it does not, the earlier in
	// topological order, then by key, goes first. An edge is added only where
	// the waiting member does not already depend on the waited-for one and the
	// waited-for member does not already reach the waiting one, so none repeats
	// a dependency or closes a cycle. The pairs are walked in topological
	// order, so the edges do not depend on the order of jobs.
	reach := make(map[string][]string, len(jobs))
	units := make(map[string][]*jobmodel.ScheduledJob, len(jobs))
	for _, job := range jobs {
		reach[job.Key()] = append(slices.Clone(functionalDeps[job.Key()]), job.SerializeAfter...)
	}
	sorted := slices.Clone(jobs)
	slices.SortFunc(sorted, func(a, b *jobmodel.ScheduledJob) int {
		if pos[a.Key()] != pos[b.Key()] {
			return pos[a.Key()] - pos[b.Key()]
		}
		return strings.Compare(a.Key(), b.Key())
	})
	for _, job := range sorted {
		unit := job.Key()
		if leader, follower := leaders[unit]; follower {
			unit = leader
		}
		units[unit] = append(units[unit], job)
	}
	for _, rewriter := range sorted {
		if _, follower := leaders[rewriter.Key()]; follower || len(cachekey.DeclaredRewrites(rewriter)) == 0 {
			continue
		}
		for _, broad := range sorted {
			if _, follower := leaders[broad.Key()]; follower || broad == rewriter || broad.Project.ID != rewriter.Project.ID ||
				!cachekey.RewritesSourcesAnywhere(broad) {
				continue
			}
			// unitReaches reports whether a member of the unit of a already
			// waits for a member of the unit of b.
			unitReaches := func(a, b string) bool {
				for _, x := range units[a] {
					for _, y := range units[b] {
						if functionallyReaches(x.Key(), y.Key(), reach) {
							return true
						}
					}
				}
				return false
			}
			rewriterAfter, broadAfter := unitReaches(rewriter.Key(), broad.Key()), unitReaches(broad.Key(), rewriter.Key())
			first, second := rewriter, broad
			switch {
			case rewriterAfter && !broadAfter:
				first, second = broad, rewriter
			case broadAfter && !rewriterAfter:
			case functionallyReaches(rewriter.Key(), broad.Key(), reach):
				first, second = broad, rewriter
			case functionallyReaches(broad.Key(), rewriter.Key(), reach):
			case pos[broad.Key()] < pos[rewriter.Key()] || (pos[broad.Key()] == pos[rewriter.Key()] && broad.Key() < rewriter.Key()):
				first, second = broad, rewriter
			}
			for _, waiting := range units[second.Key()] {
				for _, waited := range units[first.Key()] {
					if waiting == waited || slices.Contains(waiting.DependsOn, waited.Key()) ||
						functionallyReaches(waited.Key(), waiting.Key(), reach) {
						continue
					}
					waiting.SerializeAfter = jobmodel.DedupeSorted(append(waiting.SerializeAfter, waited.Key()))
					reach[waiting.Key()] = append(reach[waiting.Key()], waited.Key())
				}
			}
		}
	}
}

// ancestorWriters returns, for the readers of one resource group, the writer
// of writers with the highest topological position (pos) among a reader's
// functional ancestors (deps), or "" when none is. pos orders deps, so the
// best writer at or above a job is the best of its own write and of its
// dependencies' answers: each ancestor of the group's readers is weighed once
// per group, not once per reader that reaches it. Positions are distinct, so
// the answer is the one a search of each reader's ancestors gives.
func ancestorWriters(writers map[string]bool, deps map[string][]string, pos map[string]int) func(reader string) string {
	memo := make(map[string]string)
	better := func(best, candidate string) string {
		if candidate != "" && (best == "" || pos[candidate] > pos[best]) {
			return candidate
		}
		return best
	}
	var atOrAbove func(key string) string
	atOrAbove = func(key string) string {
		if best, ok := memo[key]; ok {
			return best
		}
		best := ""
		if writers[key] {
			best = key
		}
		for _, dep := range deps[key] {
			best = better(best, atOrAbove(dep))
		}
		memo[key] = best
		return best
	}
	return func(reader string) string {
		best := ""
		for _, dep := range deps[reader] {
			best = better(best, atOrAbove(dep))
		}
		return best
	}
}

// waitForFollowers orders every reader of a block after the followers of the
// block's writer, so a follower captures the tree as its leader left it, before
// a reader that also writes into it runs. A reader the follower derives from
// keeps no such edge: it would close a cycle.
func waitForFollowers(followers, readers []string, deps map[string][]string, addEdge func(pred, succ string)) {
	for _, follower := range followers {
		for _, r := range readers {
			if !functionallyReaches(follower, r, deps) {
				addEdge(follower, r)
			}
		}
	}
}

// functionallyReaches reports whether target is start or one of its functional
// ancestors.
func functionallyReaches(start, target string, deps map[string][]string) bool {
	seen := make(map[string]bool)
	stack := []string{start}
	for len(stack) > 0 {
		k := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if k == target {
			return true
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		stack = append(stack, deps[k]...)
	}
	return false
}

// ResourceConflictKey maps a resource reference to the key two accesses must
// share to conflict. Project-scoped resources are confined to their project;
// workspace-scoped resources collide across the whole workspace.
func ResourceConflictKey(projectID string, ref extension.ResourceRef) string {
	if ref.EffectiveScope() == extension.ResourceScopeWorkspace {
		return "ws::" + ref.ID
	}
	return "proj::" + projectID + "::" + ref.ID
}

// functionalTopoOrder returns a deterministic topological ordering of the plan
// over functional dependencies, each follower after its leader and each job
// after its ordered predecessors, as a map of job key → position. The ready
// queue is drained in sorted-key order so the result does not depend on slice
// order or map iteration. ok is false when that graph has a cycle.
func functionalTopoOrder(jobs []*jobmodel.ScheduledJob, leaders map[string]string, ordered map[string][]string) (map[string]int, bool) {
	byKey, indegree, dependents := cachekey.FunctionalDegrees(jobs)
	for follower, leader := range leaders {
		if byKey[follower] == nil || byKey[leader] == nil {
			continue
		}
		indegree[follower]++
		dependents[leader] = append(dependents[leader], follower)
	}
	for waiter, predecessors := range ordered {
		for _, predecessor := range predecessors {
			if byKey[waiter] == nil || byKey[predecessor] == nil {
				continue
			}
			indegree[waiter]++
			dependents[predecessor] = append(dependents[predecessor], waiter)
		}
	}

	var ready []string
	for _, job := range jobs {
		if indegree[job.Key()] == 0 {
			ready = append(ready, job.Key())
		}
	}
	sort.Strings(ready)

	pos := make(map[string]int, len(jobs))
	idx := 0
	for len(ready) > 0 {
		key := ready[0]
		ready = ready[1:]
		pos[key] = idx
		idx++

		var unlocked []string
		for _, dep := range dependents[key] {
			indegree[dep]--
			if indegree[dep] == 0 {
				unlocked = append(unlocked, dep)
			}
		}
		if len(unlocked) > 0 {
			ready = append(ready, unlocked...)
			sort.Strings(ready)
		}
	}

	if idx != len(jobs) {
		return nil, false
	}
	return pos, true
}

// rewrittenFileResource prefixes the resource a task that declares it
// rewrites a file of its project writes, one per file (declares.rewrites).
// Nothing reads it, so it serializes the tasks of one project that rewrite the
// same file and orders no other task.
const rewrittenFileResource = "rewritten-file:"
