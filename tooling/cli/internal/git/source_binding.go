package git

import (
	"fmt"
	"path/filepath"

	protocaps "go.putnami.dev/protocol/capabilities"
	"go.putnami.dev/sdk/extension/gitread"
	"go.putnami.dev/sdk/extension/sourcebinding"
	"go.putnami.dev/tooling/cli/internal/fileindex"
)

// hostStatsExecBit reports whether the host filesystem stores the executable
// bit. Windows does not: every file stats without one there, so a tracked file
// takes its executable bit from the mode git reports for it instead.
const hostStatsExecBit = sourcebinding.HostStatsExecBit

// SourceBindingMetrics reports the physical child-process cost of computing a
// source binding. Enumeration reads the index and the work tree in-process,
// with at most one git config call, or makes two git ls-files calls per
// snapshot where the in-process reader steps aside; gitlinks add the rev-parse
// calls needed to identify their visible worktree.
type SourceBindingMetrics struct {
	SpawnedProcesses int
}

// ProjectSourceBindingMeasured computes the source-v1 binding for one exact
// project root in the current worktree, plus its exact git subprocess count.
// Git supplies the tracked and non-ignored untracked input set; working bytes
// win over index bytes and deleted files are absent. The capabilities protocol
// owns exclusions, canonical ordering, and hashing.
//
// The subprocess count is observational only: it neither changes the source-v1
// bytes nor introduces process-global instrumentation that could mix concurrent
// callers' measurements.
func ProjectSourceBindingMeasured(repoRoot, projectRoot string) (string, SourceBindingMetrics, error) {
	if _, _, err := sourcebinding.Roots(repoRoot, projectRoot); err != nil {
		return "", SourceBindingMetrics{}, err
	}
	snapshot, metrics, err := ReadSourceBindingSnapshot(repoRoot)
	if err != nil {
		return "", metrics, err
	}
	binding, bindingMetrics, err := snapshot.ProjectSourceBindingMeasured(projectRoot)
	metrics.SpawnedProcesses += bindingMetrics.SpawnedProcesses
	return binding, metrics, err
}

// SourceBindingSnapshot holds only Git's tracked and unignored-untracked file
// enumeration, never file bytes or computed bindings. It is immutable and can
// serve multiple exact project roots concurrently. Callers must replace it after
// a source-visible write: new paths, index entries and ignore rules can change
// which files belong to a binding even when an existing file's bytes did not.
type SourceBindingSnapshot struct {
	repoRoot  string
	tracked   []sourcebinding.IndexEntry
	untracked []string
}

// ReadSourceBindingSnapshot enumerates the repository once, using the same Git
// tracked/untracked semantics as an individual project lookup. It reads the
// index and the untracked files in-process when the repository's state is one
// the reader supports, and asks Git otherwise. Stage validation
// remains project-local: a conflict in an unrelated project cannot poison every
// binding merely because the enumeration is shared.
func ReadSourceBindingSnapshot(repoRoot string) (*SourceBindingSnapshot, SourceBindingMetrics, error) {
	metrics := SourceBindingMetrics{}
	repoRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return nil, metrics, fmt.Errorf("resolve repository root: %w", err)
	}
	snapshot, spawned, err := sourceBindingSnapshotInProcess(repoRoot)
	metrics.SpawnedProcesses += spawned
	if !inProcessUnsupported(err) {
		return snapshot, metrics, err
	}
	fromGit, gitMetrics, err := sourceBindingSnapshotFromGit(repoRoot)
	metrics.SpawnedProcesses += gitMetrics.SpawnedProcesses
	return fromGit, metrics, err
}

// sourceBindingSnapshotFromGit is the snapshot Git lists, in two ls-files
// calls.
func sourceBindingSnapshotFromGit(repoRoot string) (*SourceBindingSnapshot, SourceBindingMetrics, error) {
	metrics := SourceBindingMetrics{}
	metrics.SpawnedProcesses++
	tracked, err := gitread.Run(repoRoot, "ls-files", "--stage", "-z")
	if err != nil {
		return nil, metrics, fmt.Errorf("enumerate tracked project source: %w", err)
	}
	metrics.SpawnedProcesses++
	untracked, err := gitread.Run(repoRoot, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, metrics, fmt.Errorf("enumerate untracked project source: %w", err)
	}
	snapshot := &SourceBindingSnapshot{repoRoot: repoRoot, untracked: gitread.SplitNUL(untracked)}
	for _, entry := range gitread.SplitNUL(tracked) {
		mode, objectID, stage, repoPath, ok := gitread.ParseStageEntry(entry)
		if !ok {
			return nil, metrics, fmt.Errorf("enumerate tracked project source: malformed ls-files stage entry")
		}
		snapshot.tracked = append(snapshot.tracked, sourcebinding.IndexEntry{Mode: mode, ObjectID: objectID, Stage: stage, Path: repoPath})
	}
	return snapshot, metrics, nil
}

// sourceBindingSnapshotInProcess is the snapshot read in-process: the
// entries ls-files --stage lists, and the untracked paths ls-files --others
// lists, a nested repository with a trailing slash, and the git processes
// the read started: one when it read Git's configuration.
func sourceBindingSnapshotInProcess(repoRoot string) (*SourceBindingSnapshot, int, error) {
	repo, err := openLocal(repoRoot)
	if repo == nil {
		return nil, spawnedBy(err), err
	}
	cut, err := repo.readCut()
	if err != nil {
		return nil, repo.Spawned, err
	}
	snapshot := &SourceBindingSnapshot{repoRoot: repoRoot, untracked: make([]string, 0, len(cut.Untracked))}
	for _, entry := range cut.Index.Entries {
		snapshot.tracked = append(snapshot.tracked, sourcebinding.IndexEntry{Mode: entry.ModeString(), ObjectID: entry.Object, Stage: entry.StageString(), Path: entry.Path})
	}
	for _, untracked := range cut.Untracked {
		snapshot.untracked = append(snapshot.untracked, untracked.Listed())
	}
	return snapshot, repo.Spawned, nil
}

// ProjectSourceBindingMeasured derives one project binding from the shared file
// enumeration, reading current working bytes, modes and gitlink HEADs. Its
// metrics count only this call's gitlink processes, not the snapshot's two calls.
func (snapshot *SourceBindingSnapshot) ProjectSourceBindingMeasured(projectRoot string) (string, SourceBindingMetrics, error) {
	metrics := SourceBindingMetrics{}
	runMeasured := func(root string, args ...string) (string, error) {
		metrics.SpawnedProcesses++
		return gitread.Run(root, args...)
	}
	binding, err := sourcebinding.Project(indexedSourceDigest, runMeasured, snapshot.repoRoot, projectRoot, snapshot.tracked, snapshot.untracked, hostStatsExecBit)
	return binding, metrics, err
}

// SourceBindingExcludes reports whether source-v1 leaves the slash-separated,
// source-root-relative path out of a project's binding. It is the protocol's
// rule, so a caller that may not import the protocol package reads it here.
func SourceBindingExcludes(path string) bool {
	return protocaps.SourceBindingExcludes(path)
}

// indexedSourceDigest answers a source file's raw SHA-256 through the
// machine-local file index (internal/fileindex): a file whose stat is the
// one recorded with its digest is not read
// again. The record is the one a read would produce.
func indexedSourceDigest(absPath string, read func() ([]byte, error)) ([]byte, error) {
	return fileindex.Digest(absPath, fileindex.RawContent, read)
}
