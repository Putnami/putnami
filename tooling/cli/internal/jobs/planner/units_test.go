package planner

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/repotest"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// A plan that takes the units of a held plan is the plan a cold run computes
// of the same tree, byte for byte: each edit of the corpus below is planned
// both from the units the previous plan left and from nothing, and the two
// plans are deeply equal, identities included. Only the units the edit
// reaches are computed again.

// unitsFixture is a workspace of Go and TypeScript projects under a scope, as
// files relative to its root.
func unitsFixture() map[string]string {
	return map[string]string{
		"putnami.workspace.json": `{"name":"ws","includes":["libs","apps"]}`,
		"libs/putnami.json":      `{"$schema":"https://putnami.dev/schemas/putnami-scope.json","tags":["lib"],"includes":["a","b","ts"]}`,
		"apps/putnami.json":      `{"$schema":"https://putnami.dev/schemas/putnami-scope.json","includes":["svc","web"]}`,

		"libs/a/putnami.json": `{"name":"a","type":"library","extensions":["@putnami/go"]}`,
		"libs/a/go.mod":       "module example.com/a\n\ngo 1.26\n",
		"libs/a/a.go":         "package a\n",
		"libs/a/a_test.go":    "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n",

		"libs/b/putnami.json": `{"name":"b","type":"library","extensions":["@putnami/go"],"dependencies":["a"]}`,
		"libs/b/go.mod":       "module example.com/b\n\ngo 1.26\n",
		"libs/b/b.go":         "package b\n",

		"libs/ts/putnami.json":  `{"name":"ts-util","type":"library","extensions":["@putnami/typescript"]}`,
		"libs/ts/package.json":  `{"name":"@example/ts-util","main":"src/index.ts"}`,
		"libs/ts/tsconfig.json": `{"include":["src"]}`,
		"libs/ts/src/index.ts":  "export const util = 1;\n",

		"apps/svc/putnami.json": `{"name":"svc","type":"application","extensions":["@putnami/go"],"dependencies":["b"]}`,
		"apps/svc/go.mod":       "module example.com/svc\n\ngo 1.26\n",
		"apps/svc/main.go":      "package main\n\nfunc main() {}\n",
		"apps/svc/main_test.go": "package main\n\nimport \"testing\"\n\nfunc TestMain(t *testing.T) {}\n",

		"apps/web/putnami.json":      `{"name":"web","type":"application","extensions":["@putnami/typescript"],"dependencies":["ts-util"]}`,
		"apps/web/package.json":      `{"name":"@example/web","dependencies":{"@example/ts-util":"workspace:*"}}`,
		"apps/web/tsconfig.json":     `{"include":["src","test"]}`,
		"apps/web/src/main.ts":       "export const main = 1;\n",
		"apps/web/test/main.test.ts": "import { main } from '../src/main';\n\nmain;\n",
	}
}

// unitsEdit is one configuration edit of the corpus.
type unitsEdit struct {
	name string
	// apply edits files in place.
	apply func(files map[string]string)
	// reaches is the projects whose units the edit computes again, by ID; nil
	// when it computes every unit (the project roots, the workspace's
	// configuration).
	reaches []string
}

// setJSON sets key of the JSON object at path to value; a nil value removes
// it.
func setJSON(files map[string]string, path, key string, value any) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(files[path]), &object); err != nil {
		panic(fmt.Sprintf("%s: %v", path, err))
	}
	if value == nil {
		delete(object, key)
	} else {
		encoded, err := json.Marshal(value)
		if err != nil {
			panic(err)
		}
		object[key] = encoded
	}
	encoded, err := json.Marshal(object)
	if err != nil {
		panic(err)
	}
	files[path] = string(encoded)
}

// options is a configuration's options: a flag of a command or an extension.
type options map[string]map[string]bool

