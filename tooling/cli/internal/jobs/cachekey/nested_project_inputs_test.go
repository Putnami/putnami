package cachekey

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	jobmodel "go.putnami.dev/cli/model/jobs"
	extproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/repotest"
	"go.putnami.dev/tooling/cli/internal/store"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// nestedFixture is a service project with a client project nested in it, and
// an app that depends on the service.
type nestedFixture struct {
	ws               *workspace.Workspace
	svc, client, app *workspace.Project
	// edits counts the edits moves made, so no two write the same bytes.
	edits int
}

func newNestedFixture(t *testing.T) *nestedFixture {
	t.Helper()
	root := t.TempDir()
	svc := &workspace.Project{ID: "/svc", Name: "svc", Path: "svc"}
	client := &workspace.Project{ID: "/svc/client", Name: "client", Path: "svc/client"}
	app := &workspace.Project{ID: "/app", Name: "app", Path: "app", Dependencies: []string{"svc"}}
	ws := workspace.NewWorkspace(root, &wsproto.Config{}, []*workspace.Project{svc, client, app})
	ws.Graph = workspace.BuildGraph(ws.Projects)
	writeProjectFile(t, root, "svc", "main.go", "package main\n")
	writeProjectFile(t, root, "svc", "conf/app.yaml", "a: 1\n")
	writeProjectFile(t, root, "svc", "client/go.mod", "module example.com/client\n")
	writeProjectFile(t, root, "svc", "client/client.go", "package client\n")
	writeProjectFile(t, root, "svc", "client/conf/app.yaml", "b: 1\n")
	writeProjectFile(t, root, "app", "main.go", "package main\n")
	return &nestedFixture{ws: ws, svc: svc, client: client, app: app}
}

// nestedJob is the job of a one-task extension whose task reads inputs, in
// project.
func nestedJob(project *workspace.Project, inputs map[string]extension.TaskInputPort) *jobmodel.ScheduledJob {
	ext := &extension.ExtensionDescription{
		Name:    "@test/nested",
		Tasks:   map[string]extension.TaskDefinition{"check": {Inputs: inputs}},
		Runtime: &extension.RuntimeDefinition{InputSelectors: []string{"sel:build"}},
	}
	derived := extension.DeriveTaskCacheKey(inputs)
	return &jobmodel.ScheduledJob{
		Project:   project,
		Extension: ext,
		Step:      &extension.PipelineStep{Task: "check"},
		JobDef: &extension.JobDefinition{
			Name: "lint~check", CommandName: "lint", ExtensionName: ext.Name, Cache: true,
			TaskCachePolicy: &extension.TaskCachePolicy{Key: &derived},
		},
	}
}

// key computes job's key in a fresh CacheManager whose resolver answers
// listed, so no memoized digest predates the edit under test.
func (f *nestedFixture) key(t *testing.T, job *jobmodel.ScheduledJob, listed map[string][]string) string {
	t.Helper()
	key, err := f.keyErr(job, listed)
	if err != nil {
		t.Fatalf("compute key: %v", err)
	}
	return key
}

func (f *nestedFixture) keyErr(job *jobmodel.ScheduledJob, listed map[string][]string) (string, error) {
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(f.ws.Root, ".putnami", "store")))
	cache.SetInputResolver(listingResolver(listed))
	return ComputeJobCacheHash(f.ws, job, nil, nil, cache, nil)
}

// moves reports whether editing rel, a workspace-relative file, moves job's
// key.
func (f *nestedFixture) moves(t *testing.T, job *jobmodel.ScheduledJob, rel string) bool {
	t.Helper()
	before := f.key(t, job, nil)
	path := filepath.Join(f.ws.Root, filepath.FromSlash(rel))
	f.edits++
	writeTestFile(t, path, fmt.Sprintf("// edit %d of %s\n", f.edits, rel))
	return f.key(t, job, nil) != before
}

func TestAProjectPatternStopsAtANestedProjectRoot(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "nested-project-inputs", "a-project-pattern-stops-at-a-nested-project-root")
	f := newNestedFixture(t)
	job := nestedJob(f.svc, map[string]extension.TaskInputPort{
		"sources": {From: extension.TaskInputFromProject, Files: []string{"**/*.go", "**/*.yaml"}},
	})
	if f.moves(t, job, "svc/client/client.go") {
		t.Error("an edit inside the nested project moved the enclosing key")
	}
	if f.moves(t, job, "svc/client/new/added.go") {
		t.Error("a file added inside the nested project moved the enclosing key")
	}
	if !f.moves(t, job, "svc/main.go") {
		t.Error("an edit of the enclosing project's own source left its key")
	}
	files, _ := KeyFilePatterns(f.ws, job, nil)
	if !strings.Contains(strings.Join(files, ","), "!client/**") {
		t.Errorf("KeyFilePatterns = %v, want the stop !client/**", files)
	}
	// The nested project keys its own files as before.
	nested := nestedJob(f.client, map[string]extension.TaskInputPort{
		"sources": {From: extension.TaskInputFromProject, Files: []string{"**/*.go"}},
	})
	if !f.moves(t, nested, "svc/client/client.go") {
		t.Error("an edit of the nested project left its own key")
	}
}

