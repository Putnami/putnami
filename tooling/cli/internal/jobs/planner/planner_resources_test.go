package planner

import (
	"path/filepath"
	"reflect"
	"testing"

	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/store"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// resourceJob builds a ScheduledJob that declares write/read resources.
func resourceJob(projID, name string, deps []string, writes, reads []extension.ResourceRef) *jobmodel.ScheduledJob {
	pathName := projID
	if len(pathName) > 0 && pathName[0] == '/' {
		pathName = pathName[1:]
	}
	return &jobmodel.ScheduledJob{
		Project:   &workspace.Project{ID: projID, Name: pathName, Path: pathName},
		Extension: &extension.ExtensionDescription{Name: "@test/ext"},
		JobDef: &extension.JobDefinition{
			Name:          name,
			ExtensionName: "@test/ext",
			Writes:        writes,
			Reads:         reads,
		},
		DependsOn: deps,
	}
}

// proj builds project-scoped resource refs from ids.
func proj(ids ...string) []extension.ResourceRef {
	refs := make([]extension.ResourceRef, len(ids))
	for i, id := range ids {
		refs[i] = extension.ResourceRef{ID: id}
	}
	return refs
}

// ws builds workspace-scoped resource refs from ids.
func wsRes(ids ...string) []extension.ResourceRef {
	refs := make([]extension.ResourceRef, len(ids))
	for i, id := range ids {
		refs[i] = extension.ResourceRef{ID: id, Scope: extension.ResourceScopeWorkspace}
	}
	return refs
}

func TestSerializeWriteResources_ConflictingWritersSerialized(t *testing.T) {
	t.Parallel()
	build := resourceJob("/p", "build~generate", nil, proj("gen"), nil)
	pkg := resourceJob("/p", "package~generate", nil, proj("gen"), nil)

	serializeWriteResources([]*jobmodel.ScheduledJob{build, pkg}, nil, nil)

	// Lower topological position (build < package by key) runs first.
	if len(build.SerializeAfter) != 0 {
		t.Errorf("build~generate should have no serialize edges, got %v", build.SerializeAfter)
	}
	want := []string{"/p:build~generate"}
	if !reflect.DeepEqual(pkg.SerializeAfter, want) {
		t.Errorf("package~generate serializeAfter = %v, want %v", pkg.SerializeAfter, want)
	}
	// Write serialization must never become a functional dependency.
	if len(pkg.DependsOn) != 0 {
		t.Errorf("write serialization leaked into DependsOn: %v", pkg.DependsOn)
	}
}

func TestSerializeWriteResources_IndependentWritersNotSerialized(t *testing.T) {
	t.Parallel()
	// Different resources in the same project do not conflict.
	gen := resourceJob("/p", "build~generate", nil, proj("gen"), nil)
	dist := resourceJob("/p", "build~bundle", nil, proj("dist"), nil)
	// Same resource id but different projects: project scope keeps them apart.
	other := resourceJob("/q", "build~generate", nil, proj("gen"), nil)

	serializeWriteResources([]*jobmodel.ScheduledJob{gen, dist, other}, nil, nil)

	for _, job := range []*jobmodel.ScheduledJob{gen, dist, other} {
		if len(job.SerializeAfter) != 0 {
			t.Errorf("%s should not be serialized, got %v", job.Key(), job.SerializeAfter)
		}
	}
}

func TestSerializeWriteResources_ReadersParallelWriterExclusive(t *testing.T) {
	t.Parallel()
	// build~generate writes the tree; its readers consume it (functional deps).
	writer := resourceJob("/p", "build~generate", nil, proj("gen"), nil)
	r1 := resourceJob("/p", "build~compile", []string{writer.Key()}, nil, proj("gen"))
	r2 := resourceJob("/p", "build~types", []string{writer.Key()}, nil, proj("gen"))
	// A second, independent writer in another command rewrites the same tree.
	writer2 := resourceJob("/p", "test~generate", nil, proj("gen"), nil)

	serializeWriteResources([]*jobmodel.ScheduledJob{writer, r1, r2, writer2}, nil, nil)

	// Readers derive from their writer functionally, so no serialize edge is
	// added — and they share none between themselves, so they stay parallel.
	for _, r := range []*jobmodel.ScheduledJob{r1, r2} {
		if len(r.SerializeAfter) != 0 {
			t.Errorf("%s should derive from its writer functionally, got serializeAfter %v", r.Key(), r.SerializeAfter)
		}
	}
	// The independent writer waits for the entire build block — the writer and
	// both of its readers — before overwriting the shared tree.
	for _, want := range []string{writer.Key(), r1.Key(), r2.Key()} {
		if !containsStr(writer2.SerializeAfter, want) {
			t.Errorf("test~generate serializeAfter = %v, want to contain %s", writer2.SerializeAfter, want)
		}
	}
	if len(writer.SerializeAfter) != 0 {
		t.Errorf("first writer should have no serialize edges, got %v", writer.SerializeAfter)
	}
}

// withoutJobs removes the jobs named in drop from plan and strips every edge
// to them, the way a pass that scopes a planned run does: an ordering edge
// goes with its target.
func withoutJobs(plan []*jobmodel.ScheduledJob, drop ...*jobmodel.ScheduledJob) []*jobmodel.ScheduledJob {
	dropped := make(map[string]bool, len(drop))
	for _, job := range drop {
		dropped[job.Key()] = true
	}
	strip := func(keys []string) []string {
		var kept []string
		for _, key := range keys {
			if !dropped[key] {
				kept = append(kept, key)
			}
		}
		return kept
	}
	var kept []*jobmodel.ScheduledJob
	for _, job := range plan {
		if dropped[job.Key()] {
			continue
		}
		job.DependsOn = strip(job.DependsOn)
		job.SerializeAfter = strip(job.SerializeAfter)
		kept = append(kept, job)
	}
	return kept
}

// Three commands generate one project into the same tree: build, package and
// test. A release-set scope later removes the package steps it does not
// publish, with the edges to them. The build and test runs of generate must
// still never overlap, and the test run must still wait for the build block's
// readers, so every writer is ordered directly after every access before it,
// never only through the writer in between.
func TestSerializeWriteResources_WritersStayOrderedWhenAPassDropsAWriter(t *testing.T) {
	t.Parallel()
	lintDocs := resourceJob("/p", "lint~docs", nil, nil, proj("gen"))
	buildGen := resourceJob("/p", "build~generate", nil, proj("gen"), nil)
	buildTranspile := resourceJob("/p", "build~transpile", []string{buildGen.Key()}, nil, proj("gen"))
	buildTypes := resourceJob("/p", "build~types", []string{buildGen.Key()}, nil, proj("gen"))
	pkgGen := resourceJob("/p", "package~generate", nil, proj("gen"), nil)
	pkgTranspile := resourceJob("/p", "package~transpile", []string{pkgGen.Key()}, nil, proj("gen"))
	pkgDocker := resourceJob("/p", "package~docker", []string{pkgTranspile.Key()}, nil, proj("gen"))
	testGen := resourceJob("/p", "test~generate", nil, proj("gen"), nil)
	testRun := resourceJob("/p", "test~test", []string{testGen.Key()}, nil, proj("gen"))

	plan := []*jobmodel.ScheduledJob{lintDocs, buildGen, buildTranspile, buildTypes, pkgGen, pkgTranspile, pkgDocker, testGen, testRun}
	serializeWriteResources(plan, nil, nil)
	if err := ValidatePlanDAG(plan); err != nil {
		t.Fatalf("plan with serialize edges must stay schedulable: %v", err)
	}

	// Every writer waits directly for every access that precedes it.
	for _, want := range []*jobmodel.ScheduledJob{lintDocs, buildGen, buildTranspile, buildTypes, pkgGen, pkgTranspile, pkgDocker} {
		if !containsStr(testGen.SchedulingPredecessors(), want.Key()) {
			t.Errorf("test~generate scheduling predecessors = %v, want to contain %s", testGen.SchedulingPredecessors(), want.Key())
		}
	}
	for _, want := range []*jobmodel.ScheduledJob{lintDocs, buildGen, buildTranspile, buildTypes} {
		if !containsStr(pkgGen.SchedulingPredecessors(), want.Key()) {
			t.Errorf("package~generate scheduling predecessors = %v, want to contain %s", pkgGen.SchedulingPredecessors(), want.Key())
		}
	}

	// Without the package steps, test~generate is not ready while the build
	// block runs: it waits for build~generate and both of its readers.
	kept := withoutJobs(plan, pkgGen, pkgTranspile, pkgDocker)
	state := NewDAGState(kept)
	ready := func(jobs []*jobmodel.ScheduledJob) map[string]bool {
		keys := make(map[string]bool, len(jobs))
		for _, job := range jobs {
			keys[job.Key()] = true
		}
		return keys
	}
	if r := ready(state.Ready()); r[testGen.Key()] {
		t.Fatalf("test~generate is ready before build~generate ran: ready = %v", r)
	}
	state.Complete(lintDocs.Key())
	state.Complete(buildGen.Key())
	state.Complete(buildTranspile.Key())
	if r := ready(state.Ready()); r[testGen.Key()] {
		t.Fatalf("test~generate is ready while build~types still reads the tree: ready = %v", r)
	}
	if newly := ready(state.Complete(buildTypes.Key())); !newly[testGen.Key()] {
		t.Fatalf("test~generate is not ready once the build block completed: newly ready = %v", newly)
	}
}

func TestSerializeWriteResources_ReadOnlyTasksNotSerialized(t *testing.T) {
	t.Parallel()
	// No writer of "gen" exists, so readers are free to run concurrently — this
	// is how a no-fix lint check proves it does not write project sources.
	check1 := resourceJob("/p", "lint~check", nil, nil, proj("gen"))
	check2 := resourceJob("/p", "lint~staticcheck", nil, nil, proj("gen"))
	// A job that declares nothing is never a candidate for serialization.
	bare := resourceJob("/p", "lint~format-check", nil, nil, nil)
	// A writer of an unrelated resource does not pull the readers in.
	unrelated := resourceJob("/p", "build~bundle", nil, proj("dist"), nil)

	serializeWriteResources([]*jobmodel.ScheduledJob{check1, check2, bare, unrelated}, nil, nil)

	for _, job := range []*jobmodel.ScheduledJob{check1, check2, bare, unrelated} {
		if len(job.SerializeAfter) != 0 {
			t.Errorf("%s should not be serialized, got %v", job.Key(), job.SerializeAfter)
		}
	}
}

func TestSerializeWriteResources_SourceReadersRunAfterTheSourceRewriter(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "one-run-checks-the-tree-it-leaves", "a-source-reader-runs-after-a-rewriter-of-its-run")
	lintFix := resourceJob("/p", "lint~format", nil, proj("sources", "source-fixes"), nil)
	build := resourceJob("/p", "build~compile", nil, nil, proj("sources"))
	test := resourceJob("/p", "test~test", nil, nil, proj("sources"))

	serializeWriteResources([]*jobmodel.ScheduledJob{lintFix, build, test}, nil, nil)

	for _, reader := range []*jobmodel.ScheduledJob{build, test} {
		if !reflect.DeepEqual(reader.SerializeAfter, []string{lintFix.Key()}) {
			t.Errorf("source reader %s should run after the rewriter, got %v", reader.Key(), reader.SerializeAfter)
		}
	}
	if len(lintFix.SerializeAfter) != 0 {
		t.Errorf("the rewriter should wait for no reader, got %v", lintFix.SerializeAfter)
	}
}

