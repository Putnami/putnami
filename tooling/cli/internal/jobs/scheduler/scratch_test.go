package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/sdk/extension/filelock"
)

func TestJobInvocationSharesScratchLeaseAndCancelsConcurrently(t *testing.T) {
	root := t.TempDir()
	ws := &workspacemodel.Workspace{Root: root, Name: "scratch"}
	job := &jobmodel.ScheduledJob{
		Project:   &workspacemodel.Project{ID: "/p", Name: "p", Path: "."},
		Extension: &extensionmodel.ExtensionDescription{Name: "scratch", Path: root},
		JobDef:    &extensionmodel.JobDefinition{Name: "build", Command: "/bin/true"},
	}
	ctx, cancel, inv, err := prepareJobInvocation(context.Background(), ws, job, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	defer func() { _ = os.Remove(inv.contextFile) }()
	cmd := inv.execCommand(ctx)
	if filelock.Inheritable && (len(cmd.ExtraFiles) != 1 || cmd.ExtraFiles[0] != inv.scratchLease.File()) {
		t.Fatal("job child did not inherit its context's scratch lease")
	}
	if !filelock.Inheritable && len(cmd.ExtraFiles) != 0 {
		t.Fatal("job child was given descriptors this platform cannot pass")
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(cancel)
	}
	wg.Wait()
	lock, err := filelock.Acquire(filepath.Join(root, ".putnami", "cache.lock"), true, true)
	if err != nil {
		t.Fatalf("invocation cleanup leaked its lease: %v", err)
	}
	_ = lock.Close()
}
