package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	extension "go.putnami.dev/protocol/extension"
	wire "go.putnami.dev/protocol/extension/hostrpc"
	"go.putnami.dev/protocol/features/spectest"
)

// workloadFeature names the feature serve-up and qualify prove, and
// systemFeature the one serve-up proves alone.
const (
	workloadFeature = "tooling/workload-qualification"
	systemFeature   = "tooling/local-system"
)

// workloadCommands are the manifest's serve-up and qualify commands and
// tasks, sorted.
var workloadCommands = []string{"qualify-run", "serve-up"}

// workloadGroup is what the manifest declares for the qualify group.
type workloadGroup struct {
	group, sub, command string
	args                []string
	workload            string
	flags               map[string]string
}

var workloadGroups = []workloadGroup{
	{
		group: "qualify", sub: "run", command: "qualify-run", args: []string{"qualify", "run"},
		workload: extension.WorkloadOnce,
		flags: map[string]string{
			"target": "string", "expect-sha": "string", "platform-prefix": "string",
			"ready-timeout": "string", "request-timeout": "string", "print-contract": "boolean",
		},
	},
}

// TestTheManifestDeclaresServeUpAndTheQualifyGroup pins how putnami reaches
// serve-up and qualify. The qualify group defaults to its only subcommand,
// which is interactive and takes the project as a required positional, so
// `putnami qualify <project>` runs it; the serve verb names serve-up as its
// supervisor, and the manifest declares no compose group. Each command runs
// the executable with its own arguments in the workspace root, uncached and
// without a deadline. serve-up declares the serve workload, which keeps it out
// of every portable or committed run; qualify-run declares the once workload.
func TestTheManifestDeclaresServeUpAndTheQualifyGroup(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, workloadFeature, "the-dev-extension-supervises-serve-and-runs-qualify", "the-manifest-declares-serve-up-and-the-qualify-group")
	spectest.Proves(t, systemFeature, "serve-hands-the-invocation-to-serve-up", "the-serve-verb-names-serve-up-at-contract-33")
	spectest.Proves(t, systemFeature, "serve-hands-the-invocation-to-serve-up", "the-manifest-declares-no-compose-group")
	manifest := readManifest(t)
	if _, declared := manifest.CommandGroups["compose"]; declared {
		t.Error("the manifest still declares the compose group")
	}
	var supervisor string
	for _, verb := range manifest.Verbs {
		if verb.Name == "serve" {
			supervisor = verb.Supervisor
		}
	}
	if supervisor != "serve-up" || !extension.DeclaresVerbSupervisor(manifest) || manifest.CLIContract != protocolcli.VerbSupervisorContract {
		t.Errorf("serve supervisor %q at contract %d, want serve-up at %d", supervisor, manifest.CLIContract, protocolcli.VerbSupervisorContract)
	}
	serveUp := manifest.Commands["serve-up"]
	if len(serveUp.Run) != 1 || serveUp.Run[0].Task != "serve-up" || serveUp.Traits == nil ||
		*serveUp.Traits != (extension.CommandTraits{Workload: extension.WorkloadServe}) {
		t.Errorf("serve-up = %+v, want the serve workload running its task", serveUp)
	}
	flags := make(map[string]string, len(serveUp.Flags))
	for name, flag := range serveUp.Flags {
		flags[name] = flag.Type
	}
	if want := map[string]string{"port": "number", "watch": "boolean", "ready-timeout": "string", "reset-databases": "boolean"}; !maps.Equal(flags, want) {
		t.Errorf("serve-up flags %v, want %v", flags, want)
	}
	if watch := serveUp.Flags["watch"]; watch.Default != true {
		t.Errorf("serve-up watch default %v, want true: the selected members watch unless --no-watch", watch.Default)
	}
	task := manifest.Tasks["serve-up"]
	if task.Kind != "command" || task.Command != "{extensionRuntime}" || task.Cwd != "{workspaceRoot}" ||
		!slices.Equal(task.Args, []string{"serve", "up"}) || task.Cache == nil || task.Cache.IsEnabled() || task.TimeoutMs != -1 {
		t.Errorf("task serve-up = %+v, want the uncached runtime with serve up in the workspace root, without a deadline", task)
	}
	for _, want := range workloadGroups {
		group, declared := manifest.CommandGroups[want.group]
		if !declared || group.Default != want.sub {
			t.Fatalf("%s group %+v, want one whose default is %s", want.group, group, want.sub)
		}
		if got := slices.Sorted(maps.Keys(group.Subcommands)); !slices.Equal(got, []string{want.sub}) {
			t.Fatalf("%s subcommands %v, want only %s", want.group, got, want.sub)
		}
		subcommand := group.Subcommands[want.sub]
		if subcommand.Command != want.command || !subcommand.Interactive || subcommand.RunsWithoutWorkspace() {
			t.Errorf("%s %s = %+v, want the interactive command %s that needs a workspace", want.group, want.sub, subcommand, want.command)
		}
		if want := []extension.PositionalDefinition{{Name: "project", Required: true}}; !slices.Equal(subcommand.Positionals, want) {
			t.Errorf("%s positionals %+v, want %+v", subcommand.Command, subcommand.Positionals, want)
		}
		definition := manifest.Commands[want.command]
		if len(definition.Run) != 1 || definition.Run[0].Task != want.command {
			t.Errorf("command %s runs %+v, want the task %s", want.command, definition.Run, want.command)
		}
		if !slices.Equal(definition.ActivationFiles, []string{"putnami.extension.json"}) {
			t.Errorf("command %s activation files %v, want the manifest", want.command, definition.ActivationFiles)
		}
		if definition.Traits == nil || *definition.Traits != (extension.CommandTraits{Workload: want.workload}) {
			t.Errorf("command %s traits %+v, want only the %s workload", want.command, definition.Traits, want.workload)
		}
		flags := make(map[string]string, len(definition.Flags))
		for name, flag := range definition.Flags {
			flags[name] = flag.Type
		}
		if !maps.Equal(flags, want.flags) {
			t.Errorf("command %s flags %v, want %v", want.command, flags, want.flags)
		}
		task := manifest.Tasks[want.command]
		if task.Kind != "command" || task.Command != "{extensionRuntime}" || task.Cwd != "{workspaceRoot}" ||
			!slices.Equal(task.Args, want.args) {
			t.Errorf("task %s = %+v, want the runtime with %v in the workspace root", want.command, task, want.args)
		}
		if task.Cache == nil || task.Cache.IsEnabled() {
			t.Errorf("task %s caches its result", want.command)
		}
		if task.TimeoutMs != -1 {
			t.Errorf("task %s timeoutMs %v, want -1: the command runs until interrupted or its verdict", want.command, task.TimeoutMs)
		}
	}
}

