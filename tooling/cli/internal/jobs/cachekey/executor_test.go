package cachekey

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	protocoljob "go.putnami.dev/protocol/job"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/machineprobe"
	"go.putnami.dev/tooling/cli/internal/repotest"
	"go.putnami.dev/tooling/cli/internal/store"
)

// declareCacheTestTask gives a cache-key fixture the same task-owned contract
// a planned cacheable job has. Key tests must not accidentally exercise a v2
// job, because the scheduler deliberately never looks up entries for one.
func declareCacheTestTask(job *jobmodel.ScheduledJob, task string) *jobmodel.ScheduledJob {
	if job.Extension.Tasks == nil {
		job.Extension.Tasks = make(map[string]extensionmodel.TaskDefinition)
	}
	job.Extension.Tasks[task] = extensionmodel.TaskDefinition{Declares: &extensionmodel.TaskDeclaration{}}
	job.Step = &extensionmodel.PipelineStep{Task: task}
	return job
}

func TestIsCacheEnabled(t *testing.T) {
	falseVal := false
	trueVal := true
	declared := &extensionmodel.TaskDeclaration{}

	tests := []struct {
		name     string
		job      *jobmodel.ScheduledJob
		noCache  bool
		expected bool
	}{
		{name: "cache enabled by default", job: declaredJob("build~test", "test", declared), expected: true},
		{name: "no-cache config disables", job: declaredJob("build~test", "test", declared), noCache: true, expected: false},
		{name: "missing declaration cannot be cached", job: declaredJob("build~test", "test", nil), expected: false},
		// A declared package step is cacheable like any other. The command
		// name decides nothing; the declaration does.
		{name: "declared package step can be cached", job: declaredJob("package~owned", "owned", declared), expected: true},
		{name: "task cache policy disabled", job: func() *jobmodel.ScheduledJob {
			job := declaredJob("build~test", "test", declared)
			job.JobDef.TaskCachePolicy = &extensionmodel.TaskCachePolicy{Enabled: &falseVal}
			return job
		}(), expected: false},
		{name: "step cache override disabled", job: func() *jobmodel.ScheduledJob {
			job := declaredJob("build~test", "test", declared)
			job.Step.Cache = &extensionmodel.StepCacheOverride{Enabled: &falseVal}
			return job
		}(), expected: false},
		{name: "step cache override enabled", job: func() *jobmodel.ScheduledJob {
			job := declaredJob("build~test", "test", declared)
			job.Step.Cache = &extensionmodel.StepCacheOverride{Enabled: &trueVal}
			return job
		}(), expected: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsCacheEnabled(tt.job, CacheBypass{All: tt.noCache}); got != tt.expected {
				t.Errorf("IsCacheEnabled() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestTaskReadsVersionVar(t *testing.T) {
	mk := func(params []string, withKey bool) *jobmodel.ScheduledJob {
		jd := &extensionmodel.JobDefinition{}
		if withKey {
			jd.TaskCachePolicy = &extensionmodel.TaskCachePolicy{Key: &extensionmodel.TaskCacheKey{Params: params}}
		}
		return &jobmodel.ScheduledJob{JobDef: jd}
	}
	tests := []struct {
		name string
		job  *jobmodel.ScheduledJob
		want bool
	}{
		{"reads version-var", mk([]string{"target", "version-var"}, true), true},
		{"reads camelCase versionVar", mk([]string{"versionVar"}, true), true},
		{"no version param", mk([]string{"target", "ldflags"}, true), false},
		{"nil key", mk(nil, false), false},
		{"nil jobdef", &jobmodel.ScheduledJob{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := taskReadsVersionVar(tt.job); got != tt.want {
				t.Errorf("taskReadsVersionVar() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCacheKeyHashesOnlyDeclaredTaskParams(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	job := &jobmodel.ScheduledJob{
		Project: &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj"},
		Extension: &extensionmodel.ExtensionDescription{
			Name: "@test/ext",
			Path: t.TempDir(),
		},
		JobDef: &extensionmodel.JobDefinition{
			Name:          "build~cross-compile",
			CommandName:   "build",
			ExtensionName: "@test/ext",
			Cache:         true,
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &extensionmodel.TaskCacheKey{
				Params: []string{"target"},
			}},
		},
	}
	declareCacheTestTask(job, "cross-compile")

	hashFor := func(params map[string]any) string {
		t.Helper()
		hash, err := ComputeJobCacheHash(ws, job, params, nil, cache, nil)
		if err != nil {
			t.Fatalf("compute task cache key: %v", err)
		}
		return hash
	}

	plain := hashFor(map[string]any{"target": "linux/amd64"})
	fromPublish := hashFor(map[string]any{"target": "linux/amd64", "channel": "latest"})
	if plain != fromPublish {
		t.Fatal("undeclared parent-command parameter changed the task cache key")
	}
	if plain == hashFor(map[string]any{"target": "darwin/arm64", "channel": "latest"}) {
		t.Fatal("declared task parameter did not change the task cache key")
	}
}

func TestCacheKeyHashesLiteralStepBindings(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	job := &jobmodel.ScheduledJob{
		Project: &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj"},
		Extension: &extensionmodel.ExtensionDescription{
			Name: "@test/ext",
			Path: t.TempDir(),
		},
		JobDef: &extensionmodel.JobDefinition{
			Name:          "test~generate",
			CommandName:   "test",
			ExtensionName: "@test/ext",
			Cache:         true,
			// Empty Params models a `from: task` or legacy input. The literal
			// binding itself still has to become cache-key material.
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &extensionmodel.TaskCacheKey{}},
			BoundParams:     map[string]any{"mode": "test", "nullable": nil, "foo-bar": "kebab", "fooBar": "camel"},
		},
	}
	declareCacheTestTask(job, "generate")

	resolved := taskCacheParams(ws, job, map[string]any{"mode": "cli"})
	if got := resolved["mode"]; got != "test" {
		t.Fatalf("cache params mode = %#v, want bound value test", got)
	}
	if got, present := resolved["nullable"]; !present || got != nil {
		t.Fatalf("cache params nullable = (%#v, %v), want explicit nil", got, present)
	}
	if got := resolved["fooBar"]; got != "camel" {
		t.Fatalf("cache params fooBar = %#v, want exact bound value camel", got)
	}

	hashFor := func(mode string) string {
		t.Helper()
		job.JobDef.BoundParams["mode"] = mode
		hash, err := ComputeJobCacheHash(ws, job, map[string]any{"mode": "cli"}, nil, cache, nil)
		if err != nil {
			t.Fatalf("compute task cache key: %v", err)
		}
		return hash
	}
	testHash := hashFor("test")
	for i := 0; i < 128; i++ {
		if got := hashFor("test"); got != testHash {
			t.Fatalf("iteration %d: identical alias bindings produced cache hash %q, want %q", i, got, testHash)
		}
	}
	if testHash == hashFor("serve") {
		t.Fatal("different literal step bindings produced the same cache key")
	}
}

func TestCacheKeyHashesOwningCommandFlagsWhenTaskContractIsIncomplete(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	job := &jobmodel.ScheduledJob{
		Project: &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj"},
		Extension: &extensionmodel.ExtensionDescription{
			Name: "@test/ext",
			Path: t.TempDir(),
			Jobs: map[string]*extensionmodel.JobDefinition{
				"test": {Flags: map[string]extensionmodel.FlagDefinition{"race": {Type: "boolean"}}},
			},
		},
		JobDef: &extensionmodel.JobDefinition{
			Name:          "test~test",
			CommandName:   "test",
			ExtensionName: "@test/ext",
			Cache:         true,
			// Models an older task contract that omitted a runtime-consumed flag.
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &extensionmodel.TaskCacheKey{
				Params: []string{"entrypoint"},
			}},
		},
	}
	declareCacheTestTask(job, "test-exec")

	hashFor := func(race bool, channel string) string {
		t.Helper()
		params := make(map[string]any)
		if race {
			params["race"] = true
		}
		if channel != "" {
			params["channel"] = channel
		}
		hash, err := ComputeJobCacheHash(ws, job, params, nil, cache, nil)
		if err != nil {
			t.Fatalf("compute task cache key: %v", err)
		}
		return hash
	}

	plain := hashFor(false, "")
	if plain == hashFor(true, "") {
		t.Fatal("runtime-consumed owning-command flag did not change the task cache key")
	}
	if plain != hashFor(false, "latest") {
		t.Fatal("unrelated parent-command flag changed the task cache key")
	}
}

func TestCacheTaskNameUsesManifestTaskName(t *testing.T) {
	job := &jobmodel.ScheduledJob{JobDef: &extensionmodel.JobDefinition{Name: "lint-format"}}
	if got := CacheTaskName(job); got != "lint-format" {
		t.Fatalf("cache task name = %q, want lint-format", got)
	}
	sourceRewriter := declaredJob(
		"lint-format", "fix", &extensionmodel.TaskDeclaration{MutatesSources: true})
	if got := CacheTaskName(sourceRewriter); got != "lint-format@source-clean-v2" {
		t.Fatalf("source-rewriter cache task name = %q, want versioned clean-only identity", got)
	}
}

// The real Go test task must move its cache key when either workspace module
// file changes. This is the cache half of root-file impacted selection: merely
// scheduling the project is unsafe if an entry from the previous workspace
// graph can still be restored.
func TestGoWorkspaceModuleFilesMoveRealTaskCacheKey(t *testing.T) {
	repotest.Require(t)
	repoRoot := findJobsRepoRoot(t)
	goExtension := extension.LoadExtensionFromDir(filepath.Join(repoRoot, "go", "extension"), "/go/extension")
	if goExtension == nil {
		t.Fatal("load real Go extension manifest")
	}
	// The test exercises manifest inputs, not mutable-runtime identity.
	goExtension.LocalSource = false
	pinInstalledTree(t, goExtension)
	task, ok := goExtension.Tasks["test-exec"]
	if !ok {
		t.Fatal("real Go manifest has no test-exec task")
	}
	derived := extensionmodel.DeriveTaskCacheKey(task.Inputs)

	fixture := makeExecutorTestWorkspace(t)
	project := &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj"}
	ws := workspacemodel.NewWorkspace(fixture.Root, &wsproto.Config{}, []*workspacemodel.Project{project})
	writeTestFile(t, filepath.Join(ws.Root, "proj", "go.mod"), "module example.com/proj\n\ngo 1.26\n")
	writeTestFile(t, filepath.Join(ws.Root, "proj", "main.go"), "package main\nfunc main() {}\n")
	workPath := filepath.Join(ws.Root, "go.work")
	sumPath := filepath.Join(ws.Root, "go.work.sum")
	writeTestFile(t, workPath, "go 1.26\n\nuse ./proj\n")
	writeTestFile(t, sumPath, "example.com/dependency v1.0.0 h1:first\n")

	job := &jobmodel.ScheduledJob{
		Project:   project,
		Extension: goExtension,
		Step:      &extensionmodel.PipelineStep{Task: "test-exec"},
		JobDef: &extensionmodel.JobDefinition{
			Name: "test~test", CommandName: "test", ExtensionName: goExtension.Name, Cache: true,
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &derived},
		},
	}
	hashFor := func() string {
		t.Helper()
		cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
		// The Go extension's answer for go-embed:test lists no file here.
		cache.SetInputResolver(listingResolver(nil))
		hash, err := ComputeJobCacheHash(ws, job, nil, nil, cache, nil)
		if err != nil {
			t.Fatalf("compute Go test cache key: %v", err)
		}
		return hash
	}

	baseline := hashFor()
	writeTestFile(t, workPath, "go 1.26\n\nuse (\n\t./proj\n)\n")
	if changed := hashFor(); changed == baseline {
		t.Fatal("go.work content changed without moving the real Go test task cache key")
	}
	writeTestFile(t, workPath, "go 1.26\n\nuse ./proj\n")
	writeTestFile(t, sumPath, "example.com/dependency v1.0.0 h1:second\n")
	if changed := hashFor(); changed == baseline {
		t.Fatal("go.work.sum content changed without moving the real Go test task cache key")
	}
}

// TestCacheKeyVariesWithDeclaredPlatformSelection locks the cache-identity half
// of nature+intent-scoped builds.
//
// Ordinary `build` compiles for the host and reaches a wider platform set only
// when a project declares `platforms` (or passes `--target`). That request
// decides the BYTES the compile produces, so it has to reach the cache key. It
// does so as an ordinary plan-time parameter: the task declares
// `inputs.platforms.from = "params"`, DeriveTaskCacheKey lifts the name into
// Key.Params, and taskCacheParams resolves it through the same
// config→options→flags merge every other parameter uses.
//
// The failure this forbids is the one the analyst flagged: a task that read the
// platform set for itself at execution time (opening putnami.json the way
// platform.ReadGoEntrypoint does) would change what it builds without changing
// where it is stored, and the entry built for one platform set would be served
// as the answer for another. The control task — one that declares no platforms
// input — must NOT move, so the signal cannot over-invalidate lint or test.
func TestCacheKeyVariesWithDeclaredPlatformSelection(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)
	cm := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))

	// The fixtures are real putnami.json bodies, decoded the way the workspace
	// loader decodes them. The contract under test is what a USER writes in a
	// project's config file, so a hand-built Go map that merely resembles that
	// file would pin the resemblance instead of the contract.
	const (
		noPlatforms = `{}`
		twoDeclared = `{"options":{"@putnami/go":{"platforms":["linux/amd64","darwin/arm64"]}}}`
		oneDeclared = `{"options":{"@putnami/go":{"platforms":["linux/amd64"]}}}`
	)
	projectWith := func(configJSON string) *workspacemodel.Project {
		t.Helper()
		config := &wsproto.ProjectConfig{}
		if err := json.Unmarshal([]byte(configJSON), config); err != nil {
			t.Fatalf("decode project config fixture: %v", err)
		}
		return &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj", Config: config}
	}
	mkJob := func(project *workspacemodel.Project, task string, params []string) *jobmodel.ScheduledJob {
		job := &jobmodel.ScheduledJob{
			Project:   project,
			Extension: &extensionmodel.ExtensionDescription{Name: "@putnami/go", Path: t.TempDir()},
			JobDef: &extensionmodel.JobDefinition{
				Name: "build~compile", CommandName: "build", ExtensionName: "@putnami/go", Cache: true,
				TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &extensionmodel.TaskCacheKey{Params: params}},
			},
		}
		return declareCacheTestTask(job, task)
	}
	hashFor := func(job *jobmodel.ScheduledJob) string {
		t.Helper()
		hash, err := ComputeJobCacheHash(ws, job, nil, nil, cm, nil)
		if err != nil {
			t.Fatalf("compute task cache key: %v", err)
		}
		return hash
	}

	// The declared platform inputs of build-compile.
	compileParams := []string{"platforms", "target"}

	hostOnly := hashFor(mkJob(projectWith(noPlatforms), "build-compile", compileParams))
	twoPlatforms := hashFor(mkJob(projectWith(twoDeclared), "build-compile", compileParams))
	onePlatform := hashFor(mkJob(projectWith(oneDeclared), "build-compile", compileParams))

	if hostOnly == twoPlatforms {
		t.Error("declaring `platforms` did not move the compile cache key; a host-only entry would be served " +
			"as the answer for a cross-compiled build")
	}
	if onePlatform == twoPlatforms {
		t.Error("changing the `platforms` set did not move the compile cache key; two different platform sets " +
			"share one entry")
	}

	// Control: a task that declares no platform input keeps one identity, so the
	// project-level declaration cannot invalidate work it does not affect.
	lintHostOnly := hashFor(mkJob(projectWith(noPlatforms), "lint-staticcheck", []string{"tags"}))
	lintPlatforms := hashFor(mkJob(projectWith(oneDeclared), "lint-staticcheck", []string{"tags"}))
	if lintHostOnly != lintPlatforms {
		t.Error("a task that declares no platforms input varied with the project's platform declaration " +
			"(over-invalidation)")
	}
}

