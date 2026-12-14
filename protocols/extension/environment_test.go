package extension

import (
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
)

// environmentManifest is a manifest with a catalog and one task whose
// inputs are given.
func environmentManifest(catalog *EnvironmentCatalog, inputs map[string]TaskInputPort) *Manifest {
	return &Manifest{
		Name:        "sample/environment",
		Commands:    map[string]CommandDefinition{"build": {Run: []PipelineStep{{ID: "compile", Task: "compile"}}}},
		Environment: catalog,
		Tasks: map[string]TaskDefinition{"compile": {
			Kind:    "command",
			Command: "compile",
			Inputs:  inputs,
		}},
	}
}

func sampleCatalog() *EnvironmentCatalog {
	return &EnvironmentCatalog{
		Variables: map[string]EnvironmentVariable{
			"TOOLFLAGS":             {Class: EnvironmentClassSetting},
			"TOOL_OPTIONS":          {Class: EnvironmentClassSetting, File: "tool.toml", Entry: "run.options"},
			"LIB_PATH":              {Class: EnvironmentClassMachine},
			"TOOL_PROXY":            {Class: EnvironmentClassSource, Evidence: "tool.lock verifies every package"},
			"TOOL_CACHE":            {Class: EnvironmentClassLocation, Evidence: "the cache is content-addressed"},
			"TOOL_REGISTRY_*_TOKEN": {Class: EnvironmentClassCredential},
		},
		MachineFiles: []MachineFile{
			{Path: "{env:TOOL_HOME}/config.toml", Default: "{home}/.tool/config.toml",
				Exclude: []MachineFileExclude{{Kind: MachineFileExcludeTOML, Match: []string{"registries/token"}}}},
			{Path: "{ancestors}/.tool/config.toml"},
			{Path: "/etc/toolrc"},
		},
		Fixed:               map[string]string{"TOOL_NO_USER_CONFIG": "1"},
		PathTools:           []string{"cc"},
		CredentialLocations: map[string]string{"NETRC": "/dev/null"},
		Sources:             map[string]EnvironmentSource{"tool": {Lockfiles: []string{"tool.lock"}, Verifies: SourceVerifiesBytes}},
	}
}

// A manifest that declares the catalog, or a setting or registries port,
// requires contract 40, and does not load stamped below it.
func TestRequiredCLIContract_TheEnvironmentRequires40(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "the-environment-catalog-requires-rung-40", "a-catalog-or-setting-or-registries-input-is-stamped-40")
	spectest.Proves(t, "extension/manifest-contract", "the-environment-catalog-requires-rung-40", "a-manifest-stamped-below-40-does-not-load")
	for name, m := range map[string]*Manifest{
		"catalog":         environmentManifest(sampleCatalog(), nil),
		"setting port":    environmentManifest(sampleCatalog(), map[string]TaskInputPort{"TOOLFLAGS": {From: TaskInputFromSetting}}),
		"registries port": environmentManifest(nil, map[string]TaskInputPort{"registry": {From: TaskInputFromRegistries, Ecosystem: "go"}}),
	} {
		if !DeclaresEnvironment(m) {
			t.Fatalf("%s: DeclaresEnvironment = false", name)
		}
		if got := RequiredCLIContract(m); got != protocolcli.EnvironmentContract {
			t.Fatalf("%s: RequiredCLIContract = %d, want %d", name, got, protocolcli.EnvironmentContract)
		}
		m.CLIContract = protocolcli.EnvironmentContract
		if _, err := NegotiateManifest("putnami.extension.json", marshalManifest(t, m)); err != nil {
			t.Fatalf("%s stamped 40 must load: %v", name, err)
		}
		m.CLIContract = protocolcli.DeclaredDependenciesContract
		loaded, err := NegotiateManifest("putnami.extension.json", marshalManifest(t, m))
		if err == nil || loaded != nil {
			t.Fatalf("%s stamped %d loaded", name, protocolcli.DeclaredDependenciesContract)
		}
		if !strings.Contains(err.Error(), "requires 40 for its environment catalog or a setting or registries input") {
			t.Errorf("%s: error %q does not name the rung and its reason", name, err)
		}
	}
	plain := environmentManifest(nil, map[string]TaskInputPort{"TOOLFLAGS": {From: TaskInputFromEnv}})
	if DeclaresEnvironment(plain) || RequiredCLIContract(plain) >= protocolcli.EnvironmentContract {
		t.Fatal("a manifest with no catalog and an env port must keep its stamp")
	}
}