var unitsEdits = []unitsEdit{
	{
		name: "edit a project's task options",
		apply: func(f map[string]string) {
			setJSON(f, "apps/web/putnami.json", "options", options{"test": {"types": false}})
		},
		reaches: []string{"/apps/web"},
	},
	{
		name: "edit an option of a Go project",
		apply: func(f map[string]string) {
			setJSON(f, "libs/a/putnami.json", "options", options{"test": {"race-changed": false}})
		},
		reaches: []string{"/libs/a"},
	},
	{
		// a is asked for the steps svc's upstream references name.
		name:    "add a dependency",
		apply:   func(f map[string]string) { setJSON(f, "apps/svc/putnami.json", "dependencies", []string{"b", "a"}) },
		reaches: []string{"/apps/svc", "/libs/a"},
	},
	{
		// svc's closure, which its closureFiles gates read, loses a.
		name:    "remove a dependency",
		apply:   func(f map[string]string) { setJSON(f, "libs/b/putnami.json", "dependencies", nil) },
		reaches: []string{"/apps/svc", "/libs/b"},
	},
	{
		// b's upstream references to a no longer ask for lint's steps.
		name: "disable a job of a project",
		apply: func(f map[string]string) {
			setJSON(f, "libs/b/putnami.json", "disable", map[string][]string{"jobs": {"lint"}})
		},
		reaches: []string{"/libs/a", "/libs/b"},
	},
	{
		name:    "tag a project",
		apply:   func(f map[string]string) { setJSON(f, "apps/svc/putnami.json", "tags", []string{"api"}) },
		reaches: []string{"/apps/svc"},
	},
	{
		name:    "turn an application into a library",
		apply:   func(f map[string]string) { setJSON(f, "apps/svc/putnami.json", "type", "library") },
		reaches: []string{"/apps/svc"},
	},
	{
		name: "rename a project its dependents name",
		apply: func(f map[string]string) {
			setJSON(f, "libs/a/putnami.json", "name", "alpha")
			setJSON(f, "libs/b/putnami.json", "dependencies", []string{"alpha"})
		},
		reaches: []string{"/libs/a", "/libs/b"},
	},
	{
		name:    "edit the scope above projects",
		apply:   func(f map[string]string) { setJSON(f, "libs/putnami.json", "tags", []string{"lib", "core"}) },
		reaches: []string{"/libs/a", "/libs/b", "/libs/ts"},
	},
	{
		name: "edit an extension setting",
		apply: func(f map[string]string) {
			setJSON(f, "putnami.workspace.json", "options", options{"@putnami/go": {"race-changed": false}})
		},
	},
	{
		name: "add a project",
		apply: func(f map[string]string) {
			f["apps/cli/putnami.json"] = `{"name":"cli","type":"application","extensions":["@putnami/go"],"dependencies":["a"]}`
			f["apps/cli/go.mod"] = "module example.com/cli\n\ngo 1.26\n"
			f["apps/cli/main.go"] = "package main\n\nfunc main() {}\n"
			setJSON(f, "apps/putnami.json", "includes", []string{"svc", "web", "cli"})
		},
	},
	{
		name: "remove a project",
		apply: func(f map[string]string) {
			for path := range f {
				if strings.HasPrefix(path, "libs/ts/") {
					delete(f, path)
				}
			}
			setJSON(f, "apps/web/putnami.json", "dependencies", nil)
			setJSON(f, "libs/putnami.json", "includes", []string{"a", "b"})
		},
	},
	{
		name: "nest a project in another",
		apply: func(f map[string]string) {
			f["apps/svc/tools/putnami.json"] = `{"name":"svc-tools","type":"library","extensions":["@putnami/go"]}`
			f["apps/svc/tools/go.mod"] = "module example.com/svc/tools\n\ngo 1.26\n"
			f["apps/svc/tools/tools.go"] = "package tools\n"
			setJSON(f, "apps/putnami.json", "includes", []string{"svc", "web", "svc/tools"})
		},
	},
}

// writeUnitsTree makes root hold files and nothing else of the fixture.
func writeUnitsTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for _, top := range []string{"libs", "apps", "putnami.workspace.json"} {
		if err := os.RemoveAll(filepath.Join(root, top)); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range slices.Sorted(maps.Keys(files)) {
		writeTestFile(t, filepath.Join(root, filepath.FromSlash(rel)), files[rel])
	}
	workspace.InvalidateLoadCache(root)
}

// unitsExtensions are the shipped Go and TypeScript manifests.
func unitsExtensions(t *testing.T) []*extensionmodel.ExtensionDescription {
	t.Helper()
	return []*extensionmodel.ExtensionDescription{
		loadShippedExtension(t, "go/extension", "@putnami/go"),
		loadShippedExtension(t, "typescript/extension", "@putnami/typescript"),
	}
}

var unitsCommands = []string{"build", "test", "lint"}

