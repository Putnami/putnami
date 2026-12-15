package workspace

import (
	"slices"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
)

// taskIndexExtension is a manifest in the shape the Go extension uses: a build
// pipeline whose `describe` carries the cross-project `^` edge and excludes test
// files, a test pipeline whose `test` reads them, a lint command that reads
// every source, and a finalizer that tears the test environment down.
func taskIndexExtension() *extensionmodel.ExtensionDescription {
	return &extensionmodel.ExtensionDescription{
		Name:    "@fixture/go",
		RelPath: "go/extension",
		Tasks: map[string]extproto.TaskDefinition{
			"build-generate": {Inputs: map[string]extproto.TaskInputPort{
				"sources":   {From: extproto.TaskInputFromProject, Files: []string{"**/*.go", "!**/*_test.go"}},
				"workspace": {From: extproto.TaskInputFromWorkspace, Files: []string{"go.work"}},
			}},
			"build-describe": {Inputs: map[string]extproto.TaskInputPort{
				"sources": {From: extproto.TaskInputFromProject, Files: []string{"**/*.go", "!**/*_test.go"}},
			}},
			"build-compile": {Inputs: map[string]extproto.TaskInputPort{
				"sources": {From: extproto.TaskInputFromProject, Files: []string{"**/*.go", "!**/*_test.go"}},
			}},
			"test-env-up":   {},
			"test-env-down": {},
			"test-exec": {Inputs: map[string]extproto.TaskInputPort{
				"tests":   {From: extproto.TaskInputFromProject, Files: []string{"**/*_test.go"}},
				"sources": {From: extproto.TaskInputFromProject, Files: []string{"**/*.go"}},
				"config":  {From: extproto.TaskInputFromClosure, Files: []string{"conf/.env.yaml"}},
			}},
			"lint-exec": {Inputs: map[string]extproto.TaskInputPort{
				"sources": {From: extproto.TaskInputFromProject, Files: []string{"**/*.go"}},
			}},
		},
		Jobs: map[string]*extensionmodel.JobDefinition{
			"build": {CommandName: "build", PipelineSteps: []extproto.PipelineStep{
				{ID: "generate", Task: "build-generate", DependsOn: []string{"^generate"}},
				{ID: "describe", Task: "build-describe", DependsOn: []string{"^describe", "generate"}},
				{ID: "compile", Task: "build-compile", DependsOn: []string{"describe"}},
			}},
			"test": {CommandName: "test", PipelineSteps: []extproto.PipelineStep{
				{ID: "describe", Task: "build-describe", DependsOn: []string{"^describe"}},
				{ID: "test-env", Task: "test-env-up", DependsOn: []string{"describe"}},
				{ID: "test", Task: "test-exec", DependsOn: []string{"describe", "test-env"}},
				{ID: "teardown", Task: "test-env-down", RunOn: extproto.StepRunOnFinally,
					Finalizes: &extproto.FinalizesRelation{Producer: "test-env", Consumers: []string{"test"}}},
			}},
			"lint": {CommandName: "lint", PipelineSteps: []extproto.PipelineStep{
				{ID: "lint", Task: "lint-exec"},
			}},
		},
	}
}

// projectOptions builds a project config whose option layers declare the given
// file patterns, plus one cross-project generate asset when named. The untyped
// shape is the protocol's: extension options are not part of the project
// schema, so ProjectConfig.Options is where a declaration arrives untyped.
func projectOptions(layers map[string][]string, assets ...string) *wsproto.ProjectConfig {
	options := make(map[string]map[string]any, len(layers)+1)
	for name, patterns := range layers {
		values := make([]any, 0, len(patterns))
		for _, pattern := range patterns {
			values = append(values, pattern)
		}
		options[name] = map[string]any{"filePatterns": values}
	}
	entries := make([]any, 0, len(assets))
	for _, asset := range assets {
		entries = append(entries, map[string]any{"from": asset})
	}
	if len(entries) > 0 {
		options["generate"] = map[string]any{"assets": entries}
	}
	return &wsproto.ProjectConfig{Options: options}
}

