package engine

import (
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	workspacepb "go.putnami.dev/protocol/workspace"
)

// A bare run on the only branch of a repository with no trunk ref selects
// every project and says why, instead of failing on the missing trunk.
func TestSelectProjects_BareRunWithoutATrunkSelectsEveryProject(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "safe-baseline", "a-branch-without-a-trunk-selects-every-project")
	root := t.TempDir()
	initCLISelectionGitRepo(t, root)
	runCLISelectionGit(t, root, "branch", "-M", "work/x")
	ws := twoProjectWorkspace(root)

	var notices strings.Builder
	req := &Request{Commands: []string{"lint"}, Config: &workspacepb.Config{}, Stdout: &notices}
	var selected int
	var code int
	stderr := captureStderr(t, func() {
		projects, exit := selectProjects(req, ws)
		selected, code = len(projects), exit
	})
	if code != ExitSuccess {
		t.Fatalf("selectProjects exit code = %d, want %d (stderr %q)", code, ExitSuccess, stderr)
	}
	if selected != 2 {
		t.Fatalf("selected = %d project(s), want both", selected)
	}
	if stderr != "" {
		t.Fatalf("a bare run without a trunk wrote %q to stderr", stderr)
	}
	if want := "all projects (no trunk branch) — 2 projects"; !strings.Contains(notices.String(), want) {
		t.Fatalf("notices = %q, want %q", notices.String(), want)
	}
}
