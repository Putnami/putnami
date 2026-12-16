package cachekey

import (
	"errors"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
)

// The run-level check names each invalid environment option once, with the
// configuration that holds it and, for the workspace's, every project whose
// tasks read it, cached or not; each such task's key fails with the same
// error, ErrEnvironmentConfiguration.
func TestEnvironmentConfigurationErrors_ARunNamesEachOptionOnceWithItsProjects(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "an-unconfigurable-option-stops-the-run", "a-run-names-each-unconfigurable-option-once-with-its-projects")
	f := newEnvironmentFixture(t)
	second := &workspacemodel.Project{ID: "/web", Name: "web", Path: "web", Config: &wsproto.ProjectConfig{}}
	f.ws = testWorkspace(f.ws.Root, f.project, second)
	f.ws.Config = &wsproto.Config{Options: map[string]extensionmodel.ParamMap{}}
	reader, other := f.readerAndOther()
	uncached := f.job("serve", nil)
	uncached.JobDef.Cache = false
	inWeb := f.job("compile", nil)
	webProject := *second
	inWeb.Project = &webProject
	planned := []*jobmodel.ScheduledJob{reader, other, uncached, inWeb}

	if got := EnvironmentConfigurationErrors(f.ws, planned); len(got) != 0 {
		t.Fatalf("a valid configuration was refused: %q", got)
	}

	f.setSetting(f.ws.Config.Options, "OTHERFLAGS", "x")
	got := EnvironmentConfigurationErrors(f.ws, planned)
	if len(got) != 1 {
		t.Fatalf("errors = %q, want one line for the option", got)
	}
	for _, want := range []string{`options["@sample/tool"].environment names OTHERFLAGS`, "(in putnami.workspace.json or ~/.putnami/config.json)", "read by projects proj, web"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("the line %q does not name %q", got[0], want)
		}
	}
	if _, err := ConfiguredSettings(f.ws, uncached); !errors.Is(err, ErrEnvironmentConfiguration) {
		t.Errorf("the error %v of an uncached task does not wrap ErrEnvironmentConfiguration", err)
	}

	// A project's own invalid option names that project, and holds no list.
	delete(f.ws.Config.Options, f.extension.Name)
	webProject.Config = &wsproto.ProjectConfig{Options: map[string]extensionmodel.ParamMap{}}
	f.setSetting(webProject.Config.Options, "TOOLFLAGS", "")
	webProject.Config.Options[f.extension.Name][environmentOptionKey].(extensionmodel.ParamMap)["TOOLFLAGS"] = 3
	got = EnvironmentConfigurationErrors(f.ws, planned)
	if len(got) != 1 || !strings.Contains(got[0], `options["@sample/tool"].environment.TOOLFLAGS must be a string (in the configuration of project web)`) || strings.Contains(got[0], "read by") {
		t.Errorf("errors = %q, want the project's option in its configuration", got)
	}
	message := EnvironmentConfigurationMessage(got)
	if !strings.HasPrefix(message, "the workspace configuration holds environment options no task can run with:\n  ") {
		t.Errorf("message = %q", message)
	}
}

// A list of more than maxNamedProjects projects names that many and counts
// the rest.
func TestProjectList_NamesTenAndCountsTheRest(t *testing.T) {
	if got := projectList([]string{"l", "k", "j", "i", "h", "g", "f", "e", "d", "c", "b", "a"}); got != "projects a, b, c, d, e, f, g, h, i, j and 2 more" {
		t.Errorf("projectList = %q", got)
	}
	if got := projectList([]string{"a"}); got != "project a" {
		t.Errorf("projectList = %q", got)
	}
}

// An extension that catalogs no setting may name a command flag
// `environment`: a member that is no object is then that flag's value, and
// the run neither stops nor fails a key on it. An object member still names
// settings, which such an extension does not let the workspace configure.
func TestEnvironmentConfigurationErrors_AFlagValueIsNotASettingsTable(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "an-unconfigurable-option-stops-the-run", "an-environment-flag-value-is-not-a-settings-table")
	f := newEnvironmentFixture(t)
	f.extension.Environment = &extensionproto.EnvironmentCatalog{}
	_, other := f.readerAndOther()
	f.ws.Config.Options[f.extension.Name] = extensionmodel.ParamMap{environmentOptionKey: "staging"}
	if got := EnvironmentConfigurationErrors(f.ws, []*jobmodel.ScheduledJob{other}); len(got) != 0 {
		t.Errorf("a flag value stopped the run: %q", got)
	}
	f.extension.Environment = nil
	if got := EnvironmentConfigurationErrors(f.ws, []*jobmodel.ScheduledJob{other}); len(got) != 0 {
		t.Errorf("a flag value of an extension without a catalog stopped the run: %q", got)
	}
	f.setSetting(f.ws.Config.Options, "TOOLFLAGS", "x")
	if got := EnvironmentConfigurationErrors(f.ws, []*jobmodel.ScheduledJob{other}); len(got) != 1 {
		t.Errorf("a settings table for an extension without settings: %q, want one line", got)
	}
	// An extension that catalogs settings reads the member as their table.
	g := newEnvironmentFixture(t)
	_, other = g.readerAndOther()
	g.ws.Config.Options[g.extension.Name] = extensionmodel.ParamMap{environmentOptionKey: "staging"}
	if got := EnvironmentConfigurationErrors(g.ws, []*jobmodel.ScheduledJob{other}); len(got) != 1 || !strings.Contains(got[0], "must be an object") {
		t.Errorf("a string member of a catalog with settings: %q, want one line", got)
	}
}
