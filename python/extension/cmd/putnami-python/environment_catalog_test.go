package main

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"

	protocolcli "go.putnami.dev/protocol/cli"
	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/python/extension/internal/jobs"
)

// sourceEvidence is the evidence of every source variable: what uv fetches
// from a source is verified against hashes before it is used.
const sourceEvidence = "uv.lock records the sha256 of every distribution and uv verifies each download against it; the pinned Ruff is verified by the hashes the extension ships."

// pythonEnvironmentInventory is every environment variable and machine file
// uv, Ruff and pytest read under the extension, with the class that decides
// how each reaches a task.
var pythonEnvironmentInventory = &proto.EnvironmentCatalog{
	Variables: map[string]proto.EnvironmentVariable{
		// Settings held in a native file.
		"UV_PYTHON":             {Class: "setting", File: ".python-version", Entry: "the Python version request"},
		"UV_PYTHON_PREFERENCE":  {Class: "setting", File: "uv.toml", Entry: "python-preference"},
		"UV_PYTHON_DOWNLOADS":   {Class: "setting", File: "uv.toml", Entry: "python-downloads"},
		"UV_RESOLUTION":         {Class: "setting", File: "uv.toml", Entry: "resolution"},
		"UV_PRERELEASE":         {Class: "setting", File: "uv.toml", Entry: "prerelease"},
		"UV_EXCLUDE_NEWER":      {Class: "setting", File: "uv.toml", Entry: "exclude-newer"},
		"UV_NO_BUILD_ISOLATION": {Class: "setting", File: "uv.toml", Entry: "no-build-isolation"},
		"UV_COMPILE_BYTECODE":   {Class: "setting", File: "uv.toml", Entry: "compile-bytecode"},
		"PYTEST_ADDOPTS":        {Class: "setting", File: "pyproject.toml", Entry: "[tool.pytest.ini_options] addopts"},
		// Settings written in options["@putnami/python"].environment.
		"UV_FROZEN":                      {Class: "setting"},
		"UV_LOCKED":                      {Class: "setting"},
		"UV_NO_SYNC":                     {Class: "setting"},
		"UV_PROJECT_ENVIRONMENT":         {Class: "setting"},
		"PYTHONPATH":                     {Class: "setting"},
		"PYTHONHASHSEED":                 {Class: "setting"},
		"PYTHONWARNINGS":                 {Class: "setting"},
		"PYTHONOPTIMIZE":                 {Class: "setting"},
		"PYTHONDEVMODE":                  {Class: "setting"},
		"PYTEST_PLUGINS":                 {Class: "setting"},
		"PYTEST_DISABLE_PLUGIN_AUTOLOAD": {Class: "setting"},
		"CC":                             {Class: "setting"},
		"CXX":                            {Class: "setting"},
		"CFLAGS":                         {Class: "setting"},
		"CXXFLAGS":                       {Class: "setting"},
		"LDFLAGS":                        {Class: "setting"},
		// Machine values.
		"PYENV_VERSION":     {Class: "machine"},
		"PYENV_ROOT":        {Class: "machine"},
		"ASDF_*_VERSION":    {Class: "machine"},
		"ASDF_DATA_DIR":     {Class: "machine"},
		"ASDF_DIR":          {Class: "machine"},
		"MISE_*":            {Class: "machine"},
		"PKG_CONFIG_PATH":   {Class: "machine"},
		"LD_LIBRARY_PATH":   {Class: "machine"},
		"DYLD_LIBRARY_PATH": {Class: "machine"},
		// Locations.
		"UV_CACHE_DIR":                  {Class: "location", Evidence: "uv's cache holds distributions uv.lock verifies by sha256."},
		"UV_PYTHON_INSTALL_DIR":         {Class: "location", Evidence: "Holds managed Pythons by version; the toolchain identity keys the one a task runs."},
		"UV_TOOL_DIR":                   {Class: "location", Evidence: "Only uv tool install writes there; no task runs it."},
		"UV_HTTP_TIMEOUT":               {Class: "location", Evidence: "A time budget only."},
		"UV_CONCURRENT_*":               {Class: "location", Evidence: "A concurrency budget only."},
		"UV_LINK_MODE":                  {Class: "location", Evidence: "Copy, hardlink or symlink of the same files."},
		"VIRTUAL_ENV":                   {Class: "location", Evidence: "uv run uses the project environment and ignores an active VIRTUAL_ENV that differs from it."},
		"PYTHONDONTWRITEBYTECODE":       {Class: "location", Evidence: "Bytecode caches only."},
		"RUFF_CACHE_DIR":                {Class: "location", Evidence: "Ruff's cache is keyed by file content and configuration."},
		"RUFF_NO_CACHE":                 {Class: "location", Evidence: "Turns the cache off; the result is the same."},
		"RAYON_NUM_THREADS":             {Class: "location", Evidence: "A CPU budget the extension sets for Ruff."},
		"PYTEST_XDIST_AUTO_NUM_WORKERS": {Class: "location", Evidence: "A CPU budget only."},
		"NO_COLOR":                      {Class: "location", Evidence: "Terminal escape codes only."},
		// Sources.
		"UV_INDEX_URL":       {Class: "source", Evidence: sourceEvidence},
		"UV_EXTRA_INDEX_URL": {Class: "source", Evidence: sourceEvidence},
		"UV_INDEX":           {Class: "source", Evidence: sourceEvidence},
		"UV_DEFAULT_INDEX":   {Class: "source", Evidence: sourceEvidence},
		"UV_FIND_LINKS":      {Class: "source", Evidence: sourceEvidence},
		"UV_INDEX_STRATEGY":  {Class: "source", Evidence: sourceEvidence},
		"UV_INSECURE_HOST":   {Class: "source", Evidence: sourceEvidence},
		"UV_NO_INDEX":        {Class: "source", Evidence: sourceEvidence},
		// Credentials.
		"UV_INDEX_*_USERNAME": {Class: "credential"},
		"UV_INDEX_*_PASSWORD": {Class: "credential"},
		"UV_KEYRING_PROVIDER": {Class: "credential"},
		"SSH_AUTH_SOCK":       {Class: "credential"},
		// A test or a package step that talks to Docker reads its daemon.
		"DOCKER_HOST":       {Class: "machine"},
		"DOCKER_CONTEXT":    {Class: "machine"},
		"DOCKER_CERT_PATH":  {Class: "machine"},
		"DOCKER_TLS_VERIFY": {Class: "machine"},
		"TESTCONTAINERS_*":  {Class: "machine"},
		"DOCKER_CONFIG":     {Class: "credential"},
		"GIT_ASKPASS":       {Class: "credential"},
	},
	MachineFiles: []proto.MachineFile{
		{Path: "{env:PYENV_ROOT}/version", Default: "{home}/.pyenv/version"},
		{Path: "{ancestors}/.python-version"},
		{Path: "{ancestors}/pyproject.toml"},
		{Path: "{ancestors}/uv.toml"},
		{Path: "{ancestors}/ruff.toml"},
		{Path: "{ancestors}/.ruff.toml"},
		{Path: "{ancestors}/pytest.ini"},
		{Path: "{ancestors}/tox.ini"},
		{Path: "{ancestors}/setup.cfg"},
		{Path: "{xdgConfig}/ruff/ruff.toml"},
		{Path: "{xdgConfig}/ruff/.ruff.toml"},
		{Path: "{xdgConfig}/ruff/pyproject.toml"},
		{Path: "{home}/.tool-versions"},
		{Path: "{ancestors}/.tool-versions"},
	},
	Fixed:     map[string]string{"UV_NO_CONFIG": "1"},
	PathTools: []string{"python3", "python", "git", "cc", "gcc", "clang"},
	Sources: map[string]proto.EnvironmentSource{
		"pypi": {Lockfiles: []string{"uv.lock"}, Verifies: "bytes"},
	},
}

