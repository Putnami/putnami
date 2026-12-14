package bazel

import (
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/stacks/stackstest"
)

// The delegated tool keys its own work: no task of the manifest is cached or
// reads another task's output, and the manifest declares no environment
// catalog, so the variables the tool reads enter no Putnami key.
func TestDelegatedTasksStayUncached(t *testing.T) {
	spectest.Proves(t, "monorepo/bazel-delegated-stack", "delegated-tasks-stay-uncached", "no-task-is-cached-or-bound")
	stackstest.AssertDelegatedTasksUncached(t, "putnami.extension.json")
}
