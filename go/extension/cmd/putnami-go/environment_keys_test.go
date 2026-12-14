package main

import (
	"encoding/json"
	"slices"
	"testing"

	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
)

// goToolTasks are the tasks that run the go command, golangci-lint or
// staticcheck, and so read the Go settings.
var goToolTasks = []string{
	"build-compile", "build-cross-compile", "build-describe", "build-tidy", "build-tidy-check",
	"lint-golangci-fix", "lint-golangci-readonly", "lint-staticcheck",
	"package-archives", "package-docker", "package-go",
	"test-exec", "test-identity-exec", "test-race-exec",
}

// goTestRunTasks are the tasks whose test processes read GORACE and
// GOTRACEBACK.
var goTestRunTasks = []string{"test-exec", "test-race-exec"}

// tasksKeyedBy returns the sorted tasks whose cache key reads what has
// reports.
func tasksKeyedBy(m *proto.Manifest, has func(proto.TaskCacheKey) bool) []string {
	var names []string
	for _, name := range sortedTaskNames(m) {
		if has(proto.DeriveTaskCacheKey(m.Tasks[name].Inputs)) {
			names = append(names, name)
		}
	}
	return names
}

func TestEachGoSettingReKeysExactlyTheGoTasks(t *testing.T) {
	spectest.Proves(t, "go/go-environment", "settings-re-key-the-go-tasks", "each-setting-re-keys-exactly-the-go-tasks")
	m := loadExtensionManifest(t)
	var configurable []string
	for _, entry := range goEnvironmentInventory {
		if entry.class == classSetting && entry.file == "" {
			configurable = append(configurable, entry.name)
		}
	}
	if len(configurable) != 40 {
		t.Fatalf("the inventory has %d settings without a native file, want 40", len(configurable))
	}
	for _, name := range configurable {
		want := goToolTasks
		if name == "GORACE" || name == "GOTRACEBACK" {
			want = goTestRunTasks
		}
		got := tasksKeyedBy(m, func(key proto.TaskCacheKey) bool { return slices.Contains(key.Settings, name) })
		if !slices.Equal(got, want) {
			t.Errorf("tasks keyed by %s = %v, want %v", name, got, want)
		}
	}
	// GOFLAGS is a setting: a changed value re-keys the tasks that run go, and
	// an unchanged one keeps their keys.
	spectest.Proves(t, "go/go-project-toolchain", goEnvironmentKeyRequirement, "a-changed-goflags-rebuilds-and-an-unchanged-one-restores")
}

// goEnvironmentKeyRequirement is the requirement whose checks pin the Go
// environment a key reads.
const goEnvironmentKeyRequirement = "task-inputs"

func TestARegistryChangeReKeysBuildTidyOnly(t *testing.T) {
	spectest.Proves(t, "go/go-environment", "registries-key-the-tidy", "a-registry-change-re-keys-build-tidy-only")
	m := loadExtensionManifest(t)
	got := tasksKeyedBy(m, func(key proto.TaskCacheKey) bool { return slices.Contains(key.Registries, "go") })
	if !slices.Equal(got, []string{"build-tidy"}) {
		t.Fatalf("tasks keyed by registries.go = %v, want [build-tidy]: go.sum verifies what the others download", got)
	}
	var schema struct {
		Properties map[string]struct {
			Type  string `json:"type"`
			Items *struct {
				Type string `json:"type"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(m.Ecosystems[0].Registries, &schema); err != nil {
		t.Fatalf("registries schema: %v", err)
	}
	if p := schema.Properties["private"]; p.Type != "array" || p.Items == nil || p.Items.Type != "string" {
		t.Errorf("registries.go.private = %+v, want an array of module path patterns", p)
	}
	if p := schema.Properties["sumdb"]; p.Type != "string" {
		t.Errorf("registries.go.sumdb = %+v, want a string", p)
	}
}

func TestTheDescribeKeysTheEnvironmentItsBinaryReads(t *testing.T) {
	spectest.Proves(t, "go/go-environment", "describe-reads-its-declared-environment", "app-env-re-keys-build-describe")
	m := loadExtensionManifest(t)
	key := proto.DeriveTaskCacheKey(m.Tasks["build-describe"].Inputs)
	for _, name := range []string{"APP_ENV", "CONFIG_DATA", "K_SERVICE"} {
		if !slices.Contains(key.Env, name) {
			t.Errorf("build-describe env inputs = %v, missing %s", key.Env, name)
		}
	}
	for _, file := range []string{"conf/.env.yaml", "conf/.env.*.yaml"} {
		if !slices.Contains(key.ClosureFiles, file) {
			t.Errorf("build-describe closure files = %v, missing %s", key.ClosureFiles, file)
		}
	}
	merge := proto.DeriveTaskCacheKey(m.Tasks["config-merge-exec"].Inputs)
	for _, name := range merge.Env {
		if !slices.Contains(key.Env, name) {
			t.Errorf("config-merge-exec reads %s, which build-describe does not key", name)
		}
	}
}

func TestTheTestDatabaseModeKeysTheTestRuns(t *testing.T) {
	spectest.Proves(t, "go/go-environment", "test-database-mode-is-a-parameter", "ci-does-not-change-the-test-binding")
	m := loadExtensionManifest(t)
	for _, name := range []string{"test-env-up", "test-exec", "test-race-exec"} {
		key := proto.DeriveTaskCacheKey(m.Tasks[name].Inputs)
		for _, param := range []string{"infra", "require-test-db"} {
			if !slices.Contains(key.Params, param) {
				t.Errorf("%s params = %v, missing %s: the test database mode keys it", name, key.Params, param)
			}
		}
		if slices.Contains(key.Env, "CI") {
			t.Errorf("%s keys CI; the test database mode is the infra parameter", name)
		}
	}
}
