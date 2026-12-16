package toolchain

import (
	"reflect"
	"runtime"
	"sort"
	"strings"

	model "go.putnami.dev/cli/model/extension"
	"go.putnami.dev/tooling/cli/internal/lockfile"
)

// MovedRuntimeToolchains returns, sorted, the aliases of ext's runtime
// toolchains whose identity a task key holds differs between the lock base
// and the lock head: the identity LockedRuntimeToolchainIdentityForRefs
// derives from the head's declaration and each lock's entry for the alias's
// lock identity, on this host. A nil lock pins nothing. With foreign, the run
// executes on another platform, whose integrity and archive this host does
// not read: an alias moves when its entry differs at all.
//
// It reads the two locks and the declaration only, never a probe, so a run
// with and without the machine process answers the same. An alias whose
// identity is the same on both sides is left out: every key that holds it
// stays where it was.
func MovedRuntimeToolchains(ext *model.ExtensionDescription, base, head *lockfile.LockFile, foreign bool) []string {
	if ext == nil || ext.Runtime == nil || len(ext.Runtime.Toolchains) == 0 {
		return nil
	}
	var moved []string
	for alias, requirement := range ext.Runtime.Toolchains {
		baseEntry, basePinned := lockedToolchain(base, requirement.Lock)
		headEntry, headPinned := lockedToolchain(head, requirement.Lock)
		var differs bool
		if foreign {
			differs = basePinned != headPinned || !reflect.DeepEqual(baseEntry, headEntry)
		} else {
			differs = runtimeToolchainIdentity(requirement, baseEntry, lockedAvailable(baseEntry, basePinned)) !=
				runtimeToolchainIdentity(requirement, headEntry, lockedAvailable(headEntry, headPinned))
		}
		if differs {
			moved = append(moved, alias)
		}
	}
	sort.Strings(moved)
	return moved
}

// lockedToolchain is the entry lf pins for the lock identity, if any.
func lockedToolchain(lf *lockfile.LockFile, identity string) (lockfile.LockEntry, bool) {
	if lf == nil {
		return lockfile.LockEntry{}, false
	}
	return lf.GetToolchain(identity)
}

// lockedAvailable is the availability LockedRuntimeToolchainIdentityForRefs
// takes for a pin: an exact version with an integrity for this host.
func lockedAvailable(entry lockfile.LockEntry, pinned bool) bool {
	return pinned && strings.TrimSpace(entry.Version) != "" &&
		strings.TrimSpace(entry.IntegrityFor(runtime.GOOS, runtime.GOARCH)) != ""
}

// ForgetRuntimeToolchains drops the resolutions ext records of aliases, so
// that the next resolution of each probes it again against the workspace lock
// as it stands. A run that reuses what a held run loaded calls it for the
// aliases a lock change moved (MovedRuntimeToolchains).
func ForgetRuntimeToolchains(ext *model.ExtensionDescription, aliases []string) {
	if ext == nil {
		return
	}
	runtimeToolchainMu.Lock()
	defer runtimeToolchainMu.Unlock()
	for _, alias := range aliases {
		delete(ext.RuntimeToolchains, alias)
	}
}

// LockMovesToolchainsAtMost says whether the workspace lock of root is among
// changed and moved, since base, the lock a held run planned on, toolchain
// pins at most for this host (lockfile.WithoutHostMove); known is false when
// no such lock is known.
func LockMovesToolchainsAtMost(root string, changed []string, base []byte, known bool) bool {
	rest, move := lockfile.WithoutHostMove(root, changed, base, known)
	return move.Replan == "" && len(rest) < len(changed)
}
