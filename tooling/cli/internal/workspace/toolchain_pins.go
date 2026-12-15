package workspace

import (
	"path"
	"slices"
	"sort"
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	model "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/sdk/extension/gitread"
	putnamigit "go.putnami.dev/tooling/cli/internal/git"
	"go.putnami.dev/tooling/cli/internal/lockfile"
)

// toolchainMovementFunc returns, sorted, the runtime toolchain aliases of
// ext whose identity a task key holds differs between the lock base and the
// lock head, a nil lock pinning nothing. With foreign, the run executes on
// another platform. The toolchain resolution owns it
// (toolchain.MovedRuntimeToolchains).
type toolchainMovementFunc func(ext *extensionmodel.ExtensionDescription, base, head *lockfile.LockFile, foreign bool) []string

// ToolchainComparison is the answer CompareToolchains gives for one loaded
// extension some of whose runtime toolchains moved.
type ToolchainComparison struct {
	// Extension is the extension's name.
	Extension string
	// Moved are, sorted, the extension's runtime toolchain aliases whose
	// identity moved: every task that declares one re-keys.
	Moved []string
	// Locks are, sorted, the lock identities of Moved.
	Locks []string
	// Runtime is true when the extension is local, unless its path relative
	// to the workspace leaves it, and prepares its runtime with a moved alias: its implementation digest holds that
	// toolchain, so every task of it re-keys.
	Runtime bool
	// Reason says why every alias counts as moved: a lock could not be read.
	// Empty when the two locks were compared.
	Reason string
}

// CompareToolchainPins answers ImpactedSelectionOptions.CompareToolchains:
// for each extension the run loaded, the runtime toolchain aliases whose
// identity moved between the lock at diffBase and the tree's lock. A base
// that records no lock pins nothing. A lock either side cannot parse counts
// every alias as moved: selection stays narrow only on a proof. It reads the
// two locks and the loaded declarations alone, so a run with and without the
// machine process answers the same.
func CompareToolchainPins(
	ws *model.Workspace,
	extensions []*extensionmodel.ExtensionDescription,
	diffBase string,
	foreign bool,
	movement toolchainMovementFunc,
) []ToolchainComparison {
	if ws == nil || movement == nil {
		return nil
	}
	reason := ""
	head, err := lockfile.ReadLockFile(ws.Root)
	if err != nil {
		reason = "read the lock: " + err.Error()
	}
	var base *lockfile.LockFile
	if data, ok := putnamigit.FileAtRevision(ws.Root, diffBase, lockfile.LockFilename); ok {
		if base, err = lockfile.ParseLockFile(data); err != nil && reason == "" {
			reason = "read the base lock: " + err.Error()
		}
	} else if !recordsNoLock(ws.Root, diffBase) && reason == "" {
		// Only a base proved to hold no lock pins nothing: one git could
		// not read may have pinned what the tree dropped.
		reason = "the base lock cannot be read"
	}
	seen := make(map[string]bool, len(extensions))
	var answers []ToolchainComparison
	for _, ext := range extensions {
		if ext == nil || ext.Name == "" || seen[ext.Name] || ext.Runtime == nil || len(ext.Runtime.Toolchains) == 0 {
			continue
		}
		seen[ext.Name] = true
		var moved []string
		if reason != "" {
			for alias := range ext.Runtime.Toolchains {
				moved = append(moved, alias)
			}
			sort.Strings(moved)
		} else {
			moved = movement(ext, base, head, foreign)
		}
		if len(moved) == 0 {
			continue
		}
		answer := ToolchainComparison{Extension: ext.Name, Moved: moved, Reason: reason}
		for _, alias := range moved {
			answer.Locks = append(answer.Locks, ext.Runtime.Toolchains[alias].Lock)
		}
		sort.Strings(answer.Locks)
		answer.Locks = slices.Compact(answer.Locks)
		if keysOnPrepareToolchains(ext) {
			answer.Runtime = slices.ContainsFunc(ext.Runtime.Prepare.Toolchains, func(alias string) bool {
				return slices.Contains(moved, alias)
			})
		}
		answers = append(answers, answer)
	}
	sort.Slice(answers, func(i, j int) bool { return answers[i].Extension < answers[j].Extension })
	return answers
}

// recordsNoLock reports whether git proves that the commit diffBase names
// records no workspace lock: it lists the commit's tree at the lock's path and
// finds nothing there.
func recordsNoLock(root, diffBase string) bool {
	if !gitread.ValidRevisionArgument(diffBase) || strings.Contains(diffBase, ":") {
		return false
	}
	listed, err := gitread.Run(root, "ls-tree", "--name-only", diffBase+"^{commit}", "--", lockfile.LockFilename)
	return err == nil && strings.TrimSpace(listed) == ""
}

// keysOnPrepareToolchains reports whether the implementation digest of the
// tasks of ext holds the toolchains its runtime is prepared with: a local
// extension that prepares its runtime, unless its path relative to the
// workspace leaves it, one loaded by an absolute path included, as the cache
// key derivation reads it (cachekey.extensionImplementationDigest).
func keysOnPrepareToolchains(ext *extensionmodel.ExtensionDescription) bool {
	if !ext.LocalSource || ext.Runtime == nil || ext.Runtime.Prepare == nil {
		return false
	}
	if ext.RelPath == "" {
		return true
	}
	rel := path.Clean(strings.TrimLeft(strings.ReplaceAll(ext.RelPath, `\`, "/"), "/"))
	return rel != ".." && !strings.HasPrefix(rel, "../")
}

// toolchainSeeds resolves the answers of CompareToolchains onto the projects
// that may run the tasks they re-key. Without an index that names an
// extension's tasks, a moved toolchain seeds every project whole.
func toolchainSeeds(ws *model.Workspace, index model.TaskImpactIndex, comparisons []ToolchainComparison) []model.PinSeed {
	var seeds []model.PinSeed
	tasks, _ := index.(toolchainTasksIndex)
	for _, comparison := range comparisons {
		refs := make(map[string]bool, len(comparison.Moved))
		for _, alias := range comparison.Moved {
			refs[alias] = true
		}
		for _, p := range ws.Projects {
			seed := model.PinSeed{Project: p.ID, File: lockfile.LockFilename, Extension: comparison.Extension, Toolchain: true}
			if tasks != nil {
				seed.Tasks = tasks.ToolchainTasksIn(p.ID, comparison.Extension, comparison.Runtime, refs)
				if len(seed.Tasks) == 0 {
					continue
				}
			}
			seeds = append(seeds, seed)
		}
	}
	return seeds
}

// ToolchainComparisonsExplanation names, in one line, the moved toolchain
// pins and the extensions whose tasks they re-key. Empty when none moved.
func (s ImpactedSelection) ToolchainComparisonsExplanation() string {
	if len(s.ToolchainComparisons) == 0 {
		return ""
	}
	parts := make([]string, 0, len(s.ToolchainComparisons))
	for _, comparison := range s.ToolchainComparisons {
		part := comparison.Extension + " re-keys its tasks that declare " + strings.Join(comparison.Locks, ", ")
		if comparison.Runtime {
			part = comparison.Extension + " re-keys every task (its runtime is prepared with " + strings.Join(comparison.Locks, ", ") + ")"
		}
		if comparison.Reason != "" {
			part += " (" + comparison.Reason + ")"
		}
		parts = append(parts, part)
	}
	return "  --impacted: the lock moved toolchain pins: " + strings.Join(parts, "; ") + "."
}
