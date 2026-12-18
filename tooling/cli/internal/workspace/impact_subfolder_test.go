package workspace

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"

	workspacemodel "go.putnami.dev/cli/model/workspace"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/gitread"
	"go.putnami.dev/tooling/cli/internal/git"
)

// subfolderImpactProjects are three projects of a workspace: feed depends on
// articles, other on nothing.
func subfolderImpactProjects() []*workspacemodel.Project {
	return []*workspacemodel.Project{
		{ID: "/libs/articles", Name: "articles", Path: "libs/articles"},
		{ID: "/libs/feed", Name: "feed", Path: "libs/feed", Dependencies: []string{"articles"}},
		{ID: "/libs/other", Name: "other", Path: "libs/other"},
	}
}

// A workspace in a subfolder of its repository selects the projects a change
// reaches by their workspace paths: git names a changed file relative to the
// repository's top level, and a path read that way matched no project, so
// --impacted skipped the project the branch changed. A change outside the
// workspace selects nothing.
func TestImpactedSelection_SubfolderWorkspaceSelectsTheChangedProject(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-closure", "changed-files-select-owners-and-transitive-dependents")
	repo := t.TempDir()
	gitInitWithBaseline(t, repo)
	root := filepath.Join(repo, "app")
	for _, rel := range []string{"libs/articles/index.ts", "libs/feed/index.ts", "libs/other/index.ts"} {
		writeImpactFile(t, root, rel, "export {}\n")
	}
	runGitForImpact(t, repo, "add", "-A")
	runGitForImpact(t, repo, "commit", "-m", "layout")
	runGitForImpact(t, repo, "checkout", "-b", "feature")

	writeImpactFile(t, root, "libs/articles/index.ts", "export const a = 1\n")
	writeImpactFile(t, repo, "README.md", "changed outside the workspace\n")
	writeImpactFile(t, repo, "tools/script.sh", "echo outside\n")
	runGitForImpact(t, repo, "add", "-A")
	runGitForImpact(t, repo, "commit", "-m", "articles")
	writeImpactFile(t, root, "libs/articles/draft.ts", "export {}\n")

	projects := subfolderImpactProjects()
	ws := &workspacemodel.Workspace{Root: root, Config: &wsproto.Config{}, Projects: projects, Graph: workspacemodel.BuildGraph(projects)}
	selection, err := ImpactedSelectionForBaseline(ws, "main")
	if err != nil {
		t.Fatalf("ImpactedSelectionForBaseline: %v", err)
	}
	names := impactNameSet(selection.Projects)
	if !names["articles"] || !names["feed"] || names["other"] || len(names) != 2 {
		t.Errorf("selected %v, want articles and its dependent feed only", names)
	}
	if want := []string{"libs/articles/index.ts", "libs/articles/draft.ts"}; !reflect.DeepEqual(selection.ChangedFiles, want) {
		t.Errorf("changed files = %q, want %q", selection.ChangedFiles, want)
	}
	if len(selection.UnownedRootFiles) != 0 {
		t.Errorf("unowned root files = %q, want none: README.md is outside the workspace", selection.UnownedRootFiles)
	}
}

// A work branch with no configured baseline and no upstream measures its
// change from the merge base with the default branch, even after the trunk
// moved on, and the run names that base: the trunk's own later changes select
// nothing.
func TestImpactedSelection_NoBaselineDiffsFromTheMergeBaseWithTheTrunk(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "safe-baseline", "a-feature-branch-compares-with-the-trunk")
	root := t.TempDir()
	gitInitWithBaseline(t, root)
	for _, rel := range []string{"libs/articles/index.ts", "libs/feed/index.ts", "libs/other/index.ts"} {
		writeImpactFile(t, root, rel, "export {}\n")
	}
	runGitForImpact(t, root, "add", "-A")
	runGitForImpact(t, root, "commit", "-m", "layout")
	forkPoint, err := gitread.ResolveCommit(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	runGitForImpact(t, root, "checkout", "-b", "feature")
	writeImpactFile(t, root, "libs/articles/index.ts", "export const a = 1\n")
	runGitForImpact(t, root, "add", "-A")
	runGitForImpact(t, root, "commit", "-m", "articles")

	// The trunk moves on after the branch forked: a change to other lands there.
	runGitForImpact(t, root, "checkout", "main")
	writeImpactFile(t, root, "libs/other/index.ts", "export const o = 1\n")
	runGitForImpact(t, root, "add", "-A")
	runGitForImpact(t, root, "commit", "-m", "other")
	runGitForImpact(t, root, "update-ref", "refs/remotes/origin/main", "main")
	runGitForImpact(t, root, "checkout", "feature")
	runGitForImpact(t, root, "branch", "-D", "main")

	projects := subfolderImpactProjects()
	ws := &workspacemodel.Workspace{Root: root, Config: &wsproto.Config{}, Projects: projects, Graph: workspacemodel.BuildGraph(projects)}
	selection, err := ImpactedSelectionForBaseline(ws, "")
	if err != nil {
		t.Fatalf("ImpactedSelectionForBaseline: %v", err)
	}
	if selection.Baseline != "origin/main" || selection.BaselineSource != git.BaselineSourceTrunk {
		t.Errorf("baseline = %q (%s), want origin/main from the trunk tier", selection.Baseline, selection.BaselineSource)
	}
	if selection.DiffBase != forkPoint {
		t.Errorf("diff base = %q, want the merge base %q", selection.DiffBase, forkPoint)
	}
	names := impactNameSet(selection.Projects)
	if !names["articles"] || !names["feed"] || names["other"] || len(names) != 2 {
		t.Errorf("selected %v, want articles and its dependent feed only", names)
	}
	note := selection.BaselineExplanation()
	if !strings.Contains(note, "origin/main at "+forkPoint[:7]) {
		t.Errorf("baseline line = %q, want it to name origin/main at the merge base %s", note, forkPoint[:7])
	}
}
