package main

import (
	"slices"
	"testing"

	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
)

// TestTheTidyCheckKeysItsSourcesAndClosure holds the key a recorded tidy-check
// skip, like a recorded success, is served under: tidy reads the module's
// imports and its workspace dependencies' modules and imports, so the key holds
// them, and an import change re-keys the check. The task declares
// cache.recordsSkips, which stamps the manifest at the contract whose reader
// never records a skip marked host-unsupported.
func TestTheTidyCheckKeysItsSourcesAndClosure(t *testing.T) {
	spectest.Proves(t, "go/unchanged-run-keys", "a-tidy-check-records-a-skip-its-inputs-explain",
		"the-tidy-check-keys-its-sources-and-closure")
	m := loadExtensionManifest(t)
	task := m.Tasks["build-tidy-check"]
	if task.Cache == nil || !task.Cache.Deterministic || !task.Cache.IsEnabled() {
		t.Fatalf("build-tidy-check cache = %+v, want enabled and deterministic", task.Cache)
	}
	if task.Cache == nil || !task.Cache.RecordsSkips {
		t.Fatal("build-tidy-check does not declare cache.recordsSkips, so a CLI below contract 37 would record its marked skips")
	}
	// The check runs offline: it declares no network effect, and its key
	// reads no proxy setting, which could not change its verdict.
	spectest.Proves(t, "go/go-environment", "tidy-check-runs-offline", "the-tidy-check-reaches-no-proxy")
	if task.Declares == nil || slices.Contains(task.Declares.Effects, proto.EffectNetwork) {
		t.Fatalf("build-tidy-check effects = %+v, want no network", task.Declares)
	}
	if task.NativeRegistryCredential != nil {
		t.Errorf("build-tidy-check declares %+v; an offline check needs no registry credential", *task.NativeRegistryCredential)
	}
	key := proto.DeriveTaskCacheKey(task.Inputs)
	if len(key.Registries) != 0 || !slices.Equal(key.Env, []string{proto.OfflineDependenciesEnv}) {
		t.Errorf("build-tidy-check registries %v and env %v, want none and the offline signal alone", key.Registries, key.Env)
	}
	// The closure port's `!**/*_test.go` would exclude the project's own test
	// files from `**/*.go`: the go-embed:test selector, whose files are added
	// after exclusions, keeps them, since tidy reads their imports too.
	if imports := task.Inputs["imports"]; imports.From != proto.TaskInputFromProject ||
		!slices.Equal(imports.Files, []string{"**/*.go", "go-embed:test", "!**/.gen/**"}) {
		t.Errorf("build-tidy-check imports = %+v, want the module's Go sources, tests included", imports)
	}
	want := []string{"**/*.go", "!**/*_test.go", "!**/.gen/**", "go.mod", "go.sum"}
	if closure := task.Inputs["dependencies"]; closure.From != proto.TaskInputFromClosure || !slices.Equal(closure.Files, want) {
		t.Errorf("build-tidy-check dependencies = %+v, want the closure's %v", closure, want)
	}
	if got, floor := m.CLIContract, proto.RequiredCLIContract(m); got < floor || floor < 37 {
		t.Errorf("cliContract = %d, required %d; want at least 37, the contract that never records a host-unsupported skip", got, floor)
	}
}
