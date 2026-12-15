package planner

import (
	"slices"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
)

// A command that depends on one step of another command
// plans the whole prerequisite command, depends on that step and reads its
// files, and runs after the command's other leaves through order-only edges.
// The fixtures follow the two language builds clientgen reads: a Go build whose
// describe writes the contract (generate → describe → compile, and infra after
// generate and describe), with describe removed for a library, and a
// TypeScript build without a describe step.

// stepDependencyGoBuild is a Go-like build. Its describe step runs only for a
// project that is not a library. The condition stands in for the Go
// extension's activation gate, which reads the project's go.mod.
func stepDependencyGoBuild(name string) *extensionmodel.ExtensionDescription {
	return &extensionmodel.ExtensionDescription{
		Name: name,
		Jobs: map[string]*extensionmodel.JobDefinition{
			"build": {
				ExtensionName: name,
				Name:          "build",
				PipelineSteps: []extensionmodel.PipelineStep{
					{ID: "generate", Task: "build-generate", DependsOn: []string{"^generate"}},
					{ID: "describe", Task: "build-describe", DependsOn: []string{"^describe", "generate"}, If: "project.type != 'library'"},
					{ID: "compile", Task: "build-compile", DependsOn: []string{"describe"}},
					{ID: "infra", Task: "build-infra", DependsOn: []string{"generate", "describe"}},
				},
			},
		},
		Tasks: map[string]extensionmodel.TaskDefinition{
			"build-generate": {Kind: "command", Command: "run"},
			"build-describe": {Kind: "command", Command: "run"},
			"build-compile":  {Kind: "command", Command: "run"},
			"build-infra":    {Kind: "command", Command: "run"},
		},
	}
}

// stepDependencyTypeScriptBuild is a TypeScript-like build: no describe step.
func stepDependencyTypeScriptBuild() *extensionmodel.ExtensionDescription {
	return &extensionmodel.ExtensionDescription{
		Name: "@putnami/typescript",
		Jobs: map[string]*extensionmodel.JobDefinition{
			"build": {
				ExtensionName: "@putnami/typescript",
				Name:          "build",
				PipelineSteps: []extensionmodel.PipelineStep{
					{ID: "generate", Task: "ts-generate", DependsOn: []string{"^generate"}},
					{ID: "transpile", Task: "ts-transpile", DependsOn: []string{"generate"}},
					{ID: "infra", Task: "ts-infra", DependsOn: []string{"generate", "transpile"}},
				},
			},
		},
		Tasks: map[string]extensionmodel.TaskDefinition{
			"ts-generate":  {Kind: "command", Command: "run"},
			"ts-transpile": {Kind: "command", Command: "run"},
			"ts-infra":     {Kind: "command", Command: "run"},
		},
	}
}

// stepDependencyClientgen is a clientgen-like command with two root steps
// that depends on dependsOn.
func stepDependencyClientgen(dependsOn ...string) *extensionmodel.ExtensionDescription {
	return &extensionmodel.ExtensionDescription{
		Name: "@putnami/clientgen",
		Jobs: map[string]*extensionmodel.JobDefinition{
			"clientgen": {
				ExtensionName:    "@putnami/clientgen",
				Name:             "clientgen",
				CommandDependsOn: dependsOn,
				PipelineSteps: []extensionmodel.PipelineStep{
					{ID: "generate-go", Task: "clientgen-go"},
					{ID: "generate-ts", Task: "clientgen-ts"},
				},
			},
		},
		Tasks: map[string]extensionmodel.TaskDefinition{
			"clientgen-go": {Kind: "command", Command: "run"},
			"clientgen-ts": {Kind: "command", Command: "run"},
		},
	}
}