func TestSerializeWriteResources_SourceReadersRunAfterTheLastRewriter(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "one-run-checks-the-tree-it-leaves", "a-source-reader-runs-after-a-rewriter-of-its-run")
	format := resourceJob("/p", "lint~format", nil, proj("sources", "source-fixes"), nil)
	check := resourceJob("/p", "lint~check", []string{format.Key()}, proj("sources", "source-fixes"), nil)
	types := resourceJob("/p", "test~types", nil, nil, proj("sources"))

	serializeWriteResources([]*jobmodel.ScheduledJob{types, check, format}, nil, nil)

	if !containsStr(types.SerializeAfter, check.Key()) {
		t.Errorf("the reader should run after the last rewriter, got %v", types.SerializeAfter)
	}
	if len(format.SerializeAfter) != 0 || containsStr(check.SerializeAfter, types.Key()) {
		t.Errorf("no rewriter should wait for the reader: format=%v check=%v", format.SerializeAfter, check.SerializeAfter)
	}
	if err := ValidatePlanDAG([]*jobmodel.ScheduledJob{types, check, format}); err != nil {
		t.Fatalf("plan should stay acyclic: %v", err)
	}
}

func TestSerializeWriteResources_ASourceReaderARewriterDerivesFromRunsFirst(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "one-run-checks-the-tree-it-leaves", "a-source-reader-a-rewriter-waits-for-runs-before-it")
	generate := resourceJob("/p", "client-generate~generate", nil, nil, proj("sources"))
	format := resourceJob("/p", "lint~format", nil, proj("sources", "source-fixes"), nil)
	check := resourceJob("/p", "lint~check", []string{format.Key(), generate.Key()}, proj("sources", "source-fixes"), nil)
	types := resourceJob("/p", "test~types", nil, nil, proj("sources"))
	plan := []*jobmodel.ScheduledJob{generate, format, check, types}

	serializeWriteResources(plan, nil, nil)

	if !reflect.DeepEqual(generate.SerializeAfter, []string{format.Key()}) {
		t.Errorf("a reader the last rewriter waits for should run after the rewriters before it, got %v", generate.SerializeAfter)
	}
	if containsStr(format.SerializeAfter, generate.Key()) || containsStr(check.SerializeAfter, types.Key()) {
		t.Errorf("no rewriter should wait for a reader it does not derive from: format=%v check=%v", format.SerializeAfter, check.SerializeAfter)
	}
	if !containsStr(types.SerializeAfter, check.Key()) {
		t.Errorf("an independent reader should run after the last rewriter, got %v", types.SerializeAfter)
	}
	if err := ValidatePlanDAG(plan); err != nil {
		t.Fatalf("plan should stay acyclic: %v", err)
	}
}

