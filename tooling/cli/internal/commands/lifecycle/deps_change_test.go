package lifecycle

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/depschange"
	"go.putnami.dev/tooling/cli/internal/runcredential"
)

// changingDependencies reports whether a command marks the dependencies of
// the workspace at root as changing.
func changingDependencies(root string) bool {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changing := false
	depschange.Wait(ctx, root, func() { changing = true; cancel() })
	return changing
}

// A serve waits for the jobs that edit manifests or link packages, and for no
// other.
func TestRunWorkspaceJob_HoldsTheDependenciesItChanges(t *testing.T) {
	spectest.Proves(t, "cli/serve-watch-recovery", "a-restart-waits-for-a-dependency-change", "the-dependency-commands-hold-the-dependencies")
	for _, tt := range []struct {
		job    string
		dryRun bool
		want   bool
	}{
		{job: "workspace-install", want: true},
		{job: "deps-edit", want: true},
		{job: "deps-upgrade", want: true},
		{job: "deps-edit", dryRun: true},
		{job: "workspace-sync"},
	} {
		root := t.TempDir()
		writeRawFile(t, filepath.Join(root, ".putnami", "install-state.json"), `{}`)
		held := false
		env := LifecycleEnv{RunJob: func(context.Context, WorkspaceJobRequest) (WorkspaceJobResult, error) {
			held = changingDependencies(root)
			return WorkspaceJobResult{}, nil
		}}
		_, err := runWorkspaceJob(context.Background(), env, WorkspaceJobRequest{
			WorkspaceRoot: root, Config: &wsproto.Config{}, Job: tt.job, DryRun: tt.dryRun,
		})
		if err != nil {
			t.Fatal(err)
		}
		if held != tt.want {
			t.Errorf("%s (dry run %v) holds the dependencies: %v, want %v", tt.job, tt.dryRun, held, tt.want)
		}
		if changingDependencies(root) {
			t.Errorf("%s still holds the dependencies after it ended", tt.job)
		}
	}
}

// An upgrade holds the dependencies from its first job to its last, so a serve
// does not start between the edited manifests and the linked packages. The step
// between the two, a hosted run's fetch, marks nothing by itself. A dry run
// holds nothing.
func TestUpgradeHoldsTheDependenciesAcrossItsJobs(t *testing.T) {
	spectest.Proves(t, "cli/serve-watch-recovery", "a-restart-waits-for-a-dependency-change", "the-dependency-commands-hold-the-dependencies")
	t.Cleanup(runcredential.SetForTest("run-credential"))
	for _, dryRun := range []bool{false, true} {
		root := t.TempDir()
		writeRawFile(t, filepath.Join(root, ".putnami", "install-state.json"), `{}`)
		var held []string
		record := func(step string) { held = append(held, fmt.Sprintf("%s %v", step, changingDependencies(root))) }
		env := LifecycleEnv{
			RunJob: func(_ context.Context, req WorkspaceJobRequest) (WorkspaceJobResult, error) {
				if req.Job != extensionproto.WorkspaceFetchCommand {
					record(req.Job)
				}
				return WorkspaceJobResult{Outcome: WorkspaceJobOK}, nil
			},
			BeforeRepositoryCode: func(context.Context) error { record("between"); return nil },
		}
		_, _ = captureStdout(t, func() error {
			if failed := upgradeDependencyPhase(context.Background(), root, &wsproto.Config{}, upgradeSelector{}, dryRun, false, env); len(failed) > 0 {
				t.Errorf("failed phases = %v", failed)
			}
			return nil
		})
		want := []string{"deps-upgrade true", "between true", "workspace-install true"}
		if dryRun {
			want = []string{"deps-upgrade false"}
		}
		if !slices.Equal(held, want) {
			t.Errorf("dry run %v: dependencies held %v, want %v", dryRun, held, want)
		}
	}
}
