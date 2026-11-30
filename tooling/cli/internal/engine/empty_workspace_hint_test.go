package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// A bare `putnami init` leaves a workspace that holds no project. A command run
// there fails, and names the command that adds the first project; a selection
// that misses in a workspace that holds projects does not.
func TestARunOverAWorkspaceWithoutProjectsNamesProjectsCreate(t *testing.T) {
	spectest.Proves(t, "cli/first-use-path", "an-empty-workspace-names-its-first-project", "a-run-over-a-workspace-without-projects-names-projects-create")
	empty := t.TempDir()
	if err := os.WriteFile(filepath.Join(empty, "putnami.workspace.json"), []byte(`{"name":"empty","includes":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	workspace.InvalidateLoadCache(empty)

	for _, tc := range []struct {
		name     string
		root     string
		projects string
		hint     bool
	}{
		{name: "a workspace without projects", root: empty, hint: true},
		{name: "a selection that misses", root: noticeFixtureWorkspace(t), projects: "does-not-exist"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := &Request{
				WorkspaceRoot: tc.root,
				Config:        wsproto.Load(tc.root),
				Commands:      []string{"serve"},
				Stdout:        &strings.Builder{},
			}
			req.Global.Projects = tc.projects
			code := ExitSuccess
			diagnostic := captureStderr(t, func() { code = selectAndPlan(req) })
			if code != ExitUsage {
				t.Fatalf("exit code = %d, want %d", code, ExitUsage)
			}
			if got := strings.Contains(diagnostic, "this workspace holds no project yet; add one with putnami projects create <name>"); got != tc.hint {
				t.Errorf("stderr = %q, names putnami projects create: %v, want %v", diagnostic, got, tc.hint)
			}
		})
	}
}
