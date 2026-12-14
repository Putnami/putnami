// Package stackstest is the conformance kit of the stack core: every stack
// extension runs CheckManifest on its manifest, so a manifest that drifts
// from its profile or from the core's task shape fails the extension's own
// gate. WriteFile writes the fixtures its tests build; the imagetest
// sub-package serves the registry its image tests package onto.
package stackstest

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/evidence"
	proto "go.putnami.dev/protocol/extension"
	features "go.putnami.dev/protocol/features"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/stacks"
)

// CheckManifest checks the manifest at path against the stack: the protocol's
// own validation and contract, then the shape every stack extension shares:
// the cache of each task is on, or off for a delegated profile.
func CheckManifest(t testing.TB, path string, s stacks.Stack) {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // the extension's own committed manifest
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	m, diags := proto.ParseManifest(data)
	if len(diags) > 0 {
		t.Fatalf("%s does not parse: %v", path, diags)
	}
	if diags := proto.FullValidateManifest(m); len(diags) > 0 {
		t.Fatalf("%s does not validate: %v", path, diags)
	}
	if want := proto.RequiredCLIContract(m); m.CLIContract != want {
		t.Errorf("cliContract = %d, want %d", m.CLIContract, want)
	}

	var doc manifest
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	if doc.Name != s.Extension {
		t.Errorf("name = %q, want %q", doc.Name, s.Extension)
	}
	if got, want := sorted(doc.Workspace.Markers), sorted(s.Profile.Markers); !reflect.DeepEqual(got, want) {
		t.Errorf("workspace.markers = %v, want the profile's %v", got, want)
	}
	// The probe reads the markers and the version files of the toolchain
	// and the tools; a file it reads that the adapter does not hash would
	// leave its answer stale.
	for _, f := range s.Profile.Markers {
		if !slices.Contains(doc.Workspace.Inputs, f) {
			t.Errorf("workspace.inputs %v does not hold the marker %s", doc.Workspace.Inputs, f)
		}
	}
	for _, v := range s.Profile.Applied() {
		for _, f := range v.Toolchain.AllFiles() {
			if !slices.Contains(doc.Workspace.Inputs, f.Path) {
				t.Errorf("workspace.inputs %v does not hold the toolchain file %s", doc.Workspace.Inputs, f.Path)
			}
		}
	}
	// A runtime command shares the runtime's argument space with the jobs
	// and the control calls.
	jobs := slices.Clone(stacks.TaskNames)
	for _, task := range doc.Tasks {
		if len(task.Args) > 0 {
			jobs = append(jobs, task.Args[0])
		}
	}
	for name := range s.Commands {
		if slices.Contains(jobs, name) || strings.HasPrefix(name, "__") || strings.HasPrefix(name, "-") {
			t.Errorf("runtime command %q shadows a job of the manifest or a control call", name)
		}
	}
	if got, want := sorted(doc.Runtime.InputSelectors), s.Selectors(); !reflect.DeepEqual(got, want) {
		t.Errorf("runtime.inputSelectors = %v, want %v", got, want)
	}
	// A stack's answer reads no stop of the query and does not skip a
	// component nested in the asked one: its tools may read below that root
	// (an MSBuild glob, a linter run on the directory), so every project
	// port that names one of its selectors declares nestedProjects, which
	// keys and selects what the answer lists below a nested root.
	for name, task := range m.Tasks {
		for port, input := range task.Inputs {
			if (input.From == proto.TaskInputFromProject || input.From == proto.TaskInputFromClosure) &&
				slices.ContainsFunc(input.Files, func(f string) bool { return slices.Contains(s.Selectors(), f) }) && !input.NestedProjects {
				t.Errorf("task %s input %s names a stack selector without nestedProjects", name, port)
			}
		}
	}
	for name := range doc.Commands {
		if !s.Profile.HasTask(name) && slices.Contains(stacks.TaskNames, name) {
			t.Errorf("command %s runs a task the profile does not declare", name)
		}
	}
	for _, task := range stacks.TaskNames {
		if !s.Profile.HasTask(task) {
			continue
		}
		checkTask(t, doc, s, task)
	}
	if s.Profile.Delegated {
		checkGeneratedLeftOut(t, s)
	}
}

