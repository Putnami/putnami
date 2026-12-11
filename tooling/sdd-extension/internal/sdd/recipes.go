package sdd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	protocolcli "go.putnami.dev/protocol/cli"
	diag "go.putnami.dev/protocol/diagnostic"
	workspace "go.putnami.dev/tooling/sdd/extension/internal/wsview"
)

// The recipe gate of `validate-workspace`.
//
// A recipe index maps an intention ("add a database migration") to the sample
// that demonstrates it, the framework primitives that sample uses, and the
// hand-rolled shapes it replaces. `putnami context generate` renders the
// indexes into the agent guidance, so an agent plans from the sample instead
// of copying the nearest legacy code. A recipe that points at a sample which
// no longer exists sends that agent nowhere, and two recipes for one intention
// leave it to guess; this gate refuses both.
//
// An absent index is adoption, never a failure: a workspace without samples
// has nothing to index. The verdict depends on whether each named sample
// directory exists, so the task reads the workspace through its candidate cut
// (worktree.go), where a sample directory exists when it holds a candidate
// file. It is cached on what the recipes:workspace selector lists
// (recipe_inputs.go) and on the listing of that cut, so renaming, emptying or
// deleting a sample directory moves the key, and an edit elsewhere does not.

// RecipeIndexFilename is the index file inside a language samples directory.
const RecipeIndexFilename = "recipes.json"

// RecipeIndexProtocolVersion selects the exact index wire contract.
const RecipeIndexProtocolVersion = 1

// RecipeIndexDirectories are the language samples directories an index may
// live in, in the order they are validated and rendered.
var RecipeIndexDirectories = []string{"typescript/samples", "go/samples", "python/samples"}

// Recipe diagnostic codes.
const (
	ErrorCodeInvalidRecipeIndex  = "sdd.invalid_recipe_index"
	ErrorCodeRecipeSampleMissing = "sdd.recipe_sample_missing"
	ErrorCodeRecipeFileInvalid   = "sdd.recipe_file_invalid"
	// ErrorCodeRecipeReferenceMissing marks a reference to an AI.md that the
	// workspace does not hold and no workspace project publishes.
	ErrorCodeRecipeReferenceMissing = "sdd.recipe_reference_missing"
)

// recipeReferencePackageRoot prefixes a reference to the AI.md an installed
// package ships.
const recipeReferencePackageRoot = "node_modules/"

// recipeFileMaxLines bounds an inline file: the rendered index shows each one
// whole, so a recipe file is a short, complete example.
const recipeFileMaxLines = 60

// recipeReferenceFilename is the file a recipe reference names.
const recipeReferenceFilename = "AI.md"

// recipeLineMaxLength bounds every one-line field: an index is rendered whole
// into agent guidance, so a field is a line, not a document.
const recipeLineMaxLength = 256

// RecipeIndex is one committed `<lang>/samples/recipes.json`.
type RecipeIndex struct {
	ProtocolVersion int      `json:"protocolVersion"`
	Recipes         []Recipe `json:"recipes"`
}

// Recipe maps one intention to the sample that demonstrates it.
type Recipe struct {
	Intention    string   `json:"intention"`
	Sample       string   `json:"sample"`
	Primitives   []string `json:"primitives"`
	AntiPatterns []string `json:"antiPatterns"`
	Since        string   `json:"since"`
	// Files are paths relative to the sample of the files the rendered index
	// shows inline, in order.
	Files []string `json:"files,omitempty"`
	// References are the slash paths of the AI.md files the recipe rests on,
	// as a consumer workspace holds them.
	References []string `json:"references,omitempty"`
}

// RecipesReport is the typed data of one recipe judgment.
type RecipesReport struct {
	// Indexes lists the workspace-relative index files that were read.
	Indexes []string `json:"indexes"`
	// Recipes counts the recipes across every index.
	Recipes int `json:"recipes"`
	// Diagnostics carries every finding, anchored on its index file.
	Diagnostics []diag.Diagnostic `json:"diagnostics,omitempty"`
}

