package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
)

// selectorIndexExtension declares one build task whose project input names
// sel:build beside a plain source pattern. Its build command runs in a project
// that lists the extension, as discovery fills a job's extension in.
func selectorIndexExtension() *extensionmodel.ExtensionDescription {
	return &extensionmodel.ExtensionDescription{
		Name:    "@test/selectors",
		RelPath: "go/extension",
		Tasks: map[string]extproto.TaskDefinition{
			"compile": {Inputs: map[string]extproto.TaskInputPort{
				"sources": {From: extproto.TaskInputFromProject, Files: []string{"src/**", "sel:build", "!src/gen/**"}},
			}},
		},
		Jobs: map[string]*extensionmodel.JobDefinition{
			"build": {
				CommandName: "build", Name: "build", ExtensionName: "@test/selectors", ExtensionPath: "go/extension",
				PipelineSteps: []extproto.PipelineStep{{ID: "compile", Task: "compile"}},
			},
		},
		Runtime: &extensionmodel.RuntimeDefinition{InputSelectors: []string{"sel:build"}},
	}
}

// selectorIndexWorkspace is taskIndexWorkspace with libs/http listing the
// selector extension by its path ID.
func selectorIndexWorkspace(t *testing.T) *workspacemodel.Workspace {
	t.Helper()
	ws := taskIndexWorkspace(t, nil)
	ws.ProjectByID("/libs/http").Extensions = []string{"/go/extension"}
	return ws
}

// fakeMatcher answers every selector with one listing and one basis set, and
// records each query and each priming call.
type fakeMatcher struct {
	files   []string
	content []string
	failed  bool
	asked   []InputSelectorQuery
	primed  [][]InputSelectorQuery
}

func (m *fakeMatcher) SelectsInput(query InputSelectorQuery, rel string) bool {
	m.asked = append(m.asked, query)
	if m.failed {
		return true
	}
	return slices.Contains(m.files, rel) || slices.Contains(m.content, rel)
}

func (m *fakeMatcher) PrimeInputs(queries []InputSelectorQuery) {
	m.primed = append(m.primed, queries)
}

// A path the selector's answer lists or its basis selects is read by the task
// that names the selector, whether the path still exists or not; any other
// path is not, and a selector the extension cannot expand selects every path.
func TestInputSelectorSelectsChangedAndDeletedTargets(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "session-written-input-keys", "go-embed-selector-selects-changed-and-deleted-targets")
	inputs := &fakeMatcher{files: []string{"assets/removed.sql"}, content: []string{"lib/source.txt"}}
	idx := NewTaskIndex(selectorIndexWorkspace(t), []*extensionmodel.ExtensionDescription{selectorIndexExtension()}, inputs)
	for path, want := range map[string][]string{
		"libs/http/assets/removed.sql":   {"build~compile"},
		"libs/http/lib/source.txt":       {"build~compile"},
		"libs/http/src/main.txt":         {"build~compile"},
		"libs/http/assets/unrelated.txt": nil,
	} {
		if got := idx.TasksReadingPath("/libs/http", path); !slices.Equal(got, want) {
			t.Errorf("%s is read by %v, want %v", path, got, want)
		}
	}
	want := InputSelectorQuery{Extension: "@test/selectors", Dir: "/workspace/libs/http", Selector: "sel:build", Patterns: []string{"src/**", "!src/gen/**"}}
	if len(inputs.asked) == 0 || !queryEqual(inputs.asked[0], want) {
		t.Errorf("the index asked %+v, want %+v", inputs.asked, want)
	}
	failed := &fakeMatcher{failed: true}
	idx = NewTaskIndex(selectorIndexWorkspace(t), []*extensionmodel.ExtensionDescription{selectorIndexExtension()}, failed)
	if got := idx.TasksReadingPath("/libs/http", "libs/http/assets/unrelated.txt"); !slices.Equal(got, []string{"build~compile"}) {
		t.Errorf("a failed expansion selects %v, want the task", got)
	}
	idx = NewTaskIndex(selectorIndexWorkspace(t), []*extensionmodel.ExtensionDescription{selectorIndexExtension()}, nil)
	if got := idx.TasksReadingPath("/libs/http", "libs/http/assets/unrelated.txt"); !slices.Equal(got, []string{"build~compile"}) {
		t.Errorf("an index without a matcher selects %v, want the task", got)
	}
}

