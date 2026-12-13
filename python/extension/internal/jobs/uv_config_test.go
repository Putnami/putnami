package jobs

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/python/extension/internal/toolchain"
)

// writeWheel writes a minimal pure-Python wheel of distribution name at
// version into dir and returns its path and sha256.
func writeWheel(t *testing.T, dir, name, version string) (string, string) {
	t.Helper()
	module := strings.ReplaceAll(name, "-", "_")
	path := filepath.Join(dir, fmt.Sprintf("%s-%s-py3-none-any.whl", module, version))
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	archive := zip.NewWriter(file)
	distInfo := fmt.Sprintf("%s-%s.dist-info", module, version)
	for entry, content := range map[string]string{
		module + "/__init__.py": "",
		distInfo + "/METADATA":  fmt.Sprintf("Metadata-Version: 2.1\nName: %s\nVersion: %s\n", name, version),
		distInfo + "/WHEEL":     "Wheel-Version: 1.0\nGenerator: putnami-test\nRoot-Is-Purelib: true\nTag: py3-none-any\n",
		distInfo + "/RECORD":    "",
	} {
		w, err := archive.Create(entry)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return path, hex.EncodeToString(sum[:])
}

// runUVIn runs the uv program at uv in dir with env and returns its combined
// output.
func runUVIn(uv, dir string, env []string, args ...string) (string, error) {
	cmd := osexec.Command(uv, args...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// Under the environment the jobs build, uv reads the workspace uv.toml, no
// user uv.toml (neither the one under XDG_CONFIG_HOME nor one an inherited
// UV_CONFIG_FILE names), and still resolves from the index the root
// pyproject.toml declares in [[tool.uv.index]]. `uv lock --offline` against a
// local flat index shows all three in the lockfile it writes: the workspace's
// resolution mode, no user option, and the declared index as the source.
func TestUVReadsOnlyTheWorkspaceConfiguration(t *testing.T) {
	uv, err := toolchain.ResolveUV(t.TempDir())
	if err != nil {
		t.Skipf("uv unavailable: %v", err)
	}
	clearUVEnv(t)
	for _, name := range []string{toolchain.UVNoConfigEnv, toolchain.UVConfigFileEnv, "VIRTUAL_ENV", "UV_PYTHON"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	t.Setenv("UV_CACHE_DIR", t.TempDir())

	root := t.TempDir()
	wheels := filepath.Join(root, "wheels")
	ws := filepath.Join(root, "ws")
	userConfig := filepath.Join(root, "config")
	for _, dir := range []string{wheels, filepath.Join(ws, "app"), filepath.Join(userConfig, "uv")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeWheel(t, wheels, "demo-dep", "1.0")
	writeWheel(t, wheels, "demo-dep", "2.0")
	files := map[string]string{
		filepath.Join(ws, "pyproject.toml"): fmt.Sprintf(`[project]
name = "root"
version = "0.1.0"
requires-python = ">=3.8"
dependencies = ["demo-dep"]

[tool.uv.workspace]
members = ["app"]

[[tool.uv.index]]
name = "local"
url = %q
format = "flat"
explicit = true

[tool.uv.sources]
demo-dep = { index = "local" }
`, filepath.ToSlash(wheels)),
		filepath.Join(ws, "app", "pyproject.toml"): "[project]\nname = \"app\"\nversion = \"0.1.0\"\nrequires-python = \">=3.8\"\n",
		filepath.Join(ws, "uv.toml"):               "resolution = \"lowest-direct\"\n",
		filepath.Join(userConfig, "uv", "uv.toml"): "prerelease = \"allow\"\nfork-strategy = \"fewest\"\n",
		filepath.Join(root, "user-uv.toml"):        "prerelease = \"allow\"\n",
	}
	for path, content := range files {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", userConfig)
	lockfile := filepath.Join(ws, "uv.lock")
	lock := func(env []string) string {
		t.Helper()
		_ = os.Remove(lockfile)
		env = append(env, "UV_PYTHON_DOWNLOADS=never", "NO_COLOR=1")
		if out, err := runUVIn(uv, ws, env, "lock", "--offline"); err != nil {
			if strings.Contains(out, "No interpreter found") || strings.Contains(out, "no Python") {
				t.Skipf("uv finds no Python interpreter here:\n%s", out)
			}
			t.Fatalf("uv lock --offline: %v\n%s", err, out)
		}
		data, err := os.ReadFile(lockfile)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	userOptions := []string{`prerelease-mode = "allow"`, `fork-strategy = "fewest"`}

	// Control: with uv's own discovery, the user uv.toml applies, so its
	// absence below is the job environment's doing.
	control := lock(os.Environ())
	for _, option := range userOptions {
		if !strings.Contains(control, option) {
			t.Fatalf("control: uv did not read the user uv.toml (%s missing); the test proves nothing:\n%s", option, control)
		}
	}

	t.Setenv(toolchain.UVConfigFileEnv, filepath.Join(root, "user-uv.toml"))
	env := MakeEnv(ws, ws, nil)
	if got, _ := envValue(env, toolchain.UVConfigFileEnv); got != filepath.Join(ws, "uv.toml") {
		t.Fatalf("%s = %q, want the workspace uv.toml", toolchain.UVConfigFileEnv, got)
	}
	got := lock(env)
	if !strings.Contains(got, `resolution-mode = "lowest-direct"`) {
		t.Errorf("the workspace uv.toml does not apply:\n%s", got)
	}
	for _, option := range userOptions {
		if strings.Contains(got, option) {
			t.Errorf("a user uv.toml applies (%s):\n%s", option, got)
		}
	}
	source := fmt.Sprintf("name = \"demo-dep\"\nversion = \"1.0\"\nsource = { registry = %q }", filepath.ToSlash(wheels))
	if !strings.Contains(got, source) {
		t.Errorf("demo-dep does not resolve from the [[tool.uv.index]] of the root pyproject.toml at its lowest version, want %q:\n%s", source, got)
	}
}

// Every uv command of a job runs with UV_NO_CONFIG=1, so uv reads no user or
// system uv.toml, and with UV_CONFIG_FILE naming the workspace uv.toml when it
// exists, never one an inherited UV_CONFIG_FILE names.
func TestTheJobsPointUVAtTheWorkspaceConfigurationAlone(t *testing.T) {
	spectest.Proves(t, "python/experimental-workspace-integration", "uv-reads-only-the-workspace-configuration", "a-user-uv-toml-does-not-apply")
	ws := t.TempDir()
	t.Setenv(toolchain.UVConfigFileEnv, filepath.Join(t.TempDir(), "user-uv.toml"))
	t.Setenv(toolchain.UVNoConfigEnv, "")

	env := MakeEnv(ws, ws, nil)
	if got, _ := envValue(env, toolchain.UVNoConfigEnv); got != "1" {
		t.Errorf("%s = %q, want 1", toolchain.UVNoConfigEnv, got)
	}
	if got, ok := envValue(env, toolchain.UVConfigFileEnv); ok {
		t.Errorf("without a workspace uv.toml, %s = %q reaches uv, want none", toolchain.UVConfigFileEnv, got)
	}

	if err := os.WriteFile(filepath.Join(ws, "uv.toml"), []byte("resolution = \"lowest-direct\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env = MakeEnv(ws, ws, nil)
	if got, _ := envValue(env, toolchain.UVConfigFileEnv); got != filepath.Join(ws, "uv.toml") {
		t.Errorf("%s = %q, want the workspace uv.toml", toolchain.UVConfigFileEnv, got)
	}
	if got, _ := envValue(env, toolchain.UVNoConfigEnv); got != "1" {
		t.Errorf("%s = %q, want 1 beside the workspace uv.toml", toolchain.UVNoConfigEnv, got)
	}
}
