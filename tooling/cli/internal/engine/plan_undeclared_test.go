package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
)

// declaringDiscovery is a discovery that loaded one extension declaring
// commands as jobs.
func declaringDiscovery(commands ...string) *extension.DiscoveryResult {
	jobs := make(map[string]*extensionmodel.JobDefinition, len(commands))
	for _, command := range commands {
		jobs[command] = &extensionmodel.JobDefinition{Name: command}
	}
	return &extension.DiscoveryResult{Extensions: []*extensionmodel.ExtensionDescription{
		{Name: "@acme/lang", Jobs: jobs},
	}}
}

// A run that names a command no loaded extension declares as a job is a usage
// error that names every such command once, in the order the run names them,
// and says how to add an extension. When an extension did not load, the error
// names it and why instead. Nothing is refused for a workspace lifecycle run,
// or when a configured extension or a dependency is missing, which planning
// reports.
func TestRefuseUndeclaredCommands(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/impact-plan", "named-commands", "an-undeclared-command-is-refused")
	spectest.Proves(t, "cli/job-planning-execution", "command-catalog", "an-undeclared-job-command-is-refused-once-in-every-entry-point")
	spectest.Proves(t, "cli/job-planning-execution", "dependency-plan", "a-missing-selected-command-is-rejected")

	err := refuseUndeclaredCommands(&Request{Commands: []string{"build", "lint", "bundle", "build"}}, declaringDiscovery("lint"))
	const want = "no extension of this workspace declares build, bundle; name a language extension in putnami.workspace.json, then run: putnami extensions install"
	if err == nil || err.Error() != want {
		t.Fatalf("refusal = %v, want %q", err, want)
	}
	if !errors.Is(err, protocolcli.ErrUsage) || protocolcli.ExitCodeForError(err) != ExitUsage {
		t.Errorf("refusal %v exits %d, want a usage error that exits %d", err, protocolcli.ExitCodeForError(err), ExitUsage)
	}
	if got := UndeclaredCommandsError([]string{"build", "bundle"}, []string{"build", "bundle"}, []string{"lint"}); got.Error() != want {
		t.Errorf("help's refusal = %q, want the run's %q", got, want)
	}

	// Control: a run of declared commands passes.
	if err := refuseUndeclaredCommands(&Request{Commands: []string{"lint"}}, declaringDiscovery("lint")); err != nil {
		t.Errorf("declared lint refused: %v", err)
	}

	unknown := map[string]struct {
		req        *Request
		discovered *extension.DiscoveryResult
	}{
		"a workspace lifecycle run": {
			&Request{Commands: []string{"build"}, WorkspaceLifecycle: true}, declaringDiscovery(),
		},
		"no discovery": {&Request{Commands: []string{"build"}}, nil},
		"a configured extension that is missing": {
			&Request{Commands: []string{"build"}, Config: &wsproto.Config{
				Extensions: wsproto.ExtensionsConfig{List: map[string]string{"@acme/lang": "", "@acme/go": "1.0.0"}},
			}},
			declaringDiscovery("lint"),
		},
		"a dependency that is missing": {
			&Request{Commands: []string{"build"}, Config: &wsproto.Config{}},
			&extension.DiscoveryResult{
				Extensions:   declaringDiscovery("lint").Extensions,
				Dependencies: []extension.GraphDependency{{Name: "@acme/dev", RequiredBy: []string{"@acme/lang"}}},
			},
		},
	}
	for name, test := range unknown {
		if err := refuseUndeclaredCommands(test.req, test.discovered); err != nil {
			t.Errorf("%s: refused %v: %v", name, test.req.Commands, err)
		}
	}

	// An extension that did not load may be the one that declares the command:
	// the refusal names it and its reason, as a failed run rather than a usage
	// error, and only for a command the loaded extensions do not declare.
	skipped := declaringDiscovery("lint")
	skipped.Skipped = []extensionmodel.SkippedExtension{{Ref: "./tools/acme", Reason: errors.New("bad manifest")}}
	err = refuseUndeclaredCommands(&Request{Commands: []string{"lint", "build"}}, skipped)
	const wantSkipped = "no loaded extension declares build; extension ./tools/acme did not load: bad manifest"
	if err == nil || err.Error() != wantSkipped {
		t.Fatalf("refusal with a skipped extension = %v, want %q", err, wantSkipped)
	}
	if code := protocolcli.ExitCodeForError(err); code != ExitError {
		t.Errorf("refusal with a skipped extension exits %d, want %d", code, ExitError)
	}
	if err := refuseUndeclaredCommands(&Request{Commands: []string{"lint"}}, skipped); err != nil {
		t.Errorf("declared lint refused beside a skipped extension: %v", err)
	}
}

