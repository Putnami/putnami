package cachekey

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	distribution "go.putnami.dev/protocol/distribution"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/releaseset"
	"go.putnami.dev/tooling/cli/internal/store"
)

// cacheableJob builds a minimal cache-enabled job for a project.
func cacheableJob(name, projID, projName, projPath string, deps ...string) *jobmodel.ScheduledJob {
	const task = "cacheable"
	return &jobmodel.ScheduledJob{
		Project: &workspacemodel.Project{ID: projID, Name: projName, Path: projPath},
		Extension: &extensionmodel.ExtensionDescription{
			Name: "@test/ext",
			Tasks: map[string]extensionmodel.TaskDefinition{
				task: {Declares: &extensionmodel.TaskDeclaration{}},
			},
		},
		JobDef: &extensionmodel.JobDefinition{
			Name:          name,
			ExtensionName: "@test/ext",
			Cache:         true,
		},
		Step:      &extensionmodel.PipelineStep{Task: task},
		DependsOn: deps,
	}
}

// TestPrecomputeKeys_MatchesLazyLookup verifies the plan-time pass produces the
// exact same keys that the lazy per-job lookup computes during execution,
// including the upstream-hash fold for a dependent job.
func TestPrecomputeKeys_MatchesExecutionKey(t *testing.T) {
	t.Parallel()
	ws := makeExecutorTestWorkspace(t)
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))

	jobA := cacheableJob("a", "/proj", "proj", "proj")
	jobB := cacheableJob("b", "/test-proj", "test-proj", "test-proj", "/proj:a")

	keys, err := PrecomputeKeys(ws, []*jobmodel.ScheduledJob{jobB, jobA}, nil, nil, cache, CacheBypass{})
	if err != nil {
		t.Fatalf("PrecomputeKeys: %v", err)
	}
	if len(keys) != 2 {
		t.Fatalf("expected 2 keys, got %d", len(keys))
	}

	// Execution derives A without upstream keys, then folds A into B.
	lazyCache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	wantA, err := ComputeJobCacheHash(ws, jobA, nil, nil, lazyCache, nil)
	if err != nil {
		t.Fatalf("compute key A: %v", err)
	}
	wantB, err := ComputeJobCacheHash(ws, jobB, nil, nil, lazyCache, map[string]string{"/proj:a": wantA})
	if err != nil {
		t.Fatalf("compute key B: %v", err)
	}
	if keys["/proj:a"] != wantA {
		t.Errorf("key A = %s, want %s", keys["/proj:a"], wantA)
	}
	if keys["/test-proj:b"] != wantB {
		t.Errorf("key B = %s, want %s", keys["/test-proj:b"], wantB)
	}
}

func TestPrecomputeKeys_UpstreamChangePropagates(t *testing.T) {
	t.Parallel()
	ws := makeExecutorTestWorkspace(t)
	jobA := cacheableJob("a", "/proj", "proj", "proj")
	jobB := cacheableJob("b", "/test-proj", "test-proj", "test-proj", "/proj:a")
	planned := []*jobmodel.ScheduledJob{jobA, jobB}

	cache1 := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	keys1, err := PrecomputeKeys(ws, planned, nil, nil, cache1, CacheBypass{})
	if err != nil {
		t.Fatalf("PrecomputeKeys pass 1: %v", err)
	}

	if err := os.WriteFile(filepath.Join(ws.Root, "proj", "src.txt"), []byte("changed"), 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}

	cache2 := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	keys2, err := PrecomputeKeys(ws, planned, nil, nil, cache2, CacheBypass{})
	if err != nil {
		t.Fatalf("PrecomputeKeys pass 2: %v", err)
	}
	if keys1["/proj:a"] == keys2["/proj:a"] {
		t.Error("dependency key did not change after its source changed")
	}
	if keys1["/test-proj:b"] == keys2["/test-proj:b"] {
		t.Error("dependent key did not change after upstream source changed")
	}
}

