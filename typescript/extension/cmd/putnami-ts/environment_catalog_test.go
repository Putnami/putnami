package main

import (
	"reflect"
	"slices"
	"sort"
	"testing"

	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
)

// lockfileEvidence is why a package source does not change what an install
// produces.
const lockfileEvidence = "The lockfile records the integrity hash of every package (bun.lock, package-lock.json, pnpm-lock.yaml, yarn.lock) and the install refuses a mismatch."

// gitCredentialSections are the parts of a Git configuration file that hold
// credentials, left out of its digest.
var gitCredentialSections = []proto.MachineFileExclude{{Kind: "ini", Match: []string{"credential*", "http*extraheader", "url*"}}}

// environmentInventory is every environment variable, machine file and PATH
// program the extension's tools read, with its class.
var environmentInventory = proto.EnvironmentCatalog{
	Variables: map[string]proto.EnvironmentVariable{
		// Settings configured in options["@putnami/typescript"].environment.
		"ESLINT_USE_FLAT_CONFIG": {Class: "setting"},
		"BABEL_ENV":              {Class: "setting"},
		// Settings written in a native file.
		"YARN_NODE_LINKER":                {Class: "setting", File: ".yarnrc.yml", Entry: "nodeLinker"},
		"YARN_PNP_MODE":                   {Class: "setting", File: ".yarnrc.yml", Entry: "pnpMode"},
		"YARN_NM_HOISTING_LIMITS":         {Class: "setting", File: ".yarnrc.yml", Entry: "nmHoistingLimits"},
		"YARN_ENABLE_SCRIPTS":             {Class: "setting", File: ".yarnrc.yml", Entry: "enableScripts"},
		"YARN_ENABLE_IMMUTABLE_INSTALLS":  {Class: "setting", File: ".yarnrc.yml", Entry: "enableImmutableInstalls"},
		"YARN_CHECKSUM_BEHAVIOR":          {Class: "setting", File: ".yarnrc.yml", Entry: "checksumBehavior"},
		"YARN_RC_FILENAME":                {Class: "setting", File: ".yarnrc.yml", Entry: "the file name .yarnrc.yml"},
		"npm_config_node_linker":          {Class: "setting", File: ".npmrc", Entry: "node-linker"},
		"npm_config_shamefully_hoist":     {Class: "setting", File: ".npmrc", Entry: "shamefully-hoist"},
		"npm_config_public_hoist_pattern": {Class: "setting", File: ".npmrc", Entry: "public-hoist-pattern"},
		"npm_config_hoist_pattern":        {Class: "setting", File: ".npmrc", Entry: "hoist-pattern"},
		"npm_config_ignore_scripts":       {Class: "setting", File: ".npmrc", Entry: "ignore-scripts"},
		"npm_config_frozen_lockfile":      {Class: "setting", File: ".npmrc", Entry: "frozen-lockfile"},
		// Machine: values a person sets per machine, such as memory, a
		// certificate store or a proxy, which also shape what the tools do.
		"NODE_OPTIONS":      {Class: "machine"},
		"BUN_OPTIONS":       {Class: "machine"},
		"NODE_PATH":         {Class: "machine"},
		"BUN_INSTALL":       {Class: "machine"},
		"GIT_CONFIG_GLOBAL": {Class: "machine"},
		// Docker, which test-env-up and the tests that start containers reach.
		"DOCKER_HOST":       {Class: "machine"},
		"DOCKER_CONTEXT":    {Class: "machine"},
		"DOCKER_CERT_PATH":  {Class: "machine"},
		"DOCKER_TLS_VERIFY": {Class: "machine"},
		"TESTCONTAINERS_*":  {Class: "machine"},
		// Locations.
		"BUN_RUNTIME_TRANSPILER_CACHE_PATH": {Class: "location", Evidence: "Bun's transpiler cache is keyed by source content and Bun version."},
		"BUN_INSTALL_CACHE_DIR":             {Class: "location", Evidence: "The package cache holds tarballs the lockfile's integrity hashes verify."},
		"BUN_INSTALL_GLOBAL_DIR":            {Class: "location", Evidence: "Only bun add --global writes there; no task runs it."},
		"BUN_INSTALL_BIN":                   {Class: "location", Evidence: "Only bun add --global writes there; no task runs it."},
		"BUN_CONFIG_MAX_HTTP_REQUESTS":      {Class: "location", Evidence: "A download concurrency budget: it changes timing only."},
		"BUN_CONFIG_VERBOSE_FETCH":          {Class: "location", Evidence: "Logs network requests to stderr; what Bun produces is unchanged."},
		"DO_NOT_TRACK":                      {Class: "location", Evidence: "Turns telemetry off; what the tools produce is unchanged."},
		"FORCE_COLOR":                       {Class: "location", Evidence: "Terminal escape codes only; the extension reads JSON reporters."},
		"NO_COLOR":                          {Class: "location", Evidence: "Terminal escape codes only; the extension reads JSON reporters."},
		"COREPACK_HOME":                     {Class: "location", Evidence: "Corepack stores package manager releases there by name and version."},
		"COREPACK_ENABLE_DOWNLOAD_PROMPT":   {Class: "location", Evidence: "Answers an interactive prompt; the release Corepack runs is the one package.json pins."},
		"PNPM_HOME":                         {Class: "location", Evidence: "Locates pnpm's global store, content-addressed by integrity hash."},
		"YARN_CACHE_FOLDER":                 {Class: "location", Evidence: "Yarn's cache holds archives the lockfile checksums verify; workspace-fetch sets it."},
		"YARN_GLOBAL_FOLDER":                {Class: "location", Evidence: "Locates Yarn's global folder; workspace-fetch sets it."},
		"YARN_ENABLE_GLOBAL_CACHE":          {Class: "location", Evidence: "Chooses where verified archives are kept; workspace-fetch sets it."},
		"YARN_NETWORK_CONCURRENCY":          {Class: "location", Evidence: "A download concurrency budget: it changes timing only."},
		// Sources, which reach network tasks only.
		"BUN_CONFIG_REGISTRY":      {Class: "source", Evidence: lockfileEvidence},
		"NPM_CONFIG_REGISTRY":      {Class: "source", Evidence: lockfileEvidence},
		"npm_config_registry":      {Class: "source", Evidence: lockfileEvidence},
		"YARN_NPM_REGISTRY_SERVER": {Class: "source", Evidence: lockfileEvidence},
		"COREPACK_NPM_REGISTRY":    {Class: "source", Evidence: lockfileEvidence},
		"GIT_SSH_COMMAND":          {Class: "source", Evidence: lockfileEvidence},
		// The proxies the package managers read beside the machine's own.
		"YARN_HTTP_PROXY":        {Class: "source", Evidence: lockfileEvidence},
		"YARN_HTTPS_PROXY":       {Class: "source", Evidence: lockfileEvidence},
		"npm_config_proxy":       {Class: "source", Evidence: lockfileEvidence},
		"npm_config_https_proxy": {Class: "source", Evidence: lockfileEvidence},
		"npm_config_noproxy":     {Class: "source", Evidence: lockfileEvidence},
		// Credentials.
		"BUN_CONFIG_TOKEN":      {Class: "credential"},
		"NPM_CONFIG_TOKEN":      {Class: "credential"},
		"NPM_TOKEN":             {Class: "credential"},
		"NODE_AUTH_TOKEN":       {Class: "credential"},
		"YARN_NPM_AUTH_TOKEN":   {Class: "credential"},
		"YARN_NPM_AUTH_IDENT":   {Class: "credential"},
		"NPM_CONFIG_USERCONFIG": {Class: "credential"},
		"npm_config_userconfig": {Class: "credential"},
		"SSH_AUTH_SOCK":         {Class: "credential"},
		"DOCKER_CONFIG":         {Class: "credential"},
	},
	MachineFiles: []proto.MachineFile{
		{Path: "{env:XDG_CONFIG_HOME}/.bunfig.toml", Default: "{home}/.bunfig.toml"},
		{Path: "{ancestors}/eslint.config.js"},
		{Path: "{ancestors}/eslint.config.mjs"},
		{Path: "{ancestors}/eslint.config.cjs"},
		{Path: "{ancestors}/eslint.config.ts"},
		{Path: "{ancestors}/eslint.config.mts"},
		{Path: "{ancestors}/eslint.config.cts"},
		{Path: "{env:GIT_CONFIG_GLOBAL}", Default: "{home}/.gitconfig", Exclude: gitCredentialSections},
		{Path: "{xdgConfig}/git/config", Exclude: gitCredentialSections},
		{Path: "/etc/gitconfig", Exclude: gitCredentialSections},
	},
	PathTools: []string{"node", "npm", "pnpm", "yarn", "corepack", "git"},
	CredentialLocations: map[string]string{
		"DOCKER_CONFIG":         "{workspaceRoot}/.putnami/no-credentials",
		"NPM_CONFIG_USERCONFIG": "/dev/null",
		"npm_config_userconfig": "/dev/null",
	},
	Sources: map[string]proto.EnvironmentSource{
		"npm": {
			Lockfiles: []string{"bun.lock", "bun.lockb", "package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock"},
			Verifies:  "bytes",
		},
	},
}

