// Package repotest marks the tests of @putnami/cli that read this repository's
// own files: its manifests, decisions, templates, agent content, extension
// sources and contracts. The CLI's own suite keys only on the CLI's sources and
// fixtures, so such a test skips there; @putnami/cli-repository
// (tooling/cli-repository) runs it, keyed on the repository files it reads.
//
// A test that executes the TypeScript framework's sources, through an
// extension of the framework or a package a fixture links, marks itself with
// RequireFramework instead: @putnami/cli-repository-framework
// (tooling/cli-repository-framework) runs it, keyed on those sources, so an
// edit of the framework does not run the other marked tests.
//
// It is test-only: nothing here may be imported by a production (non-_test.go)
// file, which keeps "testing" out of the shipped CLI binary's dependency graph.
package repotest

import (
	"os"
	"testing"
)

// Env names the suite that runs the marked tests: Repository when
// @putnami/cli-repository runs them, Framework when
// @putnami/cli-repository-framework does.
const Env = "PUTNAMI_CLI_REPOSITORY_TESTS"

// Repository is the value of Env under @putnami/cli-repository.
const Repository = "1"

// Framework is the value of Env under @putnami/cli-repository-framework.
const Framework = "framework"

// SharedGoCacheEnv and SharedArtifactDirEnv name the Go cache root (its build
// and mod directories) and the artifact store the runner of the marked tests
// shares with the tests it runs: the machine's own, which the run that starts
// the suite fills too. The end-to-end tests give each run a Putnami home of
// its own, and a home places the Go caches and the artifact store that holds
// the extension runtimes a run prepares; with these set, their runs read and
// fill the machine's instead, so a package the gate compiled and a runtime it
// prepared are reused rather than built again under each home. Both are
// content-addressed and safe under concurrent use: the go command locks its
// caches, and the artifact store publishes an entry by an atomic rename under
// its own lock and never rewrites one. Unset, each home keeps its own.
const (
	SharedGoCacheEnv     = "PUTNAMI_CLI_REPOSITORY_GO_CACHE"
	SharedArtifactDirEnv = "PUTNAMI_CLI_REPOSITORY_ARTIFACTS"
)

// Call is the statement that marks a test; @putnami/cli-repository finds the
// marked tests by it, so it is the first statement of the test function.
const Call = "repotest.Require"

// FrameworkCall is the statement that marks a test that executes the
// TypeScript framework's sources; @putnami/cli-repository-framework finds them
// by it, and it too is the first statement of the test function.
const FrameworkCall = "repotest.RequireFramework"

// Require skips t unless @putnami/cli-repository runs it. Call it first, before
// spectest.Proves or anything that reads the repository: a skipped test then
// reports no proof and reads nothing the CLI's suite does not key on.
func Require(t testing.TB) {
	t.Helper()
	if os.Getenv(Env) != Repository {
		t.Skip("reads this repository's files: @putnami/cli-repository runs it")
	}
	UnsetInjectedGoSettings()
}

// RequireFramework skips t unless @putnami/cli-repository-framework runs it.
// Call it first, as Require.
func RequireFramework(t testing.TB) {
	t.Helper()
	if os.Getenv(Env) != Framework {
		t.Skip("executes the TypeScript framework's sources: @putnami/cli-repository-framework runs it")
	}
	UnsetInjectedGoSettings()
}

// injectedGoSettings are the Go settings a test process holds that a user's
// shell does not: those the Go extension sets on it (the module routing of
// registries.go, the offline GOFLAGS of a hosted run, the go.work it names,
// CGO_ENABLED under --race), those the go command hands the programs it
// starts (go test and go tool set the toolchain and target it resolved: AR,
// CC, CXX, GCCGO, GOOS, GOARCH, the architecture levels and the cgo flags),
// and the GORACE fixtureproc.QuietRaceExit sets. They are the settings the Go
// extension's catalog names, and a CLI a test runs refuses a Go setting it
// inherits that contradicts the workspace configuration.
var injectedGoSettings = []string{
	"GOPROXY", "GOPRIVATE", "GONOPROXY", "GONOSUMDB", "GOSUMDB", "GOWORK",
	"GOOS", "GOARCH", "CGO_ENABLED",
	"GOFLAGS", "GOEXPERIMENT", "GOFIPS140", "GO111MODULE", "GO386", "GOAMD64", "GOARM", "GOARM64",
	"GOMIPS", "GOMIPS64", "GOPPC64", "GORISCV64", "GOWASM", "GO_EXTLINK_ENABLED", "GODEBUG",
	"GORACE", "GOTRACEBACK", "GOINSECURE", "GOVCS", "GCCGO", "CC", "CXX", "FC", "AR", "PKG_CONFIG",
	"CGO_CFLAGS", "CGO_CPPFLAGS", "CGO_CXXFLAGS", "CGO_FFLAGS", "CGO_LDFLAGS",
	"CGO_CFLAGS_ALLOW", "CGO_CFLAGS_DISALLOW", "CGO_CPPFLAGS_ALLOW", "CGO_CPPFLAGS_DISALLOW",
	"CGO_CXXFLAGS_ALLOW", "CGO_CXXFLAGS_DISALLOW", "CGO_FFLAGS_ALLOW", "CGO_FFLAGS_DISALLOW",
	"CGO_LDFLAGS_ALLOW", "CGO_LDFLAGS_DISALLOW",
}

// UnsetInjectedGoSettings removes injectedGoSettings from the test process,
// so a CLI a marked test runs, in process or as a child, starts from the
// environment of a user's shell.
func UnsetInjectedGoSettings() {
	for _, name := range injectedGoSettings {
		_ = os.Unsetenv(name)
	}
}

// Reads fails t unless @putnami/cli-repository runs it. Every helper that
// finds this repository's root calls it first, so a test that reaches the
// repository without starting with Require fails in the CLI's suite, whose
// key does not hold the files it would read, instead of passing on them. It
// fails under @putnami/cli-repository-framework too, whose key holds the
// framework's trees and the extensions its tests load, not this repository's
// manifests and decisions.
func Reads(t testing.TB) {
	t.Helper()
	if os.Getenv(Env) != Repository {
		t.Fatalf("this test reads this repository's files, which the CLI's suite does not key on: " +
			"make repotest.Require(t) the first statement of the test function, so @putnami/cli-repository runs it")
	}
}
