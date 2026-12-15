package workspace

import (
	"errors"
	"fmt"
	"strings"

	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/sdk/extension/gitread"
	"go.putnami.dev/tooling/cli/internal/git"
)

// ResolveAutoSelection chooses the default project selection for a bare
// putnami <jobs> invocation. Explicit --all, --impacted, targets, and "." are
// handled by the CLI before this resolver is called.
//
// Where Git does not manage the workspace root there is no branch and no
// baseline, so the selection is every project; so is a branch other than main or
// master in a repository with no trunk ref to compare with. Any other git failure is an
// error: a repository that cannot name its branch must not widen silently.
func ResolveAutoSelection(ws *workspacemodel.Workspace, commands []string, lastBuild workspacemodel.LastBuildLookup) (workspacemodel.AutoSelection, error) {
	if ws == nil {
		return workspacemodel.AutoSelection{}, fmt.Errorf("workspace is nil")
	}
	branch, err := git.CurrentBranch(ws.Root)
	if err != nil {
		if gitread.Unmanaged(ws.Root) != nil {
			return workspacemodel.AutoSelection{
				Mode:   workspacemodel.AutoSelectionAll,
				Reason: workspacemodel.AutoSelectionReasonNoRepository,
			}, nil
		}
		return workspacemodel.AutoSelection{}, fmt.Errorf("resolve current branch: %w", err)
	}

	if branch == "main" || branch == "master" {
		var lastSHA string
		if lastBuild != nil {
			lastSHA, err = lastBuild(branch, commands)
			if err != nil {
				return workspacemodel.AutoSelection{}, fmt.Errorf("resolve last build for %q: %w", branch, err)
			}
		}
		lastSHA = strings.TrimSpace(lastSHA)
		if lastSHA == "" {
			return workspacemodel.AutoSelection{
				Mode:   workspacemodel.AutoSelectionAll,
				Branch: branch,
				Reason: workspacemodel.AutoSelectionReasonFirstBuild,
			}, nil
		}
		return workspacemodel.AutoSelection{
			Mode:     workspacemodel.AutoSelectionImpacted,
			Baseline: lastSHA,
			Branch:   branch,
			Reason:   workspacemodel.AutoSelectionReasonLastBuild,
		}, nil
	}

	trunk, err := git.ResolveTrunk(ws.Root)
	if err != nil {
		// A git that cannot run fails the trunk lookup too: name the missing
		// git rather than the failure.
		reason := workspacemodel.AutoSelectionReasonNoTrunk
		switch {
		case gitread.Unmanaged(ws.Root) != nil:
			reason = workspacemodel.AutoSelectionReasonNoRepository
		case !errors.Is(err, git.ErrNoTrunk):
			return workspacemodel.AutoSelection{}, err
		}
		return workspacemodel.AutoSelection{
			Mode:   workspacemodel.AutoSelectionAll,
			Branch: branch,
			Reason: reason,
		}, nil
	}
	return workspacemodel.AutoSelection{
		Mode:     workspacemodel.AutoSelectionImpacted,
		Baseline: trunk,
		Branch:   branch,
		Reason:   workspacemodel.AutoSelectionReasonTrunk,
	}, nil
}