// TestRunDispatchesServeUpAndQualifyRun pins that the executable serves
// `serve up` and `qualify run` from the job context putnami appends, and
// refuses a launch it cannot run before anything starts: one without a job
// context, one whose context carries no workspace membership, one without the
// absolute putnami executable the members' serve runs start, and a serve-up
// launch whose context names no supervisor sets.
func TestRunDispatchesServeUpAndQualifyRun(t *testing.T) {
	t.Setenv(wire.SocketEnv, "")
	t.Setenv(wire.TokenEnv, "")
	spectest.Proves(t, workloadFeature, "the-dev-executable-reads-its-launch-from-the-job-context", "the-executable-dispatches-serve-up-and-qualify-run")
	spectest.Proves(t, systemFeature, "serve-hands-the-invocation-to-serve-up", "the-executable-dispatches-serve-up")
	root := t.TempDir()
	member := `"workspaceRoot":` + quote(t, root) + `,"workspaceProjects":[{"id":"/app","name":"app","path":"app","type":"application"}]`
	supervised := `,"supervisor":{"verb":"serve","serveable":["/app"],"selected":["/app"],"excluded":[]}`
	noMembership := writeJobContext(t, `{}`)
	text := writeLaunchContext(t, `{`+member+supervised+`,"params":{}}`)
	unsupervised := writeLaunchContext(t, `{`+member+`,"params":{"output":"json"}}`)
	structured := writeLaunchContext(t, `{`+member+supervised+`,"params":{"output":"json"}}`)
	executable := filepath.Join(root, "bin", "putnami")

	for _, tc := range []struct {
		name       string
		args       []string
		executable string
		code       int
		stderr     string
		envelope   bool
	}{
		{"serve without a job context", []string{"serve", "up"}, executable, 1,
			"putnami: serve needs the job context of an interactive launch by putnami; run `putnami serve <project>`\n", false},
		{"qualify without a job context", []string{"qualify", "run", "app"}, executable, 1,
			"putnami: qualify needs the job context of an interactive launch by putnami; run `putnami qualify <project>`\n", false},
		{"serve without membership", []string{"serve", "up", "--putnamiContext", noMembership}, executable, 1,
			"putnami: serve: the job context carries no workspace membership; run `putnami serve <project>` in a workspace\n", false},
		{"serve without the executable", []string{"serve", "up", "--putnamiContext", text}, "", 1,
			"putnami: serve: PUTNAMI_CLI_EXECUTABLE names no absolute putnami executable to start the serve runs with; run `putnami serve <project>`\n", false},
		{"serve without the supervisor sets", []string{"serve", "up", "--putnamiContext", unsupervised}, executable, 1,
			"putnami: serve-up needs the supervisor launch of `putnami serve`, whose job context names the projects it serves; run `putnami serve`\n", true},
		{"qualify with a relative executable", []string{"qualify", "run", "app", "--putnamiContext", structured}, "putnami", 1,
			"putnami: qualify: PUTNAMI_CLI_EXECUTABLE names no absolute putnami executable to start the serve runs with; run `putnami qualify <project>`\n", true},
		{"serve reaches its own usage", []string{"serve", "up", "--port", "web", "--putnamiContext", text}, executable, 2,
			"putnami: --port \"web\" is not a TCP port (0-65535; 0 picks an ephemeral port)\n", false},
		{"qualify reaches its own usage", []string{"qualify", "run", "--putnamiContext", structured}, executable, 2,
			"putnami: qualify takes exactly one project: putnami qualify <project> --target <local|url>\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(cliExecutableEnv, tc.executable)
			var stdout, stderr bytes.Buffer
			if code := run(tc.args, &stdout, &stderr); code != tc.code {
				t.Errorf("exit %d, want %d; stderr %q", code, tc.code, stderr.String())
			}
			if stderr.String() != tc.stderr {
				t.Errorf("stderr %q, want %q", stderr.String(), tc.stderr)
			}
			if !tc.envelope {
				if stdout.Len() != 0 {
					t.Errorf("stdout %q, want nothing", stdout.String())
				}
				return
			}
			var envelope protocolcli.ResultV2
			if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
				t.Fatalf("stdout %q is not one result envelope: %v", stdout.String(), err)
			}
			if envelope.Status != protocolcli.StatusFailure || envelope.Command != tc.args[0] || envelope.Error == nil {
				t.Errorf("envelope %+v, want the failure of %s", envelope, tc.args[0])
			}
		})
	}
}

