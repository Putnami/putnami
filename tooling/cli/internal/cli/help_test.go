package cli

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/runcredential"
)

type streamCaptureResult struct {
	data []byte
	err  error
}

func drainCapturedStream(r io.Reader) <-chan streamCaptureResult {
	done := make(chan streamCaptureResult, 1)
	go func() {
		data, err := io.ReadAll(r)
		done <- streamCaptureResult{data: data, err: err}
	}()
	return done
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	defer func() {
		os.Stdout = orig
		_ = w.Close()
		_ = r.Close()
	}()

	readDone := drainCapturedStream(r)

	fn()

	// Restore the process stream before closing the captured writer. The reader
	// must run concurrently with fn: waiting until after fn lets a sufficiently
	// large rendering fill the finite pipe buffer and block forever in Write.
	os.Stdout = orig
	if err := w.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	result := <-readDone
	if result.err != nil {
		t.Fatalf("read stdout: %v", result.err)
	}
	return string(result.data)
}

func TestCaptureStdout_DrainsConcurrently(t *testing.T) {
	want := strings.Repeat("x", 256*1024)
	got := captureStdout(t, func() {
		if _, err := io.WriteString(os.Stdout, want); err != nil {
			t.Fatalf("write stdout capacity probe: %v", err)
		}
	})
	if got != want {
		t.Fatalf("captured %d bytes, want %d", len(got), len(want))
	}
}

// captureStructuredHelp keeps direct help-renderer assertions in memory. The
// general captureStdout helper exercises the real process stream for tests
// which need it; these render checks only need the bytes emitted through the
// iox stdout seam.
func captureStructuredHelp(t *testing.T, fn func()) string {
	t.Helper()

	output, err := iox.CaptureStdout(func() error {
		fn()
		return nil
	})
	if err != nil {
		t.Fatalf("capture structured help: %v", err)
	}
	return output
}

func TestStructuredHelpCaptureMatchesProcessStdout(t *testing.T) {
	want := captureStdout(t, func() {
		printSubcommandHelp("workspace", "init", nil)
	})
	got := captureStructuredHelp(t, func() {
		printSubcommandHelp("workspace", "init", nil)
	})
	if got != want {
		t.Fatalf("in-memory structured-help capture changed rendered bytes:\n%s", firstGoldenDiff(want, got))
	}
}

func TestSortedExtensionFlags_Empty(t *testing.T) {
	t.Parallel()
	flags := map[string]extensionmodel.FlagDefinition{}
	names := sortedExtensionFlags(flags)
	if len(names) != 0 {
		t.Errorf("expected empty, got %v", names)
	}
}

func TestSortedExtensionFlags_Sorted(t *testing.T) {
	t.Parallel()
	flags := map[string]extensionmodel.FlagDefinition{
		"zoo":    {Type: "boolean"},
		"apple":  {Type: "string"},
		"banana": {Type: "number"},
	}
	names := sortedExtensionFlags(flags)
	if len(names) != 3 {
		t.Fatalf("expected 3 names, got %d", len(names))
	}
	if names[0] != "apple" || names[1] != "banana" || names[2] != "zoo" {
		t.Errorf("names = %v, want [apple banana zoo]", names)
	}
}

func TestAllFlagCategories_NotEmpty(t *testing.T) {
	t.Parallel()
	if len(flagCategoriesFromCatalog()) == 0 {
		t.Error("flagCategoriesFromCatalog() should not be empty")
	}

	// Verify expected categories exist
	found := make(map[string]bool)
	for _, cat := range flagCategoriesFromCatalog() {
		found[cat.Name] = true
		if len(cat.Flags) == 0 {
			t.Errorf("category %q has no flags", cat.Name)
		}
	}

	for _, name := range []string{"Common", "Project Selection", "Execution", "Output", "Advanced"} {
		if !found[name] {
			t.Errorf("missing category %q", name)
		}
	}
}

func TestRelatedCommands_CacheVerifyHasRelated(t *testing.T) {
	t.Parallel()
	if related := catalogRelated("cache verify"); len(related) == 0 {
		t.Error("cache verify should have at least one related command")
	}
	if related := catalogRelated("build"); related != nil {
		t.Errorf("build has related commands %v in the catalog, want only a vocabulary to relate a job command", related)
	}
}

func TestRelatedCommands_NonexistentCommand(t *testing.T) {
	t.Parallel()
	if related := catalogRelated("nonexistent"); related != nil {
		t.Errorf("nonexistent command has related commands %v, want none", related)
	}
}