// TestDeclaredHostPlatformReachesTheCacheKey is the other half of platform cache
// identity, and it covers the case the `platforms`
// parameter cannot: the DEFAULT.
//
// With no `platforms` and no `--target`, build-compile compiles for the machine
// it runs on. That makes the output — and, for a library, the compile-check
// VERDICT — a function of the host, which no parameter carries. The task
// therefore declares `hostPlatform` as a runtime input, and this test pins that
// the declaration is actually PLUMBED into the hash rather than being inert
// documentation, which is what `from: "runtime"` was before: DeriveTaskCacheKey
// collected the names into Key.Runtime and nothing ever read them.
//
// The value's effect (darwin vs linux producing different keys) is pinned in
// store.TestCacheKeyVariesWithHostPlatform, which can vary the host that this
// in-process test cannot.
func TestDeclaredHostPlatformReachesTheCacheKey(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)
	cm := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))

	mkJob := func(runtimeInputs []string) *jobmodel.ScheduledJob {
		job := &jobmodel.ScheduledJob{
			Project:   &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj"},
			Extension: &extensionmodel.ExtensionDescription{Name: "@putnami/go", Path: t.TempDir()},
			JobDef: &extensionmodel.JobDefinition{
				Name: "build~compile", CommandName: "build", ExtensionName: "@putnami/go", Cache: true,
				TaskCachePolicy: &extensionmodel.TaskCachePolicy{
					Key: &extensionmodel.TaskCacheKey{Runtime: runtimeInputs},
				},
			},
		}
		return declareCacheTestTask(job, "build-compile")
	}

	declaring := mkJob([]string{"hostPlatform", "extensionVersion"})
	if got, want := TaskRuntimeIdentity(declaring), []string{"hostPlatform=" + machineprobe.HostPlatform()}; !reflect.DeepEqual(got, want) {
		t.Errorf("TaskRuntimeIdentity = %v, want %v; `extensionVersion` must resolve to nothing because the "+
			"version is already an unconditional key field", got, want)
	}
	if got := TaskRuntimeIdentity(mkJob(nil)); got != nil {
		t.Errorf("TaskRuntimeIdentity for a task declaring no runtime input = %v, want nil", got)
	}

	hashFor := func(job *jobmodel.ScheduledJob) string {
		t.Helper()
		hash, err := ComputeJobCacheHash(ws, job, nil, nil, cm, nil)
		if err != nil {
			t.Fatalf("compute task cache key: %v", err)
		}
		return hash
	}

	// Plumbing: the declaration must MOVE the key. If TaskRuntimeIdentity were
	// dropped on the way into store.BuildCacheKey these would match.
	if hashFor(declaring) == hashFor(mkJob(nil)) {
		t.Error("declaring the `hostPlatform` runtime input did not move the cache key; the host platform " +
			"is not reaching the hash, so a darwin entry stays restorable on linux")
	}

	// A runtime input the CLI cannot answer contributes nothing, rather than an
	// empty placeholder that would claim the key covers something it does not.
	if got := TaskRuntimeIdentity(mkJob([]string{"someFutureAmbientFact"})); got != nil {
		t.Errorf("unrecognized runtime input resolved to %v, want nil", got)
	}
}