// TestRunWorkloadReadsTheSupervisorLaunch pins that a serve-up launch takes
// the supervisor sets, the deployment profile and whether the invocation
// selected the whole workspace from the job context.
func TestRunWorkloadReadsTheSupervisorLaunch(t *testing.T) {
	t.Setenv(wire.SocketEnv, "")
	t.Setenv(wire.TokenEnv, "")
	spectest.Proves(t, systemFeature, "members-are-the-selection-and-its-upstream", "the-members-are-the-selected-serveable-projects-and-their-upstream")
	root := t.TempDir()
	t.Setenv(cliExecutableEnv, filepath.Join(root, "bin", "putnami"))
	contextFile := writeLaunchContext(t, `{"workspaceRoot":`+quote(t, root)+`,`+
		`"workspaceProjects":[{"id":"/app","name":"app","path":"app","type":"application","dependencies":["/client"]},`+
		`{"id":"/client","name":"client","path":"client","type":"library","boundProvider":"/app"}],`+
		`"selection":{"mode":"all","scoped":false,"projects":["/app"]},`+
		`"supervisor":{"verb":"serve","serveable":["/app"],"selected":["/app"],"excluded":["/other"]},`+
		`"params":{"profile":"staging","reset-databases":"0","watch":false,"port":4100,"no-cache":true,"fail-on-drift":true}}`)
	var launched workloadLaunch
	var stdout, stderr bytes.Buffer
	if code := runWorkload("serve", nil, contextFile, &stdout, &stderr, func(launch workloadLaunch) int {
		launched = launch
		return 0
	}); code != 0 {
		t.Fatalf("exit %d; stderr %q", code, stderr.String())
	}
	if launched.supervisor == nil || !slices.Equal(launched.supervisor.Selected, []string{"/app"}) ||
		!slices.Equal(launched.supervisor.Excluded, []string{"/other"}) || !launched.wholeWorkspace || launched.profile != "staging" || !launched.noCache || !launched.failOnDrift {
		t.Errorf("launch = %+v (supervisor %+v)", launched, launched.supervisor)
	}
	// serve-up's own flags are read from the params putnami resolved, with
	// the framework's boolean vocabulary: "0" is false.
	flags := launched.serveFlags
	if flags == nil || flags.ResetDatabases == nil || *flags.ResetDatabases || flags.Watch == nil || *flags.Watch ||
		flags.Port == nil || *flags.Port != "4100" || flags.ReadyTimeout != nil {
		t.Errorf("serve flags = %+v, want reset false, watch false, port 4100 and no ready timeout", flags)
	}
	client := launched.workspace.ProjectByID("/client")
	app := launched.workspace.ProjectByID("/app")
	if client == nil || client.BoundProvider != "/app" || app == nil || !slices.Equal(app.Dependencies, []string{"/client"}) {
		t.Errorf("workspace projects = %+v, %+v; want the dependencies and the bound provider", app, client)
	}
}

