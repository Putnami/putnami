package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"

	"go.putnami.dev/tooling/cli/internal/commandmeta"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// canonicalGuidePath is the published Commands page, tooling/doc/02-cli.md,
// which holds the command index and the support and maturity statements.
func canonicalGuidePath(t *testing.T) string {
	t.Helper()
	return filepath.Join(moduleRoot(t), "..", "doc", "02-cli.md")
}

func TestCanonicalWorkspaceGuideCoversCatalogAndPolicies(t *testing.T) {
	repotest.Require(t)
	t.Parallel()
	spectest.Proves(t, "cli/canonical-workspace-guidance", "onboarding-path", "the-canonical-guide-covers-the-catalog")
	spectest.Proves(t, "cli/canonical-workspace-guidance", "support-maturity-separation", "stability-and-maturity-are-stated-separately")
	spectest.Proves(t, "cli/canonical-workspace-guidance", "internal-model-boundary", "the-guide-declares-cli-model-internal")
	spectest.Proves(t, "cli/canonical-workspace-guidance", "experimental-python", "python-is-documented-experimental-and-opt-in")
	data, err := os.ReadFile(canonicalGuidePath(t))
	if err != nil {
		t.Fatalf("read canonical workspace guide: %v", err)
	}
	guide := string(data)

	for _, command := range commandmeta.Commands() {
		if !strings.Contains(guide, "`"+command.Path+"`") {
			t.Errorf("canonical workspace guide omits catalog path %q", command.Path)
		}
	}
	normalizedGuide := strings.Join(strings.Fields(guide), " ")
	for _, policy := range []string{
		"./putnamiw",
		"Python integration is experimental, explicit opt-in, non-default",
		"does not claim Go or TypeScript parity",
		"FSL-1.1-MIT",
		"unpublished",
		"absent from the support catalog",
		"not a public API",
		"stable under the repository's pre-1.0 migration policy",
		"Support status and feature maturity are separate",
		"Evidence is never hand-authored",
	} {
		if !strings.Contains(normalizedGuide, policy) {
			t.Errorf("canonical workspace guide omits policy %q", policy)
		}
	}
}

const (
	commandIndexBegin = "<!-- catalog:generated:begin -->"
	commandIndexEnd   = "<!-- catalog:generated:end -->"
)

// renderCommandIndex renders the generated block of the Commands page: one line
// per top-level command group, in catalog order, listing the group's paths and
// the summary of its root command.
func renderCommandIndex(commands []commandmeta.Command) string {
	var order []string
	paths := map[string][]string{}
	summaries := map[string]string{}
	for _, command := range commands {
		root, _, _ := strings.Cut(command.Path, " ")
		if _, seen := paths[root]; !seen {
			order = append(order, root)
		}
		paths[root] = append(paths[root], "`"+command.Path+"`")
		if command.Path == root {
			summaries[root] = command.Summary
		}
	}
	var block strings.Builder
	block.WriteString(commandIndexBegin + "\n")
	for _, root := range order {
		line := "- " + strings.Join(paths[root], ", ")
		if summary := summaries[root]; summary != "" {
			line += ": " + summary
		}
		block.WriteString(line + "\n")
	}
	block.WriteString(commandIndexEnd)
	return block.String()
}

// flagTableBegin and flagTableEnd delimit the generated flag table of the
// Commands page.
const (
	flagTableBegin = "<!-- catalog:flags:generated:begin -->"
	flagTableEnd   = "<!-- catalog:flags:generated:end -->"
)

// renderFlagTable renders the generated flag table of the Commands page: one
// row per listed global flag, in help's display order, with its spelling and
// its catalog description.
func renderFlagTable(categories []commandmeta.GlobalFlagCategory) string {
	var block strings.Builder
	block.WriteString(flagTableBegin + "\n")
	block.WriteString("| Flag | Summary |\n|------|---------|\n")
	for _, category := range categories {
		for _, flag := range category.Flags {
			// markdownRow, which help --markdown uses, escapes the pipes of a
			// cell; the value name stays in the code span and a `<` of a description is
			// escaped, so neither reads as an HTML tag.
			spelling := "`" + flag.Long
			if flag.ValueName != "" {
				spelling += " " + flag.ValueName
			}
			spelling += "`"
			if flag.Short != "" {
				spelling += ", `" + flag.Short + "`"
			}
			markdownRow(&block, spelling, strings.ReplaceAll(flag.Description, "<", `\<`))
		}
	}
	block.WriteString(flagTableEnd)
	return block.String()
}

// requireGeneratedBlock compares the block of the Commands page between begin
// and end with want, byte for byte, and rewrites it under
// PUTNAMI_UPDATE_SURFACE_GOLDENS=1.
func requireGeneratedBlock(t *testing.T, what, begin, end, want string) {
	t.Helper()
	pagePath := canonicalGuidePath(t)
	data, err := os.ReadFile(pagePath)
	if err != nil {
		t.Fatalf("read the Commands page: %v", err)
	}
	page := string(data)
	start := strings.Index(page, begin)
	stop := strings.Index(page, end)
	if start < 0 || stop < start {
		t.Fatalf("%s lacks the %s ... %s block; paste:\n%s", pagePath, begin, end, want)
	}
	stop += len(end)
	if page[start:stop] == want {
		return
	}
	if *updateSurfaceGoldens {
		if err := os.WriteFile(pagePath, []byte(page[:start]+want+page[stop:]), 0o644); err != nil {
			t.Fatalf("write %s: %v", pagePath, err)
		}
		return
	}
	t.Errorf("the %s of %s drifted from the command catalog. Replace the block with:\n%s\nor regenerate it with:\n  PUTNAMI_UPDATE_SURFACE_GOLDENS=1 ./putnamiw test --projects @putnami/cli-repository --no-cache --no-enforce-coverage",
		what, pagePath, want)
}

// TestCommandIndexOfTheCommandsPageIsGenerated pins the command index of
// tooling/doc/02-cli.md to the command catalog, byte for byte.
// PUTNAMI_UPDATE_SURFACE_GOLDENS=1 rewrites the block.
func TestCommandIndexOfTheCommandsPageIsGenerated(t *testing.T) {
	repotest.Require(t)
	t.Parallel()
	requireGeneratedBlock(t, "command index", commandIndexBegin, commandIndexEnd, renderCommandIndex(commandmeta.Commands()))
}

// TestFlagTableOfTheCommandsPageIsGenerated pins the flag table of
// tooling/doc/02-cli.md to the global flags of the command catalog, byte for
// byte. PUTNAMI_UPDATE_SURFACE_GOLDENS=1 rewrites the block.
func TestFlagTableOfTheCommandsPageIsGenerated(t *testing.T) {
	repotest.Require(t)
	t.Parallel()
	requireGeneratedBlock(t, "flag table", flagTableBegin, flagTableEnd, renderFlagTable(commandmeta.GlobalFlagCategories()))
}