// setByTheExtension are the variables the extension's jobs set themselves.
// None of them is a setting, a source or a credential: each is uncataloged,
// or a location.
var setByTheExtension = []string{
	"UV_CONFIG_FILE", "UV_CACHE_DIR", "UV_PYTHON_INSTALL_DIR", "FORCE_COLOR",
	"PUTNAMI_WORKSPACE", "PUTNAMI_WORKING_DIR", "RAYON_NUM_THREADS",
}

// The manifest's environment catalog is the inventory above, exactly.
func TestEnvironmentCatalogMatchesTheInventory(t *testing.T) {
	spectest.Proves(t, "python/experimental-workspace-integration", "environment-catalog", "the-catalog-matches-the-inventory")
	m := loadExtensionManifest(t)
	if diags := proto.FullValidateManifest(m); len(diags) > 0 {
		t.Fatalf("manifest is not conformant:\n  %s", formatDiagnostics(diags))
	}
	if got := proto.RequiredCLIContract(m); got != protocolcli.EnvironmentContract || m.CLIContract != got {
		t.Errorf("cliContract = %d, required = %d; want both %d", m.CLIContract, got, protocolcli.EnvironmentContract)
	}
	got := m.Environment
	if got == nil {
		t.Fatal("the manifest declares no environment catalog")
	}
	want := pythonEnvironmentInventory
	for _, name := range unionKeys(got.Variables, want.Variables) {
		g, inManifest := got.Variables[name]
		w, inInventory := want.Variables[name]
		switch {
		case !inManifest:
			t.Errorf("the manifest does not catalog %s (want %+v)", name, w)
		case !inInventory:
			t.Errorf("the manifest catalogs %s (%+v), which the inventory does not hold", name, g)
		case g != w:
			t.Errorf("%s = %+v, want %+v", name, g, w)
		}
	}
	if !reflect.DeepEqual(got.MachineFiles, want.MachineFiles) {
		t.Errorf("machineFiles = %+v, want %+v", got.MachineFiles, want.MachineFiles)
	}
	if !reflect.DeepEqual(got.Fixed, want.Fixed) {
		t.Errorf("fixed = %v, want %v", got.Fixed, want.Fixed)
	}
	if !slices.Equal(got.PathTools, want.PathTools) {
		t.Errorf("pathTools = %v, want %v", got.PathTools, want.PathTools)
	}
	if len(got.CredentialLocations) != 0 {
		t.Errorf("credentialLocations = %v, want none", got.CredentialLocations)
	}
	if !reflect.DeepEqual(got.Sources, want.Sources) {
		t.Errorf("sources = %+v, want %+v", got.Sources, want.Sources)
	}

	for _, name := range setByTheExtension {
		if variable, ok := got.Class(name); ok && variable.Class != proto.EnvironmentClassLocation {
			t.Errorf("the extension sets %s, which the catalog classes %s; a variable the extension sets is uncataloged or a location", name, variable.Class)
		}
	}

	// The jobs set every fixed value themselves, and name the workspace
	// uv.toml when there is one.
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "uv.toml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("UV_CONFIG_FILE", filepath.Join(t.TempDir(), "uv.toml"))
	env := jobs.MakeEnv(ws, ws, nil)
	for name, value := range got.Fixed {
		if v, ok := lastEnv(env, name); !ok || v != value {
			t.Errorf("the jobs set %s=%q (set=%t), want the fixed %q", name, v, ok, value)
		}
	}
	for name, value := range map[string]string{
		"UV_CONFIG_FILE":      filepath.Join(ws, "uv.toml"),
		"FORCE_COLOR":         "1",
		"PUTNAMI_WORKSPACE":   ws,
		"PUTNAMI_WORKING_DIR": ws,
	} {
		if v, _ := lastEnv(env, name); v != value {
			t.Errorf("the jobs set %s=%q, want %q", name, v, value)
		}
	}
}

