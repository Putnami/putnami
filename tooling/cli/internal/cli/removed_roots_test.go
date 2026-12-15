package cli

import (
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/commandmeta"
)

// TestRefuseRemovedCoreRootRefusesOnlyWhatNoExtensionDeclares holds the
// refusal to the roots that left the core, and to the workspaces where no
// extension declares that exact root as a command group or as a job.
func TestRefuseRemovedCoreRootRefusesOnlyWhatNoExtensionDeclares(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "command-catalog", "a-root-that-left-the-core-is-refused-unless-an-extension-declares-it")
	t.Parallel()
	jobs := func(name string) []*extensionmodel.ExtensionDescription {
		return []*extensionmodel.ExtensionDescription{{
			Name: "@example/delivery",
			Jobs: map[string]*extensionmodel.JobDefinition{name: {Name: name, ExtensionName: "@example/delivery"}},
		}}
	}
	for _, root := range removedCoreRoots {
		t.Run(root, func(t *testing.T) {
			t.Parallel()
			err := refuseRemovedCoreRoot(root, nil, nil)
			if protocolcli.ExitCodeForError(err) != protocolcli.ExitUsage {
				t.Fatalf("error = %v, want a usage error", err)
			}
			message := err.Error()
			if !strings.Contains(message, "`putnami "+root+"` is no longer a core command") ||
				!strings.Contains(message, commandmeta.CommandsThatLeftTheCoreURL) {
				t.Fatalf("message = %q, want the root and the reference that lists where it moved", message)
			}
			if successors, moved := removedRootSuccessors[root]; moved {
				// A root the core still serves under another spelling names it.
				if !strings.Contains(message, successors) {
					t.Fatalf("message = %q, want the new spelling %q", message, successors)
				}
			} else if !strings.Contains(message, "an extension may provide it") {
				t.Fatalf("message = %q, want the extension hint", message)
			}
			if strings.Contains(message, "@putnami/") || strings.Contains(message, "cloud") {
				t.Fatalf("message = %q names an extension", message)
			}
			// The refusal also fires outside a workspace, where no extension
			// is installed and `putnami extensions list` fails.
			if strings.Contains(message, "extensions list") || strings.Contains(message, " here") {
				t.Fatalf("message = %q assumes a workspace", message)
			}
			if err := refuseRemovedCoreRoot(root, map[string]bool{root: true}, nil); err != nil {
				t.Fatalf("an extension command group named %s is refused: %v", root, err)
			}
			if err := refuseRemovedCoreRoot(root, nil, jobs(root)); err != nil {
				t.Fatalf("an extension job named %s is refused: %v", root, err)
			}
			if err := refuseRemovedCoreRoot(root, map[string]bool{"other": true}, jobs("other")); err == nil {
				t.Fatalf("%s is accepted although no extension declares it", root)
			}
		})
	}
	for _, command := range []string{"lint", "build", "cloud", "typo", ""} {
		if err := refuseRemovedCoreRoot(command, nil, nil); err != nil {
			t.Errorf("%q is refused as a removed root: %v", command, err)
		}
	}
}

// TestRefuseRemovedComposeRootNamesServe pins the words a user who types the
// removed compose command reads: the serve verb that replaced it.
func TestRefuseRemovedComposeRootNamesServe(t *testing.T) {
	t.Parallel()
	err := refuseRemovedCoreRoot("compose", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "use `putnami serve <project>`") {
		t.Fatalf("error = %v, want the serve verb named", err)
	}
}

// TestRefuseRemovedDevRootNamesTheNewSpellings pins the words a user who types
// the deleted dev root reads: both new spellings, and no transition alias.
func TestRefuseRemovedDevRootNamesTheNewSpellings(t *testing.T) {
	t.Parallel()
	err := refuseRemovedCoreRoot("dev", nil, nil)
	if err == nil {
		t.Fatal("`putnami dev` is not refused")
	}
	for _, want := range []string{"`putnami extensions validate [path]`", "`putnami templates validate|test|package [path]`"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message = %q, want %q", err.Error(), want)
		}
	}
	for _, spelling := range [][]string{{"extensions", "validate"}, {"templates", "validate"}, {"templates", "test"}, {"templates", "package"}} {
		if parsed := parseArgs(spelling, commandAliases{}, nil); parsed.Err != nil || parsed.Commands[0] != spelling[0] || parsed.Subcommand != spelling[1] {
			t.Errorf("parseArgs(%v) = %v, %q, %v", spelling, parsed.Commands, parsed.Subcommand, parsed.Err)
		}
	}
}

