package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
	putnamigit "go.putnami.dev/tooling/cli/internal/git"
	"go.putnami.dev/tooling/cli/internal/lockfile"
)

// pinMovementFunc compares the installed tree of ext with the installed tree
// at baseDir, another archive of the same extension, by the implementation
// digest its tasks key on: every task moved, or the runtime entries whose
// tasks moved ("" for the main executable). The cache key derivation owns it
// (cachekey.PinMovement).
type pinMovementFunc func(ext *extensionmodel.ExtensionDescription, baseDir string) (every bool, moved []string, err error)

// PinArchiveAdmitter returns the directory of the archive lockEntry pins for
// the extension named name, admitted to the artifact store without touching
// the workspace's install (extension.Installer.AdmitLocked).
type PinArchiveAdmitter func(ctx context.Context, name string, lockEntry lockfile.LockEntry) (string, error)

// CompareExtensionPins answers ImpactedSelectionOptions.ComparePins: for each extension the run loaded as installed whose pin
// moved between the lock at diffBase and the tree's lock, whether every task
// it declares re-keys, or which runtime entries re-key the tasks that run
// them. A pin moves when its version or its manifest hash differs, or when
// the base records an archive digest for this platform that the head does not
// record the same (pinMoved).
//
// The base side is the archive the base lock pins for this platform, which
// admit reads from the artifact store or downloads and verifies. An extension
// the base does not pin, a base archive admit cannot give, a lock either side
// cannot read, and a run executed on another platform (foreign) answer Every:
// selection may only stay narrow on a proof. movement compares the two trees.
func CompareExtensionPins(
	ctx context.Context,
	ws *workspacemodel.Workspace,
	extensions []*extensionmodel.ExtensionDescription,
	diffBase string,
	foreign bool,
	admit PinArchiveAdmitter,
	movement pinMovementFunc,
) []PinComparison {
	if ws == nil {
		return nil
	}
	head, err := lockfile.ReadLockFile(ws.Root)
	if head == nil && err == nil {
		return nil
	}
	installed := make(map[string]*extensionmodel.ExtensionDescription)
	for _, ext := range extensions {
		if ext != nil && !ext.LocalSource && ext.Name != "" {
			installed[ext.Name] = ext
		}
	}
	if err != nil {
		// A lock this run cannot read names no pin it can compare: every
		// installed extension may have moved.
		var answers []PinComparison
		for _, name := range slices.Sorted(maps.Keys(installed)) {
			answers = append(answers, PinComparison{
				Extension: name, Every: true, Reason: "read the lock: " + err.Error(),
				ProbeMoved: installed[name].Workspace != nil,
			})
		}
		return answers
	}
	var base *lockfile.LockFile
	baseReason := ""
	if data, ok := putnamigit.FileAtRevision(ws.Root, diffBase, lockfile.LockFilename); !ok {
		baseReason = "the diff's base records no " + lockfile.LockFilename
	} else if base, err = lockfile.ParseLockFile(data); err != nil {
		baseReason = "read the base lock: " + err.Error()
	}

	names := make([]string, 0, len(head.Extensions))
	for name := range head.Extensions {
		names = append(names, name)
	}
	sort.Strings(names)
	var answers []PinComparison
	for _, name := range names {
		ext := installed[name]
		if ext == nil {
			continue
		}
		answer := PinComparison{Extension: name}
		var baseEntry lockfile.LockEntry
		inBase := false
		if base != nil {
			baseEntry, inBase = base.Extensions[name]
		}
		switch {
		case baseReason != "":
			// The base pin is unknown: it may have declared a provider.
			answer.Every, answer.Reason, answer.ProbeMoved = true, baseReason, true
		case !inBase:
			answer.Every, answer.Reason = true, "the base pins no such extension"
		case !pinMoved(baseEntry, head.Extensions[name]):
			continue
		case foreign:
			answer.Every, answer.Reason, answer.ProbeMoved = true, "the run executes on another platform", true
		default:
			answer = comparePin(ctx, ext, baseEntry, admit, movement)
		}
		// The main executable answers the workspace probe: a tree that
		// declares it and moved there re-keys the projects it describes.
		// comparePin also answers for a base that declared it.
		answer.ProbeMoved = answer.ProbeMoved ||
			ext.Workspace != nil && (answer.Every || slices.Contains(answer.MovedEntries, ""))
		answers = append(answers, answer)
	}
	return answers
}

// comparePin compares one moved pin with its base archive.
func comparePin(
	ctx context.Context,
	ext *extensionmodel.ExtensionDescription,
	baseEntry lockfile.LockEntry,
	admit PinArchiveAdmitter,
	movement pinMovementFunc,
) PinComparison {
	// A base archive that cannot be read may have declared a workspace
	// provider the tree dropped: its probe may have moved too.
	unreadable := func(reason string) PinComparison {
		return PinComparison{Extension: ext.Name, Every: true, Reason: reason, ProbeMoved: true}
	}
	if admit == nil || movement == nil {
		return unreadable("the base archive cannot be read")
	}
	dir, err := admit(ctx, ext.Name, baseEntry)
	if err != nil {
		return unreadable("read the base archive: " + err.Error())
	}
	every, moved, err := movement(ext, dir)
	if err != nil {
		return unreadable("compare with the base archive: " + err.Error())
	}
	answer := PinComparison{Extension: ext.Name, Every: every, MovedEntries: moved}
	if every {
		answer.Reason = fmt.Sprintf("its files beside the executables differ from %s's", baseEntry.Version)
		// A tree that moved beside its executables may be a release that
		// dropped the provider its base declared.
		answer.ProbeMoved = declaresWorkspaceProvider(dir)
	}
	return answer
}

// declaresWorkspaceProvider reports whether the extension manifest in dir
// declares a workspace provider, or cannot be read: it errs wide.
func declaresWorkspaceProvider(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, extensionmodel.ManifestFilename))
	if err != nil {
		return true
	}
	var manifest struct {
		Workspace json.RawMessage `json:"workspace"`
	}
	if json.Unmarshal(data, &manifest) != nil {
		return true
	}
	return len(manifest.Workspace) > 0 && string(manifest.Workspace) != "null"
}

// pinMoved reports whether two lock entries of one extension pin different
// archives for this platform.
//
// A digest the head records and the base does not, at the same version and
// manifest hash, is not a move: a release's archive for a platform is one set
// of bytes, and an install that completes a lock written on other machines
// records a digest the base never had. Comparing it would admit a base
// archive the base lock cannot name and select every task of the extension.
// A digest the head drops is a move: the base's verified archive can still be
// compared.
func pinMoved(base, head lockfile.LockEntry) bool {
	if base.Version != head.Version || base.ManifestHash != head.ManifestHash {
		return true
	}
	baseDigest := base.IntegrityFor(runtime.GOOS, runtime.GOARCH)
	headDigest := head.IntegrityFor(runtime.GOOS, runtime.GOARCH)
	if baseDigest == "" {
		return false
	}
	return baseDigest != headDigest
}

// AdmitPinnedArchive is the PinArchiveAdmitter of a run: the extension
// installer of the workspace, which admits verified bytes only.
func AdmitPinnedArchive(ws *workspacemodel.Workspace) PinArchiveAdmitter {
	return func(ctx context.Context, name string, lockEntry lockfile.LockEntry) (string, error) {
		return extension.NewInstaller(ws.Root).AdmitLocked(ctx, name, lockEntry)
	}
}
