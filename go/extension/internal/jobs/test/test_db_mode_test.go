package test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/dbtestenv"
)

// The test database mode is the infra parameter: the test process receives it
// as PUTNAMI_TEST_DB_MODE, and an inherited CI variable changes nothing of the
// environment the tests run in.
func TestBuildTestEnv_TheTestDatabaseModeIsTheInfraParameter(t *testing.T) {
	spectest.Proves(t, "go/go-environment", "test-database-mode-is-a-parameter", "ci-does-not-change-the-test-binding")
	t.Setenv(dbtestenv.EnvBindings, "")
	proj := filepath.Join(t.TempDir(), "svc")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	build := func(ci string, params pctx.Params) []string {
		t.Helper()
		t.Setenv("CI", ci)
		env, err := buildTestEnv(&pctx.Context{Params: params}, proj, false, "")
		if err != nil {
			t.Fatalf("buildTestEnv: %v", err)
		}
		return slices.DeleteFunc(env, func(entry string) bool { return entry == "CI="+ci })
	}

	if with, without := build("1", nil), build("", nil); !slices.Equal(with, without) {
		t.Errorf("CI=1 changed the test environment:\n%q\nwant\n%q", with, without)
	}
	if got := modeOf(build("", nil)); got != "auto" {
		t.Errorf("%s = %q without infra, want auto", dbtestenv.EnvTestDBMode, got)
	}

	required := build("", pctx.Params{dbtestenv.ParamInfra: json.RawMessage(`"require"`)})
	if got := modeOf(required); got != "require" {
		t.Errorf("%s = %q under infra require, want require", dbtestenv.EnvTestDBMode, got)
	}
	if vals := bindingValues(required); len(vals) != 1 || vals[0] != requiredEmptyBinding {
		t.Errorf("binding = %v under infra require without one, want %s", vals, requiredEmptyBinding)
	}
}

// modeOf returns the PUTNAMI_TEST_DB_MODE value env carries.
func modeOf(env []string) string {
	value := ""
	for _, entry := range env {
		if v, ok := strings.CutPrefix(entry, dbtestenv.EnvTestDBMode+"="); ok {
			value = v
		}
	}
	return value
}