// checkGeneratedLeftOut resolves each selector of a delegated stack on a
// project where Putnami wrote its build stamp, the stamp's temporary file and
// a nested stamp: no answer lists a file under .gen, and rewriting the stamp
// moves no basis digest.
func checkGeneratedLeftOut(t testing.TB, s stacks.Stack) {
	t.Helper()
	root := t.TempDir()
	project := filepath.Join(root, "apps", "web")
	for _, f := range s.Profile.Markers {
		WriteFile(t, project, f, "{}")
	}
	WriteFile(t, project, "src/main.txt", "x")
	WriteFile(t, project, stacks.GeneratedDir+"/version.json", "{}")
	WriteFile(t, project, stacks.GeneratedDir+"/.version.json-1.tmp", "{}")
	WriteFile(t, project, "packages/ui/"+stacks.GeneratedDir+"/version.json", "{}")
	// The fixture's project is no component the tool knows: the profile
	// answers it as is, with no tool to run.
	s.Detect = func(string, wsproto.ProbeRequest) ([]stacks.Component, []diag.Diagnostic) { return nil, nil }
	var queries []wsproto.InputResolveQuery
	for _, selector := range s.Selectors() {
		queries = append(queries, wsproto.InputResolveQuery{Project: "apps/web", Selector: selector})
	}
	result := s.ResolveInputs(root, wsproto.InputResolveRequest{Version: wsproto.InputResolveProtocolVersion, Extension: s.Extension, Inputs: queries})
	var before []string
	for _, answer := range result.Inputs {
		if answer.Error != "" {
			t.Errorf("selector %s: %s", answer.Selector, answer.Error)
			continue
		}
		for _, f := range answer.Files {
			if strings.HasPrefix(f, stacks.GeneratedDir+"/") || strings.Contains(f, "/"+stacks.GeneratedDir+"/") {
				t.Errorf("selector %s lists %s, under the directory Putnami writes", answer.Selector, f)
			}
		}
		digest, err := wsproto.InputBasisDigest(project, answer.Basis)
		if err != nil {
			t.Fatalf("selector %s: %v", answer.Selector, err)
		}
		before = append(before, digest)
	}
	WriteFile(t, project, stacks.GeneratedDir+"/version.json", `{"buildTime": "later"}`)
	WriteFile(t, project, stacks.GeneratedDir+"/.version.json-2.tmp", "{}")
	for i, answer := range result.Inputs {
		if answer.Error != "" {
			continue
		}
		if after, err := wsproto.InputBasisDigest(project, answer.Basis); err != nil || after != before[i] {
			t.Errorf("selector %s: a stamp write moved the basis digest (%v)", answer.Selector, err)
		}
	}
}