// uncatalogedEnvironment are the names the tools read that never reach a
// cached task or a producer: values that select a deployment or a
// configuration environment, overrides of what Putnami runs, and switches
// that make an install skip its lockfile. The extension sets the names it
// needs itself.
var uncatalogedEnvironment = []string{
	"NODE_ENV", "APP_ENV", "ENV", "K_SERVICE", "CONFIG_DATA", "BUN_PATH", "BIOME_BINARY",
	"BUN_FEATURE_FLAG_*", "BUN_FEATURE_FLAG_EXPERIMENTAL_BAKE", "BUN_CONFIG_SKIP_SAVE_LOCKFILE",
	"BUN_CONFIG_SKIP_LOAD_LOCKFILE", "BUN_CONFIG_SKIP_INSTALL_PACKAGES", "CI",
}

// The catalog the manifest ships is the inventory of what the extension's
// tools read, entry for entry; the names that must not reach a task are not
// in it.
func TestTheCatalogMatchesTheInventory(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-environment", "environment-catalog", "the-catalog-matches-the-inventory")
	m := loadExtensionManifest(t)
	if m.Environment == nil {
		t.Fatal("the manifest declares no environment catalog")
	}
	got := *m.Environment
	for name, want := range environmentInventory.Variables {
		if variable, ok := got.Variables[name]; !ok || variable != want {
			t.Errorf("variable %s = %+v (declared %v), want %+v", name, variable, ok, want)
		}
	}
	for name := range got.Variables {
		if _, ok := environmentInventory.Variables[name]; !ok {
			t.Errorf("the manifest catalogs %s, which the inventory does not hold", name)
		}
	}
	want := environmentInventory
	got.Variables, want.Variables = nil, nil
	if !reflect.DeepEqual(got, want) {
		t.Errorf("catalog beside its variables = %+v, want %+v", got, want)
	}
	if m.CLIContract < 40 {
		t.Errorf("cliContract = %d, want at least 40, the contract of the environment catalog", m.CLIContract)
	}
	for _, name := range uncatalogedEnvironment {
		if variable, ok := m.Environment.Class(name); ok {
			t.Errorf("%s is cataloged as %s; it must never reach a cached task", name, variable.Class)
		}
	}
}