func TestPrecomputeKeys_SkipsDisabledJobs(t *testing.T) {
	t.Parallel()
	ws := makeExecutorTestWorkspace(t)
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	jobA := cacheableJob("a", "/proj", "proj", "proj")
	jobA.JobDef.Cache = false
	jobB := cacheableJob("b", "/test-proj", "test-proj", "test-proj", "/proj:a")

	keys, err := PrecomputeKeys(ws, []*jobmodel.ScheduledJob{jobA, jobB}, nil, nil, cache, CacheBypass{})
	if err != nil {
		t.Fatalf("PrecomputeKeys: %v", err)
	}
	if _, ok := keys["/proj:a"]; ok {
		t.Error("expected disabled job A to be absent from key set")
	}
	if _, ok := keys["/test-proj:b"]; !ok {
		t.Error("expected cacheable job B to have a key")
	}

	// A contributes no key of its own, but B folds the key A would have
	// (KeylessIdentities).
	identityA, err := ComputeJobCacheHash(ws, jobA, nil, nil, cache, nil)
	if err != nil {
		t.Fatalf("compute identity A: %v", err)
	}
	wantB, err := ComputeJobCacheHash(ws, jobB, nil, nil, cache, map[string]string{"/proj:a": identityA})
	if err != nil {
		t.Fatalf("compute key B: %v", err)
	}
	if keys["/test-proj:b"] != wantB {
		t.Errorf("key B = %s, want %s (folding the identity of keyless A)", keys["/test-proj:b"], wantB)
	}
}

// A selection fingerprint folds the input selectors of the producer whose
// invocation-scoped resource a package job consumes: a listed file that is gone
// fails it, and the file's bytes move it.
func TestSelectionFingerprintsPropagateInvocationProducerSelectorInputs(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "library"), 0o755); err != nil {
		t.Fatal(err)
	}
	project := &workspacemodel.Project{
		ID: "/library", Name: "@putnami/library", Path: "library", Type: "library",
		Metadata: releaseSetProjectMetadata(t, "npm", "@putnami/library"),
	}
	ws := workspacemodel.NewWorkspace(root, &wsproto.Config{Name: "putnami"}, []*workspacemodel.Project{project})
	memberKey := releaseset.MemberKey("npm", "@putnami/library")
	members := map[string]*workspacemodel.Project{memberKey: project}
	producer := cacheableJob("prepare", project.ID, project.Name, project.Path)
	producer.Project = project
	producer.JobDef.Cache = false
	policy := &extensionmodel.TaskCachePolicy{Key: &extensionmodel.TaskCacheKey{Files: []string{"sel:build"}}}
	producer.JobDef.TaskCachePolicy = policy
	producer.Extension.Tasks["cacheable"] = extensionmodel.TaskDefinition{Cache: policy}
	packageJob := packageTaskFixture(project, "test-provider", "1.0.0", t.TempDir())
	planned := []*jobmodel.ScheduledJob{producer, packageJob}
	resolver := listingResolver(map[string][]string{"library": {"missing.sql"}})
	fingerprint := func() (string, error) {
		cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(root, ".putnami", "store")))
		cache.SetInputResolver(resolver)
		got, err := SelectionFingerprints(ws, planned, nil, cache, testProfiles(), memberRoute("test-provider", "npm"), members)
		return got[memberKey], err
	}

	withoutProducer, err := fingerprint()
	if err != nil || withoutProducer == "" {
		t.Fatalf("no invocation producer should yield a selection fingerprint: %q, %v", withoutProducer, err)
	}
	packageJob.InvocationProducer = producer
	packageJob.DependsOn = []string{producer.Key()}
	if got, err := fingerprint(); err == nil || got != "" || !strings.Contains(err.Error(), "missing.sql") {
		t.Fatalf("invalid invocation producer yielded selection fingerprint %q, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(root, "library", "missing.sql"), []byte("SELECT 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	withProducer, err := fingerprint()
	if err != nil || withProducer == "" || withProducer == withoutProducer {
		t.Fatalf("valid invocation producer selection fingerprint = %q (without producer %q), %v", withProducer, withoutProducer, err)
	}
	if len(resolver.primed) == 0 {
		t.Fatal("selection fingerprints asked for the producer's selector without priming it")
	}
}

func TestPrecomputeKeys_NoCacheDisablesAll(t *testing.T) {
	t.Parallel()
	ws := makeExecutorTestWorkspace(t)
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))

	jobA := cacheableJob("a", "/proj", "proj", "proj")
	jobB := cacheableJob("b", "/test-proj", "test-proj", "test-proj", "/proj:a")

	keys, err := PrecomputeKeys(ws, []*jobmodel.ScheduledJob{jobA, jobB}, nil, nil, cache, CacheBypass{All: true})
	if err != nil {
		t.Fatalf("PrecomputeKeys: %v", err)
	}
	if len(keys) != 0 {
		t.Errorf("expected no keys when NoCache is set, got %d", len(keys))
	}
}