// optionSettingTasks are the tasks that read each setting written in
// options["@putnami/python"].environment: the uv and build settings re-key
// every cached task that runs uv on the project, the Python and pytest
// settings the test run alone.
var optionSettingTasks = func() map[string][]string {
	uvTasks := []string{"lint-check-fix", "lint-check-readonly", "lint-format-fix", "lint-format-readonly", "package-docker", "test-run"}
	out := map[string][]string{}
	for _, name := range []string{"UV_FROZEN", "UV_LOCKED", "UV_NO_SYNC", "UV_PROJECT_ENVIRONMENT", "CC", "CXX", "CFLAGS", "CXXFLAGS", "LDFLAGS"} {
		out[name] = uvTasks
	}
	for _, name := range []string{"PYTHONPATH", "PYTHONHASHSEED", "PYTHONWARNINGS", "PYTHONOPTIMIZE", "PYTHONDEVMODE", "PYTEST_PLUGINS", "PYTEST_DISABLE_PLUGIN_AUTOLOAD"} {
		out[name] = []string{"test-run"}
	}
	return out
}()

// Each setting re-keys exactly the tasks that run a tool reading it: an
// option setting through the `setting` ports of those tasks, a native-file
// setting through its file, an input of every cached task that runs uv.
func TestEachSettingReKeysExactlyItsTasks(t *testing.T) {
	spectest.Proves(t, "python/experimental-workspace-integration", "settings-re-key-the-tasks-that-run-them", "each-setting-re-keys-exactly-its-tasks")
	m := loadExtensionManifest(t)
	catalog := m.Environment
	if catalog == nil {
		t.Fatal("the manifest declares no environment catalog")
	}

	var optionSettings []string
	for _, name := range catalog.NamesOfClass(proto.EnvironmentClassSetting) {
		if catalog.ConfigurableSetting(name) {
			optionSettings = append(optionSettings, name)
		}
	}
	if got, want := optionSettings, sortedMapKeys(optionSettingTasks); !slices.Equal(got, want) {
		t.Errorf("option settings = %v, want %v", got, want)
	}
	for _, setting := range optionSettings {
		var tasks []string
		for _, name := range sortedTaskNames(m) {
			if slices.Contains(proto.DeriveTaskCacheKey(m.Tasks[name].Inputs).Settings, setting) {
				tasks = append(tasks, name)
			}
		}
		if want := optionSettingTasks[setting]; !slices.Equal(tasks, want) {
			t.Errorf("%s re-keys %v, want %v", setting, tasks, want)
		}
	}

	var uvTasks []string
	for _, name := range sortedTaskNames(m) {
		task := m.Tasks[name]
		if slices.Contains(task.Toolchains, "uv") && task.Cache.IsEnabled() {
			uvTasks = append(uvTasks, name)
		}
	}
	if len(uvTasks) == 0 {
		t.Fatal("no cached task runs uv")
	}
	for _, setting := range catalog.NamesOfClass(proto.EnvironmentClassSetting) {
		file := catalog.Variables[setting].File
		if file == "" {
			continue
		}
		for _, name := range uvTasks {
			if !slices.Contains(proto.DeriveTaskCacheKey(m.Tasks[name].Inputs).WorkspaceFiles, file) {
				t.Errorf("%s runs uv, but %s, which holds %s, is not one of its inputs", name, file, setting)
			}
		}
	}
	pytest := proto.DeriveTaskCacheKey(m.Tasks["test-run"].Inputs).Files
	for _, file := range []string{"pyproject.toml", "pytest.ini", "tox.ini", "setup.cfg", ".python-version"} {
		if !slices.Contains(pytest, file) {
			t.Errorf("test-run does not read the project's %s, which configures pytest", file)
		}
	}
	for _, name := range []string{"lint-check-fix", "lint-check-readonly", "lint-format-fix", "lint-format-readonly"} {
		key := proto.DeriveTaskCacheKey(m.Tasks[name].Inputs)
		for _, file := range []string{"ruff.toml", ".ruff.toml"} {
			if !slices.Contains(key.Files, file) || !slices.Contains(key.WorkspaceFiles, file) {
				t.Errorf("%s does not read the project and workspace %s", name, file)
			}
		}
	}
}

