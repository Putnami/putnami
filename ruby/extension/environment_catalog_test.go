package ruby

import (
	"reflect"
	"slices"
	"testing"

	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/stacks/stackstest"
)

// environmentFeature is the feature that keys Ruby tasks on the settings
// and machine values their tools read.
const environmentFeature = "ruby/ruby-environment"

// environmentInventory is every variable and machine file Ruby, Bundler, RuboCop and RSpec read,
// with its class, the native file and entry of each setting, the evidence of
// each source and location, the fixed values, the programs found on PATH and
// the lockfiles of each ecosystem.
var environmentInventory = &extensionproto.EnvironmentCatalog{
	Variables: map[string]extensionproto.EnvironmentVariable{
		"BUNDLE_GEMFILE":                   stackstest.Setting(".bundle/config", "BUNDLE_GEMFILE"),
		"BUNDLE_WITHOUT":                   stackstest.Setting(".bundle/config", "BUNDLE_WITHOUT"),
		"BUNDLE_WITH":                      stackstest.Setting(".bundle/config", "BUNDLE_WITH"),
		"BUNDLE_ONLY":                      stackstest.Setting(".bundle/config", "BUNDLE_ONLY"),
		"BUNDLE_DEPLOYMENT":                stackstest.Setting(".bundle/config", "BUNDLE_DEPLOYMENT"),
		"BUNDLE_FROZEN":                    stackstest.Setting(".bundle/config", "BUNDLE_FROZEN"),
		"BUNDLE_PATH":                      stackstest.Setting(".bundle/config", "BUNDLE_PATH"),
		"BUNDLE_BIN":                       stackstest.Setting(".bundle/config", "BUNDLE_BIN"),
		"BUNDLE_CLEAN":                     stackstest.Setting(".bundle/config", "BUNDLE_CLEAN"),
		"BUNDLE_FORCE_RUBY_PLATFORM":       stackstest.Setting(".bundle/config", "BUNDLE_FORCE_RUBY_PLATFORM"),
		"BUNDLE_SPECIFIC_PLATFORM":         stackstest.Setting(".bundle/config", "BUNDLE_SPECIFIC_PLATFORM"),
		"BUNDLE_AUTO_INSTALL":              stackstest.Setting(".bundle/config", "BUNDLE_AUTO_INSTALL"),
		"BUNDLE_LOCKFILE":                  stackstest.Setting(".bundle/config", "BUNDLE_LOCKFILE"),
		"SPEC_OPTS":                        stackstest.Setting(".rspec", "one option per line"),
		"RUBYLIB":                          stackstest.Setting("", ""),
		"RAILS_ENV":                        stackstest.Setting("", ""),
		"RACK_ENV":                         stackstest.Setting("", ""),
		"RUBOCOP_OPTS":                     stackstest.Setting("", ""),
		"RUBYOPT":                          stackstest.Machine,
		"BUNDLE_APP_CONFIG":                stackstest.Machine,
		"GEM_HOME":                         stackstest.Machine,
		"GEM_PATH":                         stackstest.Machine,
		"RBENV_VERSION":                    stackstest.Machine,
		"RBENV_ROOT":                       stackstest.Machine,
		"RBENV_DIR":                        stackstest.Machine,
		"ASDF_*_VERSION":                   stackstest.Machine,
		"ASDF_DATA_DIR":                    stackstest.Machine,
		"ASDF_DIR":                         stackstest.Machine,
		"MISE_*":                           stackstest.Machine,
		"DOCKER_HOST":                      stackstest.Machine,
		"DOCKER_CONTEXT":                   stackstest.Machine,
		"DOCKER_CERT_PATH":                 stackstest.Machine,
		"DOCKER_TLS_VERIFY":                stackstest.Machine,
		"RUBY_ROOT":                        stackstest.Machine,
		"PKG_CONFIG_PATH":                  stackstest.Machine,
		"LIBRARY_PATH":                     stackstest.Machine,
		"CPATH":                            stackstest.Machine,
		"LD_LIBRARY_PATH":                  stackstest.Machine,
		"DYLD_LIBRARY_PATH":                stackstest.Machine,
		"SDKROOT":                          stackstest.Machine,
		"BUNDLE_MIRROR__*":                 stackstest.Machine,
		"BUNDLE_JOBS":                      stackstest.Location("A CPU budget the stack core sets: it changes timing only."),
		"PARALLEL_PROCESSOR_COUNT":         stackstest.Location("A CPU budget the stack core sets: it changes timing only."),
		"RUBOCOP_CACHE_ROOT":               stackstest.Location("RuboCop's result cache is keyed by file content and configuration."),
		"RUBY_GC_*":                        stackstest.Location("Garbage collector tuning: memory and timing only."),
		"RUBY_YJIT_ENABLE":                 stackstest.Location("The JIT does not change what Ruby code computes."),
		"BUNDLE_DISABLE_PLATFORM_WARNINGS": stackstest.Location("Warnings on stderr only."),
		"BUNDLE_SILENCE_ROOT_WARNING":      stackstest.Location("Warnings on stderr only."),
		"BUNDLE_*__*":                      stackstest.Credential,
		"GEM_HOST_API_KEY":                 stackstest.Credential,
		"SSH_AUTH_SOCK":                    stackstest.Credential,
		"GIT_ASKPASS":                      stackstest.Credential,
		"DOCKER_CONFIG":                    stackstest.Credential,
	},
	MachineFiles: []extensionproto.MachineFile{
		{Path: "{env:BUNDLE_USER_CONFIG}", Default: "{home}/.bundle/config", Exclude: []extensionproto.MachineFileExclude{{Kind: "properties", Match: []string{"BUNDLE_*__*", "BUNDLE_HTTP*"}, Keep: []string{"BUNDLE_MIRROR__*"}}}},
		{Path: "{env:BUNDLE_APP_CONFIG}/config", Exclude: []extensionproto.MachineFileExclude{{Kind: "properties", Match: []string{"BUNDLE_*__*", "BUNDLE_HTTP*"}, Keep: []string{"BUNDLE_MIRROR__*"}}}},
		{Path: "{env:RBENV_ROOT}/version", Default: "{home}/.rbenv/version"},
		{Path: "{home}/.ruby-version"},
		{Path: "{ancestors}/.ruby-version"},
		{Path: "{home}/.tool-versions"},
		{Path: "{ancestors}/.tool-versions"},
		{Path: "{ancestors}/.rubocop.yml"},
		{Path: "{home}/.rubocop.yml"},
		{Path: "{xdgConfig}/rubocop/config.yml"},
		{Path: "{home}/.rspec"},
		{Path: "{xdgConfig}/rspec/options"},
	},
	PathTools: []string{"ruby", "bundle", "rake", "git", "cc", "gcc", "clang", "make", "pkg-config", "docker"},
	Sources: map[string]extensionproto.EnvironmentSource{
		"rubygems": {Lockfiles: []string{"Gemfile.lock"}, Verifies: "none"},
	},
}