func TestTopoSortJobs_Order(t *testing.T) {
	t.Parallel()
	jobA := cacheableJob("a", "/proj", "proj", "proj")
	jobB := cacheableJob("b", "/proj", "proj", "proj", "/proj:a")
	jobC := cacheableJob("c", "/proj", "proj", "proj", "/proj:b")

	order, err := topoSortJobs([]*jobmodel.ScheduledJob{jobC, jobB, jobA})
	if err != nil {
		t.Fatalf("topoSortJobs: %v", err)
	}

	pos := make(map[string]int, len(order))
	for i, job := range order {
		pos[job.Key()] = i
	}
	if !(pos["/proj:a"] < pos["/proj:b"] && pos["/proj:b"] < pos["/proj:c"]) {
		t.Errorf("dependency order violated: %v", pos)
	}
}

func TestTopoSortJobs_IgnoresExternalDeps(t *testing.T) {
	t.Parallel()
	// jobA depends on a key that is not in the planned set; it must still be
	// orderable rather than treated as blocked.
	jobA := cacheableJob("a", "/proj", "proj", "proj", "/other:x")

	order, err := topoSortJobs([]*jobmodel.ScheduledJob{jobA})
	if err != nil {
		t.Fatalf("topoSortJobs: %v", err)
	}
	if len(order) != 1 {
		t.Fatalf("expected 1 ordered job, got %d", len(order))
	}
}

func TestTopoSortJobs_DetectsCycle(t *testing.T) {
	t.Parallel()
	jobX := cacheableJob("x", "/proj", "proj", "proj", "/proj:y")
	jobY := cacheableJob("y", "/proj", "proj", "proj", "/proj:x")

	if _, err := topoSortJobs([]*jobmodel.ScheduledJob{jobX, jobY}); err == nil {
		t.Error("expected cycle detection error, got nil")
	}
}

