package orchestration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// stackDescription is the description of the extension whose manifest this
// repository holds at rel, as the CLI loads it: its name and its catalog.
func stackDescription(t *testing.T, rel string) *extensionmodel.ExtensionDescription {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, rel))
	if err != nil {
		t.Fatal(err)
	}
	m, diags := extensionproto.ParseManifest(data)
	if len(diags) > 0 {
		t.Fatalf("%s does not parse: %v", rel, diags)
	}
	return &extensionmodel.ExtensionDescription{Name: m.Name, Environment: m.Environment}
}

// An inherited RUSTFLAGS, or a CARGO_PROFILE_* variable, stops the run with a
// diagnostic that names the .cargo/config.toml entry to write.
func TestAnInheritedRustflagsNamesCargoConfig(t *testing.T) {
	repotest.Require(t)
	ext := stackDescription(t, "rust/extension/putnami.extension.json")
	refusals := toolchain.EnvironmentRefusals(ext, []string{"RUSTFLAGS=-Ctarget-cpu=native", "CARGO_PROFILE_RELEASE_LTO=true", "CARGO_HOME=/opt/cargo"}, nil, nil)
	if len(refusals) != 2 {
		t.Fatalf("refusals = %q, want RUSTFLAGS and CARGO_PROFILE_RELEASE_LTO", refusals)
	}
	for i, want := range []string{"profile.<name>.<key>", "build.rustflags"} {
		if !strings.Contains(refusals[i], ".cargo/config.toml") || !strings.Contains(refusals[i], want) {
			t.Errorf("refusal %q does not name .cargo/config.toml and %s", refusals[i], want)
		}
	}
	if got := toolchain.EnvironmentRefusals(ext, []string{"RUST_BACKTRACE=1"}, map[string]string{"RUST_BACKTRACE": "1"}, []string{"RUST_BACKTRACE"}); len(got) != 0 {
		t.Errorf("a value equal to the configured one is refused: %q", got)
	}
}

// An inherited BUNDLE_WITHOUT stops the run with a diagnostic that names the
// .bundle/config line to write; a machine variable passes.
func TestAnInheritedBundleWithoutNamesBundleConfig(t *testing.T) {
	repotest.Require(t)
	ext := stackDescription(t, "ruby/extension/putnami.extension.json")
	refusals := toolchain.EnvironmentRefusals(ext, []string{"BUNDLE_WITHOUT=development", "GEM_HOME=/opt/gems", "RUBYOPT=-W0"}, nil, nil)
	if len(refusals) != 1 || !strings.Contains(refusals[0], ".bundle/config") || !strings.Contains(refusals[0], "BUNDLE_WITHOUT") {
		t.Errorf("refusals = %q, want one naming the .bundle/config line BUNDLE_WITHOUT", refusals)
	}
}

// Under hosted CI, which exports APP_ENV=test, @putnami/php runs: test-run
// runs with APP_ENV=test when the workspace configures none, and
// package-docker, which does not read APP_ENV, is never refused for it. An
// inherited APP_ENV=prod still stops test-run.
func TestTheHostedCIEnvironmentRunsPHP(t *testing.T) {
	repotest.Require(t)
	data, err := os.ReadFile(filepath.Join(repoRoot, "php/extension/putnami.extension.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, diags := extensionproto.ParseManifest(data)
	if len(diags) > 0 {
		t.Fatalf("the PHP manifest does not parse: %v", diags)
	}
	ext := &extensionmodel.ExtensionDescription{Name: m.Name, Environment: m.Environment}
	configured := map[string]string{}
	for name, variable := range m.Environment.Variables {
		if variable.Default != "" {
			configured[name] = variable.Default
		}
	}
	reads := func(task string) []string { return extensionproto.DeriveTaskCacheKey(m.Tasks[task].Inputs).Settings }
	hosted := []string{"APP_ENV=test"}
	for _, task := range []string{"test-run", "lint-run", "package-docker"} {
		if got := toolchain.EnvironmentRefusals(ext, hosted, configured, reads(task)); len(got) != 0 {
			t.Errorf("%s under hosted CI was refused: %q", task, got)
		}
	}
	if got := toolchain.EnvironmentRefusals(ext, []string{"APP_ENV=prod"}, configured, reads("test-run")); len(got) != 1 {
		t.Errorf("test-run under APP_ENV=prod = %q, want the refusal", got)
	}
	if got := toolchain.EnvironmentRefusals(ext, []string{"APP_ENV=prod"}, configured, reads("package-docker")); len(got) != 0 {
		t.Errorf("package-docker, which does not read APP_ENV, was refused: %q", got)
	}
}
