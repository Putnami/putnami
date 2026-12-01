package credentialcustody

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/machineproc"
)

// TestTheEngineEnvironmentHoldsNothingOfTheMachine keeps every scenario
// hermetic: the machine that runs the test, a signed-in session, an outer
// Putnami job or a CI runner, sets PUTNAMI_* variables, credentials, git
// configuration and CI markers that would change what the engine does or hand it a secret, and none
// of them reaches it. Only the values the harness sets do, and a scenario's
// own extra variables come after them, so they win.
func TestTheEngineEnvironmentHoldsNothingOfTheMachine(t *testing.T) {
	machine := map[string]string{
		"PUTNAMI_SESSION_REPORTER":     "@putnami/cloud",
		"PUTNAMI_HOME":                 filepath.Join(t.TempDir(), "machine"),
		"PUTNAMI_OFFLINE_DEPENDENCIES": "1",
		"PUTNAMI_PROPOSAL_MESSAGE":     "test: outer run",
		machineproc.Env:                "on",
		clitest.TelemetryEndpointEnv:   "https://machine.invalid",
		"PUTNAMI_FIXTURE_UNKNOWN":      "machine",
		"GH_TOKEN":                     "machine-gh-token",
		"GITHUB_TOKEN":                 "machine-github-token",
		"GITHUB_ACTIONS":               "true",
		"NPM_CONFIG_USERCONFIG":        "/machine/.npmrc",
		"npm_config_registry":          "https://machine.invalid",
		"NODE_AUTH_TOKEN":              "machine-node-token",
		"CI":                           "true",
		"SESSION_MESSAGING_TOKEN":      "machine-session-token",
		"GIT_CONFIG_COUNT":             "1",
		"GIT_CONFIG_KEY_0":             "url.https://user:secret@machine.invalid/.insteadOf",
		"HOME":                         filepath.Join(t.TempDir(), "machine-home"),
		"TMPDIR":                       filepath.Join(t.TempDir(), "machine-tmp"),
	}
	for name, value := range machine {
		t.Setenv(name, value)
	}
	home, tmp := t.TempDir(), t.TempDir()
	env := append(engineEnv(t.TempDir(), home, tmp, false), "CI=extra", custodyArgsEnv+"=publish")

	values := map[string][]string{}
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		values[name] = append(values[name], value)
	}
	for name, value := range machine {
		if slices.Contains(values[name], value) {
			t.Errorf("%s=%s of the machine reached the engine", name, value)
		}
	}
	for name, want := range map[string]string{
		"HOME":                       home,
		"TMPDIR":                     tmp,
		"PUTNAMI_HOME":               filepath.Join(home, ".putnami"),
		machineproc.Env:              "off",
		clitest.TelemetryEndpointEnv: clitest.RefusingEndpoint,
		"CI":                         "extra",
		custodyArgsEnv:               "publish",
	} {
		if got := values[name]; len(got) == 0 || got[len(got)-1] != want {
			t.Errorf("%s = %q; want %q last", name, got, want)
		}
	}
}