func checkTask(t testing.TB, doc manifest, s stacks.Stack, task string) {
	t.Helper()
	command, ok := doc.Commands[task]
	i := slices.IndexFunc(command.Run, func(step commandStep) bool { return step.ID == task })
	if !ok || i < 0 {
		t.Errorf("command %s: want a step %s, got %+v", task, task, command.Run)
		return
	}
	step := command.Run[i]
	if s.Profile.Delegated {
		if len(command.Run) != 2 || i != 1 {
			t.Errorf("command %s: want the %s step then the %s step, got %+v", task, stacks.TaskGraph, task, command.Run)
			return
		}
		checkGraphStep(t, doc, task, command.Run[0])
		// The tool runs on the selected projects alone: the graph step
		// carries the edge, so a dependency runs its graph step, never its
		// tool.
		if !slices.Equal(step.DependsOn, []string{stacks.TaskGraph}) {
			t.Errorf("command %s: step %s depends on %v, want its own %s step alone", task, step.ID, step.DependsOn, stacks.TaskGraph)
		}
	} else if !slices.Contains(step.DependsOn, "^"+step.ID) {
		t.Errorf("command %s: step %s depends on no ^%s: a change upstream would not rerun it", task, step.ID, step.ID)
	}
	decl, ok := doc.Tasks[step.Task]
	if !ok {
		t.Errorf("command %s names no declared task %s", task, step.Task)
		return
	}
	if want := []string{task, "--report-dir", "{outputRoot}"}; decl.Command != "{extensionRuntime}" || !reflect.DeepEqual(decl.Args, want) || decl.Cwd != "{projectRoot}" {
		t.Errorf("task %s runs %s %v in %s, want {extensionRuntime} %v in {projectRoot}", step.Task, decl.Command, decl.Args, decl.Cwd, want)
	}
	root := s.Profile.ShippedRootPatterns(task)
	var selector, workspace bool
	for name, in := range decl.Inputs {
		switch in.From {
		case "project":
			if slices.Contains(in.Files, s.Selector(task)) {
				selector = true
			}
		case "workspace":
			workspace = true
			if got, want := sorted(in.Files), sorted(root); !reflect.DeepEqual(got, want) {
				t.Errorf("task %s input %s = %v, want the stack-root files of every variant %v", step.Task, name, got, want)
			}
		}
	}
	if host, ok := decl.Inputs["hostPlatform"]; s.Profile.HostDependent(task) && (!ok || host.From != "runtime") {
		t.Errorf("task %s builds host-dependent targets but reads no hostPlatform runtime input", step.Task)
	}
	if !selector {
		t.Errorf("task %s reads no project input that names %s", step.Task, s.Selector(task))
	}
	if !workspace && len(root) > 0 {
		t.Errorf("task %s reads no workspace input for the stack-root files %v", step.Task, root)
	}
	// Every task of a delegated stack is uncached; every task of any other
	// stack is cached.
	if enabled := cacheEnabled(decl.Cache); enabled == s.Profile.Delegated {
		t.Errorf("task %s: cache.enabled = %v, want %v for a profile whose delegated is %v", step.Task, enabled, !s.Profile.Delegated, s.Profile.Delegated)
	}
	// A task runs over several projects of its verb exactly when its profile
	// task states a batch: then the manifest declares it batchable under the
	// stack's id, with no cap, so the verb runs as one command.
	if batches := s.Profile.HasTask(task) && s.Profile.Tasks[task].Batch != nil; batches != (decl.Batchable != nil) {
		t.Errorf("task %s: batchable = %v, want %v for a profile task whose batch is set: %v", step.Task, decl.Batchable != nil, batches, batches)
	} else if b := decl.Batchable; b != nil && (b.Tool != s.Profile.ID || b.MaxProjects != 0 || b.MaxWorkers != 0) {
		t.Errorf("task %s: batchable = %+v, want the tool %q with no cap", step.Task, *b, s.Profile.ID)
	}
	out, ok := decl.Declares.Outputs["reports"]
	if !ok || out.Kind != "directory" || out.Root != "command-output" || out.Path != task {
		t.Errorf("task %s declares no command-output directory %q for its reports: %+v", step.Task, task, out)
	}
	if task == stacks.TaskTest && !s.Profile.Delegated {
		checkCaseProofs(t, decl.Inputs, decl.Declares.Outputs["evidence"], step.Task)
	}
}

// checkCaseProofs checks that a test task states the checks its passed cases
// prove by name: it declares the evidence fragment file as a required
// command-output file, and its key reads the project's feature declarations,
// whose checks the names are read against.
func checkCaseProofs(t testing.TB, inputs map[string]taskInput, out declaredOutput, task string) {
	t.Helper()
	if out.Kind != "file" || out.Root != "command-output" || out.Path != evidence.FragmentFilename || out.OptionalEmpty {
		t.Errorf("task %s declares no required command-output file %s for the proofs of its cases: %+v", task, evidence.FragmentFilename, out)
	}
	for _, want := range []string{features.ManifestFilename, features.FeatureDirectory + "/*.json"} {
		if !slices.ContainsFunc(slices.Collect(maps.Values(inputs)), func(in taskInput) bool {
			return in.From == "project" && slices.Contains(in.Files, want)
		}) {
			t.Errorf("task %s reads no project input %s, whose checks its cases prove", task, want)
		}
	}
}

// cacheEnabled reads a task's cache member the way the protocol does: a
// boolean, or a policy object; an absent member or enabled is on.
func cacheEnabled(raw json.RawMessage) bool {
	var on bool
	if json.Unmarshal(raw, &on) == nil {
		return on
	}
	var policy proto.TaskCachePolicy
	if len(raw) > 0 && json.Unmarshal(raw, &policy) != nil {
		return false
	}
	return policy.IsEnabled()
}

