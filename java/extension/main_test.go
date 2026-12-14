package java

import (
	"os"
	"testing"

	"go.putnami.dev/sdk/extension/cpubudget"
)

// TestMain runs the tests with a CPU budget of 2, whatever the job that runs
// them was granted, so the steps they read expand {cpus} to 2, and without the
// machine's JAVA_HOME, so the toolchain check reads the stub javac a test
// puts on PATH.
func TestMain(m *testing.M) {
	_ = os.Setenv(cpubudget.Env, "2")
	_ = os.Unsetenv("JAVA_HOME")
	os.Exit(m.Run())
}