// TestCacheKeyVersionAwareForVersionVarProjectUnderNonBuildCommand locks the fix
// for the stale-CLI-upgrade bug: a version-stamping build task in a project that
// declares version-var must vary its cache key with the commit version EVEN when
// the driving command (package/publish/deploy) does not surface version-var as a
// flag — otherwise a commit that leaves the project's own sources unchanged hits
// the cache and republishes a prior commit's binary under the new release tag.
// The control (a task that does not read version-var) must NOT vary, so the
// project-level signal cannot over-invalidate test/lint.
func TestCacheKeyVersionAwareForVersionVarProjectUnderNonBuildCommand(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)
	cm := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))

	versionVarProject := &workspacemodel.Project{
		ID: "/proj", Name: "proj", Path: "proj",
		Config: &wsproto.ProjectConfig{
			Options: map[string]map[string]any{
				// The runtime explicitly supports this camelCase spelling while the
				// task contract canonically declares the kebab-case name.
				"@putnami/go": {"versionVar": "go.putnami.dev/x/internal/cli.Version"},
			},
		},
	}
	mkJob := func(name string, params []string) *jobmodel.ScheduledJob {
		job := &jobmodel.ScheduledJob{
			Project:   versionVarProject,
			Extension: &extensionmodel.ExtensionDescription{Name: "@putnami/go", Path: t.TempDir()},
			JobDef: &extensionmodel.JobDefinition{
				Name: name, ExtensionName: "@putnami/go", Cache: true,
				TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &extensionmodel.TaskCacheKey{Params: params}},
			},
		}
		return declareCacheTestTask(job, name)
	}
	// cross-compile reads version-var (stamps via ldflags); test-exec does not.
	crossCompile := mkJob("build-cross-compile", []string{"target", "version-var"})
	testLike := mkJob("test-exec", []string{"target"})

	verA := rootLineVersions(&JobContextVersion{Base: "1.0.0", Full: "1.0.0-5c82d3a1", Suffix: "5c82d3a1"})
	verB := rootLineVersions(&JobContextVersion{Base: "1.0.0", Full: "1.0.0-8e6fb533", Suffix: "8e6fb533"})

	// commandParams=nil models package/publish/deploy, which never surface a
	// version-var flag — the exact path the original bug shipped under.
	hashFor := func(job *jobmodel.ScheduledJob, ver RunVersions) string {
		t.Helper()
		h, err := ComputeJobCacheHash(ws, job, nil, ver, cm, nil)
		if err != nil {
			t.Fatalf("compute task cache key: %v", err)
		}
		return h
	}

	if hashFor(crossCompile, verA) == hashFor(crossCompile, verB) {
		t.Error("cross-compile cache key did not vary with the commit version under a non-build command — a stale binary would be republished under the new tag")
	}
	if hashFor(testLike, verA) != hashFor(testLike, verB) {
		t.Error("test task cache key wrongly varied with the commit version (over-invalidation): version-stamping signal leaked into a task that does not stamp")
	}
}

