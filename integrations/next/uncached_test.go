package next

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/stacks/stackstest"
)

// The delegated tool keys its own work: no task of the manifest is cached or
// reads another task's output, and the manifest declares no environment
// catalog, so the variables the tool reads enter no Putnami key.
func TestDelegatedTasksStayUncached(t *testing.T) {
	spectest.Proves(t, feature, "delegated-tasks-stay-uncached", "no-task-is-cached-or-bound")
	stackstest.AssertDelegatedTasksUncached(t, "putnami.extension.json")
}

// Next.js writes the app's .next folder from its build, its lint and the dev
// server a test script starts: the three tasks of one app write one
// project-scoped resource, so the planner never runs two of them at once.
func TestBuildLintAndTestOfOneAppWriteOneResource(t *testing.T) {
	spectest.Proves(t, feature, "delegated-tasks-take-turns", "build-lint-and-test-of-one-app-write-one-resource")
	data, err := os.ReadFile("putnami.extension.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Tasks map[string]struct {
			Writes []json.RawMessage `json:"writes"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, task := range []string{"build-run", "lint-run", "test-run"} {
		var writes []string
		for _, raw := range manifest.Tasks[task].Writes {
			var id string
			if json.Unmarshal(raw, &id) == nil {
				writes = append(writes, id)
			}
		}
		if !slices.Contains(writes, "next-dir") {
			t.Errorf("%s writes %v, want the project-scoped next-dir", task, writes)
		}
	}
}