// planTree loads root as a run does and plans unitsCommands over every
// project, from held units when keep is set; the error of the load or the
// plan, rendered, is part of the outcome.
func planTree(t *testing.T, root string, exts []*extensionmodel.ExtensionDescription, held *Units, keep bool) ([]*jobmodel.ScheduledJob, *Units, string) {
	t.Helper()
	workspace.InvalidateLoadCache(root)
	ws, err := workspace.Load(root)
	if err != nil {
		return nil, nil, "load: " + err.Error()
	}
	if !keep {
		planned, err := Plan(ws, unitsCommands, ws.Projects, exts, nil, nil, nil, nil)
		if err != nil {
			return nil, nil, "plan: " + err.Error()
		}
		return planned, nil, ""
	}
	planned, units, err := PlanWithUnits(held, ws, unitsCommands, ws.Projects, exts, nil, nil, nil, nil)
	if err != nil {
		return nil, nil, "plan: " + err.Error()
	}
	return planned, units, ""
}

// renderPlan is a canonical render of planned, in plan order, of every field
// units and assembly set; it names a difference DeepEqual finds.
func renderPlan(planned []*jobmodel.ScheduledJob) string {
	var b strings.Builder
	for _, job := range planned {
		producer := ""
		if job.InvocationProducer != nil {
			producer = job.InvocationProducer.Key()
		}
		selected := make([]string, 0, len(job.SelectedProjects))
		for _, project := range job.SelectedProjects {
			selected = append(selected, project.ID)
		}
		encoded, err := json.Marshal(struct {
			Key, Extension, Shared, Producer string
			DependsOn, SerializeAfter, Gates []string
			Selected, Outputs                []string
			Inputs                           any
			Def, Step, Identity, Invocation  any
			CPUBudget                        int
			Supervisor, UserScope, Resources any
		}{
			job.Key(), job.Extension.Name, job.SharedExecutionID, producer,
			job.DependsOn, job.SerializeAfter, job.SessionPrerequisiteNoopGates,
			selected, job.ArtifactOutputs, job.ArtifactInputs,
			job.JobDef, job.Step, job.Identity, job.Invocation,
			job.CPUBudget, job.Supervisor, job.UserScope, job.ResourceProfile,
		})
		if err != nil {
			encoded = []byte(err.Error())
		}
		b.Write(encoded)
		b.WriteByte('\n')
	}
	return b.String()
}

// assertSamePlan fails when incremental is not cold, naming the first line
// the renders differ at.
func assertSamePlan(t *testing.T, step string, cold, incremental []*jobmodel.ScheduledJob) {
	t.Helper()
	coldRender, incrementalRender := renderPlan(cold), renderPlan(incremental)
	if coldRender != incrementalRender {
		coldLines, incrementalLines := strings.Split(coldRender, "\n"), strings.Split(incrementalRender, "\n")
		for i := range min(len(coldLines), len(incrementalLines)) {
			if coldLines[i] != incrementalLines[i] {
				t.Fatalf("%s: the incremental plan differs from the cold plan at job %d:\ncold:        %s\nincremental: %s", step, i, coldLines[i], incrementalLines[i])
			}
		}
		t.Fatalf("%s: the incremental plan has %d jobs, the cold plan %d", step, len(incrementalLines)-1, len(coldLines)-1)
	}
	if !reflect.DeepEqual(cold, incremental) {
		t.Fatalf("%s: the incremental plan renders as the cold plan but is not deeply equal to it", step)
	}
}

// planBothWays plans root cold and from held, checks the plans are equal,
// and returns the units the incremental plan used.
func planBothWays(t *testing.T, step, root string, exts []*extensionmodel.ExtensionDescription, held *Units) *Units {
	t.Helper()
	cold, _, coldErr := planTree(t, root, exts, nil, false)
	incremental, units, incrementalErr := planTree(t, root, exts, held, true)
	if coldErr != incrementalErr {
		t.Fatalf("%s: the cold plan fails with %q, the incremental plan with %q", step, coldErr, incrementalErr)
	}
	if coldErr != "" {
		// A tree no plan holds keeps the previous units for the next edit.
		return held
	}
	if len(cold) == 0 {
		t.Fatalf("%s: the fixture plans nothing", step)
	}
	assertSamePlan(t, step, cold, incremental)
	return units
}

func TestAPlanFromHeldUnitsIsTheColdPlanAfterEachConfigurationEdit(t *testing.T) {
	repotest.Require(t)
	spectest.Proves(t, "cli/job-planning-execution", "dependency-plan", "a-plan-from-held-units-is-the-cold-plan")
	exts := unitsExtensions(t)
	for _, edit := range unitsEdits {
		t.Run(edit.name, func(t *testing.T) {
			root := t.TempDir()
			files := unitsFixture()
			writeUnitsTree(t, root, files)
			held := planBothWays(t, "before", root, exts, nil)
			heldComputed, _ := held.Counts()

			edit.apply(files)
			writeUnitsTree(t, root, files)
			units := planBothWays(t, edit.name, root, exts, held)

			computed, reused := units.Counts()
			if edit.reaches == nil {
				if reused != 0 {
					t.Fatalf("the edit moves every unit's key, yet the plan took %d units from the held ones", reused)
				}
				return
			}
			if got := units.Computed(); !slices.Equal(got, edit.reaches) {
				t.Fatalf("the plan computed the units of %v, want only those the edit reaches, %v", got, edit.reaches)
			}
			if reused == 0 || computed >= heldComputed {
				t.Fatalf("the plan computed %d units and took %d from the %d held: it reused nothing", computed, reused, heldComputed)
			}
		})
	}
}

