package lifecycle

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// emptyAdapterWorkspace is a workspace whose extension declares a sync task,
// as a language extension does, and that holds no project yet: what a bare
// `putnami init` leaves.
func emptyAdapterWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeProjectFile(t, filepath.Join(root, "putnami.workspace.json"), `{"extensions":["/ts-extension"]}`)
	writeProjectFile(t, filepath.Join(root, "ts-extension", "putnami.extension.json"), adapterExtensionManifest)
	workspace.InvalidateLoadCache(root)
	t.Cleanup(func() { workspace.InvalidateLoadCache(root) })
	return root
}

// A language sync task refuses an empty selection, since it cannot tell it
// from one core forgot to pass. A first sync before any project exists runs
// none, succeeds, and names the command that adds the first project.
func TestProjectsSync_AWorkspaceWithoutProjectsRunsNoSyncTask(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "a-first-sync-needs-no-project", "a-sync-over-a-workspace-without-projects-succeeds-and-names-projects-create")
	root := emptyAdapterWorkspace(t)

	var ran []string
	env := LifecycleEnv{Out: os.Stdout, RunJob: func(_ context.Context, req WorkspaceJobRequest) (WorkspaceJobResult, error) {
		ran = append(ran, req.Job)
		return WorkspaceJobResult{Outcome: WorkspaceJobFailed}, nil
	}}
	out, err := captureStdout(t, func() error {
		return ProjectsSync(context.Background(), root, wsproto.Load(root), []string{"--skip-install"}, false, env)
	})
	if err != nil {
		t.Fatalf("ProjectsSync: %v\n%s", err, out)
	}
	if len(ran) != 0 {
		t.Errorf("workspace jobs run = %v, want none over a workspace without projects", ran)
	}
	if !strings.Contains(out, "putnami projects create <name> --template <template>") {
		t.Errorf("sync output names no projects create:\n%s", out)
	}
}

// The same workspace with one project runs the sync task: the adapter
// resolves, and only the empty membership skips it.
func TestProjectsSync_AWorkspaceWithAProjectRunsItsSyncTask(t *testing.T) {
	root := emptyAdapterWorkspace(t)
	writeProjectFile(t, filepath.Join(root, "web", "package.json"), `{"name":"web"}`)

	var ran []string
	env := LifecycleEnv{Out: os.Stdout, RunJob: func(_ context.Context, req WorkspaceJobRequest) (WorkspaceJobResult, error) {
		ran = append(ran, req.Job)
		return WorkspaceJobResult{Outcome: WorkspaceJobOK}, nil
	}}
	out, err := captureStdout(t, func() error {
		return ProjectsSync(context.Background(), root, wsproto.Load(root), []string{"--skip-install"}, false, env)
	})
	if err != nil {
		t.Fatalf("ProjectsSync: %v\n%s", err, out)
	}
	if !slices.Contains(ran, "workspace-sync") {
		t.Fatalf("workspace jobs run = %v, want the adapter's sync command\n%s", ran, out)
	}
}

// A declared member that resolves no project, such as an include typed by
// hand or a directory deleted without --prune, runs no sync task and fails
// naming the prune that drops it.
func TestProjectsSync_DeclaredMembersWithoutProjectsNamePrune(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "a-first-sync-needs-no-project", "a-sync-over-declared-members-without-projects-names-prune")
	root := emptyAdapterWorkspace(t)
	writeProjectFile(t, filepath.Join(root, "putnami.workspace.json"), `{"extensions":["/ts-extension"],"includes":["web"]}`)
	workspace.InvalidateLoadCache(root)

	var ran []string
	env := LifecycleEnv{Out: os.Stdout, RunJob: func(_ context.Context, req WorkspaceJobRequest) (WorkspaceJobResult, error) {
		ran = append(ran, req.Job)
		return WorkspaceJobResult{Outcome: WorkspaceJobFailed}, nil
	}}
	out, err := captureStdout(t, func() error {
		return ProjectsSync(context.Background(), root, wsproto.Load(root), []string{"--skip-install"}, false, env)
	})
	if err == nil || !strings.Contains(err.Error(), "web") || !strings.Contains(err.Error(), "putnami projects sync --prune") {
		t.Fatalf("ProjectsSync error = %v, want one that names web and putnami projects sync --prune\n%s", err, out)
	}
	if got := protocolcli.SuggestedNext(err); got != "putnami projects sync --prune" {
		t.Errorf("suggested next = %q, want putnami projects sync --prune", got)
	}
	if len(ran) != 0 {
		t.Errorf("workspace jobs run = %v, want none over a workspace that resolves no project", ran)
	}
}

// Pruning the last project leaves the language manifests that list it as they
// are, since no sync task writes an empty membership: the sync fails and names
// what is left to edit.
func TestProjectsSync_PruningTheLastProjectNamesTheManifestsToEdit(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "a-first-sync-needs-no-project", "a-sync-that-prunes-the-last-project-names-the-manifests-to-edit")
	root := emptyAdapterWorkspace(t)
	writeProjectFile(t, filepath.Join(root, "putnami.workspace.json"), `{"extensions":["/ts-extension"],"includes":["web"]}`)
	workspace.InvalidateLoadCache(root)

	var ran []string
	env := LifecycleEnv{Out: os.Stdout, RunJob: func(_ context.Context, req WorkspaceJobRequest) (WorkspaceJobResult, error) {
		ran = append(ran, req.Job)
		return WorkspaceJobResult{Outcome: WorkspaceJobFailed}, nil
	}}
	out, err := captureStdout(t, func() error {
		return ProjectsSync(context.Background(), root, wsproto.Load(root), []string{"--skip-install", "--prune"}, false, env)
	})
	if err == nil || !strings.Contains(err.Error(), "pruned the last project (web)") || !strings.Contains(err.Error(), "manifests of @fixture/ts") {
		t.Fatalf("ProjectsSync error = %v, want one that names the pruned web and the manifests of @fixture/ts\n%s", err, out)
	}
	if len(ran) != 0 {
		t.Errorf("workspace jobs run = %v, want none once the last project is pruned", ran)
	}
	if cfg := readText(t, filepath.Join(root, "putnami.workspace.json")); strings.Contains(cfg, `"web"`) {
		t.Errorf("the prune kept web in the workspace config:\n%s", cfg)
	}
}

// Without an extension that declares a sync task, no manifest can keep a
// removed project, so a workspace that resolves no project syncs as before.
func TestProjectsSync_WithoutASyncTaskNoProjectIsNoFailure(t *testing.T) {
	root := t.TempDir()
	writeProjectFile(t, filepath.Join(root, "putnami.workspace.json"), `{"includes":["web"]}`)
	workspace.InvalidateLoadCache(root)
	t.Cleanup(func() { workspace.InvalidateLoadCache(root) })

	out, err := captureStdout(t, func() error {
		return ProjectsSync(context.Background(), root, wsproto.Load(root), []string{"--skip-install"}, false, LifecycleEnv{Out: os.Stdout})
	})
	if err != nil {
		t.Fatalf("ProjectsSync: %v\n%s", err, out)
	}
	if strings.Contains(out, "No project yet") {
		t.Errorf("a workspace with no sync task reports the skipped sync:\n%s", out)
	}
}
