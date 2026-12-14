package cli

import (
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
)

// supervisedExtensions returns a vocabulary whose serve verb names serve-up,
// and a second extension that declares a serve job and its own, later,
// supervisor for the same verb.
func supervisedExtensions() []*extension.ExtensionDescription {
	dev := &extension.ExtensionDescription{
		Name:  "@acme/dev",
		Verbs: []extension.VerbDefinition{{Name: "serve", Description: "Serve.", Supervisor: "serve-up"}, {Name: "build", Description: "Build."}},
		Jobs: map[string]*extension.JobDefinition{
			"serve-up": {Name: "serve-up", ExtensionName: "@acme/dev", Flags: map[string]extension.FlagDefinition{"ready-timeout": {Type: "string"}}},
		},
	}
	lang := &extension.ExtensionDescription{
		Name:  "@acme/lang",
		Verbs: []extension.VerbDefinition{{Name: "serve", Description: "Lang serve.", Supervisor: "lang-up"}},
		Jobs: map[string]*extension.JobDefinition{
			"serve":   {Name: "serve", ExtensionName: "@acme/lang", Flags: map[string]extension.FlagDefinition{"inspect": {Type: "boolean"}}},
			"lang-up": {Name: "lang-up", ExtensionName: "@acme/lang"},
		},
	}
	return []*extension.ExtensionDescription{lang, dev}
}

// Only the verb typed alone, outside a member run, a preview and a placed
// run, reaches its supervisor; every other command line plans through the
// engine.
func TestSupervisorOf_RoutesOnlyTheVerbTypedAlone(t *testing.T) {
	spectest.Proves(t, "cli/supervised-serve-run", "the-bare-verb-runs-its-supervisor", "other-invocations-plan-through-the-engine")
	t.Parallel()
	extensions := supervisedExtensions()
	for _, tc := range []struct {
		name     string
		commands []string
		global   GlobalFlags
		cfg      *wsproto.Config
		want     bool
	}{
		{name: "the verb alone", commands: []string{"serve"}, want: true},
		{name: "the verb alone, placed locally", commands: []string{"serve"}, global: GlobalFlags{Where: "local"}, want: true},
		{name: "combined with another command", commands: []string{"build", "serve"}},
		{name: "a supervised member run", commands: []string{"serve"}, global: GlobalFlags{ServeEnv: "-"}},
		// Previews and placements reach the supervised path, which refuses
		// what it cannot honor (refuseSupervisedInvocation).
		{name: "a plan preview", commands: []string{"serve"}, global: GlobalFlags{Plan: true}, want: true},
		{name: "a dry run", commands: []string{"serve"}, global: GlobalFlags{DryRun: true}, want: true},
		{name: "a placed run", commands: []string{"serve"}, global: GlobalFlags{Where: "remote"}, want: true},
		{name: "a verb without a supervisor", commands: []string{"build"}},
		{name: "a disabled declarer", commands: []string{"serve"},
			cfg: &wsproto.Config{Disable: &wsproto.DisableConfig{Extensions: []string{"@acme/dev"}}}},
		{name: "a disabled supervisor command", commands: []string{"serve"},
			cfg: &wsproto.Config{Disable: &wsproto.DisableConfig{Jobs: []string{"@acme/dev:serve-up"}}}},
	} {
		got := supervisorOf(&ParsedArgs{Commands: tc.commands, Global: tc.global}, tc.cfg, extensions)
		if (got != nil) != tc.want {
			t.Errorf("%s: supervisor = %+v, want one: %v", tc.name, got, tc.want)
			continue
		}
		// The declarer is the first vocabulary by extension name, so @acme/dev
		// names serve-up and @acme/lang's lang-up never applies.
		if got != nil && (got.extension.Name != "@acme/dev" || got.command != "serve-up") {
			t.Errorf("%s: supervisor = %s %s, want @acme/dev serve-up", tc.name, got.extension.Name, got.command)
		}
	}
}

// The supervised invocation accepts the supervisor's flags and those of
// every job of the verb.
func TestVerbSupervisor_FlagSurface(t *testing.T) {
	spectest.Proves(t, "cli/supervised-serve-run", "the-bare-verb-runs-its-supervisor", "refusals-come-before-the-supervisor")
	t.Parallel()
	extensions := supervisedExtensions()
	supervisor := supervisorOf(&ParsedArgs{Commands: []string{"serve"}}, nil, extensions)
	flags := supervisor.flags(extensions)
	for _, name := range []string{"ready-timeout", "inspect"} {
		if _, ok := flags[name]; !ok {
			t.Errorf("flag %q missing from the supervised surface %v", name, flags)
		}
	}
	if err := rejectUndeclaredFlags("serve", []string{"--undeclared"}, flags, false); err == nil {
		t.Error("an undeclared flag was accepted")
	}
}

