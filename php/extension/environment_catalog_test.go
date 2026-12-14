package php

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/stacks/stackstest"
)

// environmentInventory is every variable and machine file PHP, Composer, PHPStan and PHPUnit read,
// with its class, the native file and entry of each setting, the evidence of
// each source and location, the fixed values, the programs found on PATH and
// the lockfiles of each ecosystem.
var environmentInventory = &extensionproto.EnvironmentCatalog{
	Variables: map[string]extensionproto.EnvironmentVariable{
		"XDEBUG_MODE":              stackstest.Setting("", ""),
		"XDEBUG_CONFIG":            stackstest.Setting("", ""),
		"APP_ENV":                  {Class: extensionproto.EnvironmentClassSetting, Default: "test"},
		"APP_DEBUG":                stackstest.Setting("", ""),
		"COMPOSER_ROOT_VERSION":    stackstest.Setting("", ""),
		"PHPRC":                    stackstest.Machine,
		"PHP_INI_SCAN_DIR":         stackstest.Machine,
		"COMPOSER_HOME":            stackstest.Machine,
		"PHPENV_VERSION":           stackstest.Machine,
		"ASDF_*_VERSION":           stackstest.Machine,
		"ASDF_DATA_DIR":            stackstest.Machine,
		"ASDF_DIR":                 stackstest.Machine,
		"MISE_*":                   stackstest.Machine,
		"DOCKER_HOST":              stackstest.Machine,
		"DOCKER_CONTEXT":           stackstest.Machine,
		"DOCKER_CERT_PATH":         stackstest.Machine,
		"DOCKER_TLS_VERIFY":        stackstest.Machine,
		"COMPOSER_CACHE_DIR":       stackstest.Location("Composer's cache holds archives keyed by package, version and reference; the extension sets it."),
		"COMPOSER_PROCESS_TIMEOUT": stackstest.Location("A time budget only."),
		"COMPOSER_MEMORY_LIMIT":    stackstest.Location("A memory budget only."),
		"COMPOSER_ALLOW_SUPERUSER": stackstest.Location("Silences a warning."),
		"COMPOSER_NO_INTERACTION":  stackstest.Location("Answers prompts; the lockfile decides what is installed."),
		"COMPOSER_DISABLE_NETWORK": stackstest.Location("It allows or forbids downloads; a lockfile install yields the same files or fails."),
		"COMPOSER_AUTH":            stackstest.Credential,
		"SSH_AUTH_SOCK":            stackstest.Credential,
		"GIT_ASKPASS":              stackstest.Credential,
		"DOCKER_CONFIG":            stackstest.Credential,
	},
	MachineFiles: []extensionproto.MachineFile{
		{Path: "{env:COMPOSER_HOME}/config.json", Default: "{xdgConfig}/composer/config.json", Exclude: []extensionproto.MachineFileExclude{{Kind: "json", Match: []string{"config/http-basic", "config/github-oauth", "config/gitlab-oauth", "config/gitlab-token", "config/bitbucket-oauth", "config/bearer", "config/forgejo-token"}}}},
		{Path: "{env:PHPRC}", Default: "/etc/php.ini"},
		{Path: "/etc/php/*/cli/php.ini"},
		{Path: "/etc/php/*/cli/conf.d/*.ini"},
		{Path: "/usr/local/etc/php/php.ini"},
		{Path: "/usr/local/etc/php/conf.d/*.ini"},
		{Path: "/usr/local/lib/php.ini"},
		{Path: "{home}/.tool-versions"},
		{Path: "{ancestors}/.tool-versions"},
		{Path: "{ancestors}/.php-version"},
	},
	Fixed:     map[string]string{"COMPOSER": "composer.json", "COMPOSER_VENDOR_DIR": "vendor", "COMPOSER_BIN_DIR": "vendor/bin", "COMPOSER_NO_DEV": "0"},
	PathTools: []string{"php", "git", "unzip", "docker"},
	Sources: map[string]extensionproto.EnvironmentSource{
		"packagist": {Lockfiles: []string{"composer.lock"}, Verifies: "none"},
	},
}

// setByExtension are the names the extension sets on the processes it
// starts; none is a setting, a source or a credential.
var setByExtension = []string{"COMPOSER_VENDOR_DIR", "COMPOSER_BIN_DIR", "TMPDIR", "COMPOSER_CACHE_DIR", "COMPOSER_DISABLE_NETWORK", "PUTNAMI_PHP_EXECUTABLE", "PORT"}

// The manifest's catalog is the inventory, entry for entry.
func TestTheCatalogMatchesTheInventory(t *testing.T) {
	spectest.Proves(t, feature, "environment-catalog", "the-catalog-matches-the-inventory")
	stackstest.CheckCatalog(t, "putnami.extension.json", environmentInventory, setByExtension)
}

