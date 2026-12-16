package cachekey

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/store"
)

const runEnvironmentRequirement = "a-run-reads-each-environment-once"

// pinnedEnvironmentFixture is a workspace of two projects whose tasks read
// every part of the environment a key folds: a configured setting, a
// registry entry, a capability, a machine variable, a machine file and a
// PATH program, each at a place under the workspace or the home, so its keys
// are the same in every checkout and on every machine. It sets this
// process's environment for the test: the home, PATH, and the variables the
// catalog names.
func pinnedEnvironmentFixture(t *testing.T) (*workspacemodel.Workspace, []*jobmodel.ScheduledJob) {
	t.Helper()
	return environmentRunFixture(t, []string{"alpha", "beta"}, func(name string) string { return "https://proxy.example/" + name })
}

// environmentRunFixture is pinnedEnvironmentFixture with the projects
// given, each with the go registry entry registry returns for it.
func environmentRunFixture(t *testing.T, names []string, registry func(name string) string) (*workspacemodel.Workspace, []*jobmodel.ScheduledJob) {
	t.Helper()
	root, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("TOOLFLAGS", "")
	t.Setenv("TOOL_OPTIONS", "")
	t.Setenv("TOOL_LIBS", filepath.Join(root, "libs"))
	t.Setenv("SAMPLE_CLOUD_TOKEN", "token")
	bin := filepath.Join(home, "bin")
	writeExecutable(t, filepath.Join(bin, "sample-cc"), "#!/bin/sh\n")
	t.Setenv("PATH", bin)
	settings := filepath.Join(home, ".tool", "settings.xml")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte("<settings><mirror>m</mirror><servers><s>secret</s></servers></settings>"), 0o644); err != nil {
		t.Fatal(err)
	}
	ext := &extensionmodel.ExtensionDescription{
		Name: "@sample/tool",
		Path: filepath.Join(root, "tool"),
		Environment: &extensionproto.EnvironmentCatalog{
			Variables: map[string]extensionproto.EnvironmentVariable{
				"TOOLFLAGS":    {Class: extensionproto.EnvironmentClassSetting},
				"TOOL_OPTIONS": {Class: extensionproto.EnvironmentClassSetting, File: "tool.toml", Entry: "run.options"},
				"TOOL_LIBS":    {Class: extensionproto.EnvironmentClassMachine},
				"TOOL_*":       {Class: extensionproto.EnvironmentClassLocation, Evidence: "content-addressed"},
			},
			MachineFiles: []extensionproto.MachineFile{{
				Path:    "{home}/.tool/settings.xml",
				Exclude: []extensionproto.MachineFileExclude{{Kind: extensionproto.MachineFileExcludeXML, Match: []string{"settings/servers"}}},
			}},
			PathTools: []string{"sample-cc"},
		},
	}
	var projects []*workspacemodel.Project
	for _, name := range names {
		writeProjectFile(t, root, name, "main.src", "source of "+name)
		projects = append(projects, &workspacemodel.Project{
			ID: "/" + name, Name: name, Path: name, Config: &wsproto.ProjectConfig{},
			Registries: map[string]json.RawMessage{"go": json.RawMessage(`{"url": "` + registry(name) + `"}`)},
		})
	}
	ws := testWorkspace(root, projects...)
	ws.Config = &wsproto.Config{Options: map[string]extensionmodel.ParamMap{
		ext.Name: {environmentOptionKey: extensionmodel.ParamMap{"TOOLFLAGS": "-tags=pinned"}},
		"build":  {capabilitiesOptionKey: []any{"SAMPLE_CLOUD_*"}},
	}}
	var jobs []*jobmodel.ScheduledJob
	for _, project := range projects {
		for _, task := range []struct {
			name   string
			inputs map[string]extensionmodel.TaskInputPort
		}{
			{"compile", map[string]extensionmodel.TaskInputPort{
				"TOOLFLAGS": {From: extensionproto.TaskInputFromSetting},
				"registry":  {From: extensionproto.TaskInputFromRegistries, Ecosystem: "go"},
			}},
			{"lint", nil},
		} {
			key := extensionmodel.DeriveTaskCacheKey(task.inputs)
			job := &jobmodel.ScheduledJob{
				Project:   project,
				Extension: ext,
				JobDef: &extensionmodel.JobDefinition{
					Name: "build~" + task.name, ExtensionName: ext.Name, Cache: true,
					FilePatterns:    []string{"**/*.src"},
					TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &key},
				},
			}
			jobs = append(jobs, declareCacheTestTask(job, task.name))
		}
	}
	return ws, jobs
}

// The keys and environment identities of the fixture's jobs, in order, as
// Putnami 0.7.0 computed them, before a run shared the identity between its
// tasks: a run keys its tasks with the same bytes.
var pinnedEnvironmentKeys = []string{
	"cbf5df1cf587ef66b362dc519de1cdd1cdc4613cd46d2acd0891188f1a950b82",
	"f80112ce83ac9a99d65f3b4093262e698c82256c8c0f2c259b9cc323ffb43a10",
	"854c57b663d56b757f0fdef5f5195bad403804d870c17ca71fe3b2480a609abd",
	"98f1659f337f4b2950668f565c0b2cc86ba06b835db0daf2765eca5d5b4e1dca",
}

var pinnedEnvironmentIdentities = []string{
	"environment=b9eab3aad3e2e3cd49ec40595a8864cf2005f8464d76a73b6b0b7ede14edcf1e",
	"environment=497a1c0b2125e38e7b3a673606f7b84f82f49c212420698a6e81ba6d9efb8bec",
	"environment=f46f008932f6129ef2c26be726592613587194006eac949640465b35ea888fde",
	"environment=497a1c0b2125e38e7b3a673606f7b84f82f49c212420698a6e81ba6d9efb8bec",
}

func TestEnvironmentKey_KeepsItsBytesWhenTheRunSharesTheIdentity(t *testing.T) {
	spectest.Proves(t, environmentSpec, runEnvironmentRequirement, "a-key-keeps-its-bytes-when-the-run-shares-the-identity")
	ws, jobs := pinnedEnvironmentFixture(t)
	// One cache manager keys every job, as one run does.
	cm := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	for i, job := range jobs {
		key, err := ComputeJobCacheHash(ws, job, nil, nil, cm, nil)
		if err != nil {
			t.Fatalf("key %s: %v", job.Key(), err)
		}
		identity, err := EnvironmentIdentity(ws, job, JobBaseEnv(ws, job))
		if err != nil {
			t.Fatalf("identity %s: %v", job.Key(), err)
		}
		if _, shared, err := RunJobEnvironment(cm, ws, job); err != nil || shared != identity {
			t.Errorf("the run's identity of %s = %s, %v; want %s", job.Key(), shared, err, identity)
		}
		if key != pinnedEnvironmentKeys[i] {
			t.Errorf("key of %s = %s, want %s", job.Key(), key, pinnedEnvironmentKeys[i])
		}
		if identity != pinnedEnvironmentIdentities[i] {
			t.Errorf("environment identity of %s = %s, want %s", job.Key(), identity, pinnedEnvironmentIdentities[i])
		}
	}
}
