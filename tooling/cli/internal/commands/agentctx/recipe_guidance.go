package agentctx

import (
	"strings"

	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
)

// recipePlaceholder is replaced with the line that names the service recipe
// of the workspace's languages, or with nothing.
const recipePlaceholder = "{{RECIPE}}"

// serviceRecipe is the public page that builds an HTTP API with Postgres in
// one language, from the template to a running image. The documentation
// examples check its code blocks. A recipe a framework package ships also has
// a local path: an agent reads it in node_modules, where it cannot fetch the
// page.
type serviceRecipe struct {
	extension string
	language  string
	url       string
	// local is the workspace-relative path of the copy a package ships, or "".
	local string
}

// serviceRecipes are the recipes, in the order the line names them.
var serviceRecipes = []serviceRecipe{
	{extension: "@putnami/go", language: "Go", url: "https://putnami.dev/docs/how-to/build-a-postgres-api-in-go"},
	{
		extension: "@putnami/typescript", language: "TypeScript",
		url:   "https://putnami.dev/docs/how-to/build-a-postgres-api-in-typescript",
		local: "node_modules/@putnami/database/doc/build-a-postgres-api.md",
	},
}

// renderedRecipeIndexPath is where the build skill's rendered recipe index
// lands in a workspace that opts into the agent content carrying it.
const renderedRecipeIndexPath = ".agents/skills/build/references/recipes.md"

// recipeIndexExtension is the extension whose agent content carries the build
// skill and its rendered recipe index.
const recipeIndexExtension = "@putnami/contributor"

// recipeGuidanceForWorkspace is the recipe lines for the language extensions
// the workspace loads. A workspace that loads neither renders no line, so its
// block stays the block it had before the lines existed.
func recipeGuidanceForWorkspace(wsRoot string) string {
	return recipeGuidance(wsRoot, loadedExtensions(wsRoot))
}

// recipeGuidance is the recipe lines for the loaded extensions: the service
// recipe, the framework reference, and the rendered recipe index when the
// workspace opts into the agent content that carries it. The opt-in is read
// from the declaration, never from the disk, so the line does not depend on
// whether agent content was installed before the guidance was written.
func recipeGuidance(wsRoot string, extensions []*extension.ExtensionDescription) string {
	loaded := make(map[string]bool, len(extensions))
	for _, ext := range extensions {
		if ext != nil {
			loaded[ext.Name] = true
		}
	}
	return recipeLines(loaded, optsIntoRecipeIndex(wsRoot, wsproto.Load(wsRoot)))
}

// recipeLines renders the recipe lines for the loaded extensions, by name.
func recipeLines(loaded map[string]bool, hasIndex bool) string {
	return recipeLine(loaded) + referenceLine(loaded) + recipeIndexLine(loaded, hasIndex)
}

// optsIntoRecipeIndex reports whether the workspace declares the agent content
// that carries the rendered recipe index.
func optsIntoRecipeIndex(wsRoot string, cfg *wsproto.Config) bool {
	refs, err := DeclaredAgentArtifacts(wsRoot, cfg)
	if err != nil {
		return false
	}
	for _, ref := range refs {
		if ref.Extension == recipeIndexExtension {
			return true
		}
	}
	return false
}

// referenceLine names where the framework reference of each loaded language
// lives and the Markdown index of the documentation site, or nothing for a
// workspace that loads neither language.
func referenceLine(loaded map[string]bool) string {
	var parts []string
	if loaded["@putnami/typescript"] {
		parts = append(parts, "`node_modules/@putnami/<package>/AI.md` for each `@putnami/*` package (`putnami context pack --project <p>` lists a project's, with token estimates)")
	}
	if loaded["@putnami/go"] {
		parts = append(parts, "the Go framework modules ship an `AI.md` at their root, in the Go module cache")
	}
	if len(parts) == 0 {
		return ""
	}
	return "- Framework reference: " + strings.Join(parts, "; ") + ". https://putnami.dev/llms.txt indexes the docs, each page as Markdown.\n"
}

// recipeIndexLine names the rendered recipe index of a workspace that holds
// it and loads a recipe language.
func recipeIndexLine(loaded map[string]bool, hasIndex bool) string {
	if !hasIndex || (!loaded["@putnami/typescript"] && !loaded["@putnami/go"]) {
		return ""
	}
	return "- Before a common task (an endpoint, a table, a page, a migration, a client), read `" + renderedRecipeIndexPath + "`: each recipe names its primitives and shows its code.\n"
}

// recipeLine renders the line for the loaded extensions, by name.
func recipeLine(loaded map[string]bool) string {
	var links []string
	for _, recipe := range serviceRecipes {
		if !loaded[recipe.extension] {
			continue
		}
		if recipe.local != "" {
			links = append(links, "`"+recipe.local+"` ("+recipe.language+", published at "+recipe.url+")")
			continue
		}
		links = append(links, recipe.url+" ("+recipe.language+")")
	}
	if len(links) == 0 {
		return ""
	}
	return "- To build an HTTP API with Postgres, follow " + strings.Join(links, " or ") +
		": the template, the framework docs, the database, migrations, tests and the Docker image.\n"
}

// applyRecipe substitutes the recipe line into a guidance template.
func applyRecipe(template string, recipe string) string {
	return strings.ReplaceAll(template, recipePlaceholder, recipe)
}
