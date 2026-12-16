package cachekey

import (
	"encoding/json"
	"errors"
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
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/store"
)

const environmentSpec = "cli/task-environment"
const environmentRequirement = "a-key-reads-the-environment-its-catalog-names"

// environmentFixture is a workspace whose project is built by one extension
// that declares a catalog, and keyed by two tasks: one reads the setting
// TOOLFLAGS and the go registry entry, the other reads neither.
type environmentFixture struct {
	t         *testing.T
	ws        *workspacemodel.Workspace
	project   *workspacemodel.Project
	extension *extensionmodel.ExtensionDescription
	home      string
}

func newEnvironmentFixture(t *testing.T) *environmentFixture {
	t.Helper()
	root := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	writeProjectFile(t, root, "proj", "main.src", "source")
	project := &workspacemodel.Project{ID: "/proj", Name: "proj", Path: "proj", Config: &wsproto.ProjectConfig{}}
	ws := testWorkspace(root, project)
	ws.Config = &wsproto.Config{Options: map[string]extensionmodel.ParamMap{}}
	ext := &extensionmodel.ExtensionDescription{
		Name: "@sample/tool",
		Path: filepath.Join(root, "tool"),
		Environment: &extensionproto.EnvironmentCatalog{
			Variables: map[string]extensionproto.EnvironmentVariable{
				"TOOLFLAGS":    {Class: extensionproto.EnvironmentClassSetting},
				"TOOL_OPTIONS": {Class: extensionproto.EnvironmentClassSetting, File: "tool.toml", Entry: "run.options"},
				"TOOL_LIBS":    {Class: extensionproto.EnvironmentClassMachine},
				"TOOL_CACHE":   {Class: extensionproto.EnvironmentClassLocation, Evidence: "content-addressed"},
			},
			MachineFiles: []extensionproto.MachineFile{{
				Path:    "{home}/.tool/settings.xml",
				Exclude: []extensionproto.MachineFileExclude{{Kind: extensionproto.MachineFileExcludeXML, Match: []string{"settings/servers"}}},
			}},
			PathTools: []string{"sample-cc"},
		},
	}
	return &environmentFixture{t: t, ws: ws, project: project, extension: ext, home: home}
}

// job returns a cached task of the fixture's extension whose inputs are
// given.
func (f *environmentFixture) job(name string, inputs map[string]extensionmodel.TaskInputPort) *jobmodel.ScheduledJob {
	key := extensionmodel.DeriveTaskCacheKey(inputs)
	job := &jobmodel.ScheduledJob{
		Project:   f.project,
		Extension: f.extension,
		JobDef: &extensionmodel.JobDefinition{
			Name: "build~" + name, ExtensionName: f.extension.Name, Cache: true,
			FilePatterns:    []string{"**/*.src"},
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &key},
		},
	}
	return declareCacheTestTask(job, name)
}

func (f *environmentFixture) readerAndOther() (*jobmodel.ScheduledJob, *jobmodel.ScheduledJob) {
	reader := f.job("compile", map[string]extensionmodel.TaskInputPort{
		"TOOLFLAGS": {From: extensionproto.TaskInputFromSetting},
		"registry":  {From: extensionproto.TaskInputFromRegistries, Ecosystem: "go"},
	})
	other := f.job("lint", nil)
	return reader, other
}

func (f *environmentFixture) key(job *jobmodel.ScheduledJob) string {
	f.t.Helper()
	cm := store.NewCacheManager(store.NewLocalStore(filepath.Join(f.ws.Root, ".putnami", "store")))
	h, err := ComputeJobCacheHash(f.ws, job, nil, nil, cm, nil)
	if err != nil {
		f.t.Fatalf("compute cache key: %v", err)
	}
	return h
}

func (f *environmentFixture) setSetting(layer map[string]extensionmodel.ParamMap, name, value string) {
	options := layer[f.extension.Name]
	if options == nil {
		options = extensionmodel.ParamMap{}
		layer[f.extension.Name] = options
	}
	table, _ := options[environmentOptionKey].(extensionmodel.ParamMap)
	if table == nil {
		table = extensionmodel.ParamMap{}
		options[environmentOptionKey] = table
	}
	table[name] = value
}

