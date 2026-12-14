package extension

import (
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
)

// nestedProjectsManifest is a manifest whose one task reads its project
// through a port of the given source that declares nestedProjects.
func nestedProjectsManifest(from string) *Manifest {
	port := TaskInputPort{From: from, NestedProjects: true}
	if from == TaskInputFromProject || from == TaskInputFromClosure {
		port.Files = []string{"decisions:project"}
	}
	return &Manifest{
		Name:     "sample/nested-projects",
		Commands: map[string]CommandDefinition{"validate": {Run: []PipelineStep{{ID: "check", Task: "check"}}}},
		Tasks: map[string]TaskDefinition{"check": {
			Kind:    "command",
			Command: "check",
			Inputs:  map[string]TaskInputPort{"reads": port},
		}},
	}
}

// A port that reads below nested project roots raises no floor: an older
// reader stops at no nested root, which keys every file the newer one keys and
// more, so the manifest keeps the stamp its other vocabulary requires.
func TestRequiredCLIContract_ATaskThatReadsBelowNestedProjectsKeepsItsStamp(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-task-may-read-below-nested-projects",
		"a-task-that-reads-below-nested-projects-keeps-its-stamp")
	for _, from := range []string{TaskInputFromProject, TaskInputFromClosure} {
		m := nestedProjectsManifest(from)
		if got := RequiredCLIContract(m); got >= protocolcli.NestedProjectInputsContract {
			t.Fatalf("%s port: RequiredCLIContract = %d, want below %d", from, got, protocolcli.NestedProjectInputsContract)
		}
		key := DeriveTaskCacheKey(m.Tasks["check"].Inputs)
		if !key.NestedProjects {
			t.Fatalf("%s port: DeriveTaskCacheKey.NestedProjects = false, want true", from)
		}
		if diags := ValidateManifest(m); hasNestedProjectsDiagnostic(diags) {
			t.Fatalf("%s port: nestedProjects refused: %v", from, diags)
		}
	}
	if key := DeriveTaskCacheKey(map[string]TaskInputPort{"sources": {From: TaskInputFromProject, Files: []string{"**/*.go"}}}); key.NestedProjects {
		t.Fatal("DeriveTaskCacheKey.NestedProjects = true for a port that declares nothing")
	}
}

// nestedProjects names a read of project files, so a port of any other source
// that declares it is invalid, and it adds nothing to the key.
func TestValidateManifest_NestedProjectsOnAPortThatReadsNoProjectFileIsInvalid(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-task-may-read-below-nested-projects",
		"nested-projects-on-a-port-that-reads-no-project-file-is-invalid")
	for _, from := range []string{TaskInputFromWorkspace, TaskInputFromTask, TaskInputFromParams, TaskInputFromEnv, TaskInputFromRuntime} {
		m := nestedProjectsManifest(from)
		if !hasNestedProjectsDiagnostic(ValidateManifest(m)) {
			t.Errorf("%s port: nestedProjects accepted, want an invalid-value diagnostic", from)
		}
		if DeriveTaskCacheKey(m.Tasks["check"].Inputs).NestedProjects {
			t.Errorf("%s port: DeriveTaskCacheKey.NestedProjects = true", from)
		}
	}
}

func hasNestedProjectsDiagnostic(diags []diag.Diagnostic) bool {
	for _, d := range diags {
		if strings.HasSuffix(d.Field, ".nestedProjects") {
			return true
		}
	}
	return false
}
