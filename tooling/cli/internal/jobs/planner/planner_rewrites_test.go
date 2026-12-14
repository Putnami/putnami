package planner

import (
	"reflect"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
)

// rewritingJob builds a ScheduledJob whose task declares it rewrites files of
// its project in place (declares.rewrites).
func rewritingJob(projID, name string, deps []string, rewrites ...string) *jobmodel.ScheduledJob {
	job := resourceJob(projID, name, deps, nil, nil)
	job.Step = &extensionmodel.PipelineStep{ID: name, Task: name}
	job.Extension.Tasks = map[string]extensionmodel.TaskDefinition{
		name: {Kind: "command", Declares: &extensionmodel.TaskDeclaration{Rewrites: rewrites}},
	}
	return job
}

// A task that rewrites named files of its project is serialized with the
// tasks of that project that rewrite one of those files, or that may rewrite
// any source they read, and orders no reader
// of the project's sources: a step the rewriter's own pipeline reaches through
// another command, such as the tests of a module tidy rewrites, closes no
// cycle.
func TestSerializeWriteResources_ARewriterOfNamedFilesOrdersNoSourceReader(t *testing.T) {
	t.Parallel()
	tidy := rewritingJob("/p", "build~tidy", nil, "go.mod", "go.sum")
	generate := resourceJob("/p", "build~generate", []string{"/p:build~tidy"}, nil, nil)
	compile := resourceJob("/p", "build~compile", []string{"/p:build~generate"}, nil, nil)
	testGenerate := resourceJob("/p", "test~generate", []string{"/p:build~compile"}, nil, proj("sources"))
	test := resourceJob("/p", "test~test", []string{"/p:test~generate"}, nil, proj("sources"))
	fix := resourceJob("/p", "lint~golangci-lint", nil, proj("sources", "source-fixes"), nil)
	other := rewritingJob("/p", "deps~upgrade", nil, "go.mod")
	elsewhere := rewritingJob("/q", "build~tidy", nil, "go.mod", "go.sum")
	plan := []*jobmodel.ScheduledJob{tidy, generate, compile, testGenerate, test, fix, other, elsewhere}

	serializeWriteResources(plan, nil, nil)
	if err := ValidatePlanDAG(plan); err != nil {
		t.Fatalf("the plan should stay acyclic: %v", err)
	}
	for _, wait := range tidy.SerializeAfter {
		if wait != fix.Key() {
			t.Errorf("the tidy waits for %s; it should wait for no reader and no rewriter but the source fixer", wait)
		}
	}
	for _, reader := range []*jobmodel.ScheduledJob{testGenerate, test} {
		if containsStr(reader.SerializeAfter, tidy.Key()) {
			t.Errorf("%s is ordered after the tidy: %v", reader.Key(), reader.SerializeAfter)
		}
	}
	if !containsStr(other.SerializeAfter, tidy.Key()) && !containsStr(tidy.SerializeAfter, other.Key()) {
		t.Errorf("the two rewriters of go.mod are not ordered: other=%v tidy=%v", other.SerializeAfter, tidy.SerializeAfter)
	}
	if len(elsewhere.SerializeAfter) != 0 {
		t.Errorf("the tidy of another project waits for %v, want nothing", elsewhere.SerializeAfter)
	}
	// The fix may rewrite any source it reads, go.mod included: it runs
	// before or after the tidy, never beside it.
	if containsStr(fix.SerializeAfter, tidy.Key()) == containsStr(tidy.SerializeAfter, fix.Key()) {
		t.Errorf("the source fixer and the tidy should be ordered one way: fix=%v tidy=%v", fix.SerializeAfter, tidy.SerializeAfter)
	}
}

// A rewriter of named files takes the clean-only cache rule of a source
// rewriter, and writes the files it names and no other.
func TestARewriterOfNamedFilesIsASourceRewriterOfThoseFilesOnly(t *testing.T) {
	t.Parallel()
	tidy := rewritingJob("/p", "build~tidy", nil, "go.mod", "go.sum")
	if !cachekey.DeclaredSourceRewriter(tidy) || !cachekey.RewritesSourceTree(tidy) {
		t.Error("a rewriter of named files does not take the clean-only cache rule")
	}
	if cachekey.RewritesSourcesAnywhere(tidy) {
		t.Error("a rewriter of named files is counted as rewriting every source it reads")
	}
	want := []string{"/ws/p/go.mod", "/ws/p/go.sum"}
	if got := cachekey.RewrittenFilePaths("/ws", tidy); !reflect.DeepEqual(got, want) {
		t.Errorf("RewrittenFilePaths = %v, want %v", got, want)
	}
	plain := resourceJob("/p", "build~generate", nil, nil, nil)
	if cachekey.RewritesSourceTree(plain) || len(cachekey.RewrittenFilePaths("/ws", plain)) != 0 {
		t.Error("a task that declares nothing is counted as a rewriter")
	}
}

