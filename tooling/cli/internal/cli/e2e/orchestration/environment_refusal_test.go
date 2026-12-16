package orchestration

import (
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// A shell GOFLAGS that contradicts the one the workspace configures stops
// `putnami build` before any task runs: the run exits non-zero and names the
// option to write instead, and keys no task, so it neither executes one
// unkeyed nor serves one from the cache.
func TestAnInheritedGoflagsStopsTheRunBeforeAnyTask(t *testing.T) {
	repotest.Require(t)
	proves := keepFragmentDir(t)
	clitest.RequireShell(t)
	tc := extensionCaseNamed(t, "go")
	tc.provisioned = nil
	root := prepareExtensionCase(t, t.TempDir(), tc)
	t.Setenv("GOFLAGS", "-tags=x")
	// A run the user starts is top-level: it is not told how to start a
	// nested one.
	t.Setenv(protocolcli.ParentSessionEnv, "")

	keys := cachekey.KeysComputed()
	code, out := clitest.RunGateArgs(t, root, "build", "--all", "--max-parallel", "1")
	if code == 0 {
		t.Fatalf("putnami build with GOFLAGS=-tags=x exited 0:\n%s", out)
	}
	for _, want := range []string{`GOFLAGS is set in the environment to "-tags=x"`, `options["@putnami/go"].environment.GOFLAGS`, "for project lib, which runs it with "} {
		if !strings.Contains(out, want) {
			t.Errorf("the run does not print %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, `options["@putnami/go"].environment.GOFLAGS`); n != 1 {
		t.Errorf("the run names the option %d times, want once:\n%s", n, out)
	}
	if computed := cachekey.KeysComputed() - keys; computed != 0 {
		t.Errorf("the refused run keyed %d tasks, want none", computed)
	}
	if strings.Contains(out, "env -u") {
		t.Errorf("a top-level run is told how to start a nested one:\n%s", out)
	}
	// A run a task of another run started is told how to start without the
	// refused settings.
	t.Setenv(protocolcli.ParentSessionEnv, "outer-session")
	if code, out := clitest.RunGateArgs(t, root, "build", "--all", "--max-parallel", "1"); code == 0 || !strings.Contains(out, "env -u GOFLAGS putnami <command>") {
		t.Errorf("a nested run exited %d without the command to start it:\n%s", code, out)
	}
	if !t.Failed() {
		proves("cli/task-environment", "an-inherited-setting-that-contradicts-the-configuration-fails",
			"a-contradicting-setting-fails-the-run-before-any-task-runs")
	}
}

// A dependency install runs no cached task, yet its process receives the
// settings the workspace configures: a shell CGO_ENABLED, which the Go
// extension reads from the project's putnami.json, stops `putnami install`
// before it runs a task, naming the entry to write and the project.
func TestAnInheritedSettingStopsAnInstallThatRunsNoCachedTask(t *testing.T) {
	repotest.Require(t)
	clitest.RequireShell(t)
	tc := extensionCaseNamed(t, "go")
	tc.provisioned = nil
	root := prepareExtensionCase(t, t.TempDir(), tc)
	t.Setenv("CGO_ENABLED", "0")
	t.Setenv(protocolcli.ParentSessionEnv, "")

	keys := cachekey.KeysComputed()
	code, out := clitest.RunGateArgs(t, root, "install")
	if code == 0 {
		t.Fatalf("putnami install with CGO_ENABLED=0 exited 0:\n%s", out)
	}
	for _, want := range []string{"CGO_ENABLED is set in the environment", `options["@putnami/go"].cgo`, "\n    for project lib\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("the run does not print %q:\n%s", want, out)
		}
	}
	if computed := cachekey.KeysComputed() - keys; computed != 0 {
		t.Errorf("the refused run keyed %d tasks, want none", computed)
	}
}
