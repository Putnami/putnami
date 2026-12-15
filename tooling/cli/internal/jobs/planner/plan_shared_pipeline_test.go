package planner

import (
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/repotest"
	"go.putnami.dev/tooling/cli/internal/store"
)

// Shared executions over the build and test pipelines.
//
// The fixture mirrors the Go `build` and `test` pipelines, because their shape
// is the decision: build's generate follows a tidy, test's generate follows a
// config merge, and neither producer declares a write. Describe and the
// compile and test steps follow generate and read the gen tree it writes.

func pipelineProbeExtension() *extensionmodel.ExtensionDescription {
	enabled := true
	deterministic := func() *extensionmodel.TaskCachePolicy {
		return &extensionmodel.TaskCachePolicy{Enabled: &enabled, Deterministic: true}
	}
	inputs := func(params ...string) map[string]extensionmodel.TaskInputPort {
		ports := map[string]extensionmodel.TaskInputPort{
			"sources": {From: "project", Files: []string{"**/*.go", "!**/*_test.go"}},
		}
		for _, param := range params {
			ports[param] = extensionmodel.TaskInputPort{From: "params"}
		}
		return ports
	}
	configMerge := func(file string) extensionmodel.TaskDefinition {
		return extensionmodel.TaskDefinition{
			Kind: "command", Command: "probe", Args: []string{"config-merge", file}, Cwd: "{projectRoot}",
			Inputs: map[string]extensionmodel.TaskInputPort{"config": {From: "project", Files: []string{"putnami.json"}}},
			Cache:  deterministic(),
			Declares: &extensionmodel.TaskDeclaration{Outputs: map[string]extensionmodel.DeclaredOutput{
				"env": {
					Kind: extensionmodel.OutputKindFile, Root: extensionmodel.OutputRootProject,
					Path: ".gen/conf/" + file, OptionalEmpty: true,
				},
			}},
		}
	}
	task := func(args string, writes, reads []string, declares *extensionmodel.TaskDeclaration, params ...string) extensionmodel.TaskDefinition {
		def := extensionmodel.TaskDefinition{
			Kind: "command", Command: "probe", Args: []string{args}, Cwd: "{projectRoot}",
			Inputs:   inputs(params...),
			Cache:    deterministic(),
			Declares: declares,
		}
		for _, id := range writes {
			def.Writes = append(def.Writes, extensionmodel.ResourceRef{ID: id})
		}
		for _, id := range reads {
			def.Reads = append(def.Reads, extensionmodel.ResourceRef{ID: id})
		}
		return def
	}
	tidy := extensionmodel.TaskDefinition{
		Kind: "command", Command: "probe", Args: []string{"tidy"}, Cwd: "{projectRoot}",
		Inputs: map[string]extensionmodel.TaskInputPort{"modules": {From: "project", Files: []string{"go.mod"}}},
		Cache:  &extensionmodel.TaskCachePolicy{Enabled: &enabled, NoOutput: true},
	}
	testTask := task("test", nil, []string{cachekey.GenResourceID}, nil)
	testTask.Inputs["tests"] = extensionmodel.TaskInputPort{From: "project", Files: []string{"**/*_test.go"}}

	command := func(name string, steps ...extensionmodel.PipelineStep) *extensionmodel.JobDefinition {
		return &extensionmodel.JobDefinition{
			ExtensionName: "@test/pipeline", Name: name, Kind: "command", Command: "probe", Cache: true,
			PipelineSteps: steps,
		}
	}
	return &extensionmodel.ExtensionDescription{
		Name:    "@test/pipeline",
		Version: "1.0.0",
		Jobs: map[string]*extensionmodel.JobDefinition{
			"build": command("build",
				extensionmodel.PipelineStep{ID: "config-merge", Task: "probe-config-merge", DependsOn: []string{"^config-merge"}},
				extensionmodel.PipelineStep{ID: "tidy", Task: "probe-tidy", DependsOn: []string{"^tidy", "config-merge"}},
				extensionmodel.PipelineStep{ID: "generate", Task: "probe-generate", DependsOn: []string{"^generate", "tidy"}},
				extensionmodel.PipelineStep{ID: "describe", Task: "probe-describe", DependsOn: []string{"^describe", "generate"}},
				extensionmodel.PipelineStep{ID: "compile", Task: "probe-compile", DependsOn: []string{"describe"}},
			),
			"test": command("test",
				extensionmodel.PipelineStep{ID: "config-merge", Task: "probe-config-merge-test", DependsOn: []string{"^config-merge"}},
				extensionmodel.PipelineStep{ID: "generate", Task: "probe-generate", DependsOn: []string{"^generate", "config-merge"}},
				extensionmodel.PipelineStep{ID: "describe", Task: "probe-describe", DependsOn: []string{"^describe", "generate"}},
				extensionmodel.PipelineStep{ID: "test", Task: "probe-test", DependsOn: []string{"describe"}},
			),
		},
		Tasks: map[string]extensionmodel.TaskDefinition{
			"probe-config-merge":      configMerge(".env.yaml"),
			"probe-config-merge-test": configMerge(".env.test.yaml"),
			"probe-tidy":              tidy,
			"probe-generate": task("generate", []string{cachekey.GenResourceID}, nil,
				probeDirectoryOutput(".gen", ".gen/conf"), "mode"),
			"probe-describe": task("describe", []string{"clients"}, []string{cachekey.GenResourceID},
				probeDirectoryOutput("clients"), "race"),
			"probe-compile": task("compile", []string{"dist"}, []string{cachekey.GenResourceID},
				probeDirectoryOutput("dist")),
			"probe-test": testTask,
		},
	}
}