// TestCacheKeyIncludesLocalRuntimeImplementationDigest locks the
// invariant after direct-exec deletion: a workspace-local prepared runtime can
// retain its dev version while its source changes, and consumer tasks must not
// replay the prior implementation's result. The fixture's task is a plain
// command because a runtime-backed preBuild hook can influence it even when the
// task itself does not reference {extensionRuntime}.
func TestCacheKeyIncludesLocalRuntimeImplementationDigest(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)
	extRoot := filepath.Join(ws.Root, "go", "extension")
	writeTestFile(t, filepath.Join(extRoot, "go.mod"), "module example.com/putnami-go\n\ngo 1.25\n")
	mainPath := filepath.Join(extRoot, "cmd", "putnami-go", "main.go")
	writeTestFile(t, mainPath, "package main\n\nfunc main() {}\n")

	job := &jobmodel.ScheduledJob{
		Project: &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj"},
		Extension: &extensionmodel.ExtensionDescription{
			Name: "@putnami/go", Version: "0.1.0-dev", Path: extRoot, RelPath: "go/extension", LocalSource: true,
			Runtime: &extensionmodel.RuntimeDefinition{
				Executable: "compiled/putnami-go",
				Prepare: &extensionmodel.RuntimePrepare{
					Command: "{extensionRoot}/bin/prepare",
					Inputs:  []string{"go.mod", "cmd/**"},
				},
			},
			Hooks: &extensionmodel.ManifestHooks{
				PreBuild: &extensionmodel.HookDefinition{Command: "{extensionRuntime}"},
			},
		},
		JobDef: &extensionmodel.JobDefinition{
			Name:          "build",
			ExtensionName: "@putnami/go",
			Cache:         true,
			Command:       "true",
		},
	}

	hashForPlan := func() string {
		t.Helper()
		cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
		hash, err := ComputeJobCacheHash(ws, job, nil, nil, cache, nil)
		if err != nil {
			t.Fatalf("ComputeJobCacheHash: %v", err)
		}
		return hash
	}

	first := hashForPlan()
	if again := hashForPlan(); again != first {
		t.Fatalf("unchanged local runtime moved cache key: %s -> %s", first, again)
	}

	writeTestFile(t, mainPath, "package main\n\nfunc main() { println(\"changed\") }\n")
	if afterSource := hashForPlan(); afterSource == first {
		t.Fatal("local runtime source change did not re-key the consumer task; stale extension output could cache-hit")
	}
}

func TestCacheKeyIncludesAbsoluteLocalRuntimeImplementationDigest(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)
	extRoot := t.TempDir()
	writeTestFile(t, filepath.Join(extRoot, "go.mod"), "module example.com/putnami-go\n\ngo 1.25\n")
	mainPath := filepath.Join(extRoot, "cmd", "putnami-go", "main.go")
	writeTestFile(t, mainPath, "package main\n\nfunc main() {}\n")

	job := &jobmodel.ScheduledJob{
		Project: &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj"},
		Extension: &extensionmodel.ExtensionDescription{
			Name: "@putnami/go", Version: "0.1.0-dev", Path: extRoot, LocalSource: true,
			Runtime: &extensionmodel.RuntimeDefinition{
				Executable: "compiled/putnami-go",
				Prepare: &extensionmodel.RuntimePrepare{
					Command: "{extensionRoot}/bin/prepare",
					Inputs:  []string{"go.mod", "cmd/**"},
				},
			},
		},
		JobDef: &extensionmodel.JobDefinition{
			Name: "build", ExtensionName: "@putnami/go", Cache: true,
			Command: "{extensionRuntime}",
			Args:    []string{"build"},
		},
	}

	hashForPlan := func() string {
		t.Helper()
		cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
		hash, err := ComputeJobCacheHash(ws, job, nil, nil, cache, nil)
		if err != nil {
			t.Fatalf("ComputeJobCacheHash: %v", err)
		}
		return hash
	}

	before := hashForPlan()
	writeTestFile(t, mainPath, "package main\n\nfunc main() { println(\"changed\") }\n")
	if after := hashForPlan(); after == before {
		t.Fatal("absolute local extension source change did not re-key the consumer task")
	}
}

// A workspace-local extension without a declared runtime keeps its version as
// its identity: the key does not hash the source beside its manifest. (An
// installed extension's whole tree is its identity; see
// TestInstalledExtensionTreeKeysItsTasks.)
func TestCacheKeyLeavesNonRuntimeExtensionSourcesOut(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)

	for _, tc := range []struct {
		name        string
		relPath     string
		localSource bool
		runtime     bool
		command     string
		args        []string
	}{
		{
			name:        "workspace non-runtime extension",
			relPath:     "extensions/non-direct",
			localSource: true,
			command:     "{extensionRoot}/bin/custom-run",
			args:        []string{"build"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dirName := strings.ReplaceAll(tc.name, " ", "-")
			extRoot := filepath.Join(ws.Root, "extensions", dirName)
			relPath := tc.relPath
			if relPath != "" {
				relPath = filepath.ToSlash(filepath.Join("extensions", dirName))
			}
			writeTestFile(t, filepath.Join(extRoot, "go.mod"), "module example.com/extension\n\ngo 1.25\n")
			mainPath := filepath.Join(extRoot, "cmd", "putnami-go", "main.go")
			writeTestFile(t, mainPath, "package main\n\nfunc main() {}\n")

			var runtimeDefinition *extensionmodel.RuntimeDefinition
			if tc.runtime {
				runtimeDefinition = &extensionmodel.RuntimeDefinition{
					Executable: "compiled/putnami-go",
					Prepare: &extensionmodel.RuntimePrepare{
						Command: "{extensionRoot}/bin/prepare",
						Inputs:  []string{"go.mod", "cmd/**"},
					},
				}
			}
			job := &jobmodel.ScheduledJob{
				Project: &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj"},
				Extension: &extensionmodel.ExtensionDescription{
					Name: "@putnami/go", Version: "0.1.0-dev", Path: extRoot, RelPath: relPath, LocalSource: tc.localSource,
					Runtime: runtimeDefinition,
				},
				JobDef: &extensionmodel.JobDefinition{
					Name: "build", ExtensionName: "@putnami/go", Cache: true,
					Command: tc.command, Args: tc.args,
				},
			}

			hashFor := func() string {
				t.Helper()
				cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
				hash, err := ComputeJobCacheHash(ws, job, nil, nil, cache, nil)
				if err != nil {
					t.Fatalf("ComputeJobCacheHash: %v", err)
				}
				return hash
			}

			before := hashFor()
			writeTestFile(t, mainPath, "package main\n\nfunc main() { println(\"changed\") }\n")
			if after := hashFor(); after != before {
				t.Fatalf("extension implementation unexpectedly changed %s cache key: %s -> %s", tc.name, before, after)
			}
		})
	}
}

