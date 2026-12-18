package lifecycle

import (
	"errors"
	"os"
	"testing"

	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/fixtureproc"
)

// Registry fixtures in this package stand up their own HTTP server and select
// it through PUTNAMI_REGISTRY_URL or the workspace's registries.put entry. A
// hosted run exports an invocation broker that wins over every authored route
// and answers 401 to a test archive, so the process drops it before any test
// runs. Tests that exercise the broker set it themselves with t.Setenv.
//
// The toolchain fixtures are fixtureproc programs; the process removes the
// helper build they are copies of once every test ran.
func TestMain(m *testing.M) {
	// No CLI a test runs in process records or sends usage telemetry, nor
	// prints its notice; the endpoint refuses, so even a home whose
	// configuration turns telemetry on reaches no receiver.
	os.Setenv("DO_NOT_TRACK", "1")
	os.Setenv("PUTNAMI_TELEMETRY_ENDPOINT", "http://127.0.0.1:1")
	// No test starts the host's CLI to resolve a registry credential.
	os.Unsetenv(extension.PrivatePutRegistryURLEnv)
	// The running executable is this test binary: an upgrade that refreshed
	// completions with it would run the suite again, without end. A test that
	// exercises the fallback names its own stand-in.
	completionExecutable = func() (string, error) {
		return "", errors.New("the test binary generates no completions")
	}
	code := m.Run()
	fixtureproc.Remove()
	os.Exit(code)
}