// TestRefuseRemovedContributorRootNamesDoctorMachine pins the words a user who
// types the deleted contributor root reads: the core successor of
// machine-load, and the extension hint for the language check, which the core
// no longer serves under any spelling.
func TestRefuseRemovedContributorRootNamesDoctorMachine(t *testing.T) {
	t.Parallel()
	err := refuseRemovedCoreRoot("contributor", nil, nil)
	if err == nil {
		t.Fatal("`putnami contributor` is not refused")
	}
	for _, want := range []string{"`putnami doctor --machine`", "an extension may provide the language check"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message = %q, want %q", err.Error(), want)
		}
	}
	if strings.Contains(err.Error(), "change language") {
		t.Errorf("message = %q names a command only an extension serves", err.Error())
	}
	if parsed := parseArgs([]string{"doctor", "--machine"}, commandAliases{}, nil); parsed.Err != nil || parsed.Commands[0] != "doctor" {
		t.Errorf("parseArgs(doctor --machine) = %v, %v", parsed.Commands, parsed.Err)
	}
}

// TestRefuseRemovedCoreSubcommandRefusesTreeVerify pins the refusal of the
// deleted `tree verify`: the same words as a removed root, no extension named,
// no workspace assumed, and `tree fingerprint` untouched.
func TestRefuseRemovedCoreSubcommandRefusesTreeVerify(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "command-catalog", "a-root-that-left-the-core-is-refused-unless-an-extension-declares-it")
	t.Parallel()
	err := refuseRemovedCoreSubcommand("tree", "verify")
	if protocolcli.ExitCodeForError(err) != protocolcli.ExitUsage {
		t.Fatalf("error = %v, want a usage error", err)
	}
	message := err.Error()
	for _, want := range []string{"`putnami tree verify` is no longer a core command", "an extension may provide it", commandmeta.CommandsThatLeftTheCoreURL} {
		if !strings.Contains(message, want) {
			t.Errorf("message = %q, want %q", message, want)
		}
	}
	if strings.Contains(message, "@putnami/") || strings.Contains(message, "change verify") || strings.Contains(message, "extensions list") {
		t.Errorf("message = %q names an extension or assumes a workspace", message)
	}
	for _, path := range [][2]string{{"tree", "fingerprint"}, {"tree", ""}, {"sessions", "verify"}, {"change", "verify"}} {
		if err := refuseRemovedCoreSubcommand(path[0], path[1]); err != nil {
			t.Errorf("%s %s is refused as a removed subcommand: %v", path[0], path[1], err)
		}
	}
	for _, args := range [][]string{{"tree", "verify"}, {"tree", "verify", "--help"}, {"tree", "verify", "--record", "dossier.json"}} {
		parsed := parseArgs(args, commandAliases{}, nil)
		if parsed.Commands[0] != "tree" || parsed.Subcommand != "verify" {
			t.Errorf("parseArgs(%v) = %v, %q; the refusal reads the command and its subcommand", args, parsed.Commands, parsed.Subcommand)
		}
	}
	if parsed := parseArgs([]string{"tree", "fingerprint"}, commandAliases{}, nil); parsed.Err != nil || parsed.Subcommand != "fingerprint" {
		t.Errorf("parseArgs(tree fingerprint) = %q, %v", parsed.Subcommand, parsed.Err)
	}
}

