package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cmderr"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// What the single validation pass rejects and what it must keep accepting.
//
// An earlier test deliberately left invalid input unpinned; this change
// alters that. These are the rows that replace it. The complementary guarantee —
// that a VALID invocation still parses to the same tokens, and therefore to the
// same cache keys — lives in parse_acceptance_test.go and
// parse_key_stability_test.go.

// TestValidateStructuredFlags_RejectsUndeclaredFlag covers the hard-rejection
// half of the strictness policy: a built-in structured command is authoritative
// about its own flags, so a typo cannot be an extension's flag and is rejected
// with the accepted list.
func TestValidateStructuredFlags_RejectsUndeclaredFlag(t *testing.T) {
	t.Parallel()
	err := validateStructuredFlags("projects", "create", []string{"my-app", "--templat", "typescript-web"}, nil)
	if err == nil {
		t.Fatal("a misspelled --template should be rejected")
	}
	if !errors.Is(err, cmderr.ErrUsage) {
		t.Errorf("error = %v, want a usage-classified error", err)
	}
	if !strings.Contains(err.Error(), "--templat") || !strings.Contains(err.Error(), "--template") {
		t.Errorf("error %q should name both the typo and the accepted flags", err)
	}
}

// TestValidateStructuredFlags_AcceptsDeclaredAndGlobalFlags is the other half:
// everything a valid invocation can legitimately carry still passes.
func TestValidateStructuredFlags_AcceptsDeclaredAndGlobalFlags(t *testing.T) {
	t.Parallel()
	cases := []struct {
		root, sub string
		args      []string
	}{
		{"projects", "create", []string{"my-app", "--template", "x", "--path", "apps/x", "--force"}},
		{"projects", "sync", []string{"--prune", "--skip-install"}},
		{"projects", "tag", []string{"my-app", "web", "--set"}},
		{"upgrade", "", []string{"--from-source", "--global"}},
		{"install", "", []string{"--latest"}},
		{"extensions", "install", []string{"@putnami/go", "--latest"}},
		// Cross-platform materialization must survive the strict pass,
		// including the inline spelling the global parser normalizes away.
		{"extensions", "install", []string{"--platform", "linux/amd64", "--dest", "./.gen/warm"}},
		{"extensions", "install", []string{"--platform=linux/amd64", "--dest=./.gen/warm"}},
		{"templates", "validate", []string{"./my-template/"}},
		{"templates", "test", []string{"--keep", "--skip-build"}},
		{"templates", "package", []string{"--version", "1.2.3", "--stable"}},
		{"extensions", "validate", []string{"./my-extension/"}},
		{"cli", "use", []string{"0.1.0", "-g"}},
		{"doctor", "", []string{"--project", "@putnami/cli"}},
		// Globals are always accepted alongside a command's own flags.
		{"projects", "list", []string{"--output=jsonl", "--quiet"}},
		{"cache", "clean", []string{"--all"}},
		// A bare root resolves through DefaultSub, so it inherits that
		// subcommand's flags rather than looking flag-free.
		{"version", "", []string{"--scope", "libs"}},
		// "init" shares "workspace init"'s documentation, and therefore its flags.
		{"init", "", []string{"--extension", "go", "--force"}},
	}
	for _, tc := range cases {
		if err := validateStructuredFlags(tc.root, tc.sub, tc.args, nil); err != nil {
			t.Errorf("validateStructuredFlags(%q, %q, %v): %v", tc.root, tc.sub, tc.args, err)
		}
	}
}

func TestValidateStructuredFlags_RejectsRemovedPreOSSAliases(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		root string
		args []string
	}{
		{root: "upgrade", args: []string{"--putnami-version", "1.2.3"}},
		{root: "upgrade", args: []string{"--local"}},
		{root: "pin", args: []string{"--unpin"}},
	} {
		if err := validateStructuredFlags(tc.root, "", tc.args, nil); err == nil {
			t.Errorf("validateStructuredFlags(%q, %v) accepted a removed pre-OSS alias", tc.root, tc.args)
		}
	}
}

// TestValidateStructuredFlags_LeavesUnknownPathsAlone keeps the rejection
// provable: when the catalog does not know the exact path, it cannot prove a
// flag wrong, so it must not guess.
func TestValidateStructuredFlags_LeavesUnknownPathsAlone(t *testing.T) {
	t.Parallel()
	if err := validateStructuredFlags("context", "uncataloged", []string{"--check"}, nil); err != nil {
		t.Errorf("an unknown catalog path must stay lenient: %v", err)
	}
	if err := validateStructuredFlags("context", "pack", []string{"--project", "web"}, nil); err != nil {
		t.Errorf("context pack declares --project: %v", err)
	}
	if err := validateStructuredFlags("cloud", "deploy", []string{"--env", "prod"}, nil); err != nil {
		t.Errorf("an extension group is not a built-in path: %v", err)
	}
}

// TestValidateStructuredFlags_RejectsTheDeletedContextFlags pins that the
// context commands lost their writers without a transition: `context pack
// --check` and every spelling of `context map --print` are unknown flags,
// while the global selection and output flags stay accepted.
func TestValidateStructuredFlags_RejectsTheDeletedContextFlags(t *testing.T) {
	spectest.Proves(t, "cli/context-discovery", "generated-context", "the-check-flag-is-unknown")
	spectest.Proves(t, "cli/context-discovery", "workspace-map", "the-print-flag-is-unknown")
	t.Parallel()
	for _, tc := range []struct {
		sub  string
		args []string
		flag string
	}{
		{sub: "pack", args: []string{"--check"}, flag: "--check"},
		{sub: "pack", args: []string{"--project", "web", "--check"}, flag: "--check"},
		{sub: "map", args: []string{"--print"}, flag: "--print"},
		{sub: "map", args: []string{"--print=json"}, flag: "--print"},
		{sub: "map", args: []string{"--print", "json"}, flag: "--print"},
	} {
		err := validateStructuredFlags("context", tc.sub, tc.args, nil)
		if err == nil || !errors.Is(err, cmderr.ErrUsage) || !strings.Contains(err.Error(), tc.flag) {
			t.Errorf("context %s %v = %v, want a usage error naming %s", tc.sub, tc.args, err, tc.flag)
		}
	}
	for _, args := range [][]string{{"--projects", "web,api"}, {"--impacted"}, {"--output=json"}} {
		if err := validateStructuredFlags("context", "map", args, nil); err != nil {
			t.Errorf("context map %v is rejected: %v", args, err)
		}
	}
}