func TestAPatternThatNamesANestedRootReadsIt(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "nested-project-inputs", "a-pattern-that-names-a-nested-root-reads-it")
	f := newNestedFixture(t)
	job := nestedJob(f.svc, map[string]extension.TaskInputPort{
		"sources": {From: extension.TaskInputFromProject, Files: []string{"**/*.go", "client/**/*.go"}},
	})
	if !f.moves(t, job, "svc/client/client.go") {
		t.Error("an edit below the root the pattern names left the key")
	}
}

func TestAPortThatDeclaresNestedProjectsReadsBelowThem(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "nested-project-inputs", "a-port-that-declares-nested-projects-reads-below-them")
	f := newNestedFixture(t)
	job := nestedJob(f.svc, map[string]extension.TaskInputPort{
		"sources": {From: extension.TaskInputFromProject, Files: []string{"**/*.go"}, NestedProjects: true},
	})
	if !f.moves(t, job, "svc/client/client.go") {
		t.Error("an edit below a nested root a port declares left the key")
	}
}

func TestAClosureMemberStopsAtItsOwnNestedRoots(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "nested-project-inputs", "a-closure-member-stops-at-its-own-nested-roots")
	f := newNestedFixture(t)
	job := nestedJob(f.app, map[string]extension.TaskInputPort{
		"config": {From: extproto.TaskInputFromClosure, Files: []string{"**/*.yaml"}},
	})
	if f.moves(t, job, "svc/client/conf/app.yaml") {
		t.Error("an edit below a closure member's nested root moved the dependent's key")
	}
	if !f.moves(t, job, "svc/conf/app.yaml") {
		t.Error("an edit of the closure member's own file left the dependent's key")
	}
	declared := nestedJob(f.app, map[string]extension.TaskInputPort{
		"config": {From: extproto.TaskInputFromClosure, Files: []string{"**/*.yaml"}, NestedProjects: true},
	})
	if !f.moves(t, declared, "svc/client/conf/app.yaml") {
		t.Error("an edit below a nested root a closure port declares left the dependent's key")
	}
}

func TestASelectorAnswerBelowAnUndeclaredNestedRootFailsTheTask(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "nested-project-inputs", "a-selector-answer-below-an-undeclared-nested-root-fails-the-task")
	f := newNestedFixture(t)
	listed := map[string][]string{"svc": {"main.go", "client/client.go"}}
	job := nestedJob(f.svc, map[string]extension.TaskInputPort{
		"decisions": {From: extension.TaskInputFromProject, Files: []string{"sel:build"}},
	})
	_, err := f.keyErr(job, listed)
	if err == nil || !errors.Is(err, store.ErrInputSelector) ||
		!strings.Contains(err.Error(), "client/client.go") || !strings.Contains(err.Error(), "nestedProjects") {
		t.Fatalf("key error = %v, want an input selector error naming client/client.go and nestedProjects", err)
	}
	if _, err := f.keyErr(job, map[string][]string{"svc": {"main.go"}}); err != nil {
		t.Fatalf("an answer above every nested root failed: %v", err)
	}
	declared := nestedJob(f.svc, map[string]extension.TaskInputPort{
		"decisions": {From: extension.TaskInputFromProject, Files: []string{"sel:build"}, NestedProjects: true},
	})
	before, err := f.keyErr(declared, listed)
	if err != nil {
		t.Fatalf("a declaring task failed: %v", err)
	}
	writeProjectFile(t, f.ws.Root, "svc", "client/client.go", "package client // edited\n")
	if after, _ := f.keyErr(declared, listed); after == before {
		t.Error("an edit of a listed file below a declared nested root left the key")
	}
}

