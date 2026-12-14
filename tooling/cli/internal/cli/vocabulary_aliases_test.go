package cli

import (
	"maps"
	"slices"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
)

// aliasingExtensions are a vocabulary whose bundle verb declares aliases that
// collide with a core root, an extension command and an extension command
// group, and one named like a development verb that no loaded extension
// declares, and the language extension that declares the colliding command and
// group.
func aliasingExtensions() []*extensionmodel.ExtensionDescription {
	dev := &extensionmodel.ExtensionDescription{Name: "@acme/dev", Verbs: []extensionmodel.VerbDefinition{
		{Name: "bundle", Description: "Bundle the project.", Aliases: []string{"b", "x", "help", "deploy", "fmt", "cloud", "w"}},
	}}
	lang := &extensionmodel.ExtensionDescription{
		Name:          "@acme/lang",
		Commands:      map[string]string{"bundle": "", "fmt": ""},
		CommandGroups: map[string]extensionmodel.CommandGroupDefinition{"cloud": {}},
	}
	return []*extensionmodel.ExtensionDescription{lang, dev}
}

func TestVocabularyAliasesResolveFirstAndNeverShadowACommand(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "extension-manifests", "vocabulary-aliases-resolve-first-and-never-shadow-a-command")
	vocabulary := commandVocabulary(aliasingExtensions(), nil).AliasMap()
	if want := map[string]string{"b": "bundle", "x": "bundle", "deploy": "bundle", "w": "bundle"}; !maps.Equal(vocabulary, want) {
		t.Fatalf("vocabulary aliases = %v, want %v: an alias never takes a catalog command, an extension command or a command group, and the core reserves no development verb", vocabulary, want)
	}

	// The vocabulary comes before the workspace's aliases.
	cfg := &wsproto.Config{Aliases: map[string]string{"t": "test", "u": "build"}}
	aliases, warnings := processAliases(cfg, false, aliasingExtensions())
	if len(warnings) != 0 {
		t.Fatalf("warnings = %q, want none", warnings)
	}
	parsed := parseArgs([]string{"b,t,x,u"}, aliases, nil)
	if parsed.Err != nil {
		t.Fatal(parsed.Err)
	}
	if want := []string{"bundle", "test", "bundle", "build"}; !slices.Equal(parsed.Commands, want) {
		t.Fatalf("commands = %v, want %v", parsed.Commands, want)
	}
	if got := resolveAliasOrSelf("x", aliases); got != "bundle" {
		t.Errorf("resolveAliasOrSelf(x) = %q, want bundle", got)
	}

	// Without a vocabulary, only the workspace's aliases apply: the core
	// declares none.
	if got := parseArgs([]string{"b,u"}, commandAliases{user: map[string]string{"u": "test"}}, nil).Commands; !slices.Equal(got, []string{"b", "test"}) {
		t.Errorf("commands = %v, want [b test]", got)
	}
}

func TestAWorkspaceAliasWinsOverAVocabularyAlias(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "extension-manifests", "a-workspace-alias-wins-over-a-vocabulary-alias")
	cfg := &wsproto.Config{Aliases: map[string]string{"x": "test", "b": "lint"}}
	aliases, warnings := processAliases(cfg, false, aliasingExtensions())
	// The core declares no alias, so the workspace alias b applies and hides
	// the vocabulary's b like any other.
	want := []string{
		"warning: the workspace alias b (lint) hides the alias b of bundle that @acme/dev declares",
		"warning: the workspace alias x (test) hides the alias x of bundle that @acme/dev declares",
	}
	if !slices.Equal(warnings, want) {
		t.Fatalf("warnings = %q, want %q", warnings, want)
	}
	// x and b are the workspace's; w stays the vocabulary's.
	parsed := parseArgs([]string{"x,b,w"}, aliases, nil)
	if parsed.Err != nil {
		t.Fatal(parsed.Err)
	}
	if want := []string{"test", "lint", "bundle"}; !slices.Equal(parsed.Commands, want) {
		t.Fatalf("commands = %v, want %v", parsed.Commands, want)
	}

	// Help and impact-plan read the same tables.
	scope := helpScopeOf(&extension.DiscoveryResult{Extensions: aliasingExtensions()}, cfg.Aliases)
	if got := scope.commandAliases(cfg.Aliases); !maps.Equal(got.vocabulary, map[string]string{"deploy": "bundle", "w": "bundle"}) {
		t.Errorf("help alias tables = %+v, want the vocabulary aliases no workspace alias hides", got)
	}
}

func TestAProviderProcessResolvesNoVocabularyAlias(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "extension-manifests", "a-provider-process-resolves-no-vocabulary-alias")
	cfg := &wsproto.Config{Aliases: map[string]string{"u": "test"}}
	aliases, warnings := processAliases(cfg, true, aliasingExtensions())
	if aliases.vocabulary != nil || aliases.user != nil || warnings != nil {
		t.Fatalf("provider aliases = %+v, warnings %q, want neither repository nor vocabulary aliases", aliases, warnings)
	}
	parsed := parseArgs([]string{"x,u,b"}, aliases, nil)
	if parsed.Err != nil {
		t.Fatal(parsed.Err)
	}
	if want := []string{"x", "u", "b"}; !slices.Equal(parsed.Commands, want) {
		t.Fatalf("commands = %v, want %v: no alias applies", parsed.Commands, want)
	}
}

func TestImpactPlanResolvesTheVocabularyAliases(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "extension-manifests", "impact-plan-resolves-the-vocabulary-aliases")
	user := map[string]string{"S": "lint"}
	scope := helpScopeOf(vocabularyDiscovery(), user)
	got, err := impactPlanCommands("x,test,S", scope.commandAliases(user))
	if err != nil || !slices.Equal(got, []string{"bundle", "test", "lint"}) {
		t.Fatalf("impactPlanCommands = %v, %v; want [bundle test lint]", got, err)
	}
}
