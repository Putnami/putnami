package extension

import (
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
)

// settingsManifest returns a manifest whose one toolchain declares settings.
func settingsManifest(settings *RuntimeToolchainSettings) *Manifest {
	m := selfManifest(nil)
	compiler := m.Runtime.Toolchains["compiler"]
	compiler.Settings = settings
	m.Runtime.Toolchains["compiler"] = compiler
	return m
}

func TestValidateRuntimeToolchains_Settings(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-toolchain-declares-its-settings", "toolchain-settings-are-validated")
	for _, settings := range []*RuntimeToolchainSettings{
		{Args: []string{"env", "GOFLAGS", "GOOS", "GOARCH"}},
		{Args: []string{"--print-config"}},
	} {
		if diags := ValidateRuntime(settingsManifest(settings)); len(diags) != 0 {
			t.Errorf("settings %+v: diagnostics %v, want none", *settings, diags)
		}
	}
	tooMany := make([]string, 65)
	for i := range tooMany {
		tooMany[i] = "arg"
	}
	for _, tc := range []struct {
		name     string
		settings RuntimeToolchainSettings
		code     string
		field    string
	}{
		{"no argument", RuntimeToolchainSettings{}, "required-field", "args"},
		{"too many arguments", RuntimeToolchainSettings{Args: tooMany}, "limit-exceeded", "args"},
		{"empty argument", RuntimeToolchainSettings{Args: []string{"env", ""}}, "invalid-value", "args[1]"},
		{"token", RuntimeToolchainSettings{Args: []string{"env", "{version}"}}, "invalid-value", "args[1]"},
		{"too long", RuntimeToolchainSettings{Args: []string{strings.Repeat("a", 257)}}, "invalid-value", "args[0]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := tc.settings
			requireDiagnostic(t, ValidateRuntime(settingsManifest(&settings)), tc.code, "runtime.toolchains.compiler.settings."+tc.field)
		})
	}
}

func TestParseManifest_SettingsAreStrict(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-toolchain-declares-its-settings", "toolchain-settings-are-validated")
	const manifest = `{"name": "sample/settings", "cliContract": 34,
 "commands": {"build": {"run": [{"id": "build", "task": "build"}]}},
 "runtime": {"executable": "compiled/example",
  "toolchains": {"compiler": {"lock": "compiler", "candidates": [{"from": "path", "path": "compiler"}],
   "probe": {"args": ["version"], "expect": "{version}"},
   "settings": {"args": ["env", "GOFLAGS"]%s}}},
  "runToolchains": ["compiler"]},
 "tasks": {"build": {"kind": "command", "command": "{extensionRuntime}"}}}`
	m, diags := ParseAndValidateManifest([]byte(strings.Replace(manifest, "%s", "", 1)))
	if diag.HasErrors(diags) {
		t.Fatalf("a toolchain with settings: %v", diags)
	}
	settings := m.Runtime.Toolchains["compiler"].Settings
	if settings == nil || strings.Join(settings.Args, " ") != "env GOFLAGS" {
		t.Fatalf("parsed settings = %+v, want args [env GOFLAGS]", settings)
	}
	if _, diags := ParseAndValidateManifest([]byte(strings.Replace(manifest, "%s", `, "env": {}`, 1))); !diag.HasErrors(diags) {
		t.Fatal("settings with an unknown member parsed without an error")
	}
}

func TestRequiredCLIContract_SettingsRequireContract34(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-toolchain-declares-its-settings", "toolchain-settings-below-contract-34-do-not-load")
	with := settingsManifest(&RuntimeToolchainSettings{Args: []string{"env", "GOFLAGS"}})
	if !DeclaresRuntimeToolchainSettings(with) {
		t.Fatal("DeclaresRuntimeToolchainSettings = false for a toolchain that declares settings")
	}
	if got := RequiredLoadContract(with); got != protocolcli.RuntimeToolchainSettingsContract {
		t.Fatalf("RequiredLoadContract = %d, want %d", got, protocolcli.RuntimeToolchainSettingsContract)
	}
	if got := RequiredCLIContract(with); got != protocolcli.RuntimeToolchainSettingsContract {
		t.Fatalf("RequiredCLIContract = %d, want %d", got, protocolcli.RuntimeToolchainSettingsContract)
	}
	with.CLIContract = protocolcli.RuntimeToolchainSettingsContract
	if _, err := NegotiateManifest("putnami.extension.json", marshalManifest(t, with)); err != nil {
		t.Fatalf("settings stamped 34 must load: %v", err)
	}
	with.CLIContract = protocolcli.VerbSupervisorContract
	m, err := NegotiateManifest("putnami.extension.json", marshalManifest(t, with))
	if err == nil || m != nil {
		t.Fatalf("settings stamped %d loaded", protocolcli.VerbSupervisorContract)
	}
	for _, fragment := range []string{"requires 34 for a runtime toolchain that declares its settings", "re-package the extension"} {
		if !strings.Contains(err.Error(), fragment) {
			t.Errorf("error %q misses %q", err, fragment)
		}
	}
}

// A manifest whose toolchains declare no settings keeps the stamp it had: the
// rung is additive.
func TestRequiredCLIContract_NoSettingsKeepTheStamp(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-toolchain-declares-its-settings", "no-toolchain-settings-keep-the-stamp")
	without := settingsManifest(nil)
	if DeclaresRuntimeToolchainSettings(without) {
		t.Fatal("DeclaresRuntimeToolchainSettings = true for toolchains that declare none")
	}
	if got := RequiredCLIContract(without); got >= protocolcli.RuntimeToolchainSettingsContract {
		t.Fatalf("RequiredCLIContract without settings = %d, want below %d", got, protocolcli.RuntimeToolchainSettingsContract)
	}
}
