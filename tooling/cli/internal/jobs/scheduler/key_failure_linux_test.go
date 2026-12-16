package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/store"
)

// unreadableInput links rel under root to /proc/self/mem, a file every user
// opens and none reads at offset 0, and returns the link.
func unreadableInput(t *testing.T, root, rel string) string {
	t.Helper()
	if _, err := os.Stat("/proc/self/mem"); err != nil {
		t.Skipf("no /proc/self/mem: %v", err)
	}
	link := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/proc/self/mem", link); err != nil {
		t.Fatal(err)
	}
	return link
}

// A cached task whose key cannot read one of its inputs fails before it
// runs, in every cache mode, naming the input and the error, after a run
// that stored an entry for the readable tree: it neither executes unkeyed nor
// restores that entry.
func TestAFailedKeyFailsTheTaskInEveryCacheMode(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "a-key-that-cannot-be-computed-fails-the-task", "a-failed-key-fails-the-task-in-every-cache-mode")
	requireShell(t)
	ws := makeExecutorTestWorkspace(t)
	marker := filepath.Join(ws.Root, "ran")
	writeTestFile(t, filepath.Join(ws.Root, "proj", "a.txt"), "a")
	job := markedJob("build~compile", "proj", marker, "*.txt")
	ws = workspacemodel.NewWorkspace(ws.Root, nil, []*workspacemodel.Project{job.Project})
	manager := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	if result := runSharedScheduler(context.Background(), ws, []*jobmodel.ScheduledJob{job}, SchedulerConfig{}, manager); !result.Success || runs(marker) != 1 {
		t.Fatalf("the readable run: success=%v runs=%d", result.Success, runs(marker))
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	link := unreadableInput(t, ws.Root, "proj/b.txt")
	for _, bypass := range []bool{false, true} {
		manager := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
		result := runSharedScheduler(context.Background(), ws, []*jobmodel.ScheduledJob{job}, SchedulerConfig{NoCache: bypass}, manager)
		requireFailedUnserved(t, result, job, marker, "read the key input "+link, "input/output error")
	}
}

// A keyless dependency whose identity cannot be computed fails the key of
// the cached task that reads it, naming the dependency and the input.
func TestAFailedKeylessIdentityFailsItsDependent(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "a-key-that-cannot-be-computed-fails-the-task", "a-failed-keyless-identity-fails-its-dependent")
	requireShell(t)
	ws := makeExecutorTestWorkspace(t)
	marker := filepath.Join(ws.Root, "ran")
	dependentMarker := filepath.Join(ws.Root, "dependent-ran")
	keyless := markedJob("build~generate", "proj", marker, "*.txt")
	keyless.JobDef.Cache = false
	dependent := markedJob("build~compile", "test-proj", dependentMarker)
	dependent.DependsOn = []string{keyless.Key()}
	link := unreadableInput(t, ws.Root, "proj/b.txt")
	ws = workspacemodel.NewWorkspace(ws.Root, nil, []*workspacemodel.Project{keyless.Project, dependent.Project})
	manager := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	result := runSharedScheduler(context.Background(), ws, []*jobmodel.ScheduledJob{keyless, dependent}, SchedulerConfig{}, manager)
	requireFailedUnserved(t, result, dependent, dependentMarker, "the identity of "+keyless.Key(), "read the key input "+link)
}
