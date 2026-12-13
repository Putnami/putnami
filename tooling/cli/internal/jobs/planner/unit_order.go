package planner

import (
	"slices"
	"strings"

	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
)

// serializeWriteResources orders every declared resource access of the plan
// (serializeResourceGroups), then the units, a job and the followers that
// share its execution, so no writer runs between two members of one: the
// pairs of units that rewrite a project's sources two ways are ordered whole
// (orderRewriterUnits). It reports false when a unit stays split, and the
// caller orders the plan without shared executions
// (doc/adr/a-forced-write-order-splits-no-unit.md).
func serializeWriteResources(jobs []*jobmodel.ScheduledJob, leaders map[string]string, ordered map[string][]string) bool {
	order := serializeResourceGroups(jobs, leaders, ordered)
	return order == nil || (order.orderRewriterUnits() && order.splitUnit() == "")
}

// joinUnitBlocks moves the readers of one resource group that share an
// execution into one block (serializeWriteResources). block and derived hold
// each reader's block and the block of the writer it derives from, as
// indexes in writerKeys, -1 before every writer. The unit takes the latest
// block of its members, lowered to the block before the first writer that
// derives from a member; it keeps its members' blocks when that is before the
// block a member derives from.
func joinUnitBlocks(readers []string, leaders map[string]string, writerKeys []string, deps map[string][]string, block, derived map[string]int) {
	if len(leaders) == 0 {
		return
	}
	units := make(map[string][]string)
	var order []string
	for _, r := range readers {
		unit := r
		if leader, follower := leaders[r]; follower {
			unit = leader
		}
		if units[unit] == nil {
			order = append(order, unit)
		}
		units[unit] = append(units[unit], r)
	}
	for _, unit := range order {
		members := units[unit]
		if len(members) < 2 {
			continue
		}
		latest, floor, ceiling := -1, -1, len(writerKeys)-1
		for _, m := range members {
			latest, floor = max(latest, block[m]), max(floor, derived[m])
			for i, w := range writerKeys[:ceiling+1] {
				if functionallyReaches(w, m, deps) {
					ceiling = i - 1
					break
				}
			}
		}
		target := min(latest, ceiling)
		if target < floor {
			continue
		}
		for _, m := range members {
			block[m] = target
		}
	}
}

// unitOrder orders the units of a plan whose write serialization is done: a
// unit is a job and the followers that share its execution
// (orderSharedExecutions). A follower captures what its leader wrote, so no
// writer of what the unit reads or writes may run after one member and before
// another: the follower would capture a tree its leader did not
// (doc/adr/a-forced-write-order-splits-no-unit.md).
type unitOrder struct {
	sorted  []*jobmodel.ScheduledJob
	leaders map[string]string
	pos     map[string]int
	// reach holds, for each job, the jobs it waits for directly: functional
	// dependencies, order-only edges, its leader and its SerializeAfter.
	reach map[string][]string
	// units holds the members of each unit, keyed by its leader, in
	// topological order: a job that shares no execution is a unit alone.
	units map[string][]*jobmodel.ScheduledJob
	// conflicts holds, for each unit with followers, the writers outside it
	// of what it reads or writes, the pairs of rewriters included.
	conflicts map[string][]string
	// split holds the units already split when a pair is forced, so a pair
	// is refused only for a split it would make.
	split map[string]bool
}

// newUnitOrder reads the plan as serializeResourceGroups leaves it. accessed
// holds the conflict keys each job reads or writes, and writers the jobs that
// write a conflict key, followers excluded.
func newUnitOrder(jobs []*jobmodel.ScheduledJob, leaders map[string]string, pos map[string]int,
	functionalDeps map[string][]string, accessed map[string][]string, writers func(ck string) map[string]bool,
) *unitOrder {
	o := &unitOrder{
		leaders: leaders, pos: pos,
		reach:     make(map[string][]string, len(jobs)),
		units:     make(map[string][]*jobmodel.ScheduledJob),
		conflicts: make(map[string][]string),
		split:     make(map[string]bool),
	}
	for _, job := range jobs {
		o.reach[job.Key()] = append(slices.Clone(functionalDeps[job.Key()]), job.SerializeAfter...)
	}
	o.sorted = slices.Clone(jobs)
	slices.SortFunc(o.sorted, func(a, b *jobmodel.ScheduledJob) int {
		if pos[a.Key()] != pos[b.Key()] {
			return pos[a.Key()] - pos[b.Key()]
		}
		return strings.Compare(a.Key(), b.Key())
	})
	for _, job := range o.sorted {
		o.units[o.unitOf(job.Key())] = append(o.units[o.unitOf(job.Key())], job)
	}
	for unit, members := range o.units {
		if len(members) < 2 {
			continue
		}
		seen := map[string]bool{}
		add := func(w string) {
			if !seen[w] && o.unitOf(w) != unit {
				seen[w] = true
				o.conflicts[unit] = append(o.conflicts[unit], w)
			}
		}
		for _, member := range members {
			for _, ck := range accessed[member.Key()] {
				for w := range writers(ck) {
					add(w)
				}
			}
		}
		for _, other := range o.sorted {
			if _, follower := leaders[other.Key()]; !follower && rewritesWith(members[0], other) {
				add(other.Key())
			}
		}
		slices.Sort(o.conflicts[unit])
	}
	return o
}

// unitOf is the leader of key's unit: its leader when it follows one, else
// itself.
func (o *unitOrder) unitOf(key string) string {
	if leader, follower := o.leaders[key]; follower {
		return leader
	}
	return key
}