func TestPrintSubcommandHelp_IncludesStructuredFlags(t *testing.T) {
	spectest.Proves(t, "cli/canonical-workspace-guidance", "generated-help", "command-help-includes-structured-and-extension-flags")
	output := captureStructuredHelp(t, func() {
		printSubcommandHelp("workspace", "init", nil)
	})

	if !strings.Contains(output, "putnami workspace init") {
		t.Fatal("expected workspace init header")
	}
	if !strings.Contains(output, "--project-path <path>") {
		t.Error("expected --project-path in structured help")
	}
	if !strings.Contains(output, "putnami init --project my-app --project-path apps/my-app") {
		t.Error("expected workspace init example")
	}
	if !strings.Contains(output, "--channel <channel>") {
		t.Error("expected --channel in structured help")
	}
	if !strings.Contains(output, "putnami init --project my-app --channel canary") {
		t.Error("expected workspace init channel example")
	}
	if !strings.Contains(output, "Global Options:") {
		t.Error("expected global options in structured help")
	}
}

func TestPrintJobCommandHelpForWorkspace_IncludesMergedExtensionFlags(t *testing.T) {
	spectest.Proves(t, "cli/canonical-workspace-guidance", "generated-help", "command-help-includes-structured-and-extension-flags")
	exts := []*extensionmodel.ExtensionDescription{
		{
			Name: "@putnami/cloud",
			Jobs: map[string]*extensionmodel.JobDefinition{
				"deploy": {
					Name:          "deploy",
					ExtensionName: "@putnami/cloud",
					Flags: map[string]extensionmodel.FlagDefinition{
						"environment": {
							Type:        "string",
							Description: "Deployment environment",
						},
						"confirm": {
							Type:        "boolean",
							Description: "Confirm deployment",
						},
					},
				},
			},
		},
	}

	var err error
	output := captureStructuredHelp(t, func() {
		err = printDeclaredJobCommandHelp("deploy", nil, exts, scopeOf("deploy"))
	})
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(output, "putnami deploy") {
		t.Fatal("expected deploy header")
	}
	if !strings.Contains(output, "--environment") || !strings.Contains(output, "Deployment environment") {
		t.Error("expected merged string flag in job help")
	}
	if !strings.Contains(output, "--confirm") || !strings.Contains(output, "Confirm deployment") {
		t.Error("expected merged boolean flag in job help")
	}
}

