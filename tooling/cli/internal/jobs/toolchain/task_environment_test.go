package toolchain

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
)

const taskEnvSpec = "cli/task-environment"

func taskEnvCatalog() *extensionproto.EnvironmentCatalog {
	return &extensionproto.EnvironmentCatalog{
		Variables: map[string]extensionproto.EnvironmentVariable{
			"TOOLFLAGS":    {Class: extensionproto.EnvironmentClassSetting},
			"TOOL_OPTIONS": {Class: extensionproto.EnvironmentClassSetting, File: "tool.toml", Entry: "run.options"},
			"TOOL_LIBS":    {Class: extensionproto.EnvironmentClassMachine},
			"TOOL_CACHE":   {Class: extensionproto.EnvironmentClassLocation, Evidence: "content-addressed"},
			"TOOL_MIRROR":  {Class: extensionproto.EnvironmentClassSource, Evidence: "the lockfile pins every byte"},
			"TOOL_TOKEN_*": {Class: extensionproto.EnvironmentClassCredential},
		},
		Fixed:               map[string]string{"TOOL_HOME": "{workspaceRoot}/.tool", "TOOL_COLOR": "never"},
		CredentialLocations: map[string]string{"TOOL_NETRC": os.DevNull, "TOOL_CONFIG_DIR": "{workspaceRoot}/.putnami/no-credentials"},
	}
}

// taskEnvJob is a task of an extension that declares taskEnvCatalog; cached says whether
// the task is cached, effects are the effects it declares.
func taskEnvJob(command string, cached bool, effects ...string) *jobmodel.ScheduledJob {
	key := extensionproto.DeriveTaskCacheKey(map[string]extensionproto.TaskInputPort{
		"TOOLFLAGS": {From: extensionproto.TaskInputFromSetting},
		"SAMPLE_IN": {From: "env"},
	})
	return &jobmodel.ScheduledJob{
		Extension: &extensionmodel.ExtensionDescription{
			Name:        "@sample/tool",
			Environment: taskEnvCatalog(),
			Tasks: map[string]extensionmodel.TaskDefinition{
				"task": {Declares: &extensionmodel.TaskDeclaration{Effects: effects}},
			},
		},
		Step: &extensionmodel.PipelineStep{Task: "task"},
		JobDef: &extensionmodel.JobDefinition{
			Name: command + "~task", CommandName: command, Cache: cached,
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &key},
		},
	}
}

var taskEnvInherited = []string{
	"HOME=/home/u", "PATH=/usr/bin", "PUTNAMI_OFFLINE_DEPENDENCIES=1",
	"UNDECLARED=x", "GOFLAGS=-race", "TZ=Europe/Paris", "LANG=fr_FR.UTF-8",
	"TOOL_LIBS=/opt/libs", "TOOL_CACHE=/var/cache/tool",
	"TOOL_MIRROR=https://mirror", "TOOL_TOKEN_MAIN=secret",
	"SAMPLE_IN=in", "SAMPLE_DECLARED=declared", "TOOLFLAGS=-inherited",
}

func taskEnvValues(env []string, name string) []string {
	var out []string
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			out = append(out, v)
		}
	}
	return out
}

func taskEnvLast(env []string, name string) string {
	v := taskEnvValues(env, name)
	if len(v) == 0 {
		return "<absent>"
	}
	return v[len(v)-1]
}

func taskEnvRequest() TaskEnvironmentRequest {
	return TaskEnvironmentRequest{
		WorkspaceRoot: "/ws", ProjectRoot: "/ws/proj",
		Declared: []string{"SAMPLE_DECL*"},
		Settings: map[string]string{"TOOLFLAGS": "-configured"},
	}
}