func TestEnvironmentKey_ASettingChangeReKeysOnlyItsReaders(t *testing.T) {
	spectest.Proves(t, environmentSpec, environmentRequirement, "a-setting-change-re-keys-only-the-tasks-that-read-it")
	f := newEnvironmentFixture(t)
	reader, other := f.readerAndOther()
	readerBefore, otherBefore := f.key(reader), f.key(other)

	f.setSetting(f.ws.Config.Options, "TOOLFLAGS", "-tags=a")
	readerWorkspace, otherWorkspace := f.key(reader), f.key(other)
	if readerWorkspace == readerBefore {
		t.Error("a workspace setting keeps the key of the task that reads it")
	}
	if otherWorkspace != otherBefore {
		t.Error("a workspace setting moves the key of a task that does not read it")
	}

	f.project.Config.Options = map[string]extensionmodel.ParamMap{}
	f.setSetting(f.project.Config.Options, "TOOLFLAGS", "-tags=b")
	if got := f.key(reader); got == readerWorkspace {
		t.Error("a project setting that overrides the workspace keeps the key")
	}
	if got := f.key(other); got != otherBefore {
		t.Error("a project setting moves the key of a task that does not read it")
	}
	configured, err := ConfiguredSettings(f.ws, reader)
	if err != nil || configured["TOOLFLAGS"] != "-tags=b" {
		t.Errorf("ConfiguredSettings = %v, %v; want the project's value to win", configured, err)
	}
}

func TestEnvironmentKey_ARegistryChangeReKeysOnlyItsReaders(t *testing.T) {
	spectest.Proves(t, environmentSpec, environmentRequirement, "a-registry-change-re-keys-only-the-tasks-that-read-it")
	f := newEnvironmentFixture(t)
	reader, other := f.readerAndOther()
	f.project.Registries = map[string]json.RawMessage{"go": json.RawMessage(`{"proxy": ["https://a"]}`)}
	readerBefore, otherBefore := f.key(reader), f.key(other)

	f.project.Registries = map[string]json.RawMessage{"go": json.RawMessage(`{"proxy":["https://b"]}`)}
	if f.key(reader) == readerBefore {
		t.Error("a registry change keeps the key of the task that reads it")
	}
	if f.key(other) != otherBefore {
		t.Error("a registry change moves the key of a task that does not read it")
	}

	f.project.Registries = map[string]json.RawMessage{
		"go":  json.RawMessage(`{"proxy":["https://b"]}`),
		"npm": json.RawMessage(`{"publish":"https://c"}`),
	}
	readerGo := f.key(reader)
	f.project.Registries["npm"] = json.RawMessage(`{"publish":"https://d"}`)
	if f.key(reader) != readerGo {
		t.Error("another ecosystem's registry change moves the key of a task that reads go")
	}
}