func TestIsCacheableResult(t *testing.T) {
	metaEvent := jobmodel.RawJobEvent{Version: 1, Type: jobmodel.EventTypeMeta}
	logEvent := jobmodel.RawJobEvent{Version: 1, Type: jobmodel.EventTypeLog}

	deterministic := &jobmodel.ScheduledJob{
		JobDef: &extensionmodel.JobDefinition{
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{Deterministic: true},
		},
	}
	nonDeterministic := &jobmodel.ScheduledJob{
		JobDef: &extensionmodel.JobDefinition{
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{Deterministic: false},
		},
	}
	noPolicy := &jobmodel.ScheduledJob{JobDef: &extensionmodel.JobDefinition{}}

	tests := []struct {
		name     string
		job      *jobmodel.ScheduledJob
		result   *jobmodel.JobResult
		expected bool
	}{
		{
			name:     "success is cacheable regardless of determinism",
			job:      nonDeterministic,
			result:   &jobmodel.JobResult{Status: "success"},
			expected: true,
		},
		{
			name:     "deterministic skip after job ran (meta) is cacheable",
			job:      deterministic,
			result:   &jobmodel.JobResult{Status: "skipped", Events: []jobmodel.RawJobEvent{metaEvent, logEvent}},
			expected: true,
		},
		{
			name:     "non-deterministic skip is not cacheable (env-dependent)",
			job:      nonDeterministic,
			result:   &jobmodel.JobResult{Status: "skipped", Events: []jobmodel.RawJobEvent{metaEvent}},
			expected: false,
		},
		{
			name:     "skip with no cache policy is not cacheable",
			job:      noPolicy,
			result:   &jobmodel.JobResult{Status: "skipped", Events: []jobmodel.RawJobEvent{metaEvent}},
			expected: false,
		},
		{
			name:     "deterministic skip without meta (wrapper bail-out) is not cacheable",
			job:      deterministic,
			result:   &jobmodel.JobResult{Status: "skipped", Events: []jobmodel.RawJobEvent{logEvent}},
			expected: false,
		},
		{
			name:     "deterministic skip with no events is not cacheable",
			job:      deterministic,
			result:   &jobmodel.JobResult{Status: "skipped"},
			expected: false,
		},
		{
			name:     "failed is not cacheable",
			job:      deterministic,
			result:   &jobmodel.JobResult{Status: "failed", Events: []jobmodel.RawJobEvent{metaEvent}},
			expected: false,
		},
		{
			name:     "canceled is not cacheable",
			job:      deterministic,
			result:   &jobmodel.JobResult{Status: "canceled", Events: []jobmodel.RawJobEvent{metaEvent}},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := IsCacheableResult(tt.job, tt.result)
			if got != tt.expected {
				t.Errorf("IsCacheableResult() = %v, want %v", got, tt.expected)
			}
		})
	}
}

// TestAHostUnsupportedSkipIsNotRecorded holds the CLI side of the runtime rule
// that a result marked host-unsupported describes the host: a deterministic
// task's skip that carries the code is not cached, while the same skip without
// it is, under the key that explains it.
func TestAHostUnsupportedSkipIsNotRecorded(t *testing.T) {
	spectest.Proves(t, "runtime/event-stream", "a-host-unsupported-result-is-never-recorded",
		"a-host-unsupported-skip-is-not-recorded")
	deterministic := &jobmodel.ScheduledJob{
		JobDef: &extensionmodel.JobDefinition{TaskCachePolicy: &extensionmodel.TaskCachePolicy{Deterministic: true}},
	}
	events := []jobmodel.RawJobEvent{{Version: 1, Type: jobmodel.EventTypeMeta}}
	marked := &jobmodel.JobResult{Status: "skipped", Events: events,
		Error: &jobmodel.JobError{Code: extproto.HostUnsupportedFailureCode}}
	if IsCacheableResult(deterministic, marked) {
		t.Error("a deterministic skip marked host-unsupported is cacheable; the network caused it, not the key")
	}
	if !ResultIsHostUnsupported(marked) {
		t.Error("ResultIsHostUnsupported = false for a skip that carries the code")
	}
	unmarked := &jobmodel.JobResult{Status: "skipped", Events: events}
	if !IsCacheableResult(deterministic, unmarked) {
		t.Error("a deterministic skip without the code is not cacheable; its key explains it")
	}
	other := &jobmodel.JobResult{Status: "skipped", Events: events, Error: &jobmodel.JobError{Code: "something-else"}}
	if ResultIsHostUnsupported(other) {
		t.Error("ResultIsHostUnsupported = true for another code")
	}
}

func TestParamHasVersionVar(t *testing.T) {
	tests := []struct {
		name   string
		params map[string]any
		want   bool
	}{
		{"empty params", map[string]any{}, false},
		{"unrelated param", map[string]any{"target": "es2022"}, false},
		{"kebab-case set", map[string]any{"version-var": "pkg.Version"}, true},
		{"camelCase set", map[string]any{"versionVar": "pkg.Version"}, true},
		{"both set", map[string]any{"version-var": "a", "versionVar": "b"}, true},
		{"empty string ignored", map[string]any{"version-var": ""}, false},
		{"non-string ignored", map[string]any{"version-var": 42}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ParamHasVersionVar(tt.params); got != tt.want {
				t.Errorf("ParamHasVersionVar(%v) = %v, want %v", tt.params, got, tt.want)
			}
		})
	}
}

func TestTaskCacheKey_VersionSuffixVariesHash_WhenVersionVarSet(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))

	job := &jobmodel.ScheduledJob{
		Project: &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj"},
		Extension: &extensionmodel.ExtensionDescription{
			Name: "@test/ext",
			Path: t.TempDir(),
		},
		JobDef: &extensionmodel.JobDefinition{
			Name:          "build~cross-compile",
			ExtensionName: "@test/ext",
			Cache:         true,
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &extensionmodel.TaskCacheKey{
				Params: []string{"version-var"},
			}},
		},
	}
	declareCacheTestTask(job, "cross-compile")
	params := map[string]any{"version-var": "pkg.Version"}

	hashAbc, err := ComputeJobCacheHash(ws, job, params, rootLineVersions(&JobContextVersion{Base: "1.0.0", Full: "1.0.0-abc1234", Suffix: "abc1234"}), cache, nil)
	if err != nil {
		t.Fatalf("compute task key abc: %v", err)
	}
	hashDef, err := ComputeJobCacheHash(ws, job, params, rootLineVersions(&JobContextVersion{Base: "1.0.0", Full: "1.0.0-def5678", Suffix: "def5678"}), cache, nil)
	if err != nil {
		t.Fatalf("compute task key def: %v", err)
	}
	if hashAbc == hashDef {
		t.Errorf("expected distinct cache hashes for different version suffixes, got %s twice", hashAbc)
	}
}

func TestTaskCacheKey_VersionSuffixIgnored_WhenVersionVarAbsent(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))

	job := &jobmodel.ScheduledJob{
		Project: &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj"},
		Extension: &extensionmodel.ExtensionDescription{
			Name: "@test/ext",
			Path: t.TempDir(),
		},
		JobDef: &extensionmodel.JobDefinition{
			Name:          "test~unit",
			ExtensionName: "@test/ext",
			Cache:         true,
		},
	}
	declareCacheTestTask(job, "unit")
	params := map[string]any{} // no version-var

	hashAbc, err := ComputeJobCacheHash(ws, job, params, rootLineVersions(&JobContextVersion{Base: "1.0.0", Full: "1.0.0-abc1234", Suffix: "abc1234"}), cache, nil)
	if err != nil {
		t.Fatalf("compute task key abc: %v", err)
	}
	hashDef, err := ComputeJobCacheHash(ws, job, params, rootLineVersions(&JobContextVersion{Base: "1.0.0", Full: "1.0.0-def5678", Suffix: "def5678"}), cache, nil)
	if err != nil {
		t.Fatalf("compute task key def: %v", err)
	}
	if hashAbc != hashDef {
		t.Errorf("expected same cache hash when version-var absent, got %s vs %s", hashAbc, hashDef)
	}
}

