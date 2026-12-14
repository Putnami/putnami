package orchestration

import (
	"os"
	"path/filepath"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// environmentFiles is a workspace whose one project an extension builds that
// declares an environment catalog: a setting the workspace configures, a
// machine variable, a machine file under the home whose servers section holds
// credentials, and a program its tool finds on PATH. The task fails when it
// receives an undeclared variable, a time zone other than UTC, or not the
// configured setting. A second project is built by an extension that
// declares no catalog; its cached task fails as well when it receives an
// undeclared variable or a time zone other than UTC.
var environmentFiles = map[string]string{
	".gitignore": ".putnami\n",
	"putnami.workspace.json": `{"name": "counts", "extensions": ["/.ext/envtool", "/.ext/plaintool"], "includes": ["lib", "plain"],` +
		` "options": {"sample/envtool": {"environment": {"ENVTOOLFLAGS": "-x"}}}}` + "\n",
	".ext/envtool/putnami.extension.json": `{
  "cliContract": 40,
  "name": "sample/envtool",
  "environment": {
    "variables": {
      "ENVTOOLFLAGS": {"class": "setting"},
      "ENVTOOL_LIBS": {"class": "machine"}
    },
    "machineFiles": [{"path": "{home}/.envtool/config.xml", "exclude": [{"kind": "xml", "match": ["config/servers"]}]}],
    "pathTools": ["sh"]
  },
  "commands": {"build": {"run": [{"id": "build", "task": "build-exec"}]}},
  "tasks": {
    "build-exec": {
      "kind": "command",
      "command": "sh",
      "args": ["-c", "test -f lib.c && test -z \"$UNDECLARED_KNOB\" && test \"$TZ\" = UTC && test \"$ENVTOOLFLAGS\" = -x"],
      "cwd": "{projectRoot}",
      "cache": {"enabled": true},
      "inputs": {
        "sources": {"from": "project", "files": ["**/*.c"]},
        "ENVTOOLFLAGS": {"from": "setting"}
      },
      "declares": {}
    }
  }
}
`,
	".ext/plaintool/putnami.extension.json": `{
  "cliContract": 40,
  "name": "sample/plaintool",
  "commands": {"build": {"run": [{"id": "build", "task": "build-exec"}]}},
  "tasks": {
    "build-exec": {
      "kind": "command",
      "command": "sh",
      "args": ["-c", "test -f plain.c && test -z \"$UNDECLARED_KNOB\" && test \"$TZ\" = UTC && test \"$LANG\" = C.UTF-8"],
      "cwd": "{projectRoot}",
      "cache": {"enabled": true},
      "inputs": {"sources": {"from": "project", "files": ["**/*.c"]}},
      "declares": {}
    }
  }
}
`,
	"lib/putnami.json":   `{"name": "lib", "extensions": ["sample/envtool"]}` + "\n",
	"plain/putnami.json": `{"name": "plain", "extensions": ["sample/plaintool"]}` + "\n",
	"plain/plain.c":      "int one(void) { return 1; }\n",
	"lib/lib.c":          "int add(int a, int b) { return a + b; }\n",
}

// TestAnUnchangedRunOfAnExtensionThatDeclaresItsEnvironmentExecutesNoTask
// runs the build of environmentFiles cold, then unchanged, and fails on any
// task the second run executes. A change of a variable the task does not
// declare, which it never receives, and an edit inside the machine file's
// excluded credential section execute nothing either; a machine variable
// change executes the build again. The task of the extension without a
// catalog is closed alike: it passes with the undeclared variable set, and
// that variable's change executes nothing.
func TestAnUnchangedRunOfAnExtensionThatDeclaresItsEnvironmentExecutesNoTask(t *testing.T) {
	repotest.Require(t)
	clitest.RequireShell(t)
	spectest.Proves(t, "cli/task-environment", "a-key-reads-the-environment-its-catalog-names",
		"an-unchanged-run-with-a-catalog-executes-no-task")
	spectest.Proves(t, "cli/task-environment", "a-closed-task-receives-only-what-its-key-reads",
		"an-unchanged-run-with-an-undeclared-variable-change-executes-no-task")
	tc := extensionCase{
		name:    "environment-unchanged",
		tools:   []string{"sh"},
		files:   environmentFiles,
		command: []string{"build", "--all", "--max-parallel", "1"},
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ENVTOOL_LIBS", "/opt/a")
	t.Setenv("UNDECLARED_KNOB", "on")
	t.Setenv("TZ", "Europe/Paris")
	config := filepath.Join(home, ".envtool", "config.xml")
	writeConfig := func(password string) {
		t.Helper()
		clitest.WriteFile(t, config, "<config><mirror>https://a</mirror><servers><password>"+password+"</password></servers></config>")
	}
	writeConfig("secret-1")
	root := prepareExtensionCase(t, t.TempDir(), tc)

	executed := func() []string {
		t.Helper()
		var keys []string
		for _, record := range runGateRecords(t, root, tc.command) {
			if record.Task.Reuse == protocolcli.TaskReuseNone && record.Task.ExecutionID != "" {
				keys = append(keys, record.Task.Identity.Key)
			}
		}
		return keys
	}
	if cold := executed(); len(cold) < 2 {
		t.Fatalf("the cold run executed %v, want both builds", cold)
	}
	clitest.ForgetTaskHistory(t, root)
	if again := executed(); len(again) > 0 {
		t.Errorf("a run of the unchanged workspace executed %v, want no task", again)
	}
	t.Setenv("UNDECLARED_KNOB", "off")
	if undeclared := executed(); len(undeclared) > 0 {
		t.Errorf("a run after a change of an undeclared variable executed %v, want no task", undeclared)
	}
	writeConfig("secret-2-rotated")
	if rotated := executed(); len(rotated) > 0 {
		t.Errorf("a run after an edit inside the excluded credential section executed %v, want no task", rotated)
	}
	t.Setenv("ENVTOOL_LIBS", "/opt/b")
	if moved := executed(); len(moved) == 0 {
		t.Error("a run after a machine variable change executed no task")
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if removed := executed(); len(removed) == 0 {
		t.Error("a run after the machine file went away executed no task")
	}
}