// bunTasks are the cached tasks that start a Bun or Node process.
var bunTasks = []string{
	"build-generate", "build-emit", "build-transpile", "build-types", "build-tsc", "build-compile",
	"lint-all", "lint-format", "lint-check", "test-types", "test-run", "config-extract-exec",
}

// settingTasks are the tasks that run the tool reading each setting the
// workspace configures: ESLint reads ESLINT_USE_FLAT_CONFIG, Babel BABEL_ENV.
var settingTasks = map[string][]string{
	"ESLINT_USE_FLAT_CONFIG": {"lint-all", "lint-check"},
	"BABEL_ENV":              {"test-run"},
}

// Each configured setting is in the key of exactly the tasks that run the
// tool reading it.
func TestEachSettingReKeysExactlyItsTasks(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-environment", "settings-re-key-the-tasks-that-run-them", "each-setting-re-keys-exactly-its-tasks")
	m := loadExtensionManifest(t)
	for setting, want := range settingTasks {
		t.Run(setting, func(t *testing.T) {
			if !m.Environment.ConfigurableSetting(setting) {
				t.Fatalf("%s is not a setting options[\"@putnami/typescript\"].environment can hold", setting)
			}
			var got []string
			for name, task := range m.Tasks {
				if slices.Contains(proto.DeriveTaskCacheKey(task.Inputs).Settings, setting) {
					got = append(got, name)
				}
			}
			sort.Strings(got)
			want := slices.Sorted(slices.Values(want))
			if !slices.Equal(got, want) {
				t.Errorf("tasks keyed on %s = %v, want %v", setting, got, want)
			}
		})
	}
}

// Bun reads the bunfig.toml and the .env files of its working directory, the
// project root: every task that starts Bun or Node keys on them.
func TestTheBunTasksKeyOnTheProjectBunfigAndDotenvFiles(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-environment", "dotenv-files-key-the-bun-tasks", "a-dotenv-change-re-keys-the-bun-tasks")
	m := loadExtensionManifest(t)
	for _, name := range bunTasks {
		files := proto.DeriveTaskCacheKey(m.Tasks[name].Inputs).Files
		for _, file := range []string{"bunfig.toml", ".env", ".env.local", ".env.test", ".env.development", ".env.production"} {
			if !slices.Contains(files, file) {
				t.Errorf("%s does not key on the project's %s", name, file)
			}
		}
	}
}

// NODE_OPTIONS and BUN_OPTIONS are set per machine: the catalog classes them
// machine, which the CLI hands to every cached task of the extension with
// their digest in its key and never refuses, and no task reads them as a
// setting.
func TestPerMachineOptionsAreMachineValues(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-environment", "per-machine-options-key-every-task", "an-inherited-node-options-moves-the-key-and-passes")
	m := loadExtensionManifest(t)
	for _, name := range []string{"NODE_OPTIONS", "BUN_OPTIONS"} {
		if variable, ok := m.Environment.Class(name); !ok || variable.Class != proto.EnvironmentClassMachine {
			t.Errorf("%s is classed %+v, want machine", name, variable)
		}
		for task, def := range m.Tasks {
			if port, ok := def.Inputs[name]; ok && port.From == proto.TaskInputFromSetting {
				t.Errorf("%s reads %s as a setting", task, name)
			}
		}
	}
}
