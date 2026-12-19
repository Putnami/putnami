package extension

import (
	"bytes"
	"strings"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
)

func TestParseManifest_SettingsWitnessIsStrict(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-toolchain-settings-answer-may-name-its-witness", "settings-witness-is-validated")
	const manifest = `{"name": "sample/settings", "cliContract": 42,
 "commands": {"build": {"run": [{"id": "build", "task": "build"}]}},
 "runtime": {"executable": "compiled/example",
  "toolchains": {"compiler": {"lock": "compiler", "candidates": [{"from": "path", "path": "compiler"}],
   "probe": {"args": ["version"], "expect": "{version}"},
   "settings": {"args": ["env", "GOFLAGS"]%s}}},
  "runToolchains": ["compiler"]},
 "tasks": {"build": {"kind": "command", "command": "{extensionRuntime}"}}}`
	for witness, want := range map[string]bool{`, "witness": true`: true, `, "witness": false`: false, ``: false} {
		m, diags := ParseAndValidateManifest([]byte(strings.Replace(manifest, "%s", witness, 1)))
		if diag.HasErrors(diags) {
			t.Fatalf("settings%s: %v", witness, diags)
		}
		if got := m.Runtime.Toolchains["compiler"].Settings.Witness; got != want {
			t.Fatalf("settings%s parsed witness %v, want %v", witness, got, want)
		}
	}
	for _, witness := range []string{`, "witness": "yes"`, `, "witness": 1`, `, "witness": null, "files": []`} {
		if _, diags := ParseAndValidateManifest([]byte(strings.Replace(manifest, "%s", witness, 1))); !diag.HasErrors(diags) {
			t.Errorf("settings%s parsed without an error", witness)
		}
	}
	if diags := ValidateRuntime(settingsManifest(&RuntimeToolchainSettings{Args: []string{"env", "GOOS"}, Witness: true})); len(diags) != 0 {
		t.Fatalf("a witnessed settings command: diagnostics %v, want none", diags)
	}
	requireDiagnostic(t, ValidateRuntime(settingsManifest(&RuntimeToolchainSettings{Witness: true})),
		"required-field", "runtime.toolchains.compiler.settings.args")
}

func TestRequiredCLIContract_SettingsWitnessRaisesNoStamp(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-toolchain-settings-answer-may-name-its-witness", "settings-witness-raises-no-stamp")
	with := settingsManifest(&RuntimeToolchainSettings{Args: []string{"env", "GOOS"}, Witness: true})
	without := settingsManifest(&RuntimeToolchainSettings{Args: []string{"env", "GOOS"}})
	if got, want := RequiredCLIContract(with), RequiredCLIContract(without); got != want {
		t.Fatalf("RequiredCLIContract with a witness = %d, want %d, the stamp of the same settings without one", got, want)
	}
	if got, want := RequiredLoadContract(with), RequiredLoadContract(without); got != want {
		t.Fatalf("RequiredLoadContract with a witness = %d, want %d", got, want)
	}
	// A manifest stamped at its other vocabulary loads, and keeps the member
	// for a reader that knows it.
	with.CLIContract = RequiredCLIContract(without)
	m, err := NegotiateManifest("putnami.extension.json", marshalManifest(t, with))
	if err != nil {
		t.Fatalf("a witness stamped %d must load: %v", with.CLIContract, err)
	}
	if settings := m.Runtime.Toolchains["compiler"].Settings; settings == nil || !settings.Witness {
		t.Fatal("the loaded manifest dropped settings.witness")
	}
}