// TestParseArgs_BuiltInRejectsUnreadPassthrough pins that a built-in command,
// which reads no passthrough, rejects a "--", so no payload token reaches a
// handler that would read it as one of its own flags.
func TestParseArgs_BuiltInRejectsUnreadPassthrough(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"cli", "use", "--", "--global"},
		{"tree", "fingerprint", "--", "--help"},
		{"templates", "package", "--", "--stable"},
		{"upgrade", "--", "--from-source"},
		{"upgrade", "1.2.3", "--", "--from-source"},
		{"init", "--", "--force"},
		{"projects", "sync", "--", "--prune"},
		{"help", "--", "--man"},
	} {
		parsed := parseArgs(args, commandAliases{}, nil)
		if !errors.Is(parsed.Err, cmderr.ErrUsage) || !strings.Contains(parsed.Err.Error(), "takes no arguments after --") {
			t.Errorf("parseArgs(%q).Err = %v, want the passthrough usage error", args, parsed.Err)
		}
	}
	extension := []string{"change", "language", "files", "--", "--not-a-flag"}
	parsed := parseArgs(extension, commandAliases{}, map[string]bool{"change": true})
	if parsed.Err != nil || !slices.Equal(parsed.RawJobArgs, []string{"files", "--", "--not-a-flag"}) {
		t.Errorf("parseArgs(%q) = %q, %v; an extension command keeps its passthrough", extension, parsed.RawJobArgs, parsed.Err)
	}
}

// TestValidateStructuredFlags_IgnoresNegativeNumbers keeps a positional that
// merely starts with a dash out of the flag vocabulary.
func TestValidateStructuredFlags_IgnoresNegativeNumbers(t *testing.T) {
	t.Parallel()
	if err := validateStructuredFlags("config", "set", []string{"retries", "-5"}, nil); err != nil {
		t.Errorf("-5 is a value, not a flag: %v", err)
	}
}

// TestParseArgs_RejectsUndeclaredStructuredFlag wires the rejection through the
// real entry point, and proves --help still works on the same bad invocation.
func TestParseArgs_RejectsUndeclaredStructuredFlag(t *testing.T) {
	t.Parallel()
	if parsed := parseArgs([]string{"projects", "create", "app", "--bogus"}, commandAliases{}, nil); parsed.Err == nil {
		t.Fatal("an undeclared built-in flag should be a usage error")
	}
	if parsed := parseArgs([]string{"projects", "create", "app", "--bogus", "--help"}, commandAliases{}, nil); parsed.Err != nil {
		t.Fatalf("--help must survive a malformed invocation: %v", parsed.Err)
	}
}

// TestParseArgs_JobCommandFlagsStayLenient is the counterweight: a job command's
// flags come from manifests, so parseArgs must not reject them. The warning
// window is applied later, where the manifests are known.
func TestParseArgs_JobCommandFlagsStayLenient(t *testing.T) {
	t.Parallel()
	parsed := parseArgs([]string{"build", "--some-extension-flag", "value"}, commandAliases{}, nil)
	if parsed.Err != nil {
		t.Fatalf("job command flags must not be rejected at parse time: %v", parsed.Err)
	}
	if len(parsed.RawJobArgs) != 2 {
		t.Errorf("RawJobArgs = %v, want the tokens untouched", parsed.RawJobArgs)
	}
}

// TestParseArgs_RejectsUnparseableGlobalValues threads the two demonstrated
// silent failures through parseArgs itself.
func TestParseArgs_RejectsUnparseableGlobalValues(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"build", "--retry", "bogus"},
		{"build", "--max-parallel", "bogus"},
		{"build", "--max-parallel"},
	} {
		if parsed := parseArgs(args, commandAliases{}, nil); parsed.Err == nil {
			t.Errorf("parseArgs(%v) should be a usage error", args)
		}
	}
}

// TestParseArgs_EmptyCommandListIsAUsageError covers a spelling that used to
// panic: every comma segment blank left parseArgs indexing commands[0].
func TestParseArgs_EmptyCommandListIsAUsageError(t *testing.T) {
	t.Parallel()
	if parsed := parseArgs([]string{","}, commandAliases{}, nil); parsed.Err == nil {
		t.Fatal(`parseArgs(",") should be a usage error`)
	}
}

// --- undeclared flags ---

func boolFlagDef() extensionmodel.FlagDefinition  { return proto.FlagDefinition{Type: "boolean"} }
func valueFlagDef() extensionmodel.FlagDefinition { return proto.FlagDefinition{Type: "string"} }

func TestRejectUndeclaredFlags_IsAUsageError(t *testing.T) {
	t.Parallel()
	declared := map[string]extensionmodel.FlagDefinition{"minify": boolFlagDef()}
	err := rejectUndeclaredFlags("build", []string{"--minify", "--mnify"}, declared, false)
	if !errors.Is(err, cmderr.ErrUsage) {
		t.Fatalf("rejectUndeclaredFlags = %v, want a usage error", err)
	}
	for _, want := range []string{"flag --mnify is not declared by `build`", "Accepted: --minify"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should contain %q", err, want)
		}
	}
}

func TestUndeclaredFlags_AcceptKnownShapes(t *testing.T) {
	t.Parallel()
	declared := map[string]extensionmodel.FlagDefinition{
		"minify": boolFlagDef(),
		"target": valueFlagDef(),
		"token":  {Type: "string", Short: "t"},
		"config": {Type: "string", Short: "-c"},
	}
	cases := [][]string{
		{"--minify"},
		{"--target=wasm"},
		{"--target", "wasm"},
		// Short aliases are manifest-declared spellings even though the map is
		// keyed by the long flag name.
		{"-t", "secret"},
		{"-c=config.json"},
		// buildCommandParams maps --no-minify onto the declared "minify" flag, so
		// the negation is a use of a declared flag, not an unknown one.
		{"--no-minify"},
		// CLI-wide globals are never an extension's business.
		{"--verbose", "--projects", "x"},
		// Passthrough is the user's payload.
		{"--", "--anything", "-x"},
		// A positional is not a flag.
		{"@putnami/cli"},
	}
	for _, args := range cases {
		if err := rejectUndeclaredFlags("build", args, declared, false); err != nil {
			t.Errorf("rejectUndeclaredFlags(%v) = %v, want nil", args, err)
		}
	}
}