func TestTaskIsVersionAware(t *testing.T) {
	tests := []struct {
		name string
		job  *jobmodel.ScheduledJob
		want bool
	}{
		{
			name: "nil policy",
			job:  &jobmodel.ScheduledJob{JobDef: &extensionmodel.JobDefinition{}},
			want: false,
		},
		{
			name: "policy without versionAware",
			job: &jobmodel.ScheduledJob{JobDef: &extensionmodel.JobDefinition{
				TaskCachePolicy: &extensionmodel.TaskCachePolicy{},
			}},
			want: false,
		},
		{
			name: "policy with versionAware",
			job: &jobmodel.ScheduledJob{JobDef: &extensionmodel.JobDefinition{
				TaskCachePolicy: &extensionmodel.TaskCachePolicy{VersionAware: true},
			}},
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := TaskIsVersionAware(tt.job); got != tt.want {
				t.Errorf("TaskIsVersionAware() = %v, want %v", got, tt.want)
			}
		})
	}
}

// Build tasks that stamp the publish version into their artifacts (npm
// packages, Go modules, version-stamped archives) declare cache.versionAware.
// Their cache key must vary with the commit suffix even though they carry no
// Go `version-var` param — otherwise repackaging at a new release id would be
// served stale bytes embedding the previous version.
func TestTaskCacheKey_VersionSuffixVariesHash_WhenVersionAware(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))

	job := &jobmodel.ScheduledJob{
		Project: &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj"},
		Extension: &extensionmodel.ExtensionDescription{
			Name: "@test/ext",
			Path: t.TempDir(),
		},
		JobDef: &extensionmodel.JobDefinition{
			Name:            "build~npm",
			ExtensionName:   "@test/ext",
			Cache:           true,
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{VersionAware: true},
		},
	}
	declareCacheTestTask(job, "npm")
	params := map[string]any{} // no version-var — versionAware is the only signal

	hashAbc, err := ComputeJobCacheHash(ws, job, params, rootLineVersions(&JobContextVersion{Base: "1.0.0", Full: "1.0.0-abc1234", Suffix: "abc1234"}), cache, nil)
	if err != nil {
		t.Fatalf("compute task key abc: %v", err)
	}
	hashDef, err := ComputeJobCacheHash(ws, job, params, rootLineVersions(&JobContextVersion{Base: "1.0.0", Full: "1.0.0-def5678", Suffix: "def5678"}), cache, nil)
	if err != nil {
		t.Fatalf("compute task key def: %v", err)
	}
	if hashAbc == hashDef {
		t.Errorf("expected distinct cache hashes for different version suffixes on a version-aware task, got %s twice", hashAbc)
	}
}

// Re-running a version-aware build task on the same commit (same full version)
// must produce the same cache key so the cache can hit safely.
func TestTaskCacheKey_VersionAware_SameVersionSameHash(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))

	job := &jobmodel.ScheduledJob{
		Project: &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj"},
		Extension: &extensionmodel.ExtensionDescription{
			Name: "@test/ext",
			Path: t.TempDir(),
		},
		JobDef: &extensionmodel.JobDefinition{
			Name:            "build~go",
			ExtensionName:   "@test/ext",
			Cache:           true,
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{VersionAware: true},
		},
	}
	declareCacheTestTask(job, "go")
	version := rootLineVersions(&JobContextVersion{Base: "1.0.0", Full: "1.0.0-abc1234", Suffix: "abc1234"})

	hash1, err := ComputeJobCacheHash(ws, job, nil, version, cache, nil)
	if err != nil {
		t.Fatalf("compute task key 1: %v", err)
	}
	hash2, err := ComputeJobCacheHash(ws, job, nil, version, cache, nil)
	if err != nil {
		t.Fatalf("compute task key 2: %v", err)
	}
	if hash1 != hash2 {
		t.Errorf("expected identical cache hash for the same version, got %s vs %s", hash1, hash2)
	}
}

// A task that is neither version-aware nor carries a version-var param must not
// vary its cache key with the commit suffix — build/test/lint outputs should
// stay content-oriented and not rebuild solely because the release id moved.
func TestTaskCacheKey_VersionSuffixIgnored_WhenNotVersionAware(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))

	job := &jobmodel.ScheduledJob{
		Project: &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj"},
		Extension: &extensionmodel.ExtensionDescription{
			Name: "@test/ext",
			Path: t.TempDir(),
		},
		JobDef: &extensionmodel.JobDefinition{
			Name:            "build~transpile",
			ExtensionName:   "@test/ext",
			Cache:           true,
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{Deterministic: true},
		},
	}
	declareCacheTestTask(job, "transpile")

	hashAbc, err := ComputeJobCacheHash(ws, job, nil, rootLineVersions(&JobContextVersion{Base: "1.0.0", Full: "1.0.0-abc1234", Suffix: "abc1234"}), cache, nil)
	if err != nil {
		t.Fatalf("compute task key abc: %v", err)
	}
	hashDef, err := ComputeJobCacheHash(ws, job, nil, rootLineVersions(&JobContextVersion{Base: "1.0.0", Full: "1.0.0-def5678", Suffix: "def5678"}), cache, nil)
	if err != nil {
		t.Fatalf("compute task key def: %v", err)
	}
	if hashAbc != hashDef {
		t.Errorf("expected same cache hash for a non-version-aware task, got %s vs %s", hashAbc, hashDef)
	}
}

// makeExecutorTestWorkspace creates a temp workspace with required .putnami subdirectories
// and a project directory for test jobs.
func makeExecutorTestWorkspace(t *testing.T) *workspacemodel.Workspace {
	t.Helper()
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, ".putnami", "store"), 0o755)
	os.MkdirAll(filepath.Join(root, ".putnami", "out"), 0o755)
	os.MkdirAll(filepath.Join(root, "test-proj"), 0o755)
	os.MkdirAll(filepath.Join(root, "proj"), 0o755)
	return &workspacemodel.Workspace{Root: root}
}