// planClientgen plans clientgen for a Go app, a Go library and a TypeScript
// app, each a clientgen provider.
func planClientgen(t *testing.T, extensions []*extensionmodel.ExtensionDescription, goExtensions ...string) []*jobmodel.ScheduledJob {
	t.Helper()
	if len(goExtensions) == 0 {
		goExtensions = []string{"@putnami/go"}
	}
	projects := []*workspacemodel.Project{
		{ID: "/go/app", Name: "go/app", Path: "go/app", Type: "app", Extensions: append(append([]string(nil), goExtensions...), "@putnami/clientgen")},
		{ID: "/go/lib", Name: "go/lib", Path: "go/lib", Type: "library", Extensions: append(append([]string(nil), goExtensions...), "@putnami/clientgen")},
		{ID: "/ts/app", Name: "ts/app", Path: "ts/app", Type: "app", Extensions: []string{"@putnami/typescript", "@putnami/clientgen"}},
	}
	ws := workspacemodel.NewWorkspace("", nil, projects)
	ws.Name = "step-dependency"
	planned, err := Plan(ws, []string{"clientgen"}, projects, extensions, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	return planned
}

// assertClientgenWaitsFor checks that both clientgen roots of project depend
// on exactly reads and are ordered, without depending, after exactly after.
// The fixtures declare no resources, so no write serialization adds an edge.
func assertClientgenWaitsFor(t *testing.T, planned []*jobmodel.ScheduledJob, project string, reads, after []string) {
	t.Helper()
	for _, step := range []string{"generate-go", "generate-ts"} {
		key := project + ":clientgen~" + step
		job := scheduledJobByKey(planned, key)
		if job == nil {
			t.Fatalf("%s not planned; jobs=%v", key, jobKeys(planned))
		}
		if !slices.Equal(job.DependsOn, reads) {
			t.Errorf("%s deps = %v, want %v", key, job.DependsOn, reads)
		}
		if !slices.Equal(job.SerializeAfter, after) {
			t.Errorf("%s order-only edges = %v, want %v", key, job.SerializeAfter, after)
		}
	}
}

// TestPlan_StepDependencyReadsOneStepAndRunsAfterTheCommand pins the clientgen
// shape: each root depends on describe and generate where the plan holds them,
// and is ordered after compile and infra, the build's leaves, without depending
// on them. The plan holds the same jobs as with a bare dependency on build.
func TestPlan_StepDependencyReadsOneStepAndRunsAfterTheCommand(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "dependency-plan", "a-step-dependency-reads-one-step-and-runs-after-the-command")
	steps := planClientgen(t, []*extensionmodel.ExtensionDescription{
		stepDependencyGoBuild("@putnami/go"), stepDependencyTypeScriptBuild(),
		stepDependencyClientgen("build~generate", "build~describe"),
	})
	assertClientgenWaitsFor(t, steps, "/go/app",
		[]string{"/go/app:build~describe", "/go/app:build~generate"},
		[]string{"/go/app:build~compile", "/go/app:build~infra"})
	assertClientgenWaitsFor(t, steps, "/go/lib",
		[]string{"/go/lib:build~generate"},
		[]string{"/go/lib:build~compile", "/go/lib:build~infra"})
	assertClientgenWaitsFor(t, steps, "/ts/app",
		[]string{"/ts/app:build~generate"},
		[]string{"/ts/app:build~infra"})
	for _, key := range []string{"/go/app:build~compile", "/go/app:build~infra", "/go/lib:build~compile", "/ts/app:build~infra"} {
		if scheduledJobByKey(steps, key) == nil {
			t.Errorf("%s not planned: a step dependency plans the whole command; jobs=%v", key, jobKeys(steps))
		}
	}

	whole := planClientgen(t, []*extensionmodel.ExtensionDescription{
		stepDependencyGoBuild("@putnami/go"), stepDependencyTypeScriptBuild(),
		stepDependencyClientgen("build"),
	})
	if !slices.Equal(jobKeys(steps), jobKeys(whole)) {
		t.Errorf("planned jobs with build~generate and build~describe = %v, want the jobs of a bare build %v",
			jobKeys(steps), jobKeys(whole))
	}
	// A bare command keeps depending on every leaf step of the command.
	assertClientgenWaitsFor(t, whole, "/go/app", []string{"/go/app:build~compile", "/go/app:build~infra"}, nil)
	assertClientgenWaitsFor(t, whole, "/go/lib", []string{"/go/lib:build~compile", "/go/lib:build~infra"}, nil)
	assertClientgenWaitsFor(t, whole, "/ts/app", []string{"/ts/app:build~infra"}, nil)
}

// TestPlan_StepDependencyOnAStepThePlanDoesNotHoldKeepsTheOrder pins that a
// named step the prerequisite command does not run for the project adds no
// dependency, while the command is still planned and the dependent still runs
// after its leaves: the library's build removes describe, and the TypeScript
// build has none.
func TestPlan_StepDependencyOnAStepThePlanDoesNotHoldKeepsTheOrder(t *testing.T) {
	t.Parallel()
	planned := planClientgen(t, []*extensionmodel.ExtensionDescription{
		stepDependencyGoBuild("@putnami/go"), stepDependencyTypeScriptBuild(),
		stepDependencyClientgen("build~describe"),
	})
	assertClientgenWaitsFor(t, planned, "/go/app",
		[]string{"/go/app:build~describe"},
		[]string{"/go/app:build~compile", "/go/app:build~infra"})
	assertClientgenWaitsFor(t, planned, "/go/lib", nil, []string{"/go/lib:build~compile", "/go/lib:build~infra"})
	assertClientgenWaitsFor(t, planned, "/ts/app", nil, []string{"/ts/app:build~infra"})
	if scheduledJobByKey(planned, "/ts/app:build~generate") == nil {
		t.Errorf("/ts/app:build~generate not planned; jobs=%v", jobKeys(planned))
	}
}

