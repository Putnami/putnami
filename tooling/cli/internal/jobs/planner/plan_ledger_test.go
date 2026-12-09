package planner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/repotest"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// planLedgerFile is the waste ledger of the plan, relative to the repository
// root.
const planLedgerFile = "tooling/cli/plan-ledger.json"

// planLedgerWorkspaceGroup is the ledger group of the tasks a plan holds once
// for the workspace.
const planLedgerWorkspaceGroup = "workspace"

// planLedger is the part of the ledger the check reads: for each group, each
// task the plan holds, by name, with the reason that requires it.
type planLedger struct {
	Commands []string                              `json:"commands"`
	Projects map[string]map[string]planLedgerEntry `json:"projects"`
}

type planLedgerEntry struct {
	Reason string `json:"reason"`
}

// planLedgerExtensions are the first-party extensions the ledger's projects
// use, repository-relative.
var planLedgerExtensions = []string{"go/extension", "typescript/extension", "tooling/sdd-extension"}

// TestThePlanHoldsOnlyLedgeredTasks holds the size of the plan without
// measuring time: it plans a Go library, a TypeScript library and a Go library
// that holds a decision registry against the real first-party extensions, and
// requires each planned task to be in the ledger with its reason, and each
// ledger entry to be planned. A new task, a new step of a first-party
// extension or a step that starts planning for a library, enters the plan only
// through the ledger; a task removed from the plan leaves it.
func TestThePlanHoldsOnlyLedgeredTasks(t *testing.T) {
	repotest.Require(t)
	t.Parallel()
	repoRoot := findJobsRepoRoot(t)
	ledger := readPlanLedger(t, repoRoot)

	root := t.TempDir()
	groups := map[string]string{}
	var projects []*workspace.Project
	addProject := func(group string, project *workspace.Project, files map[string]string) {
		for rel, contents := range files {
			writeProjectFile(t, root, project.Path, rel, contents)
		}
		groups[project.ID] = group
		projects = append(projects, project)
	}
	addProject("go-library", &workspace.Project{
		ID: "/golib", Name: "example.com/golib", Path: "golib", Type: "library",
		Tags: []string{"go"}, Extensions: []string{"/go/extension"},
	}, map[string]string{
		"go.mod":      "module example.com/golib\n\ngo 1.26\n",
		"lib.go":      "package golib\n\n// A returns one.\nfunc A() int { return 1 }\n",
		"lib_test.go": "package golib\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif A() != 1 {\n\t\tt.Fatal(\"A\")\n\t}\n}\n",
	})
	addProject("ts-library", &workspace.Project{
		ID: "/tslib", Name: "tslib", Path: "tslib", Type: "library",
		Tags: []string{"ts"}, Extensions: []string{"/typescript/extension"},
	}, map[string]string{
		"package.json":       `{"name":"tslib","version":"0.0.0","type":"module"}`,
		"tsconfig.json":      `{"compilerOptions":{"strict":true}}`,
		"src/index.ts":       "export const a = 1;\n",
		"test/index.test.ts": "import { expect, test } from 'bun:test';\nimport { a } from '../src/index';\n\ntest('a', () => expect(a).toBe(1));\n",
	})
	addProject("go-library-with-decisions", &workspace.Project{
		ID: "/declib", Name: "example.com/declib", Path: "declib", Type: "library",
		Tags: []string{"go"}, Extensions: []string{"/go/extension", "/tooling/sdd-extension"},
	}, map[string]string{
		"go.mod":                "module example.com/declib\n\ngo 1.26\n",
		"lib.go":                "package declib\n",
		"decisions/choice.json": `{"protocolVersion":1,"id":"choice","statement":"a choice","settled":"2026-12-09","settledBy":"owner","check":{"kind":"json-value","files":["go.mod"],"pointer":"","rule":"notEquals","value":"","whenMissing":"violated"}}`,
	})

	ws := testWorkspace(root, projects...)
	planned, err := Plan(ws, ledger.Commands, projects, loadPlanLedgerExtensions(t, repoRoot), nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("plan %s: %v", strings.Join(ledger.Commands, ","), err)
	}

	got := map[string]map[string]bool{}
	for _, job := range planned {
		group, ok := groups[job.Project.ID]
		if !ok {
			group = planLedgerWorkspaceGroup
		}
		if got[group] == nil {
			got[group] = map[string]bool{}
		}
		got[group][job.JobDef.Name] = true
	}

	var problems []string
	for group, tasks := range got {
		for name := range tasks {
			entry, ok := ledger.Projects[group][name]
			switch {
			case !ok:
				problems = append(problems, group+": "+name+" is planned and not in the ledger; add it with the reason that requires it, or remove it from the plan")
			case strings.TrimSpace(entry.Reason) == "":
				problems = append(problems, group+": "+name+" has no reason in the ledger")
			}
		}
	}
	for group, tasks := range ledger.Projects {
		for name := range tasks {
			if !got[group][name] {
				problems = append(problems, group+": "+name+" is in the ledger and no longer planned; remove it from the ledger")
			}
		}
	}
	sort.Strings(problems)
	if len(problems) > 0 {
		t.Fatalf("the plan and %s differ:\n%s", planLedgerFile, strings.Join(problems, "\n"))
	}

	ceiling := 0
	for _, tasks := range ledger.Projects {
		ceiling += len(tasks)
	}
	if len(planned) > ceiling {
		t.Fatalf("the plan holds %d tasks, above the ledger's %d", len(planned), ceiling)
	}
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
	if len(ledger.Commands) == 0 || len(ledger.Projects) == 0 {
		t.Fatalf("%s names no command or no project", planLedgerFile)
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