func TestValidateEnvironment_AcceptsAWellFormedCatalog(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "the-environment-catalog-requires-rung-40", "machine-files-fixed-values-and-path-tools-are-well-formed")
	m := environmentManifest(sampleCatalog(), map[string]TaskInputPort{
		"TOOLFLAGS": {From: TaskInputFromSetting},
		"registry":  {From: TaskInputFromRegistries, Ecosystem: "tool"},
		"LIB_PATH":  {From: TaskInputFromEnv},
		"CALLER":    {From: TaskInputFromEnv},
	})
	if diags := ValidateEnvironment(m); len(diags) > 0 {
		t.Fatalf("diagnostics for a well-formed catalog: %v", diags)
	}
}

func TestValidateEnvironment_RefusesEachInvalidShape(t *testing.T) {
	for _, check := range []string{"each-name-has-one-class", "a-source-or-location-states-its-evidence", "a-native-file-setting-names-file-and-entry", "a-default-is-the-value-of-a-setting-without-native-file", "machine-files-fixed-values-and-path-tools-are-well-formed"} {
		spectest.Proves(t, "extension/manifest-contract", "the-environment-catalog-requires-rung-40", check)
	}
	for _, check := range []string{"a-setting-port-names-a-cataloged-setting", "a-registries-port-names-its-ecosystem", "an-env-port-reads-no-setting-source-location-or-credential"} {
		spectest.Proves(t, "extension/manifest-contract", "the-environment-catalog-requires-rung-40", check)
	}
	cases := map[string]struct {
		mutate func(*EnvironmentCatalog)
		inputs map[string]TaskInputPort
		code   string
	}{
		"unknown class": {mutate: func(c *EnvironmentCatalog) {
			c.Variables["X"] = EnvironmentVariable{Class: "secret"}
		}, code: "invalid-enum"},
		"source without evidence": {mutate: func(c *EnvironmentCatalog) {
			c.Variables["X"] = EnvironmentVariable{Class: EnvironmentClassSource}
		}, code: "required-field"},
		"location without evidence": {mutate: func(c *EnvironmentCatalog) {
			c.Variables["X"] = EnvironmentVariable{Class: EnvironmentClassLocation}
		}, code: "required-field"},
		"file on a machine variable": {mutate: func(c *EnvironmentCatalog) {
			c.Variables["X"] = EnvironmentVariable{Class: EnvironmentClassMachine, File: "a", Entry: "b"}
		}, code: "invalid-value"},
		"file without entry": {mutate: func(c *EnvironmentCatalog) {
			c.Variables["X"] = EnvironmentVariable{Class: EnvironmentClassSetting, File: "a"}
		}, code: "required-field"},
		"absolute native file": {mutate: func(c *EnvironmentCatalog) {
			c.Variables["X"] = EnvironmentVariable{Class: EnvironmentClassSetting, File: "/etc/a", Entry: "b"}
		}, code: "invalid-value"},
		"two equally specific overlapping patterns": {mutate: func(c *EnvironmentCatalog) {
			c.Variables["A_*_X"] = EnvironmentVariable{Class: EnvironmentClassMachine}
			c.Variables["A_B_*"] = EnvironmentVariable{Class: EnvironmentClassCredential}
		}, code: "overlapping-environment-names"},
		"invalid name": {mutate: func(c *EnvironmentCatalog) {
			c.Variables["A-B"] = EnvironmentVariable{Class: EnvironmentClassMachine}
		}, code: "invalid-value"},
		"relative machine file": {mutate: func(c *EnvironmentCatalog) {
			c.MachineFiles = append(c.MachineFiles, MachineFile{Path: ".tool/config"})
		}, code: "invalid-value"},
		"default without env path": {mutate: func(c *EnvironmentCatalog) {
			c.MachineFiles = append(c.MachineFiles, MachineFile{Path: "{home}/a", Default: "{home}/b"})
		}, code: "invalid-value"},
		"unknown exclusion kind": {mutate: func(c *EnvironmentCatalog) {
			c.MachineFiles = append(c.MachineFiles, MachineFile{Path: "/etc/a", Exclude: []MachineFileExclude{{Kind: "yaml", Match: []string{"a"}}}})
		}, code: "invalid-enum"},
		"empty exclusion": {mutate: func(c *EnvironmentCatalog) {
			c.MachineFiles = append(c.MachineFiles, MachineFile{Path: "/etc/a", Exclude: []MachineFileExclude{{Kind: MachineFileExcludeXML}}})
		}, code: "required-field"},
		"keep on a projection other than properties": {mutate: func(c *EnvironmentCatalog) {
			c.MachineFiles = append(c.MachineFiles, MachineFile{Path: "/etc/a", Exclude: []MachineFileExclude{{Kind: MachineFileExcludeTOML, Match: []string{"a"}, Keep: []string{"b"}}}})
		}, code: "invalid-value"},
		"default on a native-file setting": {mutate: func(c *EnvironmentCatalog) {
			c.Variables["X"] = EnvironmentVariable{Class: EnvironmentClassSetting, File: "a", Entry: "b", Default: "c"}
		}, code: "invalid-value"},
		"default on a machine variable": {mutate: func(c *EnvironmentCatalog) {
			c.Variables["X"] = EnvironmentVariable{Class: EnvironmentClassMachine, Default: "c"}
		}, code: "invalid-value"},
		"fixed and cataloged": {mutate: func(c *EnvironmentCatalog) {
			c.Fixed["LIB_PATH"] = ""
		}, code: "invalid-value"},
		"path tool with a directory": {mutate: func(c *EnvironmentCatalog) {
			c.PathTools = append(c.PathTools, "/usr/bin/cc")
		}, code: "invalid-value"},
		"unknown verification": {mutate: func(c *EnvironmentCatalog) {
			c.Sources["tool"] = EnvironmentSource{Verifies: "hash"}
		}, code: "invalid-enum"},
		"setting port on an uncataloged name":   {inputs: map[string]TaskInputPort{"OTHER": {From: TaskInputFromSetting}}, code: "undeclared-setting"},
		"setting port on a native-file setting": {inputs: map[string]TaskInputPort{"TOOL_OPTIONS": {From: TaskInputFromSetting}}, code: "undeclared-setting"},
		"registries port without ecosystem":     {inputs: map[string]TaskInputPort{"registry": {From: TaskInputFromRegistries}}, code: "required-field"},
		"ecosystem on another port":             {inputs: map[string]TaskInputPort{"x": {From: TaskInputFromParams, Ecosystem: "go"}}, code: "invalid-value"},
		"env port on a setting":                 {inputs: map[string]TaskInputPort{"TOOLFLAGS": {From: TaskInputFromEnv}}, code: "invalid-value"},
		"env port on a credential":              {inputs: map[string]TaskInputPort{"TOOL_REGISTRY_A_TOKEN": {From: TaskInputFromEnv}}, code: "invalid-value"},
		"env port on a fixed name":              {inputs: map[string]TaskInputPort{"TOOL_NO_USER_CONFIG": {From: TaskInputFromEnv}}, code: "invalid-value"},
	}
	flagged := environmentManifest(sampleCatalog(), nil)
	flagged.Commands["build"] = CommandDefinition{
		Run:   []PipelineStep{{ID: "compile", Task: "compile"}},
		Flags: map[string]FlagDefinition{EnvironmentOptionMember: {Type: "string"}},
	}
	if !hasCode(ValidateEnvironment(flagged), "invalid-value") {
		t.Error("a flag named like the settings option member is accepted")
	}
	for name, tc := range cases {
		catalog := sampleCatalog()
		if tc.mutate != nil {
			tc.mutate(catalog)
		}
		diags := ValidateEnvironment(environmentManifest(catalog, tc.inputs))
		if !hasCode(diags, tc.code) {
			t.Errorf("%s: diagnostics %v lack %s", name, diags, tc.code)
		}
	}
}

