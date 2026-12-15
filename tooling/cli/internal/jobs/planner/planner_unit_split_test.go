package planner

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
)

// splitRole is what a job of a random plan writes, reads or rewrites.
type splitRole int

const (
	rolePlain splitRole = iota
	roleReader
	roleSources
	roleFixer
	roleTidyMod
	roleTidySum
	roleTidyBoth
	roleCount
)

// roleJob builds a job of project projID with role.
func roleJob(projID, name string, role splitRole) *jobmodel.ScheduledJob {
	switch role {
	case roleReader:
		return resourceJob(projID, name, nil, nil, proj("sources"))
	case roleSources:
		return resourceJob(projID, name, nil, proj("sources"), nil)
	case roleFixer:
		return resourceJob(projID, name, nil, proj("sources", "source-fixes"), nil)
	case roleTidyMod:
		return rewritingJob(projID, name, nil, "go.mod")
	case roleTidySum:
		return rewritingJob(projID, name, nil, "go.sum")
	case roleTidyBoth:
		return rewritingJob(projID, name, nil, "go.mod", "go.sum")
	default:
		return resourceJob(projID, name, nil, nil, nil)
	}
}

// splitRow is one shape of random plan: how many jobs, how likely each
// functional dependency, order-only edge and shared execution is.
type splitRow struct {
	name                         string
	minJobs, maxJobs             int
	dependsOn, orderedBy         float64
	followers, followerOrderedBy float64
	otherProject                 float64
}

var splitRows = []splitRow{
	{name: "sparse", minJobs: 3, maxJobs: 6, dependsOn: 0.15, orderedBy: 0.05, followers: 0.35, followerOrderedBy: 0.25},
	{name: "dense", minJobs: 5, maxJobs: 9, dependsOn: 0.3, orderedBy: 0.15, followers: 0.4, followerOrderedBy: 0.35},
	{name: "two projects", minJobs: 5, maxJobs: 9, dependsOn: 0.2, orderedBy: 0.1, followers: 0.4, followerOrderedBy: 0.3, otherProject: 0.3},
}

// randomSplitPlan builds a random plan as Plan leaves it before
// serializeWithSharedExecutions, with its shared execution groups. Every edge
// agrees with one random order of the jobs, so the plan has no cycle before
// the write serialization. A follower depends on what its leader depends on,
// as a shared execution's identity requires, and takes its own order-only
// edges, which may order it after a writer its leader is not ordered after.
func randomSplitPlan(rng *rand.Rand, row splitRow) ([]*jobmodel.ScheduledJob, [][]*jobmodel.ScheduledJob) {
	n := row.minJobs + rng.IntN(row.maxJobs-row.minJobs+1)
	var order []*jobmodel.ScheduledJob
	var groups [][]*jobmodel.ScheduledJob
	followers := map[*jobmodel.ScheduledJob]bool{}
	for i := 0; i < n; i++ {
		projID := "/p"
		if rng.Float64() < row.otherProject {
			projID = "/q"
		}
		role := splitRole(rng.IntN(int(roleCount)))
		leader := roleJob(projID, fmt.Sprintf("j%02d", i), role)
		for _, earlier := range order {
			if earlier.Project.ID == projID && rng.Float64() < row.dependsOn {
				leader.DependsOn = append(leader.DependsOn, earlier.Key())
			}
		}
		order = append(order, leader)
		if role == rolePlain || rng.Float64() >= row.followers {
			continue
		}
		group := []*jobmodel.ScheduledJob{leader}
		for f := 1; f <= 1+rng.IntN(2); f++ {
			follower := roleJob(projID, fmt.Sprintf("j%02d~f%d", i, f), role)
			follower.DependsOn = slices.Clone(leader.DependsOn)
			group = append(group, follower)
			followers[follower] = true
			at := slices.Index(order, leader) + 1 + rng.IntN(len(order)-slices.Index(order, leader))
			order = slices.Insert(order, at, follower)
		}
		for _, member := range group {
			member.SharedExecutionID = leader.Key()
		}
		groups = append(groups, group)
	}
	for i, job := range order {
		p := row.orderedBy
		if followers[job] {
			p = row.followerOrderedBy
		}
		for _, earlier := range order[:i] {
			if earlier.Project.ID == job.Project.ID && rng.Float64() < p && !slices.Contains(job.DependsOn, earlier.Key()) {
				job.SerializeAfter = append(job.SerializeAfter, earlier.Key())
			}
		}
		job.SerializeAfter = jobmodel.DedupeSorted(job.SerializeAfter)
	}
	jobs := slices.Clone(order)
	rng.Shuffle(len(jobs), func(i, j int) { jobs[i], jobs[j] = jobs[j], jobs[i] })
	return jobs, groups
}

// planReach is the order a plan's edges give: DependsOn and SerializeAfter.
func planReach(jobs []*jobmodel.ScheduledJob) map[string][]string {
	deps := make(map[string][]string, len(jobs))
	for _, job := range jobs {
		deps[job.Key()] = append(slices.Clone(job.DependsOn), job.SerializeAfter...)
	}
	return deps
}

