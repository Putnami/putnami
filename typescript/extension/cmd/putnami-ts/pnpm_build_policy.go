package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/typescript/extension/internal/pnpmworkspace"
)

// pnpmAllowBuildsKey is the pnpm-workspace.yaml setting that says, per
// package, whether pnpm runs its install script. pnpm refuses an install
// (ERR_PNPM_IGNORED_BUILDS) when a dependency's script is neither allowed nor
// denied there and strict builds are on.
const pnpmAllowBuildsKey = "allowBuilds"

// skippedBuilds maps a package to the dependency of it whose install script
// the toolchain makes useless: bun-plugin-tailwind depends on the `bun` npm
// package, whose script downloads a Bun binary, while the client build runs
// on the Bun the toolchain provides.
var skippedBuilds = map[string]string{"bun-plugin-tailwind": "bun"}

// legacyBuildPolicyKeys are the pnpm-workspace.yaml lists that decided a
// package's install script before allowBuilds (pnpm 10.26). A package one of
// them names keeps that decision.
var legacyBuildPolicyKeys = []string{"onlyBuiltDependencies", "ignoredBuiltDependencies", "neverBuiltDependencies"}

// withSkippedBuilds returns text with `allowBuilds: { <dep>: false }` for each
// dependency of skippedBuilds that one of declared pulls in, and the entries
// it added. An entry the repository wrote in allowBuilds, true or false, is
// kept, and so is a package one of legacyBuildPolicyKeys names.
func withSkippedBuilds(text string, declared []string) (string, []string, error) {
	decided := map[string]bool{}
	for _, key := range legacyBuildPolicyKeys {
		// A list this reader cannot parse names nothing here: pnpm reads
		// it, and the entry below only adds to what it decides.
		names, _ := pnpmworkspace.List(text, key)
		for _, name := range names {
			decided[name] = true
		}
	}
	var added []string
	for _, dep := range skippedBuildsFor(declared) {
		if decided[dep] {
			continue
		}
		updated, ok, err := pnpmworkspace.AddMappingEntry(text, pnpmAllowBuildsKey, dep, "false")
		if err != nil {
			return "", nil, err
		}
		if ok {
			text = updated
			added = append(added, dep)
		}
	}
	return text, added, nil
}

// skippedBuildsFor returns the sorted dependencies of skippedBuilds that one
// of declared pulls in.
func skippedBuildsFor(declared []string) []string {
	seen := map[string]bool{}
	for _, name := range declared {
		if dep, ok := skippedBuilds[name]; ok {
			seen[dep] = true
		}
	}
	out := make([]string, 0, len(seen))
	for dep := range seen {
		out = append(out, dep)
	}
	sort.Strings(out)
	return out
}

// ensurePNPMSkippedBuilds records in pnpm-workspace.yaml that pnpm skips the
// install script of each dependency of skippedBuilds a member or the root
// pulls in, so a strict pnpm install does not stop on it. A file that already
// holds the entries is not rewritten.
func ensurePNPMSkippedBuilds(ctx *pctx.Context, emit *jsonl.Emitter) error {
	dirs := []string{ctx.WorkspaceRoot}
	for _, member := range typeScriptMembers(ctx.WorkspaceRoot, ctx.WorkspaceProjects) {
		dirs = append(dirs, filepath.Join(ctx.WorkspaceRoot, filepath.FromSlash(member.Path)))
	}
	var declared []string
	for _, dir := range dirs {
		declared = append(declared, declaredPackages(filepath.Join(dir, workspaceMarkerFile))...)
	}
	if len(skippedBuildsFor(declared)) == 0 {
		return nil
	}
	path := pnpmWorkspaceFile(ctx.WorkspaceRoot)
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read %s: %w", pnpmworkspace.File, err)
	}
	updated, added, err := withSkippedBuilds(string(data), declared)
	if err != nil || len(added) == 0 {
		return err
	}
	for _, dep := range added {
		emit.Log("info", fmt.Sprintf("%s: %s %s: false (the toolchain's Bun replaces its install script)", pnpmworkspace.File, pnpmAllowBuildsKey, dep))
	}
	if err := os.WriteFile(path, []byte(updated), 0644); err != nil {
		return fmt.Errorf("write %s: %w", pnpmworkspace.File, err)
	}
	return nil
}

// declaredPackages returns the names of the packages a package.json declares
// in any dependency field.
func declaredPackages(path string) []string {
	data, err := os.ReadFile(path) //nolint:gosec // a manifest under the workspace root
	if err != nil {
		return nil
	}
	var pkg map[string]json.RawMessage
	if json.Unmarshal(data, &pkg) != nil {
		return nil
	}
	var names []string
	for _, field := range depsEditRemoveFields {
		var deps map[string]string
		if json.Unmarshal(pkg[field], &deps) != nil {
			continue
		}
		for name := range deps {
			names = append(names, name)
		}
	}
	return names
}