// A writer of the sources that does not fix them in place, a publish that
// records its config or a sync of the code owners, keeps the order the run
// had before: its readers read the tree before it, and a reader is never
// ordered after it through a fixer that follows it.
func TestSerializeWriteResources_ASourceWriterThatDoesNotFixKeepsItsReadersFirst(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "one-run-checks-the-tree-it-leaves", "a-writer-that-does-not-fix-sources-keeps-its-readers-first")
	for _, name := range []string{"publish~cloud-publish-config", "validate-workspace~codeowners-sync"} {
		writer := resourceJob("/p", name, nil, proj("sources"), nil)
		test := resourceJob("/p", "test~test", nil, nil, proj("sources"))
		serializeWriteResources([]*jobmodel.ScheduledJob{writer, test}, nil, nil)
		if !reflect.DeepEqual(writer.SerializeAfter, []string{test.Key()}) || len(test.SerializeAfter) != 0 {
			t.Errorf("%s: the reader should run before the writer: writer=%v reader=%v", name, writer.SerializeAfter, test.SerializeAfter)
		}

		// The writer sorts before the fix: the reader stays before both.
		early := resourceJob("/p", "a~"+name, nil, proj("sources"), nil)
		fix := resourceJob("/p", "lint~check", nil, proj("sources", "source-fixes"), nil)
		reader := resourceJob("/p", "test~types", nil, nil, proj("sources"))
		plan := []*jobmodel.ScheduledJob{early, fix, reader}
		serializeWriteResources(plan, nil, nil)
		if len(reader.SerializeAfter) != 0 || !containsStr(early.SerializeAfter, reader.Key()) {
			t.Errorf("%s ahead of a fix: the reader should stay before both: writer=%v reader=%v", name, early.SerializeAfter, reader.SerializeAfter)
		}
		if err := ValidatePlanDAG(plan); err != nil {
			t.Fatalf("%s: plan should stay acyclic: %v", name, err)
		}

		// The fix sorts before the writer: the reader runs between them.
		fix = resourceJob("/p", "a~lint-check", nil, proj("sources", "source-fixes"), nil)
		late := resourceJob("/p", "z~"+name, nil, proj("sources"), nil)
		reader = resourceJob("/p", "test~types", nil, nil, proj("sources"))
		plan = []*jobmodel.ScheduledJob{fix, late, reader}
		serializeWriteResources(plan, nil, nil)
		if !reflect.DeepEqual(reader.SerializeAfter, []string{fix.Key()}) || !containsStr(late.SerializeAfter, reader.Key()) {
			t.Errorf("%s after a fix: the reader should run after the fix and before the writer: writer=%v reader=%v", name, late.SerializeAfter, reader.SerializeAfter)
		}
		if err := ValidatePlanDAG(plan); err != nil {
			t.Fatalf("%s: plan should stay acyclic: %v", name, err)
		}
	}
}