// touchedBy reports whether w writes what job reads or writes in their
// project, or the two rewrite its sources two ways. It is stated apart from
// the planner's own accounting, so the properties below do not grade the
// planner with itself.
func touchedBy(job, w *jobmodel.ScheduledJob) bool {
	if job.Project.ID != w.Project.ID {
		return false
	}
	ids := func(job *jobmodel.ScheduledJob, reads bool) map[string]bool {
		set := map[string]bool{}
		for _, ref := range job.JobDef.Writes {
			set[ref.ID] = true
		}
		for _, rel := range cachekey.DeclaredRewrites(job) {
			set["rewrites "+rel] = true
		}
		if reads {
			for _, ref := range job.JobDef.Reads {
				set[ref.ID] = true
			}
		}
		return set
	}
	written := ids(w, false)
	for id := range ids(job, true) {
		if written[id] {
			return true
		}
	}
	named := func(j *jobmodel.ScheduledJob) bool { return len(cachekey.DeclaredRewrites(j)) > 0 }
	return (named(job) && cachekey.RewritesSourcesAnywhere(w)) || (named(w) && cachekey.RewritesSourcesAnywhere(job))
}

// unitSplits lists each shared execution of the plan that a writer splits: a
// job outside the group, that follows no other job and writes what the group
// touches, runs after one member and before another, so a follower captures
// a tree its leader did not. The first member by key leads.
func unitSplits(jobs []*jobmodel.ScheduledJob) []string {
	deps := planReach(jobs)
	groups := map[string][]*jobmodel.ScheduledJob{}
	for _, job := range jobs {
		if job.SharedExecutionID != "" {
			groups[job.SharedExecutionID] = append(groups[job.SharedExecutionID], job)
		}
	}
	follows := map[string]bool{}
	for _, members := range groups {
		slices.SortFunc(members, func(a, b *jobmodel.ScheduledJob) int { return strings.Compare(a.Key(), b.Key()) })
		for _, follower := range members[1:] {
			follows[follower.Key()] = true
		}
	}
	var splits []string
	for _, members := range groups {
		for _, w := range jobs {
			if follows[w.Key()] || slices.Contains(members, w) || !touchedBy(members[0], w) {
				continue
			}
			after, before := false, false
			for _, m := range members {
				after = after || functionallyReaches(m.Key(), w.Key(), deps)
				before = before || functionallyReaches(w.Key(), m.Key(), deps)
			}
			if after && before {
				splits = append(splits, fmt.Sprintf("%s by %s", members[0].Key(), w.Key()))
			}
		}
	}
	slices.Sort(splits)
	return splits
}

// In 20,000 random plans per row, a plan that keeps its shared executions
// has no cycle and no group a writer splits: a plan whose write order would
// split one runs without shared executions, as a plan whose order would
// close a cycle does.
func TestSerializeWithSharedExecutions_ARandomPlanSplitsNoUnit(t *testing.T) {
	t.Parallel()
	const plans = 20000
	for _, row := range splitRows {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(20261212, uint64(len(row.name))))
			dropped := 0
			for i := 0; i < plans; i++ {
				jobs, groups := randomSplitPlan(rng, row)
				ws := &workspacemodel.Workspace{}
				serializeWithSharedExecutions(ws, jobs, groups)
				if ws.HasWarningCode(workspacemodel.WarningCodeSharedExecutionsDropped) {
					dropped++
					continue
				}
				if slices.ContainsFunc(jobs, func(job *jobmodel.ScheduledJob) bool { return job.SharedExecutionID != "" }) {
					if err := ValidatePlanDAG(jobs); err != nil {
						t.Fatalf("plan %d keeps its shared executions with a cycle: %v", i, err)
					}
				}
				if splits := unitSplits(jobs); len(splits) > 0 {
					t.Fatalf("plan %d keeps a split shared execution: %v", i, splits)
				}
			}
			t.Logf("%s: %d of %d plans drop their shared executions", row.name, dropped, plans)
		})
	}
}

// In 20,000 random plans per row, ordering the pairs of units that rewrite
// one project's sources two ways closes no cycle and splits no unit, and a
// plan it reports ordered has no split unit. A unit the resource groups
// already split stays reported.
func TestOrderRewriterUnits_ARandomPlanClosesNoCycleAndSplitsNoUnit(t *testing.T) {
	t.Parallel()
	const plans = 20000
	for _, row := range splitRows {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(20261213, uint64(len(row.name))))
			for i := 0; i < plans; i++ {
				jobs, groups := randomSplitPlan(rng, row)
				ordered := map[string][]string{}
				for _, job := range jobs {
					if len(job.SerializeAfter) > 0 {
						ordered[job.Key()] = slices.Clone(job.SerializeAfter)
					}
				}
				leaders := orderSharedExecutions(jobs, groups)
				for _, group := range groups {
					for _, member := range group {
						member.SharedExecutionID = group[0].Key()
					}
				}
				order := serializeResourceGroups(jobs, leaders, ordered)
				if order == nil || ValidatePlanDAG(jobs) != nil {
					continue
				}
				if order.splitUnit() != "" {
					if order.orderRewriterUnits() && order.splitUnit() == "" {
						t.Fatalf("plan %d: a split unit was reported mended", i)
					}
					continue
				}
				unsplit := order.orderRewriterUnits()
				if err := ValidatePlanDAG(jobs); err != nil {
					t.Fatalf("plan %d: ordering the rewriter units closed a cycle: %v", i, err)
				}
				if split := order.splitUnit(); split != "" {
					t.Fatalf("plan %d: ordering the rewriter units split %s", i, split)
				}
				if splits := unitSplits(jobs); unsplit && len(splits) > 0 {
					t.Fatalf("plan %d: the rewriter units were reported ordered, and %v", i, splits)
				}
			}
		})
	}
}