// D13: the selection fingerprint IS the package task's execution key minus the
// embedded version.
//
// So it moves with everything that shapes the packaging recipe — here, the
// packager's installed implementation — and stays put for everything that only
// shapes THIS invocation: the channels it advances, whether it is a dry run,
// the version stamp being applied, and the release-set plan bound into the job
// (which is derived from these very fingerprints and would otherwise define
// them in terms of themselves). A packager build that differs only in its
// version is the same recipe.
func TestSelectionFingerprintChangesWithPackagerIdentity(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "release-set", "selection-fingerprint-follows-the-package-key")

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "library"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "library", "index.ts"), []byte("export const a = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	project := &workspacemodel.Project{
		ID: "/library", Name: "@putnami/library", Path: "library", Version: "1.0.0", Type: "library",
		Metadata: releaseSetProjectMetadata(t, "npm", "@putnami/library"),
	}
	ws := workspacemodel.NewWorkspace(root, &wsproto.Config{Name: "putnami"}, []*workspacemodel.Project{project})
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(root, ".putnami", "store")))

	packagerPath := t.TempDir()
	newPlan := func(version string) []*jobmodel.ScheduledJob {
		return []*jobmodel.ScheduledJob{packageTaskFixture(project, "test-provider", version, packagerPath)}
	}
	memberKey := releaseset.MemberKey("npm", "@putnami/library")
	members := map[string]*workspacemodel.Project{memberKey: project}

	fingerprint := func(planned []*jobmodel.ScheduledJob, params map[string]any, versionInfo *JobContextVersion) string {
		t.Helper()
		got, err := SelectionFingerprints(ws, planned, params, cache, testProfiles(), memberRoute("test-provider", "npm"), members)
		if err != nil {
			t.Fatalf("SelectionFingerprints: %v", err)
		}
		if got[memberKey] == "" {
			t.Fatalf("no fingerprint for %s in %v", memberKey, got)
		}
		return got[memberKey]
	}

	base := fingerprint(newPlan("1.0.0"), map[string]any{"channel": "canary"}, nil)

	for name, params := range map[string]map[string]any{
		"another channel": {"channel": "next"},
		"a dry run":       {"channel": "canary", "dry-run": true},
		"no flags at all": nil,
	} {
		if got := fingerprint(newPlan("1.0.0"), params, nil); got != base {
			t.Fatalf("%s moved the selection fingerprint: %s != %s", name, got, base)
		}
	}

	// The version stamp is what the EXECUTION key carries and the selection key
	// does not: a re-run at a new stamp must not republish an unchanged member.
	stamped := fingerprint(newPlan("1.0.0"), map[string]any{"channel": "canary"}, &JobContextVersion{Base: "1.0.0", Full: "1.0.0-r42", Suffix: "r42"})
	if stamped != base {
		t.Fatalf("the version stamp moved the selection fingerprint: %s != %s", stamped, base)
	}

	// The bound release-set plan is derived FROM these fingerprints.
	withPlan := newPlan("1.0.0")
	withPlan[0].JobDef.BoundParams = extensionmodel.ParamMap{
		releaseset.ContextParamName: &releaseset.Plan{
			ProtocolVersion: distribution.ProtocolVersion, Namespace: "putnami", Channels: []string{"canary"},
		},
	}
	if got := fingerprint(withPlan, map[string]any{"channel": "canary"}, nil); got != base {
		t.Fatalf("the bound release-set plan moved the selection fingerprint: %s != %s", got, base)
	}

	// A packager build that differs from this one in its version alone is the
	// same packaging recipe, so it republishes nothing. The packaging recipe's
	// own identity DOES move it — the failure a tree hash never saw: a packager
	// upgrade, a new installed implementation, republishes every member it
	// packages.
	upgradedPath := t.TempDir()
	writeTestFile(t, filepath.Join(upgradedPath, "compiled", "packager"), "upgraded packager")
	for _, packager := range []struct {
		name      string
		plan      []*jobmodel.ScheduledJob
		republish bool
	}{
		{"a version-only packager build", newPlan("2.0.0"), false},
		{"a packager upgrade", []*jobmodel.ScheduledJob{packageTaskFixture(project, "test-provider", "2.0.0", upgradedPath)}, true},
	} {
		got := fingerprint(packager.plan, map[string]any{"channel": "canary"}, nil)
		if moved := got != base; moved != packager.republish {
			t.Fatalf("%s: selection fingerprint %s (base %s), want moved = %v", packager.name, got, base, packager.republish)
		}
	}

	// A source edit moves it too, through the same declared file inputs.
	if err := os.WriteFile(filepath.Join(root, "library", "index.ts"), []byte("export const a = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	edited := store.NewCacheManager(store.NewLocalStore(filepath.Join(root, ".putnami", "store")))
	got, err := SelectionFingerprints(ws, newPlan("1.0.0"), map[string]any{"channel": "canary"}, edited, testProfiles(), memberRoute("test-provider", "npm"), members)
	if err != nil {
		t.Fatal(err)
	}
	if got[memberKey] == base {
		t.Fatalf("a source edit left the selection fingerprint at %s", base)
	}
}

// Each member names the exact package step that produces it. Plan order may
// never decide which recipe a member records: one project can expose several
// independently selected artifacts, including several in one ecosystem.
func TestSelectionFingerprintsFollowEachMembersDeclaredPackageStep(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "library"), 0o755); err != nil {
		t.Fatal(err)
	}
	project := &workspacemodel.Project{
		ID: "/library", Name: "@putnami/library", Path: "library", Type: "library",
		Metadata: releaseSetProjectMembers(t,
			releaseset.MemberDeclaration{Ecosystem: "npm", Coordinate: "@putnami/a", PackageStep: "npm-a", PublishStep: "npm-a"},
			releaseset.MemberDeclaration{Ecosystem: "npm", Coordinate: "@putnami/b", PackageStep: "npm-b", PublishStep: "npm-b"},
		),
	}
	ws := workspacemodel.NewWorkspace(root, &wsproto.Config{Name: "putnami"}, []*workspacemodel.Project{project})
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(root, ".putnami", "store")))
	members := map[string]*workspacemodel.Project{
		releaseset.MemberKey("npm", "@putnami/a"): project,
		releaseset.MemberKey("npm", "@putnami/b"): project,
	}
	stepA := packageTaskFixtureFor(project, "test-provider", "1.0.0", t.TempDir(), "npm-a")
	stepB := packageTaskFixtureFor(project, "test-provider", "1.0.0", t.TempDir(), "npm-b")

	forward, err := SelectionFingerprints(ws, []*jobmodel.ScheduledJob{stepA, stepB}, nil, cache, testProfiles(), memberRoute("test-provider", "npm-a", "npm-b"), members)
	if err != nil {
		t.Fatal(err)
	}
	reversed, err := SelectionFingerprints(ws, []*jobmodel.ScheduledJob{stepB, stepA}, nil, cache, testProfiles(), memberRoute("test-provider", "npm-a", "npm-b"), members)
	if err != nil {
		t.Fatal(err)
	}
	keyA := releaseset.MemberKey("npm", "@putnami/a")
	keyB := releaseset.MemberKey("npm", "@putnami/b")
	if forward[keyA] == "" || forward[keyB] == "" || forward[keyA] == forward[keyB] {
		t.Fatalf("fingerprints = %v, want one non-empty identity per package step", forward)
	}
	if forward[keyA] != reversed[keyA] || forward[keyB] != reversed[keyB] {
		t.Fatalf("plan order changed member routing: forward=%v reversed=%v", forward, reversed)
	}
}

