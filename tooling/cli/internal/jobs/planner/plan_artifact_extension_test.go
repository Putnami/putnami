package planner

import (
	"slices"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/protocol/features/spectest"
)

// otherTscExtension runs a test command whose tsc step has the id the
// artifact extension's ^tsc binding names, and declares no artifact.
func otherTscExtension() *extensionmodel.ExtensionDescription {
	return extensionmodel.Resolve(&extensionmodel.Manifest{
		Name:    "@test/other",
		Version: "1.0.0",
		Commands: map[string]extensionmodel.CommandDefinition{
			"test": {Run: []extensionmodel.PipelineStep{{ID: "tsc", Task: "check"}}},
		},
		Tasks: map[string]extensionmodel.TaskDefinition{
			"check": {Kind: "command", Command: "check"},
		},
	}, "/other")
}

// A ^step binding names a step of the manifest that declares it: a direct
// dependency whose step of that id another extension runs is no producer of
// the artifact, and plans no failure for a declaration it never made.
func TestPlan_AnUpstreamProducerIsAStepOfTheConsumersExtension(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "session-written-input-keys", "an-artifact-binding-plans-its-producers")
	projects := []*workspacemodel.Project{
		{ID: "/app", Name: "app", Path: "app", Extensions: []string{"@test/ts"}, Dependencies: []string{"/lib", "/direct"}},
		{ID: "/lib", Name: "lib", Path: "lib", Extensions: []string{"@test/ts"}},
		{ID: "/direct", Name: "direct", Path: "direct", Extensions: []string{"@test/other"}},
	}
	ws := workspacemodel.NewWorkspace("", nil, projects)
	ws.Name = "artifact-extensions"
	planned, err := Plan(ws, []string{"test"}, []*workspacemodel.Project{ws.ProjectByID("/app")},
		[]*extensionmodel.ExtensionDescription{artifactExtension(t, nil), otherTscExtension()}, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	test := scheduledJobByKey(planned, "/app:test~test")
	if test == nil {
		t.Fatalf("planned = %v, want /app:test~test", jobKeys(planned))
	}
	var outDir *jobmodel.ArtifactInput
	for i := range test.ArtifactInputs {
		if test.ArtifactInputs[i].Port == "outDir" {
			outDir = &test.ArtifactInputs[i]
		}
	}
	want := []jobmodel.ArtifactProducer{{Key: "/lib:test~tsc", Project: "/lib"}}
	if outDir == nil || !slices.Equal(outDir.Producers, want) {
		t.Fatalf("outDir input = %+v, want the producer %v alone", outDir, want)
	}
	if direct := scheduledJobByKey(planned, "/direct:test~tsc"); direct != nil && len(direct.ArtifactOutputs) != 0 {
		t.Fatalf("another extension's step publishes %v", direct.ArtifactOutputs)
	}
}
