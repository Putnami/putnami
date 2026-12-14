package planner

import (
	"slices"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
)

// ProjectsPlanning keeps the projects a step of the command is planned for
// when each is named directly: a library that cannot serve, a project that
// does not use the extension and a project that disables the job plan none,
// whatever their tags.
func TestProjectsPlanning_KeepsTheProjectsThatPlanAStep(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "job/execution-context", "a-supervisor-launch-names-what-it-supervises", "the-cli-writes-the-supervisor-sets")
	ext := &extensionmodel.ExtensionDescription{
		Name:     "@acme/dev",
		Commands: map[string]string{"serve": "serve"},
		Jobs: map[string]*extensionmodel.JobDefinition{
			"serve": {Name: "serve", ExtensionName: "@acme/dev", Traits: extensionmodel.CommandTraits{RequiresRunnable: true}},
		},
	}
	project := func(id, kind string, tags []string, config *wsproto.ProjectConfig, extensions ...string) *workspacemodel.Project {
		return &workspacemodel.Project{ID: id, Name: id[1:], Path: id[1:], Type: kind, Tags: tags, Config: config, Extensions: extensions}
	}
	app := project("/app", "application", []string{"e2e"}, nil, "@acme/dev")
	lib := project("/lib", "library", nil, nil, "@acme/dev")
	other := project("/other", "application", nil, nil)
	disabled := project("/disabled", "application", nil,
		&wsproto.ProjectConfig{Disable: &wsproto.ProjectDisableConfig{Jobs: []string{"serve"}}}, "@acme/dev")
	ws := workspacemodel.NewWorkspace(t.TempDir(), &wsproto.Config{}, []*workspacemodel.Project{app, lib, other, disabled})

	got, err := ProjectsPlanning(ws, "serve", ws.Projects, []*extensionmodel.ExtensionDescription{ext}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(got))
	for _, p := range got {
		ids = append(ids, p.ID)
	}
	if want := []string{"/app"}; !slices.Equal(ids, want) {
		t.Fatalf("projects planning serve = %q, want %q", ids, want)
	}
	// A workspace that disables the job plans none.
	got, err = ProjectsPlanning(ws, "serve", ws.Projects, []*extensionmodel.ExtensionDescription{ext}, nil, []string{"@acme/dev:serve"}, nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("projects planning a disabled serve = %v, %v; want none", got, err)
	}
}
