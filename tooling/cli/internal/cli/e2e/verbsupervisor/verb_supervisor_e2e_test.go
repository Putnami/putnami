// Package verbsupervisor drives a verb whose vocabulary names a supervisor
// through the real CLI: the verb typed alone runs the supervisor once, as an
// interactive command, with the projects it supervises in its job context
// (extension protocol ADR 0023). The supervisor here is a test fixture, a
// shell script that prints its arguments and its context; @putnami/dev's
// serve-up replaces it in a real workspace. The tests change the working
// directory and swap the process streams, so they run in their own test
// binary.
package verbsupervisor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
	protocoljob "go.putnami.dev/protocol/job"
	"go.putnami.dev/tooling/cli/internal/cli"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
)

func TestMain(m *testing.M) {
	os.Exit(clitest.Main(m))
}

const (
	supervisedFeature     = "cli/supervised-serve-run"
	supervisedRequirement = "the-bare-verb-runs-its-supervisor"
	contextFeature        = "job/execution-context"
	contextRequirement    = "a-supervisor-launch-names-what-it-supervises"
)

// devManifest declares the serve verb with a supervisor, the serve command a
// project with a serve.me file plans, and the supervisor command, which runs
// the fixture script.
const devManifest = `{
  "$schema": "https://putnami.dev/schemas/putnami-extension.json",
  "name": "@acme/dev",
  "version": "0.1.0",
  "cliContract": 33,
  "verbs": [
    {
      "name": "serve",
      "description": "Serve the system.",
      "traits": {"requiresRunnable": true, "workload": "serve"},
      "supervisor": "serve-up"
    }
  ],
  "commands": {
    "build": {
      "description": "Build one project.",
      "activationFiles": ["serve.me"],
      "run": [{"id": "build", "task": "serve-task"}]
    },
    "serve": {
      "description": "Serve one project.",
      "activationFiles": ["serve.me"],
      "flags": {
        "inspect": {"type": "boolean", "description": "Attach a debugger."},
        "dry-run": {"type": "boolean", "description": "A job flag the supervisor does not declare."}
      },
      "run": [{"id": "serve", "task": "serve-task"}]
    },
    "serve-up": {
      "description": "Serve the selected projects and their upstream.",
      "traits": {"workload": "serve"},
      "flags": {"ready-timeout": {"type": "string", "description": "Deadline of each member."}},
      "run": [{"id": "up", "task": "supervisor-task"}]
    }
  },
  "tasks": {
    "serve-task": {"kind": "command", "command": "{extensionRoot}/serve.sh", "cache": false, "timeoutMs": -1},
    "supervisor-task": {"kind": "command", "command": "{extensionRoot}/supervisor.sh", "cwd": "{workspaceRoot}", "cache": false, "timeoutMs": -1}
  }
}`

// supervisorScript prints its arguments, then the context document between
// two markers.
const supervisorScript = `#!/bin/sh
ctx=""
for arg in "$@"; do
  echo "arg=$arg"
done
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--putnamiContext" ]; then
    ctx="$2"
  fi
  shift
done
echo "cwd=$(pwd -P)"
echo "--context--"
cat "$ctx"
echo
echo "--end--"
`

func contract(service string) string {
	return `{"openapi":"3.1.0","x-putnami-client":{"protocolVersion":1,` +
		`"service":{"id":"` + service + `","audience":"api://` + service + `"}},"paths":{}}`
}