func taskIndexWorkspace(t *testing.T, config *wsproto.ProjectConfig) *workspacemodel.Workspace {
	t.Helper()
	return workspacemodel.NewWorkspace("/workspace", nil, []*workspacemodel.Project{
		{ID: "/go/extension", Name: "@fixture/go", Path: "go/extension"},
		{ID: "/libs/http", Name: "http", Path: "libs/http", Config: config, Extensions: []string{"/go/extension"}},
	})
}

func newTaskIndexForTest(t *testing.T, config *wsproto.ProjectConfig) workspacemodel.TaskImpactIndex {
	t.Helper()
	idx := NewTaskIndex(taskIndexWorkspace(t, config),
		[]*extensionmodel.ExtensionDescription{taskIndexExtension()}, nil)
	if idx == nil {
		t.Fatal("NewTaskIndex returned nil for a workspace with one manifest")
	}
	return idx
}

// A file is read by the tasks whose declared inputs select it, and the
// exclusions inside one input port bind: a test file is not a source of
// `build~describe`, which is what stops it from reaching a single dependent.
func TestTaskIndex_TasksReadingPathHonorsEveryDeclaredInput(t *testing.T) {
	idx := newTaskIndexForTest(t, nil)
	cases := []struct {
		path string
		want []string
	}{
		{path: "libs/http/README.md"},
		{path: "libs/http/http_test.go", want: []string{"lint~lint", "test~teardown", "test~test"}},
		{path: "libs/http/http.go", want: []string{
			"build~compile", "build~describe", "build~generate", "lint~lint",
			"test~describe", "test~teardown", "test~test", "test~test-env",
		}},
		{path: "libs/http/conf/.env.yaml", want: []string{"closure:test~test", "test~teardown", "test~test"}},
		{path: "go.work", want: []string{"build~compile", "build~describe", "build~generate"}},
		{path: "libs/other/http.go"},
	}
	for _, tc := range cases {
		if got := idx.TasksReadingPath("/libs/http", tc.path); !slices.Equal(got, tc.want) {
			t.Errorf("%s is read by %v, want %v", tc.path, got, tc.want)
		}
	}
}

// A `^` reference is the only cross-project task edge. A task nothing
// references — `test~test`, `lint~lint` — reaches no dependent at all, which is
// why a test file stops at its own project.
func TestTaskIndex_TasksReachedFromFollowsUpstreamStepReferencesOnly(t *testing.T) {
	idx := newTaskIndexForTest(t, nil)
	cases := []struct {
		from []string
		want []string
	}{
		{from: []string{"test~test"}},
		{from: []string{"lint~lint"}},
		{from: []string{"build~describe"}, want: []string{"build~compile", "build~describe"}},
		{from: []string{"build~generate"}, want: []string{"build~compile", "build~describe", "build~generate"}},
		{from: []string{"build~describe", "test~test"}, want: []string{"build~compile", "build~describe"}},
	}
	for _, tc := range cases {
		if got := idx.TasksReachedFrom(tc.from); !slices.Equal(got, tc.want) {
			t.Errorf("%v reaches %v, want %v", tc.from, got, tc.want)
		}
	}
	// A nil list is "every task of the source project".
	// A full project moved every file its closure ports select, so the closure
	// scope travels too.
	want := []string{"build~compile", "build~describe", "build~generate", "closure:test~test",
		"test~describe", "test~teardown", "test~test", "test~test-env"}
	if got := idx.TasksReachedFrom(nil); !slices.Equal(got, want) {
		t.Errorf("a full project reaches %v, want %v", got, want)
	}
}

// A finalizer runs because its producer and consumers ran and it is the only
// step that tears down what they provisioned, so it belongs to the scope of
// both. Without the edge a scope naming `test` would leak the environment.
func TestTaskIndex_AFinalizerIsInTheScopeOfWhatItFinalizes(t *testing.T) {
	idx := newTaskIndexForTest(t, nil)
	for _, task := range []string{"test~test", "test~test-env"} {
		reading := idx.TasksReadingPath("/libs/http", "libs/http/http_test.go")
		if !slices.Contains(reading, "test~teardown") {
			t.Fatalf("the scope carrying %s is %v, want the finalizer test~teardown in it", task, reading)
		}
	}
}