// A rewriter of named files and a task of its project that may rewrite any
// source are ordered the way the plan already orders them, so the edge that
// keeps them apart closes no cycle, whatever the task names sort to.
func TestSerializeWriteResources_ARewriterAndASourceWriterKeepThePlansOrder(t *testing.T) {
	t.Parallel()
	cases := map[string]func() (*jobmodel.ScheduledJob, *jobmodel.ScheduledJob, []*jobmodel.ScheduledJob){
		// The tidy reads the sources the fix rewrites: it runs after the fix.
		"a rewriter that reads the sources": func() (*jobmodel.ScheduledJob, *jobmodel.ScheduledJob, []*jobmodel.ScheduledJob) {
			tidy := rewritingJob("/p", "build~tidy", nil, "go.mod")
			tidy.JobDef.Reads = proj("sources")
			fix := resourceJob("/p", "lint~golangci-lint", nil, proj("sources", "source-fixes"), nil)
			return tidy, fix, []*jobmodel.ScheduledJob{tidy, fix}
		},
		// A reader that derives from the tidy runs before a writer that does
		// not fix the sources, so the tidy runs before that writer too.
		"a source writer that waits for a dependent of the rewriter": func() (*jobmodel.ScheduledJob, *jobmodel.ScheduledJob, []*jobmodel.ScheduledJob) {
			tidy := rewritingJob("/p", "build~tidy", nil, "go.mod")
			compile := resourceJob("/p", "build~compile", []string{"/p:build~tidy"}, nil, proj("sources"))
			format := resourceJob("/p", "build~format", nil, proj("sources"), nil)
			return tidy, format, []*jobmodel.ScheduledJob{tidy, compile, format}
		},
		// The tidy depends on a reader the fix runs before.
		"a rewriter that depends on a reader of the sources": func() (*jobmodel.ScheduledJob, *jobmodel.ScheduledJob, []*jobmodel.ScheduledJob) {
			prepare := resourceJob("/p", "build~prepare", nil, nil, proj("sources"))
			tidy := rewritingJob("/p", "build~tidy", []string{"/p:build~prepare"}, "go.mod")
			fix := resourceJob("/p", "lint~golangci-lint", nil, proj("sources", "source-fixes"), nil)
			return tidy, fix, []*jobmodel.ScheduledJob{prepare, tidy, fix}
		},
	}
	for name, build := range cases {
		tidy, writer, plan := build()
		serializeWriteResources(plan, nil, nil)
		if err := ValidatePlanDAG(plan); err != nil {
			t.Errorf("%s: the plan should stay acyclic: %v", name, err)
			continue
		}
		deps := map[string][]string{}
		for _, job := range plan {
			deps[job.Key()] = append(append([]string(nil), job.DependsOn...), job.SerializeAfter...)
		}
		if functionallyReaches(tidy.Key(), writer.Key(), deps) == functionallyReaches(writer.Key(), tidy.Key(), deps) {
			t.Errorf("%s: the rewriter and the source writer should be ordered one way: tidy=%v writer=%v", name, tidy.SerializeAfter, writer.SerializeAfter)
		}
	}
}