// The core reads --channel, --baseline-channel, --inherit-channel, --reuse-channel,
// --reuse-source-revision, --visibility and --scope from a publication, and
// --env and --release from a command whose traits declare consumesReleaseSet:
// it reads them without a manifest declaring them, because the coordinator that
// consumes them is the CLI. Without this exemption every release-set publish
// would be refused for the exact flag it requires.
func TestUndeclaredFlagsExemptCoreJobFlags(t *testing.T) {
	t.Parallel()
	cases := [][]string{
		{"--channel", "canary"},
		{"--channel=canary,next"},
		{"--baseline-channel", "canary"},
		{"--baseline-channel=canary"},
		{"--inherit-channel", "stage-1"},
		{"--inherit-channel=stage-1"},
		{"--reuse-channel", "pr-7"},
		{"--reuse-channel=pr-7"},
		{"--reuse-source-revision", strings.Repeat("a", 40)},
		{"--reuse-source-revision=" + strings.Repeat("a", 40)},
		{"--visibility", "public"},
		{"--scope", "typescript"},
	}
	for _, args := range cases {
		if unknown := undeclaredFlags(args, nil, false); len(unknown) != 0 {
			t.Errorf("undeclaredFlags(%v) = %v, want none", args, unknown)
		}
	}
	// --env and --release are exempt only for a release-set consumer, or for a
	// task that declares the flag and reads it itself.
	for _, args := range [][]string{{"--env", "production"}, {"--env=production"}, {"--release", "rs_" + strings.Repeat("a", 64)}} {
		if unknown := undeclaredFlags(args, nil, true); len(unknown) != 0 {
			t.Errorf("a release-set consumer: undeclaredFlags(%v) = %v, want none", args, unknown)
		}
		if unknown := undeclaredFlags(args, nil, false); len(unknown) != 1 {
			t.Errorf("no release-set consumer: undeclaredFlags(%v) = %v, want one", args, unknown)
		}
		declared := map[string]extensionmodel.FlagDefinition{flagBaseName(args[0]): valueFlagDef()}
		if unknown := undeclaredFlags(args, declared, false); len(unknown) != 0 {
			t.Errorf("a task that declares it: undeclaredFlags(%v) = %v, want none", args, unknown)
		}
	}
	// The exemption is exact: a neighboring spelling is still undeclared.
	if unknown := undeclaredFlags([]string{"--channels", "canary"}, nil, true); len(unknown) != 1 {
		t.Errorf("undeclaredFlags(--channels) = %v, want one", unknown)
	}
}

// A run reads --env and --release only when one of its commands declares the
// consumesReleaseSet trait in the extensions that discovery loaded. The flag
// validator reads that trait, never the command's name: a deploy without it
// refuses --env as undeclared, so a deployment that would ignore the flag
// never runs.
func TestARunWithoutAReleaseSetConsumerRefusesTheReleaseSetFlags(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/deploy-environments", "deploy-follows-the-environment-channel", "release-set-flags-are-refused-without-a-consumer")
	discovered := func(traits extensionmodel.CommandTraits) *extension.DiscoveryResult {
		return &extension.DiscoveryResult{Extensions: []*extensionmodel.ExtensionDescription{{
			Name: "@test/rollout", Jobs: map[string]*extensionmodel.JobDefinition{"deploy": {Traits: traits}},
		}}}
	}
	parsed := parseArgs([]string{"deploy", "--env", "production"}, commandAliases{}, nil)
	if parsed.Err != nil {
		t.Fatal(parsed.Err)
	}
	for _, tc := range []struct {
		name    string
		traits  extensionmodel.CommandTraits
		refused bool
	}{
		{name: "a deploy that consumes the release set", traits: extensionmodel.CommandTraits{ConsumesReleaseSet: true}},
		{name: "a deploy that declares only a cloud side effect", traits: extensionmodel.CommandTraits{SideEffects: extensionmodel.SideEffectsCloud}, refused: true},
	} {
		var stderr strings.Builder
		err := commandFlagValidator(parsed, &stderr)(discovered(tc.traits), parsed.Global)
		if refused := errors.Is(err, cmderr.ErrUsage); refused != tc.refused || !tc.refused && err != nil {
			t.Fatalf("%s: validator = %v, want a usage error: %v", tc.name, err, tc.refused)
		}
		if named := strings.Contains(stderr.String(), "flag --env is not declared by `deploy`"); named != tc.refused {
			t.Errorf("%s: stderr = %q, want the --env refusal: %v", tc.name, stderr.String(), tc.refused)
		}
	}
}

func TestUndeclaredFlags_ReportsEachFlagOnce(t *testing.T) {
	t.Parallel()
	assertStrings(t, "--a --b --a", undeclaredFlags([]string{"--a", "--b", "--a"}, nil, false), []string{"--a", "--b"})
	err := rejectUndeclaredFlags("build", []string{"--a", "--b", "--a"}, nil, false)
	if err == nil || !strings.Contains(err.Error(), "flag --a is not declared by `build`") {
		t.Errorf("rejectUndeclaredFlags = %v, want it to name the first undeclared flag", err)
	}
}

// --- conflicting multi-command flags ---

func jobWithFlag(ext, name, flag string, def extensionmodel.FlagDefinition) *extensionmodel.JobDefinition {
	return &extensionmodel.JobDefinition{
		Name:          name,
		ExtensionName: ext,
		Flags:         map[string]extensionmodel.FlagDefinition{flag: def},
	}
}

func TestConflictingTaskFlags_NamesTheConflictingTasks(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "extension-manifests", "a-token-two-commands-read-differently-is-a-usage-error")
	jobMap := map[string][]*extensionmodel.JobDefinition{
		"build":   {jobWithFlag("@putnami/go", "build", "stable", boolFlagDef())},
		"publish": {jobWithFlag("@putnami/cloud", "publish", "stable", valueFlagDef())},
	}

	err := conflictingTaskFlags([]string{"build", "publish"}, jobMap, []string{"--stable"})
	if err == nil {
		t.Fatal("one token cannot carry two flag definitions")
	}
	for _, want := range []string{"--stable", "build", "publish"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should mention %q", err, want)
		}
	}
}

func TestConflictingTaskFlags_ADifferentDefaultIsNoConflict(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "extension-manifests", "a-different-default-is-no-conflict")
	off := boolFlagDef()
	off.Default, off.Description = false, "Generate TypeScript type declarations"
	on := boolFlagDef()
	on.Default, on.CIDefault, on.Description = true, true, "Type-check every file"
	jobs := map[string][]*extensionmodel.JobDefinition{
		"build": {jobWithFlag("@putnami/ts", "build", "types", off)},
		"test":  {jobWithFlag("@putnami/ts", "test", "types", on)},
	}
	if err := conflictingTaskFlags([]string{"test", "build"}, jobs, []string{"--types"}); err != nil {
		t.Errorf("declarations that differ only by default and description read the token alike: %v", err)
	}
}

