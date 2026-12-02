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

const goEnvironmentRequirement = "the-go-environment-keys-every-task"

// goEnvironmentSettings are the variables the go command reads that change
// what it produces (go help environment): the build flags and target, the
// architecture levels, and the cgo tools and flags. GOPROXY and its kin only
// resolve modules go.sum pins, GOCACHE, GOPATH and GOMODCACHE only place files,
// the toolchain pins GOROOT and GOTOOLCHAIN, and GODEBUG cannot be set with
// go env -w and changes no compiled output.
var goEnvironmentSettings = []string{
	"GOFLAGS", "GOOS", "GOARCH", "CGO_ENABLED", "GOEXPERIMENT", "GOFIPS140", "GO111MODULE",
	"GO_EXTLINK_ENABLED", "GO386", "GOAMD64", "GOARM", "GOARM64", "GOMIPS", "GOMIPS64",
	"GOPPC64", "GORISCV64", "GOWASM", "CC", "CXX", "FC", "AR", "PKG_CONFIG", "CGO_CFLAGS",
	"CGO_CPPFLAGS", "CGO_CXXFLAGS", "CGO_FFLAGS", "CGO_LDFLAGS",
}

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

// TestGoSettingsFollowTheGOFLAGSGoUses reproduces the steps of the cache bug: a
// run under GOFLAGS=-tags=sometag must not share the settings answer, which
// keys every Go task, of a run without it, and a run under the same GOFLAGS
// must share it. The answer is the value go uses: Go's environment file counts
// when the variable is unset or empty.
func TestGoSettingsFollowTheGOFLAGSGoUses(t *testing.T) {
	goBinary, err := exec.LookPath("go")
	if err != nil {
		t.Skipf("go binary unavailable: %v", err)
	}
	args := shippedGoSettings(t)
	dir := t.TempDir()
	emptyFile := filepath.Join(dir, "empty")
	tagFile := filepath.Join(dir, "tags")
	if err := os.WriteFile(emptyFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tagFile, []byte("GOFLAGS=-tags=sometag\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	base := removeEnv(removeEnv(os.Environ(), "GOFLAGS"), "GOENV")
	with := func(entries ...string) []string { return append(slices.Clone(base), entries...) }

	plain := goSettingsAnswer(t, goBinary, args, with("GOENV="+emptyFile))
	tagged := goSettingsAnswer(t, goBinary, args, with("GOENV="+emptyFile, "GOFLAGS=-tags=sometag"))
	again := goSettingsAnswer(t, goBinary, args, with("GOENV="+emptyFile, "GOFLAGS=-tags=sometag"))
	if plain == tagged {
		t.Fatalf("GOFLAGS=-tags=sometag left the settings answer %q unchanged", plain)
	}
	if tagged != again {
		t.Fatalf("an unchanged GOFLAGS moved the settings answer: %q, then %q", tagged, again)
	}
	spectest.Proves(t, "go/go-project-toolchain", goEnvironmentRequirement, "a-changed-goflags-rebuilds-and-an-unchanged-one-restores")

	for _, env := range [][]string{with("GOENV=" + tagFile), with("GOENV="+tagFile, "GOFLAGS=")} {
		if fromFile := goSettingsAnswer(t, goBinary, args, env); fromFile != tagged {
			t.Fatalf("GOFLAGS from Go's environment file answered %q, want the answer of the same GOFLAGS variable %q", fromFile, tagged)
		}
	}
	spectest.Proves(t, "go/go-project-toolchain", goEnvironmentRequirement, "a-go-env-file-goflags-keys-the-task")
}
