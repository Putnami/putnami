package orchestration

import (
	"maps"
	"strings"
	"testing"

	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// An environment option that names a variable the extension's catalog does
// not declare as a setting stops `putnami build` before any task runs: the
// run exits non-zero and names the option, the file that holds it and the
// project whose tasks read it, once, and keys no task.
func TestAnUnconfigurableOptionStopsTheRunBeforeAnyTask(t *testing.T) {
	repotest.Require(t)
	proves := keepFragmentDir(t)
	clitest.RequireShell(t)
	files := maps.Clone(environmentFiles)
	files["putnami.workspace.json"] = `{"name": "counts", "extensions": ["/.ext/envtool", "/.ext/plaintool"], "includes": ["lib", "plain"],` +
		` "options": {"sample/envtool": {"environment": {"ENVTOOLFLAGS": "-x", "NOT_A_SETTING": "y"}}}}` + "\n"
	tc := extensionCase{name: "unconfigurable-option", tools: []string{"sh"}, files: files}
	t.Setenv("HOME", t.TempDir())
	root := prepareExtensionCase(t, t.TempDir(), tc)

	keys := cachekey.KeysComputed()
	code, out := clitest.RunGateArgs(t, root, "build", "--all", "--max-parallel", "1")
	if code == 0 {
		t.Fatalf("putnami build with an unconfigurable option exited 0:\n%s", out)
	}
	option := `options["sample/envtool"].environment names NOT_A_SETTING`
	for _, want := range []string{option, "(in putnami.workspace.json or ~/.putnami/config.json), read by project lib"} {
		if !strings.Contains(out, want) {
			t.Errorf("the run does not print %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, option); n != 1 {
		t.Errorf("the run names the option %d times, want once:\n%s", n, out)
	}
	if computed := cachekey.KeysComputed() - keys; computed != 0 {
		t.Errorf("the stopped run keyed %d tasks, want none", computed)
	}
	if !t.Failed() {
		proves("cli/task-key-failures", "an-unconfigurable-option-stops-the-run", "an-unconfigurable-option-stops-the-run-before-any-task-runs")
	}
}