func TestConflictingTaskFlags_SilentWhenCompatibleOrUnused(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "extension-manifests", "an-identical-or-unsupplied-flag-is-no-conflict")
	compatible := map[string][]*extensionmodel.JobDefinition{
		"build": {jobWithFlag("@putnami/go", "build", "stable", boolFlagDef())},
		"test":  {jobWithFlag("@putnami/ts", "test", "stable", boolFlagDef())},
	}
	if err := conflictingTaskFlags([]string{"build", "test"}, compatible, []string{"--stable"}); err != nil {
		t.Errorf("identical definitions are not a conflict: %v", err)
	}

	conflicting := map[string][]*extensionmodel.JobDefinition{
		"build":   {jobWithFlag("@putnami/go", "build", "stable", boolFlagDef())},
		"publish": {jobWithFlag("@putnami/cloud", "publish", "stable", valueFlagDef())},
	}
	// The conflict only matters when the flag is actually supplied…
	if err := conflictingTaskFlags([]string{"build", "publish"}, conflicting, []string{"--other"}); err != nil {
		t.Errorf("an unsupplied flag must not fail the run: %v", err)
	}
	// …and never for a single task, which has nothing to conflict with.
	if err := conflictingTaskFlags([]string{"build"}, conflicting, []string{"--stable"}); err != nil {
		t.Errorf("a single task cannot conflict with itself: %v", err)
	}
	// Passthrough is out of scope on this surface too.
	if err := conflictingTaskFlags([]string{"build", "publish"}, conflicting, []string{"--", "--stable"}); err != nil {
		t.Errorf("passthrough must never be validated: %v", err)
	}
}

// --- job flag values that begin with a hyphen ---

// renderParams binds rawArgs and lists the params as sorted "name=GoType(value)"
// entries, the form parse_key_stability_test.go pins, so a value's Go type is
// part of every assertion.
func renderParams(rawArgs []string) string {
	params := buildCommandParams(rawArgs)
	names := make([]string, 0, len(params))
	for name := range params {
		names = append(names, name)
	}
	sort.Strings(names)
	entries := make([]string, 0, len(names))
	for _, name := range names {
		entries = append(entries, fmt.Sprintf("%s=%T(%v)", name, params[name], params[name]))
	}
	return strings.Join(entries, " ")
}

// TestIsFlagValue pins the one shape predicate: the token after a flag is its
// value when it does not begin with a hyphen or when it holds whitespace.
func TestIsFlagValue(t *testing.T) {
	t.Parallel()
	for next, want := range map[string]bool{
		"scan":              true,
		"":                  true,
		"linux/amd64":       true,
		"--check --dry-run": true,
		"-x y":              true,
		"--a\t--b":          true,
		"--gate":            false,
		"-x":                false,
		"-1":                false,
		"-":                 false,
		"--":                false,
		"--port=3000":       false,
	} {
		if got := isFlagValue(next); got != want {
			t.Errorf("isFlagValue(%q) = %v, want %v", next, got, want)
		}
	}
}

// TestSplitInlineValues_KeepsAJobTokenWholeOnlyWhereTheSplitMisreadsIt pins
// which "--name=value" tokens a job command keeps whole, and that a global flag
// and every token of a built-in or command-group invocation are split. Tokens
// past the separator never reach splitInlineValues (parseGlobalFlags).
func TestSplitInlineValues_KeepsAJobTokenWholeOnlyWhereTheSplitMisreadsIt(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		args    []string
		jobArgs bool
		want    []string
	}{
		{"one hyphen word stays on its flag", []string{"--args=--gate"}, true, []string{"--args=--gate"}},
		{"a negative number stays on its flag", []string{"--port=-1"}, true, []string{"--port=-1"}},
		{"a spelling with whitespace is a value", []string{"--watch --port=3000"}, true, []string{"--watch --port=3000"}},
		{"a multi-word hyphen value splits", []string{"--args=--check --dry-run"}, true, []string{"--args", "--check --dry-run"}},
		{"a value holding = splits at the first =", []string{"--args=--port=3000 --watch"}, true, []string{"--args", "--port=3000 --watch"}},
		{"a plain value splits", []string{"--target=linux"}, true, []string{"--target", "linux"}},
		{"a multi-word plain value splits", []string{"--filter=a b"}, true, []string{"--filter", "a b"}},
		{"a global flag always splits", []string{"--projects=-odd"}, true, []string{"--projects", "-odd"}},
		{"a single-dash token never splits", []string{"-x=-1"}, true, []string{"-x=-1"}},
		{"a built-in or command-group invocation always splits", []string{"--args=--gate", "--watch --port=3000"}, false,
			[]string{"--args", "--gate", "--watch --port", "3000"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertStrings(t, "tokens", splitInlineValues(tc.args, tc.jobArgs), tc.want)
		})
	}
}

// TestBuildCommandParams_MultiWordValueBindsToTheFlagBefore pins the binding
// rule: a flag takes the next token when isFlagValue holds, on both sides of the
// passthrough separator, and a bare flag before a one-word hyphen token stays a
// switch.
func TestBuildCommandParams_MultiWordValueBindsToTheFlagBefore(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"multi-word hyphen value", []string{"--args", "--check --dry-run"}, "args=string(--check --dry-run)"},
		{"multi-word value after a single hyphen", []string{"--args", "-x y"}, "args=string(-x y)"},
		{"short spelling", []string{"-t", "-x y"}, "t=string(-x y)"},
		{"one hyphen word is a flag of its own", []string{"--args", "--gate"}, "args=bool(true) gate=bool(true)"},
		{"bare switch before a flag", []string{"--concurrent", "--update-snapshots"}, "concurrent=bool(true) update-snapshots=bool(true)"},
		{"inline one-word hyphen value", []string{"--args=--gate"}, "args=string(--gate)"},
		{"a negation takes no value", []string{"--no-args", "--check --dry-run"}, "args=bool(false) check --dry-run=bool(true)"},
		{"an inline value takes no second value", []string{"--args=x", "--check --dry-run"}, "args=string(x) check --dry-run=bool(true)"},
		{"a flag last takes no value", []string{"--args"}, "args=bool(true)"},
		{"a plain value", []string{"--args", "scan"}, "args=string(scan)"},
		{"a flag never takes the separator", []string{"--args", "--", "--check --dry-run"}, "=string(--check --dry-run) args=bool(true)"},
		{"past the separator a multi-word hyphen token is a value", []string{"--", "--args", "--check --dry-run"}, "=bool(true) args=string(--check --dry-run)"},
		{"past the separator a plain value binds", []string{"--", "--args", "scan"}, "=bool(true) args=string(scan)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := renderParams(tc.args); got != tc.want {
				t.Errorf("params = %s, want %s", got, tc.want)
			}
		})
	}
}

