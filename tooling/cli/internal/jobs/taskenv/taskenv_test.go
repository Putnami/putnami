package taskenv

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

const spec = "cli/task-environment"

func catalog() *extensionproto.EnvironmentCatalog {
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
		CredentialLocations: map[string]string{"TOOL_NETRC": os.DevNull},
	}
}

// job is a task of an extension that declares catalog; cached says whether
// the task is cached, effects are the effects it declares.
func job(command string, cached bool, effects ...string) *jobmodel.ScheduledJob {
	key := extensionproto.DeriveTaskCacheKey(map[string]extensionproto.TaskInputPort{
		"TOOLFLAGS": {From: extensionproto.TaskInputFromSetting},
		"SAMPLE_IN": {From: "env"},
	})
	return &jobmodel.ScheduledJob{
		Extension: &extensionmodel.ExtensionDescription{
			Name:        "@sample/tool",
			Environment: catalog(),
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

var inherited = []string{
	"HOME=/home/u", "PATH=/usr/bin", "PUTNAMI_OFFLINE_DEPENDENCIES=1",
	"UNDECLARED=x", "GOFLAGS=-race", "TZ=Europe/Paris", "LANG=fr_FR.UTF-8",
	"TOOL_LIBS=/opt/libs", "TOOL_CACHE=/var/cache/tool",
	"TOOL_MIRROR=https://mirror", "TOOL_TOKEN_MAIN=secret",
	"SAMPLE_IN=in", "SAMPLE_DECLARED=declared", "TOOLFLAGS=-inherited",
}

func values(env []string, name string) []string {
	var out []string
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			out = append(out, v)
		}
	}
	return out
}

func last(env []string, name string) string {
	v := values(env, name)
	if len(v) == 0 {
		return "<absent>"
	}
	return v[len(v)-1]
}

func request() Request {
	return Request{
		WorkspaceRoot: "/ws", ProjectRoot: "/ws/proj",
		Declared: []string{"SAMPLE_DECL*"},
		Settings: map[string]string{"TOOLFLAGS": "-configured"},
	}
}

func TestCloses_CachedFetchInstallAndProducersCloseOthersStayOpen(t *testing.T) {
	spectest.Proves(t, spec, "a-closed-task-receives-only-what-its-key-reads", "an-undeclared-variable-reaches-no-closed-task-but-an-open-one")
	producer := job("test", false)
	producer.Extension.Tasks["task"] = extensionmodel.TaskDefinition{Declares: &extensionmodel.TaskDeclaration{
		Outputs: map[string]extensionproto.DeclaredOutput{
			"bindings": {Kind: extensionproto.OutputKindFile, Scope: extensionproto.OutputScopeInvocation, Path: "bindings.json"},
		},
	}}
	for name, tc := range map[string]struct {
		job  *jobmodel.ScheduledJob
		want bool
	}{
		"a cached build":        {job("build", true), true},
		"the dependency fetch":  {job(extensionproto.WorkspaceFetchCommand, false), true},
		"the workspace install": {job("workspace-install", false), true},
		"a bound producer":      {producer, true},
		"serve":                 {job("serve", false), false},
		"run":                   {job("run", false), false},
		"publish":               {job("publish", false), false},
	} {
		if got := Closes(tc.job); got != tc.want {
			t.Errorf("%s: Closes = %v, want %v", name, got, tc.want)
		}
	}
	withoutCatalog := job("build", true)
	withoutCatalog.Extension.Environment = nil
	if Closes(withoutCatalog) {
		t.Error("a task of an extension without a catalog is closed")
	}
}

func TestClosed_AdmitsTheBaseTheCatalogAndTheDeclaredNames(t *testing.T) {
	spectest.Proves(t, spec, "a-closed-task-receives-only-what-its-key-reads", "an-undeclared-variable-reaches-no-closed-task-but-an-open-one")
	env := Closed(job("build", true), inherited, request())
	for name, want := range map[string]string{
		"HOME": "/home/u", "PATH": "/usr/bin", "PUTNAMI_OFFLINE_DEPENDENCIES": "1",
		"TOOL_LIBS": "/opt/libs", "TOOL_CACHE": "/var/cache/tool",
		"SAMPLE_IN": "in", "SAMPLE_DECLARED": "declared",
	} {
		if got := last(env, name); got != want {
			t.Errorf("%s = %q, want the inherited %q", name, got, want)
		}
	}
	for _, name := range []string{"UNDECLARED", "GOFLAGS"} {
		if values(env, name) != nil {
			t.Errorf("the undeclared %s reached a closed task", name)
		}
	}
}

func TestClosed_ACredentialReachesOnlyANetworkTask(t *testing.T) {
	spectest.Proves(t, spec, "a-closed-task-receives-only-what-its-key-reads", "a-credential-reaches-only-a-network-task")
	offline := Closed(job("build", true), inherited, request())
	for _, name := range []string{"TOOL_MIRROR", "TOOL_TOKEN_MAIN"} {
		if values(offline, name) != nil {
			t.Errorf("%s reached a task without the network effect", name)
		}
	}
	if got := last(offline, "NETRC"); got != os.DevNull {
		t.Errorf("NETRC = %q, want the empty location", got)
	}
	if got := last(offline, "DOCKER_CONFIG"); got != filepath.Join("/ws", ".putnami", "no-credentials") {
		t.Errorf("DOCKER_CONFIG = %q, want the empty directory", got)
	}
	if got := last(offline, "TOOL_NETRC"); got != os.DevNull {
		t.Errorf("the catalog's credential location TOOL_NETRC = %q, want empty", got)
	}

	network := Closed(job(extensionproto.WorkspaceFetchCommand, false, extensionproto.EffectNetwork), inherited, request())
	if last(network, "TOOL_MIRROR") != "https://mirror" || last(network, "TOOL_TOKEN_MAIN") != "secret" {
		t.Error("a network task lost its source or credential")
	}
	if values(network, "NETRC") != nil || values(network, "TOOL_NETRC") != nil {
		t.Error("a network task's credential locations were emptied")
	}
}

func TestClosed_SetsSettingsFixedValuesTZAndLANGLast(t *testing.T) {
	spectest.Proves(t, spec, "a-closed-task-receives-only-what-its-key-reads", "the-fixed-values-and-settings-are-set-last")
	env := Closed(job("build", true), inherited, request())
	for name, want := range map[string]string{
		"TOOLFLAGS": "-configured", "TOOL_HOME": "/ws/.tool", "TOOL_COLOR": "never",
		"TZ": "UTC", "LANG": "C.UTF-8",
	} {
		if got := last(env, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if slices.Contains(env, "TOOLFLAGS=-inherited") || slices.Contains(env, "TZ=Europe/Paris") {
		t.Error("an inherited setting or time zone reached a closed task")
	}
}

func TestRefusals_NameTheLineToWrite(t *testing.T) {
	spectest.Proves(t, spec, "an-inherited-setting-that-contradicts-the-configuration-fails", "a-contradicting-setting-fails-with-the-line-to-write")
	ext := &extensionmodel.ExtensionDescription{Name: "@sample/tool", Environment: catalog()}
	refusals := Refusals(ext, []string{"TOOLFLAGS=-inherited", "TOOL_OPTIONS=-x"}, map[string]string{"TOOLFLAGS": "-configured"})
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
	spectest.Proves(t, spec, "an-inherited-setting-that-contradicts-the-configuration-fails", "an-equal-value-or-a-machine-variable-passes")
	ext := &extensionmodel.ExtensionDescription{Name: "@sample/tool", Environment: catalog()}
	got := Refusals(ext, []string{"TOOLFLAGS=-configured", "TOOL_LIBS=/opt/libs", "TOOL_OPTIONS=", "UNDECLARED=x"},
		map[string]string{"TOOLFLAGS": "-configured"})
	if len(got) != 0 {
		t.Errorf("refusals = %q, want none", got)
	}
	if got := Refusals(&extensionmodel.ExtensionDescription{Name: "@sample/plain"}, []string{"TOOLFLAGS=x"}, nil); got != nil {
		t.Errorf("an extension without a catalog refused %q", got)
	}
}

func TestProbeEnv_ReceivesNoSetting(t *testing.T) {
	spectest.Proves(t, spec, "a-toolchain-probe-and-runtime-build-read-no-setting", "the-probe-receives-no-setting")
	env := ProbeEnv(catalog(), inherited)
	for _, name := range []string{"TOOLFLAGS", "UNDECLARED", "SAMPLE_IN", "TOOL_TOKEN_MAIN", "TOOL_HOME"} {
		if values(env, name) != nil {
			t.Errorf("%s reached the settings probe", name)
		}
	}
	if last(env, "TOOL_LIBS") != "/opt/libs" || last(env, "TOOL_COLOR") != "never" || last(env, "TZ") != "UTC" {
		t.Errorf("the probe lost its machine names or fixed values: %q", env)
	}
	if got := ProbeEnv(nil, inherited); !slices.Equal(got, inherited) {
		t.Error("the probe of an extension without a catalog changed its environment")
	}
}

func TestPrepareEnv_ReadsNoGoSetting(t *testing.T) {
	spectest.Proves(t, spec, "a-toolchain-probe-and-runtime-build-read-no-setting", "the-runtime-build-reads-no-go-setting")
	env := PrepareEnv([]string{"HOME=/home/u", "GOFLAGS=-race", "CGO_ENABLED=0", "GOENV=/home/u/go.env", "GOPROXY=https://proxy"})
	if values(env, "GOFLAGS") != nil || values(env, "CGO_ENABLED") != nil {
		t.Errorf("a Go setting reached the runtime build: %q", env)
	}
	if last(env, "GOENV") != "off" || last(env, "HOME") != "/home/u" || last(env, "GOPROXY") != "https://proxy" {
		t.Errorf("prepare env = %q, want GOENV=off and the rest kept", env)
	}
}