func TestCloses_CachedFetchInstallAndProducersCloseOthersStayOpen(t *testing.T) {
	spectest.Proves(t, taskEnvSpec, "a-closed-task-receives-only-what-its-key-reads", "an-undeclared-variable-reaches-no-closed-task-but-an-open-one")
	producer := taskEnvJob("test", false)
	producer.Extension.Tasks["task"] = extensionmodel.TaskDefinition{Declares: &extensionmodel.TaskDeclaration{
		Outputs: map[string]extensionproto.DeclaredOutput{
			"bindings": {Kind: extensionproto.OutputKindFile, Scope: extensionproto.OutputScopeInvocation, Path: "bindings.json"},
		},
	}}
	for name, tc := range map[string]struct {
		job  *jobmodel.ScheduledJob
		want bool
	}{
		"a cached build":        {taskEnvJob("build", true), true},
		"the dependency fetch":  {taskEnvJob(extensionproto.WorkspaceFetchCommand, false), true},
		"the workspace install": {taskEnvJob("workspace-install", false), true},
		"a bound producer":      {producer, true},
		"serve":                 {taskEnvJob("serve", false), false},
		"run":                   {taskEnvJob("run", false), false},
		"publish":               {taskEnvJob("publish", false), false},
	} {
		if got := ClosesTaskEnvironment(tc.job); got != tc.want {
			t.Errorf("%s: ClosesTaskEnvironment = %v, want %v", name, got, tc.want)
		}
	}
}

