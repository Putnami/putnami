package cachekey

import (
	"path/filepath"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/tooling/cli/internal/store"
)

// A hosted run declares itself offline in its own environment
// (runcredential.Capture), and the key of a task that declares the offline
// signal as an input reads it there: the task keys apart from the same task
// on a run that may download. A task that does not declare it keys the same.
func TestOfflineSignalKeysADeclaringTaskApart(t *testing.T) {
	ws := makeExecutorTestWorkspace(t)
	newJob := func(env ...string) *jobmodel.ScheduledJob {
		job := &jobmodel.ScheduledJob{
			Project:   &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj"},
			Extension: &extensionmodel.ExtensionDescription{Name: "@test/ext", Path: t.TempDir()},
			JobDef: &extensionmodel.JobDefinition{
				Name: "build~tidy", CommandName: "build", ExtensionName: "@test/ext", Cache: true,
				TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &extensionmodel.TaskCacheKey{Env: env}},
			},
		}
		return declareCacheTestTask(job, "tidy")
	}
	declaring, other := newJob(extensionproto.OfflineDependenciesEnv), newJob()
	key := func(job *jobmodel.ScheduledJob) string {
		t.Helper()
		cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
		got, err := ComputeJobCacheHash(ws, job, nil, nil, cache, nil)
		if err != nil {
			t.Fatalf("compute task cache key: %v", err)
		}
		return got
	}

	t.Setenv(extensionproto.OfflineDependenciesEnv, "")
	localDeclaring, localOther := key(declaring), key(other)
	// What runcredential.Capture leaves in the environment of a hosted run.
	t.Setenv(extensionproto.OfflineDependenciesEnv, "1")
	if key(declaring) == localDeclaring {
		t.Error("the offline signal left the key of a task that declares it unmoved")
	}
	if key(other) != localOther {
		t.Error("the offline signal moved the key of a task that does not declare it")
	}
}
