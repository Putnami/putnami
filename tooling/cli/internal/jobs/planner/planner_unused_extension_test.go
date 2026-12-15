package planner

import (
	"reflect"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
)

// UnusedExtensions names only the projects that use no extension serving a
// command, keeps the commands in the order asked, and names nothing for a
// project another serving extension already covers, for a workspace-wide
// job, for a disabled job or extension, or for a command no extension
// declares.
func TestUnusedExtensions(t *testing.T) {
	t.Parallel()
	site := &workspacemodel.Project{ID: "/site", Name: "site", Extensions: []string{"@putnami/typescript"}}
	docs := &workspacemodel.Project{ID: "/docs", Name: "docs"}
	web := &workspacemodel.Project{ID: "/web", Name: "web", Extensions: []string{"@putnami/web"}}
	webExtension := &extensionmodel.ExtensionDescription{Name: "@putnami/web", Jobs: map[string]*extensionmodel.JobDefinition{
		"web-i18n-sync":      {Name: "web-i18n-sync", ExtensionName: "@putnami/web"},
		"web-i18n-translate": {Name: "web-i18n-translate", ExtensionName: "@putnami/web"},
	}}
	only := []*extensionmodel.ExtensionDescription{webExtension}

	got := UnusedExtensions([]string{"web-i18n-translate", "web-i18n-sync"}, []*workspacemodel.Project{site, web, docs}, only, nil, nil)
	want := []UnusedExtension{{
		Name:     "@putnami/web",
		Commands: []string{"web-i18n-translate", "web-i18n-sync"},
		Projects: []*workspacemodel.Project{site, docs},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("UnusedExtensions = %+v, want %+v", got, want)
	}

	none := map[string]struct {
		commands   []string
		projects   []*workspacemodel.Project
		extensions []*extensionmodel.ExtensionDescription
		jobs, exts []string
	}{
		"a project that uses the extension": {[]string{"web-i18n-sync"}, []*workspacemodel.Project{web}, only, nil, nil},
		"a command no extension declares":   {[]string{"build"}, []*workspacemodel.Project{site}, only, nil, nil},
		"another serving extension the project uses": {[]string{"serve"}, []*workspacemodel.Project{site}, []*extensionmodel.ExtensionDescription{
			{Name: "@putnami/typescript", Jobs: map[string]*extensionmodel.JobDefinition{"serve": {Name: "serve", ExtensionName: "@putnami/typescript"}}},
			{Name: "@putnami/go", Jobs: map[string]*extensionmodel.JobDefinition{"serve": {Name: "serve", ExtensionName: "@putnami/go"}}},
		}, nil, nil},
		"a workspace-wide job": {[]string{"web-i18n-sync"}, []*workspacemodel.Project{site}, []*extensionmodel.ExtensionDescription{
			webExtension,
			{Name: "@acme/audit", Jobs: map[string]*extensionmodel.JobDefinition{"web-i18n-sync": {Name: "web-i18n-sync", ExtensionName: "@acme/audit", Activation: "workspace"}}},
		}, nil, nil},
		"a disabled extension": {[]string{"web-i18n-sync"}, []*workspacemodel.Project{site}, only, nil, []string{"@putnami/web"}},
		"a disabled job":       {[]string{"web-i18n-sync"}, []*workspacemodel.Project{site}, only, []string{"@putnami/web:web-i18n-sync"}, nil},
	}
	for name, tc := range none {
		if got := UnusedExtensions(tc.commands, tc.projects, tc.extensions, tc.jobs, tc.exts); len(got) != 0 {
			t.Errorf("%s: UnusedExtensions = %+v, want none", name, got)
		}
	}
}
