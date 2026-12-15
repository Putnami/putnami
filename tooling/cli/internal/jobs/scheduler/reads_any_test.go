package scheduler

import (
	"path/filepath"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
)

// ReadsAny answers, for paths no planned task declares, what PlanKeyMovement
// answers for a planned writer of them: a key reads a file its patterns
// select, and not one they exclude or do not name.
func TestKeyInputsReadsAny(t *testing.T) {
	check := declaredJob("build~check", "check", &extensionmodel.TaskDeclaration{})
	check.JobDef.FilePatterns = []string{".gen/schema/**"}
	f := newCaptureFixture(t, check)
	project := filepath.Join(f.ws.Root, captureTestProject)
	writeFileAt(t, filepath.Join(project, ".gen", "schema", "api.json"), "{}")
	inputs := cachekey.KeyInputs{Workspace: f.ws}

	if !inputs.ReadsAny(check, []string{filepath.Join(project, ".gen", "schema", "api.json")}) {
		t.Fatal("ReadsAny = false for a file the key's patterns select")
	}
	if inputs.ReadsAny(check, []string{filepath.Join(project, ".gen", "version.json")}) {
		t.Fatal("ReadsAny = true for a file the key's patterns do not name")
	}
	if inputs.ReadsAny(check, nil) || (cachekey.KeyInputs{}).ReadsAny(check, []string{project}) {
		t.Fatal("ReadsAny = true for no path or no workspace")
	}
}