// TestRefuseRemovedCoreSubcommandRefusesProposalsFinalize pins the refusal of
// the deleted `proposals finalize`: the same words as a removed root, no
// extension named, no workspace assumed, and the other proposals operations
// untouched. The parser reads proposals as a command group where the
// workspace binds a collaboration contract and as a job command where it does
// not; the refusal reads the same subcommand from both.
func TestRefuseRemovedCoreSubcommandRefusesProposalsFinalize(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "command-catalog", "a-root-that-left-the-core-is-refused-unless-an-extension-declares-it")
	t.Parallel()
	err := refuseRemovedCoreSubcommand("proposals", "finalize")
	if protocolcli.ExitCodeForError(err) != protocolcli.ExitUsage {
		t.Fatalf("error = %v, want a usage error", err)
	}
	message := err.Error()
	for _, want := range []string{"`putnami proposals finalize` is no longer a core command", "an extension may provide it", commandmeta.CommandsThatLeftTheCoreURL} {
		if !strings.Contains(message, want) {
			t.Errorf("message = %q, want %q", message, want)
		}
	}
	if strings.Contains(message, "@putnami/") || strings.Contains(message, "change finalize") || strings.Contains(message, "extensions list") {
		t.Errorf("message = %q names an extension or assumes a workspace", message)
	}
	for _, path := range [][2]string{{"proposals", "upsert"}, {"proposals", ""}, {"tasks", "finalize"}, {"change", "finalize"}} {
		if err := refuseRemovedCoreSubcommand(path[0], path[1]); err != nil {
			t.Errorf("%s %s is refused as a removed subcommand: %v", path[0], path[1], err)
		}
	}
	contracts := map[string]bool{"proposals": true}
	for _, args := range [][]string{{"proposals", "finalize"}, {"proposals", "finalize", "--help"}, {"proposals", "finalize", "--draft", "--base", "main"}} {
		for _, groups := range []map[string]bool{contracts, nil} {
			parsed := parseArgs(args, commandAliases{}, groups)
			if parsed.Commands[0] != "proposals" || typedSubcommand(parsed) != "finalize" {
				t.Errorf("parseArgs(%v) with groups %v = %v, %q; the refusal reads the command and its subcommand",
					args, groups, parsed.Commands, typedSubcommand(parsed))
			}
		}
	}
	for _, args := range [][]string{{"proposals", "--help"}, {"proposals"}, {"lint,proposals", "finalize"}} {
		if sub := typedSubcommand(parseArgs(args, commandAliases{}, nil)); sub == "finalize" {
			t.Errorf("parseArgs(%v) names the subcommand %q", args, sub)
		}
	}
}

// TestRemovedCoreRootIsReadAfterAliases keeps a workspace alias named like a
// removed root working: the refusal reads the command the alias resolves to.
func TestRemovedCoreRootIsReadAfterAliases(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"lint", "lint,test,build"} {
		parsed := parseArgs([]string{"ci", "--all"}, commandAliases{user: map[string]string{"ci": target}}, nil)
		if parsed.Err != nil || len(parsed.Commands) == 0 || parsed.Commands[0] == "ci" {
			t.Fatalf("alias ci=%s: parsed commands = %v, %v; want the alias expanded", target, parsed.Commands, parsed.Err)
		}
		if err := refuseRemovedCoreRoot(parsed.Commands[0], nil, nil); err != nil {
			t.Fatalf("alias ci=%s is refused: %v", target, err)
		}
	}
	parsed := parseArgs([]string{"ci", "validate"}, commandAliases{}, nil)
	if len(parsed.Commands) == 0 || parsed.Commands[0] != "ci" {
		t.Fatalf("parsed commands = %v, want ci as the root", parsed.Commands)
	}
	if err := refuseRemovedCoreRoot(parsed.Commands[0], nil, nil); err == nil {
		t.Fatal("`putnami ci validate` is not refused")
	}
}

// TestHelpChecksOnlyTheRemovedRoots keeps `putnami help <command>` free of
// extension discovery for every command that is not a removed root. The
// refusal of `putnami help ci` and `putnami help channel` runs a whole CLI
// session, so e2e/removedroots holds it.
func TestHelpChecksOnlyTheRemovedRoots(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"lint", "cloud", "help", ""} {
		if err := refuseHelpOfRemovedCoreRoot(&commandEnv{}, command); err != nil {
			t.Errorf("help %q is refused: %v", command, err)
		}
	}
}