// A project's option layers are attributed the way the cache key groups them: a
// command layer reaches that command's tasks, an extension layer reaches the
// tasks that extension declares, and a layer that resolves to neither reaches
// every task rather than none.
func TestTaskIndex_OptionLayersAreAttributedToTheTasksThatReadThem(t *testing.T) {
	idx := newTaskIndexForTest(t, projectOptions(map[string][]string{
		"test":         {"fixtures/**"},
		"@fixture/go":  {"golden/**"},
		"unattributed": {"shared/**"},
		"go/extension": {"byPath/**"},
	}, "/assets/logo.svg"))
	every := []string{
		"build~compile", "build~describe", "build~generate", "lint~lint",
		"test~describe", "test~teardown", "test~test", "test~test-env",
	}
	cases := []struct {
		path string
		want []string
	}{
		{path: "libs/http/fixtures/case.json", want: []string{"test~describe", "test~teardown", "test~test", "test~test-env"}},
		{path: "libs/http/golden/out.txt", want: every},
		{path: "libs/http/shared/thing.txt", want: every},
		// A cross-project generate asset is folded into every job's key of the
		// declaring project, so every task of it reads the asset.
		{path: "assets/logo.svg", want: every},
	}
	for _, tc := range cases {
		if got := idx.TasksReadingPath("/libs/http", tc.path); !slices.Equal(got, tc.want) {
			t.Errorf("%s is read by %v, want %v", tc.path, got, tc.want)
		}
	}
}

// A step that declares commandLayerInputs false reads none of its project's
// command layers: a file only `options.test` or `options.@fixture/go:test`
// selects reaches the test steps that read the layer, never `test~describe`,
// which dependents name through `^describe`. The extension layer still reaches
// it, and a scope another declaring step reads the layer for keeps it.
func TestTaskIndex_AStepThatLeavesTheCommandLayerIsNotSeededByIt(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "session-written-input-keys",
		"a-command-layer-file-selects-only-the-steps-that-read-the-layer")
	leaving := func() *extensionmodel.ExtensionDescription {
		ext := taskIndexExtension()
		no := false
		ext.Jobs["test"].PipelineSteps[0].CommandLayerInputs = &no
		return ext
	}
	config := projectOptions(map[string][]string{
		"test":             {"fixtures/**"},
		"@fixture/go:test": {"qualified/**"},
		"@fixture/go":      {"golden/**"},
	})
	idx := NewTaskIndex(taskIndexWorkspace(t, config), []*extensionmodel.ExtensionDescription{leaving()}, nil)
	readers := []string{"test~teardown", "test~test", "test~test-env"}
	every := []string{
		"build~compile", "build~describe", "build~generate", "lint~lint",
		"test~describe", "test~teardown", "test~test", "test~test-env",
	}
	cases := []struct {
		path string
		want []string
	}{
		{path: "libs/http/fixtures/case.json", want: readers},
		{path: "libs/http/qualified/case.json", want: readers},
		{path: "libs/http/golden/out.txt", want: every},
	}
	for _, tc := range cases {
		if got := idx.TasksReadingPath("/libs/http", tc.path); !slices.Equal(got, tc.want) {
			t.Errorf("%s is read by %v, want %v", tc.path, got, tc.want)
		}
	}
	// Another manifest whose step of the same scope reads the layer keeps the
	// scope a reader.
	reading := &extensionmodel.ExtensionDescription{
		Name: "@fixture/other", RelPath: "other/extension",
		Tasks: map[string]extproto.TaskDefinition{"build-describe": {}},
		Jobs: map[string]*extensionmodel.JobDefinition{
			"test": {CommandName: "test", PipelineSteps: []extproto.PipelineStep{{ID: "describe", Task: "build-describe"}}},
		},
	}
	idx = NewTaskIndex(taskIndexWorkspace(t, config), []*extensionmodel.ExtensionDescription{leaving(), reading}, nil)
	want := []string{"test~describe", "test~teardown", "test~test", "test~test-env"}
	if got := idx.TasksReadingPath("/libs/http", "libs/http/fixtures/case.json"); !slices.Equal(got, want) {
		t.Errorf("with a second declaring step that reads the layer, fixtures are read by %v, want %v", got, want)
	}
}

