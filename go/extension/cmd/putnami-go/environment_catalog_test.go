package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"go.putnami.dev/go/extension/internal/toolchain"
	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
)

// The classes of the inventory: the catalog's, and the names the extension
// sets itself on the go commands it runs, which the catalog leaves out so that
// an inherited value never reaches a cached task.
const (
	classSetting    = proto.EnvironmentClassSetting
	classMachine    = proto.EnvironmentClassMachine
	classSource     = proto.EnvironmentClassSource
	classLocation   = proto.EnvironmentClassLocation
	classCredential = proto.EnvironmentClassCredential
	setByTheExt     = "set by the extension"
)

const (
	lockfileEvidence = "go.sum verifies every module zip and go.mod a direct VCS fetch produces."
	gcEvidence       = "Garbage collector tuning: it changes memory use and timing only."
)

// goEnvironmentName is one name of the inventory: its class, and the native
// file, entry and evidence the catalog gives it.
type goEnvironmentName struct {
	name, class, file, entry, evidence string
}

// goEnvironmentInventory is every environment name the Go tools read, with
// the class the catalog of putnami.extension.json gives it, or the class
// setByTheExt for the names the extension sets itself.
var goEnvironmentInventory = []goEnvironmentName{
	{name: "GOFLAGS", class: classSetting},
	{name: "GOEXPERIMENT", class: classSetting},
	{name: "GOFIPS140", class: classSetting},
	{name: "GO111MODULE", class: classSetting},
	{name: "GO386", class: classSetting},
	{name: "GOAMD64", class: classSetting},
	{name: "GOARM", class: classSetting},
	{name: "GOARM64", class: classSetting},
	{name: "GOMIPS", class: classSetting},
	{name: "GOMIPS64", class: classSetting},
	{name: "GOPPC64", class: classSetting},
	{name: "GORISCV64", class: classSetting},
	{name: "GOWASM", class: classSetting},
	{name: "GO_EXTLINK_ENABLED", class: classSetting},
	{name: "GODEBUG", class: classSetting},
	{name: "GORACE", class: classSetting},
	{name: "GOTRACEBACK", class: classSetting},
	{name: "GOINSECURE", class: classSetting},
	{name: "GOVCS", class: classSetting},
	{name: "GCCGO", class: classSetting},
	{name: "CC", class: classSetting},
	{name: "CXX", class: classSetting},
	{name: "FC", class: classSetting},
	{name: "AR", class: classSetting},
	{name: "PKG_CONFIG", class: classSetting},
	{name: "CGO_CFLAGS", class: classSetting},
	{name: "CGO_CPPFLAGS", class: classSetting},
	{name: "CGO_CXXFLAGS", class: classSetting},
	{name: "CGO_FFLAGS", class: classSetting},
	{name: "CGO_LDFLAGS", class: classSetting},
	{name: "CGO_CFLAGS_ALLOW", class: classSetting},
	{name: "CGO_CFLAGS_DISALLOW", class: classSetting},
	{name: "CGO_CPPFLAGS_ALLOW", class: classSetting},
	{name: "CGO_CPPFLAGS_DISALLOW", class: classSetting},
	{name: "CGO_CXXFLAGS_ALLOW", class: classSetting},
	{name: "CGO_CXXFLAGS_DISALLOW", class: classSetting},
	{name: "CGO_FFLAGS_ALLOW", class: classSetting},
	{name: "CGO_FFLAGS_DISALLOW", class: classSetting},
	{name: "CGO_LDFLAGS_ALLOW", class: classSetting},
	{name: "CGO_LDFLAGS_DISALLOW", class: classSetting},
	{name: "GOOS", class: classSetting, file: "putnami.json", entry: "options[\"@putnami/go\"].platforms"},
	{name: "GOARCH", class: classSetting, file: "putnami.json", entry: "options[\"@putnami/go\"].platforms"},
	{name: "CGO_ENABLED", class: classSetting, file: "putnami.json", entry: "options[\"@putnami/go\"].cgo"},
	{name: "GOPROXY", class: classSetting, file: "putnami.workspace.json", entry: "registries.go.proxy"},
	{name: "GOPRIVATE", class: classSetting, file: "putnami.workspace.json", entry: "registries.go.private"},
	{name: "GONOPROXY", class: classSetting, file: "putnami.workspace.json", entry: "registries.go.private"},
	{name: "GONOSUMDB", class: classSetting, file: "putnami.workspace.json", entry: "registries.go.private"},
	{name: "GOSUMDB", class: classSetting, file: "putnami.workspace.json", entry: "registries.go.sumdb"},
	{name: "GOROOT", class: classMachine},
	{name: "PKG_CONFIG_PATH", class: classMachine},
	{name: "PKG_CONFIG_LIBDIR", class: classMachine},
	{name: "PKG_CONFIG_SYSROOT_DIR", class: classMachine},
	{name: "CPATH", class: classMachine},
	{name: "C_INCLUDE_PATH", class: classMachine},
	{name: "CPLUS_INCLUDE_PATH", class: classMachine},
	{name: "LIBRARY_PATH", class: classMachine},
	{name: "LD_LIBRARY_PATH", class: classMachine},
	{name: "DYLD_LIBRARY_PATH", class: classMachine},
	{name: "DYLD_FALLBACK_LIBRARY_PATH", class: classMachine},
	{name: "SDKROOT", class: classMachine},
	{name: "MACOSX_DEPLOYMENT_TARGET", class: classMachine},
	{name: "DEVELOPER_DIR", class: classMachine},
	{name: "GIT_CONFIG_GLOBAL", class: classMachine},
	{name: "GIT_CONFIG_NOSYSTEM", class: classMachine},
	{name: "GIT_CONFIG_SYSTEM", class: classMachine},
	{name: "DOCKER_HOST", class: classMachine},
	{name: "DOCKER_CONTEXT", class: classMachine},
	{name: "DOCKER_CERT_PATH", class: classMachine},
	{name: "DOCKER_TLS_VERIFY", class: classMachine},
	{name: "TESTCONTAINERS_*", class: classMachine},
	{name: "GOPATH", class: classLocation, evidence: "The extension sets GOMODCACHE and GOCACHE; GOPATH only locates the bin directory of go install, which no cached task runs."},
	{name: "GOBIN", class: classLocation, evidence: "Only go install writes there, and no cached task runs go install."},
	{name: "GOTMPDIR", class: classLocation, evidence: "Holds the temporary files of one go command, removed when it exits."},
	{name: "GOCOVERDIR", class: classLocation, evidence: "A binary built with -cover writes its counters there; the extension reads coverage from -coverprofile only."},
	{name: "GOMAXPROCS", class: classLocation, evidence: "A CPU budget: it changes timing, not what the tools produce."},
	{name: "GOGC", class: classLocation, evidence: gcEvidence},
	{name: "GOMEMLIMIT", class: classLocation, evidence: gcEvidence},
	{name: "GOLANGCI_LINT_CACHE", class: classLocation, evidence: "golangci-lint's cache is keyed by file content and configuration."},
	{name: "STATICCHECK_CACHE", class: classLocation, evidence: "staticcheck's cache is keyed by file content and configuration."},
	{name: "GL_DEBUG", class: classLocation, evidence: "golangci-lint debug logging goes to stderr; the report the extension reads is unchanged."},
	{name: "GIT_ALLOW_PROTOCOL", class: classSource, evidence: lockfileEvidence},
	{name: "GIT_SSH", class: classSource, evidence: lockfileEvidence},
	{name: "GIT_SSH_COMMAND", class: classSource, evidence: lockfileEvidence},
	{name: "GOAUTH", class: classCredential},
	{name: "SSH_AUTH_SOCK", class: classCredential},
	{name: "GIT_ASKPASS", class: classCredential},
	{name: "SSH_ASKPASS", class: classCredential},
	{name: "NETRC", class: classCredential},
	{name: "DOCKER_CONFIG", class: classCredential},
	{name: "GOCACHE", class: setByTheExt},
	{name: "GOWORK", class: setByTheExt},
	{name: "GOMODCACHE", class: setByTheExt},
	{name: "GOCACHEPROG", class: setByTheExt},
	{name: "PATH", class: setByTheExt},
	{name: "APP_ENV", class: setByTheExt},
	{name: "FORCE_COLOR", class: setByTheExt},
	{name: "PUTNAMI_DESCRIBE", class: setByTheExt},
	{name: "PUTNAMI_DESCRIBE_OUT", class: setByTheExt},
	{name: "PORT", class: setByTheExt},
	{name: "GRPC_PORT", class: setByTheExt},
	{name: "PUTNAMI_TEST_DB_MODE", class: setByTheExt},
	{name: "DATABASE_TEST_BINDINGS", class: setByTheExt},
}

