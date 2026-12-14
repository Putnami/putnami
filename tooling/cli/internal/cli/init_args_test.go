package cli

import (
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/commandmeta"
)

// `putnami init webapp` names the project: the parser keeps the word among
// init's own arguments, so init's flags are validated as for `putnami init`.
func TestParseArgs_InitKeepsItsProjectArgument(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/init-a-language", "project-needs-a-starter", "an-argument-names-the-project")
	if !commandmeta.PositionalLeaf("init") {
		t.Fatal("init does not keep its first bare argument")
	}
	parsed := parseArgs([]string{"init", "webapp", "--template", "web"}, commandAliases{}, nil)
	if parsed.Err != nil || parsed.Subcommand != "" || len(parsed.RawJobArgs) == 0 || parsed.RawJobArgs[0] != "webapp" {
		t.Fatalf("init webapp parsed as sub %q args %v err %v", parsed.Subcommand, parsed.RawJobArgs, parsed.Err)
	}
	for _, args := range [][]string{
		{"init", "webapp", "--forse"},
		{"init", "webapp", "--templates", "web"},
		{"init", "webapp", "--plan"},
	} {
		if parsed := parseArgs(args, commandAliases{}, nil); parsed.Err == nil {
			t.Errorf("%q parsed without an error; its flag is not init's", args)
		}
	}
}