// A member whose package task the run did not plan cannot be keyed, and the
// error names the project rather than producing a silent zero.
func TestSelectionFingerprintsRequireThePackageTaskOfTheDeclaringPublisher(t *testing.T) {
	root := t.TempDir()
	project := &workspacemodel.Project{
		ID: "/library", Name: "@putnami/library", Path: "library", Type: "library",
		Metadata: releaseSetProjectMetadata(t, "npm", "@putnami/library"),
	}
	ws := workspacemodel.NewWorkspace(root, &wsproto.Config{Name: "putnami"}, []*workspacemodel.Project{project})
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(root, ".putnami", "store")))
	members := map[string]*workspacemodel.Project{releaseset.MemberKey("npm", "@putnami/library"): project}

	// A package task owned by the profile owner is not automatically this
	// member's packager: the metadata envelope names the actual publisher.
	foreign := packageTaskFixture(project, "go-owner", "1.0.0", t.TempDir())
	_, err := SelectionFingerprints(ws, []*jobmodel.ScheduledJob{foreign}, nil, cache, testProfiles(), memberRoute("test-provider", "npm"), members)
	if err == nil || !strings.Contains(err.Error(), `"test-provider"`) || !strings.Contains(err.Error(), "/library") {
		t.Fatalf("error = %v, want it to name the declaring publisher and the project", err)
	}
}