// TestPlan_StepDependencyMatchesEachExtensionThatRunsTheStep pins the
// namespaced case: when two extensions contribute build to one project, each
// runs its steps under its own plan name, and the dependent waits for the
// named step of every extension that runs it.
func TestPlan_StepDependencyMatchesEachExtensionThatRunsTheStep(t *testing.T) {
	t.Parallel()
	planned := planClientgen(t, []*extensionmodel.ExtensionDescription{
		stepDependencyGoBuild("@putnami/go"), stepDependencyGoBuild("@acme/go"), stepDependencyTypeScriptBuild(),
		stepDependencyClientgen("build~describe"),
	}, "@putnami/go", "@acme/go")
	assertClientgenWaitsFor(t, planned, "/go/app", []string{
		"/go/app:build~@acme/go~describe",
		"/go/app:build~@putnami/go~describe",
	}, []string{
		"/go/app:build~@acme/go~compile", "/go/app:build~@acme/go~infra",
		"/go/app:build~@putnami/go~compile", "/go/app:build~@putnami/go~infra",
	})
	assertClientgenWaitsFor(t, planned, "/go/lib", nil, []string{
		"/go/lib:build~@acme/go~compile", "/go/lib:build~@acme/go~infra",
		"/go/lib:build~@putnami/go~compile", "/go/lib:build~@putnami/go~infra",
	})
}

// TestResolveCommandDeps_StepDependency pins the edge rule on a hand-built
// plan: a root step depends on the job that is the named step of the named
// command in its own project, is ordered after the command's other leaves in
// that project, and gets no edge to another project or another command. A leaf
// the step already depends on gets no order-only edge.
func TestResolveCommandDeps_StepDependency(t *testing.T) {
	t.Parallel()
	app := &workspacemodel.Project{ID: "/app", Name: "app", Path: "app"}
	other := &workspacemodel.Project{ID: "/other", Name: "other", Path: "other"}
	dependent := &jobmodel.ScheduledJob{Project: app, JobDef: &extensionmodel.JobDefinition{
		Name: "clientgen~generate-go", CommandName: "clientgen", StepID: "generate-go",
		CommandDependsOn: []string{"build~describe"},
	}}
	leafReader := &jobmodel.ScheduledJob{Project: app, JobDef: &extensionmodel.JobDefinition{
		Name: "publish~upload", CommandName: "publish", StepID: "upload",
		CommandDependsOn: []string{"build~compile"},
	}}
	jobs := []*jobmodel.ScheduledJob{
		{Project: app, JobDef: &extensionmodel.JobDefinition{Name: "build~describe", CommandName: "build", StepID: "describe"}},
		{Project: app, JobDef: &extensionmodel.JobDefinition{Name: "build~compile", CommandName: "build", StepID: "compile", DependsOn: []string{"build~describe"}}},
		{Project: app, JobDef: &extensionmodel.JobDefinition{Name: "package~describe", CommandName: "package", StepID: "describe"}},
		{Project: other, JobDef: &extensionmodel.JobDefinition{Name: "build~describe", CommandName: "build", StepID: "describe"}},
		{Project: other, JobDef: &extensionmodel.JobDefinition{Name: "build~compile", CommandName: "build", StepID: "compile", DependsOn: []string{"build~describe"}}},
		dependent, leafReader,
	}
	resolveCommandDeps(jobs, computeCommandLeaves(jobs), nil)
	if want := []string{"/app:build~describe"}; !slices.Equal(dependent.DependsOn, want) {
		t.Errorf("deps = %v, want %v", dependent.DependsOn, want)
	}
	if want := []string{"/app:build~compile"}; !slices.Equal(dependent.SerializeAfter, want) {
		t.Errorf("order-only edges = %v, want %v", dependent.SerializeAfter, want)
	}
	if want := []string{"/app:build~compile"}; !slices.Equal(leafReader.DependsOn, want) {
		t.Errorf("a dependency on a leaf: deps = %v, want %v", leafReader.DependsOn, want)
	}
	if len(leafReader.SerializeAfter) != 0 {
		t.Errorf("a dependency on a leaf: order-only edges = %v, want none beside the dependency", leafReader.SerializeAfter)
	}
}

// A step dependency never waits for a finalizer, as a bare command dependency
// never waits for one.
func TestResolveCommandDeps_StepDependencySkipsAFinalizer(t *testing.T) {
	t.Parallel()
	app := &workspacemodel.Project{ID: "/app", Name: "app", Path: "app"}
	dependent := &jobmodel.ScheduledJob{Project: app, JobDef: &extensionmodel.JobDefinition{
		Name: "clientgen~generate-go", CommandName: "clientgen", StepID: "generate-go",
		CommandDependsOn: []string{"build~teardown"},
	}}
	teardown := &jobmodel.ScheduledJob{
		Project: app,
		JobDef:  &extensionmodel.JobDefinition{Name: "build~teardown", CommandName: "build", StepID: "teardown"},
		Step: &extensionmodel.PipelineStep{
			ID: "teardown", Task: "teardown", RunOn: extensionproto.StepRunOnFinally,
			Finalizes: &extensionproto.FinalizesRelation{Producer: "setup", Consumers: []string{"compile"}},
		},
	}
	jobs := []*jobmodel.ScheduledJob{teardown, dependent}
	resolveCommandDeps(jobs, computeCommandLeaves(jobs), nil)
	if len(dependent.DependsOn) != 0 || len(dependent.SerializeAfter) != 0 {
		t.Fatalf("deps = %v, order-only edges = %v, want none", dependent.DependsOn, dependent.SerializeAfter)
	}
}