func TestCacheKeyIncludesProjectDeclaredFilePatterns(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)

	lockPath := filepath.Join(ws.Root, "proj", "content.lock.json")
	writeLock := func(content string) {
		t.Helper()
		if err := os.WriteFile(lockPath, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Models putnami.dev's real shape: the project references the extension by
	// PATH ("/typescript/extension") and keys its options by that same ref,
	// while the extension's canonical Name resolves to "@putnami/typescript" —
	// the mismatch that silently dropped the declaration.
	extPath := filepath.Join(ws.Root, "typescript", "extension")
	mkJob := func(optionsKey string) *jobmodel.ScheduledJob {
		proj := &workspacemodel.Project{
			ID: "/proj", Name: "proj", Path: "proj",
			Config: &wsproto.ProjectConfig{Extensions: []string{"/typescript/extension"}},
		}
		if optionsKey != "" {
			proj.Config.Options = map[string]map[string]any{
				optionsKey: {"filePatterns": []any{"content.lock.json"}},
			}
		}
		return &jobmodel.ScheduledJob{
			Project:   proj,
			Extension: &extensionmodel.ExtensionDescription{Name: "@putnami/typescript", Path: extPath},
			JobDef: &extensionmodel.JobDefinition{
				Name: "build-generate", ExtensionName: "@putnami/typescript", Cache: true,
				// Baseline task patterns, like the real generate task: without
				// them policy.Files is empty and the hasher falls back to the
				// whole project tree, which would mask the opt-in behavior.
				FilePatterns: []string{"src/**/*"},
			},
		}
	}

	// A fresh CacheManager per computation models separate CLI invocations —
	// lookupFileHash memoizes per process, and a real lock bump is a commit
	// followed by a new build.
	hashFor := func(job *jobmodel.ScheduledJob) string {
		t.Helper()
		cm := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
		h, err := ComputeJobCacheHash(ws, job, nil, nil, cm, nil)
		if err != nil {
			t.Fatalf("compute cache key: %v", err)
		}
		return h
	}

	// Project-declared filePatterns (options.{ext}.filePatterns) must reach the
	// cache key: an edit to the matched file re-keys the job. commandParams=nil
	// models a plain `putnami build` with no CLI flags — the path where the
	// declaration used to be silently dropped.
	for name, key := range map[string]string{
		"ref-keyed":            "/typescript/extension",
		"canonical-name-keyed": "@putnami/typescript",
	} {
		declared := mkJob(key)
		writeLock(`{"bundles":[]}`)
		before := hashFor(declared)
		writeLock(`{"bundles":[{"digest":"x"}]}`)
		after := hashFor(declared)
		if before == after {
			t.Errorf("%s: cache key did not vary with a project-declared filePatterns input — a content.lock.json bump would cache-hit stale generate output", name)
		}
	}

	// Without the declaration the file must stay out of the key (opt-in).
	undeclared := mkJob("")
	writeLock(`{"bundles":[]}`)
	first := hashFor(undeclared)
	writeLock(`{"bundles":[{"digest":"x"}]}`)
	second := hashFor(undeclared)
	if first != second {
		t.Error("cache key varied with an undeclared file — project filePatterns must be opt-in")
	}
}

// TestCacheKeyIncludesProjectDeclaredEnvInputs pins the env-gated-suite fix: a
// project that declares options.test.envInputs must fold those env vars' current
// values into its cache key, so an env-set run (a live-target run) keys
// differently from an env-less run (a skip-with-reason) instead of silently
// serving its cached result. Mirrors TestCacheKeyIncludesProjectDeclaredFilePatterns.
func TestCacheKeyIncludesProjectDeclaredEnvInputs(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)

	// Options keyed by the command layer ("test"), matching the issue's example
	// { "options": { "test": { "envInputs": [...] } } }. envInputs=nil models a
	// project with no declaration at all.
	mkJob := func(envInputs []any) *jobmodel.ScheduledJob {
		proj := &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj", Config: &wsproto.ProjectConfig{}}
		if envInputs != nil {
			proj.Config.Options = map[string]map[string]any{
				"test": {"envInputs": envInputs},
			}
		}
		return &jobmodel.ScheduledJob{
			Project:   proj,
			Extension: &extensionmodel.ExtensionDescription{Name: "@putnami/typescript", Path: t.TempDir()},
			JobDef:    &extensionmodel.JobDefinition{Name: "test", ExtensionName: "@putnami/typescript", Cache: true},
		}
	}

	// A fresh CacheManager per computation models separate CLI invocations; the
	// env hash is read live from the process environment on each call.
	hashFor := func(job *jobmodel.ScheduledJob) string {
		t.Helper()
		cm := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
		h, err := ComputeJobCacheHash(ws, job, nil, nil, cm, nil)
		if err != nil {
			t.Fatalf("compute cache key: %v", err)
		}
		return h
	}

	// A literal declared env var keys on its value: same value → same key,
	// changed value → different key. This is the exact bug — an env-set run must
	// not reuse an env-less run's cached result.
	t.Run("literal name keys on value", func(t *testing.T) {
		job := mkJob([]any{"PUTNAMI_TEST_ENVINPUT_TARGET"})

		t.Setenv("PUTNAMI_TEST_ENVINPUT_TARGET", "https://cp.prod")
		prod := hashFor(job)
		if again := hashFor(job); prod != again {
			t.Fatal("same declared env value must produce the same cache key")
		}

		t.Setenv("PUTNAMI_TEST_ENVINPUT_TARGET", "https://cp.staging")
		if staging := hashFor(job); prod == staging {
			t.Fatal("changing a declared env var's value must re-key the job — otherwise an env-set run serves an env-less run's cached result")
		}
	})

	// An undeclared env var never affects the key: envInputs is strictly opt-in,
	// so declaring nothing leaves the whole environment out of the key.
	t.Run("undeclared env var is ignored", func(t *testing.T) {
		job := mkJob(nil)
		t.Setenv("PUTNAMI_TEST_ENVINPUT_TARGET", "https://cp.prod")
		prod := hashFor(job)
		t.Setenv("PUTNAMI_TEST_ENVINPUT_TARGET", "https://cp.staging")
		if staging := hashFor(job); prod != staging {
			t.Fatal("an undeclared env var must not affect the cache key — envInputs is opt-in")
		}
	})

	// A glob is expanded against the current environment: it folds every matching
	// set var's value into the key, so an env-set run keys differently from an
	// env-less run, and rotating any matched var re-keys again.
	t.Run("glob folds matching set vars", func(t *testing.T) {
		job := mkJob([]any{"PUTNAMI_TEST_ENVINPUT_*"})

		envless := hashFor(job) // no PUTNAMI_TEST_ENVINPUT_* set

		t.Setenv("PUTNAMI_TEST_ENVINPUT_TARGET", "https://cp.prod")
		t.Setenv("PUTNAMI_TEST_ENVINPUT_TOKEN", "secret")
		envset := hashFor(job)
		if envless == envset {
			t.Fatal("a glob envInput must key an env-set run differently from an env-less one")
		}

		t.Setenv("PUTNAMI_TEST_ENVINPUT_TOKEN", "rotated")
		if rotated := hashFor(job); rotated == envset {
			t.Fatal("changing a glob-matched var's value must re-key the job")
		}
	})

	// Declaring the same var both literally and via a glob that also matches it
	// must dedupe to a single entry — identical key to declaring it once. Only
	// one matching var is set so the glob resolves to exactly the literal.
	t.Run("literal and glob dedupe", func(t *testing.T) {
		t.Setenv("PUTNAMI_TEST_ENVINPUT_TARGET", "https://cp.prod")

		once := hashFor(mkJob([]any{"PUTNAMI_TEST_ENVINPUT_TARGET"}))
		twice := hashFor(mkJob([]any{"PUTNAMI_TEST_ENVINPUT_TARGET", "PUTNAMI_TEST_ENVINPUT_*"}))
		if once != twice {
			t.Fatal("declaring a var both literally and via a matching glob must yield the same key as declaring it once (dedupe/stability)")
		}
	})
}

