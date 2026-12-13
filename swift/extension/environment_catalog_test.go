package swift

import (
	"reflect"
	"slices"
	"testing"

	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/stacks/stackstest"
)

const manifestFile = "putnami.extension.json"

// buildSettings are the compiler and Xcode build settings a workspace writes
// in options["@putnami/swift"].environment.
var buildSettings = []string{
	"CC", "CXX", "SWIFT_ACTIVE_COMPILATION_CONDITIONS", "OTHER_SWIFT_FLAGS", "SWIFT_OPTIMIZATION_LEVEL",
	"GCC_PREPROCESSOR_DEFINITIONS", "ONLY_ACTIVE_ARCH", "ARCHS", "CODE_SIGNING_ALLOWED", "CODE_SIGN_IDENTITY",
	"DEVELOPMENT_TEAM",
}

func variables() map[string]proto.EnvironmentVariable {
	out := map[string]proto.EnvironmentVariable{
		"DEVELOPER_DIR":       {Class: "machine"},
		"TOOLCHAINS":          {Class: "machine"},
		"SDKROOT":             {Class: "machine"},
		"SWIFT_EXEC":          {Class: "machine"},
		"SWIFTPM_CUSTOM_*":    {Class: "machine"},
		"SWIFT_DRIVER_*_EXEC": {Class: "machine"},
		"ASDF_*_VERSION":      {Class: "machine"},
		"ASDF_DATA_DIR":       {Class: "machine"},
		"ASDF_DIR":            {Class: "machine"},
		"MISE_*":              {Class: "machine"},
		"SSH_AUTH_SOCK":       {Class: "credential"},
		// A test or a package step that talks to Docker reads its daemon.
		"DOCKER_HOST":       {Class: "machine"},
		"DOCKER_CONTEXT":    {Class: "machine"},
		"DOCKER_CERT_PATH":  {Class: "machine"},
		"DOCKER_TLS_VERIFY": {Class: "machine"},
		"TESTCONTAINERS_*":  {Class: "machine"},
		"DOCKER_CONFIG":     {Class: "credential"},
		"GIT_ASKPASS":       {Class: "credential"},
	}
	for _, name := range buildSettings {
		out[name] = proto.EnvironmentVariable{Class: "setting"}
	}
	return out
}

// inventory is everything swift, SwiftPM and xcodebuild read of the
// environment.
var inventory = stackstest.Inventory{
	Catalog: proto.EnvironmentCatalog{
		Variables: variables(),
		MachineFiles: []proto.MachineFile{
			{Path: "{home}/.swiftpm/configuration/mirrors.json"},
			{Path: "{home}/.swiftpm/configuration/registries.json"},
			{Path: "{ancestors}/.swift-format"},
			{Path: "{ancestors}/.swift-version"},
			{Path: "{home}/.tool-versions"},
		},
		PathTools: []string{"swift", "swiftc", "xcodebuild", "xcrun", "clang", "git"},
		Sources:   map[string]proto.EnvironmentSource{"swiftpm": {Lockfiles: []string{"Package.resolved"}, Verifies: "bytes"}},
	},
	// Package.swift reads any variable through ProcessInfo, and xcodebuild
	// reads build settings from the environment: one the catalog leaves
	// out reaches a test only as an envInputs or a capability.
	NotCataloged: []string{"MY_PACKAGE_FLAG", "GCC_OPTIMIZATION_LEVEL", "SWIFT_VERSION"},
}

// settingTasks are the cached tasks that compile.
var settingTasks = []string{"build-run", "package-docker", "test-run"}

func TestTheCatalogMatchesTheInventory(t *testing.T) {
	spectest.Proves(t, feature, "environment-catalog", "the-catalog-matches-the-inventory")
	stackstest.CheckInventory(t, manifestFile, inventory)
	for _, task := range append([]string{"lint-run"}, settingTasks...) {
		if decl := stackstest.ReadManifest(t, manifestFile).Tasks[task].Declares; decl == nil || !slices.Contains(decl.Effects, "network") {
			t.Errorf("%s runs swift and declares no network effect, so a credential would never reach it", task)
		}
	}
}

func TestEachSettingReKeysExactlyItsTasks(t *testing.T) {
	spectest.Proves(t, feature, "settings-re-key-the-tasks-that-run-them", "each-setting-re-keys-exactly-its-tasks")
	want := map[string][]string{}
	for _, name := range buildSettings {
		want[name] = settingTasks
	}
	if got := stackstest.SettingTasks(t, manifestFile); !reflect.DeepEqual(got, want) {
		t.Errorf("setting tasks = %v, want %v", got, want)
	}
}

func TestBuildAndTestKeysReadTheHostPlatform(t *testing.T) {
	spectest.Proves(t, feature, "build-and-test-keys-read-the-host-platform", "another-host-platform-re-keys-build-and-test")
	m := stackstest.ReadManifest(t, manifestFile)
	for _, task := range []string{"build-run", "test-run"} {
		if runtime := proto.DeriveTaskCacheKey(m.Tasks[task].Inputs).Runtime; !slices.Contains(runtime, "hostPlatform") {
			t.Errorf("the key of %s reads %v, not the host platform", task, runtime)
		}
	}
}

func TestAnInheritedSettingNamesItsOption(t *testing.T) {
	spectest.Proves(t, feature, "inherited-settings-are-refused", "an-inherited-setting-names-its-option")
	catalog := stackstest.ReadManifest(t, manifestFile).Environment
	stackstest.CheckRefusal(t, catalog, "OTHER_SWIFT_FLAGS", "", "DEVELOPER_DIR")
}