// pipelineProbeProjects is an app that depends on a library, so the
// cross-project `^` references are part of every case.
func pipelineProbeProjects() []*workspacemodel.Project {
	return []*workspacemodel.Project{
		{ID: "/lib", Name: "lib", Path: "lib", Extensions: []string{"@test/pipeline"}},
		{ID: "/app", Name: "app", Path: "app", Dependencies: []string{"lib"}, Extensions: []string{"@test/pipeline"}},
	}
}

func planPipelineProbe(
	t *testing.T,
	commands []string,
	ext *extensionmodel.ExtensionDescription,
	projects []*workspacemodel.Project,
) []*jobmodel.ScheduledJob {
	t.Helper()
	ws := testWorkspace(t.TempDir(), projects...)
	planned, err := Plan(ws, commands, projects, []*extensionmodel.ExtensionDescription{ext}, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("Plan %v: %v", commands, err)
	}
	return planned
}

// probeDirectoryOutput declares one project-rooted directory output that cedes
// the excluded subpaths.
func probeDirectoryOutput(path string, excludes ...string) *extensionmodel.TaskDeclaration {
	return &extensionmodel.TaskDeclaration{Outputs: map[string]extensionmodel.DeclaredOutput{
		"out": {Kind: extensionmodel.OutputKindDirectory, Root: extensionmodel.OutputRootProject, Path: path, Excludes: excludes},
	}}
}

// setStepBinding binds one input of one pipeline step without mutating the
// fixture's other commands.
func setStepBinding(ext *extensionmodel.ExtensionDescription, command, step, port string, binding extensionmodel.InputBinding) {
	def := *ext.Jobs[command]
	def.PipelineSteps = append([]extensionmodel.PipelineStep(nil), def.PipelineSteps...)
	for i := range def.PipelineSteps {
		if def.PipelineSteps[i].ID != step {
			continue
		}
		with := map[string]extensionmodel.InputBinding{port: binding}
		for name, existing := range def.PipelineSteps[i].With {
			with[name] = existing
		}
		def.PipelineSteps[i].With = with
	}
	ext.Jobs[command] = &def
}

func requirePlanKey(t *testing.T, byKey map[string]*jobmodel.ScheduledJob, key string) *jobmodel.ScheduledJob {
	t.Helper()
	job := byKey[key]
	if job == nil {
		t.Fatalf("plan does not contain %s; it holds %v", key, sortedPlanKeys(byKey))
	}
	return job
}

