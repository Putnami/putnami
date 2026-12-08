//go:build !linux

package machineproc_test

import (
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// TestAWorkerThatEndsIsProvenOnlyOnLinux stands in for
// TestARunWhoseWorkerEndsRunsAgainInItsOwnProcess on a host that does not
// compile workerend_linux_test.go, because the worker's orphans are ended on
// Linux only. It reports the check as unsupported-host, so a local spec gate
// here sets the requirement apart instead of failing on it, while a Linux run
// still proves it. This file carries the negation of that file's build
// constraint, so every host compiles one side.
func TestAWorkerThatEndsIsProvenOnlyOnLinux(t *testing.T) {
	spectest.ProvenOnlyOn(t, []string{"linux"}, "cli/job-planning-execution", "the-machine-process-accelerates-and-never-decides", "a-run-whose-worker-ends-runs-in-its-own-process")
}
