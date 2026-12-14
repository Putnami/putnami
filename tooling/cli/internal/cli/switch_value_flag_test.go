package cli

import (
	"reflect"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	"go.putnami.dev/protocol/features/spectest"
)

// serveWorkloadAliases are the alias tables of a process whose loaded serve
// command declares the serve workload, as the first-party extensions do.
func serveWorkloadAliases(t *testing.T) commandAliases {
	t.Helper()
	aliases, _ := processAliases(nil, false, workloadExtensions(map[string]string{"serve": extensionmodel.WorkloadServe}))
	return aliases
}

// `serve --watch=false` turned watch ON and left a stray "false" token. On a
// command whose traits declare the serve workload, whatever its name, it now
// turns the command's own watch flag off, as --no-watch does. A serve command
// that declares no workload owns no --no-watch: `--watch=false` only leaves
// watch off there, as on any other command.
func TestParseArgs_WatchFalseIsNoWatch(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "workload-lifecycle", "a-serve-workload-command-owns-no-watch")
	aliases, _ := processAliases(nil, false, workloadExtensions(map[string]string{"daemon": extensionmodel.WorkloadServe, "serve": ""}))
	for _, spelling := range []string{"--watch=false", "--no-watch"} {
		parsed := parseArgs([]string{"daemon", "--projects", "app", spelling}, aliases, nil)
		if parsed.Err != nil {
			t.Fatalf("%s: %v", spelling, parsed.Err)
		}
		if parsed.Global.Watch {
			t.Errorf("%s turned the global watch on", spelling)
		}
		if params := buildCommandParams(parsed.RawJobArgs); len(params) != 1 || params["watch"] != false {
			t.Errorf("%s: params = %v, want watch=false", spelling, params)
		}
	}
	parsed := parseArgs([]string{"serve", "--projects", "app", "--watch=false"}, aliases, nil)
	if parsed.Err != nil || parsed.Global.Watch || len(parsed.RawJobArgs) != 0 {
		t.Errorf("serve without the workload: watch=%v raw=%v err=%v, want watch off and no tokens", parsed.Global.Watch, parsed.RawJobArgs, parsed.Err)
	}
}

func TestParseArgs_SwitchTakesAnInlineBoolean(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args    []string
		verbose bool
		watch   bool
	}{
		{args: []string{"build", "--verbose=true"}, verbose: true},
		{args: []string{"build", "--verbose=false"}},
		{args: []string{"serve", "--watch=true"}, watch: true},
	} {
		parsed := parseArgs(tc.args, serveWorkloadAliases(t), nil)
		if parsed.Err != nil {
			t.Fatalf("%v: %v", tc.args, parsed.Err)
		}
		if parsed.Global.Verbose != tc.verbose || parsed.Global.Watch != tc.watch {
			t.Errorf("%v: verbose=%v watch=%v, want %v %v", tc.args, parsed.Global.Verbose, parsed.Global.Watch, tc.verbose, tc.watch)
		}
		if len(parsed.RawJobArgs) != 0 {
			t.Errorf("%v left tokens behind: %v", tc.args, parsed.RawJobArgs)
		}
	}
}

// Only a serve-workload command owns --no-watch, flat or through the group
// that runs it (group_default_positionals_test.go): elsewhere `--watch=false`
// leaves watch off and hands the job no undeclared --no-watch.
func TestParseArgs_WatchFalseOutsideServeOnlyLeavesWatchOff(t *testing.T) {
	t.Parallel()
	parsed := parseArgs([]string{"test", "--projects", "app", "--watch=false"}, commandAliases{}, nil)
	if parsed.Err != nil || parsed.Global.Watch || len(parsed.RawJobArgs) != 0 {
		t.Errorf("watch=%v raw=%v err=%v, want watch off and no tokens", parsed.Global.Watch, parsed.RawJobArgs, parsed.Err)
	}
}

// `--color=false` is `--no-color`, and the reverse: the pair are one switch.
func TestParseArgs_FalseOnAPairedSwitchIsItsOtherHalf(t *testing.T) {
	t.Parallel()
	for spelling, want := range map[string]bool{"--color=false": false, "--no-color=false": true} {
		parsed := parseArgs([]string{"build", spelling}, commandAliases{}, nil)
		if parsed.Err != nil || parsed.Global.Color == nil || *parsed.Global.Color != want {
			t.Errorf("%s: color=%v err=%v, want %v", spelling, parsed.Global.Color, parsed.Err, want)
		}
	}
}