func TestSerializeWriteResources_OtherResourcesKeepTheirEpochZeroReaders(t *testing.T) {
	t.Parallel()
	writer := resourceJob("/p", "build~generate", nil, proj("gen"), nil)
	reader := resourceJob("/p", "lint~check", nil, nil, proj("gen"))

	serializeWriteResources([]*jobmodel.ScheduledJob{writer, reader}, nil, nil)

	if !reflect.DeepEqual(writer.SerializeAfter, []string{reader.Key()}) || len(reader.SerializeAfter) != 0 {
		t.Errorf("a reader of another resource should read the tree before its writer: writer=%v reader=%v", writer.SerializeAfter, reader.SerializeAfter)
	}
}

func TestSerializeWriteResources_WorkspaceScopeConflictsAcrossProjects(t *testing.T) {
	t.Parallel()
	a := resourceJob("/a", "publish~push", nil, wsRes("out"), nil)
	b := resourceJob("/b", "publish~push", nil, wsRes("out"), nil)

	serializeWriteResources([]*jobmodel.ScheduledJob{a, b}, nil, nil)

	// /a sorts before /b, so /b serializes after /a.
	if len(a.SerializeAfter) != 0 {
		t.Errorf("/a:publish~push should run first, got %v", a.SerializeAfter)
	}
	if !reflect.DeepEqual(b.SerializeAfter, []string{a.Key()}) {
		t.Errorf("/b:publish~push serializeAfter = %v, want [%s]", b.SerializeAfter, a.Key())
	}

	// The same ids at project scope must NOT conflict across projects.
	c := resourceJob("/a", "publish~push", nil, proj("out"), nil)
	d := resourceJob("/b", "publish~push", nil, proj("out"), nil)
	serializeWriteResources([]*jobmodel.ScheduledJob{c, d}, nil, nil)
	if len(c.SerializeAfter) != 0 || len(d.SerializeAfter) != 0 {
		t.Errorf("project-scoped resources must not conflict across projects: c=%v d=%v", c.SerializeAfter, d.SerializeAfter)
	}
}