// Impact asks the extensions once for the selectors of every project a
// changed path falls in, and for no other project.
func TestInputSelectorImpactPrimesTheChangedProjects(t *testing.T) {
	inputs := &fakeMatcher{}
	idx := NewTaskIndex(selectorIndexWorkspace(t), []*extensionmodel.ExtensionDescription{selectorIndexExtension()}, inputs)
	primer, ok := idx.(interface{ PrimeChangedPaths(paths []string) })
	if !ok {
		t.Fatal("the task index does not prime changed paths")
	}
	primer.PrimeChangedPaths([]string{"libs/http/a.txt", "libs/http/b.txt", "README.md"})
	if len(inputs.primed) != 1 || len(inputs.primed[0]) != 1 || inputs.primed[0][0].Dir != "/workspace/libs/http" {
		t.Fatalf("priming calls = %+v, want one query for libs/http", inputs.primed)
	}
	inputs.primed = nil
	primer.PrimeChangedPaths([]string{"README.md"})
	if len(inputs.primed) != 0 {
		t.Fatalf("a change outside every project primed %+v", inputs.primed)
	}
}

// A selector takes part only in a project the planner may run its command in:
// one that lists the extension and holds one of the command's activation
// files. Elsewhere it reads nothing, even when its extension cannot answer,
// and the index asks the extension nothing for it. Where it takes part, an
// answer that fails still reads every path.
func TestInputSelectorReadsNothingInAProjectItsExtensionCannotPlan(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "session-written-input-keys",
		"a-selector-reads-nothing-in-a-project-its-extension-cannot-plan")
	root := t.TempDir()
	for _, dir := range []string{"libs/http", "libs/bare", "libs/pub"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"libs/http/go.mod", "libs/pub/go.mod"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte("module x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ws := workspacemodel.NewWorkspace(root, nil, []*workspacemodel.Project{
		{ID: "/go/extension", Name: "@fixture/go", Path: "go/extension"},
		{ID: "/libs/http", Name: "http", Path: "libs/http", Extensions: []string{"/go/extension"}},
		{ID: "/libs/bare", Name: "bare", Path: "libs/bare", Extensions: []string{"@test/selectors"}},
		{ID: "/libs/pub", Name: "pub", Path: "libs/pub"},
	})
	ext := selectorIndexExtension()
	ext.Jobs["build"].ActivationFiles = []string{"go.mod"}
	for name, inputs := range map[string]InputSelectorMatcher{"a failed answer": &fakeMatcher{failed: true}, "no matcher": nil} {
		idx := NewTaskIndex(ws, []*extensionmodel.ExtensionDescription{ext}, inputs)
		for project, want := range map[string][]string{
			"/libs/http": {"build~compile"},
			"/libs/bare": nil,
			"/libs/pub":  nil,
		} {
			path := ws.ProjectByID(project).Path + "/notes.txt"
			if got := idx.TasksReadingPath(project, path); !slices.Equal(got, want) {
				t.Errorf("%s: %s is read by %v, want %v", name, path, got, want)
			}
		}
		if got := idx.TasksReadingPath("/libs/http", "libs/http/src/main.go"); !slices.Equal(got, []string{"build~compile"}) {
			t.Errorf("%s: a source the task's own pattern selects is read by %v, want the task", name, got)
		}
	}
	inputs := &fakeMatcher{}
	idx := NewTaskIndex(ws, []*extensionmodel.ExtensionDescription{ext}, inputs)
	idx.(interface{ PrimeChangedPaths(paths []string) }).PrimeChangedPaths(
		[]string{"libs/http/notes.txt", "libs/bare/notes.txt", "libs/pub/notes.txt"})
	if len(inputs.primed) != 1 || len(inputs.primed[0]) != 1 || inputs.primed[0][0].Dir != filepath.Join(root, "libs/http") {
		t.Fatalf("priming calls = %+v, want one query for libs/http", inputs.primed)
	}
	for _, project := range []string{"/libs/bare", "/libs/pub"} {
		idx.TasksReadingPath(project, ws.ProjectByID(project).Path+"/notes.txt")
	}
	for _, query := range inputs.asked {
		if query.Dir != filepath.Join(root, "libs/http") {
			t.Errorf("the index asked %+v, a project the extension cannot plan", query)
		}
	}
}