// stackExtension is a second stack whose `test` steps the Go fixture's
// projects never run: a `graph` step its dependents name through `^graph`, and
// a `test` step that depends on `^test`, the Dart and Java shape.
func stackExtension() *extensionmodel.ExtensionDescription {
	return &extensionmodel.ExtensionDescription{
		Name:    "@fixture/dart",
		RelPath: "dart/extension",
		Tasks: map[string]extproto.TaskDefinition{
			"graph-run": {},
			"test-run":  {Inputs: map[string]extproto.TaskInputPort{"tests": {From: extproto.TaskInputFromProject, Files: []string{"test/**"}}}},
		},
		Jobs: map[string]*extensionmodel.JobDefinition{
			"test": {CommandName: "test", PipelineSteps: []extproto.PipelineStep{
				{ID: "graph", Task: "graph-run", DependsOn: []string{"^graph"}},
				{ID: "test", Task: "test-run", DependsOn: []string{"graph", "^test"}},
			}},
		},
	}
}

// A project's option layer claims only the tasks of commands the project may
// run: the Go project's `test` layer seeds none of the Dart stack's `test`
// steps, whose `^graph` would carry it to every dependent.
func TestTaskIndex_ALayerClaimsNoTaskOfACommandTheProjectDoesNotRun(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "selection-before-plan",
		"a-layer-claims-no-task-of-a-command-the-project-does-not-run")
	ws := workspacemodel.NewWorkspace("/workspace", nil, []*workspacemodel.Project{
		{ID: "/go/extension", Name: "@fixture/go", Path: "go/extension"},
		{ID: "/dart/extension", Name: "@fixture/dart", Path: "dart/extension"},
		{ID: "/libs/http", Name: "http", Path: "libs/http", Extensions: []string{"/go/extension"},
			Config: projectOptions(map[string][]string{"test": {"fixtures/**"}})},
	})
	idx := NewTaskIndex(ws, []*extensionmodel.ExtensionDescription{taskIndexExtension(), stackExtension()}, nil)
	want := []string{"test~describe", "test~teardown", "test~test", "test~test-env"}
	if got := idx.TasksReadingPath("/libs/http", "libs/http/fixtures/case.json"); !slices.Equal(got, want) {
		t.Errorf("fixtures are read by %v, want %v", got, want)
	}
}

// A `^` reference reaches a dependent only when a command that declares it may
// run there: the Dart stack's `^test` carries a moved `test~test` to a Dart
// dependent and to no Go dependent. TasksReachedFrom names no project and
// keeps the wide answer.
func TestTaskIndex_AStepReferenceReachesOnlyADependentThatMayRunItsCommand(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "selection-before-plan",
		"a-step-reference-reaches-only-a-dependent-that-may-run-its-command")
	ws := workspacemodel.NewWorkspace("/workspace", nil, []*workspacemodel.Project{
		{ID: "/go/extension", Name: "@fixture/go", Path: "go/extension"},
		{ID: "/dart/extension", Name: "@fixture/dart", Path: "dart/extension"},
		{ID: "/apps/go", Name: "go-app", Path: "apps/go", Extensions: []string{"/go/extension"}},
		{ID: "/apps/dart", Name: "dart-app", Path: "apps/dart", Extensions: []string{"/dart/extension"}},
	})
	idx := NewTaskIndex(ws, []*extensionmodel.ExtensionDescription{taskIndexExtension(), stackExtension()}, nil)
	ti := idx.(*taskIndex)
	moved := []string{"test~test"}
	if got := ti.TasksReachedIn("/apps/go", moved); len(got) != 0 {
		t.Errorf("a Go dependent runs %v when test~test moved, want nothing", got)
	}
	if got, want := ti.TasksReachedIn("/apps/dart", moved), []string{"test~teardown", "test~test"}; !slices.Equal(got, want) {
		t.Errorf("a Dart dependent runs %v when test~test moved, want %v", got, want)
	}
	if got := idx.TasksReachedFrom(moved); !slices.Contains(got, "test~test") {
		t.Errorf("TasksReachedFrom(%v) = %v, want the wide answer with test~test", moved, got)
	}
	// A project that moved whole carries to each dependent only what that
	// dependent may run: the Go `^describe` and `^generate` edges, never the
	// Dart `^graph` or `^test`.
	for _, scope := range ti.TasksReachedIn("/apps/go", nil) {
		if scope == "test~graph" {
			t.Errorf("a Go dependent of a whole project runs %s", scope)
		}
	}
}

