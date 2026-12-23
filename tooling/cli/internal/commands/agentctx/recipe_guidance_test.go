package agentctx

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// The recipe line names the recipe of each language extension the workspace
// loads, and nothing for a workspace that loads neither.
func TestRecipeLineNamesTheRecipeOfEachLoadedLanguage(t *testing.T) {
	spectest.Proves(t, "cli/canonical-workspace-guidance", "generated-service-recipe", "the-guidance-links-the-recipe-of-each-loaded-language")
	goURL := "https://putnami.dev/docs/how-to/build-a-postgres-api-in-go"
	tsURL := "https://putnami.dev/docs/how-to/build-a-postgres-api-in-typescript"
	tsLink := "`doc/build-a-postgres-api.md` of `@putnami/database` (TypeScript, published at " + tsURL + "), under the `node_modules` of a project that depends on it, which `putnami deps add @putnami/database --projects <p>` makes"
	cases := []struct {
		name   string
		loaded map[string]bool
		want   []string
		absent []string
	}{
		{name: "neither", loaded: map[string]bool{"@putnami/rust": true}},
		{name: "go", loaded: map[string]bool{"@putnami/go": true}, want: []string{goURL + " (Go)"}, absent: []string{tsURL}},
		{name: "typescript", loaded: map[string]bool{"@putnami/typescript": true}, want: []string{tsLink}, absent: []string{goURL}},
		{name: "both", loaded: map[string]bool{"@putnami/go": true, "@putnami/typescript": true}, want: []string{goURL + " (Go) or " + tsLink}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			line := recipeLine(tc.loaded)
			if len(tc.want) == 0 {
				if line != "" {
					t.Fatalf("recipeLine = %q, want no line", line)
				}
				if guidanceBody("lint", "", line) != guidanceBody("lint", "", "") {
					t.Fatal("a workspace that loads no recipe language changed its block")
				}
				return
			}
			if !strings.HasPrefix(line, "- To build an HTTP API with Postgres, follow ") || !strings.HasSuffix(line, "\n") || strings.Count(line, "\n") != 1 {
				t.Fatalf("recipeLine = %q, want one guidance line", line)
			}
			for _, want := range tc.want {
				if !strings.Contains(line, want) {
					t.Errorf("recipeLine = %q, want it to contain %q", line, want)
				}
			}
			for _, absent := range tc.absent {
				if strings.Contains(line, absent) {
					t.Errorf("recipeLine = %q names %q, an extension the workspace does not load", line, absent)
				}
			}
			if body := guidanceBody("lint", "", line); !strings.Contains(body, line) || strings.Contains(body, recipePlaceholder) {
				t.Errorf("the block does not carry the recipe line:\n%s", body)
			}
		})
	}
}

// A workspace that loads a language extension
// gets its recipe line in the AGENTS.md that context generation writes.
func TestGeneratedGuidanceLinksTheRecipeOfTheDeclaredLanguage(t *testing.T) {
	spectest.Proves(t, "cli/canonical-workspace-guidance", "generated-service-recipe", "the-guidance-links-the-recipe-of-each-loaded-language")
	dir := t.TempDir()
	writeRecipeWorkspace(t, dir, "@putnami/go")
	if err := WriteAgentEntrypoints(dir); err != nil {
		t.Fatal(err)
	}
	got := readGuidance(t, dir, agentEntrypointPath)
	if want := "https://putnami.dev/docs/how-to/build-a-postgres-api-in-go (Go)"; !strings.Contains(got, want) {
		t.Fatalf("AGENTS.md does not link the Go recipe %q:\n%s", want, got)
	}
	if strings.Contains(got, "build-a-postgres-api-in-typescript") {
		t.Fatalf("AGENTS.md links the TypeScript recipe of a Go workspace:\n%s", got)
	}
}

