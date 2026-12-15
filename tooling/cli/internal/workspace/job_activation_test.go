package workspace

import (
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
)

// A workspace-once command may be planned whatever the project; any other one
// only in a project that uses its extension and holds one of its activation
// files.
func TestMayPlanJob(t *testing.T) {
	found := func([]string) bool { return true }
	missing := func([]string) bool { return false }
	user := &workspacemodel.Project{ID: "/libs/app", Name: "app", Extensions: []string{"/go/extension"}}
	other := &workspacemodel.Project{ID: "/libs/pub", Name: "pub"}
	command := &extensionmodel.JobDefinition{Name: "build", ExtensionName: "@test/go", ExtensionPath: "go/extension", ActivationFiles: []string{"go.mod"}}
	once := &extensionmodel.JobDefinition{Name: "validate-workspace", ExtensionName: "@test/go", Activation: workspaceOnceActivation, ActivationFiles: []string{"go.mod"}}
	bare := &extensionmodel.JobDefinition{Name: "lint", ExtensionName: "@test/go"}
	for _, tc := range []struct {
		name     string
		project  *workspacemodel.Project
		job      *extensionmodel.JobDefinition
		hasFiles func([]string) bool
		want     bool
	}{
		{"a user that holds an activation file", user, command, found, true},
		{"a user without an activation file", user, command, missing, false},
		{"a project that does not use the extension", other, command, found, false},
		{"a workspace-once command", other, once, missing, true},
		{"a command without activation files, by extension name", &workspacemodel.Project{ID: "/a", Extensions: []string{"@test/go"}}, bare, missing, true},
		{"a command without activation files, unused", other, bare, found, false},
	} {
		if got := mayPlanJob(tc.project, tc.job, tc.hasFiles); got != tc.want {
			t.Errorf("%s: mayPlanJob = %v, want %v", tc.name, got, tc.want)
		}
	}
}
