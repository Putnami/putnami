package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/store"
)

// A cached task that reads a setting the workspace configures, set in the
// environment to another value, fails before it runs, in every cache mode,
// with the line to write instead: its key refuses the environment, and the
// run never executes it unkeyed nor restores the entry an earlier run stored.
func TestAnInheritedSettingThatContradictsTheConfigurationFailsTheTask(t *testing.T) {
	spectest.Proves(t, "cli/task-environment", "an-inherited-setting-that-contradicts-the-configuration-fails", "a-task-whose-key-meets-the-refusal-fails-unserved")
	ws := makeExecutorTestWorkspace(t)
	marker := filepath.Join(ws.Root, "ran")
	job := cacheableJob("build~compile", "/proj", "proj", "proj")
	job.Project.Config = &wsproto.ProjectConfig{}
	job.Extension.Environment = &extensionproto.EnvironmentCatalog{
		Variables: map[string]extensionproto.EnvironmentVariable{
			"SAMPLE_FLAGS": {Class: extensionproto.EnvironmentClassSetting},
		},
	}
	key := extensionmodel.DeriveTaskCacheKey(map[string]extensionmodel.TaskInputPort{"SAMPLE_FLAGS": {From: extensionproto.TaskInputFromSetting}})
	job.JobDef.TaskCachePolicy = &extensionmodel.TaskCachePolicy{Key: &key}
	job.JobDef.Command = "sh"
	job.JobDef.Args = []string{"-c", "echo ran >> " + marker}
	ws = workspacemodel.NewWorkspace(ws.Root, nil, []*workspacemodel.Project{job.Project})
	ws.Config = &wsproto.Config{Options: map[string]extensionmodel.ParamMap{
		job.Extension.Name: {extensionproto.EnvironmentOptionMember: map[string]any{"SAMPLE_FLAGS": "-tags=configured"}},
	}}
	manager := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	runs := func() int {
		data, _ := os.ReadFile(marker)
		return strings.Count(string(data), "ran")
	}

	t.Setenv("SAMPLE_FLAGS", "")
	if result := runSharedScheduler(context.Background(), ws, []*jobmodel.ScheduledJob{job}, SchedulerConfig{}, manager); !result.Success || runs() != 1 {
		t.Fatalf("the configured run: success=%v, runs=%d; want it to run once", result.Success, runs())
	}

	t.Setenv("SAMPLE_FLAGS", "-tags=x")
	for _, tc := range []struct {
		name   string
		bypass bool
	}{{"cached", false}, {"bypass", true}} {
		t.Run(tc.name, func(t *testing.T) {
			result := runSharedScheduler(context.Background(), ws, []*jobmodel.ScheduledJob{job}, SchedulerConfig{NoCache: tc.bypass}, manager)
			row := result.Results[job.Key()]
			if result.Success || row == nil || row.Status != string(jobmodel.TaskStatusFailed) || row.Error == nil {
				t.Fatalf("a contradicting setting did not fail the task: row=%+v", row)
			}
			if !strings.Contains(row.Error.Message, `options["@test/ext"].environment.SAMPLE_FLAGS`) {
				t.Errorf("the failure %q does not name the option to write", row.Error.Message)
			}
			if row.Reuse != "" || row.CacheKey != "" {
				t.Errorf("the refused task was served: reuse=%q key=%q", row.Reuse, row.CacheKey)
			}
			if runs() != 1 {
				t.Errorf("the refused task executed: %d runs", runs())
			}
		})
	}
}

// A cached consumer whose key folds an invocation producer that reads a
// contradicting setting fails before it runs, in every cache mode, with the
// line to write instead: the producer runs no key of its own, yet the
// consumer's key meets the producer's refusal and never runs unkeyed.
func TestAnInvocationProducerThatMeetsTheRefusalFailsItsConsumer(t *testing.T) {
	spectest.Proves(t, "cli/task-environment", "an-inherited-setting-that-contradicts-the-configuration-fails", "a-task-whose-key-meets-the-refusal-fails-unserved")
	ws := makeExecutorTestWorkspace(t)
	marker := filepath.Join(ws.Root, "ran")
	producer := cacheableJob("build~produce", "/proj", "proj", "proj")
	producer.JobDef.Cache = false
	producer.Project.Config = &wsproto.ProjectConfig{}
	producer.Extension.Environment = &extensionproto.EnvironmentCatalog{
		Variables: map[string]extensionproto.EnvironmentVariable{
			"SAMPLE_FLAGS": {Class: extensionproto.EnvironmentClassSetting},
		},
	}
	key := extensionmodel.DeriveTaskCacheKey(map[string]extensionmodel.TaskInputPort{"SAMPLE_FLAGS": {From: extensionproto.TaskInputFromSetting}})
	producer.JobDef.TaskCachePolicy = &extensionmodel.TaskCachePolicy{Key: &key}
	consumer := cacheableJob("build~consume", "/app", "app", "app")
	consumer.Project.Config = &wsproto.ProjectConfig{}
	// Another extension, which configures none of the producer's settings.
	consumer.Extension.Name, consumer.JobDef.ExtensionName = "@test/consumer", "@test/consumer"
	consumer.InvocationProducer = producer
	consumer.JobDef.Command = "sh"
	consumer.JobDef.Args = []string{"-c", "echo ran >> " + marker}
	ws = workspacemodel.NewWorkspace(ws.Root, nil, []*workspacemodel.Project{producer.Project, consumer.Project})
	ws.Config = &wsproto.Config{Options: map[string]extensionmodel.ParamMap{
		producer.Extension.Name: {extensionproto.EnvironmentOptionMember: map[string]any{"SAMPLE_FLAGS": "-tags=configured"}},
	}}
	manager := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))

	t.Setenv("SAMPLE_FLAGS", "-tags=x")
	for _, tc := range []struct {
		name   string
		bypass bool
	}{{"cached", false}, {"bypass", true}} {
		t.Run(tc.name, func(t *testing.T) {
			result := runSharedScheduler(context.Background(), ws, []*jobmodel.ScheduledJob{consumer}, SchedulerConfig{NoCache: tc.bypass}, manager)
			row := result.Results[consumer.Key()]
			if result.Success || row == nil || row.Status != string(jobmodel.TaskStatusFailed) || row.Error == nil {
				t.Fatalf("the producer's refusal did not fail its consumer: row=%+v", row)
			}
			if !strings.Contains(row.Error.Message, `options["@test/ext"].environment.SAMPLE_FLAGS`) {
				t.Errorf("the failure %q does not name the option to write", row.Error.Message)
			}
			if row.Reuse != "" || row.CacheKey != "" {
				t.Errorf("the refused consumer was served: reuse=%q key=%q", row.Reuse, row.CacheKey)
			}
			if _, err := os.Stat(marker); err == nil {
				t.Error("the refused consumer executed")
			}
		})
	}
}