func TestSerializeWriteResources_FollowsFunctionalOrderNoCycle(t *testing.T) {
	t.Parallel()
	// first must run before second functionally; both write the same resource.
	first := resourceJob("/p", "build~generate", nil, proj("gen"), nil)
	second := resourceJob("/p", "build~regen", []string{first.Key()}, proj("gen"), nil)

	serializeWriteResources([]*jobmodel.ScheduledJob{second, first}, nil, nil)

	// The serialize edge follows the functional order and is pruned as redundant.
	if len(second.SerializeAfter) != 0 {
		t.Errorf("redundant serialize edge should be pruned, got %v", second.SerializeAfter)
	}
	if len(first.SerializeAfter) != 0 {
		t.Errorf("first must not serialize after its own dependent, got %v", first.SerializeAfter)
	}
	if err := ValidatePlanDAG([]*jobmodel.ScheduledJob{first, second}); err != nil {
		t.Fatalf("plan with serialize edges must stay schedulable: %v", err)
	}
}

func TestSerializeWriteResources_ReadWriteSameJobIsWriter(t *testing.T) {
	t.Parallel()
	// describe both reads and writes the gen tree → treated as an exclusive writer.
	describe := resourceJob("/p", "build~describe", nil, proj("gen"), proj("gen"))
	generate := resourceJob("/p", "build~generate", nil, proj("gen"), nil)

	serializeWriteResources([]*jobmodel.ScheduledJob{describe, generate}, nil, nil)

	// build~describe sorts before build~generate; the second writer waits.
	if !reflect.DeepEqual(generate.SerializeAfter, []string{describe.Key()}) {
		t.Errorf("generate serializeAfter = %v, want [%s]", generate.SerializeAfter, describe.Key())
	}
	if len(describe.SerializeAfter) != 0 {
		t.Errorf("first writer should have no edges, got %v", describe.SerializeAfter)
	}
}

