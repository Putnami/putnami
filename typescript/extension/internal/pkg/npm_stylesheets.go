package pkg

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"go.putnami.dev/typescript/extension/internal/build"
	"go.putnami.dev/typescript/extension/internal/project"
)

// stylesheetSideEffectPattern matches every stylesheet of the package, at any
// depth, under each bundler's reading of a sideEffects pattern.
const stylesheetSideEffectPattern = "**/*.css"

// declareStylesheetSideEffects keeps the stylesheets of the transpiled output
// loaded in a consumer's bundle when the package declares sideEffects.
//
// The transpile step gives each entry that bundles CSS a side-effect import of
// the stylesheet bun emitted for it (build.ImportsAStylesheet). A bundler drops
// a side-effect-only import of a module the package declares free of side
// effects, and may skip a side-effect-free entry that only re-exports a split
// chunk, together with its imports. So when lib holds a stylesheet and the
// package declares sideEffects as false or as a list, the published list names
// every stylesheet and every entry that imports one; a package that declares
// no sideEffects, or true, keeps every import already.
func declareStylesheetSideEffects(pkg *project.PackageJSON, libOutputPath string) error {
	raw, declared := pkg.Raw["sideEffects"]
	if !declared || strings.TrimSpace(string(raw)) == "null" {
		return nil
	}
	var importers []string
	stylesheets := false
	lib, err := os.OpenRoot(libOutputPath)
	if err != nil {
		return fmt.Errorf("listing the stylesheets of %s: %w", libOutputPath, err)
	}
	defer lib.Close()
	err = fs.WalkDir(lib.FS(), ".", func(rel string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		switch path.Ext(rel) {
		case ".css":
			stylesheets = true
		case ".js", ".mjs":
			code, err := lib.ReadFile(rel)
			if err != nil {
				return err
			}
			if build.ImportsAStylesheet(code) {
				importers = append(importers, "./"+rel)
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("listing the stylesheets of %s: %w", libOutputPath, err)
	}
	if !stylesheets {
		return nil
	}

	var patterns []string
	var flag bool
	switch {
	case json.Unmarshal(raw, &flag) == nil:
		if flag {
			return nil
		}
	case json.Unmarshal(raw, &patterns) == nil:
	default:
		return fmt.Errorf("package.json sideEffects is neither a boolean nor a list of strings: %s", raw)
	}

	present := map[string]bool{}
	for _, pattern := range patterns {
		present[pattern] = true
	}
	for _, pattern := range append([]string{stylesheetSideEffectPattern}, importers...) {
		if !present[pattern] {
			present[pattern] = true
			patterns = append(patterns, pattern)
		}
	}
	encoded, err := json.Marshal(patterns)
	if err != nil {
		return err
	}
	pkg.Raw["sideEffects"] = encoded
	return nil
}
