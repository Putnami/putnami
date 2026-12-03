package sdd

import (
	"strings"
	"testing"

	featureengine "go.putnami.dev/tooling/sdd/extension/internal/features"
	workspace "go.putnami.dev/tooling/sdd/extension/internal/wsview"
)

// A spec report of a cached task names no commit: the view the CLI gives such
// a task says so (NamesNoCommit), and the report then names the worktree
// alone, so a replayed entry never reports the commit of another run. An
// interactive report names the HEAD commit of the worktree.
func TestASpecReportOfACachedTaskNamesNoCommit(t *testing.T) {
	root := featureTaskWorkspace(t)
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "fixture")
	head := gitHead(t, root)

	cached := specRevision(&workspace.Workspace{Root: root, NamesNoCommit: true})
	if cached != (featureengine.Revision{Kind: featureengine.RevisionKindWorktree}) {
		t.Fatalf("cached revision = %+v, want the worktree with no commit", cached)
	}
	interactive := specRevision(&workspace.Workspace{Root: root})
	if interactive.Kind != featureengine.RevisionKindWorktree || !strings.HasSuffix(interactive.Head, head) {
		t.Fatalf("interactive revision = %+v, want the worktree at %s", interactive, head)
	}
}
