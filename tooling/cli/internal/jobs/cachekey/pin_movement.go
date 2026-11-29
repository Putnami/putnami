package cachekey

import (
	"errors"
	"fmt"
	"sort"

	"go.putnami.dev/sdk/extension/dirlink"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/store"
)

// PinMovement compares the implementation digests the tasks of ext, an
// installed extension, key on (installedEntryDigest) with the ones they would
// key on under the installed tree at baseDir, another archive of the same
// extension: the base pin of a change that moved it (CLI ADR 0140).
//
// every is true when the files beside the runtime's executables differ, which
// re-keys every task of the extension; the base tree is then a different
// manifest too, and no entry is compared. Otherwise moved lists, sorted, the
// runtime entries whose tasks' digest differs: "" for the tasks that run the
// main executable, the entry's name for the others. Both digests are derived
// with ext's runtime declaration, which is the base's whenever the trees
// beside the executables are equal: that tree covers the manifest.
func PinMovement(
	workspaceRoot string,
	ext *extension.ExtensionDescription,
	baseDir string,
	cache *store.CacheManager,
) (every bool, moved []string, err error) {
	if ext == nil || ext.LocalSource {
		return false, nil, errors.New("not an installed extension")
	}
	head, err := installedExtensionDigests(workspaceRoot, ext, cache)
	if err != nil {
		return false, nil, err
	}
	if head == nil {
		return false, nil, fmt.Errorf("extension %q is not installed", ext.Name)
	}
	root, err := dirlink.Resolve(baseDir)
	if err != nil {
		return false, nil, fmt.Errorf("resolve the base tree of %q: %w", ext.Name, err)
	}
	record, err := installedTreeRecord(workspaceRoot, ext.Name, root, installedExecutablePaths(ext))
	if err != nil {
		return false, nil, err
	}
	base, ok := parseInstalledRecord(record)
	if !ok {
		return false, nil, fmt.Errorf("digest the base tree of %q: malformed record", ext.Name)
	}
	if base.Tree != head.Tree {
		return true, nil, nil
	}
	entries := []string{""}
	if ext.Runtime != nil {
		for name := range ext.Runtime.Entries {
			entries = append(entries, name)
		}
	}
	sort.Strings(entries)
	for _, entry := range entries {
		if installedEntryDigestOf(base, ext, entry) != installedEntryDigestOf(head, ext, entry) {
			moved = append(moved, entry)
		}
	}
	return false, moved, nil
}
