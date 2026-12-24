package main

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// pnpmResolveAgain are the options that make pnpm resolve the workspace again
// right after an install: the first where it would trust its lockfile, the
// second where it would find nothing changed since and stop. Each entry the
// lockfile holds keeps its version, and one it recorded wrong is written as it
// should be; --fix-lockfile does too, and rewrites unrelated entries.
var pnpmResolveAgain = []string{"--no-prefer-frozen-lockfile", "--config.optimistic-repeat-install=false"}

// pnpmRemoval matches an override that removes a package, such as
// 'left-pad': '-' or 'left-pad@^1.0.0': '-' in pnpm-workspace.yaml or the root
// package.json. An override under a parent, parent>left-pad, leaves a member's
// own dependency.
var pnpmRemoval = regexp.MustCompile(`(?m)(?:^|[{,])\s*['"]?(@?[\w.-]+(?:/[\w.-]+)?)(?:@[^'":]*)?['"]?\s*:\s*(?:'-'|"-")`)

// pnpmPlugAndPlay matches the state of an install with the pnp linker.
var pnpmPlugAndPlay = regexp.MustCompile(`"?nodeLinker"?\s*:\s*"?pnp\b`)

// unresolvedPackage is a package a manifest of the workspace declares that a
// successful pnpm install left without a folder.
type unresolvedPackage struct {
	// member is the workspace-relative directory of the manifest, "." for the
	// root.
	member string
	name   string
}

// unresolvedPNPMPackages returns the dependencies and devDependencies of the
// root and the members that resolve to no folder after an install, by member
// and name. A successful pnpm install can leave them: when a package.json
// gains a dependency that another member locks already, pnpm 12.3.4 records it
// without the suffix of its peers, such as 5.0.9 for 5.0.9(react@19.2.3), and
// links the package to a folder that is not in its store. pnpm 10.28.0,
// 11.29.1 and 12.30.1 record it right. A path dependency, link: or file:, is
// the repository's own and is not checked, nor is a workspace whose
// linker is pnp, which writes no folder, or one without the state pnpm writes,
// node_modules/.modules.yaml. A package a setting leaves out has no link and is no failure: one of a group
// the install did not include, such as devDependencies in production, one an
// override of "-" removes, and any when a .pnpmfile may remove it.
func unresolvedPNPMPackages(root string, members []typeScriptMember) []unresolvedPackage {
	state, err := os.ReadFile(filepath.Join(root, "node_modules", ".modules.yaml")) //nolint:gosec // the state pnpm writes under the workspace root
	if err != nil || pnpmPlugAndPlay.Match(state) {
		return nil
	}
	hooked := false
	for _, name := range []string{".pnpmfile.cjs", ".pnpmfile.mjs"} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			hooked = true
		}
	}
	settings, _ := os.ReadFile(pnpmWorkspaceFile(root)) //nolint:gosec // the pnpm settings of the workspace root
	manifest, _ := os.ReadFile(filepath.Join(root, workspaceMarkerFile))
	var removed []string
	for _, match := range pnpmRemoval.FindAllStringSubmatch(string(settings)+"\n"+string(manifest), -1) {
		removed = append(removed, match[1])
	}
	leftOut := func(group, name string) bool {
		return hooked || slices.Contains(removed, name) ||
			regexp.MustCompile(`"?`+group+`"?\s*:\s*false`).Match(state)
	}
	dirs := []string{"."}
	for _, member := range members {
		if !templateMember(root, member.Path) {
			dirs = append(dirs, member.Path)
		}
	}
	var out []unresolvedPackage
	for _, dir := range dirs {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dir), workspaceMarkerFile)) //nolint:gosec // a member manifest under the workspace root
		if err != nil {
			continue
		}
		var pkg struct {
			Dependencies         map[string]string `json:"dependencies"`
			DevDependencies      map[string]string `json:"devDependencies"`
			OptionalDependencies map[string]string `json:"optionalDependencies"`
		}
		if json.Unmarshal(data, &pkg) != nil {
			continue
		}
		for group, set := range map[string]map[string]string{"dependencies": pkg.Dependencies, "devDependencies": pkg.DevDependencies} {
			for name, spec := range set {
				// pnpm reads a package of both as optional
				if _, optional := pkg.OptionalDependencies[name]; optional {
					continue
				}
				if strings.HasPrefix(spec, "link:") || strings.HasPrefix(spec, "file:") {
					continue
				}
				if found, dangling := installedFrom(root, dir, name); !found && (dangling || !leftOut(group, name)) {
					out = append(out, unresolvedPackage{member: dir, name: name})
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].member+"\x00"+out[i].name < out[j].member+"\x00"+out[j].name
	})
	return slices.Compact(out)
}

// installedFrom reports whether the package name resolves from the
// workspace-relative directory dir, in its node_modules or in one above it up
// to the root, and otherwise whether one of them holds a dangling link for it.
func installedFrom(root, dir, name string) (found, dangling bool) {
	for {
		entry := filepath.Join(root, filepath.FromSlash(dir), "node_modules", filepath.FromSlash(name))
		if _, err := os.Stat(entry); err == nil {
			return true, false
		}
		if _, err := os.Lstat(entry); err == nil {
			// Node.js stops at no broken link, and an install that left one is not done
			dangling = true
		}
		if dir == "." {
			return false, dangling
		}
		dir = path.Dir(dir)
	}
}

// describeUnresolved lists unresolved packages by member, for a message.
func describeUnresolved(packages []unresolvedPackage) string {
	var members []string
	names := map[string][]string{}
	for _, p := range packages {
		if _, ok := names[p.member]; !ok {
			members = append(members, p.member)
		}
		names[p.member] = append(names[p.member], p.name)
	}
	parts := make([]string, len(members))
	for i, member := range members {
		where := member
		if member == "." {
			where = "the workspace root"
		}
		parts[i] = where + " declares " + strings.Join(names[member], ", ")
	}
	return strings.Join(parts, "; ")
}