// writeRecipeWorkspace writes a workspace that declares one extension by
// path, as a workspace that holds the extension's source does.
func writeRecipeWorkspace(t *testing.T, dir, name string) {
	t.Helper()
	config := `{"name":"shop","extensions":["/ext"]}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "putnami.workspace.json"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	extDir := filepath.Join(dir, "ext")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"` + name + `","version":"0.1.0","cliContract":4,"commands":{}}` + "\n"
	if err := os.WriteFile(filepath.Join(extDir, "putnami.extension.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Each recipe the line names is a page of this repository's documentation,
// which the documentation examples of the language check: a how-to page of the
// site, or a page the site's generate assets copy to that place.
func TestEveryLinkedRecipeIsAPublishedPage(t *testing.T) {
	repotest.Require(t)
	spectest.Proves(t, "cli/canonical-workspace-guidance", "generated-service-recipe", "every-linked-recipe-is-a-published-page")
	root := repositoryRootForAIContext(t)
	for _, recipe := range serviceRecipes {
		slug, ok := strings.CutPrefix(recipe.url, "https://putnami.dev/docs/how-to/")
		if !ok {
			t.Fatalf("recipe %s is not a how-to page: %s", recipe.language, recipe.url)
		}
		pages := publishedHowTos(t, root, slug)
		if len(pages) != 1 {
			t.Fatalf("recipe %s links %s, which %d how-to pages publish (%v); want exactly one", recipe.language, recipe.url, len(pages), pages)
		}
		if _, err := os.Stat(filepath.Join(root, pages[0])); err != nil {
			t.Fatalf("recipe %s publishes %s, which does not exist: %v", recipe.language, pages[0], err)
		}
	}
}

// The TypeScript recipe names the copy @putnami/database ships, and that copy
// is the very file the site publishes, so the two never drift.
func TestTheTypeScriptRecipeIsThePageTheDatabasePackageShips(t *testing.T) {
	repotest.Require(t)
	spectest.Proves(t, "cli/canonical-workspace-guidance", "generated-service-recipe", "the-typescript-recipe-is-the-page-the-database-package-ships")
	root := repositoryRootForAIContext(t)
	for _, recipe := range serviceRecipes {
		if recipe.extension != "@putnami/typescript" {
			continue
		}
		if recipe.pkg != "@putnami/database" {
			t.Fatalf("the TypeScript recipe names %q in %q, not a page of @putnami/database", recipe.local, recipe.pkg)
		}
		shipped := filepath.ToSlash(filepath.Join("typescript", "framework", "database", recipe.local))
		slug := strings.TrimPrefix(recipe.url, "https://putnami.dev/docs/how-to/")
		if pages := publishedHowTos(t, root, slug); len(pages) != 1 || pages[0] != shipped {
			t.Fatalf("the site publishes %v at %s, want the shipped page %s", pages, recipe.url, shipped)
		}
		if line := recipeLine(map[string]bool{"@putnami/typescript": true}); !strings.Contains(line, "`"+recipe.local+"`") {
			t.Fatalf("recipeLine = %q, want it to name %s", line, recipe.local)
		}
		return
	}
	t.Fatal("no TypeScript recipe")
}

// publishedHowTos returns the repository-relative files the site publishes at
// /docs/how-to/<slug>: the numbered pages of its how-to folder, and the files
// its generate assets copy to a numbered page of that folder.
func publishedHowTos(t *testing.T, root, slug string) []string {
	t.Helper()
	numbered := func(name string) bool {
		prefix, rest, ok := strings.Cut(name, "-")
		return ok && rest == slug+".md" && prefix != "" && strings.Trim(prefix, "0123456789") == ""
	}
	var pages []string
	entries, err := os.ReadDir(filepath.Join(root, "sites", "putnami.dev", "doc", "03-how-to"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if numbered(entry.Name()) {
			pages = append(pages, "sites/putnami.dev/doc/03-how-to/"+entry.Name())
		}
	}
	data, err := os.ReadFile(filepath.Join(root, "sites", "putnami.dev", "putnami.json"))
	if err != nil {
		t.Fatal(err)
	}
	var site struct {
		Options struct {
			Generate struct {
				Assets []struct {
					From string `json:"from"`
					To   string `json:"to"`
				} `json:"assets"`
			} `json:"generate"`
		} `json:"options"`
	}
	if err := json.Unmarshal(data, &site); err != nil {
		t.Fatal(err)
	}
	for _, asset := range site.Options.Generate.Assets {
		dir, name := path.Split(asset.To)
		if dir == "public/docs/03-how-to/" && numbered(name) {
			pages = append(pages, strings.TrimPrefix(asset.From, "/"))
		}
	}
	return pages
}

// The reference line names the framework reference of each loaded language and
// the Markdown index of the site, the recipe index line names the rendered
// index a workspace holds, and a workspace that loads neither language renders
// neither line.
func TestGuidanceNamesTheFrameworkReferenceOfEachLoadedLanguage(t *testing.T) {
	spectest.Proves(t, "cli/canonical-workspace-guidance", "generated-framework-reference", "the-guidance-names-the-framework-reference-of-each-loaded-language")
	tsReference := "`putnami context pack --project <p>`, which prints the path of the `AI.md`"
	goReference := "Go framework modules ship an `AI.md` at their root, in the Go module cache"
	fullText := "https://putnami.dev/llms-full.txt"
	cases := []struct {
		name   string
		loaded map[string]bool
		want   []string
		absent []string
	}{
		{name: "neither", loaded: map[string]bool{"@putnami/rust": true}},
		{name: "typescript", loaded: map[string]bool{"@putnami/typescript": true}, want: []string{tsReference, "a project's own `AGENTS.md` first", "https://putnami.dev/llms.txt"}, absent: []string{goReference, fullText}},
		{name: "go", loaded: map[string]bool{"@putnami/go": true}, want: []string{goReference, "https://putnami.dev/llms.txt"}, absent: []string{tsReference, fullText}},
		{name: "both", loaded: map[string]bool{"@putnami/go": true, "@putnami/typescript": true}, want: []string{tsReference, goReference}, absent: []string{fullText}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			line := referenceLine(tc.loaded)
			index := recipeIndexLine(tc.loaded, true)
			if len(tc.want) == 0 {
				if line != "" || index != "" {
					t.Fatalf("referenceLine = %q, recipeIndexLine = %q; want no line", line, index)
				}
				return
			}
			if !strings.HasPrefix(line, "- Framework reference: ") || strings.Count(line, "\n") != 1 || !strings.HasSuffix(line, "\n") {
				t.Fatalf("referenceLine = %q, want one guidance line", line)
			}
			for _, want := range tc.want {
				if !strings.Contains(line, want) {
					t.Errorf("referenceLine = %q, want it to contain %q", line, want)
				}
			}
			for _, absent := range tc.absent {
				if strings.Contains(line, absent) {
					t.Errorf("referenceLine = %q names %q, which the workspace does not load", line, absent)
				}
			}
			if !strings.Contains(index, "`"+renderedRecipeIndexPath+"`") || strings.Count(index, "\n") != 1 {
				t.Errorf("recipeIndexLine = %q, want one line naming %s", index, renderedRecipeIndexPath)
			}
			if recipeIndexLine(tc.loaded, false) != "" {
				t.Error("a workspace without the rendered index got a recipe index line")
			}
		})
	}

	dir := t.TempDir()
	writeRecipeWorkspace(t, dir, "@putnami/go")
	if err := WriteAgentEntrypoints(dir); err != nil {
		t.Fatal(err)
	}
	got := readGuidance(t, dir, agentEntrypointPath)
	if !strings.Contains(got, referenceLine(map[string]bool{"@putnami/go": true})) {
		t.Fatalf("AGENTS.md does not carry the Go reference line:\n%s", got)
	}
	if strings.Contains(got, renderedRecipeIndexPath) {
		t.Fatalf("AGENTS.md names a recipe index the workspace does not opt into:\n%s", got)
	}

	// The opt-in, not the installed file, decides the line: a workspace that
	// declares the content gets it before any content is installed, and the
	// line stays the same once the file exists.
	optIn := `{"name":"shop","extensions":["/ext"],"agentArtifacts":["extension:@putnami/contributor"]}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "putnami.workspace.json"), []byte(optIn), 0o644); err != nil {
		t.Fatal(err)
	}
	before := recipeGuidanceForWorkspace(dir)
	if !strings.Contains(before, "`"+renderedRecipeIndexPath+"`") {
		t.Fatalf("an opted-in workspace without installed content got no recipe index line:\n%s", before)
	}
	writePathFile(t, dir, renderedRecipeIndexPath, "# Putnami recipes\n")
	if after := recipeGuidanceForWorkspace(dir); after != before {
		t.Fatalf("installing the recipe index changed the guidance:\nbefore %q\nafter  %q", before, after)
	}
}

// No generated line names a node_modules path from the workspace root: a
// workspace installs a project's packages under the project, so such a path
// does not exist in every workspace (a workspace made from typescript-web
// holds them under apps/<name>/node_modules).
func TestGuidanceNamesNoNodeModulesPathFromTheWorkspaceRoot(t *testing.T) {
	spectest.Proves(t, "cli/canonical-workspace-guidance", "generated-framework-reference", "the-guidance-names-the-framework-reference-of-each-loaded-language")
	loaded := map[string]bool{"@putnami/go": true, "@putnami/typescript": true}
	body := guidanceBody("lint", "", recipeLines(loaded, true))
	if strings.Contains(body, "`node_modules/") {
		t.Fatalf("the guidance names a path from the workspace root under node_modules:\n%s", body)
	}
}

// A workspace that loads the TypeScript extension names the task pack as the
// first of the recipe lines, with the tasks the framework packages ship as
// examples; any other workspace renders no such line.
func TestGuidanceNamesTheTaskPackFirst(t *testing.T) {
	spectest.Proves(t, "cli/canonical-workspace-guidance", "generated-task-pack", "the-guidance-names-the-task-pack-first")
	if line := taskPackLine(map[string]bool{"@putnami/go": true}); line != "" {
		t.Fatalf("a workspace without TypeScript got a task pack line: %q", line)
	}
	loaded := map[string]bool{"@putnami/typescript": true}
	line := taskPackLine(loaded)
	for _, want := range []string{"`putnami context pack --task <name> --project <p>`", "`doc/build-a-<name>.md`", "`web-app`", "`postgres-api`"} {
		if !strings.Contains(line, want) {
			t.Errorf("taskPackLine = %q, want it to name %s", line, want)
		}
	}
	if strings.Count(line, "\n") != 1 || !strings.HasSuffix(line, "\n") {
		t.Fatalf("taskPackLine = %q, want one guidance line", line)
	}
	if lines := recipeLines(loaded, true); !strings.HasPrefix(lines, line) {
		t.Errorf("the task pack line is not the first recipe line:\n%s", lines)
	}
}

// Every workspace learns that lint writes and which flag only checks; one that
// loads the TypeScript extension also learns the command of its browser tests.
func TestGuidanceNamesTheBrowserTestsAndTheLintThatOnlyChecks(t *testing.T) {
	spectest.Proves(t, "cli/canonical-workspace-guidance", "generated-browser-tests", "the-guidance-names-the-browser-test-command")
	spectest.Proves(t, "cli/canonical-workspace-guidance", "generated-agent-guidance", "the-guidance-says-lint-writes-and-how-to-only-check")
	for _, loaded := range []map[string]bool{{}, {"@putnami/go": true}, {"@putnami/typescript": true}} {
		body := guidanceBody("lint", "", recipeLines(loaded, false))
		if !strings.Contains(body, "`lint` rewrites ") || !strings.Contains(body, "`--fix=false`") {
			t.Errorf("%v: the guidance does not say that lint writes and how to only check:\n%s", loaded, body)
		}
		names := strings.Contains(body, "`putnami test --projects <p> --e2e`") && strings.Contains(body, "outside the workspace")
		if names != loaded["@putnami/typescript"] {
			t.Errorf("%v: the guidance names the browser tests: %t", loaded, names)
		}
	}
}
