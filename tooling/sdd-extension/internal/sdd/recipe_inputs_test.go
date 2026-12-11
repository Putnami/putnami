package sdd

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	workspace "go.putnami.dev/tooling/sdd/extension/internal/wsview"
)

// keyedRecipeIndex names one sample, one file it shows inline, one AI.md of
// the worktree and one AI.md a workspace project publishes.
const keyedRecipeIndex = `{"protocolVersion":1,"recipes":[
	{"intention":"Serve a task API","sample":"go/samples/task-api","files":["main.go"],
	 "primitives":["p"],"antiPatterns":["a"],"since":"1",
	 "references":["go/framework/AI.md","node_modules/@putnami/web/AI.md"]}]}`

func recipeVerdict(report RecipesReport, err error) string {
	if err == nil {
		return "ok"
	}
	codes := make([]string, 0, len(report.Diagnostics))
	for _, finding := range report.Diagnostics {
		if finding.Severity == diag.Error {
			codes = append(codes, finding.Code)
		}
	}
	return strings.Join(codes, ",")
}

// TestRecipeKeyFollowsWhatTheIndexesName proves the key of the recipe step:
// an edit to a file no index names keeps it, so the CLI replays the verdict,
// and every change that can move the verdict moves it.
func TestRecipeKeyFollowsWhatTheIndexesName(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "recipe-indexes-are-checked", "an-edit-outside-its-reads-replays-the-verdict")
	root := candidateWorkspace(t)
	write := func(rel, contents string) func() {
		return func() { writeFixtureFile(t, filepath.Join(root, filepath.FromSlash(rel)), contents) }
	}
	write("go/samples/recipes.json", keyedRecipeIndex)()
	write("go/samples/task-api/main.go", "package main\n")()
	write("go/samples/task-api/store.go", "package main\n")()
	write("go/framework/AI.md", "# framework\n")()
	write("web/package.json", `{"name":"@putnami/web"}`)()
	write("web/AI.md", "# web\n")()
	write("web/src/index.ts", "export {}\n")()
	write("README.md", "# w\n")()
	gitIn(t, root, "add", "-A")

	web := []*workspace.Project{appProject("web", "web")}
	members := web
	verdict := func() string { return recipeVerdict(BuildRecipesResult(fixtureWorkspace("w", root, members...))) }
	key := &decisionKey{t: t, root: root, project: ".", selector: RecipesWorkspaceSelector, resolve: ResolveRecipeInputs,
		members: func() []*workspace.Project { return members }}

	long := strings.Repeat("// line\n", recipeFileMaxLines+1)
	ok := "ok"
	assertDecisionKeyFollowsTheVerdict(t, key, verdict, ok, []cutStep{
		{"a tracked file no index names is edited", write("README.md", "# w, edited\n"), false, ok},
		{"a sample file the recipe does not show is edited", write("go/samples/task-api/store.go", "package main\n\nvar x = 1\n"), false, ok},
		{"a source of the publishing project is edited", write("web/src/index.ts", "export const x = 1\n"), false, ok},
		{"a referenced AI.md is edited", write("go/framework/AI.md", "# framework, edited\n"), false, ok},
		{"the inline file grows past the limit", write("go/samples/task-api/main.go", long), true, ErrorCodeRecipeFileInvalid},
		{"the inline file shrinks again", write("go/samples/task-api/main.go", "package main\n"), true, ok},
		{"the publishing project renames its package", write("web/package.json", `{"name":"@putnami/www"}`), true, ErrorCodeRecipeReferenceMissing},
		{"it publishes the package again", write("web/package.json", `{"name":"@putnami/web"}`), true, ok},
		{"the published AI.md is deleted", func() { removeIn(t, root, "web/AI.md") }, true, ErrorCodeRecipeReferenceMissing},
		{"it is restored", write("web/AI.md", "# web\n"), true, ok},
		{"the worktree AI.md is deleted", func() { removeIn(t, root, "go/framework/AI.md") }, true, ErrorCodeRecipeReferenceMissing},
		{"it is restored", write("go/framework/AI.md", "# framework\n"), true, ok},
		{"the sample directory is deleted", func() { removeIn(t, root, "go/samples/task-api") }, true,
			ErrorCodeRecipeFileInvalid + "," + ErrorCodeRecipeSampleMissing},
		{"the sample is restored", func() {
			write("go/samples/task-api/main.go", "package main\n")()
			write("go/samples/task-api/store.go", "package main\n")()
		}, true, ok},
		{"an untracked file appears", write("notes.txt", "x"), true, ok},
		{"the index states a second recipe for its intention", write("go/samples/recipes.json", strings.Replace(keyedRecipeIndex, "}]}",
			`},{"intention":"serve a task api","sample":"go/samples/task-api","primitives":["p"],"antiPatterns":["a"],"since":"1"}]}`, 1)),
			true, ErrorCodeInvalidRecipeIndex},
		{"the index is fixed", write("go/samples/recipes.json", keyedRecipeIndex), true, ok},
		{"the publishing project leaves the membership", func() { members = nil }, true, ErrorCodeRecipeReferenceMissing},
		{"it joins again", func() { members = web }, true, ok},
		// The verdict decodes one value and reads no further, so bytes after
		// it keep the index valid, and its files keyed.
		{"the index carries trailing bytes", write("go/samples/recipes.json", keyedRecipeIndex+"\n}"), true, ok},
		{"the inline file grows past the limit beside them", write("go/samples/task-api/main.go", long), true, ErrorCodeRecipeFileInvalid},
		{"it shrinks again", write("go/samples/task-api/main.go", "package main\n"), true, ok},
	})
}