// TestToolchainSettingsWitnessExchange runs the exchange the CLI and the
// extension speak: the core's request reaches the answer function whole, and
// only an answer the core accepts reaches stdout.
func TestToolchainSettingsWitnessExchange(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-toolchain-settings-answer-may-name-its-witness", "the-settings-witness-exchange-is-validated")
	asked := wsproto.ToolchainSettingsWitnessRequest{Toolchain: "go", Executable: "/usr/local/go/bin/go", Args: []string{"env", "CGO_ENABLED"}}
	serve := func(t *testing.T, result wsproto.ToolchainSettingsWitnessResult) (wsproto.ToolchainSettingsWitnessRequest, *bytes.Buffer, error) {
		t.Helper()
		var request bytes.Buffer
		if err := wsproto.EncodeToolchainSettingsWitnessRequest(&request, asked); err != nil {
			t.Fatalf("EncodeToolchainSettingsWitnessRequest: %v", err)
		}
		var seen wsproto.ToolchainSettingsWitnessRequest
		var stdout bytes.Buffer
		handled, err := wsproto.ServeToolchainSettingsWitness(wsproto.ToolchainSettingsWitnessControlArgs(), &request, &stdout,
			func(r wsproto.ToolchainSettingsWitnessRequest) (wsproto.ToolchainSettingsWitnessResult, error) {
				seen = r
				return result, nil
			})
		if !handled {
			t.Fatal("the reserved call was not handled")
		}
		return seen, &stdout, err
	}

	seen, stdout, err := serve(t, wsproto.ToolchainSettingsWitnessResult{
		Answer: "1", Holdable: true,
		Files:   []string{"/home/u/.config/go/env", "/usr/local/go/go.env"},
		Lookups: []string{"clang", "/usr/bin/cc"},
	})
	if err != nil {
		t.Fatalf("a holdable answer was refused: %v", err)
	}
	if seen.Version != wsproto.ToolchainSettingsWitnessProtocolVersion || seen.Toolchain != "go" || seen.Executable != asked.Executable || strings.Join(seen.Args, " ") != "env CGO_ENABLED" {
		t.Fatalf("the extension read %+v, want the core's request", seen)
	}
	result, err := wsproto.DecodeToolchainSettingsWitnessResult(stdout)
	if err != nil {
		t.Fatalf("the core refused the served answer: %v", err)
	}
	if !result.Holdable || result.Answer != "1" || len(result.Files) != 2 || len(result.Lookups) != 2 {
		t.Fatalf("the answer did not survive the exchange: %+v", result)
	}

	for name, refused := range map[string]wsproto.ToolchainSettingsWitnessResult{
		"unholdable without a reason": {Answer: "1"},
		"relative file":               {Answer: "1", Holdable: true, Files: []string{"go.env"}},
		"relative lookup path":        {Answer: "1", Holdable: true, Lookups: []string{"bin/cc"}},
		"empty lookup":                {Answer: "1", Holdable: true, Lookups: []string{""}},
		"too many parts":              {Answer: "1", Holdable: true, Lookups: slicesOf("cc", 257)},
	} {
		t.Run(name, func(t *testing.T) {
			if _, stdout, err := serve(t, refused); err == nil || stdout.Len() != 0 {
				t.Fatalf("an answer the core refuses was served: err %v, stdout %q", err, stdout.String())
			}
		})
	}
	if _, stdout, err := serve(t, wsproto.ToolchainSettingsWitnessResult{Answer: "1", Reason: "GOENV is relative"}); err != nil || stdout.Len() == 0 {
		t.Fatalf("an unholdable answer that says why was refused: %v", err)
	}
	for name, request := range map[string]wsproto.ToolchainSettingsWitnessRequest{
		"relative executable": {Toolchain: "go", Executable: "go", Args: []string{"env"}},
		"no toolchain":        {Executable: "/usr/bin/go", Args: []string{"env"}},
		"no arguments":        {Toolchain: "go", Executable: "/usr/bin/go"},
	} {
		if err := wsproto.EncodeToolchainSettingsWitnessRequest(&bytes.Buffer{}, request); err == nil {
			t.Errorf("%s: the core encoded a request the contract refuses", name)
		}
	}
}

// slicesOf returns n copies of value.
func slicesOf(value string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = value
	}
	return out
}
