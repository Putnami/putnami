package rust

import (
	"reflect"
	"testing"

	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/stacks/stackstest"
)

// environmentInventory is every variable and machine file Cargo, rustc and the tools they start read,
// with its class, the native file and entry of each setting, the evidence of
// each source and location, the fixed values, the programs found on PATH and
// the lockfiles of each ecosystem.
var environmentInventory = &extensionproto.EnvironmentCatalog{
	Variables: map[string]extensionproto.EnvironmentVariable{
		"RUSTFLAGS":                              stackstest.Setting(".cargo/config.toml", "build.rustflags"),
		"CARGO_ENCODED_RUSTFLAGS":                stackstest.Setting(".cargo/config.toml", "build.rustflags"),
		"CARGO_BUILD_RUSTFLAGS":                  stackstest.Setting(".cargo/config.toml", "build.rustflags"),
		"RUSTDOCFLAGS":                           stackstest.Setting(".cargo/config.toml", "build.rustdocflags"),
		"CARGO_ENCODED_RUSTDOCFLAGS":             stackstest.Setting(".cargo/config.toml", "build.rustdocflags"),
		"CARGO_BUILD_RUSTDOCFLAGS":               stackstest.Setting(".cargo/config.toml", "build.rustdocflags"),
		"RUSTC":                                  stackstest.Setting(".cargo/config.toml", "build.rustc"),
		"CARGO_BUILD_RUSTC":                      stackstest.Setting(".cargo/config.toml", "build.rustc"),
		"RUSTC_WRAPPER":                          stackstest.Setting(".cargo/config.toml", "build.rustc-wrapper"),
		"CARGO_BUILD_RUSTC_WRAPPER":              stackstest.Setting(".cargo/config.toml", "build.rustc-wrapper"),
		"RUSTC_WORKSPACE_WRAPPER":                stackstest.Setting(".cargo/config.toml", "build.rustc-workspace-wrapper"),
		"CARGO_BUILD_RUSTC_WORKSPACE_WRAPPER":    stackstest.Setting(".cargo/config.toml", "build.rustc-workspace-wrapper"),
		"RUSTDOC":                                stackstest.Setting(".cargo/config.toml", "build.rustdoc"),
		"CARGO_BUILD_RUSTDOC":                    stackstest.Setting(".cargo/config.toml", "build.rustdoc"),
		"CARGO_BUILD_TARGET":                     stackstest.Setting(".cargo/config.toml", "build.target"),
		"CARGO_INCREMENTAL":                      stackstest.Setting(".cargo/config.toml", "build.incremental"),
		"CARGO_BUILD_INCREMENTAL":                stackstest.Setting(".cargo/config.toml", "build.incremental"),
		"CARGO_NET_OFFLINE":                      stackstest.Setting(".cargo/config.toml", "net.offline"),
		"CARGO_TARGET_*_RUSTFLAGS":               stackstest.Setting(".cargo/config.toml", "target.<triple>.rustflags"),
		"CARGO_TARGET_*_LINKER":                  stackstest.Setting(".cargo/config.toml", "target.<triple>.linker"),
		"CARGO_TARGET_*_RUNNER":                  stackstest.Setting(".cargo/config.toml", "target.<triple>.runner"),
		"CARGO_PROFILE_*":                        stackstest.Setting(".cargo/config.toml", "profile.<name>.<key>"),
		"CARGO_UNSTABLE_*":                       stackstest.Setting(".cargo/config.toml", "unstable.<flag>"),
		"CC":                                     stackstest.Setting(".cargo/config.toml", "env.CC"),
		"CXX":                                    stackstest.Setting(".cargo/config.toml", "env.CXX"),
		"AR":                                     stackstest.Setting(".cargo/config.toml", "env.AR"),
		"CFLAGS":                                 stackstest.Setting(".cargo/config.toml", "env.CFLAGS"),
		"CXXFLAGS":                               stackstest.Setting(".cargo/config.toml", "env.CXXFLAGS"),
		"LDFLAGS":                                stackstest.Setting(".cargo/config.toml", "env.LDFLAGS"),
		"TARGET_CC":                              stackstest.Setting(".cargo/config.toml", "env.TARGET_CC"),
		"TARGET_CXX":                             stackstest.Setting(".cargo/config.toml", "env.TARGET_CXX"),
		"TARGET_AR":                              stackstest.Setting(".cargo/config.toml", "env.TARGET_AR"),
		"TARGET_CFLAGS":                          stackstest.Setting(".cargo/config.toml", "env.TARGET_CFLAGS"),
		"TARGET_CXXFLAGS":                        stackstest.Setting(".cargo/config.toml", "env.TARGET_CXXFLAGS"),
		"HOST_CC":                                stackstest.Setting(".cargo/config.toml", "env.HOST_CC"),
		"HOST_CXX":                               stackstest.Setting(".cargo/config.toml", "env.HOST_CXX"),
		"HOST_CFLAGS":                            stackstest.Setting(".cargo/config.toml", "env.HOST_CFLAGS"),
		"HOST_CXXFLAGS":                          stackstest.Setting(".cargo/config.toml", "env.HOST_CXXFLAGS"),
		"CRATE_CC_NO_DEFAULTS":                   stackstest.Setting(".cargo/config.toml", "env.CRATE_CC_NO_DEFAULTS"),
		"CC_*":                                   stackstest.Setting(".cargo/config.toml", "env.CC_<target>"),
		"CXX_*":                                  stackstest.Setting(".cargo/config.toml", "env.CXX_<target>"),
		"AR_*":                                   stackstest.Setting(".cargo/config.toml", "env.AR_<target>"),
		"CFLAGS_*":                               stackstest.Setting(".cargo/config.toml", "env.CFLAGS_<target>"),
		"CXXFLAGS_*":                             stackstest.Setting(".cargo/config.toml", "env.CXXFLAGS_<target>"),
		"NEXTEST_RETRIES":                        stackstest.Setting(".config/nextest.toml", "profile.ci.retries"),
		"CLIPPY_CONF_DIR":                        stackstest.Setting("clippy.toml", "the directory that holds clippy.toml"),
		"RUST_BACKTRACE":                         stackstest.Setting("", ""),
		"RUST_LOG":                               stackstest.Setting("", ""),
		"RUST_MIN_STACK":                         stackstest.Setting("", ""),
		"CARGO_HOME":                             stackstest.Machine,
		"RUSTUP_HOME":                            stackstest.Machine,
		"RUSTUP_TOOLCHAIN":                       stackstest.Machine,
		"ASDF_*_VERSION":                         stackstest.Machine,
		"ASDF_DATA_DIR":                          stackstest.Machine,
		"ASDF_DIR":                               stackstest.Machine,
		"MISE_*":                                 stackstest.Machine,
		"DOCKER_HOST":                            stackstest.Machine,
		"DOCKER_CONTEXT":                         stackstest.Machine,
		"DOCKER_CERT_PATH":                       stackstest.Machine,
		"DOCKER_TLS_VERIFY":                      stackstest.Machine,
		"LLVM_COV":                               stackstest.Machine,
		"LLVM_PROFDATA":                          stackstest.Machine,
		"SDKROOT":                                stackstest.Machine,
		"MACOSX_DEPLOYMENT_TARGET":               stackstest.Machine,
		"DEVELOPER_DIR":                          stackstest.Machine,
		"PKG_CONFIG_PATH":                        stackstest.Machine,
		"PKG_CONFIG_LIBDIR":                      stackstest.Machine,
		"PKG_CONFIG_SYSROOT_DIR":                 stackstest.Machine,
		"LIBRARY_PATH":                           stackstest.Machine,
		"CPATH":                                  stackstest.Machine,
		"LD_LIBRARY_PATH":                        stackstest.Machine,
		"DYLD_LIBRARY_PATH":                      stackstest.Machine,
		"OPENSSL_DIR":                            stackstest.Machine,
		"OPENSSL_LIB_DIR":                        stackstest.Machine,
		"OPENSSL_INCLUDE_DIR":                    stackstest.Machine,
		"OPENSSL_STATIC":                         stackstest.Machine,
		"PROTOC":                                 stackstest.Machine,
		"CARGO_BUILD_JOBS":                       stackstest.Location("A CPU budget the stack core sets: it changes timing only."),
		"NEXTEST_TEST_THREADS":                   stackstest.Location("A CPU budget the stack core sets: it changes timing only."),
		"RUST_TEST_THREADS":                      stackstest.Location("A CPU budget the stack core sets: it changes timing only."),
		"NEXTEST_PROFILE":                        stackstest.Location("The test step passes --profile ci, which wins over the variable."),
		"NEXTEST_HIDE_PROGRESS_BAR":              stackstest.Location("Terminal output only; the extension reads the JUnit report."),
		"CARGO_TERM_*":                           stackstest.Location("Terminal output only; the extension reads files, not the terminal."),
		"CARGO_REGISTRIES_*_INDEX":               stackstest.Source("Cargo.lock records the SHA-256 of every registry crate and the commit of every git dependency, and every cargo step passes --locked."),
		"CARGO_REGISTRIES_*_PROTOCOL":            stackstest.Source("Cargo.lock records the SHA-256 of every registry crate and the commit of every git dependency, and every cargo step passes --locked."),
		"CARGO_REGISTRY_DEFAULT":                 stackstest.Source("Cargo.lock records the SHA-256 of every registry crate and the commit of every git dependency, and every cargo step passes --locked."),
		"CARGO_SOURCE_*":                         stackstest.Source("Cargo.lock records the SHA-256 of every registry crate and the commit of every git dependency, and every cargo step passes --locked."),
		"CARGO_HTTP_*":                           stackstest.Source("Cargo.lock records the SHA-256 of every registry crate and the commit of every git dependency, and every cargo step passes --locked."),
		"CARGO_NET_RETRY":                        stackstest.Source("Cargo.lock records the SHA-256 of every registry crate and the commit of every git dependency, and every cargo step passes --locked."),
		"CARGO_NET_GIT_FETCH_WITH_CLI":           stackstest.Source("Cargo.lock records the SHA-256 of every registry crate and the commit of every git dependency, and every cargo step passes --locked."),
		"GIT_SSH_COMMAND":                        stackstest.Source("Cargo.lock records the SHA-256 of every registry crate and the commit of every git dependency, and every cargo step passes --locked."),
		"CARGO_REGISTRY_TOKEN":                   stackstest.Credential,
		"CARGO_REGISTRIES_*_TOKEN":               stackstest.Credential,
		"CARGO_REGISTRY_CREDENTIAL_PROVIDER":     stackstest.Credential,
		"CARGO_REGISTRIES_*_CREDENTIAL_PROVIDER": stackstest.Credential,
		"SSH_AUTH_SOCK":                          stackstest.Credential,
		"GIT_ASKPASS":                            stackstest.Credential,
		"DOCKER_CONFIG":                          stackstest.Credential,
	},
	MachineFiles: []extensionproto.MachineFile{
		{Path: "{env:CARGO_HOME}/config.toml", Default: "{home}/.cargo/config.toml", Exclude: []extensionproto.MachineFileExclude{{Kind: "toml", Match: []string{"registry/token", "registries/*/token", "registry/credential-provider", "registries/*/credential-provider", "registry/global-credential-providers", "http/proxy"}}}},
		{Path: "{env:CARGO_HOME}/config", Default: "{home}/.cargo/config", Exclude: []extensionproto.MachineFileExclude{{Kind: "toml", Match: []string{"registry/token", "registries/*/token", "registry/credential-provider", "registries/*/credential-provider", "registry/global-credential-providers", "http/proxy"}}}},
		{Path: "{ancestors}/.cargo/config.toml", Exclude: []extensionproto.MachineFileExclude{{Kind: "toml", Match: []string{"registry/token", "registries/*/token", "registry/credential-provider", "registries/*/credential-provider", "registry/global-credential-providers", "http/proxy"}}}},
		{Path: "{ancestors}/.cargo/config", Exclude: []extensionproto.MachineFileExclude{{Kind: "toml", Match: []string{"registry/token", "registries/*/token", "registry/credential-provider", "registries/*/credential-provider", "registry/global-credential-providers", "http/proxy"}}}},
		{Path: "{env:RUSTUP_HOME}/settings.toml", Default: "{home}/.rustup/settings.toml"},
		{Path: "{ancestors}/rust-toolchain.toml"},
		{Path: "{ancestors}/rust-toolchain"},
		{Path: "{ancestors}/rustfmt.toml"},
		{Path: "{ancestors}/.rustfmt.toml"},
		{Path: "{home}/.rustfmt.toml"},
		{Path: "{home}/rustfmt.toml"},
		{Path: "{xdgConfig}/rustfmt/rustfmt.toml"},
		{Path: "{xdgConfig}/rustfmt/.rustfmt.toml"},
		{Path: "{ancestors}/clippy.toml"},
		{Path: "{ancestors}/.clippy.toml"},
		{Path: "{home}/.tool-versions"},
		{Path: "{ancestors}/.tool-versions"},
	},
	PathTools: []string{"cargo", "rustc", "rustup", "rustfmt", "cargo-clippy", "clippy-driver", "cargo-nextest", "cargo-llvm-cov", "cc", "c++", "gcc", "g++", "clang", "clang++", "ld", "make", "cmake", "pkg-config", "protoc", "docker"},
	Sources: map[string]extensionproto.EnvironmentSource{
		"cargo": {Lockfiles: []string{"Cargo.lock"}, Verifies: "bytes"},
	},
}

