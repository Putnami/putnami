//go:build !(linux && (amd64 || arm64))

package machineproc_test

import (
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// jobControlHosts are the hosts that compile jobcontrol_linux_test.go and
// hookjobcontrol_linux_test.go: this file carries the negation of their build
// constraint, so every host compiles one side.
var jobControlHosts = []string{"linux/amd64", "linux/arm64"}

// TestJobControlChecksRunOnlyOnLinux stands in for the Linux job-control tests
// on a host that does not compile them: it reports their checks as
// unsupported-host, so a local spec gate here sets their requirements apart
// instead of failing on them, while a Linux run still proves them.
func TestJobControlChecksRunOnlyOnLinux(t *testing.T) {
	for _, binding := range []struct{ requirement, check string }{
		{"a-background-job-is-never-held-by-its-terminal", "a-job-that-sets-the-terminal-ends-in-a-worker-and-in-its-own-process"},
		{"a-background-job-is-never-held-by-its-terminal", "a-job-that-reads-the-terminal-gets-eio"},
		{"a-background-job-is-never-held-by-its-terminal", "a-process-stopped-by-job-control-is-reported-and-ended"},
		{"a-workspace-hook-is-never-held-by-its-terminal", "a-hook-that-sets-the-terminal-ends-before-its-timeout"},
		{"a-workspace-hook-is-never-held-by-its-terminal", "a-hook-that-reads-the-terminal-gets-eio"},
		{"a-workspace-hook-is-never-held-by-its-terminal", "a-hook-stopped-by-job-control-is-reported-as-stopped"},
	} {
		spectest.ProvenOnlyOn(t, jobControlHosts, "cli/job-planning-execution", binding.requirement, binding.check)
	}
}
