package jobs

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/python/extension/internal/toolchain"
)

// toolUVWorkspace writes a workspace whose root pyproject.toml holds two uv
// settings in [tool.uv], resolution and a [tool.uv.pip] table, beside the
// project definition: its sources, an index under wheels, managed and
// default-groups. It returns the wheels directory and the workspace root.
func toolUVWorkspace(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	wheels := filepath.Join(root, "wheels")
	ws := filepath.Join(root, "ws")
	for _, dir := range []string{wheels, ws} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	pyproject := fmt.Sprintf(`[project]
name = "root"
version = "0.1.0"
requires-python = ">=3.8"
dependencies = ["demo-dep"]

[tool.uv]
resolution = "lowest-direct"
managed = true
default-groups = []

[[tool.uv.index]]
name = "local"
url = %q
format = "flat"
explicit = true

[tool.uv.sources]
demo-dep = { index = "local" }

[tool.uv.pip]
compile-bytecode = true
`, filepath.ToSlash(wheels))
	if err := os.WriteFile(filepath.Join(ws, "pyproject.toml"), []byte(pyproject), 0o644); err != nil {
		t.Fatal(err)
	}
	return wheels, ws
}

// The refusal lists the uv settings of [tool.uv], leaves the project
// definition, and names each line and the uv.toml to write it in.
func TestAToolUVSettingNamesItsUVTomlLine(t *testing.T) {
	spectest.Proves(t, "python/experimental-workspace-integration", "tool-uv-settings-are-refused", "a-tool-uv-setting-names-its-uv-toml-line")
	_, ws := toolUVWorkspace(t)
	settings, err := toolchain.ToolUVSettings(filepath.Join(ws, "pyproject.toml"))
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, s := range settings {
		keys = append(keys, fmt.Sprintf("%d:%s", s.Line, s.Key))
	}
	if got := strings.Join(keys, " "); got != "8:resolution 21:pip" {
		t.Errorf("the uv settings of [tool.uv] = %s, want resolution and pip, without the project definition", got)
	}
	err = toolchain.CheckToolUVSettings(ws, ws)
	if err == nil || !strings.Contains(err.Error(), filepath.Join(ws, "uv.toml")) || !strings.Contains(err.Error(), `pyproject.toml:8: resolution = "lowest-direct"`) {
		t.Errorf("the refusal names the line to move and the uv.toml to write it in: %v", err)
	}
}

// Under the environment the jobs build, uv ignores the [tool.uv] resolution
// the refusal lists, and still reads the sources and the index it leaves.
func TestUVIgnoresAToolUVSettingUnderTheJobsEnvironment(t *testing.T) {
	wheels, ws := toolUVWorkspace(t)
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
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	writeWheel(t, wheels, "demo-dep", "1.0")
	writeWheel(t, wheels, "demo-dep", "2.0")
	lock := func(env []string) string {
		t.Helper()
		lockfile := filepath.Join(ws, "uv.lock")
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
	// Control: with uv's own discovery the [tool.uv] resolution applies.
	if control := lock(os.Environ()); !strings.Contains(control, `resolution-mode = "lowest-direct"`) {
		t.Fatalf("control: uv did not read [tool.uv] resolution; the test proves nothing:\n%s", control)
	}
	got := lock(MakeEnv(ws, ws, nil))
	if strings.Contains(got, `resolution-mode = "lowest-direct"`) {
		t.Errorf("under the jobs' environment uv still reads [tool.uv] resolution, which the refusal lists:\n%s", got)
	}
	source := fmt.Sprintf("name = \"demo-dep\"\nversion = \"2.0\"\nsource = { registry = %q }", filepath.ToSlash(wheels))
	if !strings.Contains(got, source) {
		t.Errorf("the sources and the index of [tool.uv], which the refusal leaves, no longer apply; want %q:\n%s", source, got)
	}
}