func sortedPlanKeys(byKey map[string]*jobmodel.ScheduledJob) []string {
	keys := make([]string, 0, len(byKey))
	for key := range byKey {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// planAncestors returns every node job waits for, through functional and
// ordering edges.
func planAncestors(byKey map[string]*jobmodel.ScheduledJob, job *jobmodel.ScheduledJob) map[string]bool {
	seen := make(map[string]bool)
	stack := append(append([]string(nil), job.DependsOn...), job.SerializeAfter...)
	for len(stack) > 0 {
		key := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[key] {
			continue
		}
		seen[key] = true
		if producer := byKey[key]; producer != nil {
			stack = append(stack, producer.DependsOn...)
			stack = append(stack, producer.SerializeAfter...)
		}
	}
	return seen
}

// planOrdered reports whether one of a and b waits for the other.
func planOrdered(byKey map[string]*jobmodel.ScheduledJob, a, b *jobmodel.ScheduledJob) bool {
	return planAncestors(byKey, a)[b.Key()] || planAncestors(byKey, b)[a.Key()]
}

// planShape is a plan's nodes, their functional and ordering edges and their
// shared execution ids, for comparing two plans.
func planShape(planned []*jobmodel.ScheduledJob) map[string]string {
	shape := make(map[string]string, len(planned))
	for _, job := range planned {
		shape[job.Key()] = fmt.Sprintf("dependsOn=%v serializeAfter=%v shared=%q",
			job.DependsOn, job.SerializeAfter, job.SharedExecution())
	}
	return shape
}

// requireShared fails unless the two nodes are one shared execution that
// leader leads: the follower runs after it.
func requireShared(t *testing.T, byKey map[string]*jobmodel.ScheduledJob, leaderKey, followerKey string) {
	t.Helper()
	leader := requirePlanKey(t, byKey, leaderKey)
	follower := requirePlanKey(t, byKey, followerKey)
	if leader.SharedExecution() == "" || leader.SharedExecution() != follower.SharedExecution() {
		t.Errorf("%s and %s are not one shared execution: %q, %q",
			leaderKey, followerKey, leader.SharedExecution(), follower.SharedExecution())
		return
	}
	if !slices.Contains(follower.SerializeAfter, leaderKey) {
		t.Errorf("%s does not run after its leader %s: serializeAfter %v", followerKey, leaderKey, follower.SerializeAfter)
	}
}

// TestSharedExecutions_BuildAndTestRunOneGenerateAndOneDescribe is the payload:
// a plan with both commands executes one generate and one describe per
// project. The follower takes its leader's place in the write order, so
// nothing on the test side waits for build's compile, and the readers of that
// place wait for the follower.
func TestSharedExecutions_BuildAndTestRunOneGenerateAndOneDescribe(t *testing.T) {
	t.Parallel()
	planned := planPipelineProbe(t, []string{"test", "build"}, pipelineProbeExtension(), pipelineProbeProjects())
	byKey := JobsByPlanKey(planned)

	for _, project := range []string{"/lib", "/app"} {
		for _, step := range []string{"generate", "describe"} {
			requireShared(t, byKey, project+":build~"+step, project+":test~"+step)
		}
		// The leader runs after the follower's config merge, through an
		// ordering edge only.
		generate := requirePlanKey(t, byKey, project+":build~generate")
		if !slices.Contains(generate.SerializeAfter, project+":test~config-merge") {
			t.Errorf("%s does not run after the test config merge: serializeAfter %v", generate.Key(), generate.SerializeAfter)
		}
		if slices.Contains(generate.DependsOn, project+":test~config-merge") {
			t.Errorf("%s depends on the test config merge: %v", generate.Key(), generate.DependsOn)
		}
		for key := range planAncestors(byKey, requirePlanKey(t, byKey, project+":test~test")) {
			if byKey[key] != nil && byKey[key].DisplayName() == "build~compile" {
				t.Errorf("%s:test~test waits for %s", project, key)
			}
		}
		compile := requirePlanKey(t, byKey, project+":build~compile")
		if !planAncestors(byKey, compile)[project+":test~generate"] {
			t.Errorf("%s reads the gen tree before the follower %s:test~generate captures it", compile.Key(), project)
		}
	}
}

// TestSharedExecutions_SingleCommandPlansAreUnchanged pins that a plan with one
// of the two commands has no shared execution and keeps its functional edges:
// there is no second command to share with.
func TestSharedExecutions_SingleCommandPlansAreUnchanged(t *testing.T) {
	t.Parallel()
	want := map[string]map[string][]string{
		"test": {
			"/lib:test~config-merge": {},
			"/lib:test~generate":     {"/lib:test~config-merge"},
			"/lib:test~describe":     {"/lib:test~generate"},
			"/lib:test~test":         {"/lib:test~describe"},
			"/app:test~config-merge": {"/lib:test~config-merge"},
			"/app:test~generate":     {"/app:test~config-merge", "/lib:test~generate"},
			"/app:test~describe":     {"/app:test~generate", "/lib:test~describe"},
			"/app:test~test":         {"/app:test~describe"},
		},
		"build": {
			"/lib:build~config-merge": {},
			"/lib:build~tidy":         {"/lib:build~config-merge"},
			"/lib:build~generate":     {"/lib:build~tidy"},
			"/lib:build~describe":     {"/lib:build~generate"},
			"/lib:build~compile":      {"/lib:build~describe"},
			"/app:build~config-merge": {"/lib:build~config-merge"},
			"/app:build~tidy":         {"/app:build~config-merge", "/lib:build~tidy"},
			"/app:build~generate":     {"/app:build~tidy", "/lib:build~generate"},
			"/app:build~describe":     {"/app:build~generate", "/lib:build~describe"},
			"/app:build~compile":      {"/app:build~describe"},
		},
	}
	for _, command := range []string{"test", "build"} {
		planned := planPipelineProbe(t, []string{command}, pipelineProbeExtension(), pipelineProbeProjects())
		got := make(map[string][]string, len(planned))
		for _, job := range planned {
			got[job.Key()] = append([]string{}, job.DependsOn...)
			if id := job.SharedExecution(); id != "" {
				t.Errorf("%s joined %q in a plan of %s alone", job.Key(), id, command)
			}
		}
		if !reflect.DeepEqual(got, want[command]) {
			t.Errorf("%s plan:\n got %v\nwant %v", command, got, want[command])
		}
	}
}

// TestSharedExecutions_PipelinePlanIsDeterministic pins that two Plan calls,
// and the two orders the commands can be typed in, produce one plan: the same
// edges and the same shared execution ids.
func TestSharedExecutions_PipelinePlanIsDeterministic(t *testing.T) {
	t.Parallel()
	first := planShape(planPipelineProbe(t, []string{"build", "test"}, pipelineProbeExtension(), pipelineProbeProjects()))
	second := planShape(planPipelineProbe(t, []string{"build", "test"}, pipelineProbeExtension(), pipelineProbeProjects()))
	reversed := planShape(planPipelineProbe(t, []string{"test", "build"}, pipelineProbeExtension(), pipelineProbeProjects()))
	if !reflect.DeepEqual(first, second) {
		t.Errorf("two Plan calls disagree:\n%v\n%v", first, second)
	}
	if !reflect.DeepEqual(first, reversed) {
		t.Errorf("the command order changes the plan:\n%v\n%v", first, reversed)
	}
}

// TestSharedExecutions_KeysMatchEachCommandAlone pins that sharing moves no
// cache key and no functional edge: every node of a plan with both commands
// depends on what it depends on, and keys as it keys, in a plan of its own
// command alone. An entry one run stores is found by a run that plans another
// command set.
func TestSharedExecutions_KeysMatchEachCommandAlone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		mutate func(projects []*workspacemodel.Project)
	}{
		{name: "every pair shared"},
		{
			name: "a describe that stays separate",
			mutate: func(projects []*workspacemodel.Project) {
				projects[1].Config = &wsproto.ProjectConfig{Options: map[string]extensionmodel.ParamMap{"test": {"race": true}}}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ext := pipelineProbeExtension()
			projects := pipelineProbeProjects()
			if tc.mutate != nil {
				tc.mutate(projects)
			}
			root := t.TempDir()
			for _, project := range projects {
				writeProjectFile(t, root, project.Path, "go.mod", "module example.com/"+project.Name+"\n")
				writeProjectFile(t, root, project.Path, "main.go", "package "+project.Name+"\n")
				writeProjectFile(t, root, project.Path, "main_test.go", "package "+project.Name+"\n")
				writeProjectFile(t, root, project.Path, "putnami.json", `{"name":"`+project.Name+`"}`)
			}
			ws := testWorkspace(root, projects...)
			cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(root, ".putnami", "store")))
			plan := func(commands ...string) ([]*jobmodel.ScheduledJob, map[string]string) {
				planned, err := Plan(ws, commands, projects, []*extensionmodel.ExtensionDescription{ext}, nil, nil, nil, nil)
				if err != nil {
					t.Fatalf("Plan %v: %v", commands, err)
				}
				keys, err := cachekey.PrecomputeKeys(ws, planned, nil, nil, cache, cachekey.CacheBypass{})
				if err != nil {
					t.Fatalf("PrecomputeKeys %v: %v", commands, err)
				}
				return planned, keys
			}
			combined, combinedKeys := plan("build", "test")
			shared := 0
			for _, job := range combined {
				if job.SharedExecution() != "" {
					shared++
				}
			}
			if shared == 0 {
				t.Fatal("control: the plan has no shared execution, so the comparison proves nothing")
			}
			aloneKeys := make(map[string]string)
			aloneDeps := make(map[string][]string)
			for _, command := range []string{"test", "build"} {
				planned, keys := plan(command)
				for _, job := range planned {
					aloneDeps[job.Key()] = job.DependsOn
				}
				for key, hash := range keys {
					aloneKeys[key] = hash
				}
			}
			keyed := 0
			for _, job := range combined {
				if got, want := combinedKeys[job.Key()], aloneKeys[job.Key()]; got != want {
					t.Errorf("%s keys %q beside the other command, %q alone", job.Key(), got, want)
				} else if got != "" {
					keyed++
				}
				if !slices.Equal(job.DependsOn, aloneDeps[job.Key()]) {
					t.Errorf("%s depends on %v beside the other command, %v alone", job.Key(), job.DependsOn, aloneDeps[job.Key()])
				}
			}
			if keyed == 0 {
				t.Fatal("control: the plan keyed no node")
			}
		})
	}
}

