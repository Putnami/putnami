package agentctx

import (
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	wsproto "go.putnami.dev/protocol/workspace"
)

// recipePlaceholder is replaced with the line that names the service recipe
// of the workspace's languages, or with nothing.
const recipePlaceholder = "{{RECIPE}}"

// serviceRecipe is the public page that builds an HTTP API with Postgres in
// one language, from the template to a running image. The documentation
// examples check its code blocks. A recipe a framework package ships also has
// a local copy: an agent reads it in the node_modules of a project that
// depends on the package, where it cannot fetch the page. The guidance names
// that copy by its path inside the package, never from the workspace root: a
// workspace installs a project's packages under the project, and a package
// the project does not depend on yet is installed nowhere.
type serviceRecipe struct {
	extension string
	language  string
	url       string
	// pkg is the framework package that ships a copy of the recipe, or "".
	pkg string
	// local is the path of that copy inside the package.
	local string
}

// serviceRecipes are the recipes, in the order the line names them.
var serviceRecipes = []serviceRecipe{
	{extension: "@putnami/go", language: "Go", url: "https://putnami.dev/docs/how-to/build-a-postgres-api-in-go"},
	{
		extension: "@putnami/typescript", language: "TypeScript",
		url:   "https://putnami.dev/docs/how-to/build-a-postgres-api-in-typescript",
		pkg:   "@putnami/database",
		local: "doc/build-a-postgres-api.md",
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
func recipeGuidance(wsRoot string, extensions []*extensionmodel.ExtensionDescription) string {
	loaded := make(map[string]bool, len(extensions))
	for _, ext := range extensions {
		if ext != nil {
			loaded[ext.Name] = true
		}
	}
	return recipeLines(loaded, optsIntoRecipeIndex(wsRoot, wsproto.Load(wsRoot)))
}

// recipeLines renders the recipe lines for the loaded extensions, by name:
// the task pack first, then the browser tests, the service recipe, the
// framework reference and the recipe index.
func recipeLines(loaded map[string]bool, hasIndex bool) string {
	return taskPackLine(loaded) + browserTestLine(loaded) + recipeLine(loaded) + referenceLine(loaded) + recipeIndexLine(loaded, hasIndex)
}

// taskPackLine names `putnami context pack --task` as the first step of an
// app task in a workspace that loads the TypeScript extension, whose
// framework packages ship the task pages, or nothing otherwise.
func taskPackLine(loaded map[string]bool) string {
	if !loaded["@putnami/typescript"] {
		return ""
	}
	return "- Before you write code for an app task, run `putnami context pack --task <name> --project <p>` first: one call prints the page `doc/build-a-<name>.md` of a `@putnami/*` package the project depends on, such as `web-app` of `@putnami/web` or `postgres-api` of `@putnami/database`, then the paths of its references; an unknown name lists the tasks the project's packages ship.\n"
}

// browserTestLine names the command that runs a project's Playwright suite in
// a workspace that loads the TypeScript extension, which owns it, or nothing
// otherwise.
func browserTestLine(loaded map[string]bool) string {
	if !loaded["@putnami/typescript"] {
		return ""
	}
	return "- Browser tests: `putnami test --projects <p> --e2e` serves the project, on a fresh database when it has one, and runs the Playwright suite of its `playwright.config.ts`, also one whose `testDir` is outside the workspace. Never start Playwright by hand.\n"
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
// workspace that loads neither language. For TypeScript it leads with the
// command that prints each AI.md by its workspace-relative path: a workspace
// installs a project's packages under that project, so no path from the
// workspace root is right in every workspace.
func referenceLine(loaded map[string]bool) string {
	var parts []string
	if loaded["@putnami/typescript"] {
		parts = append(parts, "a project's own `AGENTS.md` first, when it has one, then `putnami context pack --project <p>`, which prints the path of the `AI.md` of each `@putnami/*` package the project depends on, with token estimates; each package ships its guides beside it, under `doc/`")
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
		if recipe.pkg != "" {
			links = append(links, "`"+recipe.local+"` of `"+recipe.pkg+"` ("+recipe.language+", published at "+recipe.url+"), under the `node_modules` of a project that depends on it, which `putnami deps add "+recipe.pkg+" --projects <p>` makes")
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
