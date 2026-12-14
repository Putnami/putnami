package toolchain

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
)

const goEnvironmentRequirement = "task-inputs"

// goEnvironmentSettings are the settings whose default the host decides: GOOS
// and GOARCH from the host, CGO_ENABLED from a C compiler on PATH. Every other
// setting the go command reads is a setting input of the tasks that run it.
var goEnvironmentSettings = []string{"GOOS", "GOARCH", "CGO_ENABLED"}

// shippedGoSettings returns the settings the shipped manifest's Go toolchain
// declares.
func shippedGoSettings(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "putnami.extension.json"))
	if err != nil {
		t.Fatalf("read extension manifest: %v", err)
	}
	m, diags := proto.ParseManifest(data)
	if m == nil || diag.HasErrors(diags) {
		t.Fatalf("parse extension manifest: %v", diags)
	}
	compiler, declared := m.Runtime.Toolchains["runtimeCompiler"]
	if !declared || compiler.Settings == nil {
		t.Fatal("the Go toolchain declares no settings: a changed Go environment would restore a stale result")
	}
	return compiler.Settings.Args
}

// goSettingsAnswer runs the shipped settings command, as the CLI runs it, under
// env and returns its answer.
func goSettingsAnswer(t *testing.T, goBinary string, args, env []string) string {
	t.Helper()
	cmd := exec.Command(goBinary, args...)
	cmd.Env = env
	cmd.Dir = t.TempDir()
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %s: %v", goBinary, strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

func TestGoToolchainDeclaresTheGoEnvironment(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", goEnvironmentRequirement, "the-toolchain-declares-the-go-environment")
	args := shippedGoSettings(t)
	if len(args) == 0 || args[0] != "env" {
		t.Fatalf("settings args = %v, want go env of the Go environment", args)
	}
	if !slices.Equal(args[1:], goEnvironmentSettings) {
		t.Fatalf("settings name %v, want %v", args[1:], goEnvironmentSettings)
	}
	goBinary, err := exec.LookPath("go")
	if err != nil {
		t.Skipf("go binary unavailable: %v", err)
	}
	answer := goSettingsAnswer(t, goBinary, args, os.Environ())
	if lines := strings.Count(answer, "\n") + 1; lines > len(goEnvironmentSettings) {
		t.Fatalf("go env answered %d lines for %d variables", lines, len(goEnvironmentSettings))
	}
}

// TestGoSettingsIgnoreTheGoEnvironmentFile pins the settings answer to the
// host: under the extension's fixed GOENV=off, a GOOS or a GOFLAGS that `go
// env -w` wrote leaves the answer unchanged, and so does an inherited GOFLAGS,
// which is a setting input of the tasks instead.
func TestGoSettingsIgnoreTheGoEnvironmentFile(t *testing.T) {
	goBinary, err := exec.LookPath("go")
	if err != nil {
		t.Skipf("go binary unavailable: %v", err)
	}
	args := shippedGoSettings(t)
	envFile := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(envFile, []byte("GOOS=plan9\nGOFLAGS=-tags=sometag\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	base := removeEnv(removeEnv(removeEnv(os.Environ(), "GOFLAGS"), "GOENV"), "GOOS")
	with := func(entries ...string) []string { return append(slices.Clone(base), entries...) }

	plain := goSettingsAnswer(t, goBinary, args, with("GOENV=off"))
	for _, env := range [][]string{with("GOENV=off", "GOFLAGS=-tags=sometag")} {
		if got := goSettingsAnswer(t, goBinary, args, env); got != plain {
			t.Fatalf("settings answer %q under %v, want the host's %q", got, env, plain)
		}
	}
	if fromFile := goSettingsAnswer(t, goBinary, args, with("GOENV="+envFile)); fromFile == plain {
		t.Fatalf("the environment file left the answer %q unchanged; the probe does not read it", fromFile)
	}
	spectest.Proves(t, "go/go-project-toolchain", goEnvironmentRequirement, "the-go-env-file-is-neutralized")
}