// TestJobFlagTokens_SkipEachValueTheBindingTakes pins the validation walk to the
// binding: it returns every flag token before the separator except a value the
// binding takes, and each flag it returns names a param the binding produced.
func TestJobFlagTokens_SkipEachValueTheBindingTakes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"--args", "--check --dry-run"}, []string{"--args"}},
		{[]string{"--args", "--gate"}, []string{"--args", "--gate"}},
		{[]string{"--args=--gate"}, []string{"--args=--gate"}},
		{[]string{"--args", "--watch --port=3000", "--minify"}, []string{"--args", "--minify"}},
		{[]string{"--no-args", "--check --dry-run"}, []string{"--no-args", "--check --dry-run"}},
		{[]string{"--args", "--check --dry-run", "--", "--x y"}, []string{"--args"}},
		{[]string{"-5", "-x y", "--z"}, []string{"--z"}},
	}
	for _, tc := range cases {
		got := jobFlagTokens(tc.args)
		assertStrings(t, strings.Join(tc.args, " "), got, tc.want)
		params := buildCommandParams(tc.args)
		for _, flag := range got {
			if _, ok := params[flagBaseName(flag)]; !ok {
				t.Errorf("%q: the walk returned %s, which the binding did not bind (%s)", tc.args, flag, renderParams(tc.args))
			}
		}
	}
}

// TestParseArgs_HyphenValueSpellingsBindAndRefuse drives each spelling of a
// hyphen-leading `--args` value through parseArgs, the binding, and the
// undeclared-flag check, against a `run` that declares only args.
func TestParseArgs_HyphenValueSpellingsBindAndRefuse(t *testing.T) {
	t.Parallel()
	declared := map[string]extensionmodel.FlagDefinition{"args": valueFlagDef()}
	cases := []struct {
		name        string
		argv        []string
		wantParams  string
		wantRefused []string
	}{
		{"separate multi-word value", []string{"run", ".", "--args", "--check --dry-run"}, "args=string(--check --dry-run)", nil},
		{"inline multi-word value", []string{"run", ".", "--args=--check --dry-run"}, "args=string(--check --dry-run)", nil},
		{"inline one-word value", []string{"run", ".", "--args=--gate"}, "args=string(--gate)", nil},
		{"inline value holding =", []string{"run", ".", "--args=--port=3000 --watch"}, "args=string(--port=3000 --watch)", nil},
		{"separate value with = after its first word", []string{"run", ".", "--args", "--watch --port=3000"}, "args=string(--watch --port=3000)", nil},
		{"separate one-word value is a flag", []string{"run", ".", "--args", "--gate"}, "args=bool(true) gate=bool(true)", []string{"--gate"}},
		{"separate value with = in its first word", []string{"run", ".", "--args", "--port=3000 --watch"}, "args=bool(true) port=string(3000 --watch)", []string{"--port"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			parsed := parseArgs(tc.argv, commandAliases{}, nil)
			if parsed.Err != nil {
				t.Fatalf("parseArgs(%q): %v", tc.argv, parsed.Err)
			}
			if parsed.Global.DryRun {
				t.Errorf("parseArgs(%q) read --dry-run inside the value as the global flag", tc.argv)
			}
			if got := renderParams(parsed.RawJobArgs); got != tc.wantParams {
				t.Errorf("params = %s, want %s", got, tc.wantParams)
			}
			assertStrings(t, strings.Join(tc.argv, " "), undeclaredFlags(parsed.RawJobArgs, declared, false), tc.wantRefused)
		})
	}
}

// TestConflictingTaskFlags_SkipOnlyTheValue pins that the conflict pass skips a
// multi-word value and still judges the flag after it.
func TestConflictingTaskFlags_SkipOnlyTheValue(t *testing.T) {
	t.Parallel()
	jobMap := map[string][]*extensionmodel.JobDefinition{
		"build":   {jobWithFlag("@putnami/go", "build", "stable", boolFlagDef())},
		"publish": {jobWithFlag("@putnami/cloud", "publish", "stable", valueFlagDef())},
	}
	if err := conflictingTaskFlags([]string{"build", "publish"}, jobMap, []string{"--args", "--check --dry-run", "--stable"}); err == nil {
		t.Error("a conflicting flag after a multi-word value must still fail")
	}
}

// --- one supplied token across the commands of a list ---

func flagDefWith(mutate func(*proto.FlagDefinition)) extensionmodel.FlagDefinition {
	def := proto.FlagDefinition{Type: "boolean"}
	mutate(&def)
	return def
}

// TestConflictingTaskFlags_DefaultOnlyDifferenceIsNotAConflict pins the rule:
// the token a person supplies carries one value, and each command of the list
// applies it under its own declaration. Two declarations that differ only by
// default (or description) take the same token alike; one that differs in what
// the token means does not.
func TestConflictingTaskFlags_DefaultOnlyDifferenceIsNotAConflict(t *testing.T) {
	t.Parallel()
	base := proto.FlagDefinition{Type: "boolean", Description: "first"}
	cases := []struct {
		name     string
		other    extensionmodel.FlagDefinition
		conflict bool
	}{
		{"a different default", flagDefWith(func(d *proto.FlagDefinition) { d.Default = true }), false},
		{"a different default and description", flagDefWith(func(d *proto.FlagDefinition) { d.Default = true; d.Description = "second" }), false},
		{"a different CI default", flagDefWith(func(d *proto.FlagDefinition) { d.CIDefault = false }), false},
		{"a different type", flagDefWith(func(d *proto.FlagDefinition) { d.Type = "string" }), true},
		{"different choices", flagDefWith(func(d *proto.FlagDefinition) { d.Choices = []string{"a", "b"} }), true},
		{"a different short alias", flagDefWith(func(d *proto.FlagDefinition) { d.Short = "-s" }), true},
		{"a different requirement", flagDefWith(func(d *proto.FlagDefinition) { d.Required = true }), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			jobMap := map[string][]*extensionmodel.JobDefinition{
				"build": {jobWithFlag("@putnami/ts", "build", "types", base)},
				"test":  {jobWithFlag("@putnami/ts", "test", "types", tc.other)},
			}
			err := conflictingTaskFlags([]string{"build", "test"}, jobMap, []string{"--types"})
			if tc.conflict {
				if err == nil {
					t.Fatal("declarations the token cannot carry one value to must conflict")
				}
				return
			}
			if err != nil {
				t.Fatalf("declarations that differ only by default must not conflict: %v", err)
			}
		})
	}
}