// setByExtension are the names the extension sets on the processes it
// starts; none is a setting, a source or a credential.
var setByExtension = []string{"CARGO_TARGET_DIR", "CARGO_BUILD_TARGET_DIR", "RUSTUP_HOME", "RUSTUP_TOOLCHAIN", "PUTNAMI_RUST_EXECUTABLE", "LC_ALL", "PORT"}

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
		"RUST_BACKTRACE": {"test-run"},
		"RUST_LOG":       {"test-run"},
		"RUST_MIN_STACK": {"test-run"},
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
		".cargo/config.toml":   {"build-run", "lint-run", "package-compile", "test-run"},
		".cargo/config":        {"build-run", "lint-run", "package-compile", "test-run"},
		".config/nextest.toml": {"test-run"},
	} {
		if got := stackstest.WorkspaceFileReaders(m, file); !reflect.DeepEqual(got, tasks) {
			t.Errorf("the tasks that read %s = %v, want %v", file, got, tasks)
		}
	}
}

// The CLI refuses an inherited setting with the native file and entry its
// catalog names: an inherited RUSTFLAGS or CARGO_PROFILE_* names the
// .cargo/config.toml entry to write, and a machine value passes.
func TestAnInheritedRustflagsNamesCargoConfig(t *testing.T) {
	spectest.Proves(t, feature, "inherited-settings-are-refused", "an-inherited-rustflags-names-cargo-config")
	catalog := stackstest.ReadManifest(t, "putnami.extension.json").Environment
	for name, entry := range map[string]string{
		"RUSTFLAGS":                 "build.rustflags",
		"CARGO_PROFILE_RELEASE_LTO": "profile.<name>.<key>",
		"CARGO_TARGET_X86_64_UNKNOWN_LINUX_GNU_LINKER": "target.<triple>.linker",
		"CC": "env.CC",
	} {
		got, _ := catalog.Class(name)
		if got.Class != extensionproto.EnvironmentClassSetting || got.File != ".cargo/config.toml" || got.Entry != entry {
			t.Errorf("%s = %+v, want a setting at .cargo/config.toml %s", name, got, entry)
		}
	}
	if got, _ := catalog.Class("CARGO_HOME"); got.Class != extensionproto.EnvironmentClassMachine {
		t.Errorf("CARGO_HOME is %q, want machine: it passes, never refused", got.Class)
	}
}

// The environment the official rust image sets reaches a run unrefused: the
// homes of Cargo and rustup are machine values in the key, and the release
// variable no tool reads is not cataloged.
func TestAnOfficialRustImageEnvironmentIsNotRefused(t *testing.T) {
	spectest.Proves(t, feature, "inherited-settings-are-refused", "an-official-rust-image-environment-is-not-refused")
	stackstest.CheckImageEnvironment(t, "putnami.extension.json", map[string]string{
		"RUSTUP_HOME":  extensionproto.EnvironmentClassMachine,
		"CARGO_HOME":   extensionproto.EnvironmentClassMachine,
		"RUST_VERSION": "",
	})
}