// The ports name what the key reads, and the task contract digest holds them.
func TestDeriveTaskCacheKey_NamesSettingsAndRegistries(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "the-environment-catalog-requires-rung-40", "the-contract-digest-holds-the-ports")
	key := DeriveTaskCacheKey(map[string]TaskInputPort{
		"TOOLFLAGS": {From: TaskInputFromSetting},
		"GOFLAGS":   {From: TaskInputFromSetting},
		"registry":  {From: TaskInputFromRegistries, Ecosystem: "go"},
		"mirror":    {From: TaskInputFromRegistries, Ecosystem: "go"},
		"npm":       {From: TaskInputFromRegistries, Ecosystem: "npm"},
	})
	if strings.Join(key.Settings, ",") != "GOFLAGS,TOOLFLAGS" {
		t.Errorf("Settings = %v", key.Settings)
	}
	if strings.Join(key.Registries, ",") != "go,npm" {
		t.Errorf("Registries = %v", key.Registries)
	}
	plain := TaskDefinition{Kind: "command", Command: "x", Inputs: map[string]TaskInputPort{"r": {From: TaskInputFromRegistries, Ecosystem: "go"}}}
	other := TaskDefinition{Kind: "command", Command: "x", Inputs: map[string]TaskInputPort{"r": {From: TaskInputFromRegistries, Ecosystem: "npm"}}}
	if TaskContractDigest(plain) == TaskContractDigest(other) {
		t.Error("the task contract digest does not hold the ecosystem a registries port reads")
	}
}