// goFixedValues are the values the CLI sets on every cached Go task: GOENV=off
// keeps go from reading the file `go env -w` writes, and GOTOOLCHAIN=local
// keeps it on the locked toolchain.
var goFixedValues = map[string]string{"GOENV": "off", "GOTOOLCHAIN": "local"}

// goPathTools are the programs the Go tools find on PATH: the C, C++ and
// Fortran compilers cgo defaults to, pkg-config and ar for cgo, and git, which
// -buildvcs stamping runs.
var goPathTools = []string{"cc", "c++", "gcc", "g++", "clang", "clang++", "gfortran", "pkg-config", "ar", "git"}

// gitCredentials are the parts of a git configuration file left out of its
// digest.
var gitCredentials = []proto.MachineFileExclude{{Kind: proto.MachineFileExcludeINI, Match: []string{"credential*", "http*extraheader", "url*"}}}

// goMachineFiles are the files outside the workspace the Go tools read that no
// switch neutralizes: a go.work or a staticcheck.conf above the workspace, and
// the git files that decide vcs.modified of -buildvcs.
var goMachineFiles = []proto.MachineFile{
	{Path: "{ancestors}/go.work"},
	{Path: "{ancestors}/staticcheck.conf"},
	{Path: "{env:GIT_CONFIG_GLOBAL}", Default: "{home}/.gitconfig", Exclude: gitCredentials},
	{Path: "{xdgConfig}/git/config", Exclude: gitCredentials},
	{Path: "{xdgConfig}/git/attributes"},
	{Path: "{xdgConfig}/git/ignore"},
	{Path: "{env:GIT_CONFIG_SYSTEM}", Default: "/etc/gitconfig", Exclude: gitCredentials},
}

