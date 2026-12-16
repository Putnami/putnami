package engine

import (
	"context"
	"path/filepath"
	"slices"

	extensionmodel "go.putnami.dev/cli/model/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/lockfile"
)

// A run on a changed tree whose changed paths include the workspace lock
// weighs the lock's change rather than its name (lockfile.CompareForHost).
// A change that moves only other platforms' archives and integrities moves
// nothing this host reads. A change that moves toolchain pins at most moves
// only the resolution of the moved toolchains: the run takes what the held
// run loaded and planned, resolves those toolchains again on the held
// extensions before any key, and the scheduler keys only the tasks whose
// toolchain moved, and the tasks that fold their keys (heldWitness). Any
// other change, an extension, CLI or template pin, a workspace that builds
// its CLI from source, or a toolchain an extension runtime is prepared with,
// loads and plans the run whole.

// HeldToolchainStore is the optional half of HeldChanged a worker that lets a
// run take the held run while the Putnami home's toolchain store moved with a
// lock change implements: ToolchainStoreMoved says it moved, as the install
// of a moved pin moves it, for a run in root.
type HeldToolchainStore interface {
	ToolchainStoreMoved(root string) bool
}

// toolchainStoreMoved is memory's answer to ToolchainStoreMoved, or false.
func toolchainStoreMoved(memory any, root string) bool {
	store, ok := memory.(HeldToolchainStore)
	return ok && store.ToolchainStoreMoved(root)
}

// withoutLockMove is changed without the workspace lock when its change since
// the lock the held run planned on moves toolchain pins at most, and the
// move, with that lock (lockfile.WithoutHostMove).
func withoutLockMove(memory any, root string, changed []string) ([]string, lockfile.HostMove, []byte) {
	var base []byte
	known := false
	if held, ok := memory.(scheduler.HeldLock); ok {
		base, known = held.ChangedLock(root)
	}
	rest, move := lockfile.WithoutHostMove(root, changed, base, known)
	return rest, move, base
}

// resolveMovedToolchains mutates the extension descriptions the held run
// loaded, which its plan's jobs share, before the run decides to reuse them:
// the resolutions it forgets and resolves again are then the lock's as it
// stands. Two rules of the worker keep a stale resolution from reaching a
// later key: the run that mutated them ends by replacing or dropping the held
// run, as every run that is not a settling run does (machineproc's keep,
// TestEveryRunButASettlingRunDropsTheHeldRun); and a settling run, which
// leaves the held run in place, is never offered a changed tree (beforeRun),
// so never reaches this mutation.
//
// resolveMovedToolchains resolves again, on the extensions held's plan runs,
// the runtime toolchains whose identity moved between base, the lock the held
// run planned on, and the lock as it stands (toolchain.MovedRuntimeToolchains),
// and, with store, the toolchain store having moved since, every toolchain
// their tasks declare. It returns why the run must load and plan instead, or
// "". A toolchain an extension runtime is prepared with is never resolved
// again: one whose identity moved loads and plans the run.
func resolveMovedToolchains(ctx context.Context, req *Request, held *heldRun, base []byte, store bool) string {
	run := held.run
	before, err := lockfile.ParseLockFile(base)
	if err != nil || before == nil {
		return "the lock the held run planned on cannot be read"
	}
	after, err := lockfile.ReadLockFile(held.root)
	if err != nil || after == nil {
		return "the lock cannot be read"
	}
	extensions := heldExtensions(run)
	moved := make(map[*extensionmodel.ExtensionDescription][]string, len(extensions))
	for _, ext := range extensions {
		aliases := toolchain.MovedRuntimeToolchains(ext, before, after, false)
		var prepared []string
		if ext.Runtime != nil && ext.Runtime.Prepare != nil {
			prepared = ext.Runtime.Prepare.Toolchains
		}
		if slices.ContainsFunc(aliases, func(alias string) bool { return slices.Contains(prepared, alias) }) {
			return "the lock moved a toolchain the runtime of " + ext.Name + " is prepared with"
		}
		if store {
			for alias := range ext.RuntimeToolchains {
				if !slices.Contains(prepared, alias) && !slices.Contains(aliases, alias) {
					aliases = append(aliases, alias)
				}
			}
		}
		if len(aliases) == 0 {
			continue
		}
		moved[ext] = aliases
	}
	if len(moved) == 0 {
		return ""
	}
	for ext, aliases := range moved {
		toolchain.ForgetRuntimeToolchains(ext, aliases)
	}
	if err := scheduler.ResolveRuntimeToolchainsAgain(ctx, run.ws, run.extensions, req.Commands, run.planned); err != nil {
		return "the lock moved toolchain pins, which did not resolve again: " + err.Error()
	}
	return ""
}

// heldExtensions are the extensions run synchronized and discovered, and
// those its planned jobs run, each once.
func heldExtensions(run *plannedRun) []*extensionmodel.ExtensionDescription {
	var extensions []*extensionmodel.ExtensionDescription
	add := func(ext *extensionmodel.ExtensionDescription) {
		if ext != nil && !slices.Contains(extensions, ext) {
			extensions = append(extensions, ext)
		}
	}
	for _, ext := range run.extensions {
		add(ext)
	}
	if run.discovered != nil {
		for _, ext := range run.discovered.Extensions {
			add(ext)
		}
	}
	for _, job := range run.planned {
		if job != nil {
			add(job.Extension)
		}
	}
	return extensions
}

// lockPath is the workspace lock of root.
func lockPath(root string) string {
	return filepath.Join(root, lockfile.LockFilename)
}