// writeLaunchContext writes a whole job context document and returns its
// path.
func writeLaunchContext(t *testing.T, document string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "context.json")
	if err := os.WriteFile(path, []byte(document), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// quote returns s as a JSON string.
func quote(t *testing.T, s string) string {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

// TestRunWorkloadReadsTheOutputFlagsFromTheJobContext pins that a compose or
// qualify launch takes --verbose (or --debug), --quiet and --no-color from the
// job context params putnami writes for them: putnami consumes the tokens as
// its own flags, so the context is the only place the command reads them.
// Each is off when the context does not carry it.
func TestRunWorkloadReadsTheOutputFlagsFromTheJobContext(t *testing.T) {
	t.Setenv(wire.SocketEnv, "")
	t.Setenv(wire.TokenEnv, "")
	spectest.Proves(t, workloadFeature, "the-dev-executable-reads-its-launch-from-the-job-context", "the-executable-reads-the-output-flags-from-the-job-context")
	root := t.TempDir()
	t.Setenv(cliExecutableEnv, filepath.Join(root, "bin", "putnami"))
	member := `"workspaceRoot":` + quote(t, root) + `,"workspaceProjects":[{"id":"/app","name":"app","path":"app","type":"application"}]`
	for _, tc := range []struct {
		name                    string
		params                  string
		verbose, quiet, noColor bool
	}{
		{name: "none typed", params: `{}`},
		{name: "verbose", params: `{"verbose":true}`, verbose: true},
		{name: "quiet without color", params: `{"quiet":true,"color":false}`, quiet: true, noColor: true},
		{name: "color", params: `{"color":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			contextFile := writeLaunchContext(t, `{`+member+`,"params":`+tc.params+`}`)
			var launched workloadLaunch
			var stdout, stderr bytes.Buffer
			code := runWorkload("serve", nil, contextFile, &stdout, &stderr, func(launch workloadLaunch) int {
				launched = launch
				return 0
			})
			if code != 0 {
				t.Fatalf("exit %d; stderr %q", code, stderr.String())
			}
			if launched.verbose != tc.verbose || launched.quiet != tc.quiet || launched.noColor != tc.noColor {
				t.Errorf("launch verbose %t quiet %t noColor %t, want %t %t %t",
					launched.verbose, launched.quiet, launched.noColor, tc.verbose, tc.quiet, tc.noColor)
			}
		})
	}
}

// TestRunWorkloadReadsTheWarningsFromTheJobContext pins that a compose or
// qualify launch takes the warnings of putnami's workspace load from the job
// context's workspaceWarnings, and that an envelope the executable writes
// carries them, a launch failure's included, without writing them on stderr
// again: putnami wrote them there. A context without the member hands none.
func TestRunWorkloadReadsTheWarningsFromTheJobContext(t *testing.T) {
	t.Setenv(wire.SocketEnv, "")
	t.Setenv(wire.TokenEnv, "")
	spectest.Proves(t, workloadFeature, "serve-and-qualify-carry-their-launch-warnings", "the-executable-reads-the-warnings-from-the-job-context")
	root := t.TempDir()
	member := `"workspaceRoot":` + quote(t, root) + `,"workspaceProjects":[{"id":"/app","name":"app","path":"app","type":"application"}]`
	warnings := []protocolcli.WorkspaceWarning{
		{Code: "workspace.jobs_ignored", Message: "project /app declares jobs, which putnami ignores"},
		{Code: "workspace.name_divergence", Message: "project /lib is named lib in putnami.json and @acme/lib in package.json"},
	}
	encoded, err := json.Marshal(warnings)
	if err != nil {
		t.Fatal(err)
	}
	warned := writeLaunchContext(t, `{`+member+`,"params":{"output":"json"},"workspaceWarnings":`+string(encoded)+`}`)
	clean := writeLaunchContext(t, `{`+member+`,"params":{"output":"json"}}`)
	warnedServe := writeLaunchContext(t, `{`+member+`,"supervisor":{"verb":"serve","serveable":["/app"],"selected":["/app"],"excluded":[]},"params":{"output":"json"},"workspaceWarnings":`+string(encoded)+`}`)

	t.Run("launch", func(t *testing.T) {
		t.Setenv(cliExecutableEnv, filepath.Join(root, "bin", "putnami"))
		for contextFile, want := range map[string][]protocolcli.WorkspaceWarning{warned: warnings, clean: nil} {
			var launched workloadLaunch
			var stdout, stderr bytes.Buffer
			code := runWorkload("qualify", []string{"app"}, contextFile, &stdout, &stderr, func(launch workloadLaunch) int {
				launched = launch
				return 0
			})
			if code != 0 {
				t.Fatalf("exit %d; stderr %q", code, stderr.String())
			}
			if !slices.Equal(launched.warnings, want) {
				t.Errorf("launch warnings = %+v, want %+v", launched.warnings, want)
			}
		}
	})

	for _, tc := range []struct {
		name       string
		args       []string
		executable string
		code       int
	}{
		{"serve usage", []string{"serve", "up", "--port", "web", "--putnamiContext", warnedServe}, filepath.Join(root, "bin", "putnami"), protocolcli.ExitUsage},
		{"qualify usage", []string{"qualify", "run", "--putnamiContext", warned}, filepath.Join(root, "bin", "putnami"), protocolcli.ExitUsage},
		{"qualify launch failure", []string{"qualify", "run", "app", "--putnamiContext", warned}, "putnami", protocolcli.ExitFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(cliExecutableEnv, tc.executable)
			var stdout, stderr bytes.Buffer
			if code := run(tc.args, &stdout, &stderr); code != tc.code {
				t.Fatalf("exit %d, want %d; stderr %q", code, tc.code, stderr.String())
			}
			var envelope protocolcli.ResultV2
			if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
				t.Fatalf("stdout %q is not one result envelope: %v", stdout.String(), err)
			}
			if !slices.Equal(envelope.WorkspaceWarnings, warnings) {
				t.Errorf("workspaceWarnings = %+v, want %+v", envelope.WorkspaceWarnings, warnings)
			}
			if strings.Contains(stderr.String(), "putnami: warning: ") {
				t.Errorf("the executable wrote a launch warning on stderr: %q", stderr.String())
			}
		})
	}
}