// The followers that share the execution of a rewriter or of a source writer
// take its place: every member of the later unit waits for every member of
// the earlier one.
func TestSerializeWriteResources_TheFollowersOfARewriterOrSourceWriterKeepTheirLeadersOrder(t *testing.T) {
	t.Parallel()
	// The fix sorts before the tidy and shares its execution with a follower.
	fix := resourceJob("/p", "a~fix", nil, proj("sources", "source-fixes"), nil)
	fixFollower := resourceJob("/p", "b~fix", nil, proj("sources", "source-fixes"), nil)
	tidy := rewritingJob("/p", "c~tidy", nil, "go.mod")
	plan := []*jobmodel.ScheduledJob{fix, fixFollower, tidy}
	serializeWriteResources(plan, map[string]string{fixFollower.Key(): fix.Key()}, nil)
	if err := ValidatePlanDAG(plan); err != nil {
		t.Fatalf("the plan should stay acyclic: %v", err)
	}
	if !containsStr(tidy.SerializeAfter, fix.Key()) || !containsStr(tidy.SerializeAfter, fixFollower.Key()) {
		t.Errorf("the tidy waits for %v, want the fix and its follower", tidy.SerializeAfter)
	}

	// The tidy sorts first and shares its execution with a follower.
	tidy = rewritingJob("/p", "a~tidy", nil, "go.mod")
	tidyFollower := rewritingJob("/p", "b~tidy", nil, "go.mod")
	fix = resourceJob("/p", "c~fix", nil, proj("sources", "source-fixes"), nil)
	plan = []*jobmodel.ScheduledJob{tidy, tidyFollower, fix}
	serializeWriteResources(plan, map[string]string{tidyFollower.Key(): tidy.Key()}, nil)
	if err := ValidatePlanDAG(plan); err != nil {
		t.Fatalf("the plan should stay acyclic: %v", err)
	}
	if !containsStr(fix.SerializeAfter, tidy.Key()) || !containsStr(fix.SerializeAfter, tidyFollower.Key()) {
		t.Errorf("the fix waits for %v, want the tidy and its follower", fix.SerializeAfter)
	}
}

// The edges do not depend on the order of the jobs, and a pair the plan
// orders through another job gets its own edge, so a pass that removes that
// job keeps the pair ordered.
func TestSerializeWriteResources_TheRewriterEdgesHoldTheirOrderWhateverTheJobsOrder(t *testing.T) {
	t.Parallel()
	build := func(reversed bool) (tidy, format *jobmodel.ScheduledJob, plan []*jobmodel.ScheduledJob) {
		tidy = rewritingJob("/p", "build~tidy", nil, "go.mod")
		compile := resourceJob("/p", "build~compile", []string{"/p:build~tidy"}, nil, proj("sources"))
		format = resourceJob("/p", "build~format", nil, proj("sources"), nil)
		plan = []*jobmodel.ScheduledJob{tidy, compile, format}
		if reversed {
			plan = []*jobmodel.ScheduledJob{format, compile, tidy}
		}
		return tidy, format, plan
	}
	_, forward, plan := build(false)
	serializeWriteResources(plan, nil, nil)
	tidy, backward, reversedPlan := build(true)
	serializeWriteResources(reversedPlan, nil, nil)
	if !reflect.DeepEqual(forward.SerializeAfter, backward.SerializeAfter) {
		t.Errorf("the edges depend on the order of the jobs: %v and %v", forward.SerializeAfter, backward.SerializeAfter)
	}
	if !containsStr(backward.SerializeAfter, tidy.Key()) {
		t.Errorf("the format waits for %v, want a direct edge to the tidy the plan orders it after", backward.SerializeAfter)
	}
}

// A follower the plan already orders after the rewriter keeps its whole unit
// after it: the rewriter never runs between a source writer and the follower
// that shares its execution, and no ordering edge repeats a dependency.
func TestSerializeWriteResources_AFollowerOrderedAfterTheRewriterKeepsItsUnitAfterIt(t *testing.T) {
	t.Parallel()
	format := resourceJob("/p", "build~format", nil, proj("sources"), nil)
	tidy := rewritingJob("/p", "build~tidy", nil, "go.mod")
	follower := resourceJob("/p", "test~format", nil, proj("sources"), nil)
	plan := []*jobmodel.ScheduledJob{format, tidy, follower}
	ordered := map[string][]string{follower.Key(): {tidy.Key()}}
	serializeWriteResources(plan, map[string]string{follower.Key(): format.Key()}, ordered)
	if err := ValidatePlanDAG(plan); err != nil {
		t.Fatalf("the plan should stay acyclic: %v", err)
	}
	if !containsStr(format.SerializeAfter, tidy.Key()) {
		t.Errorf("the source writer waits for %v, want the tidy its follower already waits for", format.SerializeAfter)
	}
	if containsStr(tidy.SerializeAfter, format.Key()) {
		t.Errorf("the tidy runs between the source writer and its follower: %v", tidy.SerializeAfter)
	}

	dependent := rewritingJob("/q", "build~tidy", []string{"/q:lint~fix"}, "go.mod")
	fix := resourceJob("/q", "lint~fix", nil, proj("sources", "source-fixes"), nil)
	serializeWriteResources([]*jobmodel.ScheduledJob{fix, dependent}, nil, nil)
	if containsStr(dependent.SerializeAfter, fix.Key()) {
		t.Errorf("the ordering edge repeats the dependency: %v", dependent.SerializeAfter)
	}
}