func TestSelectionFingerprintsUseTheDeclaredPackagePublisher(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "release-set", "distinct-package-provider-fingerprint-follows-real-package-key")
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "library"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "library", "main.go"), []byte("package library\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	project := &workspacemodel.Project{
		ID: "/library", Name: "putnami/cloud", Path: "library", Type: "library",
		Metadata: releaseSetProjectMembers(t, releaseset.MemberDeclaration{
			Ecosystem: "npm", Coordinate: "@putnami/library",
			PackagePublisher: "go-packager", PackageStep: "archive", PublishStep: "archive",
		}),
	}
	ws := workspacemodel.NewWorkspace(root, &wsproto.Config{Name: "putnami"}, []*workspacemodel.Project{project})
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(root, ".putnami", "store")))
	members := map[string]*workspacemodel.Project{releaseset.MemberKey("npm", "@putnami/library"): project}
	packageJob := packageTaskFixtureFor(project, "go-packager", "1.0.0", t.TempDir(), "archive")
	goPackagerRoute := append(memberRoute("test-provider"), memberRoute("go-packager", "archive")...)

	got, err := SelectionFingerprints(ws, []*jobmodel.ScheduledJob{packageJob}, nil, cache, testProfiles(), goPackagerRoute, members)
	if err != nil {
		t.Fatal(err)
	}
	memberKey := releaseset.MemberKey("npm", "@putnami/library")
	base := got[memberKey]
	if base == "" {
		t.Fatalf("fingerprints = %v, want the distinct package provider's task identity", got)
	}
	// An upgrade installs another implementation of the package provider.
	upgradedPath := t.TempDir()
	writeTestFile(t, filepath.Join(upgradedPath, "compiled", "packager"), "upgraded packager")
	upgraded := packageTaskFixtureFor(project, "go-packager", "2.0.0", upgradedPath, "archive")
	got, err = SelectionFingerprints(ws, []*jobmodel.ScheduledJob{upgraded}, nil, cache, testProfiles(), goPackagerRoute, members)
	if err != nil {
		t.Fatal(err)
	}
	if got[memberKey] == base {
		t.Fatalf("package provider upgrade left the routed fingerprint at %s", base)
	}
	if err := os.WriteFile(filepath.Join(root, "library", "main.go"), []byte("package library\n\nconst Version = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	edited := store.NewCacheManager(store.NewLocalStore(filepath.Join(root, ".putnami", "edited-store")))
	got, err = SelectionFingerprints(ws, []*jobmodel.ScheduledJob{packageJob}, nil, edited, testProfiles(), goPackagerRoute, members)
	if err != nil {
		t.Fatal(err)
	}
	if got[memberKey] == base {
		t.Fatalf("source edit left the routed fingerprint at %s", base)
	}

	foreign := packageTaskFixtureFor(project, "test-provider", "1.0.0", t.TempDir(), "archive")
	_, err = SelectionFingerprints(ws, []*jobmodel.ScheduledJob{foreign}, nil, cache, testProfiles(), goPackagerRoute, members)
	if err == nil || !strings.Contains(err.Error(), `"go-packager"`) {
		t.Fatalf("wrong package publisher error = %v", err)
	}
}

// The package job of a member is the one its publisher's publish command runs
// first with the injectPublishChannels trait and the member's package step,
// whatever the command's name. A command outside that route never keys the
// member, and two candidates are refused rather than chosen between.
func TestSelectionFingerprintsFindTheMemberPackageJobByItsDeclaredRoute(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "publish-channels", "a-member-package-job-is-found-by-its-declared-route")
	root := t.TempDir()
	project := &workspacemodel.Project{
		ID: "/library", Name: "@putnami/library", Path: "library", Type: "library",
		Metadata: releaseSetProjectMetadata(t, "npm", "@putnami/library"),
	}
	ws := workspacemodel.NewWorkspace(root, &wsproto.Config{Name: "putnami"}, []*workspacemodel.Project{project})
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(root, ".putnami", "store")))
	members := map[string]*workspacemodel.Project{releaseset.MemberKey("npm", "@putnami/library"): project}
	step := []extensionmodel.PipelineStep{{ID: "npm"}}
	inject := extensionmodel.CommandTraits{InjectPublishChannels: true}
	route := func(publishRunsFirst ...string) []*extensionmodel.ExtensionDescription {
		return []*extensionmodel.ExtensionDescription{{Name: "test-provider", Jobs: map[string]*extensionmodel.JobDefinition{
			"build":   {Name: "build", PipelineSteps: step},
			"bundle":  {Name: "bundle", Traits: inject, PipelineSteps: step},
			"check":   {Name: "check", Traits: inject, PipelineSteps: step},
			"publish": {Name: "publish", CommandDependsOn: publishRunsFirst, Traits: extensionmodel.CommandTraits{SideEffects: extensionmodel.SideEffectsRegistry}},
		}}}
	}
	planned := make([]*jobmodel.ScheduledJob, 0, 3)
	for _, command := range []string{"build", "bundle", "check"} {
		path := t.TempDir()
		writeTestFile(t, filepath.Join(path, "compiled", "packager"), command)
		job := packageTaskFixture(project, "test-provider", "1.0.0", path)
		job.JobDef.Name, job.JobDef.CommandName = command+"~npm", command
		planned = append(planned, job)
	}
	bundleKey, err := ComputeJobCacheHashWith(ws, planned[1], nil, nil, cache, map[string]string{}, true)
	if err != nil {
		t.Fatal(err)
	}

	got, err := SelectionFingerprints(ws, planned, nil, cache, testProfiles(), route("build", "bundle"), members)
	if err != nil {
		t.Fatal(err)
	}
	if want := releaseset.SelectionFingerprint(bundleKey); got[releaseset.MemberKey("npm", "@putnami/library")] != want {
		t.Fatalf("fingerprints = %v, want the bundle job's selection fingerprint %s", got, want)
	}
	_, err = SelectionFingerprints(ws, planned, nil, cache, testProfiles(), route("build", "bundle", "check"), members)
	if err == nil || !strings.Contains(err.Error(), "has no package command") {
		t.Fatalf("two declared package routes: error = %v, want the member refused", err)
	}
}