// TestMergedJobCommandHelpNamesTheExtensionsOfEachFlag pins that the help of
// a command the Go and TypeScript extensions both declare says which of them
// reads each flag: a flag one declares names it, a flag both describe
// differently gives one line per extension, and a flag both describe alike
// keeps its one description.
func TestMergedJobCommandHelpNamesTheExtensionsOfEachFlag(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/canonical-workspace-guidance", "generated-help", "merged-command-help-names-the-extensions-of-each-flag")
	lint := func(extension string, flags map[string]extensionmodel.FlagDefinition) *extensionmodel.ExtensionDescription {
		return &extensionmodel.ExtensionDescription{
			Name: extension,
			Jobs: map[string]*extensionmodel.JobDefinition{
				"lint": {Name: "lint", ExtensionName: extension, Flags: flags},
			},
		}
	}
	// helpLines renders the command flag lines `putnami lint --help` prints.
	helpLines := func(exts []*extensionmodel.ExtensionDescription) string {
		flags := jobCommandFlags("lint", exts)
		var out strings.Builder
		for _, name := range sortedExtensionFlags(flags) {
			out.WriteString(extensionFlagHelpLine(name, flags[name]) + "\n")
		}
		return out.String()
	}
	exts := []*extensionmodel.ExtensionDescription{
		lint("@putnami/typescript", map[string]extensionmodel.FlagDefinition{
			"fix":          {Type: "boolean", Default: true, Description: "Format the code and apply the linter's safe fixes"},
			"unsafe-fixes": {Type: "boolean", Default: false, Description: "Also apply Biome's unsafe fixes"},
			"remote-cache": {Type: "boolean", Description: "Use the shared cache"},
			"max":          {Type: "number", Description: "Max diagnostics to show"},
		}),
		lint("@putnami/go", map[string]extensionmodel.FlagDefinition{
			"fix":          {Type: "boolean", Default: true, Description: "Auto-fix issues where possible (golangci-lint only)"},
			"new":          {Type: "boolean", Default: false, Description: "Only lint new/changed code"},
			"remote-cache": {Type: "boolean", Description: "Use the shared cache"},
			"max":          {Type: "number", Description: "Max issues per linter"},
		}),
	}

	output := helpLines(exts)
	indent := "\n" + strings.Repeat(" ", len("  --fix, --no-fix  "))
	for _, want := range []string{
		"  --fix, --no-fix  @putnami/go: Auto-fix issues where possible (golangci-lint only)" + indent +
			"@putnami/typescript: Format the code and apply the linter's safe fixes (default: true)\n",
		"  --new  @putnami/go: Only lint new/changed code (default: false)\n",
		"  --unsafe-fixes  @putnami/typescript: Also apply Biome's unsafe fixes (default: false)\n",
		"  --remote-cache  Use the shared cache\n",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("lint help lacks %q:\n%s", want, output)
		}
	}

	// With a third extension, a flag two of them declare alike names both,
	// and one two of them describe differently gives a line to each.
	output = helpLines(append(exts, lint("@putnami/python", map[string]extensionmodel.FlagDefinition{
		"fix": {Type: "boolean", Default: true, Description: "Apply Ruff fixes"},
	})))
	maxIndent := "\n" + strings.Repeat(" ", len("  --max  "))
	for _, want := range []string{
		"  --remote-cache  @putnami/go, @putnami/typescript: Use the shared cache\n",
		"  --max  @putnami/go: Max issues per linter" + maxIndent + "@putnami/typescript: Max diagnostics to show\n",
		indent + "@putnami/python: Apply Ruff fixes" + indent + "@putnami/typescript: ",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("three-extension lint help lacks %q:\n%s", want, output)
		}
	}

	// A command one extension declares keeps its descriptions as written.
	output = helpLines(exts[1:2])
	if strings.Contains(output, "@putnami/") || !strings.Contains(output, "  --new  Only lint new/changed code (default: false)\n") {
		t.Errorf("the help of a command one extension declares names it:\n%s", output)
	}
}

// TestJobCommandHelpRefusesAnUndeclaredCommand pins that the help of a
// command no loaded extension declares is the usage error a run of it ends
// with, an alias expansion of several commands included.
func TestJobCommandHelpRefusesAnUndeclaredCommand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		command string
		scope   *helpScope
		want    string
	}{
		{"build", nil, "no extension of this workspace declares build;"},
		{"build", scopeOf("lint"), "no extension of this workspace declares build;"},
		{"lint,test,build", scopeOf("lint"), "no extension of this workspace declares test, build;"},
	} {
		err := printDeclaredJobCommandHelp(tc.command, nil, nil, tc.scope)
		if protocolcli.ExitCodeForError(err) != protocolcli.ExitUsage || !strings.Contains(err.Error(), tc.want) ||
			!strings.Contains(err.Error(), "putnami extensions install") {
			t.Errorf("help of %s = %v, want a usage error containing %q", tc.command, err, tc.want)
		}
	}
}

// TestJobCommandHelpSuggestsTheClosestCommand pins that the help of a mistyped
// command says what a run of it says: the command is unknown, the closest
// declared command is suggested.
func TestJobCommandHelpSuggestsTheClosestCommand(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/impact-plan", "a-mistyped-command-suggests-the-closest", "help-of-a-mistyped-command-suggests-the-same")
	exts := []*extensionmodel.ExtensionDescription{{
		Name: "@acme/lang",
		Jobs: map[string]*extensionmodel.JobDefinition{"lint": {Name: "lint"}, "test": {Name: "test"}},
	}}
	err := printDeclaredJobCommandHelp("tset", nil, exts, scopeOf("lint", "test"))
	if err == nil || err.Error() != "unknown command tset (did you mean test?)" ||
		protocolcli.SuggestedNext(err) != "putnami test" || protocolcli.ExitCodeForError(err) != protocolcli.ExitUsage {
		t.Fatalf("help of tset = %v (next %q), want the unknown-command usage error suggesting putnami test",
			err, protocolcli.SuggestedNext(err))
	}
	var stderr bytes.Buffer
	printCommandError(&stderr, err)
	if want := "putnami: unknown command tset (did you mean test?)\n  Try: putnami test\n"; stderr.String() != want {
		t.Errorf("help of tset prints %q, want %q", stderr.String(), want)
	}
}