// A step that declares commandLayerInputs false keys on none of its project's
// command layers — options.test, options.@putnami/typescript:test and the
// path-reference form — neither their filePatterns nor their envInputs, and
// still keys on the extension layer. The same project's test step keys on all.
func TestCacheKeyLeavesTheCommandLayersOutOfAStepThatDeclaresSo(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "session-written-input-keys",
		"a-step-that-leaves-the-command-layer-keys-on-no-command-layer-input")
	spectest.Proves(t, "cli/job-planning-execution", "session-written-input-keys",
		"a-step-that-leaves-the-command-layer-keeps-the-extension-layer")
	ws := makeExecutorTestWorkspace(t)
	extPath := filepath.Join(ws.Root, "typescript", "extension")
	config := &wsproto.ProjectConfig{}
	if err := json.Unmarshal([]byte(`{
		"extensions": ["/typescript/extension"],
		"options": {
			"test": {"filePatterns": ["fixtures/**"], "envInputs": ["PUTNAMI_TEST_LAYER_TARGET"]},
			"@putnami/typescript:test": {"filePatterns": ["qualified/**"]},
			"/typescript/extension:test": {"filePatterns": ["by-path/**"]},
			"/typescript/extension": {"filePatterns": ["golden/**"]}
		}
	}`), config); err != nil {
		t.Fatal(err)
	}
	project := &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj", Config: config}
	mkJob := func(name string, leaves bool) *jobmodel.ScheduledJob {
		return &jobmodel.ScheduledJob{
			Project:   project,
			Extension: &extensionmodel.ExtensionDescription{Name: "@putnami/typescript", Path: extPath},
			JobDef: &extensionmodel.JobDefinition{
				Name: name, ExtensionName: "@putnami/typescript", Cache: true,
				FilePatterns: []string{"src/**/*"}, NoCommandLayerInputs: leaves,
			},
		}
	}
	generate, run := mkJob("test~generate", true), mkJob("test~test", false)
	if got := projectFilePatterns(ws, generate); !slices.Equal(got, []string{"golden/**"}) {
		t.Errorf("the generate step reads layer patterns %v, want the extension layer's alone", got)
	}
	if got := projectEnvInputs(ws, generate); len(got) != 0 {
		t.Errorf("the generate step reads layer env inputs %v, want none", got)
	}
	if got := projectFilePatterns(ws, run); !slices.Equal(got, []string{"fixtures/**", "qualified/**", "golden/**", "by-path/**"}) {
		t.Errorf("the test step reads layer patterns %v, want every layer", got)
	}

	hashFor := func(job *jobmodel.ScheduledJob) string {
		t.Helper()
		cm := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
		h, err := ComputeJobCacheHash(ws, job, nil, nil, cm, nil)
		if err != nil {
			t.Fatalf("compute cache key: %v", err)
		}
		return h
	}
	write := func(rel, content string) {
		writeTestFile(t, filepath.Join(ws.Root, "proj", filepath.FromSlash(rel)), content)
	}
	write("src/a.ts", "export const a = 1\n")
	for _, rel := range []string{"fixtures/case.json", "qualified/case.json", "by-path/case.json", "golden/out.txt"} {
		write(rel, "1")
	}
	t.Setenv("PUTNAMI_TEST_LAYER_TARGET", "one")
	generateKey, runKey := hashFor(generate), hashFor(run)
	for _, rel := range []string{"fixtures/case.json", "qualified/case.json", "by-path/case.json"} {
		write(rel, "2")
		if got := hashFor(generate); got != generateKey {
			t.Errorf("an edit of %s moved the generate step's key", rel)
		}
		if got := hashFor(run); got == runKey {
			t.Errorf("an edit of %s left the test step's key unchanged", rel)
		}
		runKey = hashFor(run)
	}
	t.Setenv("PUTNAMI_TEST_LAYER_TARGET", "two")
	if got := hashFor(generate); got != generateKey {
		t.Error("a command-layer env input moved the generate step's key")
	}
	if got := hashFor(run); got == runKey {
		t.Error("a command-layer env input left the test step's key unchanged")
	}
	write("golden/out.txt", "2")
	if got := hashFor(generate); got == generateKey {
		t.Error("an edit of an extension-layer file left the generate step's key unchanged")
	}
}

func writeTestFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestCacheKeyIgnoresTheRunSelection pins the invariant the `selection` wire
// block rests on: it is RUN STATE, not task identity.
//
// A task's verdict is a function of the files it read, and the selection says
// only which projects this invocation chose. Folding it in would give one task a
// different key per baseline and per `--projects` spelling — a permanent miss on
// every `--impacted` run, which is exactly the shape of run the member exists to
// describe.
func TestCacheKeyIgnoresTheRunSelection(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	newJob := func(selection *protocoljob.Selection) *jobmodel.ScheduledJob {
		job := &jobmodel.ScheduledJob{
			Project: &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj"},
			Extension: &extensionmodel.ExtensionDescription{
				Name: "@test/ext",
				Path: t.TempDir(),
			},
			JobDef: &extensionmodel.JobDefinition{
				Name:          "validate",
				CommandName:   "validate",
				ExtensionName: "@test/ext",
				Cache:         true,
			},
			Selection: selection,
		}
		declareCacheTestTask(job, "")
		return job
	}

	hashFor := func(selection *protocoljob.Selection) string {
		t.Helper()
		hash, err := ComputeJobCacheHash(ws, newJob(selection), nil, nil, cache, nil)
		if err != nil {
			t.Fatalf("compute task cache key: %v", err)
		}
		return hash
	}

	unselected := hashFor(nil)
	for _, selection := range []*protocoljob.Selection{
		{Mode: protocoljob.SelectionModeAll, ProjectIDs: []string{"/proj"}},
		{Mode: protocoljob.SelectionModeProjects, Scoped: true, ProjectIDs: []string{"/proj"}},
		{
			Mode: protocoljob.SelectionModeImpacted, Scoped: true,
			Baseline: "origin/main", BaselineSource: "trunk", ProjectIDs: []string{"/proj"},
		},
		{
			Mode: protocoljob.SelectionModeImpacted, Scoped: true,
			Baseline: "HEAD~5", BaselineSource: "explicit", ProjectIDs: []string{"/proj"},
		},
	} {
		if got := hashFor(selection); got != unselected {
			t.Errorf("selection %+v changed the task cache key", selection)
		}
	}
}

// A web application adopted in place reads pages outside its directory, such
// as the repository's src/app. Declared in the extension layer, they key the
// generate step that builds them: an edit there is a cache miss, and the same
// edit without the declaration is not.
func TestCacheKeyOfAGenerateStepCoversADeclaredFolderOutsideTheProject(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)
	extPath := filepath.Join(ws.Root, "typescript", "extension")
	mkJob := func(options string) *jobmodel.ScheduledJob {
		config := &wsproto.ProjectConfig{}
		if err := json.Unmarshal([]byte(`{"options": `+options+`}`), config); err != nil {
			t.Fatal(err)
		}
		return &jobmodel.ScheduledJob{
			Project:   &workspacemodel.Project{ID: "/apps/web", Name: "web", Path: "apps/web", Config: config},
			Extension: &extensionmodel.ExtensionDescription{Name: "@putnami/typescript", Path: extPath},
			JobDef: &extensionmodel.JobDefinition{
				Name: "build~generate", ExtensionName: "@putnami/typescript", Cache: true,
				FilePatterns: []string{"src/**/*"}, NoCommandLayerInputs: true,
			},
		}
	}
	hashFor := func(job *jobmodel.ScheduledJob) string {
		t.Helper()
		cm := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
		h, err := ComputeJobCacheHash(ws, job, nil, nil, cm, nil)
		if err != nil {
			t.Fatalf("compute cache key: %v", err)
		}
		return h
	}
	writeTestFile(t, filepath.Join(ws.Root, "apps", "web", "src", "main.ts"), "export {}\n")
	page := filepath.Join(ws.Root, "src", "app", "page.tsx")
	writeTestFile(t, page, "export default () => 1\n")

	declared := mkJob(`{"@putnami/typescript": {"filePatterns": ["../../src/app/**"]}}`)
	bare := mkJob(`{}`)
	declaredKey, bareKey := hashFor(declared), hashFor(bare)
	writeTestFile(t, page, "export default () => 2\n")
	if hashFor(declared) == declaredKey {
		t.Error("an edit under the declared outside folder left the generate step's key unchanged")
	}
	if hashFor(bare) != bareKey {
		t.Error("without the declaration an edit outside the project moved the key")
	}
}