// setByExtension are the names the extension sets on the processes it
// starts; none is a setting, a source or a credential.
var setByExtension = []string{"PUTNAMI_RUBY_EXECUTABLE", "PORT"}

// The manifest's catalog is the inventory, entry for entry.
func TestTheCatalogMatchesTheInventory(t *testing.T) {
	spectest.Proves(t, environmentFeature, "environment-catalog", "the-catalog-matches-the-inventory")
	stackstest.CheckCatalog(t, "putnami.extension.json", environmentInventory, setByExtension)
}

// Each configured setting is in the key of exactly the tasks whose tools read
// it, and each committed native file that holds settings is an input of
// every task that runs the tool reading it.
func TestEachSettingReKeysExactlyItsTasks(t *testing.T) {
	spectest.Proves(t, environmentFeature, "settings-re-key-the-tasks-that-run-them", "each-setting-re-keys-exactly-its-tasks")
	m := stackstest.ReadManifest(t, "putnami.extension.json")
	want := map[string][]string{
		"RUBYLIB":      {"lint-run", "package-docker", "test-run"},
		"RUBOCOP_OPTS": {"lint-run"},
		"RAILS_ENV":    {"test-run"},
		"RACK_ENV":     {"test-run"},
	}
	if got := stackstest.SettingReaders(m); !reflect.DeepEqual(got, want) {
		t.Errorf("setting readers = %v, want %v", got, want)
	}
	for name, variable := range environmentInventory.Variables {
		if variable.Class == extensionproto.EnvironmentClassSetting && variable.File == "" && want[name] == nil {
			t.Errorf("no task reads the configured setting %s", name)
		}
	}
	for file, tasks := range map[string][]string{
		".bundle/config": {"lint-run", "test-run"},
		".rspec":         {"test-run"},
	} {
		if got := stackstest.WorkspaceFileReaders(m, file); !reflect.DeepEqual(got, tasks) {
			t.Errorf("the tasks that read %s = %v, want %v", file, got, tasks)
		}
	}
}

// No lockfile check verifies the gems' bytes, so where gems come from is in
// the key of every task that uses the bundle: the stack root's Gemfile and
// Gemfile.lock, whose source lines and remote: entries name the registries.
func TestAGemfileSourceChangeReKeysTestRun(t *testing.T) {
	spectest.Proves(t, environmentFeature, "unlocked-sources-are-keyed", "a-gemfile-source-change-re-keys-test-run")
	m := stackstest.ReadManifest(t, "putnami.extension.json")
	if got := m.Environment.Sources["rubygems"]; got.Verifies != extensionproto.SourceVerifiesNone {
		t.Errorf("rubygems verifies %q, want %q", got.Verifies, extensionproto.SourceVerifiesNone)
	}
	if names := m.Environment.NamesOfClass(extensionproto.EnvironmentClassSource); len(names) > 0 {
		t.Errorf("the catalog classes %v source, out of the key, though no lockfile verifies the gems", names)
	}
	for _, file := range []string{"Gemfile", "Gemfile.lock"} {
		if !slices.Contains(stackstest.WorkspaceFileReaders(m, file), "test-run") {
			t.Errorf("test-run does not read the stack root's %s", file)
		}
	}
}

