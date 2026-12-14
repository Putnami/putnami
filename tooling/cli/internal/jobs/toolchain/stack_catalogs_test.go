package toolchain

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// TestTheStackCatalogsRefuseTheirSettingsAndPassTheirMachineValues reads the
// catalogs the stack extensions of this repository ship: an inherited setting
// is refused with the file or the option to write it in, and a machine value
// passes and reaches the closed task.
func TestTheStackCatalogsRefuseTheirSettingsAndPassTheirMachineValues(t *testing.T) {
	repotest.Require(t)
	cases := []struct {
		manifest, setting, want, machine string
	}{
		{"java/extension", "MAVEN_ARGS=-Pfast", ".mvn/maven.config", "JAVA_TOOL_OPTIONS=-Xmx4g"},
		{"dotnet/extension", "Configuration=Release", "Directory.Build.props", "DOTNET_ROOT=/opt/dotnet"},
		{"python/extension", "UV_PYTHON=3.12", ".python-version", "PYENV_VERSION=3.12.4"},
		{"swift/extension", "OTHER_SWIFT_FLAGS=-Onone", `options["@putnami/swift"].environment.OTHER_SWIFT_FLAGS`, "DEVELOPER_DIR=/Applications/Xcode.app"},
		{"dart/extension", "", "", "DART_VM_OPTIONS=--old_gen_heap_size=4096"},
	}
	for _, tc := range cases {
		t.Run(tc.manifest, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", tc.manifest, "putnami.extension.json"))
			if err != nil {
				t.Fatal(err)
			}
			m, diags := extensionproto.ParseManifest(data)
			if len(diags) > 0 {
				t.Fatal(diags)
			}
			ext := &extensionmodel.ExtensionDescription{Name: m.Name, Environment: m.Environment}
			// The task reads the setting, so an inherited value of it is
			// refused, whether a native file or an option holds it.
			if tc.setting != "" {
				setting, _, _ := strings.Cut(tc.setting, "=")
				refusals := EnvironmentRefusals(ext, []string{tc.setting}, nil, []string{setting})
				if len(refusals) != 1 || !strings.Contains(refusals[0], tc.want) {
					t.Errorf("an inherited %s: refusals %v, want one naming %s", tc.setting, refusals, tc.want)
				}
			}
			name, _, _ := strings.Cut(tc.machine, "=")
			if refusals := EnvironmentRefusals(ext, []string{tc.machine}, nil, []string{name}); len(refusals) != 0 {
				t.Errorf("a machine value is never refused, even to a task that reads it: %v", refusals)
			}
			if variable, ok := m.Environment.Class(name); !ok || variable.Class != extensionproto.EnvironmentClassMachine {
				t.Errorf("%s is no machine value of %s: %+v", name, m.Name, variable)
			}
			if !admitsInherited(m.Environment, false, nil, nil, name) {
				t.Errorf("a closed task of %s does not receive %s", m.Name, name)
			}
		})
	}
}
