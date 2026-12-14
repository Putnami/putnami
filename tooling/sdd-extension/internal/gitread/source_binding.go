package gitread

import (
	"fmt"

	sdkgit "go.putnami.dev/sdk/extension/gitread"
	"go.putnami.dev/sdk/extension/sourcebinding"
)

// ProjectSourceBinding computes the source-v1 binding for one exact project
// root in the current worktree. Git supplies the tracked and non-ignored
// untracked input set; working bytes win over index bytes and deleted files are
// absent. The capabilities protocol owns exclusions, canonical ordering, and
// hashing.
//
// It reports no subprocess count. What one path contributes comes from the
// SDK's sourcebinding package, as it does in the CLI, which also decides where
// a regular file's executable bit comes from on a host that does not store one.
func ProjectSourceBinding(repoRoot, projectRoot string) (string, error) {
	return projectSourceBinding(repoRoot, projectRoot, sourcebinding.HostStatsExecBit)
}

// projectSourceBinding is ProjectSourceBinding for a host that stores the
// executable bit (statsExecBit) or does not.
func projectSourceBinding(repoRoot, projectRoot string, statsExecBit bool) (string, error) {
	_, projectRel, err := sourcebinding.Roots(repoRoot, projectRoot)
	if err != nil {
		return "", err
	}
	pathspec := ":(literal)" + projectRel
	tracked, err := sdkgit.Run(repoRoot, "ls-files", "--stage", "-z", "--", pathspec)
	if err != nil {
		return "", fmt.Errorf("enumerate tracked project source: %w", err)
	}
	untracked, err := sdkgit.Run(repoRoot, "ls-files", "--others", "--exclude-standard", "-z", "--", pathspec)
	if err != nil {
		return "", fmt.Errorf("enumerate untracked project source: %w", err)
	}
	entries := sdkgit.SplitNUL(tracked)
	indexed := make([]sourcebinding.IndexEntry, 0, len(entries))
	for _, entry := range entries {
		mode, objectID, stage, repoPath, ok := sdkgit.ParseStageEntry(entry)
		if !ok {
			return "", fmt.Errorf("enumerate tracked project source: malformed ls-files stage entry")
		}
		indexed = append(indexed, sourcebinding.IndexEntry{Mode: mode, ObjectID: objectID, Stage: stage, Path: repoPath})
	}
	return sourcebinding.Project(nil, sdkgit.Run, repoRoot, projectRoot, indexed, sdkgit.SplitNUL(untracked), statsExecBit)
}