// Without an edit, the plan takes every unit from the held ones.
func TestAPlanOfAnUnchangedTreeTakesEveryHeldUnit(t *testing.T) {
	repotest.Require(t)
	exts := unitsExtensions(t)
	root := t.TempDir()
	writeUnitsTree(t, root, unitsFixture())
	held := planBothWays(t, "before", root, exts, nil)
	units := planBothWays(t, "again", root, exts, held)
	if computed, reused := units.Counts(); computed != 0 || reused != held.Len() {
		t.Fatalf("the plan computed %d units and took %d of the %d held", computed, reused, held.Len())
	}
}

// A cycle the edits introduce fails the cold load and the incremental one
// alike, and the units held before it answer the tree once it is removed.
func TestAPlanFromHeldUnitsIsTheColdPlanAcrossACycle(t *testing.T) {
	repotest.Require(t)
	spectest.Proves(t, "cli/job-planning-execution", "dependency-plan", "a-plan-from-held-units-is-the-cold-plan")
	exts := unitsExtensions(t)
	root := t.TempDir()
	files := unitsFixture()
	writeUnitsTree(t, root, files)
	held := planBothWays(t, "before", root, exts, nil)

	setJSON(files, "libs/a/putnami.json", "dependencies", []string{"b"})
	writeUnitsTree(t, root, files)
	if _, _, err := planTree(t, root, exts, held, true); err == "" {
		t.Fatal("a dependency cycle planned")
	}
	held = planBothWays(t, "a cycle introduced", root, exts, held)

	setJSON(files, "libs/a/putnami.json", "dependencies", nil)
	writeUnitsTree(t, root, files)
	planBothWays(t, "the cycle removed", root, exts, held)
}

// Random sequences of the corpus' edits, each planned from the units the
// previous plan left, give the cold plan at every step.
func TestRandomEditSequencesPlanAsColdPlans(t *testing.T) {
	repotest.Require(t)
	spectest.Proves(t, "cli/job-planning-execution", "dependency-plan", "a-plan-from-held-units-is-the-cold-plan")
	exts := unitsExtensions(t)
	steps := 8
	if testing.Short() {
		steps = 4
	}
	for _, seed := range []uint64{1, 2, 3} {
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, seed))
			root := t.TempDir()
			files := unitsFixture()
			writeUnitsTree(t, root, files)
			held := planBothWays(t, "before", root, exts, nil)
			var applied []string
			for range steps {
				edit := unitsEdits[rng.IntN(len(unitsEdits))]
				// An edit whose files the sequence removed applies to nothing.
				if !unitsEditApplies(files, edit) {
					continue
				}
				edit.apply(files)
				applied = append(applied, edit.name)
				writeUnitsTree(t, root, files)
				held = planBothWays(t, strings.Join(applied, " → "), root, exts, held)
			}
		})
	}
}

// unitsEditApplies says whether edit applies to files without failing.
func unitsEditApplies(files map[string]string, edit unitsEdit) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	edit.apply(maps.Clone(files))
	return true
}