// The Go nested-module case, class B2 of the go.work unchanged-run ADR: a workload's lints, which
// read `**/*.go` of the module and of its dependency closure, the seed
// included, are not keyed by a generated client module nested in it.
func TestAProjectPatternStopsAtANestedGoModuleProject(t *testing.T) {
	repotest.Require(t)
	spectest.Proves(t, "cli/workspace-discovery-selection", "nested-project-inputs", "a-project-pattern-stops-at-a-nested-go-module-project")
	repoRoot := findJobsRepoRoot(t)
	goExtension := extension.LoadExtensionFromDir(filepath.Join(repoRoot, "go", "extension"), "/go/extension")
	if goExtension == nil {
		t.Fatal("load real Go extension manifest")
	}
	goExtension.LocalSource = false
	goExtension.RelPath = "go/extension"
	pinInstalledTree(t, goExtension)
	for _, taskName := range []string{"lint-staticcheck", "lint-golangci-readonly", "build-tidy-check", "build-generate", "build-compile"} {
		t.Run(taskName, func(t *testing.T) {
			f := newNestedFixture(t)
			writeProjectFile(t, f.ws.Root, "svc", "go.mod", "module example.com/svc\n")
			derived := extension.DeriveTaskCacheKey(goExtension.Tasks[taskName].Inputs)
			job := &jobmodel.ScheduledJob{
				Project:   f.svc,
				Extension: goExtension,
				Step:      &extension.PipelineStep{Task: taskName},
				JobDef: &extension.JobDefinition{
					Name: "lint~" + taskName, CommandName: "lint", ExtensionName: goExtension.Name, Cache: true,
					TaskCachePolicy: &extension.TaskCachePolicy{Key: &derived},
				},
			}
			if f.moves(t, job, "svc/client/client.go") {
				t.Error("a write into the nested client module moved the workload's key")
			}
			if !f.moves(t, job, "svc/main.go") {
				t.Error("an edit of the workload's own source left its key")
			}
		})
	}
}

// A root a pattern of the task names is a declared read: an input selector
// that lists a file below it does not fail the task.
func TestASelectorAnswerBelowANamedNestedRootKeepsTheTask(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "nested-project-inputs", "a-pattern-that-names-a-nested-root-reads-it")
	f := newNestedFixture(t)
	job := nestedJob(f.svc, map[string]extension.TaskInputPort{
		"embeds": {From: extension.TaskInputFromProject, Files: []string{"sel:build", "client/**"}},
	})
	if _, err := f.keyErr(job, map[string][]string{"svc": {"client/client.go"}}); err != nil {
		t.Fatalf("a selector answer below a named nested root failed: %v", err)
	}
}

// The readers that must agree with the key, the write-reach scan and the
// portable inputs, stop each closure member at its own nested roots too.
func TestClosureReadersStopWhereTheKeyStops(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "nested-project-inputs", "a-closure-member-stops-at-its-own-nested-roots")
	f := newNestedFixture(t)
	job := nestedJob(f.app, map[string]extension.TaskInputPort{
		"sources": {From: extproto.TaskInputFromClosure, Files: []string{"**/*.go"}},
	})
	inputs := KeyInputs{Workspace: f.ws, Resolver: listingResolver(nil)}
	nested := filepath.Join(f.ws.Root, "svc", "client", "client.go")
	if inputs.ReadsAny(job, []string{nested}) {
		t.Error("the write-reach scan reads a nested client file the closure key stops before")
	}
	if !inputs.ReadsAny(job, []string{filepath.Join(f.ws.Root, "svc", "main.go")}) {
		t.Error("the write-reach scan misses a closure member's own file")
	}
	portable, err := PortableInputs(f.ws, []*jobmodel.ScheduledJob{job}, nil, listingResolver(nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range portable.Tasks {
		for _, file := range task.Files {
			if strings.HasPrefix(file, "svc/client/") {
				t.Errorf("portable inputs hold %s, below a nested root the key stops at", file)
			}
		}
	}
}

// An exclusion that leaves the project, such as !../**, removes no directory
// of the selection: a write in the project still reaches it.
func TestAnExclusionAboveTheProjectRemovesNoDirectory(t *testing.T) {
	f := newNestedFixture(t)
	job := nestedJob(f.svc, map[string]extension.TaskInputPort{
		"sources": {From: extension.TaskInputFromProject, Files: []string{"**/*.go", "!../**"}},
	})
	inputs := KeyInputs{Workspace: f.ws, Resolver: listingResolver(nil)}
	if !inputs.ReadsAny(job, []string{filepath.Join(f.ws.Root, "svc", "main.go")}) {
		t.Error("an exclusion above the project hid the project's own file from the write-reach scan")
	}
	if inputs.ReadsAny(job, []string{filepath.Join(f.ws.Root, "svc", "client", "client.go")}) {
		t.Error("the write-reach scan reads below the stopped nested root")
	}
}

// A task that declares nestedProjects is never failed by the check, even when
// the project excludes a nested root in its own filePatterns.
func TestADeclaringTaskWithAProjectExclusionOfANestedRootKeys(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "nested-project-inputs", "a-port-that-declares-nested-projects-reads-below-them")
	f := newNestedFixture(t)
	if err := json.Unmarshal([]byte(`{"options":{"lint":{"filePatterns":["!client/**"]}}}`), &f.svc.Config); err != nil {
		t.Fatal(err)
	}
	job := nestedJob(f.svc, map[string]extension.TaskInputPort{
		"sources": {From: extension.TaskInputFromProject, Files: []string{"sel:build"}, NestedProjects: true},
	})
	if _, err := f.keyErr(job, map[string][]string{"svc": {"client/client.go"}}); err != nil {
		t.Fatalf("a declaring task failed the nested-root check: %v", err)
	}
}