func TestPrintSubcommandHelp_IncludesRootStructuredCommandHelp(t *testing.T) {
	tests := []struct {
		command string
		want    string
	}{
		{"install", "putnami install [--latest]"},
		{"scopes", "putnami scopes list [--output <format>]"},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			output := captureStructuredHelp(t, func() {
				printSubcommandHelp(tt.command, "", nil)
			})
			if !strings.Contains(output, tt.want) {
				t.Fatalf("expected root help for %q to contain %q, got:\n%s", tt.command, tt.want, output)
			}
			if !strings.Contains(output, "Related Commands:") {
				t.Errorf("expected related commands for %q", tt.command)
			}
		})
	}
}

func TestPrintSubcommandHelp_RootListsItsSubcommands(t *testing.T) {
	spectest.Proves(t, "cli/canonical-workspace-guidance", "a-bare-cache-runs-nothing",
		"root-help-lists-its-subcommands")
	tests := []struct {
		command string
		want    []string
	}{
		{"cache", []string{
			"Subcommands:",
			"  clean   Clear this repo's shared build cache\n",
			"  gc      Garbage-collect global caches to their budgets\n",
			"  verify  Verify cache determinism and restore equivalence\n",
		}},
		{"config", []string{"Subcommands:", "  show  Show effective configuration (default)\n"}},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			output := captureStructuredHelp(t, func() {
				printSubcommandHelp(tt.command, "", nil)
			})
			for _, want := range tt.want {
				if !strings.Contains(output, want) {
					t.Errorf("putnami %s --help lacks %q, got:\n%s", tt.command, want, output)
				}
			}
		})
	}
	leaf := captureStructuredHelp(t, func() {
		printSubcommandHelp("cache", "clean", nil)
	})
	if strings.Contains(leaf, "Subcommands:") {
		t.Errorf("putnami cache clean --help lists subcommands, got:\n%s", leaf)
	}
}

// deployVocabularyScope is the help scope of a workspace whose vocabulary
// declares deploy with the aliases d and D, and whose language extension
// declares deploy.
func deployVocabularyScope() *helpScope {
	dev := &extensionmodel.ExtensionDescription{Name: "@acme/dev", Verbs: []extensionmodel.VerbDefinition{
		{Name: "deploy", Description: "Deploy the project.", Aliases: []string{"d", "D"}},
	}}
	lang := &extensionmodel.ExtensionDescription{Name: "@acme/lang", Commands: map[string]string{"deploy": ""}}
	return helpScopeOf(&extension.DiscoveryResult{Extensions: []*extensionmodel.ExtensionDescription{lang, dev}}, nil)
}

func TestPrintHelpMarkdown_IncludesStructuredCommandDetails(t *testing.T) {
	output := captureStructuredHelp(t, func() {
		printHelpMarkdown(os.Stdout, deployVocabularyScope())
	})

	if !strings.Contains(output, "### `putnami workspace init`") {
		t.Fatal("expected workspace init markdown section")
	}
	if !strings.Contains(output, "`--project-path` <path>") {
		t.Error("expected workspace init flag in markdown help")
	}
	if !strings.Contains(output, "### `putnami projects create`") {
		t.Error("expected projects create markdown section")
	}
	if !strings.Contains(output, "`d`=deploy") || !strings.Contains(output, "`D`=deploy") {
		t.Error("expected the vocabulary's deploy aliases in markdown help")
	}
	if !strings.Contains(output, "| `putnami deploy` | Deploy the project |") {
		t.Error("expected the vocabulary's deploy verb in markdown help")
	}
	bare := captureStructuredHelp(t, func() { printHelpMarkdown(os.Stdout, nil) })
	if strings.Contains(bare, "## Aliases") || strings.Contains(bare, "`putnami deploy`") || !strings.Contains(bare, "No extension is loaded.") {
		t.Errorf("markdown help without an extension lists a job command or an alias:\n%s", bare)
	}
}

func TestPrintHelpMan_IncludesStructuredCommandDetails(t *testing.T) {
	output := captureStructuredHelp(t, func() {
		printHelpMan(os.Stdout, nil)
	})

	if !strings.Contains(output, ".SS workspace init") {
		t.Fatal("expected workspace init man section")
	}
	if !strings.Contains(output, ".B --project-path") {
		t.Error("expected workspace init flag in man help")
	}
	if !strings.Contains(output, ".SS projects create") {
		t.Error("expected projects create man section")
	}
}