func TestConflictingTaskFlags_NamesTheCommandsToRunApart(t *testing.T) {
	t.Parallel()
	jobMap := map[string][]*extensionmodel.JobDefinition{
		"build":   {jobWithFlag("@putnami/go", "build", "stable", boolFlagDef())},
		"publish": {jobWithFlag("@putnami/cloud", "publish", "stable", valueFlagDef())},
	}
	err := conflictingTaskFlags([]string{"publish", "build"}, jobMap, []string{"--stable"})
	if err == nil {
		t.Fatal("a real conflict must still fail")
	}
	want := "flag --stable means different things to `publish` and `build`\n  Run them separately: `putnami publish <args>` then `putnami build <args>`, or drop the flag."
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err.Error(), want)
	}

	// The rest of the list stays with the first run, in the order typed.
	jobMap["lint"] = []*extensionmodel.JobDefinition{jobWithFlag("@putnami/ts", "lint", "fix", boolFlagDef())}
	err = conflictingTaskFlags([]string{"lint", "publish", "build"}, jobMap, []string{"--stable"})
	want = "flag --stable means different things to `publish` and `build`\n  Run them separately: `putnami lint,publish <args>` then `putnami build <args>`, or drop the flag."
	if err == nil || err.Error() != want {
		t.Errorf("error = %v, want %q", err, want)
	}
}

// typescriptGateJobs shapes the lint, test and build jobs like the TypeScript
// extension's manifest for the flags the template guidance writes: `types`
// differs by default and description only, `compile` is build's alone, and
// `compiler` is declared identically by both. The manifest itself is not read
// here: loading it would make this suite depend on the repository's files.
func typescriptGateJobs() map[string]*extensionmodel.JobDefinition {
	compiler := proto.FlagDefinition{Type: "string", Default: "auto", Choices: []string{"auto", "bun", "tsc"}}
	return map[string]*extensionmodel.JobDefinition{
		"lint": {Name: "lint", ExtensionName: "@putnami/typescript", Flags: map[string]extensionmodel.FlagDefinition{
			"fix": {Type: "boolean", Default: true},
		}},
		"test": {Name: "test", ExtensionName: "@putnami/typescript", Flags: map[string]extensionmodel.FlagDefinition{
			"types":    {Type: "boolean", Default: true, Description: "Type-check every TypeScript file of the project, tests included."},
			"coverage": {Type: "boolean", Default: true},
			"compiler": compiler,
		}},
		"build": {Name: "build", ExtensionName: "@putnami/typescript", Flags: map[string]extensionmodel.FlagDefinition{
			"types":    {Type: "boolean", Default: false, Description: "Generate TypeScript type declarations"},
			"compile":  {Type: "boolean", Default: false},
			"minify":   {Type: "boolean", Default: true},
			"compiler": compiler,
		}},
	}
}

// TestCommandListBindsEachCommandsOwnDefault parses commands like the ones the
// TypeScript guidance writes, against the hand-made jobs above, then binds each
// command's value of `types` the way the run does (MergeParamLayers): an
// unsupplied flag keeps the command's own default, a supplied token sets every
// command. TestTemplateGuidanceCommandsPassTheParser repeats it on the shipped
// manifest.
func TestCommandListBindsEachCommandsOwnDefault(t *testing.T) {
	t.Parallel()
	jobs := typescriptGateJobs()
	discovered := &extension.DiscoveryResult{Extensions: []*extensionmodel.ExtensionDescription{{
		Name: "@putnami/typescript",
		Jobs: jobs,
	}}}
	cases := []struct {
		argv     []string
		commands []string
		want     string // the `types` each command of commands binds, in order
	}{
		{[]string{"lint,test,build", "--projects", "p", "--types"}, []string{"test", "build"}, "bool(true) bool(true)"},
		{[]string{"lint,test,build", "--projects", "p"}, []string{"test", "build"}, "bool(true) bool(false)"},
		{[]string{"lint,test,build", "--projects", "p", "--types=false"}, []string{"test", "build"}, "string(false) string(false)"},
		{[]string{"lint,test,build", "--projects", "p", "--no-types"}, []string{"test", "build"}, "bool(false) bool(false)"},
		{[]string{"build", "--projects", "p", "--types", "--compile"}, []string{"build"}, "bool(true)"},
		{[]string{"lint,test,build", "--projects", "p", "--types", "--compile"}, []string{"test", "build"}, "bool(true) bool(true)"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.argv, " "), func(t *testing.T) {
			t.Parallel()
			parsed := parseArgs(tc.argv, commandAliases{}, nil)
			if parsed.Err != nil {
				t.Fatalf("parseArgs: %v", parsed.Err)
			}
			var stderr strings.Builder
			if err := commandFlagValidator(parsed, &stderr)(discovered, parsed.Global); err != nil {
				t.Fatalf("the template guidance command is refused: %v", err)
			}
			supplied := buildCommandParams(parsed.RawJobArgs)
			bound := make([]string, 0, len(tc.commands))
			for _, command := range tc.commands {
				got := cachekey.MergeParamLayers(nil, jobs[command], nil, &workspacemodel.Project{},
					"@putnami/typescript", command, nil, supplied)["types"]
				bound = append(bound, fmt.Sprintf("%T(%v)", got, got))
			}
			if got := strings.Join(bound, " "); got != tc.want {
				t.Errorf("types bound for %v = %s, want %s", tc.commands, got, tc.want)
			}
		})
	}
}

