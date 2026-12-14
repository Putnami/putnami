package doctor

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

const environmentSpec = "cli/diagnostics-results"

// environmentWorkspace writes a workspace whose project app is built by an
// extension that declares a catalog: a setting the workspace configures, a
// machine variable, a source, a credential, a location, a machine file under
// the home, and three ecosystems: one whose lockfile verifies no bytes, one
// whose lockfile app holds, one whose lockfile app lacks.
func environmentWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range map[string]string{
		"putnami.workspace.json": `{"name": "env", "extensions": ["/.ext/tool", "/.ext/plain"], "includes": ["app"],` +
			` "options": {"sample/tool": {"environment": {"TOOLFLAGS": "-x"}}}}`,
		".ext/tool/putnami.extension.json": `{
  "cliContract": 40,
  "name": "sample/tool",
  "environment": {
    "variables": {
      "TOOLFLAGS": {"class": "setting"},
      "TOOL_LIBS": {"class": "machine"},
      "TOOL_MIRROR": {"class": "source", "evidence": "the lockfile pins every byte"},
      "TOOL_TOKEN": {"class": "credential"},
      "TOOL_CACHE": {"class": "location", "evidence": "content-addressed"}
    },
    "machineFiles": [{"path": "{home}/.tool/config"}],
    "sources": {
      "gems": {"lockfiles": ["Gemfile.lock"], "verifies": "none"},
      "cargo": {"lockfiles": ["Cargo.lock"], "verifies": "bytes"},
      "npm": {"lockfiles": ["package-lock.json"], "verifies": "bytes"}
    }
  },
  "commands": {"build": {"run": [{"id": "build", "task": "build-exec"}]}},
  "tasks": {
    "build-exec": {"kind": "command", "command": "sh", "args": ["-c", "true"], "cwd": "{projectRoot}", "cache": {"enabled": true}, "declares": {}}
  }
}`,
		".ext/plain/putnami.extension.json": `{
  "cliContract": 40,
  "name": "sample/plain",
  "commands": {"build": {"run": [{"id": "build", "task": "build-exec"}]}},
  "tasks": {
    "build-exec": {"kind": "command", "command": "sh", "args": ["-c", "true"], "cwd": "{projectRoot}", "cache": {"enabled": true}, "declares": {}}
  }
}`,
		"app/putnami.json": `{"name": "app", "extensions": ["sample/tool", "sample/plain"]}`,
		"app/Cargo.lock":   "# locked\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// runEnvironment sets env on this process, then reports root's projects.
func runEnvironment(t *testing.T, root string, env map[string]string) (EnvironmentReport, string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	for name, value := range env {
		t.Setenv(name, value)
	}
	if err := os.MkdirAll(filepath.Join(home, ".tool"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".tool", "config"), []byte("mirror=a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	extensions, err := extension.DiscoverExtensions(ws.Root, ws.Config, ws.ProjectPaths())
	if err != nil {
		t.Fatal(err)
	}
	report := EnvironmentRun(ws, ws.Projects, extensions, os.Environ())
	var text bytes.Buffer
	WriteEnvironment(&text, report)
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Projects) != 1 || report.Projects[0].Project != "/app" || len(report.Projects[0].Extensions) != 2 ||
		report.Projects[0].Extensions[1].Extension != "sample/tool" {
		t.Fatalf("report = %s, want the two extensions of /app", data)
	}
	return report, text.String(), string(data)
}

func variable(t *testing.T, report EnvironmentReport, name string) EnvironmentVariable {
	t.Helper()
	for _, v := range report.Projects[0].Extensions[1].Variables {
		if v.Name == name {
			return v
		}
	}
	t.Fatalf("%s is not reported", name)
	return EnvironmentVariable{}
}

func TestDoctorEnvironment_AContradictingSettingShowsTheLineToWrite(t *testing.T) {
	spectest.Proves(t, environmentSpec, "doctor-environment", "a-contradicting-setting-shows-the-line-to-write")
	report, text, _ := runEnvironment(t, environmentWorkspace(t), map[string]string{"TOOLFLAGS": "-y"})
	v := variable(t, report, "TOOLFLAGS")
	if v.Class != "setting" || !strings.Contains(v.Line, `options["sample/tool"].environment.TOOLFLAGS`) || !strings.Contains(v.Line, "unset TOOLFLAGS") {
		t.Fatalf("TOOLFLAGS = %+v, want the line to write", v)
	}
	if !strings.Contains(text, "TOOLFLAGS (setting): "+v.Line) {
		t.Errorf("the text does not print the line to write:\n%s", text)
	}
}

func TestDoctorEnvironment_AnEqualSettingAndAMachineVariableShowNoLine(t *testing.T) {
	spectest.Proves(t, environmentSpec, "doctor-environment", "an-equal-setting-and-a-machine-variable-show-no-line")
	report, text, _ := runEnvironment(t, environmentWorkspace(t), map[string]string{"TOOLFLAGS": "-x", "TOOL_LIBS": "/opt/libs", "TOOL_CACHE": "/var/cache"})
	setting := variable(t, report, "TOOLFLAGS")
	if setting.Line != "" || setting.Outcome != `configured value "-x"; inherited value passes` {
		t.Errorf("TOOLFLAGS = %+v, want it to pass with no line", setting)
	}
	if machine := variable(t, report, "TOOL_LIBS"); machine.Line != "" || machine.Outcome != "passed, in the key" {
		t.Errorf("TOOL_LIBS = %+v, want it passed in the key with no line", machine)
	}
	if location := variable(t, report, "TOOL_CACHE"); location.Outcome != "passed" {
		t.Errorf("TOOL_CACHE = %+v, want it passed", location)
	}
	files := report.Projects[0].Extensions[1].MachineFiles
	if len(files) != 1 || filepath.Base(files[0]) != "config" {
		t.Errorf("machine files = %q, want the existing config", files)
	}
	if strings.Contains(text, "mirror=a") {
		t.Errorf("the text prints a machine file's content:\n%s", text)
	}
}

func TestDoctorEnvironment_NoCredentialValueIsPrinted(t *testing.T) {
	spectest.Proves(t, environmentSpec, "doctor-environment", "no-credential-value-is-printed")
	report, text, data := runEnvironment(t, environmentWorkspace(t), map[string]string{
		"TOOL_TOKEN": "s3cr3t-token-value", "TOOL_MIRROR": "https://user:pw@mirror.example",
	})
	for _, name := range []string{"TOOL_TOKEN", "TOOL_MIRROR"} {
		if v := variable(t, report, name); v.Outcome != "passed only to tasks that declare the network effect" {
			t.Errorf("%s = %+v", name, v)
		}
	}
	for _, value := range []string{"s3cr3t-token-value", "user:pw", "mirror.example"} {
		if strings.Contains(text, value) || strings.Contains(data, value) {
			t.Errorf("doctor --environment printed %q:\n%s\n%s", value, text, data)
		}
	}
}

func TestDoctorEnvironment_AnUnlockedSourceIsNamed(t *testing.T) {
	spectest.Proves(t, environmentSpec, "doctor-environment", "an-unlocked-source-is-named")
	report, text, _ := runEnvironment(t, environmentWorkspace(t), nil)
	unlocked := map[string]string{}
	for _, source := range report.Projects[0].Extensions[1].Unlocked {
		unlocked[source.Ecosystem] = source.Reason
	}
	if unlocked["gems"] != "the catalog declares that Gemfile.lock verifies no bytes" {
		t.Errorf("gems reason = %q", unlocked["gems"])
	}
	if unlocked["npm"] != "none of package-lock.json exists in the project" {
		t.Errorf("npm reason = %q", unlocked["npm"])
	}
	if !strings.Contains(text, "unlocked: npm (none of package-lock.json exists in the project); its registry configuration is in the key of the tasks that resolve") {
		t.Errorf("the text does not name the unlocked source:\n%s", text)
	}
}

func TestDoctorEnvironment_ALockedSourceIsNotNamed(t *testing.T) {
	spectest.Proves(t, environmentSpec, "doctor-environment", "a-locked-source-is-not-named")
	report, text, _ := runEnvironment(t, environmentWorkspace(t), nil)
	for _, source := range report.Projects[0].Extensions[1].Unlocked {
		if source.Ecosystem == "cargo" {
			t.Errorf("the locked cargo source is named: %+v", source)
		}
	}
	if strings.Contains(text, "unlocked: cargo") {
		t.Errorf("the text names the locked source:\n%s", text)
	}
}

func TestDoctorEnvironment_AnExtensionWithoutACatalogIsNamed(t *testing.T) {
	spectest.Proves(t, environmentSpec, "doctor-environment", "an-extension-without-a-catalog-is-named")
	report, text, _ := runEnvironment(t, environmentWorkspace(t), nil)
	plain := report.Projects[0].Extensions[0]
	if plain.Extension != "sample/plain" || !plain.NoCatalog || plain.Variables != nil {
		t.Fatalf("sample/plain = %+v, want it named without a catalog", plain)
	}
	if !strings.Contains(text, "  sample/plain: declares no environment catalog; its closed tasks receive only the machine base") {
		t.Errorf("the text does not name the extension without a catalog:\n%s", text)
	}
}