// checkGraphStep checks the graph step of a delegated command: it depends on
// the graph step upstream, and its task runs the runtime's graph job
// uncached.
func checkGraphStep(t testing.TB, doc manifest, command string, step commandStep) {
	t.Helper()
	if step.ID != stacks.TaskGraph || !slices.Equal(step.DependsOn, []string{"^" + stacks.TaskGraph}) {
		t.Errorf("command %s: the first step is %s depending on %v, want %s depending on ^%s", command, step.ID, step.DependsOn, stacks.TaskGraph, stacks.TaskGraph)
	}
	decl, ok := doc.Tasks[step.Task]
	if !ok {
		t.Errorf("command %s names no declared task %s", command, step.Task)
		return
	}
	if want := []string{stacks.TaskGraph}; decl.Command != "{extensionRuntime}" || !reflect.DeepEqual(decl.Args, want) || cacheEnabled(decl.Cache) {
		t.Errorf("task %s runs %s %v cached=%v, want {extensionRuntime} %v uncached", step.Task, decl.Command, decl.Args, cacheEnabled(decl.Cache), want)
	}
}

func sorted(s []string) []string {
	out := slices.Clone(s)
	slices.Sort(out)
	return out
}

// manifest is the part of a manifest the kit reads.
type manifest struct {
	Name    string `json:"name"`
	Runtime struct {
		InputSelectors []string `json:"inputSelectors"`
	} `json:"runtime"`
	Workspace struct {
		Markers []string `json:"markers"`
		Inputs  []string `json:"inputs"`
	} `json:"workspace"`
	Commands map[string]struct {
		Run []commandStep `json:"run"`
	} `json:"commands"`
	Tasks map[string]struct {
		Command   string               `json:"command"`
		Args      []string             `json:"args"`
		Cwd       string               `json:"cwd"`
		Inputs    map[string]taskInput `json:"inputs"`
		Cache     json.RawMessage      `json:"cache"`
		Batchable *struct {
			Tool        string `json:"tool"`
			MaxProjects int    `json:"maxProjects"`
			MaxWorkers  int    `json:"maxWorkers"`
		} `json:"batchable"`
		Declares struct {
			Outputs map[string]declaredOutput `json:"outputs"`
		} `json:"declares"`
	} `json:"tasks"`
}

// taskInput is one input port of a manifest task.
type taskInput struct {
	From  string   `json:"from"`
	Files []string `json:"files"`
}

// declaredOutput is one output a manifest task declares.
type declaredOutput struct {
	Kind          string `json:"kind"`
	Root          string `json:"root"`
	Path          string `json:"path"`
	OptionalEmpty bool   `json:"optionalEmpty"`
}

// commandStep is one step of a manifest command.
type commandStep struct {
	ID        string   `json:"id"`
	Task      string   `json:"task"`
	DependsOn []string `json:"dependsOn"`
}

// AssertDelegatedTasksUncached holds the rule of a delegating integration:
// the tool it delegates to keys its own work, so no task of the manifest at
// manifestPath is cached, no task reads another task's output through a
// `from: "task"` input or a step's `fromStep` binding, and the manifest
// declares no environment catalog. The variables the delegated tool reads
// reach it through the inherited environment and enter no Putnami key.
func AssertDelegatedTasksUncached(t testing.TB, manifestPath string) {
	t.Helper()
	m := ReadManifest(t, manifestPath)
	if m.Environment != nil {
		t.Errorf("%s declares an environment catalog; a delegating integration keys nothing", manifestPath)
	}
	for _, name := range slices.Sorted(maps.Keys(m.Tasks)) {
		task := m.Tasks[name]
		if task.Cache.IsEnabled() {
			t.Errorf("task %s is cached; the delegated tool keys its own work", name)
		}
		for _, port := range slices.Sorted(maps.Keys(task.Inputs)) {
			if task.Inputs[port].From == proto.TaskInputFromTask {
				t.Errorf("task %s input %s reads another task's output", name, port)
			}
		}
	}
	for _, command := range slices.Sorted(maps.Keys(m.Commands)) {
		for _, step := range m.Commands[command].Run {
			if step.Cache != nil && step.Cache.Enabled != nil && *step.Cache.Enabled {
				t.Errorf("command %s step %s turns the cache on", command, step.ID)
			}
			for _, input := range slices.Sorted(maps.Keys(step.With)) {
				if step.With[input].FromStep != "" {
					t.Errorf("command %s step %s binds %s to the output of step %s", command, step.ID, input, step.With[input].FromStep)
				}
			}
		}
	}
}

// The entries of a completeness table: each extension spells its catalog as
// a Go literal with them and CheckCatalog compares it with its manifest.
var (
	Machine    = proto.EnvironmentVariable{Class: proto.EnvironmentClassMachine}
	Credential = proto.EnvironmentVariable{Class: proto.EnvironmentClassCredential}
)

