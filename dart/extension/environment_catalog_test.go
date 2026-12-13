package dart

import (
	"reflect"
	"slices"
	"testing"

	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/stacks/stackstest"
)

const manifestFile = "putnami.extension.json"

// inventory is everything dart, flutter and pub read of the environment.
var inventory = stackstest.Inventory{
	Catalog: proto.EnvironmentCatalog{
		Variables: map[string]proto.EnvironmentVariable{
			"DART_VM_OPTIONS":            {Class: "setting"},
			"FLUTTER_ROOT":               {Class: "machine"},
			"FLUTTER_STORAGE_BASE_URL":   {Class: "machine"},
			"JAVA_HOME":                  {Class: "machine"},
			"ANDROID_HOME":               {Class: "machine"},
			"ANDROID_SDK_ROOT":           {Class: "machine"},
			"CHROME_EXECUTABLE":          {Class: "machine"},
			"ASDF_*_VERSION":             {Class: "machine"},
			"ASDF_DATA_DIR":              {Class: "machine"},
			"ASDF_DIR":                   {Class: "machine"},
			"MISE_*":                     {Class: "machine"},
			"PUB_CACHE":                  {Class: "location", Evidence: "The pub cache holds packages by name, version and sha256."},
			"PUB_ENVIRONMENT":            {Class: "location", Evidence: "Names the client to the server; the lockfile decides the packages."},
			"FLUTTER_SUPPRESS_ANALYTICS": {Class: "location", Evidence: "Analytics only."},
			"PUB_HOSTED_URL":             {Class: "source", Evidence: "pubspec.lock records the sha256 of every hosted package and the extension resolves with --enforce-lockfile."},
			"SSH_AUTH_SOCK":              {Class: "credential"},
			"GIT_ASKPASS":                {Class: "credential"},
		},
		MachineFiles: []proto.MachineFile{
			{Path: "{ancestors}/analysis_options.yaml"},
			{Path: "{ancestors}/pubspec.yaml"},
			{Path: "{xdgConfig}/flutter/settings"},
			{Path: "{home}/.flutter_settings"},
			{Path: "{home}/.tool-versions"},
		},
		PathTools: []string{"dart", "flutter", "git", "java"},
		Sources:   map[string]proto.EnvironmentSource{"pub": {Lockfiles: []string{"pubspec.lock"}, Verifies: "bytes"}},
	},
	NotCataloged: []string{"PUB_TOKEN", "FLUTTER_GIT_URL"},
}

// dartTasks are the cached tasks that run dart or flutter.
var dartTasks = []string{"build-run", "lint-run", "package-docker", "test-run"}

func TestTheCatalogMatchesTheInventory(t *testing.T) {
	spectest.Proves(t, feature, "environment-catalog", "the-catalog-matches-the-inventory")
	stackstest.CheckInventory(t, manifestFile, inventory)
	for _, task := range dartTasks {
		if decl := stackstest.ReadManifest(t, manifestFile).Tasks[task].Declares; decl == nil || !slices.Contains(decl.Effects, "network") {
			t.Errorf("%s runs pub and declares no network effect, so a credential would never reach it", task)
		}
	}
}

func TestEachSettingReKeysExactlyItsTasks(t *testing.T) {
	spectest.Proves(t, feature, "settings-re-key-the-tasks-that-run-them", "each-setting-re-keys-exactly-its-tasks")
	want := map[string][]string{"DART_VM_OPTIONS": dartTasks}
	if got := stackstest.SettingTasks(t, manifestFile); !reflect.DeepEqual(got, want) {
		t.Errorf("setting tasks = %v, want %v", got, want)
	}
}
