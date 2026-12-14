package cachekey

import (
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/tooling/cli/internal/store"
)

// TestClosureInputsDigest_IsIndependentOfTheCheckoutDirectory pins that a
// closure key input travels: two checkouts of the same content produce the same
// digest, so a remote entry stays shareable between a developer and CI. (The
// other cross-project key mechanism, ExtraFiles, hashes ABSOLUTE paths, which is
// exactly why this digest does not use it.)
func TestClosureInputsDigest_IsIndependentOfTheCheckoutDirectory(t *testing.T) {
	t.Parallel()
	build := func(root string) (*workspacemodel.Workspace, *jobmodel.ScheduledJob) {
		writeProjectFile(t, root, "lib", "infra/requirements.json", `{"protocolVersion":2}`)
		writeProjectFile(t, root, "app", "go.mod", "module example.com/app\n")
		lib := &workspacemodel.Project{ID: "/lib", Name: "lib", Path: "lib"}
		app := &workspacemodel.Project{ID: "/app", Name: "app", Path: "app", Dependencies: []string{"lib"}}
		ws := workspacemodel.NewWorkspace(root, nil, []*workspacemodel.Project{lib, app})
		ws.Graph = workspacemodel.BuildGraph(ws.Projects)
		job := &jobmodel.ScheduledJob{
			Project: app,
			JobDef: &extensionmodel.JobDefinition{
				Name: "test~setup",
				TaskCachePolicy: &extensionmodel.TaskCachePolicy{
					Key: &extensionproto.TaskCacheKey{ClosureFiles: []string{"infra/requirements.json"}},
				},
			},
		}
		return ws, job
	}

	leftWS, leftJob := build(t.TempDir())
	rightWS, rightJob := build(t.TempDir())
	left, leftErr := closureInputsDigest(leftWS, leftJob, store.NewCacheManager(store.NewLocalStore(t.TempDir())), nil)
	right, rightErr := closureInputsDigest(rightWS, rightJob, store.NewCacheManager(store.NewLocalStore(t.TempDir())), nil)
	if leftErr != nil || rightErr != nil {
		t.Fatalf("closure inputs: %v, %v", leftErr, rightErr)
	}
	if left == "" {
		t.Fatal("a declared closure input produced no digest")
	}
	if left != right {
		t.Errorf("closure digest varies with the checkout directory: %q vs %q", left, right)
	}

	// A task that declares no closure input pays nothing and folds nothing.
	bare := &jobmodel.ScheduledJob{Project: leftJob.Project, JobDef: &extensionmodel.JobDefinition{Name: "test~run"}}
	if got, err := closureInputsDigest(leftWS, bare, store.NewCacheManager(store.NewLocalStore(t.TempDir())), nil); err != nil || got != "" {
		t.Errorf("undeclared closure digest = %q, want empty", got)
	}
}
