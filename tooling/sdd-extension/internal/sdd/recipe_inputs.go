package sdd

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	wsproto "go.putnami.dev/protocol/workspace"
)

// The input selector that keys the recipe step.
//
// A recipe index names its samples, the files it shows inline and the AI.md
// files it rests on, and a repository authors those names, so no pattern in
// the manifest can list them. RecipesWorkspaceSelector lists them instead,
// through the input-resolve call the core makes before it keys the task, as
// the decision selectors do (decision_inputs.go).
//
// The verdict reads three kinds of facts:
//
//   - bytes: each index, each inline file (its line count) and, for a
//     reference under node_modules/, the package.json of each workspace
//     project that holds an AI.md (its name). The answer lists these files,
//     read from the disk with the walk's exclusions (node_modules, vendor and
//     every dot directory), never from the Git candidate cut, so a file that
//     becomes a candidate with unchanged bytes is already keyed.
//   - existence: whether a sample directory, an inline file, a referenced
//     AI.md or a project holds a candidate. The task keys these with its
//     candidateFiles port, the listing of the workspace's cut with each
//     path's mode, so the answer does not list them.
//   - membership: which directories are projects. The task keys it with its
//     `git:` membership port, as project-decisions-validate does.
//
// The basis states what the answer read: the bytes of every index (content),
// and the existence of every path that decides whether a file is listed
// (listing).

// RecipesWorkspaceSelector lists what the recipe step of validate-workspace
// reads: every recipe index, the inline files its recipes show and, when a
// recipe names an AI.md under node_modules/, the package.json files that may
// publish it.
const RecipesWorkspaceSelector = "recipes:workspace"

// recipeProjectManifest is the file whose `name` says which package a
// workspace project publishes.
const recipeProjectManifest = "package.json"

// ResolveRecipeInputs answers one input-resolve query for the recipe
// selector, for the workspace at root.
func ResolveRecipeInputs(root string, query wsproto.InputResolveQuery) wsproto.InputResolveAnswer {
	answer := wsproto.InputResolveAnswer{Project: query.Project, Selector: query.Selector}
	if query.Selector != RecipesWorkspaceSelector {
		answer.Error = "@putnami/sdd expands no input selector named " + query.Selector
		return answer
	}
	reads := decisionReads{root: filepath.Clean(root), project: strings.Trim(path.Clean("/"+query.Project), "/")}
	if reads.project != "" {
		answer.Error = "recipes:workspace keys the workspace recipe step, which runs at the workspace root, not in " + query.Project
		return answer
	}
	publishedReferences := false
	for _, dir := range RecipeIndexDirectories {
		relative := path.Join(dir, RecipeIndexFilename)
		reads.addSet(true, []string{relative})
		if !reads.addRegular(relative) {
			continue
		}
		index := lenientRecipeIndex(reads.diskPath(relative))
		if index == nil {
			continue
		}
		for _, recipe := range index.Recipes {
			if validRecipeSample(recipe.Sample) {
				for _, name := range recipe.Files {
					if validRecipeSample(name) {
						reads.addRegular(path.Join(recipe.Sample, name))
					}
				}
			}
			for _, reference := range recipe.References {
				if validRecipeSample(reference) && path.Base(reference) == recipeReferenceFilename &&
					strings.HasPrefix(reference, recipeReferencePackageRoot) {
					publishedReferences = true
				}
			}
		}
	}
	if publishedReferences {
		reads.publishingManifests()
	}
	answer.Files, answer.Basis = reads.answer()
	return answer
}

// lenientRecipeIndex decodes an index without refusing unknown members, so
// the answer lists the files of every recipe the strict verdict may still
// read. An index that does not decode lists nothing more: the verdict then
// reads none of its recipes, and its bytes are keyed.
func lenientRecipeIndex(file string) *RecipeIndex {
	data, err := readOptionalBoundedRegularFile(file)
	if err != nil {
		return nil
	}
	// One Decode, as parseRecipeIndex reads it: bytes after the first value
	// are not read, so an index the verdict accepts with them is listed too.
	var index RecipeIndex
	if json.NewDecoder(bytes.NewReader(data)).Decode(&index) != nil {
		return nil
	}
	return &index
}

// publishingManifests lists the package.json of every directory on the disk
// that also holds an AI.md, outside the excluded directories: a superset of
// the workspace projects the verdict asks which package they publish, since
// the verdict skips a project under node_modules, vendor or a dot directory
// too. A directory that is no project publishes nothing, and keying it is
// harmless.
func (r *decisionReads) publishingManifests() {
	r.addSet(false, append([]string{"**/" + recipeProjectManifest}, decisionBasisExclusions...))
	r.addSet(false, append([]string{"**/" + recipeReferenceFilename}, decisionBasisExclusions...))
	_ = filepath.WalkDir(r.root, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			if entry != nil && entry.IsDir() && current != r.root {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if current != r.root && excludedDecisionDirectory(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Name() != recipeProjectManifest || !entry.Type().IsRegular() {
			return nil
		}
		dir := path.Dir(workspaceRelative(r.root, current))
		published := path.Join(dir, recipeReferenceFilename)
		if info, err := os.Lstat(r.diskPath(published)); err == nil && info.Mode().IsRegular() {
			r.addFile(path.Join(dir, recipeProjectManifest))
		}
		return nil
	})
}