// BuildRecipesResult validates every committed recipe index in the worktree.
func BuildRecipesResult(ws *workspace.Workspace) (RecipesReport, error) {
	report := RecipesReport{Indexes: []string{}}
	tree, err := openWorktreeFrom(ws.Tree, ws.Root)
	if err != nil {
		return report, fmt.Errorf("recipes: %w", err)
	}
	for _, dir := range RecipeIndexDirectories {
		relative := path.Join(dir, RecipeIndexFilename)
		data, err := tree.readRegular(relative)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		report.Indexes = append(report.Indexes, relative)
		if err != nil {
			report.Diagnostics = append(report.Diagnostics, diag.Errorf(ErrorCodeInvalidRecipeIndex, relative,
				"read recipe index: %v", err))
			continue
		}
		index, findings := parseRecipeIndex(relative, data)
		report.Diagnostics = append(report.Diagnostics, findings...)
		if index == nil {
			continue
		}
		report.Recipes += len(index.Recipes)
		report.Diagnostics = append(report.Diagnostics, missingRecipeSamples(tree, relative, index)...)
		report.Diagnostics = append(report.Diagnostics, invalidRecipeFiles(tree, relative, index)...)
		report.Diagnostics = append(report.Diagnostics, missingRecipeReferences(tree, ws, relative, index)...)
	}
	sortDiagnostics(report.Diagnostics)
	if diag.HasErrors(report.Diagnostics) {
		return report, protocolcli.WithResultData(protocolcli.Classify(
			fmt.Errorf("recipes: %d error(s) in the committed recipe indexes", len(report.Diagnostics)),
			protocolcli.ErrInvalidConfig), report)
	}
	return report, nil
}

// parseRecipeIndex strictly decodes one index and validates every entry. It
// fails closed: an index with an unknown member returns nil.
func parseRecipeIndex(file string, data []byte) (*RecipeIndex, []diag.Diagnostic) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var index RecipeIndex
	if err := decoder.Decode(&index); err != nil {
		return nil, []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidRecipeIndex, file, "parse recipe index: %v", err)}
	}
	var findings []diag.Diagnostic
	if index.ProtocolVersion != RecipeIndexProtocolVersion {
		findings = append(findings, diag.Errorf(ErrorCodeInvalidRecipeIndex, file+"#protocolVersion",
			"protocolVersion %d is not supported (want %d)", index.ProtocolVersion, RecipeIndexProtocolVersion))
	}
	seen := make(map[string]int, len(index.Recipes))
	for i, recipe := range index.Recipes {
		field := fmt.Sprintf("%s#recipes[%d]", file, i)
		findings = append(findings, validateRecipe(field, recipe)...)
		key := strings.ToLower(strings.TrimSpace(recipe.Intention))
		if first, duplicate := seen[key]; duplicate && key != "" {
			findings = append(findings, diag.Errorf(ErrorCodeInvalidRecipeIndex, field+".intention",
				"intention %q already appears in recipes[%d]; an intention has exactly one recipe", recipe.Intention, first))
			continue
		}
		seen[key] = i
	}
	return &index, findings
}

func validateRecipe(field string, recipe Recipe) []diag.Diagnostic {
	var findings []diag.Diagnostic
	for member, value := range map[string]string{"intention": recipe.Intention, "since": recipe.Since} {
		findings = append(findings, validateRecipeLine(field+"."+member, value)...)
	}
	if !validRecipeSample(recipe.Sample) {
		findings = append(findings, diag.Errorf(ErrorCodeInvalidRecipeIndex, field+".sample",
			"sample %q must be a clean workspace-relative slash path", recipe.Sample))
	}
	for member, values := range map[string][]string{"primitives": recipe.Primitives, "antiPatterns": recipe.AntiPatterns} {
		if len(values) == 0 {
			findings = append(findings, diag.Errorf(ErrorCodeInvalidRecipeIndex, field+"."+member,
				"%s must list at least one entry", member))
		}
		for i, value := range values {
			findings = append(findings, validateRecipeLine(fmt.Sprintf("%s.%s[%d]", field, member, i), value)...)
		}
	}
	for i, file := range recipe.Files {
		if !validRecipeSample(file) {
			findings = append(findings, diag.Errorf(ErrorCodeInvalidRecipeIndex, fmt.Sprintf("%s.files[%d]", field, i),
				"file %q must be a clean slash path relative to the sample", file))
		}
	}
	for i, reference := range recipe.References {
		if !validRecipeSample(reference) || path.Base(reference) != recipeReferenceFilename {
			findings = append(findings, diag.Errorf(ErrorCodeInvalidRecipeIndex, fmt.Sprintf("%s.references[%d]", field, i),
				"reference %q must be the clean slash path of an %s", reference, recipeReferenceFilename))
		}
	}
	return findings
}