func queryEqual(a, b InputSelectorQuery) bool {
	return a.Extension == b.Extension && a.Dir == b.Dir && a.Selector == b.Selector && slices.Equal(a.Patterns, b.Patterns)
}

// A project decision of an enclosing project reads a file below a project
// nested in it through its input selector: a change that adds such a file
// selects the enclosing project's decision step, and that step alone, while a
// nested file neither the selector nor any pattern of the enclosing project
// selects reaches it not at all. The impact pass primes the enclosing
// project's selectors with the nested project's.
func TestInputSelectorOfAnEnclosingProjectSelectsANestedPath(t *testing.T) {
	ext := &extensionmodel.ExtensionDescription{
		Name:    "@test/decisions",
		RelPath: "go/extension",
		Tasks: map[string]extproto.TaskDefinition{
			"compile": {Inputs: map[string]extproto.TaskInputPort{
				"sources": {From: extproto.TaskInputFromProject, Files: []string{"src/**"}},
			}},
			"project-decisions-validate": {Inputs: map[string]extproto.TaskInputPort{
				"decisions": {From: extproto.TaskInputFromProject, Files: []string{"decisions:project"}},
			}},
		},
		Jobs: map[string]*extensionmodel.JobDefinition{
			"build": {
				CommandName: "build", Name: "build", ExtensionName: "@test/decisions", ExtensionPath: "go/extension",
				PipelineSteps: []extproto.PipelineStep{{ID: "compile", Task: "compile"}},
			},
			"validate": {
				CommandName: "validate", Name: "validate", ExtensionName: "@test/decisions", ExtensionPath: "go/extension",
				PipelineSteps: []extproto.PipelineStep{{ID: "decisions", Task: "project-decisions-validate"}},
			},
		},
		Runtime: &extensionmodel.RuntimeDefinition{InputSelectors: []string{"decisions:project"}},
	}
	ws := workspacemodel.NewWorkspace("/workspace", nil, []*workspacemodel.Project{
		{ID: "/go/extension", Name: "@fixture/go", Path: "go/extension"},
		{ID: "/svc", Name: "svc", Path: "svc", Extensions: []string{"/go/extension"}},
		{ID: "/svc/client", Name: "client", Path: "svc/client"},
	})
	inputs := &fakeMatcher{content: []string{"client/api/new.go"}}
	idx := NewTaskIndex(ws, []*extensionmodel.ExtensionDescription{ext}, inputs)
	opts := workspacemodel.ChangeImpactOptions{Tasks: idx}

	got := workspacemodel.TraceChangeImpact(ws, []string{"svc/client/api/new.go"}, opts)
	if ids := impactProjectIDs(got.Projects); !slices.Equal(ids, []string{"/svc"}) {
		t.Fatalf("a file the enclosing decision reads selected %v, want [/svc]", ids)
	}
	if scope := got.Trace.ScopeOf("/svc"); !slices.Equal(scope, []string{"validate~decisions"}) {
		t.Errorf("scoped /svc to %v, want its decision step alone", scope)
	}
	if seeds := got.Trace.Seeds["/svc"]; len(seeds) != 1 || seeds[0].Kind != workspacemodel.ImpactSeedEnclosingProject || seeds[0].Via != "svc" {
		t.Errorf("seeds of /svc = %+v, want one enclosing-project claim via svc", seeds)
	}
	if got := workspacemodel.TraceChangeImpact(ws, []string{"svc/client/notes.txt"}, opts); len(got.Projects) != 0 {
		t.Errorf("a nested file nothing of /svc reads selected %v", impactProjectIDs(got.Projects))
	}
	got = workspacemodel.TraceChangeImpact(ws, []string{"svc/src/main.go"}, opts)
	if scope := got.Trace.ScopeOf("/svc"); !slices.Equal(impactProjectIDs(got.Projects), []string{"/svc"}) || !slices.Equal(scope, []string{"build~compile"}) {
		t.Errorf("a file of /svc itself selected %v scoped to %v, want /svc scoped to build~compile", impactProjectIDs(got.Projects), scope)
	}

	inputs.primed = nil
	idx.(interface{ PrimeChangedPaths(paths []string) }).PrimeChangedPaths([]string{"svc/client/api/new.go"})
	if len(inputs.primed) != 1 || len(inputs.primed[0]) != 1 || inputs.primed[0][0].Dir != "/workspace/svc" {
		t.Errorf("priming calls = %+v, want one query for the enclosing svc", inputs.primed)
	}
}