// memberRoute declares the extension a member resolves its package command
// from (extension.MemberPackageCommand): its publish runs package first, and
// its package carries the injectPublishChannels trait and runs steps.
func memberRoute(name string, steps ...string) []*extensionmodel.ExtensionDescription {
	pipeline := make([]extensionmodel.PipelineStep, 0, len(steps))
	for _, step := range steps {
		pipeline = append(pipeline, extensionmodel.PipelineStep{ID: step})
	}
	return []*extensionmodel.ExtensionDescription{{Name: name, Jobs: map[string]*extensionmodel.JobDefinition{
		"package": {Name: "package", Traits: extensionmodel.CommandTraits{InjectPublishChannels: true}, PipelineSteps: pipeline},
		"publish": {Name: "publish", CommandDependsOn: []string{"package"}, Traits: extensionmodel.CommandTraits{SideEffects: extensionmodel.SideEffectsRegistry}},
	}}}
}

// packageTaskFixture is shaped like the real npm/go packagers: it has a stable
// task identity but is deliberately not cache-restorable because its package
// command also owns a shared metadata merge point. Selection must still be
// able to fingerprint it.
func packageTaskFixture(project *workspacemodel.Project, owner, version, path string) *jobmodel.ScheduledJob {
	return packageTaskFixtureFor(project, owner, version, path, "npm")
}

func packageTaskFixtureFor(project *workspacemodel.Project, owner, version, path, task string) *jobmodel.ScheduledJob {
	description := &extensionmodel.ExtensionDescription{
		Name: owner, Version: version, Path: path,
		Tasks: map[string]extensionmodel.TaskDefinition{task: {Declares: &extensionmodel.TaskDeclaration{
			Outputs: map[string]extensionmodel.DeclaredOutput{task: {
				Kind: extensionmodel.OutputKindDirectory,
				Root: extensionmodel.OutputRootCommandOutput,
				Path: task,
			}},
		}}},
	}
	return &jobmodel.ScheduledJob{
		Project:   project,
		Extension: description,
		Step:      &extensionmodel.PipelineStep{Task: task},
		JobDef: &extensionmodel.JobDefinition{
			Name: "package~" + task, CommandName: "package", ExtensionName: owner, Cache: true,
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{
				Key: &extensionmodel.TaskCacheKey{Params: []string{"channel", "dry-run"}},
			},
		},
	}
}

// writeFormatOneEntry writes the format-1 entry an older CLI leaves at hash in
// the store rooted at storeRoot: meta.json and result.json under the raw
// address.
func writeFormatOneEntry(t *testing.T, storeRoot, hash string) {
	t.Helper()
	blob := filepath.Join(storeRoot, "blobs", hash[:2], hash)
	if err := os.MkdirAll(blob, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := `{"hash":"` + hash + `","createdAt":"2026-01-01T00:00:00Z","task":"build"}`
	if err := os.WriteFile(filepath.Join(blob, "meta.json"), []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blob, "result.json"), []byte(`{"status":"success"}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

// CacheEntryPresent answers for the entry the scheduler would consume. The
// scheduler reuses only task-owned entries, and only for a job whose task
// declares its outputs, so a format-1 entry at the key reads as absent for a
// declared job and for an undeclared one alike.
func TestCacheEntryPresentNeverReportsAFormatOneEntry(t *testing.T) {
	t.Parallel()
	storeRoot := t.TempDir()
	cm := store.NewCacheManager(store.NewLocalStore(storeRoot))
	hash := strings.Repeat("ab", 32)
	writeFormatOneEntry(t, storeRoot, hash)

	declared := cacheableJob("build", "/proj", "proj", "proj")
	undeclared := cacheableJob("build", "/proj", "proj", "proj")
	undeclared.Extension.Tasks = map[string]extensionmodel.TaskDefinition{"cacheable": {}}
	if jobmodel.CanUseCache(undeclared) {
		t.Fatal("the undeclared fixture job can use the cache")
	}

	for name, job := range map[string]*jobmodel.ScheduledJob{"declared": declared, "undeclared": undeclared} {
		present, err := CacheEntryPresent(cm, job, hash)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if present {
			t.Errorf("%s job: a format-1 entry reads as present, but the scheduler never reuses it", name)
		}
	}

	// Positive control: the task-owned entry of the same key is present, so the
	// absence above comes from the entry's format.
	if _, err := cm.IngestTaskEntry(t.TempDir(), store.TaskEntrySpec{
		Key: hash, Result: &store.EntryResult{Status: "success"},
	}); err != nil {
		t.Fatalf("IngestTaskEntry: %v", err)
	}
	if present, err := CacheEntryPresent(cm, declared, hash); err != nil || !present {
		t.Fatalf("CacheEntryPresent(task-owned entry) = %v, %v; want present", present, err)
	}
}