// rewritesWith reports whether a and b, two jobs of one project, rewrite its
// sources two ways: one may rewrite any source it reads (mutatesSources or the
// sources resource), the other names the files it rewrites
// (declares.rewrites). The first may rewrite those files, so the two must not
// run together.
func rewritesWith(a, b *jobmodel.ScheduledJob) bool {
	if a == b || a.Project.ID != b.Project.ID {
		return false
	}
	named := func(job *jobmodel.ScheduledJob) bool { return len(cachekey.DeclaredRewrites(job)) > 0 }
	return (named(a) && cachekey.RewritesSourcesAnywhere(b)) || (named(b) && cachekey.RewritesSourcesAnywhere(a))
}

// orderRewriterUnits orders every pair of units that rewrite one project's
// sources two ways: every member of the later unit waits directly for every
// member of the earlier one, so a pass that removes a job in between keeps
// them ordered. The plan's order decides which goes first: a unit a member of
// which already waits for a member of the other, and not the other way, or
// else the unit whose leader waits for the other's, or else the earlier in
// topological order, then by key. When that order would close a cycle or
// split a unit, the other is tried; when both would, the pair stays unordered
// and the pass reports false. The pairs are walked in topological order, so
// the edges do not depend on the order of jobs.
func (o *unitOrder) orderRewriterUnits() bool {
	for unit := range o.conflicts {
		if o.splitBy(unit) != "" {
			o.split[unit] = true
		}
	}
	ordered := true
	for _, rewriter := range o.sorted {
		if _, follower := o.leaders[rewriter.Key()]; follower || len(cachekey.DeclaredRewrites(rewriter)) == 0 {
			continue
		}
		for _, broad := range o.sorted {
			if _, follower := o.leaders[broad.Key()]; follower || !cachekey.RewritesSourcesAnywhere(broad) || !rewritesWith(rewriter, broad) {
				continue
			}
			first, second := o.preferred(rewriter, broad)
			if !o.force(first, second) && !o.force(second, first) {
				ordered = false
			}
		}
	}
	return ordered
}

// preferred returns the units of a and b in the order the plan already
// gives them (orderRewriterUnits).
func (o *unitOrder) preferred(a, b *jobmodel.ScheduledJob) (first, second string) {
	ak, bk := a.Key(), b.Key()
	aAfter, bAfter := o.unitReaches(ak, bk), o.unitReaches(bk, ak)
	switch {
	case aAfter && !bAfter:
		return bk, ak
	case bAfter && !aAfter:
		return ak, bk
	case functionallyReaches(ak, bk, o.reach):
		return bk, ak
	case functionallyReaches(bk, ak, o.reach):
		return ak, bk
	case o.pos[bk] < o.pos[ak] || (o.pos[bk] == o.pos[ak] && bk < ak):
		return bk, ak
	}
	return ak, bk
}

// unitReaches reports whether a member of the unit of a already waits for a
// member of the unit of b.
func (o *unitOrder) unitReaches(a, b string) bool {
	for _, x := range o.units[a] {
		for _, y := range o.units[b] {
			if functionallyReaches(x.Key(), y.Key(), o.reach) {
				return true
			}
		}
	}
	return false
}

// force orders every member of the unit of second after every member of the
// unit of first, and reports whether it did. Each waits directly, so a pass
// that removes a job in between keeps them ordered, unless it already depends
// on the other. It adds none and reports false when an edge would close a
// cycle, or when the edges would lift a member of a unit, the pair's own
// included, past a writer of what that unit touches while another member
// stays on the other side: the unit would be split.
func (o *unitOrder) force(first, second string) bool {
	type edge struct{ waiting, waited *jobmodel.ScheduledJob }
	var edges []edge
	for _, waiting := range o.units[second] {
		for _, waited := range o.units[first] {
			switch {
			case slices.Contains(waiting.DependsOn, waited.Key()):
			case functionallyReaches(waited.Key(), waiting.Key(), o.reach):
				return false
			default:
				edges = append(edges, edge{waiting, waited})
			}
		}
	}
	if len(edges) == 0 {
		return true
	}
	kept := make(map[string]int, len(edges))
	for _, e := range edges {
		if _, ok := kept[e.waiting.Key()]; !ok {
			kept[e.waiting.Key()] = len(o.reach[e.waiting.Key()])
		}
		o.reach[e.waiting.Key()] = append(o.reach[e.waiting.Key()], e.waited.Key())
	}
	for unit := range o.conflicts {
		if !o.split[unit] && o.splitBy(unit) != "" {
			for key, n := range kept {
				o.reach[key] = o.reach[key][:n]
			}
			return false
		}
	}
	for _, e := range edges {
		e.waiting.SerializeAfter = jobmodel.DedupeSorted(append(e.waiting.SerializeAfter, e.waited.Key()))
	}
	return true
}

// splitBy returns a writer of what unit touches that runs after one member of
// the unit and before another, "" when none does.
func (o *unitOrder) splitBy(unit string) string {
	for _, w := range o.conflicts[unit] {
		after, before := false, false
		for _, member := range o.units[unit] {
			after = after || functionallyReaches(member.Key(), w, o.reach)
			before = before || functionallyReaches(w, member.Key(), o.reach)
		}
		if after && before {
			return w
		}
	}
	return ""
}

// splitUnit returns a unit a writer splits, "" when none is, in leader order.
func (o *unitOrder) splitUnit() string {
	units := make([]string, 0, len(o.conflicts))
	for unit := range o.conflicts {
		units = append(units, unit)
	}
	slices.Sort(units)
	for _, unit := range units {
		if o.splitBy(unit) != "" {
			return unit
		}
	}
	return ""
}
