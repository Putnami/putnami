package agentctx

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"

	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

const seededGoRecipes = `{
  "protocolVersion": 1,
  "recipes": [
    {
      "intention": "Add a database migration",
      "sample": "go/samples/migrations-feature",
      "primitives": ["go.putnami.dev/migratecli: Run"],
      "antiPatterns": ["A hand-rolled migrations table"],
      "since": "0.0.0-20260917065345-3cc91b658"
    }
  ]
}`

// writeBuildExtension creates a local extension whose agent content carries
// the build skill, and returns the config that opts into it.
func writeBuildExtension(t *testing.T, root string) *wsproto.Config {
	t.Helper()
	writeLocalContentExtension(t, root, "/tools/workflows", "@local/workflows", "build", "Read the recipes.\n")
	return localContentConfig("/tools/workflows", "@local/workflows")
}

// TestRenderRecipeReferenceRendersEveryIndex pins the rendered shape: one
// section per language, in the declared order, each recipe with its sample,
// primitives and anti-patterns, and no release stamp.
func TestRenderRecipeReferenceRendersEveryIndex(t *testing.T) {
	root := t.TempDir()
	writePathFile(t, root, "go/samples/recipes.json", seededGoRecipes)
	writePathFile(t, root, "typescript/samples/recipes.json",
		strings.ReplaceAll(strings.ReplaceAll(seededGoRecipes, "go/samples/migrations-feature", "typescript/samples/06-database"),
			"go.putnami.dev/migratecli: Run", "@putnami/database: sqlSourceInline"))

	rendered := renderRecipeReference(root)
	for _, want := range []string{
		"# Putnami recipes\n",
		"\n## TypeScript\n\n### Add a database migration\n\n- Sample: `typescript/samples/06-database`\n",
		"\n## Go\n\n### Add a database migration\n\n- Sample: `go/samples/migrations-feature`\n",
		"- Sample: `go/samples/migrations-feature`\n- Primitives:\n  - `go.putnami.dev/migratecli: Run`\n- Replaces:\n  - A hand-rolled migrations table\n",
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("rendered reference is missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "Since") || strings.Contains(rendered, "0.0.0-20260917065345-3cc91b658") {
		t.Errorf("the rendered reference carries a release stamp:\n%s", rendered)
	}
	if strings.Index(rendered, "## TypeScript") > strings.Index(rendered, "## Go") {
		t.Fatalf("languages are not rendered in the declared order:\n%s", rendered)
	}
	if strings.Contains(rendered, "## Python") {
		t.Fatalf("a language without an index rendered a section:\n%s", rendered)
	}
}

// TestRenderRecipeReferenceRendersNothingWithoutAUsableIndex keeps a consumer
// workspace, which has no samples, untouched, and leaves a bad index to
// recipes-validate rather than failing context generation.
func TestRenderRecipeReferenceRendersNothingWithoutAUsableIndex(t *testing.T) {
	for name, contents := range map[string]string{
		"absent":         "",
		"not json":       `{"protocolVersion":1,`,
		"unknown member": `{"protocolVersion":1,"recipes":[],"extra":true}`,
		"wrong version":  `{"protocolVersion":2,"recipes":[{"intention":"i"}]}`,
		"no recipe":      `{"protocolVersion":1,"recipes":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if contents != "" {
				writePathFile(t, root, "go/samples/recipes.json", contents)
			}
			if rendered := renderRecipeReference(root); rendered != "" {
				t.Fatalf("rendered %q, want nothing", rendered)
			}
			changed, err := writeRecipeReferences(root, writeBuildExtension(t, root))
			if err != nil || changed {
				t.Fatalf("changed = %v, err = %v; want no write", changed, err)
			}
		})
	}
}

func TestRecipeReferenceWritesOnlyBuild(t *testing.T) {
	root := t.TempDir()
	writePathFile(t, root, "go/samples/recipes.json", seededGoRecipes)
	cfg := writeBuildExtension(t, root)
	writePathFile(t, root, "tools/workflows/src/skills/plan/SKILL.md", "Legacy planning entry.\n")
	writePathFile(t, root, "tools/workflows/src/skills/plan/references/recipes.md", "Keep this legacy file untouched.\n")
	changed, err := writeRecipeReferences(root, cfg)
	if err != nil || !changed {
		t.Fatalf("write build recipes changed=%v, err=%v", changed, err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "tools/workflows/src/skills/plan/references/recipes.md")); err != nil || string(got) != "Keep this legacy file untouched.\n" {
		t.Fatalf("legacy plan reference was rewritten: %q, %v", got, err)
	}
}

// TestContextGenerateCarriesTheRecipeIndexToTheHostCopy proves the whole path:
// a committed index reaches the build skill's reference asset in
// the in-tree source and the materialized `.agents` copy in one run, and a
// second run changes nothing.
func TestContextGenerateCarriesTheRecipeIndexToTheHostCopy(t *testing.T) {
	spectest.Proves(t, "cli/contributor-workflows", "canonical-consumer-migration", "canonical-recipe-materialization")
	root := t.TempDir()
	writePathFile(t, root, "go/samples/recipes.json", seededGoRecipes)
	cfg := writeBuildExtension(t, root)

	first, err := ContextGenerateWithResult(root, cfg, nil)
	if err != nil {
		t.Fatalf("context generate: %v", err)
	}
	if !first.AgentWorkflowsChanged {
		t.Fatal("the first generation reported no change")
	}
	want := renderRecipeReference(root)
	for _, rel := range []string{
		"tools/workflows/src/skills/build/references/recipes.md",
		".agents/skills/build/references/recipes.md",
	} {
		got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if string(got) != want {
			t.Fatalf("%s =\n%s\nwant\n%s", rel, got, want)
		}
	}

	second, err := ContextGenerateWithResult(root, cfg, nil)
	if err != nil {
		t.Fatalf("second context generate: %v", err)
	}
	if second.AgentWorkflowsChanged {
		t.Fatal("a second generation over unchanged indexes rewrote a file")
	}
}

// TestCommittedRecipeReferenceMatchesTheSampleIndexes is the drift gate for
// this repository: the build skill's committed reference is exactly what
// `putnami context generate` renders from the committed indexes.
func TestCommittedRecipeReferenceMatchesTheSampleIndexes(t *testing.T) {
	repotest.Require(t)
	root := driftRepositoryRoot(t)
	want := renderRecipeReference(root)
	if want == "" {
		t.Fatal("this repository commits no usable recipe index, so this gate proved nothing")
	}
	path := filepath.Join(root, "tooling", "contributor", "src", "skills", recipeReferenceSkill, filepath.FromSlash(recipeReferenceAsset))
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read committed recipe reference: %v", err)
	}
	if string(got) != want {
		t.Fatalf("%s is stale; run `./putnamiw context generate` and commit the result", path)
	}
}

// TestRecipeDriftKeyCoversEveryInlinedFile keeps the drift gate above honest:
// it renders the bytes of every file a recipe inlines, so the test key of the
// suite that runs it names each such file, and an edit to one reruns the gate.
func TestRecipeDriftKeyCoversEveryInlinedFile(t *testing.T) {
	repotest.Require(t)
	root := driftRepositoryRoot(t)
	data, err := os.ReadFile(filepath.Join(root, "tooling", "cli-repository", "putnami.json"))
	if err != nil {
		t.Fatal(err)
	}
	var project struct {
		Options struct {
			Test struct {
				FilePatterns []string `json:"filePatterns"`
			} `json:"test"`
		} `json:"options"`
	}
	if err := json.Unmarshal(data, &project); err != nil {
		t.Fatal(err)
	}
	inlined := 0
	for _, language := range recipeIndexDirectories {
		for _, entry := range readRecipeIndex(root, language.dir) {
			for _, file := range entry.Files {
				inlined++
				target := path.Join(entry.Sample, file)
				covered := false
				for _, pattern := range project.Options.Test.FilePatterns {
					if ok, _ := path.Match(strings.TrimPrefix(pattern, "../../"), target); ok {
						covered = true
						break
					}
				}
				if !covered {
					t.Errorf("tooling/cli-repository/putnami.json test filePatterns do not name %s, which recipe %q inlines", target, entry.Intention)
				}
			}
		}
	}
	if inlined == 0 {
		t.Fatal("no recipe inlines a file, so this check proved nothing")
	}
}

// TestRenderRecipeShowsItsFilesInlineAndNamesItsReferences pins the inline
// recipe: each listed file of the sample is shown whole as a fenced block
// under its sample-relative name, in the listed order, and each reference is
// named by its AI.md path.
func TestRenderRecipeShowsItsFilesInlineAndNamesItsReferences(t *testing.T) {
	spectest.Proves(t, "cli/canonical-workspace-guidance", "recipes-carry-inline-code", "a-recipe-renders-its-files-inline-and-names-its-references")
	root := t.TempDir()
	writePathFile(t, root, "typescript/samples/recipes.json", `{"protocolVersion":1,"recipes":[{
  "intention": "Add an endpoint that validates its body and writes a table",
  "sample": "typescript/samples/06-database",
  "primitives": ["@putnami/application: endpoint().body()"],
  "antiPatterns": ["Hand-written body validation"],
  "since": "1",
  "files": ["src/tables/users.ts", "src/api/users/post.ts", "src/missing.ts"],
  "references": ["node_modules/@putnami/application/AI.md", "node_modules/@putnami/database/AI.md"]
}]}`)
	writePathFile(t, root, "typescript/samples/06-database/src/tables/users.ts", "export const Users = Table('users', {});\n")
	writePathFile(t, root, "typescript/samples/06-database/src/api/users/post.ts", "// a ``` fence inside\nexport const POST = endpoint();\n")

	rendered := renderRecipeReference(root)
	want := "- Reference:\n  - `node_modules/@putnami/application/AI.md`\n  - `node_modules/@putnami/database/AI.md`\n" +
		"\n`src/tables/users.ts`:\n\n```ts\nexport const Users = Table('users', {});\n```\n" +
		"\n`src/api/users/post.ts`:\n\n````ts\n// a ``` fence inside\nexport const POST = endpoint();\n````\n"
	if !strings.Contains(rendered, want) {
		t.Fatalf("rendered recipe is missing\n%s\nin\n%s", want, rendered)
	}
	if strings.Contains(rendered, "src/missing.ts") {
		t.Errorf("an unreadable file rendered a block:\n%s", rendered)
	}
	if strings.Contains(rendered, "#") && strings.Contains(rendered, "AI.md#") {
		t.Errorf("a reference names a section anchor:\n%s", rendered)
	}
}