// largeUnitsFixture is n projects, half Go and half TypeScript, each
// depending on up to two earlier projects of its language, under two scopes.
func largeUnitsFixture(n int) map[string]string {
	files := map[string]string{"putnami.workspace.json": `{"name":"ws","includes":["go","ts"]}`}
	var goIncludes, tsIncludes []string
	for i := range n {
		language, dir := "go", fmt.Sprintf("p%03d", i)
		if i%2 == 1 {
			language = "ts"
		}
		var deps []string
		for _, d := range []int{i - 2, i - 6} {
			if d >= 0 {
				deps = append(deps, fmt.Sprintf("%s-p%03d", language, d))
			}
		}
		config, _ := json.Marshal(struct {
			Name         string   `json:"name"`
			Type         string   `json:"type"`
			Extensions   []string `json:"extensions"`
			Dependencies []string `json:"dependencies,omitempty"`
		}{language + "-" + dir, "library", []string{"@putnami/" + map[string]string{"go": "go", "ts": "typescript"}[language]}, deps})
		path := language + "/" + dir
		files[path+"/putnami.json"] = string(config)
		if language == "go" {
			goIncludes = append(goIncludes, dir)
			files[path+"/go.mod"] = "module example.com/" + dir + "\n\ngo 1.26\n"
			files[path+"/lib.go"] = "package lib\n"
			files[path+"/lib_test.go"] = "package lib\n\nimport \"testing\"\n\nfunc TestLib(t *testing.T) {}\n"
		} else {
			tsIncludes = append(tsIncludes, dir)
			files[path+"/package.json"] = `{"name":"@example/` + dir + `","main":"src/index.ts"}`
			files[path+"/tsconfig.json"] = `{"include":["src","test"]}`
			files[path+"/src/index.ts"] = "export const v = 1;\n"
			files[path+"/test/index.test.ts"] = "import { v } from '../src/index';\n\nv;\n"
		}
	}
	scope := func(includes []string) string {
		encoded, _ := json.Marshal(struct {
			Schema   string   `json:"$schema"`
			Includes []string `json:"includes"`
		}{"https://putnami.dev/schemas/putnami-scope.json", includes})
		return string(encoded)
	}
	files["go/putnami.json"], files["ts/putnami.json"] = scope(goIncludes), scope(tsIncludes)
	return files
}

// TestMeasureAPlanFromHeldUnitsAgainstAColdPlan prints, for a large
// workspace after an edit of one project's options, the time and the units of
// a cold plan and of a plan from held units. It measures and asserts only that
// the plans are equal.
func TestMeasureAPlanFromHeldUnitsAgainstAColdPlan(t *testing.T) {
	repotest.Require(t)
	if os.Getenv("PUTNAMI_MEASURE_UNITS") == "" {
		t.Skip("set PUTNAMI_MEASURE_UNITS=<projects> to measure")
	}
	n := 600
	fmt.Sscan(os.Getenv("PUTNAMI_MEASURE_UNITS"), &n)
	exts := unitsExtensions(t)
	root := t.TempDir()
	files := largeUnitsFixture(n)
	for rel, content := range files {
		writeTestFile(t, filepath.Join(root, filepath.FromSlash(rel)), content)
	}
	workspace.InvalidateLoadCache(root)
	ws, err := workspace.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	_, held, err := PlanWithUnits(nil, ws, unitsCommands, ws.Projects, exts, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The edited project is a Go project in the middle of the chain.
	edited := fmt.Sprintf("go/p%03d/putnami.json", n/2&^1)
	setJSON(files, edited, "options", options{"test": {"race-changed": false}})
	writeTestFile(t, filepath.Join(root, filepath.FromSlash(edited)), files[edited])
	workspace.InvalidateLoadCache(root)
	if ws, err = workspace.Load(root); err != nil {
		t.Fatal(err)
	}
	const rounds = 5
	var coldBest, incrementalBest, assemblyOnly time.Duration
	var cold, incremental []*jobmodel.ScheduledJob
	var units *Units
	var coldAnswers, incrementalAnswers int64
	for range rounds {
		answers := workspace.ActivationHolds()
		start := time.Now()
		cold, err = Plan(ws, unitsCommands, ws.Projects, exts, nil, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); coldBest == 0 || d < coldBest {
			coldBest = d
		}
		coldAnswers = workspace.ActivationHolds() - answers
		answers = workspace.ActivationHolds()
		start = time.Now()
		incremental, units, err = PlanWithUnits(held, ws, unitsCommands, ws.Projects, exts, nil, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); incrementalBest == 0 || d < incrementalBest {
			incrementalBest = d
		}
		incrementalAnswers = workspace.ActivationHolds() - answers
		start = time.Now()
		if _, _, err = PlanWithUnits(units, ws, unitsCommands, ws.Projects, exts, nil, nil, nil, nil); err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); assemblyOnly == 0 || d < assemblyOnly {
			assemblyOnly = d
		}
	}
	assertSamePlan(t, "measure", cold, incremental)
	computed, reused := units.Counts()
	t.Logf("%d projects, %d jobs: cold plan %v, %d activation answers read from their witnesses; "+
		"plan from held units %v, %d answers read (%d units computed for %v, %d reused); every unit held %v",
		len(ws.Projects), len(cold), coldBest, coldAnswers, incrementalBest, incrementalAnswers,
		computed, units.Computed(), reused, assemblyOnly)
}
