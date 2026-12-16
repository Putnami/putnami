package lockfile

import (
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
)

// HostMove is what a change of the workspace lock moves for a run on one
// host that holds what it loaded and planned on the earlier lock.
type HostMove struct {
	// Replan says why the change moves what a run loads and plans, and the
	// run loads and plans again; "" when it moves toolchain pins at most.
	Replan string
	// Toolchains are, sorted, the lock identities whose toolchain entry
	// moved for the host. Empty with an empty Replan, the change moved only
	// other platforms' archives and integrities, which the host reads
	// nowhere.
	Toolchains []string
}

// CompareForHost compares the lock documents base and head as a run on the
// platform goos/goarch reads them. A lock that is absent or cannot be read, a
// workspace that builds its CLI from source, and any change but of toolchain
// entries replan: a moved format version, CLI, extension or template pin, an
// agent artifact, or a section a later format adds. Every entry is compared
// without the archives and integrities of other platforms.
func CompareForHost(base, head []byte, goos, goarch string) HostMove {
	if base == nil || head == nil {
		return HostMove{Replan: "the lock is absent on one side"}
	}
	before, err := ParseLockFile(base)
	if err != nil || before == nil {
		return HostMove{Replan: "the earlier lock cannot be read"}
	}
	after, err := ParseLockFile(head)
	if err != nil || after == nil {
		return HostMove{Replan: "the lock cannot be read"}
	}
	host := PlatformKey(goos, goarch)
	switch {
	case (before.CLI != nil && before.CLI.IsWorkspaceSource()) || (after.CLI != nil && after.CLI.IsWorkspaceSource()):
		return HostMove{Replan: "the workspace builds its CLI from source"}
	case before.Version != after.Version:
		return HostMove{Replan: "the lock's format version moved"}
	case !reflect.DeepEqual(hostEntryOf(before.CLI, host), hostEntryOf(after.CLI, host)):
		return HostMove{Replan: "the CLI pin moved"}
	case movedEntries(before.Extensions, after.Extensions, host) != nil:
		return HostMove{Replan: "an extension pin moved"}
	case movedEntries(before.Templates, after.Templates, host) != nil:
		return HostMove{Replan: "a template pin moved"}
	case !reflect.DeepEqual(withoutToolchains(before, host), withoutToolchains(after, host)):
		return HostMove{Replan: "the lock moved more than toolchain pins"}
	}
	return HostMove{Toolchains: movedEntries(before.Toolchains, after.Toolchains, host)}
}

// withoutToolchains is lf as a run on host reads it, without its toolchain
// entries: every pin without the archives and integrities of other
// platforms. Two locks whose toolchain entries alone differ give the same
// document, whatever section the lock holds or gains.
func withoutToolchains(lf *LockFile, host string) LockFile {
	projected := *lf
	projected.Toolchains = nil
	projected.CLI = hostEntryOf(lf.CLI, host)
	projected.Extensions = hostEntries(lf.Extensions, host)
	projected.Templates = hostEntries(lf.Templates, host)
	return projected
}

// hostEntries is entries with each entry as host reads it (hostEntry); nil
// for an empty map, so an absent section and an empty one compare equal.
func hostEntries(entries map[string]LockEntry, host string) map[string]LockEntry {
	if len(entries) == 0 {
		return nil
	}
	projected := make(map[string]LockEntry, len(entries))
	for name, entry := range entries {
		projected[name] = hostEntry(entry, host)
	}
	return projected
}

// movedEntries are, sorted, the names whose entry differs between before and
// after for host, an entry present on one side only included; nil when none.
func movedEntries(before, after map[string]LockEntry, host string) []string {
	var moved []string
	for _, name := range slices.Sorted(maps.Keys(before)) {
		entry, ok := after[name]
		if !ok || !reflect.DeepEqual(hostEntry(before[name], host), hostEntry(entry, host)) {
			moved = append(moved, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(after)) {
		if _, ok := before[name]; !ok {
			moved = append(moved, name)
		}
	}
	slices.Sort(moved)
	return slices.Compact(moved)
}

// hostEntryOf is hostEntry of *entry, or nil.
func hostEntryOf(entry *LockEntry, host string) *LockEntry {
	if entry == nil {
		return nil
	}
	projected := hostEntry(*entry, host)
	return &projected
}

// hostEntry is entry without the archives and integrities of platforms other
// than host.
func hostEntry(entry LockEntry, host string) LockEntry {
	archive, hasArchive := entry.Archives[host]
	integrity, hasIntegrity := entry.Integrities[host]
	entry.Archives, entry.Integrities = nil, nil
	if hasArchive {
		entry.Archives = map[string]LockArchive{host: archive}
	}
	if hasIntegrity {
		entry.Integrities = map[string]string{host: integrity}
	}
	return entry
}

// WithoutHostMove weighs a change of the workspace lock among changed,
// absolute paths of the worktree at root, for a run that reuses what a held
// run loaded and planned on base, the lock as the held run read it; held is
// false when no such lock is known. When the lock is among changed and its
// change moves toolchain pins at most for this host (CompareForHost), it
// returns changed without the lock, and the move. Otherwise it returns
// changed as it is, and a move whose Replan says why when the lock is among
// changed.
func WithoutHostMove(root string, changed []string, base []byte, held bool) ([]string, HostMove) {
	lock := filepath.Join(root, LockFilename)
	i := slices.Index(changed, lock)
	if i < 0 {
		return changed, HostMove{}
	}
	if !held {
		return changed, HostMove{Replan: "the lock the held run planned on is not known"}
	}
	head, err := os.ReadFile(lock)
	if err != nil {
		return changed, HostMove{Replan: "the lock cannot be read"}
	}
	move := CompareForHost(base, head, runtime.GOOS, runtime.GOARCH)
	if move.Replan != "" {
		return changed, move
	}
	return slices.Delete(slices.Clone(changed), i, i+1), move
}

// MovesToolchainsAtMost says whether the workspace lock of root is among
// changed and moved, since base, toolchain pins at most for this host
// (WithoutHostMove); known is false when no base is known.
func MovesToolchainsAtMost(root string, changed []string, base []byte, known bool) bool {
	rest, move := WithoutHostMove(root, changed, base, known)
	return move.Replan == "" && len(rest) < len(changed)
}
