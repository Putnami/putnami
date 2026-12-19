package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/go/extension/internal/toolchain"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/cli"
)

// askSettingsWitness runs the entrypoint on the toolchain-settings-witness
// call for request and returns the result it wrote on stdout.
func askSettingsWitness(t *testing.T, request wsproto.ToolchainSettingsWitnessRequest) wsproto.ToolchainSettingsWitnessResult {
	t.Helper()
	var encoded bytes.Buffer
	if err := wsproto.EncodeToolchainSettingsWitnessRequest(&encoded, request); err != nil {
		t.Fatal(err)
	}
	stdin := filepath.Join(t.TempDir(), "request.json")
	if err := os.WriteFile(stdin, encoded.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(stdin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	previous := os.Stdin
	os.Stdin = file
	t.Cleanup(func() { os.Stdin = previous })

	var stdout bytes.Buffer
	err = runEntrypoint(wsproto.ToolchainSettingsWitnessControlArgs(), &stdout, os.Getenv,
		func(map[string]cli.JobFunc) {
			t.Fatal("toolchain-settings-witness must not enter normal command dispatch")
		})
	if err != nil {
		t.Fatalf("runEntrypoint(toolchain-settings-witness): %v", err)
	}
	result, err := wsproto.DecodeToolchainSettingsWitnessResult(&stdout)
	if err != nil {
		t.Fatalf("stdout does not carry a conformant result: %v", err)
	}
	return result
}

// The reserved call is answered through the entrypoint before ordinary
// dispatch: an answer it cannot witness says why, and the shipped settings
// command of the real go is held under the files it read.
func TestRunEntrypointAnswersToolchainSettingsWitness(t *testing.T) {
	executable := filepath.Join(t.TempDir(), "go")
	if result := askSettingsWitness(t, wsproto.ToolchainSettingsWitnessRequest{
		Toolchain: toolchain.SettingsWitnessToolchain, Executable: executable, Args: []string{"env", "GOMOD"},
	}); result.Holdable || !strings.Contains(result.Reason, "GOMOD") {
		t.Fatalf("result = %+v, want not holdable for GOMOD", result)
	}

	goBinary, err := exec.LookPath("go")
	if err != nil {
		t.Skipf("go binary unavailable: %v", err)
	}
	if goBinary, err = filepath.Abs(goBinary); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOENV", "off")
	t.Setenv("GOFIPS140", "")
	out, err := exec.Command(goBinary, "env", "GOROOT").Output()
	if err != nil {
		t.Fatalf("go env GOROOT: %v", err)
	}
	goroot := strings.TrimSpace(string(out))
	t.Setenv("GOROOT", goroot)
	args := loadExtensionManifest(t).Runtime.Toolchains[toolchain.SettingsWitnessToolchain].Settings.Args
	result := askSettingsWitness(t, wsproto.ToolchainSettingsWitnessRequest{
		Toolchain: toolchain.SettingsWitnessToolchain, Executable: goBinary, Args: args,
	})
	if !result.Holdable {
		t.Fatalf("the shipped settings are not holdable: %s", result.Reason)
	}
	if want := filepath.Join(goroot, "go.env"); len(result.Files) != 1 || result.Files[0] != want {
		t.Fatalf("files = %q, want [%s]", result.Files, want)
	}
	if len(result.Lookups) == 0 || result.Answer == "" {
		t.Fatalf("result = %+v, want the answer and the default C compiler", result)
	}
}

func TestHandleToolchainSettingsWitness_DeclinesOrdinarySubcommands(t *testing.T) {
	handled, err := handleToolchainSettingsWitness([]string{"build"}, &bytes.Buffer{}, &bytes.Buffer{})
	if handled || err != nil {
		t.Fatalf("handleToolchainSettingsWitness(build) = (%v, %v), want (false, nil)", handled, err)
	}
}