// writeWorkspace writes a workspace of five projects:
//   - /apps/api serves and commits the contract of the api service; it
//     carries the e2e tag the workspace excludes by default;
//   - /apps/web serves and depends on the client;
//   - /apps/admin serves;
//   - /clients/api is a library generated from the api service;
//   - /libs/core is a library with a serve.me file, which no library serves.
func writeWorkspace(t *testing.T) string {
	t.Helper()
	clitest.RequireShell(t)
	root := t.TempDir()
	clitest.WriteFile(t, filepath.Join(root, "putnami.workspace.json"),
		`{"name":"fixture-ws","includes":["dev","apps/api","apps/web","apps/admin","clients/api","libs/core"],"disable":{"tags":["e2e"]}}`)
	clitest.WriteFile(t, filepath.Join(root, "dev", "putnami.json"), `{"name":"@acme/dev"}`)
	clitest.WriteFile(t, filepath.Join(root, "dev", "putnami.extension.json"), devManifest)
	for name, body := range map[string]string{"supervisor.sh": supervisorScript, "serve.sh": "#!/bin/sh\necho serving\n"} {
		if err := os.WriteFile(filepath.Join(root, "dev", name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	project := func(path, config string, serves bool) {
		clitest.WriteFile(t, filepath.Join(root, path, "putnami.json"), config)
		if serves {
			clitest.WriteFile(t, filepath.Join(root, path, "serve.me"), "")
		}
	}
	project("apps/api", `{"name":"api","type":"application","tags":["e2e"],"extensions":["@acme/dev"]}`, true)
	clitest.WriteFile(t, filepath.Join(root, "apps/api/schema/openapi.json"), contract("api"))
	project("apps/web", `{"name":"web","type":"application","extensions":["@acme/dev"],"dependencies":["api-client"]}`, true)
	project("apps/admin", `{"name":"admin","type":"application","extensions":["@acme/dev"]}`, true)
	project("clients/api", `{"name":"api-client","type":"library","extensions":["@acme/dev"],"generatedFrom":{"service":"api","language":"ts"}}`, false)
	project("libs/core", `{"name":"core","type":"library","extensions":["@acme/dev"]}`, true)
	return root
}

// runApp runs one CLI invocation from dir and returns its exit code and
// combined output.
func runApp(t *testing.T, dir string, argv ...string) (int, string) {
	t.Helper()
	var code int
	output := clitest.CaptureStdoutStderr(t, func() {
		app, err := cli.NewApp()
		if err != nil {
			t.Fatalf("NewApp: %v", err)
		}
		t.Chdir(dir)
		code = app.Run(context.Background(), argv)
	})
	return code, output
}

type supervisorDocument struct {
	Job struct {
		Name string `json:"name"`
	} `json:"job"`
	Supervisor *struct {
		Verb      string   `json:"verb"`
		Serveable []string `json:"serveable"`
		Selected  []string `json:"selected"`
		Excluded  []string `json:"excluded"`
	} `json:"supervisor"`
	WorkspaceProjects []struct {
		ID            string `json:"id"`
		BoundProvider string `json:"boundProvider"`
	} `json:"workspaceProjects"`
	Params struct {
		Inspect      bool   `json:"inspect"`
		ReadyTimeout string `json:"ready-timeout"`
		Profile      string `json:"profile"`
	} `json:"params"`
}

// launch runs argv from dir and returns the supervisor's context document and
// arguments; it fails the test when the supervisor did not run.
func launch(t *testing.T, dir string, argv ...string) (supervisorDocument, []string, string) {
	t.Helper()
	code, output := runApp(t, dir, argv...)
	if code != cli.ExitSuccess {
		t.Fatalf("%v exit = %d, want %d:\n%s", argv, code, cli.ExitSuccess, output)
	}
	start, end := strings.Index(output, "--context--"), strings.Index(output, "--end--")
	if start < 0 || end < start {
		t.Fatalf("%v ran no supervisor:\n%s", argv, output)
	}
	raw := []byte(output[start+len("--context--") : end])
	if _, diags := protocoljob.ParseAndValidate(raw); diag.HasErrors(diags) {
		t.Fatalf("the supervisor context violates the job protocol: %v\n%s", diags, output)
	}
	var document supervisorDocument
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatalf("the supervisor context is not JSON: %v\n%s", err, output)
	}
	var args []string
	for _, line := range strings.Split(output[:start], "\n") {
		if arg, ok := strings.CutPrefix(line, "arg="); ok {
			args = append(args, arg)
		}
	}
	return document, args, output
}

// The verb alone runs the supervisor once, in the workspace root, with the
// flags typed, and its context names the serveable, selected and excluded
// projects resolved from the whole workspace, whatever directory it was typed
// in, under the default tag exclusions.
func TestVerbAloneRunsItsSupervisor(t *testing.T) {
	spectest.Proves(t, supervisedFeature, supervisedRequirement, "the-bare-verb-runs-the-supervisor-once")
	spectest.Proves(t, contextFeature, contextRequirement, "the-cli-writes-the-supervisor-sets")
	root := writeWorkspace(t)
	document, args, output := launch(t, filepath.Join(root, "apps", "web"), "serve", "--inspect", "--ready-timeout", "5s", "--profile", "test")

	if document.Job.Name != "serve-up" {
		t.Errorf("job = %q, want the supervisor command serve-up", document.Job.Name)
	}
	if document.Supervisor == nil || document.Supervisor.Verb != "serve" {
		t.Fatalf("supervisor = %+v, want the serve verb:\n%s", document.Supervisor, output)
	}
	// A library serves nothing, and the client plans no serve step.
	if want := []string{"/apps/admin", "/apps/api", "/apps/web"}; !slices.Equal(document.Supervisor.Serveable, want) {
		t.Errorf("serveable = %q, want %q", document.Supervisor.Serveable, want)
	}
	// No selector: what serve --all plans a step for, so the default e2e
	// exclusion drops api, whatever directory the command was typed in.
	if want := []string{"/apps/admin", "/apps/web"}; !slices.Equal(document.Supervisor.Selected, want) {
		t.Errorf("selected = %q, want %q", document.Supervisor.Selected, want)
	}
	if len(document.Supervisor.Excluded) != 0 || document.Supervisor.Excluded == nil {
		t.Errorf("excluded = %#v, want an empty set", document.Supervisor.Excluded)
	}
	if !document.Params.Inspect || document.Params.ReadyTimeout != "5s" || document.Params.Profile != "test" {
		t.Errorf("params = %+v, want the typed --inspect, --ready-timeout and --profile", document.Params)
	}
	if !slices.Contains(args, "--inspect") || !slices.Contains(args, "5s") {
		t.Errorf("args = %q, want the typed flags", args)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, "cwd="+resolvedRoot+"\n") {
		t.Errorf("the supervisor does not run in the workspace root %q:\n%s", resolvedRoot, output)
	}
	if strings.Contains(output, "serving") {
		t.Errorf("a serve step ran beside the supervisor:\n%s", output)
	}
	// The client among workspaceProjects names its bound provider.
	bound := map[string]string{}
	for _, project := range document.WorkspaceProjects {
		bound[project.ID] = project.BoundProvider
	}
	if bound["/clients/api"] != "/apps/api" || bound["/apps/web"] != "" {
		t.Errorf("bound providers = %v, want /clients/api bound to /apps/api only", bound)
	}
}

// A selector resolves under the same flags, and a project named directly
// escapes the default tag exclusions; --exclude names the excluded set, which
// the selection leaves out; --tag selects a project the defaults exclude.
func TestVerbSupervisorSelection(t *testing.T) {
	spectest.Proves(t, supervisedFeature, supervisedRequirement, "the-selection-follows-the-flags")
	spectest.Proves(t, contextFeature, contextRequirement, "the-cli-writes-the-supervisor-sets")
	root := writeWorkspace(t)
	for _, tc := range []struct {
		argv               []string
		selected, excluded []string
	}{
		// A positional selects what it names, serveable or not.
		{[]string{"serve", "api", "api-client"}, []string{"/apps/api", "/clients/api"}, []string{}},
		{[]string{"serve", "--projects", "/apps/...", "--exclude", "admin"}, []string{"/apps/api", "/apps/web"}, []string{"/apps/admin"}},
		{[]string{"serve", "--tag", "e2e"}, []string{"/apps/api"}, []string{}},
		// "*" typed as a selector names every project directly, so the default
		// exclusions do not apply, as the engine reads it.
		{[]string{"serve", "--projects", "*"}, []string{"/apps/admin", "/apps/api", "/apps/web", "/clients/api", "/dev", "/libs/core"}, []string{}},
		// --all is the default, under the default exclusions.
		{[]string{"serve", "--all"}, []string{"/apps/admin", "/apps/web"}, []string{}},
		{[]string{"serve", "--exclude", "web"}, []string{"/apps/admin"}, []string{"/apps/web"}},
	} {
		document, _, output := launch(t, root, tc.argv...)
		if document.Supervisor == nil {
			t.Fatalf("%v: no supervisor member:\n%s", tc.argv, output)
		}
		if !slices.Equal(document.Supervisor.Selected, tc.selected) {
			t.Errorf("%v: selected = %q, want %q", tc.argv, document.Supervisor.Selected, tc.selected)
		}
		if !slices.Equal(document.Supervisor.Excluded, tc.excluded) {
			t.Errorf("%v: excluded = %q, want %q", tc.argv, document.Supervisor.Excluded, tc.excluded)
		}
	}
}

// --impacted and a flag that neither the supervisor nor a job of the verb
// declares are refused before the supervisor starts.
func TestVerbSupervisorRefusals(t *testing.T) {
	spectest.Proves(t, supervisedFeature, supervisedRequirement, "refusals-come-before-the-supervisor")
	root := writeWorkspace(t)
	for _, argv := range [][]string{
		{"serve", "--impacted"},
		{"serve", "--impacted", "--dry-run"},
		{"serve", "--undeclared"},
		{"serve", "--plan"},
		// Only a job of the verb declares dry-run: the supervisor does not,
		// so it would run for real.
		{"serve", "--dry-run"},
		{"serve", "--where", "remote"},
		// An explicit selector that matches nothing is the engine's usage
		// error, not an empty system.
		{"serve", "--projects", "nothing-here"},
		{"serve", "--tag", "no-such-tag"},
	} {
		code, output := runApp(t, root, argv...)
		if code != cli.ExitUsage {
			t.Errorf("%v exit = %d, want %d:\n%s", argv, code, cli.ExitUsage, output)
		}
		if strings.Contains(output, "--context--") {
			t.Errorf("%v started the supervisor:\n%s", argv, output)
		}
	}
}

// The verb inside its own supervisor, without --serve-env, is refused: a
// supervisor never starts itself again.
func TestVerbInsideItsSupervisorIsRefused(t *testing.T) {
	spectest.Proves(t, supervisedFeature, supervisedRequirement, "refusals-come-before-the-supervisor")
	root := writeWorkspace(t)
	t.Setenv("PUTNAMI_SUPERVISOR", "serve")
	code, output := runApp(t, root, "serve")
	if code != cli.ExitUsage || strings.Contains(output, "--context--") {
		t.Fatalf("serve inside its supervisor exit = %d, want %d and no supervisor:\n%s", code, cli.ExitUsage, output)
	}
}

// The verb combined with another command, and a --serve-env member run, plan
// through the engine: the supervisor does not run, and the serve steps are
// planned as before.
func TestVerbWithOtherCommandsPlansThroughTheEngine(t *testing.T) {
	spectest.Proves(t, supervisedFeature, supervisedRequirement, "other-invocations-plan-through-the-engine")
	root := writeWorkspace(t)
	code, output := runApp(t, root, "build,serve", "--plan")
	if strings.Contains(output, "--context--") {
		t.Fatalf("build,serve ran the supervisor:\n%s", output)
	}
	if code != cli.ExitSuccess || !strings.Contains(output, "web") || !strings.Contains(output, "admin") {
		t.Fatalf("build,serve --plan exit = %d, want a plan of the serve steps:\n%s", code, output)
	}

	// A member run reads its environment from stdin, a regular file here.
	stdin := filepath.Join(t.TempDir(), "env.json")
	if err := os.WriteFile(stdin, []byte(`{"API_ORIGIN":"http://127.0.0.1:1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(stdin)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	saved := os.Stdin
	os.Stdin = file
	defer func() { os.Stdin = saved }()
	t.Setenv("PUTNAMI_SUPERVISOR", "serve")
	code, output = runApp(t, root, "serve", "--projects", "web", "--serve-env", "-", "--plan")
	if strings.Contains(output, "--context--") || strings.Contains(output, "refused inside its own supervisor") {
		t.Fatalf("a --serve-env member run reached the supervised path:\n%s", output)
	}
	if code != cli.ExitSuccess || !strings.Contains(output, "web") {
		t.Fatalf("serve --serve-env - --plan exit = %d, want a plan of web's serve step:\n%s", code, output)
	}
}