// Setting is a cataloged setting held in file at entry, or, with no file, in
// options["<extension>"].environment.
func Setting(file, entry string) proto.EnvironmentVariable {
	return proto.EnvironmentVariable{Class: proto.EnvironmentClassSetting, File: file, Entry: entry}
}

// Location is a cataloged location with its evidence.
func Location(evidence string) proto.EnvironmentVariable {
	return proto.EnvironmentVariable{Class: proto.EnvironmentClassLocation, Evidence: evidence}
}

// Source is a cataloged source with its evidence.
func Source(evidence string) proto.EnvironmentVariable {
	return proto.EnvironmentVariable{Class: proto.EnvironmentClassSource, Evidence: evidence}
}

// CheckCatalog fails when the environment catalog of the manifest at path
// differs from want, or when the extension sets on its own processes a name
// in setByExtension that the catalog classes setting, source or credential:
// those reach a task only from the workspace configuration or the machine.
func CheckCatalog(t testing.TB, path string, want *proto.EnvironmentCatalog, setByExtension []string) {
	t.Helper()
	got := ReadManifest(t, path).Environment
	if got == nil {
		t.Fatalf("%s declares no environment catalog", path)
	}
	for _, name := range slices.Sorted(maps.Keys(want.Variables)) {
		if g, ok := got.Variables[name]; !ok {
			t.Errorf("the manifest does not catalog %s", name)
		} else if g != want.Variables[name] {
			t.Errorf("%s = %+v, want %+v", name, g, want.Variables[name])
		}
	}
	for _, name := range slices.Sorted(maps.Keys(got.Variables)) {
		if _, ok := want.Variables[name]; !ok {
			t.Errorf("the manifest catalogs %s, which the inventory does not list", name)
		}
	}
	gotRest, wantRest := *got, *want
	gotRest.Variables, wantRest.Variables = nil, nil
	if !reflect.DeepEqual(gotRest, wantRest) {
		g, _ := json.MarshalIndent(gotRest, "", "  ")
		w, _ := json.MarshalIndent(wantRest, "", "  ")
		t.Errorf("machine files, fixed values, path tools, credential locations or sources differ:\ngot  %s\nwant %s", g, w)
	}
	for _, name := range setByExtension {
		if variable, ok := got.Class(name); ok {
			switch variable.Class {
			case proto.EnvironmentClassSetting, proto.EnvironmentClassSource, proto.EnvironmentClassCredential:
				t.Errorf("the extension sets %s, which the catalog classes %s", name, variable.Class)
			}
		}
	}
}

// SettingReaders returns, for each setting a task of m reads through a
// `from: "setting"` port, the sorted names of the tasks whose key reads it.
func SettingReaders(m *proto.Manifest) map[string][]string {
	readers := map[string][]string{}
	for _, name := range slices.Sorted(maps.Keys(m.Tasks)) {
		for _, setting := range proto.DeriveTaskCacheKey(m.Tasks[name].Inputs).Settings {
			readers[setting] = append(readers[setting], name)
		}
	}
	return readers
}

// WorkspaceFileReaders returns the sorted names of the tasks of m whose key
// reads the stack-root file name.
func WorkspaceFileReaders(m *proto.Manifest, name string) []string {
	var readers []string
	for _, task := range slices.Sorted(maps.Keys(m.Tasks)) {
		if slices.Contains(proto.DeriveTaskCacheKey(m.Tasks[task].Inputs).WorkspaceFiles, name) {
			readers = append(readers, task)
		}
	}
	return readers
}

// CheckImageEnvironment fails when the catalog of the manifest at path gives
// a variable of an image's environment another class than want names, an
// empty class meaning the catalog does not name it, or classes one a
// setting: the CLI refuses an inherited setting, so a run in the image would
// stop.
func CheckImageEnvironment(t testing.TB, path string, want map[string]string) {
	t.Helper()
	catalog := ReadManifest(t, path).Environment
	for _, name := range slices.Sorted(maps.Keys(want)) {
		got, _ := catalog.Class(name)
		if got.Class != want[name] {
			t.Errorf("%s is classed %q, want %q", name, got.Class, want[name])
		}
		if got.Class == proto.EnvironmentClassSetting {
			t.Errorf("%s, which the image sets, is a setting: a run in the image is refused", name)
		}
	}
}