func TestCloses_ATaskOfAnExtensionWithoutACatalogIsClosed(t *testing.T) {
	spectest.Proves(t, taskEnvSpec, "a-closed-task-receives-only-what-its-key-reads", "a-task-of-an-extension-without-a-catalog-is-closed")
	build := taskEnvJob("build", true)
	build.Extension.Environment = nil
	if !ClosesTaskEnvironment(build) {
		t.Fatal("a cached task of an extension without a catalog is open")
	}
	serve := taskEnvJob("serve", false)
	serve.Extension.Environment = nil
	if ClosesTaskEnvironment(serve) {
		t.Error("serve of an extension without a catalog is closed")
	}
	env := ClosedTaskEnvironment(build, taskEnvInherited, TaskEnvironmentRequest{WorkspaceRoot: "/ws", ProjectRoot: "/ws/proj", Declared: []string{"SAMPLE_DECL*"}})
	for name, want := range map[string]string{
		"HOME": "/home/u", "PATH": "/usr/bin", "SAMPLE_IN": "in", "SAMPLE_DECLARED": "declared",
		"TZ": "UTC", "LANG": "C.UTF-8", "NETRC": os.DevNull,
	} {
		if got := taskEnvLast(env, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	for _, name := range []string{"UNDECLARED", "GOFLAGS", "TOOL_LIBS", "TOOL_CACHE", "TOOL_MIRROR", "TOOL_TOKEN_MAIN", "TOOLFLAGS", "TOOL_COLOR", "TOOL_NETRC"} {
		if taskEnvValues(env, name) != nil {
			t.Errorf("%s reached a closed task of an extension without a catalog", name)
		}
	}
	probe := probeEnvironment(nil, taskEnvInherited)
	if taskEnvLast(probe, "HOME") != "/home/u" || taskEnvLast(probe, "TZ") != "UTC" || taskEnvLast(probe, "LANG") != "C.UTF-8" {
		t.Errorf("the probe without a catalog lost the base, TZ or LANG: %q", probe)
	}
	for _, name := range []string{"UNDECLARED", "TOOL_LIBS", "SAMPLE_IN"} {
		if taskEnvValues(probe, name) != nil {
			t.Errorf("%s reached the probe of an extension without a catalog", name)
		}
	}
}

func TestClosed_AdmitsTheBaseTheCatalogAndTheDeclaredNames(t *testing.T) {
	spectest.Proves(t, taskEnvSpec, "a-closed-task-receives-only-what-its-key-reads", "an-undeclared-variable-reaches-no-closed-task-but-an-open-one")
	env := ClosedTaskEnvironment(taskEnvJob("build", true), taskEnvInherited, taskEnvRequest())
	for name, want := range map[string]string{
		"HOME": "/home/u", "PATH": "/usr/bin", "PUTNAMI_OFFLINE_DEPENDENCIES": "1",
		"TOOL_LIBS": "/opt/libs", "TOOL_CACHE": "/var/cache/tool",
		"SAMPLE_IN": "in", "SAMPLE_DECLARED": "declared",
	} {
		if got := taskEnvLast(env, name); got != want {
			t.Errorf("%s = %q, want the inherited %q", name, got, want)
		}
	}
	for _, name := range []string{"UNDECLARED", "GOFLAGS"} {
		if taskEnvValues(env, name) != nil {
			t.Errorf("the undeclared %s reached a closed task", name)
		}
	}
}

func TestClosed_ACredentialReachesOnlyANetworkTask(t *testing.T) {
	spectest.Proves(t, taskEnvSpec, "a-closed-task-receives-only-what-its-key-reads", "a-credential-reaches-only-a-network-task")
	offline := ClosedTaskEnvironment(taskEnvJob("build", true), taskEnvInherited, taskEnvRequest())
	for _, name := range []string{"TOOL_MIRROR", "TOOL_TOKEN_MAIN"} {
		if taskEnvValues(offline, name) != nil {
			t.Errorf("%s reached a task without the network effect", name)
		}
	}
	if got := taskEnvLast(offline, "NETRC"); got != os.DevNull {
		t.Errorf("NETRC = %q, want the empty location", got)
	}
	if got := taskEnvLast(offline, "CLOUDSDK_CONFIG"); got != filepath.Join("/ws", ".putnami", "no-credentials") {
		t.Errorf("CLOUDSDK_CONFIG = %q, want the empty directory", got)
	}
	if got := taskEnvLast(offline, "TOOL_CONFIG_DIR"); got != "/ws/.putnami/no-credentials" {
		t.Errorf("the catalog's credential location TOOL_CONFIG_DIR = %q, want it under the workspace root", got)
	}
	if got := taskEnvLast(offline, "TOOL_NETRC"); got != os.DevNull {
		t.Errorf("the catalog's credential location TOOL_NETRC = %q, want empty", got)
	}

	network := ClosedTaskEnvironment(taskEnvJob(extensionproto.WorkspaceFetchCommand, false, extensionproto.EffectNetwork), taskEnvInherited, taskEnvRequest())
	if taskEnvLast(network, "TOOL_MIRROR") != "https://mirror" || taskEnvLast(network, "TOOL_TOKEN_MAIN") != "secret" {
		t.Error("a network task lost its source or credential")
	}
	if taskEnvValues(network, "NETRC") != nil || taskEnvValues(network, "TOOL_NETRC") != nil {
		t.Error("a network task's credential locations were emptied")
	}
}

func TestClosed_SetsSettingsFixedValuesTZAndLANGLast(t *testing.T) {
	spectest.Proves(t, taskEnvSpec, "a-closed-task-receives-only-what-its-key-reads", "the-fixed-values-and-settings-are-set-last")
	env := ClosedTaskEnvironment(taskEnvJob("build", true), taskEnvInherited, taskEnvRequest())
	for name, want := range map[string]string{
		"TOOLFLAGS": "-configured", "TOOL_HOME": "/ws/.tool", "TOOL_COLOR": "never",
		"TZ": "UTC", "LANG": "C.UTF-8",
	} {
		if got := taskEnvLast(env, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if slices.Contains(env, "TOOLFLAGS=-inherited") || slices.Contains(env, "TZ=Europe/Paris") {
		t.Error("an inherited setting or time zone reached a closed task")
	}
}

func TestRefusals_NameTheLineToWrite(t *testing.T) {
	spectest.Proves(t, taskEnvSpec, "an-inherited-setting-that-contradicts-the-configuration-fails", "a-contradicting-setting-fails-with-the-line-to-write")
	ext := &extensionmodel.ExtensionDescription{Name: "@sample/tool", Environment: taskEnvCatalog()}
	refusals := EnvironmentRefusals(ext, []string{"TOOLFLAGS=-inherited", "TOOL_OPTIONS=-x"}, map[string]string{"TOOLFLAGS": "-configured"}, []string{"TOOLFLAGS"})
	if len(refusals) != 2 {
		t.Fatalf("refusals = %q, want two", refusals)
	}
	if !strings.Contains(refusals[0], `options["@sample/tool"].environment.TOOLFLAGS`) || !strings.Contains(refusals[0], "unset TOOLFLAGS") {
		t.Errorf("refusal %q does not name the option to write", refusals[0])
	}
	if !strings.Contains(refusals[1], "tool.toml") || !strings.Contains(refusals[1], "run.options") {
		t.Errorf("refusal %q does not name the native file and entry", refusals[1])
	}
}

func TestRefusals_AnEqualValueOrAMachineVariablePasses(t *testing.T) {
	spectest.Proves(t, taskEnvSpec, "an-inherited-setting-that-contradicts-the-configuration-fails", "an-equal-value-or-a-machine-variable-passes")
	ext := &extensionmodel.ExtensionDescription{Name: "@sample/tool", Environment: taskEnvCatalog()}
	got := EnvironmentRefusals(ext, []string{"TOOLFLAGS=-configured", "TOOL_LIBS=/opt/libs", "TOOL_OPTIONS=", "UNDECLARED=x"},
		map[string]string{"TOOLFLAGS": "-configured"}, []string{"TOOLFLAGS"})
	if len(got) != 0 {
		t.Errorf("refusals = %q, want none", got)
	}
	if got := EnvironmentRefusals(&extensionmodel.ExtensionDescription{Name: "@sample/plain"}, []string{"TOOLFLAGS=x"}, nil, []string{"TOOLFLAGS"}); got != nil {
		t.Errorf("an extension without a catalog refused %q", got)
	}
}

func TestProbeEnv_ReceivesNoSetting(t *testing.T) {
	spectest.Proves(t, taskEnvSpec, "a-toolchain-probe-and-runtime-build-read-no-setting", "the-probe-receives-no-setting")
	env := probeEnvironment(taskEnvCatalog(), taskEnvInherited)
	for _, name := range []string{"TOOLFLAGS", "UNDECLARED", "SAMPLE_IN", "TOOL_TOKEN_MAIN", "TOOL_HOME"} {
		if taskEnvValues(env, name) != nil {
			t.Errorf("%s reached the settings probe", name)
		}
	}
	if taskEnvLast(env, "TOOL_LIBS") != "/opt/libs" || taskEnvLast(env, "TOOL_COLOR") != "never" || taskEnvLast(env, "TZ") != "UTC" {
		t.Errorf("the probe lost its machine names or fixed values: %q", env)
	}
}

func TestPrepareEnv_ReadsNoGoSetting(t *testing.T) {
	spectest.Proves(t, taskEnvSpec, "a-toolchain-probe-and-runtime-build-read-no-setting", "the-runtime-build-reads-no-go-setting")
	env := RuntimePrepareEnvironment([]string{"HOME=/home/u", "GOFLAGS=-race", "CGO_ENABLED=0", "GOENV=/home/u/go.env", "GOPROXY=https://proxy"})
	if taskEnvValues(env, "GOFLAGS") != nil || taskEnvValues(env, "CGO_ENABLED") != nil {
		t.Errorf("a Go setting reached the runtime build: %q", env)
	}
	if taskEnvLast(env, "GOENV") != "off" || taskEnvLast(env, "HOME") != "/home/u" || taskEnvLast(env, "GOPROXY") != "https://proxy" {
		t.Errorf("prepare env = %q, want GOENV=off and the rest kept", env)
	}
}

// A task that does not read a setting is not refused for it: the inherited
// TOOLFLAGS stops only a task whose key names it. A setting held in a native
// file is read by every task of the extension and still stops it.
func TestEnvironmentRefusals_ATaskIsNotRefusedForASettingItDoesNotRead(t *testing.T) {
	spectest.Proves(t, taskEnvSpec, "a-refusal-compares-with-the-value-the-task-runs-with", "a-task-is-not-refused-for-a-setting-it-does-not-read")
	ext := &extensionmodel.ExtensionDescription{Name: "@sample/tool", Environment: taskEnvCatalog()}
	refusals := EnvironmentRefusals(ext, []string{"TOOLFLAGS=-inherited", "TOOL_OPTIONS=-x"}, nil, nil)
	if len(refusals) != 1 || !strings.HasPrefix(refusals[0], "TOOL_OPTIONS ") {
		t.Errorf("refusals of a task that reads no option setting = %q, want the native-file setting alone", refusals)
	}
	if got := EnvironmentRefusals(ext, []string{"TOOLFLAGS=-inherited"}, nil, []string{"TOOLFLAGS"}); len(got) != 1 {
		t.Errorf("refusals of the task that reads TOOLFLAGS = %q, want one", got)
	}
}