// TestRecipeSelectorListsPackagesOnlyForPublishedReferences keeps the walk
// over package.json files off an index that names no AI.md under
// node_modules/.
func TestRecipeSelectorListsPackagesOnlyForPublishedReferences(t *testing.T) {
	root := decisionsWorkspace(t)
	writeFixtureFile(t, filepath.Join(root, "go", "samples", RecipeIndexFilename), migrationRecipeIndex)
	writeFixtureFile(t, filepath.Join(root, "web", "package.json"), `{"name":"@putnami/web"}`)
	writeFixtureFile(t, filepath.Join(root, "web", "AI.md"), "# web\n")
	answer := ResolveRecipeInputs(root, wsproto.InputResolveQuery{Project: ".", Selector: RecipesWorkspaceSelector})
	if answer.Error != "" {
		t.Fatalf("answer error = %q", answer.Error)
	}
	if want := []string{"go/samples/recipes.json"}; !reflect.DeepEqual(answer.Files, want) {
		t.Fatalf("files = %v, want %v", answer.Files, want)
	}

	writeFixtureFile(t, filepath.Join(root, "go", "samples", RecipeIndexFilename), keyedRecipeIndex)
	writeFixtureFile(t, filepath.Join(root, "node_modules", "@putnami", "web", "package.json"), `{"name":"@putnami/web"}`)
	writeFixtureFile(t, filepath.Join(root, "node_modules", "@putnami", "web", "AI.md"), "# web\n")
	writeFixtureFile(t, filepath.Join(root, "lib", "package.json"), `{"name":"lib"}`)
	answer = ResolveRecipeInputs(root, wsproto.InputResolveQuery{Project: ".", Selector: RecipesWorkspaceSelector})
	if want := []string{"go/samples/recipes.json", "web/package.json"}; !reflect.DeepEqual(answer.Files, want) {
		t.Fatalf("files = %v, want %v: the package.json beside an AI.md, outside node_modules", answer.Files, want)
	}
}

// TestRecipeReferenceIgnoresAProjectTheSelectorDoesNotWalk keeps the verdict
// to what the key holds: a project under a dot directory, vendor or
// node_modules publishes nothing to a recipe, since the selector never lists
// its package.json.
func TestRecipeReferenceIgnoresAProjectTheSelectorDoesNotWalk(t *testing.T) {
	root := candidateWorkspace(t)
	index := `{"protocolVersion":1,"recipes":[{"intention":"Use a tool","sample":"go/samples/tool",` +
		`"primitives":["p"],"antiPatterns":["a"],"since":"1","references":["node_modules/@putnami/tool/AI.md"]}]}`
	writeFixtureFile(t, filepath.Join(root, "go", "samples", RecipeIndexFilename), index)
	writeFixtureFile(t, filepath.Join(root, "go", "samples", "tool", "main.go"), "package main\n")
	writeFixtureFile(t, filepath.Join(root, ".tools", "pub", "package.json"), `{"name":"@putnami/tool"}`)
	writeFixtureFile(t, filepath.Join(root, ".tools", "pub", "AI.md"), "# tool\n")
	gitIn(t, root, "add", "-A")
	got := recipeVerdict(BuildRecipesResult(fixtureWorkspace("w", root, appProject("pub", ".tools/pub"))))
	if got != ErrorCodeRecipeReferenceMissing {
		t.Fatalf("verdict = %q, want %s: the selector keys no package.json under .tools", got, ErrorCodeRecipeReferenceMissing)
	}
	answer := ResolveRecipeInputs(root, wsproto.InputResolveQuery{Project: ".", Selector: RecipesWorkspaceSelector})
	if slices.Contains(answer.Files, ".tools/pub/package.json") {
		t.Fatalf("files = %v, want no package.json under a dot directory", answer.Files)
	}
}

