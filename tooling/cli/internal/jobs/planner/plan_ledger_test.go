package planner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/repotest"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// planLedgerFile is the waste ledger of the plan, relative to the repository
// root.
const planLedgerFile = "tooling/cli/plan-ledger.json"

// planLedgerWorkspaceGroup is the plans group of the tasks a plan holds once
// for the workspace.
const planLedgerWorkspaceGroup = "workspace"

// planLedger is the ledger the check reads. Steps holds, for each extension
// by name, each step of StepCommands by task name with the reason that
// requires it. Plans holds, for each fixture project and the workspace, the
// tasks Commands plans under any parameter set of Params.
type planLedger struct {
	Commands     []string                             `json:"commands"`
	StepCommands []string                             `json:"stepCommands"`
	Params       map[string]map[string]any            `json:"params"`
	Steps        map[string]map[string]planLedgerStep `json:"steps"`
	Plans        map[string][]string                  `json:"plans"`
}

type planLedgerStep struct {
	Reason string `json:"reason"`
	// SharesExecutionWith names the task of the same project whose execution
	// this one shares when both are planned.
	SharesExecutionWith string `json:"sharesExecutionWith"`
}

// planLedgerExtensions are the first-party extensions the ledger covers,
// repository-relative.
var planLedgerExtensions = []string{"go/extension", "typescript/extension", "tooling/sdd-extension"}

// TestThePlanHoldsOnlyLedgeredTasks holds the size of the plan without
// measuring time, with the ledger as the only way to grow it:
//
//   - every step that the ledger's step commands run in the covered
//     extensions is in the ledger with its reason, and every ledger step is
//     still in a manifest, whatever condition plans it;
//   - a Go library, a TypeScript library and a Go library that holds a
//     decision registry, planned against the real manifests under each
//     parameter set of the ledger (the local and the CI defaults), plan
//     exactly the tasks the ledger's plans list;
//   - a task whose ledger step claims a shared execution gets one.
func TestThePlanHoldsOnlyLedgeredTasks(t *testing.T) {
	repotest.Require(t)
	t.Parallel()
	repoRoot := findJobsRepoRoot(t)
	ledger := readPlanLedger(t, repoRoot)
	extensions := loadPlanLedgerExtensions(t, repoRoot)

	var problems []string
	problems = append(problems, unledgeredManifestSteps(t, repoRoot, ledger)...)

	root := t.TempDir()
	projects, groups := writePlanLedgerFixtures(t, root)
	ws := testWorkspace(root, projects...)
	planned := map[string]map[string]bool{}
	paramSets := make([]string, 0, len(ledger.Params))
	for name := range ledger.Params {
		paramSets = append(paramSets, name)
	}
	sort.Strings(paramSets)
	for _, set := range paramSets {
		jobs, err := Plan(ws, ledger.Commands, projects, extensions, extension.ParamMap(ledger.Params[set]), nil, nil, nil)
		if err != nil {
			t.Fatalf("plan %s with the %s parameters: %v", strings.Join(ledger.Commands, ","), set, err)
		}
		byKey := map[string]*jobmodel.ScheduledJob{}
		for _, job := range jobs {
			byKey[job.Project.ID+"\x00"+job.JobDef.Name] = job
		}
		for _, job := range jobs {
			group, ok := groups[job.Project.ID]
			if !ok {
				group = planLedgerWorkspaceGroup
			}
			if planned[group] == nil {
				planned[group] = map[string]bool{}
			}
			planned[group][job.JobDef.Name] = true
			step, ok := ledger.Steps[job.Extension.Name][job.JobDef.Name]
			if !ok {
				problems = append(problems, set+": "+group+": "+job.JobDef.Name+" of "+job.Extension.Name+" is planned and its step is not in the ledger")
				continue
			}
			if step.SharesExecutionWith == "" {
				continue
			}
			leader, ok := byKey[job.Project.ID+"\x00"+step.SharesExecutionWith]
			if ok && (job.SharedExecutionID == "" || job.SharedExecutionID != leader.SharedExecutionID) {
				problems = append(problems, set+": "+group+": "+job.JobDef.Name+" claims to share "+step.SharesExecutionWith+"'s execution and does not")
			}
		}
	}

	for group, tasks := range planned {
		listed := map[string]bool{}
		for _, name := range ledger.Plans[group] {
			listed[name] = true
		}
		for name := range tasks {
			if !listed[name] {
				problems = append(problems, group+": "+name+" is planned and not in the ledger's plans; add it with the reason its step requires, or remove it from the plan")
			}
		}
	}
	for group, names := range ledger.Plans {
		for _, name := range names {
			if !planned[group][name] {
				problems = append(problems, group+": "+name+" is in the ledger's plans and no longer planned; remove it from the ledger")
			}
		}
	}

	sort.Strings(problems)
	if len(problems) > 0 {
		t.Fatalf("the plan and %s differ:\n%s", planLedgerFile, strings.Join(problems, "\n"))
	}
}

