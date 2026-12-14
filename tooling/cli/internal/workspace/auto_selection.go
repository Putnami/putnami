package workspace

import (
	"errors"
	"fmt"
	"strings"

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
func ResolveAutoSelection(ws *Workspace, commands []string, lastBuild LastBuildLookup) (AutoSelection, error) {
	if ws == nil {
		return AutoSelection{}, fmt.Errorf("workspace is nil")
	}
	branch, err := git.CurrentBranch(ws.Root)
	if err != nil {
		if gitread.Unmanaged(ws.Root) != nil {
			return AutoSelection{
				Mode:   AutoSelectionAll,
				Reason: AutoSelectionReasonNoRepository,
			}, nil
		}
		return AutoSelection{}, fmt.Errorf("resolve current branch: %w", err)
	}

	if branch == "main" || branch == "master" {
		var lastSHA string
		if lastBuild != nil {
			lastSHA, err = lastBuild(branch, commands)
			if err != nil {
				return AutoSelection{}, fmt.Errorf("resolve last build for %q: %w", branch, err)
			}
		}
		lastSHA = strings.TrimSpace(lastSHA)
		if lastSHA == "" {
			return AutoSelection{
				Mode:   AutoSelectionAll,
				Branch: branch,
				Reason: AutoSelectionReasonFirstBuild,
			}, nil
		}
		return AutoSelection{
			Mode:     AutoSelectionImpacted,
			Baseline: lastSHA,
			Branch:   branch,
			Reason:   AutoSelectionReasonLastBuild,
		}, nil
	}

	trunk, err := git.ResolveTrunk(ws.Root)
	if err != nil {
		// A git that cannot run fails the trunk lookup too: name the missing
		// git rather than the failure.
		reason := AutoSelectionReasonNoTrunk
		switch {
		case gitread.Unmanaged(ws.Root) != nil:
			reason = AutoSelectionReasonNoRepository
		case !errors.Is(err, git.ErrNoTrunk):
			return AutoSelection{}, err
		}
		return AutoSelection{
			Mode:   AutoSelectionAll,
			Branch: branch,
			Reason: reason,
		}, nil
	}
	return AutoSelection{
		Mode:     AutoSelectionImpacted,
		Baseline: trunk,
		Branch:   branch,
		Reason:   AutoSelectionReasonTrunk,
	}, nil
}