// A run of an undeclared command close to a declared job command or to a core
// command is a usage error that names it as unknown with its closest commands,
// ties in name order, and suggests the command line with each one corrected.
// A transposition is one edit. A command close to none keeps the remedy of a
// missing extension, and so does a run where one undeclared command is close
// to none.
func TestRefuseUndeclaredCommands_SuggestsTheClosestCommand(t *testing.T) {
	t.Parallel()
	discovered := declaringDiscovery("build", "lint", "test", "tsc")
	for _, tc := range []struct {
		check    string
		commands []string
		want     string
		next     string
	}{
		{"a-mistyped-job-command-suggests-the-closest-job-command", []string{"tset"},
			"unknown command tset (did you mean test?)", "putnami test"},
		{"a-mistyped-job-command-suggests-the-closest-job-command", []string{"tst"},
			"unknown command tst (did you mean test or tsc?)", "putnami test"},
		{"a-mistyped-core-command-suggests-the-core-command", []string{"projcts"},
			"unknown command projcts (did you mean projects?)", "putnami projects"},
		{"several-mistyped-commands-suggest-the-corrected-run", []string{"lint", "tset", "biuld"},
			"unknown commands: tset (did you mean test?), biuld (did you mean build?)", "putnami lint,test,build"},
	} {
		spectest.Proves(t, "cli/impact-plan", "a-mistyped-command-suggests-the-closest", tc.check)
		err := refuseUndeclaredCommands(&Request{Commands: tc.commands}, discovered)
		if err == nil || err.Error() != tc.want {
			t.Errorf("refusal of %v = %v, want %q", tc.commands, err, tc.want)
			continue
		}
		if next := protocolcli.SuggestedNext(err); next != tc.next {
			t.Errorf("suggestion for %v = %q, want %q", tc.commands, next, tc.next)
		}
		if protocolcli.ExitCodeForError(err) != ExitUsage {
			t.Errorf("refusal of %v exits %d, want %d", tc.commands, protocolcli.ExitCodeForError(err), ExitUsage)
		}
	}

	spectest.Proves(t, "cli/impact-plan", "a-mistyped-command-suggests-the-closest", "a-command-close-to-none-keeps-the-extension-remedy")
	for _, commands := range [][]string{{"frobnicate"}, {"tset", "frobnicate"}} {
		err := refuseUndeclaredCommands(&Request{Commands: commands}, discovered)
		if err == nil || !strings.HasPrefix(err.Error(), "no extension of this workspace declares ") ||
			protocolcli.SuggestedNext(err) != "" {
			t.Errorf("refusal of %v = %v (next %q), want the extension remedy and no suggestion",
				commands, err, protocolcli.SuggestedNext(err))
		}
	}

	// An extension that did not load is still named with its reason.
	skipped := declaringDiscovery("test")
	skipped.Skipped = []extensionmodel.SkippedExtension{{Ref: "./tools/acme", Reason: errors.New("bad manifest")}}
	err := refuseUndeclaredCommands(&Request{Commands: []string{"tset"}}, skipped)
	if err == nil || err.Error() != "no loaded extension declares tset; extension ./tools/acme did not load: bad manifest" {
		t.Errorf("refusal beside a skipped extension = %v", err)
	}
}

// A run's refusal prints its suggestion under the message as "  Try: <next>"
// in a terminal, and in a structured output mode writes the failure envelope,
// whose error.next carries it, to the run's stdout.
func TestRun_PrintsTheSuggestionOfAMistypedCommand(t *testing.T) {
	spectest.Proves(t, "cli/impact-plan", "a-mistyped-command-suggests-the-closest", "the-suggestion-prints-as-try-and-travels-in-error-next")
	root := rootWithoutRepository(t)
	cfg := declaringWorkspace(t, root)
	const message = "unknown command tset (did you mean test?)"

	var stderr, stdout bytes.Buffer
	_, err := New().Run(context.Background(), Request{
		WorkspaceRoot: root, Config: cfg, Commands: []string{"tset"}, ErrorOut: &stderr, Stdout: &stdout,
	}, nil)
	if err == nil || err.Error() != message || protocolcli.SuggestedNext(err) != "putnami test" {
		t.Fatalf("Run error = %v (next %q), want %q suggesting putnami test", err, protocolcli.SuggestedNext(err), message)
	}
	if want := "putnami: " + message + "\n  Try: putnami test\n"; stderr.String() != want || stdout.Len() != 0 {
		t.Errorf("terminal report = stderr %q stdout %q, want stderr %q", stderr.String(), stdout.String(), want)
	}

	for _, mode := range []string{"json", "jsonl"} {
		stderr.Reset()
		stdout.Reset()
		_, _ = New().Run(context.Background(), Request{
			WorkspaceRoot: root, Config: cfg, Commands: []string{"tset"}, ErrorOut: &stderr, Stdout: &stdout,
			Global: GlobalFlags{Output: mode},
		}, nil)
		var envelope protocolcli.ResultV2
		if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
			t.Fatalf("%s envelope %q: %v", mode, stdout.String(), err)
		}
		if envelope.Status != protocolcli.StatusFailure || envelope.ExitCode != ExitUsage || envelope.Command != "tset" ||
			envelope.Error == nil || envelope.Error.Code != "usage" || envelope.Error.Next != "putnami test" ||
			envelope.Error.Message != message {
			t.Errorf("%s envelope = %s", mode, stdout.String())
		}
		if stderr.String() != "putnami: "+message+"\n" {
			t.Errorf("%s stderr = %q, want the message alone", mode, stderr.String())
		}
	}
}
