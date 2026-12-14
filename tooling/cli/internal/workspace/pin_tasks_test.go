package workspace

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/protocol/features/spectest"
)

// pinnedGoManifest is an installed Go extension whose describe step runs a
// codegen runtime entry and whose other steps run the main executable.
const pinnedGoManifest = `{
  "name": "@fixture/go",
  "version": "1.0.0",
  "runtime": {"executable": "bin/putnami-go", "entries": {"codegen": {"executable": "bin/putnami-go-codegen"}}, "compiledInputs": ["cmd/**"]},
  "commands": {
    "build": {"run": [
      {"id": "describe", "task": "go-describe", "dependsOn": ["^describe"]},
      {"id": "compile", "task": "go-compile", "dependsOn": ["describe"]}
    ]},
    "test": {"run": [{"id": "test", "task": "go-test"}]}
  },
  "tasks": {
    "go-describe": {"kind": "exec", "command": "{extensionRuntime}", "runtimeEntry": "codegen", "inputs": {"sources": {"from": "project", "files": ["**/*.go"]}}},
    "go-compile": {"kind": "exec", "command": "{extensionRuntime}", "inputs": {"sources": {"from": "project", "files": ["**/*.go"]}}},
    "go-test": {"kind": "exec", "command": "{extensionRuntime}", "inputs": {"sources": {"from": "project", "files": ["**/*.go"]}}}
  }
}
`

// pinnedTSManifest is an installed TypeScript extension with one build task.
const pinnedTSManifest = `{
  "name": "@fixture/typescript",
  "version": "1.0.0",
  "runtime": {"executable": "bin/putnami-ts"},
  "commands": {
    "build": {"run": [{"id": "bundle", "task": "ts-bundle"}]}
  },
  "tasks": {
    "ts-bundle": {"kind": "exec", "command": "{extensionRuntime}", "inputs": {"sources": {"from": "project", "files": ["**/*.ts"]}}}
  }
}
`

// pinnedExtManifest is an in-workspace extension, built under @fixture/go,
// whose runtime is prepared from its own sources.
const pinnedExtManifest = `{
  "name": "@fixture/ext",
  "version": "1.0.0",
  "runtime": {"executable": "bin/ext", "prepare": {"command": "build", "inputs": ["**/*.go"]}},
  "commands": {
    "check": {"run": [{"id": "check", "task": "ext-check"}]}
  },
  "tasks": {
    "ext-check": {"kind": "exec", "command": "{extensionRuntime}", "inputs": {"sources": {"from": "project", "files": ["**/*.go"]}}}
  }
}
`

const pinnedLock = `{
  "version": 5,
  "extensions": {
    "@fixture/go": {"version": "GO_VERSION"},
    "@fixture/typescript": {"version": "1.0.0"}
  },
  "templates": {}
}
`

func installedFixture(t *testing.T, manifestJSON string) *extensionmodel.ExtensionDescription {
	t.Helper()
	var manifest extensionmodel.Manifest
	if err := json.Unmarshal([]byte(manifestJSON), &manifest); err != nil {
		t.Fatal(err)
	}
	return extensionmodel.Resolve(&manifest, filepath.Join(t.TempDir(), "installed"))
}

// selectPinMove commits a workspace whose lock pins @fixture/go 1.0.0, moves
// the pin to 1.1.0 in the working tree, and selects against main with pins
// answering the comparison. A Go service depends on a Go library, a web
// project runs TypeScript, and a mixed project runs both.
func selectPinMove(t *testing.T, pins []PinComparison) ImpactedSelection {
	t.Helper()
	return selectPinMoveWith(t, pinMoveCase{pins: pins})
}

// pinMoveCase is one selection over the pin-move fixture: what the pin
// comparison answers, the in-workspace extension runtimes the runtime
// comparison proves unchanged, and the files the change edits beside the lock.
type pinMoveCase struct {
	pins      []PinComparison
	unchanged []string
	edits     []string
	compared  *[]string
	// extDependsOnLib makes the in-workspace extension import the Go library.
	extDependsOnLib bool
}