// Serve's help offered `-w, --watch (default: true)` and no
// spelling that turns the flag off.
func TestExtensionFlagHelpLine_ListsTheNegationOfAFlagOnByDefault(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		flag extensionmodel.FlagDefinition
		want string
	}{
		{"watch", extensionmodel.FlagDefinition{Type: "boolean", Short: "-w", Default: true, Description: "Restart on changes"},
			"  -w, --watch, --no-watch  Restart on changes (default: true)"},
		{"race", extensionmodel.FlagDefinition{Type: "boolean", Default: false, Description: "Race detector"},
			"  --race  Race detector (default: false)"},
		{"port", extensionmodel.FlagDefinition{Type: "number", Default: 3000}, "  --port  port (default: 3000)"},
		{"fix", extensionmodel.FlagDefinition{Type: "boolean", Default: true, CIDefault: false, Description: "Apply fixes"},
			"  --fix, --no-fix  Apply fixes (default: true; false when CI is set)"},
	} {
		if got := extensionFlagHelpLine(tc.name, tc.flag); got != tc.want {
			t.Errorf("extensionFlagHelpLine(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A pin relaunch reads the custody level from the pinned CLI's top-level help
// (runcredential.AdvertisedCustodyLevel), so the help this CLI prints, in a
// workspace or outside one, must list the run credential's flag at this CLI's
// level. internal/launch's probe tests read a listing built from the same flag
// and description.
func TestTopLevelHelpAdvertisesTheCustodyLevel(t *testing.T) {
	t.Parallel()
	for _, scope := range []*helpScope{nil, {}} {
		level, listed := runcredential.AdvertisedCustodyLevel([]byte(renderHelp(scope)))
		if !listed || level != runcredential.CustodyLevel {
			t.Errorf("the top-level help (workspace scope %t) advertises custody level %d (flag listed %t), want %d",
				scope != nil, level, listed, runcredential.CustodyLevel)
		}
	}
}

// TestSupervisedVerbHelpListsItsSupervisorFlags pins that the help of a verb a
// supervisor runs describes each flag as the supervised invocation reads it:
// the supervisor's flag wins a name a member's job also declares, so `putnami
// serve --help` does not describe --port as a language's serve port, and a
// workspace that disables the supervisor keeps the jobs' flags.
func TestSupervisedVerbHelpListsItsSupervisorFlags(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/canonical-workspace-guidance", "generated-help", "a-supervised-verb-help-lists-its-supervisor-flags")
	exts := []*extensionmodel.ExtensionDescription{
		{
			Name:  "@acme/dev",
			Verbs: []extensionmodel.VerbDefinition{{Name: "serve", Description: "Serve.", Supervisor: "serve-up"}},
			Jobs: map[string]*extensionmodel.JobDefinition{
				"serve-up": {Name: "serve-up", ExtensionName: "@acme/dev", Flags: map[string]extensionmodel.FlagDefinition{
					"port": {Type: "number", Description: "Port of the selected project"},
				}},
			},
		},
		{
			Name: "@acme/lang",
			Jobs: map[string]*extensionmodel.JobDefinition{
				"serve": {Name: "serve", ExtensionName: "@acme/lang", Flags: map[string]extensionmodel.FlagDefinition{
					"port":       {Type: "number", Default: 3000, Description: "Port for the server"},
					"entrypoint": {Type: "string", Description: "Entry point to serve"},
				}},
			},
		},
	}
	help := func(cfg *wsproto.Config) string {
		var err error
		output := captureStructuredHelp(t, func() { err = printDeclaredJobCommandHelp("serve", cfg, exts, scopeOf("serve")) })
		if err != nil {
			t.Fatal(err)
		}
		return output
	}
	output := help(nil)
	if !strings.Contains(output, "  --port  Port of the selected project\n") || strings.Contains(output, "Port for the server") {
		t.Errorf("serve help does not describe --port as its supervisor reads it:\n%s", output)
	}
	if !strings.Contains(output, "  --entrypoint  Entry point to serve\n") {
		t.Errorf("serve help lost a member job's flag:\n%s", output)
	}
	output = help(&wsproto.Config{Disable: &wsproto.DisableConfig{Extensions: []string{"@acme/dev"}}})
	if !strings.Contains(output, "Port for the server") {
		t.Errorf("serve help with its supervisor disabled does not give the job's --port:\n%s", output)
	}
}