// TestSerializeWriteResources_PrecomputeIgnoresSerializeEdges verifies the
// plan-time cache key pass treats serialized-but-independent writers as
// independent — the successor's key does not fold in the predecessor's hash.
func TestSerializeWriteResources_PrecomputeIgnoresSerializeEdges(t *testing.T) {
	t.Parallel()
	wsp := makeExecutorTestWorkspace(t)

	a := cacheableJob("build~generate", "/proj", "proj", "proj")
	a.JobDef.Writes = proj("gen")
	b := cacheableJob("package~generate", "/proj", "proj", "proj")
	b.JobDef.Writes = proj("gen")

	plan := []*jobmodel.ScheduledJob{a, b}
	serializeWriteResources(plan, nil, nil)
	if len(b.SerializeAfter) == 0 {
		t.Fatal("expected package~generate to serialize after build~generate")
	}
	if len(b.DependsOn) != 0 {
		t.Fatalf("serialize edge must not appear in DependsOn: %v", b.DependsOn)
	}

	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(wsp.Root, ".putnami", "store")))
	keys, err := cachekey.PrecomputeKeys(wsp, plan, nil, nil, cache, cachekey.CacheBypass{})
	if err != nil {
		t.Fatalf("PrecomputeKeys: %v", err)
	}

	// b has no functional deps, so its key equals the standalone execution key.
	standalone := store.NewCacheManager(store.NewLocalStore(filepath.Join(wsp.Root, ".putnami", "store")))
	wantB, err := cachekey.ComputeJobCacheHash(wsp, b, nil, nil, standalone, nil)
	if err != nil {
		t.Fatalf("compute key b: %v", err)
	}
	if keys[b.Key()] != wantB {
		t.Errorf("serialized successor key = %s, want standalone %s", keys[b.Key()], wantB)
	}
}

// TestSerializeWriteResources_AnOrderedReaderJoinsTheBlockItRunsAfter pins the
// order-only edges the plan carries into this pass: a reader that derives from
// the first writer, and is ordered after the second, observes what the second
// wrote. It joins the second writer's block, so the second writer does not
// wait for it, and the plan keeps no cycle. Without the edge in ordered, the
// second writer would wait for a reader already ordered after it.
func TestSerializeWriteResources_AnOrderedReaderJoinsTheBlockItRunsAfter(t *testing.T) {
	t.Parallel()
	build := func() (generate, infra, reader *jobmodel.ScheduledJob, jobs []*jobmodel.ScheduledJob) {
		generate = resourceJob("/p", "build~generate", nil, proj("gen"), nil)
		infra = resourceJob("/p", "build~infra", []string{generate.Key()}, proj("gen"), nil)
		reader = resourceJob("/p", "clientgen~generate-go", []string{generate.Key()}, nil, proj("gen"))
		reader.SerializeAfter = []string{infra.Key()}
		return generate, infra, reader, []*jobmodel.ScheduledJob{generate, infra, reader}
	}

	_, infra, reader, jobs := build()
	serializeWriteResources(jobs, nil, map[string][]string{reader.Key(): {infra.Key()}})
	for _, key := range infra.SerializeAfter {
		if key == reader.Key() {
			t.Fatalf("%s waits for %s, which is ordered after it", infra.Key(), reader.Key())
		}
	}
	if err := ValidatePlanDAG(jobs); err != nil {
		t.Fatalf("plan with the ordered reader: %v", err)
	}

	_, infra, _, jobs = build()
	serializeWriteResources(jobs, nil, nil)
	if err := ValidatePlanDAG(jobs); err == nil {
		t.Fatalf("control: without the ordered edge the plan has no cycle; %s waits for %v", infra.Key(), infra.SerializeAfter)
	}
}