// A Bundler mirror chooses where gems come from: it is a machine variable,
// in the key of every cached task, and its line in the user's Bundler
// configuration stays in that file's digest while host credentials leave it.
func TestABundlerMirrorReKeysTestRun(t *testing.T) {
	spectest.Proves(t, environmentFeature, "unlocked-sources-are-keyed", "a-bundler-mirror-re-keys-test-run")
	catalog := stackstest.ReadManifest(t, "putnami.extension.json").Environment
	for name, want := range map[string]string{
		"BUNDLE_MIRROR__RUBYGEMS__ORG": extensionproto.EnvironmentClassMachine,
		"BUNDLE_MIRROR__ALL":           extensionproto.EnvironmentClassMachine,
		"BUNDLE_GEMS__EXAMPLE__COM":    extensionproto.EnvironmentClassCredential,
	} {
		if got, _ := catalog.Class(name); got.Class != want {
			t.Errorf("%s is %q, want %q", name, got.Class, want)
		}
	}
	var config *extensionproto.MachineFile
	for i := range catalog.MachineFiles {
		if catalog.MachineFiles[i].Default == "{home}/.bundle/config" {
			config = &catalog.MachineFiles[i]
		}
	}
	if config == nil || len(config.Exclude) != 1 {
		t.Fatalf("the user's Bundler configuration is not a machine file with one projection: %+v", config)
	}
	exclude := config.Exclude[0]
	if !slices.Contains(exclude.Match, "BUNDLE_*__*") || !slices.Contains(exclude.Keep, "BUNDLE_MIRROR__*") {
		t.Errorf("the projection drops %v and keeps %v, want host credentials dropped and mirrors kept", exclude.Match, exclude.Keep)
	}
}

// The CLI refuses an inherited setting with the native file and entry its
// catalog names: an inherited BUNDLE_WITHOUT names the .bundle/config line to
// write, and RUBYOPT, a machine value, passes.
func TestAnInheritedBundleWithoutNamesBundleConfig(t *testing.T) {
	spectest.Proves(t, environmentFeature, "inherited-settings-are-refused", "an-inherited-bundle-without-names-bundle-config")
	catalog := stackstest.ReadManifest(t, "putnami.extension.json").Environment
	if got, _ := catalog.Class("BUNDLE_WITHOUT"); got.Class != extensionproto.EnvironmentClassSetting || got.File != ".bundle/config" || got.Entry != "BUNDLE_WITHOUT" {
		t.Errorf("BUNDLE_WITHOUT = %+v, want a setting at .bundle/config BUNDLE_WITHOUT", got)
	}
	for _, name := range []string{"RUBYOPT", "GEM_HOME"} {
		if got, _ := catalog.Class(name); got.Class != extensionproto.EnvironmentClassMachine {
			t.Errorf("%s is %q, want machine: it passes, never refused", name, got.Class)
		}
	}
}

// The environment the official ruby image sets reaches a run unrefused: its
// gem home and Bundler configuration directory are machine values, the
// configuration that directory holds is a machine file whose host credentials
// stay out of the key, and the release variables no tool reads are not
// cataloged.
func TestAnOfficialRubyImageEnvironmentIsNotRefused(t *testing.T) {
	spectest.Proves(t, environmentFeature, "inherited-settings-are-refused", "an-official-ruby-image-environment-is-not-refused")
	stackstest.CheckImageEnvironment(t, "putnami.extension.json", map[string]string{
		"GEM_HOME":                    extensionproto.EnvironmentClassMachine,
		"BUNDLE_APP_CONFIG":           extensionproto.EnvironmentClassMachine,
		"BUNDLE_SILENCE_ROOT_WARNING": extensionproto.EnvironmentClassLocation,
		"RUBY_VERSION":                "",
		"RUBY_DOWNLOAD_URL":           "",
		"RUBY_DOWNLOAD_SHA256":        "",
		"LANG":                        "",
	})
	catalog := stackstest.ReadManifest(t, "putnami.extension.json").Environment
	for _, file := range catalog.MachineFiles {
		if file.Path != "{env:BUNDLE_APP_CONFIG}/config" {
			continue
		}
		if len(file.Exclude) != 1 || !slices.Contains(file.Exclude[0].Match, "BUNDLE_*__*") || !slices.Contains(file.Exclude[0].Keep, "BUNDLE_MIRROR__*") {
			t.Errorf("the configuration BUNDLE_APP_CONFIG names keeps its credentials in the key: %+v", file.Exclude)
		}
		return
	}
	t.Error("the configuration BUNDLE_APP_CONFIG names is not a machine file: the key would ignore what Bundler reads")
}