// A project may declare an input ABOVE its own root, and several projects in
// this workspace do — `@putnami/cli` watches "../../**/putnami.json" and
// `@putnami/repository-checks` watches "git:**". The model seeds such a project from
// a file it does not own, so the index has to attribute that file to its tasks;
// answering "no task reads this" would drop the claim and leave the drift gate
// unrun over the very change it exists to watch.
//
// The reach is asymmetric on purpose. An extension manifest's `from: "project"`
// patterns are written once for every project that runs under it, so they stop
// at the project root: `libs/other/http.go` is not a source of `/libs/http`.
func TestTaskIndex_ADeclaredInputAboveTheProjectRootStillSelectsItsTasks(t *testing.T) {
	idx := newTaskIndexForTest(t, projectOptions(map[string][]string{
		"test": {"../../**/putnami.json", "git:**"},
	}))
	everyTestTask := []string{"test~describe", "test~teardown", "test~test", "test~test-env"}
	cases := []struct {
		path string
		want []string
	}{
		{path: "go/extension/putnami.json", want: everyTestTask},
		{path: "libs/other/deep/nested/putnami.json", want: everyTestTask},
		// `git:**` selects the whole repository, siblings and ancestors
		// included, and the cache hasher collects exactly that set.
		{path: "README.md", want: everyTestTask},
		// An extension's own project patterns do not escape the project root,
		// so another project's sources stay unread.
		{path: "libs/other/http.go", want: everyTestTask},
	}
	for _, tc := range cases {
		if got := idx.TasksReadingPath("/libs/http", tc.path); !slices.Equal(got, tc.want) {
			t.Errorf("%s is read by %v, want %v", tc.path, got, tc.want)
		}
	}
	// Without the declaration, nothing above the root is read at all: the
	// widening comes from the project's own layer, never from the manifest.
	bare := newTaskIndexForTest(t, nil)
	for _, path := range []string{"go/extension/putnami.json", "libs/other/http.go", "README.md"} {
		if got := bare.TasksReadingPath("/libs/http", path); got != nil {
			t.Errorf("without a declared input %s is read by %v, want nil", path, got)
		}
	}
}

// An extension project's tasks are named with that project's id, so a scope
// built from the extension-consumer edge keeps the consumer's jobs of THAT
// extension and not another extension's job of the same command and step.
func TestTaskIndex_TasksOfExtensionAreQualifiedByTheExtensionProject(t *testing.T) {
	idx := newTaskIndexForTest(t, nil)
	want := []string{
		"/go/extension#build~compile", "/go/extension#build~describe", "/go/extension#build~generate",
		"/go/extension#lint~lint", "/go/extension#test~describe", "/go/extension#test~teardown",
		"/go/extension#test~test", "/go/extension#test~test-env",
	}
	if got := idx.TasksOfExtension("/go/extension"); !slices.Equal(got, want) {
		t.Errorf("the extension declares %v, want %v", got, want)
	}
	if got := idx.TasksOfExtension("/libs/http"); got != nil {
		t.Errorf("a plain project declares %v, want nil", got)
	}
}

// A task builds what an extension's consumers execute unless every command that
// declares it is of a checking kind. A task one kindless command declares
// beside a checking one may, and so may a task the index attributes to no
// command. A qualified task is answered by its extension's commands. A closure
// read builds nothing in the project that carries it: it marks the files its
// dependents read, and a project that runs the task takes the task itself.
func TestTaskIndex_TasksBuildingRuntimeDropsWhatOnlyCheckingCommandsDeclare(t *testing.T) {
	checked := taskIndexExtension()
	checked.Jobs["build"].Traits.Kind = extproto.CommandKindFiles
	checked.Jobs["test"].Traits.Kind = extproto.CommandKindVerification
	checked.Jobs["lint"].Traits.Kind = extproto.CommandKindDiagnostics
	idx := NewTaskIndex(taskIndexWorkspace(t, nil), []*extensionmodel.ExtensionDescription{checked}, nil)

	tasks := []string{
		"/go/extension#build~compile", "/go/extension#test~test", "build~describe",
		"closure:test~test", "lint~lint", "test~describe", "test~test", "unknown~step",
	}
	want := []string{"/go/extension#build~compile", "build~describe", "unknown~step"}
	if got := idx.TasksBuildingRuntime(tasks); !slices.Equal(got, want) {
		t.Errorf("building tasks = %v, want %v", got, want)
	}

	plain := taskIndexExtension()
	plain.Name, plain.RelPath = "@fixture/plain", "plain/extension"
	idx = NewTaskIndex(taskIndexWorkspace(t, nil), []*extensionmodel.ExtensionDescription{checked, plain}, nil)
	want = []string{
		"/go/extension#build~compile", "build~describe", "lint~lint", "test~describe", "test~test", "unknown~step",
	}
	if got := idx.TasksBuildingRuntime(tasks); !slices.Equal(got, want) {
		t.Errorf("with a kindless extension, building tasks = %v, want %v", got, want)
	}
}