func TestTheEnvironmentCatalogMatchesTheInventory(t *testing.T) {
	spectest.Proves(t, "go/go-environment", "environment-catalog", "the-catalog-matches-the-inventory")
	catalog := loadExtensionManifest(t).Environment
	if catalog == nil {
		t.Fatal("the manifest declares no environment catalog")
	}
	want := map[string]proto.EnvironmentVariable{}
	for _, entry := range goEnvironmentInventory {
		if _, dup := want[entry.name]; dup {
			t.Errorf("the inventory names %s twice", entry.name)
		}
		if entry.class == setByTheExt {
			if variable, cataloged := catalog.Class(entry.name); cataloged {
				t.Errorf("%s is set by the extension, and the catalog classes it %s", entry.name, variable.Class)
			}
			continue
		}
		want[entry.name] = proto.EnvironmentVariable{Class: entry.class, File: entry.file, Entry: entry.entry, Evidence: entry.evidence}
	}
	if !maps.Equal(catalog.Variables, want) {
		for _, name := range slices.Sorted(maps.Keys(want)) {
			if got, ok := catalog.Variables[name]; !ok || got != want[name] {
				t.Errorf("catalog %s = %+v (present %t), want %+v", name, got, ok, want[name])
			}
		}
		for _, name := range slices.Sorted(maps.Keys(catalog.Variables)) {
			if _, ok := want[name]; !ok {
				t.Errorf("the catalog classes %s, which the inventory does not name", name)
			}
		}
	}
	if !maps.Equal(catalog.Fixed, goFixedValues) {
		t.Errorf("fixed = %v, want %v", catalog.Fixed, goFixedValues)
	}
	if !slices.Equal(catalog.PathTools, goPathTools) {
		t.Errorf("pathTools = %v, want %v", catalog.PathTools, goPathTools)
	}
	if !slices.EqualFunc(catalog.MachineFiles, goMachineFiles, machineFileEqual) {
		t.Errorf("machineFiles = %+v, want %+v", catalog.MachineFiles, goMachineFiles)
	}
	if len(catalog.CredentialLocations) != 0 {
		t.Errorf("credentialLocations = %v, want none: no Go tool reads a credential file the CLI does not empty", catalog.CredentialLocations)
	}
	wantSources := map[string]proto.EnvironmentSource{"go": {Lockfiles: []string{"go.sum"}, Verifies: proto.SourceVerifiesBytes}}
	if !maps.EqualFunc(catalog.Sources, wantSources, func(a, b proto.EnvironmentSource) bool {
		return a.Verifies == b.Verifies && slices.Equal(a.Lockfiles, b.Lockfiles)
	}) {
		t.Errorf("sources = %+v, want %+v", catalog.Sources, wantSources)
	}
}

