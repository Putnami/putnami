package main

import (
	"strings"
	"testing"

	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
)

// databasePackageGate is the substring the test environment's gate looks for in
// a project's package.json: the quoted name of the database package, which a
// dependency entry, and the package's own name, spell.
const databasePackageGate = `"@putnami/database"`

// testEnvClosureGate returns the alternative of a test-environment gate that
// reads the closure's committed infra/requirements.json, or nil.
func testEnvClosureGate(a *proto.StepActivation) *proto.StepActivation {
	if len(a.ClosureFiles) > 0 {
		return a
	}
	for i := range a.AnyOf {
		if len(a.AnyOf[i].ClosureFiles) > 0 {
			return &a.AnyOf[i]
		}
	}
	return nil
}

// gateHolds evaluates a test-environment gate for a project, as the planner
// does: the closure alternative holds when a closure member commits
// infra/requirements.json, a contains alternative when every file holds its
// substring, and anyOf when one alternative holds.
func gateHolds(t *testing.T, a proto.StepActivation, closureDeclares bool, files map[string]string) bool {
	t.Helper()
	if len(a.Files) > 0 || len(a.ChangedFiles) > 0 || len(a.ProjectTypes) > 0 {
		t.Fatalf("the test environment's gate declares a condition this check does not read: %+v", a)
	}
	if len(a.ClosureFiles) > 0 && !closureDeclares {
		return false
	}
	for path, substring := range a.Contains {
		content, ok := files[path]
		if !ok || !strings.Contains(content, substring) {
			return false
		}
	}
	if len(a.AnyOf) == 0 {
		return true
	}
	for _, alternative := range a.AnyOf {
		if gateHolds(t, alternative, closureDeclares, files) {
			return true
		}
	}
	return false
}

// testEnvSteps returns the producer and the finalizer of the test environment.
func testEnvSteps(t *testing.T) []proto.PipelineStep {
	t.Helper()
	m := loadExtensionManifest(t)
	var steps []proto.PipelineStep
	for _, step := range m.Commands["test"].Run {
		if step.Task == "test-env-up" || step.Task == "test-env-down" {
			if step.Activation == nil {
				t.Fatalf("step %q has no activation gate", step.ID)
			}
			steps = append(steps, step)
		}
	}
	if len(steps) != 2 {
		t.Fatalf("found %d test-environment steps, want the producer and its finalizer", len(steps))
	}
	return steps
}

// A first `putnami test` of a project that depends on @putnami/database has no
// committed infra/requirements.json yet: its generate step writes it in the
// same run. The gate is evaluated before generate runs, so it also holds for
// the database package dependency, and test-env provisions the database the
// suite needs in that first run.
func TestTestEnvironmentFollowsTheGeneratedDeclaration(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "test-env-follows-the-generated-declaration",
		"test-env-is-planned-for-a-project-that-depends-on-the-database-package")

	dependent := map[string]string{
		"package.json": `{"name":"api","dependencies":{"@putnami/application":"workspace:*","@putnami/database":"workspace:*"}}`,
	}
	for _, step := range testEnvSteps(t) {
		gated := false
		for _, alternative := range step.Activation.AnyOf {
			gated = gated || alternative.Contains["package.json"] == databasePackageGate
		}
		if !gated {
			t.Errorf("step %q has no alternative that reads %s in package.json", step.ID, databasePackageGate)
		}
		if !gateHolds(t, *step.Activation, false, dependent) {
			t.Errorf("step %q is not planned for a project that depends on @putnami/database before its declaration exists", step.ID)
		}
		if !gateHolds(t, *step.Activation, true, map[string]string{"package.json": `{"name":"api"}`}) {
			t.Errorf("step %q is not planned for a project whose closure commits infra/requirements.json", step.ID)
		}
	}
}

func TestTestEnvironmentStaysOutOfAProjectWithoutADatabase(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "test-env-follows-the-generated-declaration",
		"test-env-stays-out-of-a-project-without-a-database")

	for _, files := range []map[string]string{
		{"package.json": `{"name":"api","dependencies":{"@putnami/application":"workspace:*","@putnami/database-tools":"1.0.0"}}`},
		{},
	} {
		for _, step := range testEnvSteps(t) {
			if gateHolds(t, *step.Activation, false, files) {
				t.Errorf("step %q is planned for a project without a database: %v", step.ID, files)
			}
		}
	}
}