// The extension-consumer edge reaches a project for the tasks the extension may
// plan in it. A project that does not use the extension runs none of them. A
// command the workspace-once activation plans runs once for the workspace, in no
// project. A task the index attributes to no command stays, so a scope it cannot
// answer for is never narrowed away.
func TestTaskIndex_TasksPlannedInKeepsTheTasksTheExtensionMayPlanInTheProject(t *testing.T) {
	ext := taskIndexExtension()
	ext.Jobs["workspace-sync"] = &extensionmodel.JobDefinition{CommandName: "workspace-sync", Activation: workspaceOnceActivation}
	ws := workspacemodel.NewWorkspace("/workspace", nil, []*workspacemodel.Project{
		{ID: "/go/extension", Name: "@fixture/go", Path: "go/extension"},
		{ID: "/libs/http", Name: "http", Path: "libs/http", Extensions: []string{"/go/extension"}},
		{ID: "/docs/site", Name: "site", Path: "docs/site"},
	})
	idx := NewTaskIndex(ws, []*extensionmodel.ExtensionDescription{ext}, nil)
	if idx == nil {
		t.Fatal("NewTaskIndex returned nil for a workspace with one manifest")
	}
	every := idx.TasksOfExtension("/go/extension")
	if !slices.Contains(every, "/go/extension#workspace-sync") {
		t.Fatalf("the extension declares %v, want the workspace-once command among them", every)
	}
	var perProject []string
	for _, task := range every {
		if task != "/go/extension#workspace-sync" {
			perProject = append(perProject, task)
		}
	}

	if got := idx.TasksPlannedIn("/libs/http", every); !slices.Equal(got, perProject) {
		t.Errorf("a project that uses the extension plans %v, want %v", got, perProject)
	}
	if got := idx.TasksPlannedIn("/docs/site", every); len(got) != 0 {
		t.Errorf("a project that does not use the extension plans %v, want none", got)
	}
	removed := []string{"/go/extension#package~docker"}
	if got := idx.TasksPlannedIn("/docs/site", removed); !slices.Equal(got, removed) {
		t.Errorf("a task no command of the index declares answered %v, want it kept %v", got, removed)
	}
	if got := idx.TasksPlannedIn("/no/such/project", every); !slices.Equal(got, every) {
		t.Errorf("an unknown project answered %v, want every task %v", got, every)
	}
}

// A published build pinned by the name of a workspace project carries no
// RelPath: its tasks are still named with the id of the project it replaces,
// so a consumer that names that project by path keeps the pinned build's jobs.
func TestTaskIndex_APinnedBuildIsQualifiedByTheProjectItReplaces(t *testing.T) {
	ext := taskIndexExtension()
	ext.RelPath, ext.PinnedOver = "", "go/extension"
	idx := NewTaskIndex(taskIndexWorkspace(t, nil), []*extensionmodel.ExtensionDescription{ext}, nil)
	if idx == nil {
		t.Fatal("NewTaskIndex returned nil for a workspace with one pinned build")
	}
	got := idx.TasksOfExtension("/go/extension")
	if !slices.Contains(got, "/go/extension#build~compile") || !slices.Contains(got, "/go/extension#test~test") {
		t.Errorf("the pinned build declares %v, want tasks qualified by /go/extension", got)
	}
}

// A run that loaded no extension gets a nil INTERFACE, never a pointer inside
// one: an index that answered "no task reads this" for every path would select
// nothing at all.
func TestNewTaskIndex_WithoutExtensionsIsANilInterface(t *testing.T) {
	if idx := NewTaskIndex(taskIndexWorkspace(t, nil), nil, nil); idx != nil {
		t.Errorf("NewTaskIndex without extensions = %#v, want a nil interface", idx)
	}
}