// TestSharedExecutions_KeepDifferentWorkApart covers each way two nodes of one
// step can be different work: the members of a group must be the same task over
// the same declared inputs after the same work.
func TestSharedExecutions_KeepDifferentWorkApart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		mutate func(ext *extensionmodel.ExtensionDescription, projects []*workspacemodel.Project)
		// separate are the test nodes that must not share.
		separate []string
		// shared are the test nodes that must still share with build's.
		shared []string
	}{
		{
			name: "a literal binding on the test generate",
			mutate: func(ext *extensionmodel.ExtensionDescription, _ []*workspacemodel.Project) {
				setStepBinding(ext, "test", "generate", "mode", extensionmodel.InputBinding{Value: "test", HasValue: true})
			},
			separate: []string{"/lib:test~generate", "/lib:test~describe", "/app:test~generate", "/app:test~describe"},
		},
		{
			name: "a race setting only the test command has",
			mutate: func(_ *extensionmodel.ExtensionDescription, projects []*workspacemodel.Project) {
				projects[1].Config = &wsproto.ProjectConfig{Options: map[string]extensionmodel.ParamMap{"test": {"race": true}}}
			},
			separate: []string{"/app:test~describe"},
			shared:   []string{"/lib:test~generate", "/lib:test~describe", "/app:test~generate"},
		},
		{
			name: "an upstream generate that stays separate",
			mutate: func(_ *extensionmodel.ExtensionDescription, projects []*workspacemodel.Project) {
				projects[0].Config = &wsproto.ProjectConfig{Options: map[string]extensionmodel.ParamMap{"test": {"mode": "test"}}}
			},
			separate: []string{"/lib:test~generate", "/lib:test~describe", "/app:test~generate", "/app:test~describe"},
		},
		{
			name: "a producer that declares a write",
			mutate: func(ext *extensionmodel.ExtensionDescription, _ []*workspacemodel.Project) {
				merge := ext.Tasks["probe-config-merge-test"]
				merge.Writes = []extensionmodel.ResourceRef{{ID: "conf"}}
				ext.Tasks["probe-config-merge-test"] = merge
			},
			separate: []string{"/lib:test~generate", "/lib:test~describe", "/app:test~generate", "/app:test~describe"},
		},
		{
			name: "a nondeterministic task",
			mutate: func(ext *extensionmodel.ExtensionDescription, _ []*workspacemodel.Project) {
				describe := ext.Tasks["probe-describe"]
				describe.Cache = &extensionmodel.TaskCachePolicy{Enabled: describe.Cache.Enabled}
				ext.Tasks["probe-describe"] = describe
			},
			separate: []string{"/lib:test~describe", "/app:test~describe"},
			shared:   []string{"/lib:test~generate", "/app:test~generate"},
		},
		{
			name: "a task without a declared write",
			mutate: func(ext *extensionmodel.ExtensionDescription, _ []*workspacemodel.Project) {
				describe := ext.Tasks["probe-describe"]
				describe.Writes = nil
				ext.Tasks["probe-describe"] = describe
			},
			separate: []string{"/lib:test~describe", "/app:test~describe"},
			shared:   []string{"/lib:test~generate", "/app:test~generate"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ext := pipelineProbeExtension()
			projects := pipelineProbeProjects()
			tc.mutate(ext, projects)
			byKey := JobsByPlanKey(planPipelineProbe(t, []string{"build", "test"}, ext, projects))
			for _, key := range tc.separate {
				if id := requirePlanKey(t, byKey, key).SharedExecution(); id != "" {
					t.Errorf("%s joined %q; want it executed on its own", key, id)
				}
			}
			for _, key := range tc.shared {
				project, step, _ := cutPlanKey(key)
				requireShared(t, byKey, project+":build~"+step, key)
			}
		})
	}
}

