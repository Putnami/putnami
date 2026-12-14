package sdd

import (
	"slices"
	"testing"

	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
)

// gitConfigCredentials are the parts of a git configuration file left out of
// its digest: credential helpers, extra HTTP headers and URL rewrites, any
// of which may hold a token.
var gitConfigCredentials = []proto.MachineFileExclude{{
	Kind:  proto.MachineFileExcludeINI,
	Match: []string{"credential", "credential.*", "http.extraheader", "http.*.extraheader", "url.*"},
}}

// environmentCatalog is what the validators read beyond the machine base and
// the variables Putnami owns: git, found on PATH, reads the user's and the
// system's configuration and the user's exclude file, which changes what
// `ls-files --exclude-standard` lists; on darwin, DEVELOPER_DIR selects the
// developer tools' git.
func environmentCatalog() *proto.EnvironmentCatalog {
	return &proto.EnvironmentCatalog{
		Variables: map[string]proto.EnvironmentVariable{
			"DEVELOPER_DIR": {Class: proto.EnvironmentClassMachine},
		},
		MachineFiles: []proto.MachineFile{
			{Path: "{home}/.gitconfig", Exclude: gitConfigCredentials},
			{Path: "{xdgConfig}/git/config", Exclude: gitConfigCredentials},
			{Path: "/etc/gitconfig", Exclude: gitConfigCredentials},
			{Path: "{xdgConfig}/git/ignore"},
		},
		PathTools: []string{"git"},
	}
}

// TestManifestCatalogsTheEnvironmentItsValidatorsRead holds the committed
// catalog: it validates, raises the manifest to the environment contract,
// and names git's configuration as machine files whose credentials stay out
// of the key.
func TestManifestCatalogsTheEnvironmentItsValidatorsRead(t *testing.T) {
	spectest.Proves(t, "tooling/sdd-task-environment", "the-manifest-classes-what-its-cached-tasks-read", "the-catalog-validates-at-contract-40")
	spectest.Proves(t, "tooling/sdd-task-environment", "the-manifest-classes-what-its-cached-tasks-read", "git-configuration-is-a-machine-file-without-credentials")

	m := committedManifest(t)
	if m.Environment == nil {
		t.Fatal("the manifest declares no environment catalog")
	}
	if diags := proto.ValidateEnvironment(m); len(diags) > 0 {
		t.Fatalf("environment catalog: %v", diags)
	}
	if m.CLIContract < proto.RequiredCLIContract(m) || !proto.DeclaresEnvironment(m) {
		t.Fatalf("cliContract = %d, want the environment contract %d", m.CLIContract, proto.RequiredCLIContract(m))
	}
	if variable, ok := m.Environment.Class("DEVELOPER_DIR"); !ok || variable.Class != proto.EnvironmentClassMachine {
		t.Fatalf("DEVELOPER_DIR = %+v, want machine", variable)
	}
	if !slices.Equal(m.Environment.PathTools, []string{"git"}) {
		t.Fatalf("pathTools = %v, want [git]", m.Environment.PathTools)
	}
	paths := map[string]proto.MachineFile{}
	for _, file := range m.Environment.MachineFiles {
		paths[file.Path] = file
	}
	for _, config := range []string{"{home}/.gitconfig", "{xdgConfig}/git/config", "/etc/gitconfig"} {
		file, ok := paths[config]
		if !ok {
			t.Fatalf("machine files %v do not name %s", m.Environment.MachineFiles, config)
		}
		if len(file.Exclude) != 1 || file.Exclude[0].Kind != proto.MachineFileExcludeINI ||
			!slices.Contains(file.Exclude[0].Match, "credential.*") || !slices.Contains(file.Exclude[0].Match, "http.*.extraheader") {
			t.Fatalf("%s excludes %+v, want its credential sections and extra headers", config, file.Exclude)
		}
	}
	if _, ok := paths["{xdgConfig}/git/ignore"]; !ok {
		t.Fatal("machine files do not name the default core.excludesFile")
	}
}