// plannedPhases returns, for each command of commands, the phases among
// watched that the command's own pipeline steps keep for the supplied
// params: each step's `if` evaluated on the params MergeParamLayers binds for
// that command, as the planner does.
func plannedPhases(ext *extensionmodel.ExtensionDescription, commands []string, supplied map[string]any, watched ...string) string {
	entries := make([]string, 0, len(commands))
	for _, command := range commands {
		job := ext.Jobs[command]
		params := cachekey.MergeParamLayers(nil, job, nil, &workspacemodel.Project{}, ext.Name, command, nil, supplied)
		var active []string
		for _, step := range job.PipelineSteps {
			if slices.Contains(watched, step.ID) && extensionmodel.EvaluateExpression(step.If, &extensionmodel.WhenContext{Params: params}) {
				active = append(active, step.ID)
			}
		}
		entries = append(entries, command+"["+strings.Join(active, " ")+"]")
	}
	return strings.Join(entries, " ")
}

// TestTemplateGuidanceCommandsPassTheParser runs the commands the TypeScript
// templates, the build-for-production skill and the README gate write, as
// written, against the SHIPPED typescript/extension/putnami.extension.json: each
// is accepted by the parse pass and the command-scoped validation, and the
// phases each command plans, from the manifest's own `if` expressions, show
// that an unsupplied flag keeps each command's default and a supplied token
// reaches every command. An edit of the manifest that makes a flag of the gate
// conflict, or reads a token differently, fails here.
//
// It reads the repository's manifest, so @putnami/cli-repository runs it, keyed
// on `**/putnami.extension.json`, and the CLI's own suite skips it.
func TestTemplateGuidanceCommandsPassTheParser(t *testing.T) {
	repotest.Require(t)
	t.Parallel()
	ext := extension.LoadExtensionFromDir(filepath.Join("..", "..", "..", "..", "typescript", "extension"), "/typescript/extension")
	if ext == nil {
		t.Fatal("typescript/extension/putnami.extension.json did not load")
	}
	discovered := &extension.DiscoveryResult{Extensions: []*extensionmodel.ExtensionDescription{ext}}
	gate := []string{"test", "build"}
	cases := []struct {
		argv     []string
		commands []string
		want     string
	}{
		{[]string{"lint,test,build", "--projects", "p"}, gate, "test[types] build[transpile types]"},
		{[]string{"lint,test,build", "--projects", "p", "--types"}, gate, "test[types] build[types]"},
		{[]string{"lint,test,build", "--projects", "p", "--types=false"}, gate, "test[] build[transpile types]"},
		{[]string{"lint,test,build", "--projects", "p", "--no-types"}, gate, "test[] build[transpile types]"},
		{[]string{"build", "--projects", "p", "--types", "--compile"}, []string{"build"}, "build[types compile]"},
		{[]string{"lint,test,build", "--projects", "p", "--types", "--compile"}, gate, "test[types] build[types compile]"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.argv, " "), func(t *testing.T) {
			t.Parallel()
			parsed := parseArgs(tc.argv, commandAliases{}, nil)
			if parsed.Err != nil {
				t.Fatalf("parseArgs: %v", parsed.Err)
			}
			var stderr strings.Builder
			if err := commandFlagValidator(parsed, &stderr)(discovered, parsed.Global); err != nil {
				t.Fatalf("the template guidance command is refused: %v", err)
			}
			got := plannedPhases(ext, tc.commands, buildCommandParams(parsed.RawJobArgs), "transpile", "types", "compile")
			if got != tc.want {
				t.Errorf("planned phases = %s, want %s", got, tc.want)
			}
		})
	}
}

// --- the one positional-promotion implementation ---

func TestPromoteProjectSelector(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		selector     string
		args         []string
		wantSelector string
		wantArgs     []string
	}{
		{"promotes a leading positional", "", []string{"@putnami/cli", "--target", "wasm"}, "@putnami/cli", []string{"--target", "wasm"}},
		{"promotes the dot selector", "", []string{"."}, ".", nil},
		{"leaves a leading flag alone", "", []string{"--target", "wasm"}, "", []string{"--target", "wasm"}},
		{"leaves a key=value token alone", "", []string{"a=b"}, "", []string{"a=b"}},
		// The unified rule: an explicit selector is never silently replaced.
		{"explicit --projects wins", "@putnami/cli", []string{"stray"}, "@putnami/cli", []string{"stray"}},
		{"--all wins", "*", []string{"stray"}, "*", []string{"stray"}},
		{"no args", "", nil, "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := GlobalFlags{Projects: tc.selector}
			got := promoteProjectSelector(&g, tc.args)
			if g.Projects != tc.wantSelector {
				t.Errorf("Projects = %q, want %q", g.Projects, tc.wantSelector)
			}
			assertStrings(t, "args", got, tc.wantArgs)
		})
	}
}

// TestPromoteProjectSelector_NeverMovesParams is the cache-key half of the
// unification: whether or not a leading positional is promoted, the params map
// buildCommandParams derives is identical, because a leading positional never
// becomes a param and never supplies a preceding flag's value.
func TestPromoteProjectSelector_NeverMovesParams(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"@putnami/cli"},
		{"@putnami/cli", "--target", "wasm"},
		{"@putnami/cli", "--minify"},
		{"@putnami/cli", "--minify", "--target=wasm"},
	} {
		promoted := GlobalFlags{}
		kept := GlobalFlags{Projects: "already-selected"}

		withPromotion := buildCommandParams(promoteProjectSelector(&promoted, args))
		withoutPromotion := buildCommandParams(promoteProjectSelector(&kept, args))

		if len(withPromotion) != len(withoutPromotion) {
			t.Fatalf("params differ for %v: %v vs %v", args, withPromotion, withoutPromotion)
		}
		for name, value := range withPromotion {
			if withoutPromotion[name] != value {
				t.Errorf("params[%q] = %v with promotion, %v without (args %v)", name, value, withoutPromotion[name], args)
			}
		}
	}
}