func TestEnvironmentKey_MachineFilesKeyWithoutTheirCredentials(t *testing.T) {
	spectest.Proves(t, environmentSpec, environmentRequirement, "a-machine-file-edit-re-keys-its-extension-and-a-credential-edit-none")
	f := newEnvironmentFixture(t)
	_, other := f.readerAndOther()
	absent := f.key(other)
	settings := filepath.Join(f.home, ".tool", "settings.xml")
	write := func(mirror, password string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
			t.Fatal(err)
		}
		content := "<settings><mirrors><mirror>" + mirror + "</mirror></mirrors>" +
			"<servers><server><password>" + password + "</password></server></servers></settings>"
		if err := os.WriteFile(settings, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("https://a", "secret-1")
	first := f.key(other)
	if first == absent {
		t.Error("a machine file that appears keeps the key")
	}
	write("https://a", "secret-2-longer")
	if f.key(other) != first {
		t.Error("an edit inside an excluded credential section moves the key")
	}
	write("https://b", "secret-2-longer")
	if f.key(other) == first {
		t.Error("an edit outside the excluded section keeps the key")
	}
}

// A machine file keys on its content, not on where it is: another home that
// holds the same file, or none, keys alike, and an ancestor file that no
// directory above the workspace holds folds nothing.
func TestEnvironmentKey_AMachineFileKeysOnItsContentNotItsPlace(t *testing.T) {
	spectest.Proves(t, environmentSpec, environmentRequirement, "a-machine-file-edit-re-keys-its-extension-and-a-credential-edit-none")
	f := newEnvironmentFixture(t)
	f.extension.Environment.MachineFiles = append(f.extension.Environment.MachineFiles,
		extensionproto.MachineFile{Path: "{ancestors}/putnami-absent-tool.cfg"})
	_, other := f.readerAndOther()
	absent := f.key(other)
	t.Setenv("HOME", t.TempDir())
	if f.key(other) != absent {
		t.Error("another home without the machine file moves the key")
	}
	keyWithFileIn := func(home string) string {
		t.Helper()
		t.Setenv("HOME", home)
		settings := filepath.Join(home, ".tool", "settings.xml")
		if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(settings, []byte("<settings><mirrors><mirror>https://a</mirror></mirrors></settings>"), 0o644); err != nil {
			t.Fatal(err)
		}
		return f.key(other)
	}
	first := keyWithFileIn(t.TempDir())
	if first == absent {
		t.Error("a machine file that appears keeps the key")
	}
	if keyWithFileIn(t.TempDir()) != first {
		t.Error("the same machine file in another home moves the key")
	}
}

func TestEnvironmentKey_MachineVariablesAndPathProgramsKeyTheirExtension(t *testing.T) {
	spectest.Proves(t, environmentSpec, environmentRequirement, "a-machine-variable-and-a-path-program-re-key-their-extension")
	f := newEnvironmentFixture(t)
	_, other := f.readerAndOther()
	t.Setenv("TOOL_LIBS", "/opt/a")
	t.Setenv("TOOL_CACHE", "/cache/a")
	base := f.key(other)
	t.Setenv("TOOL_CACHE", "/cache/b")
	if f.key(other) != base {
		t.Error("a location variable moves the key")
	}
	t.Setenv("TOOL_LIBS", "/opt/b")
	machine := f.key(other)
	if machine == base {
		t.Error("a machine variable keeps the key")
	}

	bin := t.TempDir()
	real1, real2 := filepath.Join(t.TempDir(), "cc-1"), filepath.Join(t.TempDir(), "cc-2")
	for _, p := range []string{real1, real2} {
		writeExecutable(t, p, "#!/bin/sh\n")
	}
	link := filepath.Join(bin, "sample-cc")
	if err := os.Symlink(real1, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	viaLink := f.key(other)
	if viaLink == machine {
		t.Error("a program that appears on PATH keeps the key")
	}
	otherBin := t.TempDir()
	if err := os.Symlink(real1, filepath.Join(otherBin, "sample-cc")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", otherBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if f.key(other) != viaLink {
		t.Error("the same program reached through another directory moves the key")
	}
	if err := os.Remove(filepath.Join(otherBin, "sample-cc")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real2, filepath.Join(otherBin, "sample-cc")); err != nil {
		t.Fatal(err)
	}
	if f.key(other) == viaLink {
		t.Error("a PATH program that now leads to another file keeps the key")
	}
}

// A PATH program the user's home or the workspace holds keys by its place
// under that root, so two users or two checkouts of one tree share the key.
func TestEnvironmentKey_APathProgramKeysByItsPlaceUnderTheHomeOrTheWorkspace(t *testing.T) {
	spectest.Proves(t, environmentSpec, environmentRequirement, "a-machine-variable-and-a-path-program-re-key-their-extension")
	keyWithProgramUnder := func(f *environmentFixture, root string) string {
		t.Helper()
		writeExecutable(t, filepath.Join(root, "tools", "sample-cc"), "#!/bin/sh\n")
		t.Setenv("PATH", filepath.Join(root, "tools")+string(os.PathListSeparator)+"/usr/bin")
		_, other := f.readerAndOther()
		return f.key(other)
	}
	first := newEnvironmentFixture(t)
	inHome := keyWithProgramUnder(first, first.home)
	second := newEnvironmentFixture(t)
	if got := keyWithProgramUnder(second, second.home); got != inHome {
		t.Error("the same program under two users' homes keys differently")
	}
	third := newEnvironmentFixture(t)
	inWorkspace := keyWithProgramUnder(third, third.ws.Root)
	fourth := newEnvironmentFixture(t)
	if got := keyWithProgramUnder(fourth, fourth.ws.Root); got != inWorkspace {
		t.Error("the same program in two checkouts of one tree keys differently")
	}
	if inWorkspace == inHome {
		t.Error("a program in the workspace keys as one under the home")
	}

	keyWithLibsUnder := func(f *environmentFixture, root string) string {
		t.Helper()
		t.Setenv("TOOL_LIBS", filepath.Join(root, "libs")+string(os.PathListSeparator)+"/opt/libs")
		_, other := f.readerAndOther()
		return f.key(other)
	}
	t.Setenv("HOME", first.home)
	libsInHome := keyWithLibsUnder(first, first.home)
	t.Setenv("HOME", second.home)
	if got := keyWithLibsUnder(second, second.home); got != libsInHome {
		t.Error("a machine variable that names a place under two users' homes keys differently")
	}
	if got := keyWithLibsUnder(second, "/opt/other"); got == libsInHome {
		t.Error("a machine variable that names another place keeps the key")
	}
}

func TestEnvironmentKey_ACapabilityKeysByPresence(t *testing.T) {
	spectest.Proves(t, environmentSpec, environmentRequirement, "a-capability-keys-by-presence-not-by-value")
	f := newEnvironmentFixture(t)
	_, other := f.readerAndOther()
	f.ws.Config.Options["build"] = extensionmodel.ParamMap{capabilitiesOptionKey: []any{"SAMPLE_CLOUD_*"}}
	t.Setenv("SAMPLE_CLOUD_TOKEN", "")
	absent := f.key(other)
	t.Setenv("SAMPLE_CLOUD_TOKEN", "token-1")
	present := f.key(other)
	if present == absent {
		t.Error("a capability that becomes present keeps the key")
	}
	t.Setenv("SAMPLE_CLOUD_TOKEN", "token-2")
	if f.key(other) != present {
		t.Error("a capability's value change moves the key")
	}
}

func TestEnvironmentKey_AnEnvInputReadsTheValueTheTaskReceives(t *testing.T) {
	spectest.Proves(t, environmentSpec, environmentRequirement, "an-env-input-reads-the-value-the-task-receives")
	f := newEnvironmentFixture(t)
	job := f.job("test", map[string]extensionmodel.TaskInputPort{"SAMPLE_MODE": {From: extensionproto.TaskInputFromEnv}})
	job.JobDef.Env = map[string]string{"SAMPLE_MODE": "test"}
	t.Setenv("SAMPLE_MODE", "inherited-1")
	first := f.key(job)
	t.Setenv("SAMPLE_MODE", "inherited-2")
	if f.key(job) != first {
		t.Error("an inherited value the manifest's literal replaces moves the key")
	}
	if got := envLookup(JobBaseEnv(f.ws, job), "SAMPLE_MODE"); got != "test" {
		t.Errorf("JobBaseEnv SAMPLE_MODE = %q, want the manifest's literal", got)
	}
	job.JobDef.Env = map[string]string{"SAMPLE_MODE": "{projectRoot}/mode"}
	if got := envLookup(JobBaseEnv(f.ws, job), "SAMPLE_MODE"); got != "inherited-2" {
		t.Errorf("JobBaseEnv SAMPLE_MODE = %q, want the inherited value under a templated literal", got)
	}
}

func TestEnvironmentKey_AnUnconfigurableSettingFailsTheKey(t *testing.T) {
	spectest.Proves(t, environmentSpec, environmentRequirement, "an-unconfigurable-setting-fails-the-key")
	cases := map[string]struct {
		name, want string
	}{
		"uncataloged":      {"OTHERFLAGS", "does not declare as a setting"},
		"machine variable": {"TOOL_LIBS", "does not declare as a setting"},
		"native file":      {"TOOL_OPTIONS", "write run.options in tool.toml instead"},
	}
	for label, tc := range cases {
		f := newEnvironmentFixture(t)
		_, other := f.readerAndOther()
		f.setSetting(f.ws.Config.Options, tc.name, "x")
		cm := store.NewCacheManager(store.NewLocalStore(filepath.Join(f.ws.Root, ".putnami", "store")))
		_, err := ComputeJobCacheHash(f.ws, other, nil, nil, cm, nil)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %v, want one containing %q", label, err, tc.want)
		}
	}
	f := newEnvironmentFixture(t)
	_, other := f.readerAndOther()
	f.extension.Environment = nil
	f.setSetting(f.ws.Config.Options, "TOOLFLAGS", "x")
	if _, err := ConfiguredSettings(f.ws, other); err == nil || !strings.Contains(err.Error(), "declares no environment catalog") {
		t.Errorf("a setting for an extension with no catalog: %v", err)
	}
}

func TestEnvironmentKey_ATaskWithoutACatalogKeepsItsKey(t *testing.T) {
	spectest.Proves(t, environmentSpec, environmentRequirement, "a-task-without-a-catalog-keeps-its-key")
	f := newEnvironmentFixture(t)
	f.extension.Environment = nil
	_, other := f.readerAndOther()
	identity, err := EnvironmentIdentity(f.ws, other, JobBaseEnv(f.ws, other))
	if err != nil || identity != "" {
		t.Fatalf("EnvironmentIdentity = %q, %v; want none for a task with no catalog, setting, registry or capability", identity, err)
	}
	if readsMachineEnvironment(f.extension) {
		t.Error("an extension without a catalog reads machine values")
	}
}

func TestEnvironmentKey_TheContextKeyFoldsTheEnvironment(t *testing.T) {
	spectest.Proves(t, environmentSpec, environmentRequirement, "the-context-key-folds-the-environment-as-the-key-does")
	f := newEnvironmentFixture(t)
	reader, _ := f.readerAndOther()
	cm := store.NewCacheManager(store.NewLocalStore(filepath.Join(f.ws.Root, ".putnami", "store")))
	context := func() string {
		t.Helper()
		c, err := ComputeJobContextKey(f.ws, reader, nil, nil, cm, nil)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	before := context()
	f.setSetting(f.ws.Config.Options, "TOOLFLAGS", "-tags=a")
	afterSetting := context()
	if afterSetting == before {
		t.Error("the context key keeps a setting change")
	}
	settings := filepath.Join(f.home, ".tool", "settings.xml")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte("<settings/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A run reads the machine once (RunJobEnvironment): the next run, with
	// its own cache manager, sees the edit.
	if context() != afterSetting {
		t.Error("a machine file edit moved the context key within the run that had read the machine")
	}
	cm = store.NewCacheManager(store.NewLocalStore(filepath.Join(f.ws.Root, ".putnami", "store")))
	if context() == afterSetting {
		t.Error("the context key keeps a machine file edit, which no worktree witness sees")
	}
}

func TestMachineFilePaths_ResolvePlaceholders(t *testing.T) {
	spectest.Proves(t, environmentSpec, environmentRequirement, "a-machine-file-edit-re-keys-its-extension-and-a-credential-edit-none")
	env := []string{"HOME=/home/u", "TOOL_HOME=/opt/tool", "EMPTY="}
	cases := []struct {
		file extensionproto.MachineFile
		want []string
	}{
		{extensionproto.MachineFile{Path: "{home}/.m2/settings.xml"}, []string{"/home/u/.m2/settings.xml"}},
		{extensionproto.MachineFile{Path: "{xdgConfig}/uv/uv.toml"}, []string{"/home/u/.config/uv/uv.toml"}},
		{extensionproto.MachineFile{Path: "{env:TOOL_HOME}/config.toml", Default: "{home}/.tool/config.toml"}, []string{"/opt/tool/config.toml"}},
		{extensionproto.MachineFile{Path: "{env:EMPTY}/config.toml", Default: "{home}/.tool/config.toml"}, []string{"/home/u/.tool/config.toml"}},
		{extensionproto.MachineFile{Path: "{env:UNSET}/config.toml"}, nil},
		{extensionproto.MachineFile{Path: "/etc/gitconfig"}, []string{"/etc/gitconfig"}},
		{extensionproto.MachineFile{Path: "{ancestors}/.cargo/config.toml"}, []string{"/a/.cargo/config.toml", "/.cargo/config.toml"}},
	}
	etc := t.TempDir()
	for _, version := range []string{"8.4", "8.3"} {
		if err := os.MkdirAll(filepath.Join(etc, version, "cli"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(etc, version, "cli", "php.ini"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cases = append(cases, struct {
		file extensionproto.MachineFile
		want []string
	}{extensionproto.MachineFile{Path: etc + "/*/cli/php.ini"}, []string{etc + "/8.3/cli/php.ini", etc + "/8.4/cli/php.ini"}})
	for _, tc := range cases {
		got := resolveMachineFilePaths(tc.file, env, "/a/ws")
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("%s: %v, want %v", tc.file.Path, got, tc.want)
		}
	}
}

func TestMachineFileProjections(t *testing.T) {
	spectest.Proves(t, environmentSpec, environmentRequirement, "a-machine-file-edit-re-keys-its-extension-and-a-credential-edit-none")
	cases := []struct {
		kind, match, a, b string
		same              bool
	}{
		{extensionproto.MachineFileExcludeProperties, "*password*", "repo=x\nrepoPassword=a\n", "repo=x\nrepoPassword=b\n", true},
		{extensionproto.MachineFileExcludeProperties, "*password*", "repo=x\n", "repo=y\n", false},
		{extensionproto.MachineFileExcludeINI, "token", "[a]\ntoken = 1\n", "[a]\ntoken = 2\n", true},
		{extensionproto.MachineFileExcludeINI, "credential*", "[credential]\n\thelper = store\n[core]\n\teditor = vi\n", "[credential]\n\thelper = cache\n[core]\n\teditor = vi\n", true},
		{extensionproto.MachineFileExcludeINI, "http*extraheader", "[http \"https://h\"]\n\textraheader = A: 1\n", "[http \"https://h\"]\n\textraheader = A: 2\n", true},
		{extensionproto.MachineFileExcludeINI, "credential*", "[core]\n\teditor = vi\n", "[core]\n\teditor = vim\n", false},
		{extensionproto.MachineFileExcludeJSON, "auths", `{"auths":{"h":"a"},"proxies":{}}`, `{"proxies":{},"auths":{"h":"b"}}`, true},
		{extensionproto.MachineFileExcludeJSON, "auths", `{"proxies":{"a":1}}`, `{"proxies":{"a":2}}`, false},
		{extensionproto.MachineFileExcludeTOML, "registries/main/token", "[registries.main]\nindex = \"x\"\ntoken = \"a\"\n", "[registries.main]\nindex = \"x\"\ntoken = \"b\"\n", true},
		{extensionproto.MachineFileExcludeTOML, "registry/token", "registry = { token = \"a\" }\n", "registry = { token = \"b\" }\n", true},
		{extensionproto.MachineFileExcludeTOML, "registry", "[registry]\ntoken = \"a\"\n", "[registry]\ntoken = \"b\"\n", true},
		{extensionproto.MachineFileExcludeTOML, "registries/*/token", "[registries.a]\ntoken = \"1\"\n[registries.b]\nindex = \"x\"\n", "[registries.a]\ntoken = \"2\"\n[registries.b]\nindex = \"x\"\n", true},
		{extensionproto.MachineFileExcludeTOML, "registries/*/token", "[registries.b]\nindex = \"x\"\n", "[registries.b]\nindex = \"y\"\n", false},
		{extensionproto.MachineFileExcludeJSON, "auths/*/auth", `{"auths":{"h":{"auth":"a","email":"e"}}}`, `{"auths":{"h":{"auth":"b","email":"e"}}}`, true},
		{extensionproto.MachineFileExcludeXML, "settings/servers", "<settings><servers>a</servers></settings>", "<settings><servers>b</servers></settings>", true},
		{extensionproto.MachineFileExcludeXML, "settings/servers", "<settings><bad>", "<settings><bad2>", true},
	}
	for _, tc := range cases {
		exclude := extensionproto.MachineFileExclude{Kind: tc.kind, Match: []string{tc.match}}
		same := string(projectMachineFile([]byte(tc.a), exclude)) == string(projectMachineFile([]byte(tc.b), exclude))
		if same != tc.same {
			t.Errorf("%s %s: projections equal = %v, want %v", tc.kind, tc.match, same, tc.same)
		}
	}
}

// A keep glob more specific than the match glob that names a key keeps its
// line in the digest; a key the keep glob does not name is still dropped.
func TestMachineFileProjections_AMoreSpecificKeepGlobKeepsTheKey(t *testing.T) {
	spectest.Proves(t, environmentSpec, environmentRequirement, "a-machine-file-edit-re-keys-its-extension-and-a-credential-edit-none")
	exclude := extensionproto.MachineFileExclude{
		Kind:  extensionproto.MachineFileExcludeProperties,
		Match: []string{"BUNDLE_*__*"},
		Keep:  []string{"BUNDLE_MIRROR__*"},
	}
	cases := []struct {
		a, b string
		same bool
	}{
		{"BUNDLE_GEMS__EXAMPLE__COM: \"u:a\"\n", "BUNDLE_GEMS__EXAMPLE__COM: \"u:b\"\n", true},
		{"BUNDLE_MIRROR__HTTPS://RUBYGEMS__ORG/: \"https://a\"\n", "BUNDLE_MIRROR__HTTPS://RUBYGEMS__ORG/: \"https://b\"\n", false},
		{"BUNDLE_JOBS: \"4\"\n", "BUNDLE_JOBS: \"8\"\n", false},
	}
	for _, tc := range cases {
		same := string(projectMachineFile([]byte(tc.a), exclude)) == string(projectMachineFile([]byte(tc.b), exclude))
		if same != tc.same {
			t.Errorf("%q and %q: projections equal = %v, want %v", tc.a, tc.b, same, tc.same)
		}
	}
}

// A setting the workspace configures nowhere runs with the catalog's
// default: the key folds it, and an inherited value equal to it passes while
// one that differs fails the key with the line to write.
func TestEnvironmentKey_AnInheritedSettingIsComparedWithItsDefault(t *testing.T) {
	spectest.Proves(t, environmentSpec, "a-refusal-compares-with-the-value-the-task-runs-with", "an-inherited-setting-equal-to-its-default-passes")
	spectest.Proves(t, environmentSpec, "a-refusal-compares-with-the-value-the-task-runs-with", "an-inherited-setting-other-than-its-default-is-refused")
	f := newEnvironmentFixture(t)
	f.extension.Environment.Variables["TOOL_ENV"] = extensionproto.EnvironmentVariable{Class: extensionproto.EnvironmentClassSetting, Default: "test"}
	reader := f.job("test", map[string]extensionmodel.TaskInputPort{"TOOL_ENV": {From: extensionproto.TaskInputFromSetting}})
	other := f.job("package", nil)
	configured, err := ConfiguredSettings(f.ws, reader)
	if err != nil || configured["TOOL_ENV"] != "test" {
		t.Fatalf("configured = %v, %v; want the default test", configured, err)
	}
	unset := f.key(reader)

	t.Setenv("TOOL_ENV", "test")
	if got := f.key(reader); got != unset {
		t.Error("an inherited value equal to the default moved the key")
	}

	t.Setenv("TOOL_ENV", "prod")
	cm := store.NewCacheManager(store.NewLocalStore(filepath.Join(f.ws.Root, ".putnami", "store")))
	if _, err := ComputeJobCacheHash(f.ws, reader, nil, nil, cm, nil); err == nil ||
		!strings.Contains(err.Error(), `TOOL_ENV is set in the environment to "prod"`) {
		t.Errorf("an inherited value other than the default = %v, want the refusal", err)
	}
	if _, err := ComputeJobCacheHash(f.ws, other, nil, nil, cm, nil); err != nil {
		t.Errorf("a task that does not read TOOL_ENV was refused: %v", err)
	}

	f.setSetting(f.ws.Config.Options, "TOOL_ENV", "prod")
	if _, err := ComputeJobCacheHash(f.ws, reader, nil, nil, cm, nil); err != nil {
		t.Errorf("an inherited value equal to the configured one was refused: %v", err)
	}
}

// A machine file that is a device, such as the /dev/null a variable names to
// turn a tool's configuration off, keys as absent and is not read: an
// unchanged run reads nothing it would have to read again.
func TestAMachineFileThatIsADeviceKeysAsAbsent(t *testing.T) {
	if _, err := os.Stat(os.DevNull); err != nil {
		t.Skipf("no null device: %v", err)
	}
	file := extensionproto.MachineFile{Path: "{env:TOOL_CONFIG}", Default: "{home}/.toolrc"}
	if got := machineFileDigest(os.DevNull, file); got != machineFileAbsent {
		t.Fatalf("machineFileDigest(%s) = %q, want %q", os.DevNull, got, machineFileAbsent)
	}
	paths := resolveMachineFilePaths(file, []string{"TOOL_CONFIG=" + os.DevNull, "HOME=" + t.TempDir()}, t.TempDir())
	if len(paths) != 1 || paths[0] != os.DevNull {
		t.Fatalf("paths = %v, want the null device the variable names", paths)
	}
}

// The run-level refusals name each contradicting setting once, however many
// cached tasks read it, wrap the key's refusal in ErrEnvironmentRefused, and
// ignore a task that does not read the setting or does not use the cache.
func TestEnvironmentRefusals_ARunNamesEachContradictionOnce(t *testing.T) {
	spectest.Proves(t, environmentSpec, "an-inherited-setting-that-contradicts-the-configuration-fails", "a-run-names-each-contradicting-setting-once")
	f := newEnvironmentFixture(t)
	reader, other := f.readerAndOther()
	second := f.job("test", map[string]extensionmodel.TaskInputPort{"TOOLFLAGS": {From: extensionproto.TaskInputFromSetting}})
	uncached := f.job("serve", map[string]extensionmodel.TaskInputPort{"TOOLFLAGS": {From: extensionproto.TaskInputFromSetting}})
	uncached.JobDef.Cache = false
	f.setSetting(f.ws.Config.Options, "TOOLFLAGS", "-configured")
	planned := []*jobmodel.ScheduledJob{reader, other, second, uncached}

	if got := EnvironmentRefusals(f.ws, planned, []string{"TOOLFLAGS=-configured"}); len(got) != 0 {
		t.Errorf("an equal value was refused: %q", got)
	}
	got := EnvironmentRefusals(f.ws, planned, []string{"TOOLFLAGS=-tags=x"})
	if len(got) != 1 || !strings.Contains(got[0], `options["@sample/tool"].environment.TOOLFLAGS`) {
		t.Fatalf("refusals = %q, want one naming the option", got)
	}
	if got := EnvironmentRefusals(f.ws, []*jobmodel.ScheduledJob{other, uncached}, []string{"TOOLFLAGS=-tags=x"}); len(got) != 0 {
		t.Errorf("a run whose cached tasks do not read the setting was refused: %q", got)
	}

	t.Setenv("TOOLFLAGS", "-tags=x")
	cm := store.NewCacheManager(store.NewLocalStore(filepath.Join(f.ws.Root, ".putnami", "store")))
	if _, err := ComputeJobCacheHash(f.ws, reader, nil, nil, cm, nil); !errors.Is(err, ErrEnvironmentRefused) {
		t.Errorf("the key's refusal %v does not wrap ErrEnvironmentRefused", err)
	}
}

// The run's diagnostic lists each refusal; a run another run's task started
// also says how to start it without the refused settings.
func TestEnvironmentRefusalMessage_ANestedRunIsToldHowToStartWithoutTheSettings(t *testing.T) {
	spectest.Proves(t, environmentSpec, "an-inherited-setting-that-contradicts-the-configuration-fails", "a-nested-run-is-told-how-to-start-without-the-settings")
	f := newEnvironmentFixture(t)
	refusals := toolchain.EnvironmentRefusals(f.extension, []string{"TOOL_OPTIONS=-x", "TOOLFLAGS=-inherited"},
		map[string]string{"TOOLFLAGS": "-configured"}, []string{"TOOLFLAGS"})
	if len(refusals) != 2 {
		t.Fatalf("refusals = %q, want TOOLFLAGS and TOOL_OPTIONS", refusals)
	}
	top := EnvironmentRefusalMessage(refusals, false)
	for _, line := range refusals {
		if !strings.Contains(top, "\n  "+line) {
			t.Errorf("the message does not list %q:\n%s", line, top)
		}
	}
	if strings.Contains(top, "env -u") {
		t.Errorf("a top-level run is told how to start a nested one:\n%s", top)
	}
	if nested := EnvironmentRefusalMessage(refusals, true); !strings.Contains(nested, "env -u TOOLFLAGS -u TOOL_OPTIONS putnami <command>") {
		t.Errorf("a nested run is not told how to start without the settings:\n%s", nested)
	}
}