// A file a `closure` port selects is read by every dependent running that
// task, transitively: the closure scope reaches the dependent's task and
// travels on, which a `^` reference never does.
func TestTaskIndex_AClosureReadTravelsToEveryDependent(t *testing.T) {
	idx := newTaskIndexForTest(t, nil)
	reading := idx.TasksReadingPath("/libs/http", "libs/http/conf/.env.yaml")
	if !slices.Contains(reading, closureScopePrefix+"test~test") {
		t.Fatalf("conf/.env.yaml is read by %v, want the closure scope of test~test", reading)
	}
	reached := idx.TasksReachedFrom(reading)
	for _, want := range []string{closureScopePrefix + "test~test", "test~test", "test~teardown"} {
		if !slices.Contains(reached, want) {
			t.Errorf("a dependent reaches %v, want %s", reached, want)
		}
	}
	// A plain source file carries no closure scope.
	if reached := idx.TasksReachedFrom(idx.TasksReadingPath("/libs/http", "libs/http/http_test.go")); len(reached) != 0 {
		t.Errorf("a test file reaches %v in a dependent, want nothing", reached)
	}
}

// An extension project's runtime files are recognized from its
// runtime.prepare.inputs, test files excluded.
func TestTaskIndex_ReadsAsExtensionRuntime(t *testing.T) {
	ext := taskIndexExtension()
	ext.Runtime = &extensionmodel.RuntimeDefinition{Prepare: &extproto.RuntimePrepare{Inputs: []string{"cmd/**", "tools/**"}}}
	idx := NewTaskIndex(taskIndexWorkspace(t, nil), []*extensionmodel.ExtensionDescription{ext}, nil)
	cases := map[string]bool{
		"go/extension/tools/versions.json": true,
		"go/extension/cmd/run.go":          true,
		"go/extension/cmd/run_test.go":     false,
		"go/extension/README.md":           false,
		"libs/http/tools/versions.json":    false,
	}
	for path, want := range cases {
		project := "/go/extension"
		if path == "libs/http/tools/versions.json" {
			project = "/libs/http"
		}
		if got := idx.ReadsAsExtensionRuntime(project, path); got != want {
			t.Errorf("ReadsAsExtensionRuntime(%s, %s) = %t, want %t", project, path, got, want)
		}
	}
}

