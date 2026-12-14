package testprovider

import (
	"strings"
	"testing"

	pdb "go.putnami.dev/protocol/database"
	"go.putnami.dev/protocol/features/spectest"
)

// The run's test database mode, not CI, decides whether a suite whose
// database does not answer fails: CI alone skips it, and the require mode
// fails it.
func TestForTestReadsTheRunModeNotCI(t *testing.T) {
	spectest.Proves(t, "database/datasource-contract", "the-go-test-provider-reads-the-test-binding", "ci-does-not-make-a-suite-fail")
	t.Setenv(EnvTestBinding, "")
	for _, tc := range []struct {
		name, ci, runMode, want string
	}{
		{"CI in an auto run", "true", "auto", "skip"},
		{"CI without a run mode", "1", "", "skip"},
		{"a require run off CI", "", "require", "fail"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CI", tc.ci)
			t.Setenv(envTestDBMode, tc.runMode)
			r := runForTest(t, Options{Binding: unreachableBinding(pdb.TestModeAuto)})
			if r.outcome != tc.want {
				t.Fatalf("outcome = %s (%s), want %s", r.outcome, r.message, tc.want)
			}
			if tc.want == "skip" && !strings.Contains(r.message, "a run whose test database mode is require") {
				t.Errorf("skip %q does not name the require mode that fails it", r.message)
			}
		})
	}
}
