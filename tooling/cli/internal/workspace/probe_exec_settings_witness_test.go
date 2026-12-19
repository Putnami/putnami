package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/runcredential"
)

// settingsWitnessHelperEnv makes this test binary answer one
// toolchain-settings-witness request in the mode it names
// (TestSettingsWitnessHelperProcess).
const settingsWitnessHelperEnv = "PUTNAMI_SETTINGS_WITNESS_HELPER_MODE"

// TestSettingsWitnessHelperProcess is the child. It is a real test so
// `go test` builds it, and it exits before doing anything when the mode
// variable is unset.
func TestSettingsWitnessHelperProcess(t *testing.T) {
	mode := os.Getenv(settingsWitnessHelperEnv)
	if mode == "" {
		t.Skip("helper process: not invoked as a child")
	}
	switch mode {
	case "answer":
		_, err := wsproto.ServeToolchainSettingsWitness(wsproto.ToolchainSettingsWitnessControlArgs(), os.Stdin, os.Stdout,
			func(request wsproto.ToolchainSettingsWitnessRequest) (wsproto.ToolchainSettingsWitnessResult, error) {
				dir, _ := os.Getwd()
				return wsproto.ToolchainSettingsWitnessResult{
					Answer:   strings.Join(request.Args, " "),
					Holdable: true,
					Files:    []string{filepath.Join(dir, "env"), request.Executable},
					Lookups:  []string{"cc"},
				}, nil
			})
		if err != nil {
			os.Stderr.WriteString(err.Error()) //nolint:errcheck // child process diagnostics
			os.Exit(2)
		}
	case "invalid":
		// A holdable answer that names a relative file, written without the
		// serving side's own check.
		os.Stdout.WriteString(`{"version":1,"answer":"x","holdable":true,"files":["env"]}` + "\n") //nolint:errcheck // child process output
	case "fail":
		os.Stderr.WriteString("go: cannot find GOROOT") //nolint:errcheck // child process diagnostics
		os.Exit(3)
	}
	os.Exit(0)
}

func settingsWitnessHelper(t *testing.T, mode string) *ExecProbeProvider {
	t.Helper()
	return &ExecProbeProvider{
		Extension:  "@putnami/go",
		Executable: os.Args[0],
		Args:       []string{"-test.run=^TestSettingsWitnessHelperProcess$"},
		Env:        append(os.Environ(), settingsWitnessHelperEnv+"="+mode),
		Dir:        t.TempDir(),
		Timeout:    30 * time.Second,
	}
}

func settingsWitnessRequest() wsproto.ToolchainSettingsWitnessRequest {
	return wsproto.ToolchainSettingsWitnessRequest{Toolchain: "go", Executable: "/usr/local/go/bin/go", Args: []string{"env", "GOOS"}}
}

// The call runs in the directory the provider names, the settings command's
// own, and returns the answer the contract accepts.
func TestExecProbeProvider_WitnessToolchainSettingsRoundTrip(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "the-cli-reads-answers-through-the-contract", "the-cli-reads-each-answer")
	provider := settingsWitnessHelper(t, "answer")
	result, err := provider.WitnessToolchainSettings(settingsWitnessRequest())
	if err != nil {
		t.Fatalf("WitnessToolchainSettings: %v", err)
	}
	dir, err := filepath.EvalSymlinks(provider.Dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(dir, "env"), "/usr/local/go/bin/go"}
	if result.Answer != "env GOOS" || !result.Holdable || !slices.Equal(result.Files, want) || !slices.Equal(result.Lookups, []string{"cc"}) {
		t.Fatalf("result = %+v, want the helper's answer with files %q", result, want)
	}
}

func TestExecProbeProvider_WitnessToolchainSettingsRefusesAnInvalidAnswer(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "the-cli-reads-answers-through-the-contract", "the-cli-refuses-an-answer-the-contract-refuses")
	_, err := settingsWitnessHelper(t, "invalid").WitnessToolchainSettings(settingsWitnessRequest())
	var failure *wsproto.ProbeFailure
	if !errors.As(err, &failure) || failure.Kind != wsproto.ProbeFailureTransport || !strings.Contains(failure.Message, `"env"`) {
		t.Fatalf("error = %v, want the relative file refused", err)
	}
}

func TestExecProbeProvider_WitnessToolchainSettingsFailureCarriesProviderStderr(t *testing.T) {
	_, err := settingsWitnessHelper(t, "fail").WitnessToolchainSettings(settingsWitnessRequest())
	var failure *wsproto.ProbeFailure
	if !errors.As(err, &failure) || failure.Kind != wsproto.ProbeFailureTransport ||
		!strings.Contains(failure.Message, "toolchain-settings-witness exited with an error") ||
		!strings.Contains(failure.Message, "go: cannot find GOROOT") {
		t.Fatalf("error = %v, want the exchange and the provider's stderr", err)
	}
}

// A request the contract rejects is reported before anything is spawned.
func TestExecProbeProvider_WitnessToolchainSettingsRefusesAnInvalidRequest(t *testing.T) {
	request := settingsWitnessRequest()
	request.Executable = "go"
	_, err := settingsWitnessHelper(t, "answer").WitnessToolchainSettings(request)
	var failure *wsproto.ProbeFailure
	if !errors.As(err, &failure) || failure.Kind != wsproto.ProbeFailureTransport || !strings.Contains(failure.Message, "not an absolute path") {
		t.Fatalf("error = %v, want the request refused for a relative executable", err)
	}
}

// The call starts the extension's executable under the probe's custody rule.
func TestExecProbeProvider_WitnessToolchainSettingsRecordsRepositoryCodeOutsideTheStore(t *testing.T) {
	for name, c := range map[string]struct {
		preparedBeforeRun bool
		records           bool
	}{
		"repository code":         {records: true},
		"prepared before the run": {preparedBeforeRun: true},
	} {
		restore := runcredential.SetForTest("run-bearer")
		provider := &ExecProbeProvider{
			Extension:         "@acme/settings",
			Executable:        filepath.Join(t.TempDir(), "does-not-exist"),
			PreparedBeforeRun: c.preparedBeforeRun,
		}
		_, err := provider.WitnessToolchainSettings(settingsWitnessRequest())
		var failure *wsproto.ProbeFailure
		if !errors.As(err, &failure) || failure.Kind != wsproto.ProbeFailureUnavailable {
			t.Errorf("%s: error = %v, want the missing executable unavailable", name, err)
		}
		err = runcredential.RequireCustody("the cache provider of @acme/cache")
		restore()
		if recorded := err != nil; recorded != c.records {
			t.Errorf("%s: repository code recorded = %v (%v), want %v", name, recorded, err, c.records)
		}
	}
}