func machineFileEqual(a, b proto.MachineFile) bool {
	return a.Path == b.Path && a.Default == b.Default && slices.EqualFunc(a.Exclude, b.Exclude, func(x, y proto.MachineFileExclude) bool {
		return x.Kind == y.Kind && slices.Equal(x.Match, y.Match)
	})
}

// The CLI refuses an inherited setting that contradicts the configured one
// and names the native file and entry of a setting that has one; it never
// refuses a machine variable. The catalog gives it what to name: GOPROXY is
// registries.go.proxy in putnami.workspace.json, GOFLAGS is configurable in
// options["@putnami/go"].environment, and PKG_CONFIG_PATH is a machine
// variable.
func TestTheCatalogNamesTheLineToWriteForAnInheritedGoSetting(t *testing.T) {
	spectest.Proves(t, "go/go-environment", "inherited-go-settings-are-refused", "an-inherited-goproxy-names-registries-go-proxy")
	catalog := loadExtensionManifest(t).Environment
	if v, _ := catalog.Class("GOPROXY"); v.Class != classSetting || v.File != "putnami.workspace.json" || v.Entry != "registries.go.proxy" {
		t.Errorf("GOPROXY = %+v, want a setting of registries.go.proxy in putnami.workspace.json", v)
	}
	if !catalog.ConfigurableSetting("GOFLAGS") {
		t.Error("GOFLAGS is not a setting options[\"@putnami/go\"].environment holds")
	}
	if v, _ := catalog.Class("PKG_CONFIG_PATH"); v.Class != classMachine {
		t.Errorf("PKG_CONFIG_PATH = %+v, want a machine variable, which is never refused", v)
	}
}

// GOWORK is the extension's own: the catalog leaves it out and no task keys it,
// so an inherited value moves no key, and every go command that builds or
// tests names the go.work at or above its project, whatever the inherited
// value says.
func TestAnInheritedGOWORKMovesNoKeyAndReachesNoGoCommand(t *testing.T) {
	spectest.Proves(t, "go/go-environment", "environment-catalog", "the-catalog-matches-the-inventory")
	m := loadExtensionManifest(t)
	if variable, cataloged := m.Environment.Class("GOWORK"); cataloged {
		t.Errorf("the catalog classes GOWORK %s; the extension sets it", variable.Class)
	}
	for _, name := range sortedTaskNames(m) {
		if _, ok := m.Tasks[name].Inputs["GOWORK"]; ok {
			t.Errorf("task %s keys GOWORK", name)
		}
	}
	root := t.TempDir()
	project := filepath.Join(root, "app")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.work"), []byte("go 1.26\n\nuse ./app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "go.work")
	if resolved, err := filepath.EvalSymlinks(want); err == nil {
		want = resolved
	}
	for _, inherited := range []string{"", "off", "/elsewhere/go.work"} {
		env := []string{"PATH=/usr/bin", "GOWORK=" + inherited}
		for name, got := range map[string][]string{
			"build": toolchain.WorkspaceBuildEnv(env, project, ""),
			"test":  toolchain.WorkspaceTestEnv(env, project, ""),
		} {
			if value := toolchain.EnvLookup(got)("GOWORK"); value != want {
				t.Errorf("%s env with GOWORK=%q names %q, want the governing %q", name, inherited, value, want)
			}
		}
	}
}