// Each configured setting is in the key of exactly the tasks whose tools read
// it, and each committed native file that holds settings is an input of
// every task that runs the tool reading it.
func TestEachSettingReKeysExactlyItsTasks(t *testing.T) {
	spectest.Proves(t, feature, "settings-re-key-the-tasks-that-run-them", "each-setting-re-keys-exactly-its-tasks")
	m := stackstest.ReadManifest(t, "putnami.extension.json")
	want := map[string][]string{
		"XDEBUG_MODE":           {"lint-run", "test-run"},
		"XDEBUG_CONFIG":         {"lint-run", "test-run"},
		"APP_ENV":               {"test-run"},
		"APP_DEBUG":             {"test-run"},
		"COMPOSER_ROOT_VERSION": {"lint-run", "package-docker", "test-run"},
	}
	if got := stackstest.SettingReaders(m); !reflect.DeepEqual(got, want) {
		t.Errorf("setting readers = %v, want %v", got, want)
	}
	for name, variable := range environmentInventory.Variables {
		if variable.Class == extensionproto.EnvironmentClassSetting && variable.File == "" && want[name] == nil {
			t.Errorf("no task reads the configured setting %s", name)
		}
	}
	for file, tasks := range map[string][]string{} {
		if got := stackstest.WorkspaceFileReaders(m, file); !reflect.DeepEqual(got, tasks) {
			t.Errorf("the tasks that read %s = %v, want %v", file, got, tasks)
		}
	}
}

// No lockfile check verifies the packages' bytes, so where packages come
// from is in the key of every task that uses the install: composer.json and
// composer.lock, and the repositories of the user's Composer configuration,
// whose digest leaves out only the credentials.
func TestARepositoryChangeReKeysTestRun(t *testing.T) {
	spectest.Proves(t, feature, "unlocked-sources-are-keyed", "a-repository-change-re-keys-test-run")
	m := stackstest.ReadManifest(t, "putnami.extension.json")
	if got := m.Environment.Sources["packagist"]; got.Verifies != extensionproto.SourceVerifiesNone {
		t.Errorf("packagist verifies %q, want %q", got.Verifies, extensionproto.SourceVerifiesNone)
	}
	if names := m.Environment.NamesOfClass(extensionproto.EnvironmentClassSource); len(names) > 0 {
		t.Errorf("the catalog classes %v source, out of the key, though no lockfile verifies the packages", names)
	}
	if got, _ := m.Environment.Class("COMPOSER_HOME"); got.Class != extensionproto.EnvironmentClassMachine {
		t.Errorf("COMPOSER_HOME is %q, want machine", got.Class)
	}
	var config *extensionproto.MachineFile
	for i := range m.Environment.MachineFiles {
		if m.Environment.MachineFiles[i].Path == "{env:COMPOSER_HOME}/config.json" {
			config = &m.Environment.MachineFiles[i]
		}
	}
	if config == nil {
		t.Fatal("the user's Composer configuration is not a machine file")
	}
	for _, exclude := range config.Exclude {
		for _, match := range exclude.Match {
			if match == "repositories" || strings.HasPrefix(match, "repositories/") || !strings.HasPrefix(match, "config/") {
				t.Errorf("the projection drops %s, which may name a repository", match)
			}
		}
	}
	readers := stackstest.WorkspaceFileReaders(m, "composer.json")
	if !slices.Contains(readers, "test-run") || !slices.Contains(readers, "lint-run") {
		t.Errorf("the tasks that read the stack root's composer.json = %v, want lint-run and test-run", readers)
	}
}

// The environment the official php and composer images set reaches a run
// unrefused: Composer's home is a machine value, its superuser switch a
// location, and the build and release variables of the image, which PHP does
// not read at run time, are not cataloged.
func TestAnOfficialPHPImageEnvironmentIsNotRefused(t *testing.T) {
	spectest.Proves(t, feature, "inherited-settings-are-refused", "an-official-php-image-environment-is-not-refused")
	stackstest.CheckImageEnvironment(t, "putnami.extension.json", map[string]string{
		"COMPOSER_HOME":            extensionproto.EnvironmentClassMachine,
		"COMPOSER_ALLOW_SUPERUSER": extensionproto.EnvironmentClassLocation,
		"PHP_INI_DIR":              "",
		"PHPIZE_DEPS":              "",
		"PHP_CFLAGS":               "",
		"PHP_CPPFLAGS":             "",
		"PHP_LDFLAGS":              "",
		"PHP_VERSION":              "",
		"GPG_KEYS":                 "",
		"COMPOSER_VERSION":         "",
	})
}

// Hosted CI exports APP_ENV=test, the value PHPUnit runs Symfony's tests
// with: test-run, the one task that reads APP_ENV, runs with it when the
// workspace configures none, so an inherited APP_ENV=test passes and any
// other inherited value differs from the value test-run runs with.
func TestTheHostedCIAppEnvIsNotRefusedForTestRun(t *testing.T) {
	spectest.Proves(t, "php/php-environment", "test-run-defaults-app-env-to-test", "the-hosted-ci-app-env-is-not-refused-for-test-run")
	spectest.Proves(t, "php/php-environment", "test-run-defaults-app-env-to-test", "an-inherited-app-env-of-prod-is-refused-for-test-run")
	m := stackstest.ReadManifest(t, "putnami.extension.json")
	appEnv, _ := m.Environment.Class("APP_ENV")
	if appEnv.Class != extensionproto.EnvironmentClassSetting || appEnv.File != "" || appEnv.Default != "test" {
		t.Errorf("APP_ENV = %+v, want a setting whose default is test", appEnv)
	}
	if got := stackstest.SettingReaders(m)["APP_ENV"]; !reflect.DeepEqual(got, []string{"test-run"}) {
		t.Errorf("the tasks that read APP_ENV = %v, want test-run alone", got)
	}
	if appEnv.Default == "prod" {
		t.Error("an inherited APP_ENV=prod would equal the value test-run runs with")
	}
}
