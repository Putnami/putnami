package scheduler

import (
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
)

// closedEnvironmentJob is a task of an extension that declares a catalog,
// cached when cached is true, of command.
func closedEnvironmentJob(command string, cached bool) *jobmodel.ScheduledJob {
	job := jobCredentialTestJob(command+"~compile", command, "true")
	job.Extension.Environment = &extensionproto.EnvironmentCatalog{
		Variables: map[string]extensionproto.EnvironmentVariable{
			"SAMPLE_LIBS": {Class: extensionproto.EnvironmentClassMachine},
		},
	}
	job.Extension.Tasks = map[string]extensionmodel.TaskDefinition{"compile": {Declares: &extensionmodel.TaskDeclaration{}}}
	job.Step = &extensionmodel.PipelineStep{Task: "compile"}
	job.JobDef.Cache = cached
	key := extensionmodel.DeriveTaskCacheKey(map[string]extensionmodel.TaskInputPort{"SAMPLE_IN": {From: "env"}})
	job.JobDef.TaskCachePolicy = &extensionmodel.TaskCachePolicy{Key: &key}
	job.JobDef.Env = map[string]string{"SAMPLE_LITERAL": "literal"}
	return job
}

func lastEnvValue(env []string, name string) (string, bool) {
	value, found := "", false
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			value, found = v, true
		}
	}
	return value, found
}

// The process of a closed task receives the environment its key reads: every
// value JobBaseEnv gives the key, and nothing else but what Putnami sets for
// the run. An open task, such as serve, keeps what it inherits.
func TestAClosedTaskReceivesTheEnvironmentItsKeyReads(t *testing.T) {
	spectest.Proves(t, "cli/task-environment", "a-closed-task-receives-only-what-its-key-reads", "the-key-and-the-process-receive-the-same-environment")
	t.Setenv("UNDECLARED_SETTING", "x")
	t.Setenv("SAMPLE_IN", "in")
	t.Setenv("SAMPLE_LIBS", "/opt/libs")
	t.Setenv("TZ", "Europe/Paris")

	closed := closedEnvironmentJob("build", true)
	ws := makeExecutorTestWorkspace(t)
	process := buildJobInvocation(ws, closed, &JobCommandContext{
		WorkspaceRoot: ws.Root,
		Workspace:     JobContextWorkspace{Name: "ws"},
		Extension:     jobContextExtension{Name: "@test/ext"},
		Job:           jobContextJob{Name: closed.JobDef.Name},
	}, nil, "/ext/runtime").env
	key := cachekey.JobBaseEnv(ws, closed)

	for _, kv := range key {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "PUTNAMI_") {
			continue
		}
		want, _ := lastEnvValue(key, name)
		if got, ok := lastEnvValue(process, name); !ok || got != want {
			t.Errorf("%s: the key reads %q, the process receives %q", name, want, got)
		}
	}
	for _, kv := range process {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "PUTNAMI_") {
			continue
		}
		if _, ok := lastEnvValue(key, name); !ok {
			t.Errorf("the process receives %s, which the key does not read", name)
		}
	}
	for name, want := range map[string]string{"SAMPLE_IN": "in", "SAMPLE_LIBS": "/opt/libs", "SAMPLE_LITERAL": "literal", "TZ": "UTC"} {
		if got, _ := lastEnvValue(process, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if _, ok := lastEnvValue(process, "UNDECLARED_SETTING"); ok {
		t.Error("an undeclared variable reached a closed task")
	}

	open := jobEnvironment(t, closedEnvironmentJob("serve", false), "/ext/runtime")
	if got, _ := lastEnvValue(open, "UNDECLARED_SETTING"); got != "x" {
		t.Errorf("serve received UNDECLARED_SETTING=%q, want the inherited value", got)
	}
}
