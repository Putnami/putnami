package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.putnami.dev/typescript/extension/internal/pnpmworkspace"
)

// checkPNPMMembersInstallable fails when pnpm would leave a member without
// its dependencies: a member the `packages` of pnpm-workspace.yaml does not
// include, which pnpm skips while it reports success, or a `catalog:`
// dependency of a member whose catalog has no entry for it, which pnpm
// refuses without naming the project. The error names the project and the
// package. A template member (templateMember) is no package and is not
// checked. The catalogs are read only when a member references one.
func checkPNPMMembersInstallable(root string, members []typeScriptMember) error {
	data, err := os.ReadFile(pnpmWorkspaceFile(root))
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read %s: %w", pnpmworkspace.File, err)
	}
	patterns, _, err := pnpmworkspace.Packages(string(data))
	if err != nil {
		return err
	}
	var cats *pnpmworkspace.Catalogs
	var problems []string
	for _, member := range members {
		if templateMember(root, member.Path) {
			continue
		}
		if !pnpmListIncludes(patterns, member.Path) {
			problems = append(problems, fmt.Sprintf(
				"project %s (%s) is not a package of the pnpm workspace: the packages of %s do not include it, so pnpm installs none of its dependencies",
				member.Name, member.Path, pnpmworkspace.File))
			continue
		}
		for _, dep := range memberCatalogDependencies(root, member.Path) {
			if cats == nil {
				read, err := pnpmworkspace.ReadCatalogs(string(data))
				if err != nil {
					return err
				}
				cats = &read
			}
			if _, ok := pnpmCatalog(*cats, dep.catalog)[dep.name]; !ok {
				problems = append(problems, fmt.Sprintf(
					"project %s (%s) depends on %s through %s%s, and %s declares no %s entry for it",
					member.Name, member.Path, dep.name, catalogProtocol, dep.catalog, pnpmworkspace.File, pnpmCatalogKey(dep.catalog)))
			}
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("pnpm would leave members without their dependencies:\n  %s", strings.Join(problems, "\n  "))
}

// pnpmCatalog returns the entries of the catalog a catalog:<name> reference
// selects, as pnpm reads it: catalog: and catalog:default read the top-level
// `catalog`, else `catalogs.default`.
func pnpmCatalog(cats pnpmworkspace.Catalogs, name string) map[string]string {
	if name == "" || name == "default" {
		if len(cats.Default) > 0 {
			return cats.Default
		}
		return cats.Named["default"]
	}
	return cats.Named[name]
}

// pnpmCatalogKey names the catalog a catalog: reference selects.
func pnpmCatalogKey(catalog string) string {
	if catalog == "" || catalog == "default" {
		return "catalog"
	}
	return "catalogs." + catalog
}

// pnpmListIncludes reports whether the packages list includes the member at
// rel: an entry matches it and no later exclusion does.
func pnpmListIncludes(patterns []string, rel string) bool {
	included := false
	for _, entry := range patterns {
		pattern, negated := memberPattern(entry)
		if matchMemberPattern(pattern, rel) {
			included = !negated
		}
	}
	return included
}

// memberCatalogDependencies returns the catalog: dependencies the member's
// package.json declares, sorted by name.
func memberCatalogDependencies(root, rel string) []catalogPutnamiRef {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel), workspaceMarkerFile)) //nolint:gosec // a member manifest under the workspace root
	if err != nil {
		return nil
	}
	var pkg struct {
		Dependencies         map[string]string `json:"dependencies"`
		DevDependencies      map[string]string `json:"devDependencies"`
		OptionalDependencies map[string]string `json:"optionalDependencies"`
		PeerDependencies     map[string]string `json:"peerDependencies"`
	}
	if json.Unmarshal(data, &pkg) != nil {
		return nil
	}
	seen := map[string]catalogPutnamiRef{}
	for _, set := range []map[string]string{pkg.Dependencies, pkg.DevDependencies, pkg.OptionalDependencies, pkg.PeerDependencies} {
		for name, spec := range set {
			if catalog, ok := catalogNameFromSpec(spec); ok {
				ref := catalogPutnamiRef{name: name, catalog: catalog}
				seen[ref.key()] = ref
			}
		}
	}
	out := make([]catalogPutnamiRef, 0, len(seen))
	for _, ref := range seen {
		out = append(out, ref)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key() < out[j].key() })
	return out
}