// nestedTaskIndexWorkspace is libs/http holding a nested fixture project, and
// a service that depends on libs/http, both under the Go-shaped manifest.
func nestedTaskIndexWorkspace() *workspacemodel.Workspace {
	return workspacemodel.NewWorkspace("/workspace", nil, []*workspacemodel.Project{
		{ID: "/go/extension", Name: "@fixture/go", Path: "go/extension"},
		{ID: "/libs/http", Name: "http", Path: "libs/http", Extensions: []string{"/go/extension"}},
		{ID: "/libs/http/internal/fixture", Name: "fixture", Path: "libs/http/internal/fixture"},
		{ID: "/apps/service", Name: "service", Path: "apps/service", Extensions: []string{"/go/extension"},
			Dependencies: []string{"/libs/http"}},
	})
}

// declaringNestedProjects returns ext with every project and closure port of
// its tasks declaring nestedProjects.
func declaringNestedProjects(ext *extensionmodel.ExtensionDescription) *extensionmodel.ExtensionDescription {
	for name, task := range ext.Tasks {
		inputs := make(map[string]extproto.TaskInputPort, len(task.Inputs))
		for port, input := range task.Inputs {
			if input.From == extproto.TaskInputFromProject || input.From == extproto.TaskInputFromClosure {
				input.NestedProjects = true
			}
			inputs[port] = input
		}
		task.Inputs = inputs
		ext.Tasks[name] = task
	}
	return ext
}

// A `from: project` pattern of the enclosing project, such as `**/*.go`, stops
// at the root of a project nested in it, as its key does: an edit there selects
// no task of the enclosing project. A port that declares nestedProjects reads
// below the root: the enclosing project runs those tasks, and its `^describe`
// edge reaches the dependent.
func TestEnclosingProjectPatternReadsANestedSourceOnlyByDeclaration(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "nested-project-inputs",
		"an-edit-in-a-nested-project-selects-no-undeclared-enclosing-task")
	ws := nestedTaskIndexWorkspace()
	idx := NewTaskIndex(ws, []*extensionmodel.ExtensionDescription{taskIndexExtension()}, nil)
	got := workspacemodel.TraceChangeImpact(ws, []string{"libs/http/internal/fixture/fixture.go"}, workspacemodel.ChangeImpactOptions{Tasks: idx})
	if ids := impactProjectIDs(got.Projects); len(ids) != 0 {
		t.Fatalf("a nested Go source no enclosing task declares selected %v, want none", ids)
	}
	got = workspacemodel.TraceChangeImpact(ws, []string{"libs/http/client.go"}, workspacemodel.ChangeImpactOptions{Tasks: idx})
	if ids := impactProjectIDs(got.Projects); !slices.Equal(ids, []string{"/apps/service", "/libs/http"}) {
		t.Fatalf("a source of the enclosing project itself selected %v, want [/apps/service /libs/http]", ids)
	}

	spectest.Proves(t, "cli/workspace-discovery-selection", "nested-project-inputs",
		"an-edit-in-a-nested-project-selects-a-declaring-enclosing-task")
	idx = NewTaskIndex(ws, []*extensionmodel.ExtensionDescription{declaringNestedProjects(taskIndexExtension())}, nil)
	got = workspacemodel.TraceChangeImpact(ws, []string{"libs/http/internal/fixture/fixture.go"}, workspacemodel.ChangeImpactOptions{Tasks: idx})
	if ids := impactProjectIDs(got.Projects); !slices.Equal(ids, []string{"/apps/service", "/libs/http"}) {
		t.Fatalf("a nested Go source the enclosing tasks declare selected %v, want [/apps/service /libs/http]", ids)
	}
	if scope := got.Trace.ScopeOf("/libs/http"); !slices.Contains(scope, "build~describe") || !slices.Contains(scope, "lint~lint") {
		t.Errorf("scoped /libs/http to %v, want the tasks its **/*.go ports declare", scope)
	}
	if edge := got.Trace.Edges["/apps/service"]; edge.From != "/libs/http" || edge.Kind != workspacemodel.ImpactEdgeDependency {
		t.Errorf("edge into /apps/service = %+v, want a dependency edge from /libs/http", edge)
	}
}