// The supervised path follows the interactive preview rules, refuses
// --impacted whatever the preview flags, refuses a placement off this machine,
// and refuses the verb inside its own supervisor.
func TestRefuseSupervisedInvocation(t *testing.T) {
	spectest.Proves(t, "cli/supervised-serve-run", "the-bare-verb-runs-its-supervisor", "refusals-come-before-the-supervisor")
	t.Parallel()
	plain := map[string]extension.FlagDefinition{"inspect": {Type: "boolean"}}
	withDryRun := map[string]extension.FlagDefinition{"dry-run": {Type: "boolean"}}
	for _, tc := range []struct {
		name      string
		global    GlobalFlags
		flags     map[string]extension.FlagDefinition
		inherited string
		refused   bool
	}{
		{name: "the verb alone", flags: plain},
		{name: "--plan", global: GlobalFlags{Plan: true}, flags: plain, refused: true},
		{name: "--dry-run undeclared", global: GlobalFlags{DryRun: true}, flags: plain, refused: true},
		{name: "--dry-run declared", global: GlobalFlags{DryRun: true}, flags: withDryRun},
		{name: "--impacted with a declared --dry-run", global: GlobalFlags{Impacted: true, DryRun: true}, flags: withDryRun, refused: true},
		{name: "--where remote", global: GlobalFlags{Where: "remote"}, flags: plain, refused: true},
		{name: "--where local", global: GlobalFlags{Where: "local"}, flags: plain},
		{name: "inside its supervisor", flags: plain, inherited: "serve", refused: true},
		{name: "inside another verb's supervisor", flags: plain, inherited: "run"},
	} {
		var stderr strings.Builder
		if got := refuseSupervisedInvocation(&stderr, tc.global, "serve", tc.flags, tc.inherited); got != tc.refused {
			t.Errorf("%s: refused = %v, want %v (%s)", tc.name, got, tc.refused, stderr.String())
		}
		if tc.refused && !strings.Contains(stderr.String(), "refused") {
			t.Errorf("%s: stderr = %q, want a refusal", tc.name, stderr.String())
		}
	}
}

// Whether a dry run reaches the supervisor reads the supervisor command's own
// flags: a job of the verb that declares dry-run never runs on this path, so
// its declaration does not let the supervisor run for real.
func TestRunVerbSupervisor_DryRunReadsOnlyTheSupervisorsFlags(t *testing.T) {
	spectest.Proves(t, "cli/supervised-serve-run", "the-bare-verb-runs-its-supervisor", "refusals-come-before-the-supervisor")
	t.Parallel()
	extensions := supervisedExtensions()
	extensions[0].Jobs["serve"].Flags["dry-run"] = extension.FlagDefinition{Type: "boolean"}
	parsed := &ParsedArgs{Commands: []string{"serve"}, Global: GlobalFlags{DryRun: true}}
	supervisor := supervisorOf(parsed, nil, extensions)
	var stderr strings.Builder
	code := (&App{}).runVerbSupervisor(t.Context(), parsed, nil, t.TempDir(), supervisor, nil, false, extensions, nil, &stderr, &stderr)
	if code != ExitUsage || !strings.Contains(stderr.String(), "--dry-run is refused") {
		t.Fatalf("exit = %d, stderr = %q; want the dry run refused", code, stderr.String())
	}
}