// The probed case of the review that found the split: j02 rewrites go.sum and shares its
// execution with two followers, j05 writes the sources and shares its
// execution with one, j06 rewrites go.mod. A member of j02's unit waits for a
// member of j05's and the other way round, so no order of the two units
// holds without a cycle. The order that refused no edge for that pair ran
// j06 between j05 and its follower, which captured a tree its leader did
// not. Now the pair is refused, the plan runs without shared executions, and
// each rewriter is ordered with each writer of the sources.
func TestSerializeWithSharedExecutions_TheProbedCaseSplitsNoUnit(t *testing.T) {
	t.Parallel()
	j02 := rewritingJob("/p", "j02", nil, "go.sum")
	j02f1 := rewritingJob("/p", "j02~f1", nil, "go.sum")
	j02f2 := rewritingJob("/p", "j02~f2", nil, "go.sum")
	j05 := resourceJob("/p", "j05", nil, proj("sources"), nil)
	j05f1 := resourceJob("/p", "j05~f1", nil, proj("sources"), nil)
	j06 := rewritingJob("/p", "j06", nil, "go.mod")
	j06.SerializeAfter = []string{j05.Key()}
	j02f2.SerializeAfter = []string{j06.Key()}
	j05f1.SerializeAfter = []string{j02.Key()}
	jobs := []*jobmodel.ScheduledJob{j02, j02f1, j02f2, j05, j05f1, j06}
	groups := [][]*jobmodel.ScheduledJob{{j02, j02f1, j02f2}, {j05, j05f1}}
	for _, group := range groups {
		for _, member := range group {
			member.SharedExecutionID = group[0].Key()
		}
	}

	ws := &workspacemodel.Workspace{}
	serializeWithSharedExecutions(ws, jobs, groups)
	if err := ValidatePlanDAG(jobs); err != nil {
		t.Fatalf("the plan should stay acyclic: %v", err)
	}
	if !ws.HasWarningCode(workspacemodel.WarningCodeSharedExecutionsDropped) {
		t.Fatalf("the plan kept its shared executions, split: %v", unitSplits(jobs))
	}
	for _, job := range jobs {
		if job.SharedExecutionID != "" {
			t.Errorf("%s still shares an execution: %s", job.Key(), job.SharedExecutionID)
		}
	}
	deps := planReach(jobs)
	for _, rewriter := range []*jobmodel.ScheduledJob{j02, j02f1, j02f2, j06} {
		for _, broad := range []*jobmodel.ScheduledJob{j05, j05f1} {
			if functionallyReaches(rewriter.Key(), broad.Key(), deps) == functionallyReaches(broad.Key(), rewriter.Key(), deps) {
				t.Errorf("%s and %s should be ordered one way: %v and %v", rewriter.Key(), broad.Key(), rewriter.SerializeAfter, broad.SerializeAfter)
			}
		}
	}
}

// A follower that reads the sources and that the plan orders after a fix
// joins its leader's place: the fix runs before or after the whole unit,
// never between its members, the pre-existing follower/fixer split.
func TestSerializeWriteResources_AReaderUnitJoinsOneBlock(t *testing.T) {
	t.Parallel()
	check := resourceJob("/p", "lint~check", nil, nil, proj("sources"))
	follower := resourceJob("/p", "test~check", nil, nil, proj("sources"))
	fix := resourceJob("/p", "lint~fix", []string{"/p:lint~check"}, proj("sources", "source-fixes"), nil)
	jobs := []*jobmodel.ScheduledJob{check, follower, fix}
	groups := [][]*jobmodel.ScheduledJob{{check, follower}}
	for _, member := range groups[0] {
		member.SharedExecutionID = "shared-1"
	}
	ws := &workspacemodel.Workspace{}
	serializeWithSharedExecutions(ws, jobs, groups)
	if ws.HasWarningCode(workspacemodel.WarningCodeSharedExecutionsDropped) {
		t.Fatal("the plan dropped its shared executions")
	}
	if err := ValidatePlanDAG(jobs); err != nil {
		t.Fatalf("the plan should stay acyclic: %v", err)
	}
	if splits := unitSplits(jobs); len(splits) > 0 {
		t.Fatalf("the fix splits the check and its follower: %v", splits)
	}
	if !containsStr(fix.SerializeAfter, follower.Key()) {
		t.Errorf("the fix waits for %v, want the follower of the check it depends on", fix.SerializeAfter)
	}
}