// missingRecipeReferences reports every reference whose AI.md is neither a
// file of the worktree nor, for node_modules/<package>/AI.md, the AI.md of the
// workspace project whose package.json names that package. A project under
// node_modules, vendor or a dot directory publishes nothing here.
func missingRecipeReferences(tree *worktree, ws *workspace.Workspace, file string, index *RecipeIndex) []diag.Diagnostic {
	var published map[string]bool
	publishes := func(pkg string) bool {
		if published == nil {
			published = map[string]bool{}
			for _, p := range ws.Projects {
				// The recipes:workspace selector never walks into these
				// directories, so a package.json there is not keyed: a
				// project there publishes nothing to a recipe.
				if withinExcluded(p.Path) {
					continue
				}
				data, err := tree.readRegular(path.Join(p.Path, "package.json"))
				if err != nil {
					continue
				}
				var manifest struct {
					Name string `json:"name"`
				}
				if json.Unmarshal(data, &manifest) == nil && manifest.Name != "" &&
					tree.isRegular(path.Join(p.Path, recipeReferenceFilename)) {
					published[manifest.Name] = true
				}
			}
		}
		return published[pkg]
	}
	var findings []diag.Diagnostic
	for i, recipe := range index.Recipes {
		for j, reference := range recipe.References {
			if !validRecipeSample(reference) || path.Base(reference) != recipeReferenceFilename {
				continue
			}
			if tree.isRegular(reference) {
				continue
			}
			if pkg, ok := strings.CutPrefix(path.Dir(reference), recipeReferencePackageRoot); ok && publishes(pkg) {
				continue
			}
			findings = append(findings, diag.Errorf(ErrorCodeRecipeReferenceMissing, fmt.Sprintf("%s#recipes[%d].references[%d]", file, i, j),
				"recipe %q names %s, which this worktree does not hold and no workspace project publishes", recipe.Intention, reference))
		}
	}
	return findings
}

// invalidRecipeFiles reports every inline file that is not a regular file of
// its recipe's sample in this worktree, or that is longer than
// recipeFileMaxLines lines.
func invalidRecipeFiles(tree *worktree, file string, index *RecipeIndex) []diag.Diagnostic {
	var findings []diag.Diagnostic
	for i, recipe := range index.Recipes {
		if !validRecipeSample(recipe.Sample) {
			continue
		}
		for j, name := range recipe.Files {
			if !validRecipeSample(name) {
				continue
			}
			field := fmt.Sprintf("%s#recipes[%d].files[%d]", file, i, j)
			relative := path.Join(recipe.Sample, name)
			data, err := tree.readRegular(relative)
			if err != nil {
				findings = append(findings, diag.Errorf(ErrorCodeRecipeFileInvalid, field,
					"recipe %q shows %s, which is not a file of its sample in this worktree", recipe.Intention, relative))
				continue
			}
			if lines := strings.Count(strings.TrimRight(string(data), "\n"), "\n") + 1; lines > recipeFileMaxLines {
				findings = append(findings, diag.Errorf(ErrorCodeRecipeFileInvalid, field,
					"recipe %q shows %s, %d lines, beyond the limit of %d", recipe.Intention, relative, lines, recipeFileMaxLines))
			}
		}
	}
	return findings
}

// validRecipeSample reports a clean, workspace-relative slash path that stays
// inside the worktree.
func validRecipeSample(sample string) bool {
	clean := path.Clean(sample)
	return sample != "" && clean == sample && !path.IsAbs(clean) && clean != ".." &&
		!strings.HasPrefix(clean, "../") && !strings.Contains(sample, `\`)
}

func validateRecipeLine(field, value string) []diag.Diagnostic {
	switch {
	case strings.TrimSpace(value) == "":
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidRecipeIndex, field, "the value is required")}
	case strings.ContainsAny(value, "\r\n"):
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidRecipeIndex, field, "the value must be one line")}
	case len(value) > recipeLineMaxLength:
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidRecipeIndex, field,
			"the value is %d bytes, beyond the limit of %d", len(value), recipeLineMaxLength)}
	}
	return nil
}

// missingRecipeSamples reports every recipe whose sample is not a directory in
// this worktree. A symlink is not followed: a sample is committed content.
func missingRecipeSamples(tree *worktree, file string, index *RecipeIndex) []diag.Diagnostic {
	var findings []diag.Diagnostic
	for i, recipe := range index.Recipes {
		if !validRecipeSample(recipe.Sample) {
			// validateRecipe already refused it; a path that may leave the
			// worktree is never stat'ed.
			continue
		}
		if tree.isDir(recipe.Sample) {
			continue
		}
		findings = append(findings, diag.Errorf(ErrorCodeRecipeSampleMissing, fmt.Sprintf("%s#recipes[%d].sample", file, i),
			"recipe %q names sample %s, which is not a directory in this worktree", recipe.Intention, recipe.Sample))
	}
	return findings
}