// A pattern that names a nested root reads below it: a project option layer
// that names the nested project selects its command's tasks for an edit there.
func TestEnclosingProjectLayerThatNamesANestedRootReadsIt(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "nested-project-inputs",
		"a-pattern-that-names-a-nested-root-reads-it")
	ws := nestedTaskIndexWorkspace()
	for _, p := range ws.Projects {
		if p.ID == "/libs/http" {
			p.Config = &wsproto.ProjectConfig{}
			if err := json.Unmarshal([]byte(`{"options":{"lint":{"filePatterns":["internal/fixture/**"]}}}`), p.Config); err != nil {
				t.Fatal(err)
			}
		}
	}
	idx := NewTaskIndex(ws, []*extensionmodel.ExtensionDescription{taskIndexExtension()}, nil)
	got := workspacemodel.TraceChangeImpact(ws, []string{"libs/http/internal/fixture/fixture.go"}, workspacemodel.ChangeImpactOptions{Tasks: idx})
	if scope := got.Trace.ScopeOf("/libs/http"); !slices.Contains(scope, "lint~lint") {
		t.Fatalf("scoped /libs/http to %v, want lint~lint, whose layer names the nested root", scope)
	}
}

// A `closure` port of the enclosing project that declares nestedProjects and
// selects a file of a nested project reads it in the enclosing project, and
// the closure scope travels to every dependent that runs the task. Without the
// declaration it stops at the nested root.
func TestEnclosingProjectClosurePortTravelsToDependents(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "nested-project-inputs",
		"a-closure-member-stops-at-its-own-nested-roots")
	for _, declared := range []bool{false, true} {
		ext := taskIndexExtension()
		task := ext.Tasks["test-exec"]
		inputs := make(map[string]extproto.TaskInputPort, len(task.Inputs))
		for name, port := range task.Inputs {
			inputs[name] = port
		}
		inputs["config"] = extproto.TaskInputPort{From: extproto.TaskInputFromClosure, Files: []string{"**/conf/.env.yaml"}, NestedProjects: declared}
		task.Inputs = inputs
		ext.Tasks["test-exec"] = task
		ws := nestedTaskIndexWorkspace()
		idx := NewTaskIndex(ws, []*extensionmodel.ExtensionDescription{ext}, nil)
		got := workspacemodel.TraceChangeImpact(ws, []string{"libs/http/internal/fixture/conf/.env.yaml"}, workspacemodel.ChangeImpactOptions{Tasks: idx})

		if !declared {
			if ids := impactProjectIDs(got.Projects); len(ids) != 0 {
				t.Fatalf("an undeclared nested closure file selected %v, want none", ids)
			}
			continue
		}
		if ids := impactProjectIDs(got.Projects); !slices.Equal(ids, []string{"/apps/service", "/libs/http"}) {
			t.Fatalf("a nested closure file selected %v, want [/apps/service /libs/http]", ids)
		}
		if scope := got.Trace.ScopeOf("/libs/http"); !slices.Contains(scope, closureScopePrefix+"test~test") {
			t.Errorf("scoped /libs/http to %v, want the closure scope of test~test", scope)
		}
		if scope := got.Trace.ScopeOf("/apps/service"); !slices.Contains(scope, "test~test") {
			t.Errorf("scoped /apps/service to %v, want test~test through the closure", scope)
		}
	}
}
