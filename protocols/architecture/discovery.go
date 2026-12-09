package architecture

import "strings"

// SkipDiscoveryDirectory reports a directory that manifest discovery never
// enters: a dependency tree (node_modules, vendor) or a hidden directory,
// which covers VCS, tool state and generated outputs. Every reader that walks
// a workspace for ManifestFilename uses it, so they all find the same
// manifests. Visible fixtures and testdata stay in: skipping them would let a
// declared domain vanish by rename.
func SkipDiscoveryDirectory(name string) bool {
	return name == "node_modules" || name == "vendor" || strings.HasPrefix(name, ".")
}