// cutPlanKey splits "<project>:<command>~<step>" into project and step.
func cutPlanKey(key string) (project, step string, ok bool) {
	for i := len(key) - 1; i >= 0; i-- {
		if key[i] == '~' {
			step = key[i+1:]
			for j := i - 1; j >= 0; j-- {
				if key[j] == ':' {
					return key[:j], step, true
				}
			}
		}
	}
	return "", "", false
}

// TestSharedExecutions_DependentsWaitForAnotherCommandsGenerator pins, on the
// real Go and clientgen manifests, that a group shares beside a writer of
// another command and that the group's dependents still wait for that writer.
// The client-generate generator rewrites the client a consumer compiles. The
// client's test generate adopts its build generate, and the consumer waits for
// the generator because the generator declares its client readByDependents.
// Without that flag the same shared plan leaves a consumer job unordered with
// the generator.
func TestSharedExecutions_DependentsWaitForAnotherCommandsGenerator(t *testing.T) {
	repotest.Require(t)
	t.Parallel()
	goExtension := goWithoutClosureDependencies(loadGoPlannerExtension(t))
	for _, commands := range [][]string{{"client-generate", "lint", "test", "build"}, {"lint", "test", "build", "validate"}} {
		ws, selected := dependentsWorkspace(t)
		plan := func(clientgen *extensionmodel.ExtensionDescription) []*jobmodel.ScheduledJob {
			planned, err := Plan(ws, commands, selected, []*extensionmodel.ExtensionDescription{goExtension, clientgen}, nil, nil, nil, nil)
			if err != nil {
				t.Fatalf("plan %v: %v", commands, err)
			}
			return planned
		}
		planned := plan(loadClientgenExtension(t))
		byKey := JobsByPlanKey(planned)
		requireShared(t, byKey, dependentsClient+":build~generate", dependentsClient+":test~generate")
		clientTest := requirePlanKey(t, byKey, dependentsClient+":test~test")
		var generators []*jobmodel.ScheduledJob
		for _, job := range planned {
			if job.Project.ID == dependentsClient && job.CommandName() == "client-generate" {
				generators = append(generators, job)
			}
		}
		if len(generators) == 0 {
			t.Fatalf("plan %v: control: no client-generate job planned for %s", commands, dependentsClient)
		}

		edges, unflagged := planEdges(planned), planEdges(plan(clientgenWithoutReadByDependents(t)))
		raced := false
		for _, generator := range generators {
			if !planOrdered(byKey, clientTest, generator) {
				t.Errorf("plan %v: %s and %s are unordered", commands, clientTest.Key(), generator.Key())
			}
			for _, job := range planned {
				if job.Project.ID != dependentsConsumer || jobmodel.IsFinalizerJob(job) {
					continue
				}
				if !planReaches(edges, job.Key(), generator.Key()) {
					t.Errorf("plan %v: %s does not wait for %s", commands, job.Key(), generator.Key())
				}
				if !planReaches(unflagged, job.Key(), generator.Key()) && !planReaches(unflagged, generator.Key(), job.Key()) {
					raced = true
				}
			}
		}
		if !raced {
			t.Errorf("plan %v: control: without readByDependents every consumer job is still ordered with "+
				"the generators, so the shared plan does not show what the flag orders", commands)
		}
	}
}