// A putnami.verdict-policy.json file is read only by a task one of whose
// patterns names it in its last segment. A pattern by type (`**/*.json`) or by
// directory (`git:**`), an input selector without a matcher, an option layer,
// a generate asset directory and a runtime input that do not name it leave it
// out. A task the workspace-once activation plans answers for no project: it
// runs on every impacted run, whatever changed.
func TestTaskIndex_AVerdictPolicyIsReadOnlyByATaskThatNamesIt(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "a-verdict-policy-is-no-build-input",
		"only-a-task-that-names-a-verdict-policy-reads-it")
	ext := taskIndexExtension()
	ext.Tasks["config-check"] = extproto.TaskDefinition{Inputs: map[string]extproto.TaskInputPort{
		"config":     {From: extproto.TaskInputFromProject, Files: []string{"**/*.json"}},
		"repository": {From: extproto.TaskInputFromProject, Files: []string{"git:**"}},
		"embeds":     {From: extproto.TaskInputFromProject, Files: []string{"go-embed:build"}},
	}}
	ext.Tasks["policy-check"] = extproto.TaskDefinition{Inputs: map[string]extproto.TaskInputPort{
		"policy": {From: extproto.TaskInputFromProject, Files: []string{"**/putnami.verdict-policy.json"}},
	}}
	ext.Tasks["root-policy-check"] = extproto.TaskDefinition{Inputs: map[string]extproto.TaskInputPort{
		"policy": {From: extproto.TaskInputFromWorkspace, Files: []string{"putnami.verdict-policy.json"}},
	}}
	ext.Tasks["policy-gate"] = extproto.TaskDefinition{Inputs: map[string]extproto.TaskInputPort{
		"policy": {From: extproto.TaskInputFromWorkspace, Files: []string{"**/putnami.verdict-policy.json"}},
	}}
	ext.Jobs["validate"] = &extensionmodel.JobDefinition{CommandName: "validate", PipelineSteps: []extproto.PipelineStep{
		{ID: "config", Task: "config-check"},
		{ID: "policy", Task: "policy-check"},
		{ID: "root-policy", Task: "root-policy-check"},
	}}
	ext.Jobs["validate-workspace"] = &extensionmodel.JobDefinition{
		CommandName: "validate-workspace", Activation: workspaceOnceActivation,
		PipelineSteps: []extproto.PipelineStep{{ID: "verdict-policy", Task: "policy-gate"}},
	}
	ext.Runtime = &extensionmodel.RuntimeDefinition{Prepare: &extproto.RuntimePrepare{Inputs: []string{"**"}}}
	config := projectOptions(map[string][]string{
		"test": {"**/*.json"},
		"lint": {"policy/putnami.verdict-policy.json"},
	}, "/shared/assets")
	idx := NewTaskIndex(taskIndexWorkspace(t, config), []*extensionmodel.ExtensionDescription{ext}, nil)

	for path, want := range map[string][]string{
		"libs/http/putnami.verdict-policy.json":        {"validate~policy"},
		"libs/http/policy/putnami.verdict-policy.json": {"lint~lint", "validate~policy"},
		"putnami.verdict-policy.json":                  {"validate~root-policy"},
		"libs/putnami.verdict-policy.json":             nil,
		"shared/assets/putnami.verdict-policy.json":    nil,
	} {
		if got := idx.TasksReadingPath("/libs/http", path); !slices.Equal(got, want) {
			t.Errorf("%s is read by %v, want %v", path, got, want)
		}
	}
	// The same patterns read every other file, so the cases above prove a rule
	// and not a pattern that matches nothing.
	for _, path := range []string{"libs/http/settings.json", "libs/http/policy/settings.json"} {
		if got := idx.TasksReadingPath("/libs/http", path); !slices.Contains(got, "validate~config") || !slices.Contains(got, "test~test") {
			t.Errorf("%s is read by %v, want validate~config and test~test among them", path, got)
		}
	}
	if got := idx.TasksReadingPath("/libs/http", "shared/assets/logo.svg"); !slices.Contains(got, "validate~config") {
		t.Errorf("a generate asset is read by %v, want every task", got)
	}
	if !idx.ReadsAsExtensionRuntime("/go/extension", "go/extension/tools/versions.json") {
		t.Error("a runtime input outside the rule is not read as the runtime")
	}
	if idx.ReadsAsExtensionRuntime("/go/extension", "go/extension/putnami.verdict-policy.json") {
		t.Error("a verdict policy is read as the extension runtime by a pattern that does not name it")
	}
}

// A command that depends on another across the dependency closure
// (`^client-generate`) runs in a dependent because the prerequisite moved in
// a project it depends on, and the prerequisite travels on, so a project
// further up the closure runs it too.
func TestTaskIndex_AClosureDependencyReachesTheDependentCommandAndTravelsOn(t *testing.T) {
	lint := taskIndexExtension()
	lint.Jobs["lint"].CommandDependsOn = []string{"^client-generate"}
	clientgen := &extensionmodel.ExtensionDescription{
		Name: "@fixture/clientgen",
		Tasks: map[string]extproto.TaskDefinition{"client-go": {Inputs: map[string]extproto.TaskInputPort{
			"contract": {From: extproto.TaskInputFromProject, Files: []string{"clientgen.json"}},
		}}},
		Jobs: map[string]*extensionmodel.JobDefinition{
			"client-generate": {CommandName: "client-generate", PipelineSteps: []extproto.PipelineStep{{ID: "go", Task: "client-go"}}},
		},
	}
	idx := NewTaskIndex(taskIndexWorkspace(t, nil), []*extensionmodel.ExtensionDescription{lint, clientgen}, nil)
	if idx == nil {
		t.Fatal("NewTaskIndex returned nil")
	}
	if got, want := idx.TasksReachedFrom([]string{"client-generate~go"}), []string{"client-generate~go", "lint~lint"}; !slices.Equal(got, want) {
		t.Errorf("client-generate~go reaches %v, want %v", got, want)
	}
	if got := idx.TasksReachedFrom([]string{"lint~lint"}); len(got) != 0 {
		t.Errorf("lint~lint reaches %v, want nothing: the dependency points from client-generate to lint", got)
	}
}