// The catalog digest moves with every member and is empty without one.
func TestEnvironmentCatalogDigest(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "the-environment-catalog-requires-rung-40", "the-contract-digest-holds-the-ports")
	if EnvironmentCatalogDigest(nil) != "" {
		t.Fatal("a manifest without a catalog has a catalog digest")
	}
	base := EnvironmentCatalogDigest(sampleCatalog())
	if base != EnvironmentCatalogDigest(sampleCatalog()) {
		t.Fatal("the catalog digest is not stable")
	}
	changed := sampleCatalog()
	changed.Fixed["TOOL_NO_USER_CONFIG"] = "0"
	if EnvironmentCatalogDigest(changed) == base {
		t.Error("a fixed value change keeps the catalog digest")
	}
}

func TestEnvironmentCatalog_ClassesNamesAndPatterns(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "the-environment-catalog-requires-rung-40", "each-name-has-one-class")
	c := sampleCatalog()
	if v, ok := c.Class("TOOL_REGISTRY_MAIN_TOKEN"); !ok || v.Class != EnvironmentClassCredential {
		t.Errorf("pattern class = %+v, %v", v, ok)
	}
	c.Fixed = nil
	c.Variables["TOOL_*"] = EnvironmentVariable{Class: EnvironmentClassMachine}
	c.Variables["TOOL_MIRROR__*"] = EnvironmentVariable{Class: EnvironmentClassSource, Evidence: "the lock verifies"}
	if diags := validateCatalog(c); len(diags) > 0 {
		t.Fatalf("nested patterns: %v", diags)
	}
	for name, want := range map[string]string{
		"TOOL_PROXY":                EnvironmentClassSource,
		"TOOL_MIRROR__EXAMPLE__ORG": EnvironmentClassSource,
		"TOOL_OTHER":                EnvironmentClassMachine,
		"TOOL_REGISTRY_MAIN_TOKEN":  EnvironmentClassCredential,
	} {
		if v, _ := c.Class(name); v.Class != want {
			t.Errorf("Class(%s) = %s, want %s: an exact name, then the most specific pattern", name, v.Class, want)
		}
	}
	if _, ok := c.Class("UNRELATED"); ok {
		t.Error("an uncataloged name has a class")
	}
	if !c.ConfigurableSetting("TOOLFLAGS") || c.ConfigurableSetting("TOOL_OPTIONS") || c.ConfigurableSetting("LIB_PATH") {
		t.Error("ConfigurableSetting accepts only a setting with no native file")
	}
	var nilCatalog *EnvironmentCatalog
	if _, ok := nilCatalog.Class("X"); ok || nilCatalog.ConfigurableSetting("X") {
		t.Error("a nil catalog classes a name")
	}
}