func unionKeys[V any](a, b map[string]V) []string {
	seen := map[string]bool{}
	for k := range a {
		seen[k] = true
	}
	for k := range b {
		seen[k] = true
	}
	return sortedMapKeys(seen)
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// lastEnv returns the value of the last entry of env that assigns name.
func lastEnv(env []string, name string) (string, bool) {
	value, found := "", false
	for _, entry := range env {
		if v, ok := strings.CutPrefix(entry, name+"="); ok {
			value, found = v, true
		}
	}
	return value, found
}

func TestAnInheritedUVPythonNamesPythonVersion(t *testing.T) {
	spectest.Proves(t, "python/experimental-workspace-integration", "inherited-settings-are-refused", "an-inherited-uv-python-names-python-version")
	catalog := loadExtensionManifest(t).Environment
	variable, ok := catalog.Class("UV_PYTHON")
	if !ok || variable.Class != proto.EnvironmentClassSetting || variable.File != ".python-version" || variable.Entry == "" {
		t.Errorf("UV_PYTHON = %+v, want a setting written in .python-version", variable)
	}
	for _, name := range []string{"PYENV_VERSION", "LD_LIBRARY_PATH"} {
		if variable, ok := catalog.Class(name); !ok || variable.Class != proto.EnvironmentClassMachine {
			t.Errorf("%s = %+v, want a machine value, which is never refused", name, variable)
		}
	}
}