// TestRecipeBasisWalkStaysUnderTheNamedDirectories keeps the basis digest of
// an answer that names a [id] route directory from walking the workspace: it
// lists the directories above the named files, never node_modules or a
// sibling tree.
func TestRecipeBasisWalkStaysUnderTheNamedDirectories(t *testing.T) {
	root := decisionsWorkspace(t)
	index := `{"protocolVersion":1,"recipes":[{"intention":"Serve a page","sample":"web/app","files":["tasks/[id]/page.tsx"],` +
		`"primitives":["p"],"antiPatterns":["a"],"since":"1"}]}`
	writeFixtureFile(t, filepath.Join(root, "typescript", "samples", RecipeIndexFilename), index)
	writeFixtureFile(t, filepath.Join(root, "web", "app", "tasks", "[id]", "page.tsx"), "export {}\n")
	writeFixtureFile(t, filepath.Join(root, "node_modules", "bulk", "index.js"), "x\n")
	writeFixtureFile(t, filepath.Join(root, "services", "api", "main.go"), "package main\n")
	answer := ResolveRecipeInputs(root, wsproto.InputResolveQuery{Project: ".", Selector: RecipesWorkspaceSelector})
	if want := []string{"typescript/samples/recipes.json", "web/app/tasks/[id]/page.tsx"}; !reflect.DeepEqual(answer.Files, want) {
		t.Fatalf("files = %v, want %v", answer.Files, want)
	}
	directories, _, err := wsproto.InputBasisPaths(root, answer.Basis)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range directories {
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			t.Fatal(err)
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "node_modules") || strings.HasPrefix(rel, "services") {
			t.Errorf("the basis walk lists %s, which no named path lies under", rel)
		}
	}
}

// TestAnEscapedRootPathStaysSelected keeps a root file whose name needs
// escaping, a dot file included, selected by the set addRegular states.
func TestAnEscapedRootPathStaysSelected(t *testing.T) {
	root := decisionsWorkspace(t)
	for _, rel := range []string{".probe[1].md", "probe[1].md", "!notes.md"} {
		writeFixtureFile(t, filepath.Join(root, filepath.FromSlash(rel)), "x\n")
		reads := decisionReads{root: root}
		if !reads.addRegular(rel) {
			t.Fatalf("%s: not listed", rel)
		}
		files, basis := reads.answer()
		result := wsproto.InputResolveResult{Version: wsproto.InputResolveProtocolVersion, Extension: SDDExtensionName,
			Inputs: []wsproto.InputResolveAnswer{{Project: ".", Selector: RecipesWorkspaceSelector, Files: files, Basis: basis}}}
		if diags := wsproto.ValidateInputResolveResult(&result); len(diags) > 0 {
			t.Errorf("%s: the answer breaks the contract: %v", rel, diags)
		}
	}
}

// TestRecipeSelectorRefusesAnotherQuestion keeps the selector to the
// workspace step it keys.
func TestRecipeSelectorRefusesAnotherQuestion(t *testing.T) {
	root := decisionsWorkspace(t)
	for _, query := range []wsproto.InputResolveQuery{
		{Project: "web", Selector: RecipesWorkspaceSelector},
		{Project: ".", Selector: "recipes:project"},
	} {
		answer := ResolveRecipeInputs(root, query)
		if answer.Error == "" || len(answer.Files) != 0 {
			t.Errorf("answer to %+v = %+v, want an error and no file", query, answer)
		}
	}
}

// TestLiteralBasisPatternSelectsOnlyItsPath keeps a path that holds a glob
// metacharacter, such as a route directory named [id], selected by its own
// basis set and by nothing else.
func TestLiteralBasisPatternSelectsOnlyItsPath(t *testing.T) {
	for _, rel := range []string{
		"typescript/samples/03-web/src/app/tasks/[id]/page.tsx",
		"a/*/b?.md",
		"!notes.md",
		"git:odd.md",
		"plain/file.go",
	} {
		pattern := literalBasisPattern(rel)
		result := wsproto.InputResolveResult{Version: wsproto.InputResolveProtocolVersion, Extension: SDDExtensionName,
			Inputs: []wsproto.InputResolveAnswer{{Project: ".", Selector: RecipesWorkspaceSelector, Files: []string{rel},
				Basis: wsproto.InputBasis{Listing: [][]string{{pattern}}}}}}
		if diags := wsproto.ValidateInputResolveResult(&result); len(diags) > 0 {
			t.Errorf("%s: the literal pattern %q breaks the contract: %v", rel, pattern, diags)
		}
		if !wsproto.SelectsPath(rel, []string{pattern}) {
			t.Errorf("%s: the literal pattern %q does not select it", rel, pattern)
		}
	}
	for _, pair := range [][2]string{
		{"a/*/b?.md", "a/x/b1.md"},
		{"app/tasks/[id]/page.tsx", "app/tasks/i/page.tsx"},
		{"app/tasks/[id]/page.tsx", "app/tasks/[id]/other.tsx"},
		{"!notes.md", "notes.md"},
	} {
		if wsproto.SelectsPath(pair[1], []string{literalBasisPattern(pair[0])}) {
			t.Errorf("the literal pattern of %s selects %s", pair[0], pair[1])
		}
	}
}
