package versioncmd

import (
	"os"
	"testing"

	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/launch"
)

// fakeCLIReportsEnv turns a copy of this test binary into a CLI: run as
// `<copy> --version` with the variable set, it prints the variable's value and
// exits. It is how a Windows test ships a CLI that reports a version, because
// Windows runs no shell script.
const fakeCLIReportsEnv = "PUTNAMI_VERSIONCMD_FAKE_CLI_REPORTS"

// Registry fixtures in this package stand up their own HTTP server and select
// it through PUTNAMI_REGISTRY_URL or the workspace's registries.put entry. A
// hosted run exports an invocation broker that wins over every authored route
// and answers 401 to a test archive, so the process drops it before any test
// runs. Tests that exercise the broker set it themselves with t.Setenv.
//
// The process drops the two markers of a hosted job as well, so no test runs
// as a job of a hosted run.
func TestMain(m *testing.M) {
	if reports, ok := os.LookupEnv(fakeCLIReportsEnv); ok && len(os.Args) == 2 && os.Args[1] == "--version" {
		answerVersionAsFakeCLI(reports)
		os.Exit(0)
	}
	os.Unsetenv(extension.PrivatePutRegistryURLEnv)
	os.Unsetenv(extensionproto.OfflineDependenciesEnv)
	os.Unsetenv(extensionproto.JobCredentialFDEnv)
	// The process runs in a Putnami home of its own, so no test reads the
	// host's home or leaves a file there.
	home, err := os.MkdirTemp("", "putnami-versioncmd-home-")
	if err != nil {
		_, _ = os.Stderr.WriteString("create the test Putnami home: " + err.Error() + "\n")
		os.Exit(1)
	}
	os.Setenv("PUTNAMI_HOME", home)
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// answerVersionAsFakeCLI prints reports the way a CLI run directly prints its
// version. A CLI that would relaunch through the workspace pin reports the
// pin instead, so a caller that forgets to disable the relaunch sees the
// difference.
func answerVersionAsFakeCLI(reports string) {
	if os.Getenv(launch.NoRelaunchEnv) != "1" || os.Getenv(launch.LaunchedEnv) != "" {
		reports += " (launched from workspace pin)"
	}
	_, _ = os.Stdout.WriteString(reports + "\n")
}