func selectPinMoveWith(t *testing.T, c pinMoveCase) ImpactedSelection {
	t.Helper()
	root := t.TempDir()
	gitInitWithBaseline(t, root)
	for _, file := range []string{
		"apps/svc/main.go", "apps/lib/lib.go", "apps/web/main.ts", "apps/mixed/main.go", "apps/mixed/main.ts",
		"tools/ext/main.go", "apps/user/main.go",
	} {
		writeFile(t, filepath.Join(root, file), "// fixture\n")
	}
	writeFile(t, filepath.Join(root, "putnami.lock.json"), strings.ReplaceAll(pinnedLock, "GO_VERSION", "1.0.0"))
	runGitForImpact(t, root, "add", "-A")
	runGitForImpact(t, root, "commit", "-m", "fixture")
	writeFile(t, filepath.Join(root, "putnami.lock.json"), strings.ReplaceAll(pinnedLock, "GO_VERSION", "1.1.0"))
	for _, file := range c.edits {
		writeFile(t, filepath.Join(root, file), "// edited\n")
	}

	ws := workspacemodel.NewWorkspace(root, nil, []*workspacemodel.Project{
		{ID: "/apps/lib", Name: "lib", Path: "apps/lib", Extensions: []string{"@fixture/go"}},
		{ID: "/apps/svc", Name: "svc", Path: "apps/svc", Dependencies: []string{"lib"}, Extensions: []string{"@fixture/go"}},
		{ID: "/apps/web", Name: "web", Path: "apps/web", Extensions: []string{"@fixture/typescript"}},
		{ID: "/apps/mixed", Name: "mixed", Path: "apps/mixed", Extensions: []string{"@fixture/go", "@fixture/typescript"}},
		// An in-workspace extension built with @fixture/go, and a project
		// that runs under it.
		{ID: "/tools/ext", Name: "@fixture/ext", Path: "tools/ext", Extensions: []string{"@fixture/go"}},
		{ID: "/apps/user", Name: "user", Path: "apps/user", Extensions: []string{"/tools/ext"}},
	})
	if c.extDependsOnLib {
		ws.ProjectByID("/tools/ext").Dependencies = []string{"lib"}
	}
	ext := installedFixture(t, pinnedExtManifest)
	ext.Path, ext.RelPath, ext.LocalSource = filepath.Join(root, "tools", "ext"), "tools/ext", true
	index := NewTaskIndex(ws, []*extensionmodel.ExtensionDescription{
		installedFixture(t, pinnedGoManifest), installedFixture(t, pinnedTSManifest), ext,
	}, nil)
	var asked string
	selection, err := ImpactedSelectionWithOptions(ws, "main", ImpactedSelectionOptions{
		Tasks: index,
		ComparePins: func(diffBase string) []PinComparison {
			asked = diffBase
			return c.pins
		},
		CompareRuntimes: func(candidates []string, _ string) []RuntimeComparison {
			if c.compared != nil {
				*c.compared = append(*c.compared, candidates...)
			}
			var answers []RuntimeComparison
			for _, id := range candidates {
				answers = append(answers, RuntimeComparison{Project: id, Unchanged: slices.Contains(c.unchanged, id)})
			}
			return answers
		},
	})
	if err != nil {
		t.Fatalf("ImpactedSelectionWithOptions: %v", err)
	}
	if asked == "" {
		t.Fatal("a lock change did not ask for the pin comparison")
	}
	return selection
}

func selectedIDs(selection ImpactedSelection) []string {
	ids := make([]string, 0, len(selection.Projects))
	for _, p := range selection.Projects {
		ids = append(ids, p.ID)
	}
	slices.Sort(ids)
	return ids
}

// A moved pin whose codegen entry moved selects the tasks that run it, and
// what depends on them, in every project that runs the extension, and no task
// of another extension: the TypeScript project stays out, and the mixed
// project runs no TypeScript task.
func TestImpactedSelection_APinMoveSelectsTheTasksWhoseKeyMoved(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-pin-move-selects-the-tasks-whose-key-moved")
	selection := selectPinMove(t, []PinComparison{{Extension: "@fixture/go", MovedEntries: []string{"codegen"}}})

	if got, want := selectedIDs(selection), []string{"/apps/lib", "/apps/mixed", "/apps/svc", "/tools/ext"}; !slices.Equal(got, want) {
		t.Fatalf("selected %v, want %v", got, want)
	}
	want := []string{"build~compile", "build~describe"}
	for _, id := range []string{"/apps/lib", "/apps/mixed", "/apps/svc", "/tools/ext"} {
		if got := selection.Trace.ScopeOf(id); !slices.Equal(got, want) {
			t.Errorf("%s runs %v, want %v", id, got, want)
		}
		seeds := selection.Trace.Seeds[id]
		if len(seeds) != 1 || seeds[0].Kind != "extension-pin" || seeds[0].Via != "@fixture/go" || seeds[0].File != "putnami.lock.json" {
			t.Errorf("%s seeds = %+v, want one extension-pin seed of @fixture/go", id, seeds)
		}
	}
	if note := selection.PinComparisonsExplanation(); !strings.Contains(note, "@fixture/go re-keys the tasks of its codegen executable") {
		t.Errorf("explanation = %q", note)
	}
}

// A moved pin whose every entry digest is the base's selects nothing more
// than the lock change itself does: here, nothing.
func TestImpactedSelection_APinMoveWithUnchangedHandlersSelectsNothingMore(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-pin-move-with-unchanged-handlers-selects-nothing-more")
	selection := selectPinMove(t, []PinComparison{{Extension: "@fixture/go"}})
	if len(selection.Projects) != 0 {
		t.Fatalf("selected %v, want nothing", selectedIDs(selection))
	}
	if note := selection.PinComparisonsExplanation(); !strings.Contains(note, "@fixture/go re-keys no task") {
		t.Errorf("explanation = %q", note)
	}
}