// pipelineProbeWithInfra adds to the probe's build an infra step after the
// compile that writes the project's gen and clients, and keeps test's describe
// apart from build's with a race setting only the test command has. Sharing
// the generate pair puts test's describe in the leader's gen block, so infra,
// the later gen writer, waits for it, while infra precedes it among the
// clients writers: the shared plan has a cycle the plan without sharing does
// not.
func pipelineProbeWithInfra() (*extensionmodel.ExtensionDescription, []*workspacemodel.Project) {
	ext := pipelineProbeExtension()
	def := *ext.Jobs["build"]
	def.PipelineSteps = append(append([]extensionmodel.PipelineStep(nil), def.PipelineSteps...),
		extensionmodel.PipelineStep{ID: "infra", Task: "probe-infra", DependsOn: []string{"compile"}})
	ext.Jobs["build"] = &def
	infra := ext.Tasks["probe-describe"]
	infra.Args = []string{"infra"}
	infra.Writes = []extensionmodel.ResourceRef{{ID: cachekey.GenResourceID}, {ID: "clients"}}
	infra.Reads = nil
	infra.Declares = probeDirectoryOutput("infra")
	ext.Tasks["probe-infra"] = infra
	projects := pipelineProbeProjects()[:1]
	projects[0].Config = &wsproto.ProjectConfig{Options: map[string]extensionmodel.ParamMap{"test": {"race": true}}}
	return ext, projects
}

// TestSharedExecutions_DroppedWhenTheirPlanCannotBeScheduled pins that sharing
// never turns a plan that schedules into one that does not: the plan of
// pipelineProbeWithInfra keeps no shared execution, schedules, and records one
// warning that says so. A plan that keeps its sharing records none.
func TestSharedExecutions_DroppedWhenTheirPlanCannotBeScheduled(t *testing.T) {
	t.Parallel()
	ext, projects := pipelineProbeWithInfra()
	plan := func() ([]*jobmodel.ScheduledJob, *workspacemodel.Workspace) {
		ws := testWorkspace(t.TempDir(), projects...)
		planned, err := Plan(ws, []string{"build", "test"}, projects, []*extensionmodel.ExtensionDescription{ext}, nil, nil, nil, nil)
		if err != nil {
			t.Fatalf("Plan: %v", err)
		}
		return planned, ws
	}
	planned, ws := plan()
	if len(ws.Warnings) != 1 || ws.Warnings[0].Code != workspacemodel.WarningCodeSharedExecutionsDropped {
		t.Errorf("warnings = %+v, want the one shared-executions-dropped warning", ws.Warnings)
	}
	byKey := JobsByPlanKey(planned)
	requirePlanKey(t, byKey, "/lib:build~infra")
	for _, job := range planned {
		if id := job.SharedExecution(); id != "" {
			t.Errorf("%s keeps %q in a plan whose shared ordering has a cycle", job.Key(), id)
		}
	}
	if err := ValidatePlanDAG(planned); err != nil {
		t.Errorf("the plan without sharing does not schedule: %v", err)
	}

	// Without infra's clients write the shared plan schedules, and sharing
	// stays.
	infra := ext.Tasks["probe-infra"]
	infra.Writes = []extensionmodel.ResourceRef{{ID: cachekey.GenResourceID}}
	ext.Tasks["probe-infra"] = infra
	planned, ws = plan()
	requireShared(t, JobsByPlanKey(planned), "/lib:build~generate", "/lib:test~generate")
	if len(ws.Warnings) != 0 {
		t.Errorf("a plan that keeps its sharing warns %+v", ws.Warnings)
	}
}