// TestStructuredCommandRefusesAJobFlagItDoesNotRead covers the job-only half of
// the strictness policy: a core command with a cataloged path refuses a
// job-only global flag its own entry does not declare, with a usage error that
// names the flag, and keeps accepting the ones it declares.
func TestStructuredCommandRefusesAJobFlagItDoesNotRead(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "command-catalog", "a-core-command-refuses-a-job-flag-it-does-not-read")

	refused := []struct {
		args []string
		flag string
	}{
		{[]string{"projects", "list", "--dry-run"}, "--dry-run"},
		{[]string{"projects", "list", "--serve-env", "-"}, "--serve-env"},
		{[]string{"projects", "list", "--watch"}, "--watch"},
		{[]string{"projects", "list", "-w"}, "--watch"},
		{[]string{"projects", "list", "--continue-on-error"}, "--continue-on-error"},
		{[]string{"cache", "verify", "--retry-failed"}, "--retry-failed"},
		{[]string{"cache", "verify", "--resource", "db=1"}, "--resource"},
		{[]string{"cache", "clean", "--dry-run"}, "--dry-run"},
		{[]string{"doctor", "--max-parallel", "2"}, "--max-parallel"},
	}
	for _, tc := range refused {
		parsed := parseArgs(tc.args, commandAliases{}, nil)
		if !errors.Is(parsed.Err, cmderr.ErrUsage) {
			t.Errorf("parseArgs(%v) error = %v, want a usage error", tc.args, parsed.Err)
			continue
		}
		for _, want := range []string{tc.flag, "does not take", "putnami help "} {
			if !strings.Contains(parsed.Err.Error(), want) {
				t.Errorf("parseArgs(%v) error = %q, want it to contain %q", tc.args, parsed.Err, want)
			}
		}
	}

	accepted := [][]string{
		{"projects", "sync", "--dry-run"},
		{"deps", "add", "--dry-run", "left-pad"},
		{"deps", "remove", "--dry-run", "left-pad"},
		{"upgrade", "--continue-on-error"},
		{"upgrade", "--dry-run"},
		{"doctor", "--profile", "production"},
		{"cache", "verify", "--exclude", "x"},
		{"cache", "verify", "--continue-on-error", "--retry", "2"},
		{"deps", "prune", "--dry-run"},
		{"deps", "rm", "--dry-run", "left-pad"},
		{"projects", "list", "--dry-run=false"},
		{"projects", "list", "--output", "json"},
	}
	for _, args := range accepted {
		if parsed := parseArgs(args, commandAliases{}, nil); parsed.Err != nil {
			t.Errorf("parseArgs(%v) error = %v, want none", args, parsed.Err)
		}
	}

	helped := parseArgs([]string{"projects", "list", "--dry-run", "--help"}, commandAliases{}, nil)
	if helped.Err != nil || !helped.Global.Help {
		t.Errorf("projects list --dry-run --help: err = %v, help = %v, want help with no error", helped.Err, helped.Global.Help)
	}
}

// TestStructuredCommandRefusesASelectionFlagItDoesNotRead covers the
// core-declared half of the strictness policy: a core command with a cataloged
// path refuses a project selection flag or --no-cache that its own entry does
// not declare, and keeps accepting the ones it declares and the flags every
// command takes.
func TestStructuredCommandRefusesASelectionFlagItDoesNotRead(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "command-catalog", "a-core-command-refuses-a-selection-flag-it-does-not-read")

	refused := []struct {
		args []string
		flag string
	}{
		{[]string{"telemetry", "on", "--impacted"}, "--impacted"},
		{[]string{"projects", "list", "--all"}, "--all"},
		{[]string{"projects", "list", "--projects", "api"}, "--projects"},
		{[]string{"projects", "list", "--baseline", "main"}, "--baseline"},
		{[]string{"sessions", "list", "--tag", "go"}, "--tag"},
		{[]string{"tree", "fingerprint", "--exclude-tag", "go"}, "--exclude-tag"},
		{[]string{"extensions", "install", "--no-cache"}, "--no-cache"},
		{[]string{"impact-plan", "lint", "--base", "main", "--impacted"}, "--impacted"},
		{[]string{"impact-plan", "lint", "--base", "main", "--baseline", "main"}, "--baseline"},
		{[]string{"impact-plan", "lint", "--base", "main", "--projects", "/apps/api"}, "--projects"},
		{[]string{"impact-plan", "lint", "--base", "main", "--all"}, "--all"},
		{[]string{"cache", "verify", "--no-cache"}, "--no-cache"},
		{[]string{"doctor", "--all"}, "--all"},
		{[]string{"deps", "add", "zod", "--impacted"}, "--impacted"},
		{[]string{"context", "pack", "--projects", "api"}, "--projects"},
	}
	for _, tc := range refused {
		parsed := parseArgs(tc.args, commandAliases{}, nil)
		if !errors.Is(parsed.Err, cmderr.ErrUsage) {
			t.Errorf("parseArgs(%v) error = %v, want a usage error", tc.args, parsed.Err)
			continue
		}
		for _, want := range []string{tc.flag, "does not take", "putnami help "} {
			if !strings.Contains(parsed.Err.Error(), want) {
				t.Errorf("parseArgs(%v) error = %q, want it to contain %q", tc.args, parsed.Err, want)
			}
		}
	}

	accepted := [][]string{
		{"impact-plan", "lint", "--base", "main", "--no-cache"},
		{"install", "--no-cache"},
		{"init", "--no-cache"},
		{"deps", "--tag", "go"},
		{"deps", "install", "--tag", "go", "--exclude-tag", "web", "--no-cache"},
		{"deps", "add", "zod", "--projects", "api", "--no-cache"},
		{"deps", "rm", "zod", "--projects", "api"},
		{"deps", "prune", "--projects", "api"},
		{"cache", "clean", "--all"},
		{"cache", "verify", "--impacted", "--baseline", "main", "--tag", "go", "--exclude-tag", "web"},
		{"context", "map", "--projects", "api", "--impacted", "--baseline", "main"},
		{"context", "pack", "--impacted"},
		{"doctor", "--projects", "api"},
		{"help", "--all"},
		// A bare root with no default subcommand answers a selection flag
		// with its subcommands; TestCacheDryRunIsRefusedAtParse keeps a
		// job-only flag refused there.
		{"cache", "--all"},
		{"tree", "--impacted"},
		{"projects", "list", "--output", "json", "--verbose", "--no-color"},
		{"projects", "list", "--providers", "install"},
	}
	for _, args := range accepted {
		if parsed := parseArgs(args, commandAliases{}, nil); parsed.Err != nil {
			t.Errorf("parseArgs(%v) error = %v, want none", args, parsed.Err)
		}
	}
}

// TestParseArgs_ExtensionsInstallAcceptsChannel checks that `extensions
// install` accepts --channel, as init does.
func TestParseArgs_ExtensionsInstallAcceptsChannel(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"extensions", "install", "--channel", "canary", "@putnami/observe"},
		{"extensions", "install", "@putnami/observe", "--channel=canary"},
	} {
		if parsed := parseArgs(args, commandAliases{}, nil); parsed.Err != nil {
			t.Errorf("parseArgs(%v) = %v, want --channel accepted", args, parsed.Err)
		}
	}
}