// A pin the selection cannot compare selects every task of its extension,
// where the extension runs, and still no task of another extension.
func TestImpactedSelection_APinMoveWithoutABaseArchiveSelectsEveryTaskOfTheExtension(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-pin-move-without-a-base-archive-selects-every-task-of-the-extension")
	selection := selectPinMove(t, []PinComparison{{Extension: "@fixture/go", Every: true, Reason: "offline"}})
	if got, want := selectedIDs(selection), []string{"/apps/lib", "/apps/mixed", "/apps/svc", "/tools/ext"}; !slices.Equal(got, want) {
		t.Fatalf("selected %v, want %v", got, want)
	}
	want := []string{"build~compile", "build~describe", "test~test"}
	for _, id := range []string{"/apps/lib", "/apps/mixed", "/apps/svc", "/tools/ext"} {
		if got := selection.Trace.ScopeOf(id); !slices.Equal(got, want) {
			t.Errorf("%s runs %v, want %v", id, got, want)
		}
	}
}

// A moved pin whose probe executable may answer differently re-keys every
// task of each project it describes, through the metadata digest every key
// carries: those projects run whole, the mixed one's TypeScript tasks
// included, while a project it does not describe stays out.
func TestImpactedSelection_APinMoveWhoseProbeMovedSelectsTheProjectsItDescribes(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-pin-move-selects-the-tasks-whose-key-moved")
	selection := selectPinMoveWith(t, pinMoveCase{
		pins:      []PinComparison{{Extension: "@fixture/go", MovedEntries: []string{""}, ProbeMoved: true}},
		unchanged: []string{"/tools/ext"},
	})
	if got, want := selectedIDs(selection), []string{"/apps/lib", "/apps/mixed", "/apps/svc", "/tools/ext"}; !slices.Equal(got, want) {
		t.Fatalf("selected %v, want %v", got, want)
	}
	for _, id := range []string{"/apps/lib", "/apps/mixed", "/apps/svc", "/tools/ext"} {
		if got := selection.Trace.ScopeOf(id); got != nil {
			t.Errorf("%s runs %v, want every task", id, got)
		}
	}
	if note := selection.PinComparisonsExplanation(); !strings.Contains(note, "each project it describes") {
		t.Errorf("explanation = %q", note)
	}
}

// A pin moves no file an in-workspace extension prepares its runtime from:
// when the extension's runtime compares unchanged, its consumers are left
// out, though the pin re-keyed the extension project whole. When it cannot be
// proved unchanged, the consumer runs.
func TestImpactedSelection_APinMoveReachesAConsumerOnlyThroughAMovedRuntime(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-pin-move-with-unchanged-handlers-selects-nothing-more")
	probe := []PinComparison{{Extension: "@fixture/go", MovedEntries: []string{""}, ProbeMoved: true}}
	var compared []string
	cut := selectPinMoveWith(t, pinMoveCase{pins: probe, unchanged: []string{"/tools/ext"}, compared: &compared})
	if slices.Contains(selectedIDs(cut), "/apps/user") {
		t.Errorf("a consumer of an unchanged runtime was selected: %v", selectedIDs(cut))
	}
	if !slices.Contains(compared, "/tools/ext") {
		t.Errorf("the pin-seeded extension's runtime was not compared: %v", compared)
	}
	kept := selectPinMoveWith(t, pinMoveCase{pins: probe})
	if !slices.Contains(selectedIDs(kept), "/apps/user") {
		t.Errorf("a consumer of a runtime not proved unchanged was left out: %v", selectedIDs(kept))
	}
}

// A file the change edits in the extension itself makes it a seed of its own:
// its consumer runs whatever the pin answer, the probe's whole seed included.
func TestImpactedSelection_APinMoveKeepsTheConsumersOfAChangedExtension(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-pin-move-selects-the-tasks-whose-key-moved")
	for _, pins := range [][]PinComparison{
		{{Extension: "@fixture/go", MovedEntries: []string{""}, ProbeMoved: true}},
		{{Extension: "@fixture/go", MovedEntries: []string{"codegen"}}},
	} {
		selection := selectPinMoveWith(t, pinMoveCase{pins: pins, unchanged: []string{"/tools/ext"}, edits: []string{"tools/ext/main.go"}})
		if !slices.Contains(selectedIDs(selection), "/apps/user") {
			t.Errorf("pins %+v: the consumer of a changed extension was left out: %v", pins, selectedIDs(selection))
		}
	}
}

// A change to a library the extension imports moves its runtime: its consumer
// runs, whatever whole seed the pin adds to the extension.
func TestImpactedSelection_APinMoveKeepsTheConsumersOfAnExtensionWhoseLibraryChanged(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-pin-move-selects-the-tasks-whose-key-moved")
	selection := selectPinMoveWith(t, pinMoveCase{
		pins:            []PinComparison{{Extension: "@fixture/go", MovedEntries: []string{""}, ProbeMoved: true}},
		edits:           []string{"apps/lib/lib.go"},
		extDependsOnLib: true,
	})
	if !slices.Contains(selectedIDs(selection), "/apps/user") {
		t.Errorf("the consumer of an extension whose library changed was left out: %v", selectedIDs(selection))
	}
}