// planRealGoProjects plans the CLI and an app sample against the real Go
// extension manifest.
func planRealGoProjects(t *testing.T, commands []string, params ...extensionmodel.ParamMap) []*jobmodel.ScheduledJob {
	t.Helper()
	repoRoot := findJobsRepoRoot(t)
	goExtension := extension.LoadExtensionFromDir(filepath.Join(repoRoot, "go", "extension"), "/go/extension")
	if goExtension == nil {
		t.Fatal("go/extension/putnami.extension.json did not load")
	}
	goExtension.RelPath = "go/extension"
	for _, job := range goExtension.Jobs {
		job.ExtensionPath = goExtension.RelPath
	}
	var projects []*workspacemodel.Project
	for _, rel := range []string{"tooling/cli", "go/samples/simple-api"} {
		config := wsproto.LoadProjectConfig(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if config == nil {
			t.Fatalf("%s/putnami.json did not load", rel)
		}
		projects = append(projects, &workspacemodel.Project{
			ID: "/" + rel, Name: config.Name, Type: config.Type, Path: rel,
			Tags:       append([]string(nil), config.Tags...),
			Extensions: append([]string(nil), config.Extensions...),
			Config:     config,
		})
	}
	ws := workspacemodel.NewWorkspace(repoRoot, &wsproto.Config{}, projects)
	var commandParams extensionmodel.ParamMap
	if len(params) > 0 {
		commandParams = params[0]
	}
	planned, err := Plan(ws, commands, projects, []*extensionmodel.ExtensionDescription{goExtension}, commandParams, nil, nil, nil)
	if err != nil {
		t.Fatalf("Plan %v: %v", commands, err)
	}
	return planned
}

// TestSharedExecutions_RealGoManifest plans the real Go manifest. The CLI's
// test options widen every test key with the documentation and every
// manifest, and build declares readonly and trimpath defaults test does not,
// so this is the test that shows the generate and describe of one project are
// the same work under both commands, that the manifest leaves the test
// pipeline nothing that tells them apart, and that the shared plan schedules
// without falling back.
func TestSharedExecutions_RealGoManifest(t *testing.T) {
	repotest.Require(t)
	t.Parallel()
	for _, params := range []extensionmodel.ParamMap{nil, {"skip-deps": true}} {
		byKey := JobsByPlanKey(planRealGoProjects(t, []string{"lint", "test", "build"}, params))
		for _, project := range []string{"/tooling/cli", "/go/samples/simple-api"} {
			requireShared(t, byKey, project+":build~generate", project+":test~generate")
			testJob := requirePlanKey(t, byKey, project+":test~test")
			for key := range planAncestors(byKey, testJob) {
				if byKey[key] != nil && byKey[key].DisplayName() == "build~compile" {
					t.Errorf("%v: %s test~test waits for %s", params, project, key)
				}
			}
		}
		requireShared(t, byKey, "/go/samples/simple-api:build~describe", "/go/samples/simple-api:test~describe")
	}

	// The same step planned by each command alone is the same work.
	testAlone := JobsByPlanKey(planRealGoProjects(t, []string{"test"}))
	buildAlone := JobsByPlanKey(planRealGoProjects(t, []string{"build"}))
	ws := workspacemodel.NewWorkspace(findJobsRepoRoot(t), &wsproto.Config{}, nil)
	for _, key := range []string{
		"/tooling/cli:%s~generate",
		"/go/samples/simple-api:%s~generate",
		"/go/samples/simple-api:%s~describe",
	} {
		testJob := requirePlanKey(t, testAlone, fmt.Sprintf(key, "test"))
		buildJob := requirePlanKey(t, buildAlone, fmt.Sprintf(key, "build"))
		if len(testJob.Step.With) != 0 {
			t.Errorf("%s carries a with binding %v; the test pipeline must not tell it apart from build's", testJob.Key(), testJob.Step.With)
		}
		testParts := executionIdentityParts(ws, testJob, nil)
		buildParts := executionIdentityParts(ws, buildJob, nil)
		if !reflect.DeepEqual(testParts, buildParts) {
			t.Errorf("%s and %s are different work:\n%v\n%v", testJob.Key(), buildJob.Key(), testParts, buildParts)
		}
	}
}

// TestSharedExecutions_RealGoManifestWithPackage plans the real Go manifest
// over an application under `test,build,package --deployment`. Package's
// generate is the same work as build's and test's, so the three are one shared
// execution, and package's steps follow the leader's write like test's do. The
// deployment step declares its gen write, so it is ordered against every step
// of the run that reads or writes the project's gen.
func TestSharedExecutions_RealGoManifestWithPackage(t *testing.T) {
	repotest.Require(t)
	t.Parallel()
	planned := planRealGoApplication(t, []string{"test", "build", "package"}, extensionmodel.ParamMap{"deployment": true})
	byKey := JobsByPlanKey(planned)
	requireShared(t, byKey, "/subject:build~generate", "/subject:test~generate")
	requireShared(t, byKey, "/subject:build~generate", "/subject:package~generate")

	deployment := requirePlanKey(t, byKey, "/subject:package~deployment")
	accessors := 0
	for _, job := range planned {
		refs := append(append([]extensionmodel.ResourceRef(nil), job.JobDef.Writes...), job.JobDef.Reads...)
		if job == deployment || !slices.ContainsFunc(refs, func(ref extensionmodel.ResourceRef) bool { return ref.ID == cachekey.GenResourceID }) {
			continue
		}
		accessors++
		if !planOrdered(byKey, deployment, job) {
			t.Errorf("%s and %s are unordered: the deployment step writes .gen/deployment.json", deployment.Key(), job.Key())
		}
	}
	if accessors == 0 {
		t.Fatal("control: no other step of the plan reads or writes the project's gen")
	}
}

// planRealGoApplication plans one Go application against the real Go
// extension manifest.
func planRealGoApplication(t *testing.T, commands []string, params extensionmodel.ParamMap) []*jobmodel.ScheduledJob {
	t.Helper()
	goExtension := loadGoPlannerExtension(t)
	root := t.TempDir()
	writeProjectFile(t, root, "subject", "go.mod",
		"module example.com/subject\n\ngo 1.25\n\nrequire go.putnami.dev/app v0.0.0\n")
	writeProjectFile(t, root, "subject", "subject.go", "package main\n\nfunc main() {}\n")
	writeProjectFile(t, root, "subject", wsproto.ConfigFilename, `{}`)
	project := &workspacemodel.Project{
		ID: "/subject", Name: "subject", Path: "subject", Type: "application",
		Extensions: []string{"@putnami/go"},
		Config:     wsproto.LoadProjectConfig(filepath.Join(root, "subject")),
	}
	planned, err := Plan(testWorkspace(root, project), commands, []*workspacemodel.Project{project},
		[]*extensionmodel.ExtensionDescription{goExtension}, params, nil, nil, nil)
	if err != nil {
		t.Fatalf("Plan %v: %v", commands, err)
	}
	return planned
}

// TestSharedExecutions_RealGoManifestLeavesNoConflictUnordered plans the real
// Go manifest under `build,test,package`, where the generate of each command is
// one shared execution of three members. A member that misses its own entry
// executes or restores while another one captures, so every two members of a
// group are ordered, and so are every two steps of the plan that access one
// resource when either of them writes it.
func TestSharedExecutions_RealGoManifestLeavesNoConflictUnordered(t *testing.T) {
	repotest.Require(t)
	t.Parallel()
	for _, params := range []extensionmodel.ParamMap{{"archives": true}, {"deployment": true}} {
		planned := planRealGoApplication(t, []string{"build", "test", "package"}, params)
		byKey := JobsByPlanKey(planned)
		requireShared(t, byKey, "/subject:build~generate", "/subject:package~generate")
		requireShared(t, byKey, "/subject:build~generate", "/subject:test~generate")

		groups := make(map[string][]*jobmodel.ScheduledJob)
		for _, job := range planned {
			if id := job.SharedExecution(); id != "" {
				groups[id] = append(groups[id], job)
			}
		}
		largest := 0
		for _, members := range groups {
			largest = max(largest, len(members))
			for i, a := range members {
				for _, b := range members[i+1:] {
					if !planOrdered(byKey, a, b) {
						t.Errorf("%v: the members %s and %s of %s are unordered", params, a.Key(), b.Key(), a.SharedExecution())
					}
				}
			}
		}
		if largest < 3 {
			t.Fatalf("%v: control: no shared execution has three members", params)
		}

		type access struct {
			job   *jobmodel.ScheduledJob
			write bool
		}
		accesses := make(map[string][]access)
		for _, job := range planned {
			for _, ref := range job.JobDef.Reads {
				key := ResourceConflictKey(job.Project.ID, ref)
				accesses[key] = append(accesses[key], access{job: job})
			}
			for _, ref := range job.JobDef.Writes {
				key := ResourceConflictKey(job.Project.ID, ref)
				accesses[key] = append(accesses[key], access{job: job, write: true})
			}
		}
		genWriters := 0
		for key, list := range accesses {
			for i, a := range list {
				if a.write && key == ResourceConflictKey("/subject", extensionmodel.ResourceRef{ID: cachekey.GenResourceID}) {
					genWriters++
				}
				for _, b := range list[i+1:] {
					if a.job == b.job || (!a.write && !b.write) {
						continue
					}
					if !planOrdered(byKey, a.job, b.job) {
						t.Errorf("%v: %s and %s both access %s, one writes it, and they are unordered", params, a.job.Key(), b.job.Key(), key)
					}
				}
			}
		}
		if genWriters < 3 {
			t.Fatalf("%v: control: %d steps write the project's gen, want the three generates at least", params, genWriters)
		}
	}
}

// TestSharedExecutions_AnOrderingStepPassesItsProducersThrough pins that a step
// one command skips does not split a group. In CI the build's tidy flag is off
// (ciDefault), so the client's build generate waits for client-generate
// directly, while its test generate waits for it through test config-merge, an
// ordering producer. Both name the same producer, so they stay one execution.
func TestSharedExecutions_AnOrderingStepPassesItsProducersThrough(t *testing.T) {
	repotest.Require(t)
	t.Setenv("CI", "true")
	ws, selected := dependentsWorkspace(t)
	planned, err := Plan(ws, []string{"lint", "test", "build"}, selected,
		[]*extensionmodel.ExtensionDescription{goWithoutClosureDependencies(loadGoPlannerExtension(t)), loadClientgenExtension(t)},
		nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	byKey := JobsByPlanKey(planned)
	build := requirePlanKey(t, byKey, dependentsClient+":build~generate")
	if slices.Contains(build.DependsOn, dependentsClient+":build~tidy") {
		t.Fatalf("control: build~generate still waits for build~tidy under CI: %v", build.DependsOn)
	}
	requireShared(t, byKey, dependentsClient+":build~generate", dependentsClient+":test~generate")
}
