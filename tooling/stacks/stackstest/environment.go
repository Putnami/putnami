package stackstest

import (
	"os"
	"reflect"
	"slices"
	"sort"
	"testing"

	proto "go.putnami.dev/protocol/extension"
)

// Inventory is what a stack extension's tools read of the environment: the
// catalog its manifest declares, and the names the manifest leaves out.
type Inventory struct {
	// Catalog is the manifest's environment member, exactly.
	Catalog proto.EnvironmentCatalog
	// SetByExtension are the names the extension sets on its steps itself.
	// They are not cataloged and not fixed.
	SetByExtension []string
	// NotCataloged are names the tools read that the catalog leaves out on
	// purpose, so no cached task receives them.
	NotCataloged []string
}

// ReadManifest decodes the extension manifest at path.
func ReadManifest(t testing.TB, path string) *proto.Manifest {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // the extension's own committed manifest
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	m, diags := proto.ParseManifest(data)
	if len(diags) > 0 {
		t.Fatalf("%s does not parse: %v", path, diags)
	}
	return m
}

// CheckInventory fails on any difference between the catalog of the
// manifest at path and want, and on a name want leaves out that the catalog
// classes or fixes.
func CheckInventory(t testing.TB, path string, want Inventory) {
	t.Helper()
	m := ReadManifest(t, path)
	if m.Environment == nil {
		t.Fatalf("%s declares no environment catalog", path)
	}
	got := *m.Environment
	for _, name := range union(keys(got.Variables), keys(want.Catalog.Variables)) {
		if g, w := got.Variables[name], want.Catalog.Variables[name]; g != w {
			t.Errorf("variable %s = %+v, want %+v", name, g, w)
		}
	}
	if !reflect.DeepEqual(got.MachineFiles, want.Catalog.MachineFiles) {
		t.Errorf("machineFiles = %+v, want %+v", got.MachineFiles, want.Catalog.MachineFiles)
	}
	if !equalMaps(got.Fixed, want.Catalog.Fixed) {
		t.Errorf("fixed = %v, want %v", got.Fixed, want.Catalog.Fixed)
	}
	if !slices.Equal(got.PathTools, want.Catalog.PathTools) {
		t.Errorf("pathTools = %v, want %v", got.PathTools, want.Catalog.PathTools)
	}
	if !equalMaps(got.CredentialLocations, want.Catalog.CredentialLocations) {
		t.Errorf("credentialLocations = %v, want %v", got.CredentialLocations, want.Catalog.CredentialLocations)
	}
	if !reflect.DeepEqual(nilIfEmpty(got.Sources), nilIfEmpty(want.Catalog.Sources)) {
		t.Errorf("sources = %+v, want %+v", got.Sources, want.Catalog.Sources)
	}
	for _, name := range append(slices.Clone(want.SetByExtension), want.NotCataloged...) {
		if variable, ok := got.Class(name); ok {
			t.Errorf("%s is left out of the catalog, but the catalog classes it %s", name, variable.Class)
		}
		if _, ok := got.Fixed[name]; ok {
			t.Errorf("%s is left out of the catalog, but the catalog fixes it", name)
		}
	}
}

// SettingTasks returns, for each setting a task of the manifest at path
// reads, the sorted tasks whose cache key holds it.
func SettingTasks(t testing.TB, path string) map[string][]string {
	t.Helper()
	m := ReadManifest(t, path)
	out := map[string][]string{}
	for name, task := range m.Tasks {
		for _, setting := range proto.DeriveTaskCacheKey(task.Inputs).Settings {
			out[setting] = append(out[setting], name)
		}
	}
	for setting := range out {
		sort.Strings(out[setting])
	}
	return out
}

// TasksReading returns the sorted cached tasks of the manifest at path whose
// project or workspace inputs list file.
func TasksReading(t testing.TB, path, file string) []string {
	t.Helper()
	m := ReadManifest(t, path)
	var out []string
	for name, task := range m.Tasks {
		key := proto.DeriveTaskCacheKey(task.Inputs)
		if slices.Contains(key.Files, file) || slices.Contains(key.WorkspaceFiles, file) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, s := range b {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func equalMaps(a, b map[string]string) bool {
	return len(a) == len(b) && (len(a) == 0 || reflect.DeepEqual(a, b))
}

func nilIfEmpty(m map[string]proto.EnvironmentSource) map[string]proto.EnvironmentSource {
	if len(m) == 0 {
		return nil
	}
	return m
}

// CheckRefusal holds the classes the CLI's refusal of an inherited value
// reads: setting is a setting, written in file (its native file) or, when
// file is empty, in the extension's option environment; each machine name is
// a machine value, which is never refused.
func CheckRefusal(t testing.TB, catalog *proto.EnvironmentCatalog, setting, file string, machine ...string) {
	t.Helper()
	variable, ok := catalog.Class(setting)
	if !ok || variable.Class != proto.EnvironmentClassSetting || variable.File != file {
		t.Errorf("%s = %+v, want a setting written in %q", setting, variable, file)
	}
	if file != "" && variable.Entry == "" {
		t.Errorf("%s names no entry of %s for the refusal to name", setting, file)
	}
	if file == "" && !catalog.ConfigurableSetting(setting) {
		t.Errorf("%s is not configurable in the option environment", setting)
	}
	for _, name := range machine {
		if variable, ok := catalog.Class(name); !ok || variable.Class != proto.EnvironmentClassMachine {
			t.Errorf("%s = %+v, want a machine value, which is never refused", name, variable)
		}
	}
}