func TestParseArgs_SwitchRefusesAnyOtherInlineValue(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"serve", "--watch=no"},
		{"build", "--verbose=1"},
		{"build", "--no-cache="},
	} {
		if parsed := parseArgs(args, serveWorkloadAliases(t), nil); parsed.Err == nil {
			t.Errorf("parseArgs(%v) should be a usage error", args)
		}
	}
}

// A token past the passthrough separator is the user's payload: it sets no
// global flag, an inline value there is never refused as a switch value, and
// the job receives it as spelled.
func TestParseArgs_PassthroughTokensReachTheJob(t *testing.T) {
	t.Parallel()
	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"run", "app", "--", "--verbose"}, []string{"--", "--verbose"}},
		{[]string{"run", "app", "--", "--watch=no"}, []string{"--", "--watch=no"}},
		{[]string{"run", "app", "--", "--help", "-v"}, []string{"--", "--help", "-v"}},
		{[]string{"run", "app", "--", "--projects", "x", "--output=json"}, []string{"--", "--projects", "x", "--output=json"}},
		{[]string{"run", "app", "--", "--", "--verbose"}, []string{"--", "--", "--verbose"}},
	}
	for _, tc := range cases {
		parsed := parseArgs(tc.args, commandAliases{}, nil)
		if parsed.Err != nil {
			t.Fatalf("parseArgs(%q) = %v", tc.args, parsed.Err)
		}
		if !reflect.DeepEqual(parsed.RawJobArgs, tc.want) {
			t.Errorf("parseArgs(%q).RawJobArgs = %q, want %q", tc.args, parsed.RawJobArgs, tc.want)
		}
		g := parsed.Global
		if g.Verbose || g.Watch || g.Help || g.Quiet || g.Output != "" || g.Projects != "app" {
			t.Errorf("parseArgs(%q) bound a payload token: %+v", tc.args, g)
		}
	}
	parsed := parseArgs([]string{"run", "app", "--verbose", "--", "--quiet"}, commandAliases{}, nil)
	if !parsed.Global.Verbose || parsed.Global.Quiet || !reflect.DeepEqual(parsed.RawJobArgs, []string{"--", "--quiet"}) {
		t.Errorf("a flag before the separator: %+v %q", parsed.Global, parsed.RawJobArgs)
	}
}

// A value-taking global flag never takes the separator as its value.
func TestParseArgs_ValueFlagBeforePassthroughHasNoValue(t *testing.T) {
	t.Parallel()
	parsed := parseArgs([]string{"build", "--projects", "--", "app"}, commandAliases{}, nil)
	if parsed.Err == nil || !strings.Contains(parsed.Err.Error(), "flag --projects requires a value") {
		t.Errorf("parseArgs = %v, want a usage error naming --projects", parsed.Err)
	}
}

// `serve <p> --watch false` and `-w false` read as `--watch=false` on a
// command that owns its watch flag: the switch takes no value, so the word
// stayed behind as a stray positional and the run was refused. A word that is
// no boolean keeps the old reading, and a command without the serve workload
// keeps it too.
func TestParseArgs_WatchTakesASpacedBooleanOnAServeWorkload(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "workload-lifecycle", "a-serve-workload-command-owns-no-watch")
	aliases := serveWorkloadAliases(t)
	for _, tc := range []struct {
		args  []string
		watch bool
		param any
	}{
		{args: []string{"serve", "/app", "--watch", "false"}, param: false},
		{args: []string{"serve", "/app", "-w", "off"}, param: false},
		{args: []string{"serve", "/app", "--watch", "true"}, watch: true},
		{args: []string{"serve", "/app", "-w", "1"}, watch: true},
	} {
		parsed := parseArgs(tc.args, aliases, nil)
		if parsed.Err != nil {
			t.Fatalf("%v: %v", tc.args, parsed.Err)
		}
		params := buildCommandParams(parsed.RawJobArgs)
		if parsed.Global.Watch != tc.watch || params["watch"] != tc.param || parsed.Global.Projects != "/app" {
			t.Errorf("%v: watch=%v params=%v projects=%q, want watch=%v param=%v", tc.args, parsed.Global.Watch, params, parsed.Global.Projects, tc.watch, tc.param)
		}
	}
	parsed := parseArgs([]string{"build", "--watch", "false"}, aliases, nil)
	if !parsed.Global.Watch {
		t.Errorf("build --watch false: the global watch is off, want the old reading on a command without the workload")
	}
}