// A project written after a boolean flag is bound to the flag, so the
// selection would be the whole workspace: the supervised invocation refuses
// it before the supervisor starts. A boolean word stays the flag's value, a
// flag that takes a value keeps its word, and words after "--" are the jobs'.
func TestRefuseMisplacedSelectorNamesTheProjectFirst(t *testing.T) {
	spectest.Proves(t, "cli/supervised-serve-run", "the-bare-verb-runs-its-supervisor", "refusals-come-before-the-supervisor")
	t.Parallel()
	flags := map[string]extension.FlagDefinition{
		"kill-port":       {Type: "boolean"},
		"reset-databases": {Type: "boolean"},
		"race":            {Type: "boolean", Short: "r"},
		"entrypoint":      {Type: "string"},
		"port":            {Type: "number"},
	}
	for _, args := range [][]string{
		{"--kill-port", "@example/06-database"},
		{"--reset-databases", "--race", "/typescript/samples/06-database"},
		{"-r", "/app"},
	} {
		err := refuseMisplacedSelector("serve", args, flags, nil)
		if err == nil || !strings.Contains(err.Error(), "putnami serve "+args[len(args)-1]+" <flags>") {
			t.Errorf("refuseMisplacedSelector(%q) = %v, want the project named first", args, err)
		}
	}
	for _, args := range [][]string{
		{"--race", "false", "--reset-databases", "0"},
		{"--entrypoint", "./cmd/api", "--port", "4100"},
		{"--race", "--", "/app", "foo"},
		{"--no-race", "--reset-databases=true"},
	} {
		if err := refuseMisplacedSelector("serve", args, flags, nil); err != nil {
			t.Errorf("refuseMisplacedSelector(%q) = %v, want nothing refused", args, err)
		}
	}
}

// A word a boolean flag would take is named as the project first only when it
// reads as a selector: a path, an alias, a wildcard or a project's name or id.
// Any other word, such as a port typed after a switch, is said to be no
// boolean, never offered as a project.
func TestRefuseMisplacedSelectorNamesAWordForWhatItIs(t *testing.T) {
	spectest.Proves(t, "cli/supervised-serve-run", "supervisor-params-stop-at-the-separator", "a-misplaced-word-is-named-for-what-it-is")
	t.Parallel()
	flags := map[string]extension.FlagDefinition{
		"inspect": {Type: "boolean"},
		"race":    {Type: "boolean"},
	}
	isProject := func(word string) bool { return word == "billing" || word == "/svc/billing" }
	for _, args := range [][]string{
		{"--race", "billing"},
		{"--race", "app*"},
		{"--inspect", "./svc"},
	} {
		err := refuseMisplacedSelector("serve", args, flags, isProject)
		if err == nil || !strings.Contains(err.Error(), "putnami serve "+args[1]+" <flags>") {
			t.Errorf("refuseMisplacedSelector(%q) = %v, want the project named first", args, err)
		}
	}
	for _, args := range [][]string{
		{"--inspect", "9230"},
		{"--race", "maybe"},
	} {
		err := refuseMisplacedSelector("serve", args, flags, isProject)
		if err == nil || strings.Contains(err.Error(), "putnami serve "+args[1]) || !strings.Contains(err.Error(), "is not a boolean for the switch "+args[0]) {
			t.Errorf("refuseMisplacedSelector(%q) = %v, want the word said to be no boolean", args, err)
		}
	}
}

// The supervisor's params come from the words before "--": a word after it,
// even one that spells the supervisor's own flag, reaches its arguments only.
func TestSupervisorParamsStopAtTheSeparator(t *testing.T) {
	spectest.Proves(t, "cli/supervised-serve-run", "supervisor-params-stop-at-the-separator", "the-params-stop-at-the-separator")
	t.Parallel()
	flags := map[string]extension.FlagDefinition{
		"reset-databases": {Type: "boolean"},
		"port":            {Type: "number"},
	}
	parsed := &ParsedArgs{RawJobArgs: []string{"--reset-databases", "false", "--", "--reset-databases", "--port", "9"}}
	params := supervisorParams(parsed, flags)
	if params["reset-databases"] != "false" {
		t.Errorf("reset-databases = %#v, want the value typed before --", params["reset-databases"])
	}
	if _, set := params["port"]; set {
		t.Errorf("port = %#v, want no param from a word after --", params["port"])
	}
	if len(parsed.RawJobArgs) != 6 {
		t.Errorf("the arguments lost their words after --: %q", parsed.RawJobArgs)
	}
}

// The supervisor hands --no-cache and --fail-on-drift to every member run it
// starts: a member run that is not told --fail-on-drift warns on drift and
// serves, so the flag must reach it to keep the failure.
func TestAddSupervisorRunParams_HandsOverTheMemberRunGlobals(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "generated-output-drift", "a-local-serve-warns-on-drift-and-serves")
	t.Parallel()
	params := extension.ParamMap{}
	addSupervisorRunParams(params, &GlobalFlags{})
	if len(params) != 0 {
		t.Fatalf("no global set, params = %v", params)
	}
	addSupervisorRunParams(params, &GlobalFlags{NoCache: true, FailOnDrift: true})
	if params["no-cache"] != true || params["fail-on-drift"] != true {
		t.Fatalf("params = %v, want no-cache and fail-on-drift", params)
	}
}