// unledgeredManifestSteps compares the steps the covered manifests run in the
// ledger's step commands with the ledger's steps, both ways.
func unledgeredManifestSteps(t *testing.T, repoRoot string, ledger planLedger) []string {
	t.Helper()
	var problems []string
	seen := map[string]bool{}
	for _, rel := range planLedgerExtensions {
		data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel), extension.ManifestFilename))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		var manifest struct {
			Name     string `json:"name"`
			Commands map[string]struct {
				Run []struct {
					ID string `json:"id"`
				} `json:"run"`
			} `json:"commands"`
		}
		if err := json.Unmarshal(data, &manifest); err != nil {
			t.Fatalf("decode %s: %v", rel, err)
		}
		for _, command := range ledger.StepCommands {
			for _, step := range manifest.Commands[command].Run {
				name := command + "~" + step.ID
				seen[manifest.Name+"\x00"+name] = true
				entry, ok := ledger.Steps[manifest.Name][name]
				switch {
				case !ok:
					problems = append(problems, manifest.Name+": step "+name+" is not in the ledger; add it with the reason that requires it")
				case strings.TrimSpace(entry.Reason) == "":
					problems = append(problems, manifest.Name+": step "+name+" has no reason in the ledger")
				}
			}
		}
	}
	for extensionName, steps := range ledger.Steps {
		for name := range steps {
			if !seen[extensionName+"\x00"+name] {
				problems = append(problems, extensionName+": step "+name+" is in the ledger and no manifest runs it; remove it from the ledger")
			}
		}
	}
	return problems
}

// writePlanLedgerFixtures writes the ledger's fixture projects under root and
// returns them with the plans group of each.
func writePlanLedgerFixtures(t *testing.T, root string) ([]*workspace.Project, map[string]string) {
	t.Helper()
	groups := map[string]string{}
	var projects []*workspace.Project
	add := func(group string, project *workspace.Project, files map[string]string) {
		for rel, contents := range files {
			writeProjectFile(t, root, project.Path, rel, contents)
		}
		groups[project.ID] = group
		projects = append(projects, project)
	}
	add("go-library", &workspace.Project{
		ID: "/golib", Name: "example.com/golib", Path: "golib", Type: "library",
		Tags: []string{"go"}, Extensions: []string{"/go/extension"},
	}, map[string]string{
		"go.mod":      "module example.com/golib\n\ngo 1.26\n",
		"lib.go":      "package golib\n\n// A returns one.\nfunc A() int { return 1 }\n",
		"lib_test.go": "package golib\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif A() != 1 {\n\t\tt.Fatal(\"A\")\n\t}\n}\n",
	})
	add("ts-library", &workspace.Project{
		ID: "/tslib", Name: "tslib", Path: "tslib", Type: "library",
		Tags: []string{"ts"}, Extensions: []string{"/typescript/extension"},
	}, map[string]string{
		"package.json":       `{"name":"tslib","version":"0.0.0","type":"module"}`,
		"tsconfig.json":      `{"compilerOptions":{"strict":true}}`,
		"src/index.ts":       "export const a = 1;\n",
		"test/index.test.ts": "import { expect, test } from 'bun:test';\nimport { a } from '../src/index';\n\ntest('a', () => expect(a).toBe(1));\n",
	})
	add("go-library-with-decisions", &workspace.Project{
		ID: "/declib", Name: "example.com/declib", Path: "declib", Type: "library",
		Tags: []string{"go"}, Extensions: []string{"/go/extension", "/tooling/sdd-extension"},
	}, map[string]string{
		"go.mod":                "module example.com/declib\n\ngo 1.26\n",
		"lib.go":                "package declib\n",
		"decisions/choice.json": `{"protocolVersion":1,"id":"choice","statement":"a choice","settled":"2026-12-09","settledBy":"owner","check":{"kind":"json-value","files":["go.mod"],"pointer":"","rule":"notEquals","value":"","whenMissing":"violated"}}`,
	})
	return projects, groups
}

func readPlanLedger(t *testing.T, repoRoot string) planLedger {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(planLedgerFile)))
	if err != nil {
		t.Fatalf("read the plan ledger: %v", err)
	}
	var ledger planLedger
	if err := json.Unmarshal(data, &ledger); err != nil {
		t.Fatalf("decode %s: %v", planLedgerFile, err)
	}
	if len(ledger.Commands) == 0 || len(ledger.StepCommands) == 0 || len(ledger.Params) == 0 ||
		len(ledger.Steps) == 0 || len(ledger.Plans) == 0 {
		t.Fatalf("%s lacks commands, stepCommands, params, steps or plans", planLedgerFile)
	}
	return ledger
}

func loadPlanLedgerExtensions(t *testing.T, repoRoot string) []*extension.ExtensionDescription {
	t.Helper()
	var loaded []*extension.ExtensionDescription
	for _, rel := range planLedgerExtensions {
		ext := extension.LoadExtensionFromDir(filepath.Join(repoRoot, filepath.FromSlash(rel)), "/"+rel)
		if ext == nil {
			t.Fatalf("%s/%s did not load", rel, extension.ManifestFilename)
		}
		ext.RelPath = rel
		for _, job := range ext.Jobs {
			job.ExtensionPath = rel
		}
		loaded = append(loaded, ext)
	}
	return loaded
}
