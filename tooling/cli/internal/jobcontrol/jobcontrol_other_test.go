//go:build !(linux && (amd64 || arm64))

package jobcontrol

import (
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// TestJobControlChecksRunOnlyOnLinux stands in for jobcontrol_linux_test.go
// and stop_linux_test.go on a host that does not compile them: it carries the
// negation of their build constraint and reports their checks as
// unsupported-host, so a local spec gate here sets them apart while a Linux
// run still proves them.
func TestJobControlChecksRunOnlyOnLinux(t *testing.T) {
	hosts := []string{"linux/amd64", "linux/arm64"}
	for _, check := range []string{
		"an-interactive-job-keeps-the-cli-dispositions",
		"a-process-stopped-by-job-control-is-reported-and-ended",
	} {
		spectest.ProvenOnlyOn(t, hosts, "cli/job-planning-execution", "a-background-job-is-never-held-by-its-terminal", check)
	}
}
