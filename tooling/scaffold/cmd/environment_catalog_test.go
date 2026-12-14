package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/runtimeinfo"
)

// TestPackageContentRunsThePreparedRuntime holds the runtime the CLI builds
// from this extension's sources: package-content runs it, its prepare
// command compiles cmd with the runtimeCompiler toolchain and no Go setting
// of the caller, and no wrapper compiles at task time.
func TestPackageContentRunsThePreparedRuntime(t *testing.T) {
	spectest.Proves(t, "tooling/project-scaffolding", "the-packager-runs-the-prepared-runtime", "package-content-runs-the-extension-runtime")

	m := loadExtensionManifest(t)
	task, ok := m.Tasks["package-content"]
	if !ok {
		t.Fatal("the manifest has no package-content task")
	}
	if task.Command != "{extensionRuntime}" || !slices.Equal(task.Args, []string{"package-content"}) {
		t.Fatalf("package-content runs %q %v, want {extensionRuntime} package-content", task.Command, task.Args)
	}
	if m.Runtime == nil || m.Runtime.Executable != "compiled/putnami-scaffold" || m.Runtime.Prepare == nil {
		t.Fatalf("runtime = %+v, want compiled/putnami-scaffold built by a prepare command", m.Runtime)
	}
	prepare := m.Runtime.Prepare
	if prepare.Command != "{extensionRoot}/bin/prepare" || !slices.Equal(prepare.Toolchains, []string{"runtimeCompiler"}) {
		t.Fatalf("prepare = %+v, want bin/prepare with the runtimeCompiler toolchain", prepare)
	}
	if !slices.Contains(prepare.Inputs, "bin/prepare") || !slices.Contains(prepare.Inputs, "cmd/**") || !slices.Contains(prepare.Inputs, "internal/**") {
		t.Fatalf("prepare inputs = %v, want the script and every source it compiles", prepare.Inputs)
	}
	if _, ok := m.Runtime.Toolchains["runtimeCompiler"]; !ok {
		t.Fatal("the runtime declares no runtimeCompiler toolchain")
	}
	if _, err := os.Stat(filepath.Join("..", "bin", "scaffold-run")); !os.IsNotExist(err) {
		t.Fatalf("bin/scaffold-run exists (%v): the task runs the prepared runtime alone", err)
	}
}

// TestManifestDeclaresItsEnvironmentCatalog holds the catalog: the packager
// reads only the variables Putnami owns, so the catalog is empty, and
// declaring it raises the manifest to the environment contract.
func TestManifestDeclaresItsEnvironmentCatalog(t *testing.T) {
	spectest.Proves(t, "tooling/project-scaffolding", "the-packager-runs-the-prepared-runtime", "the-catalog-validates-at-contract-40")

	m := loadExtensionManifest(t)
	if m.Environment == nil {
		t.Fatal("the manifest declares no environment catalog")
	}
	if diags := proto.ValidateEnvironment(m); len(diags) > 0 {
		t.Fatalf("environment catalog: %s", formatDiagnostics(diags))
	}
	if !proto.DeclaresEnvironment(m) || m.CLIContract != proto.RequiredCLIContract(m) {
		t.Fatalf("cliContract = %d, want the environment contract %d", m.CLIContract, proto.RequiredCLIContract(m))
	}
	if len(m.Environment.Variables) != 0 || len(m.Environment.PathTools) != 0 || len(m.Environment.MachineFiles) != 0 {
		t.Fatalf("catalog = %+v, want none: the packager reads only PUTNAMI_* variables", m.Environment)
	}
}

// TestRuntimeAnswersTheHandshake holds the reserved call the CLI makes of a
// prepared runtime before it runs a task: the descriptor names the extension,
// and no job runs.
func TestRuntimeAnswersTheHandshake(t *testing.T) {
	var out strings.Builder
	ran := false
	handled, err := runEntrypoint([]string{runtimeinfo.Verb, runtimeinfo.Command}, &out, func() { ran = true })
	if !handled || err != nil || ran {
		t.Fatalf("handshake handled = %v, err = %v, job ran = %v", handled, err, ran)
	}
	if !strings.Contains(out.String(), extensionName) {
		t.Fatalf("descriptor %q does not name %s", out.String(), extensionName)
	}

	handled, err = runEntrypoint([]string{"package-content"}, &out, func() { ran = true })
	if handled || err != nil || !ran {
		t.Fatalf("job handled = %v, err = %v, job ran = %v", handled, err, ran)
	}
}
