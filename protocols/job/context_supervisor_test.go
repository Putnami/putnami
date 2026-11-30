package job

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
)

// The launch of a verb's supervisor names the verb and its three sets, and a
// generated client among workspaceProjects names the provider it is bound to.
func TestV2SupervisorLaunchCarriesItsSetsAndBoundProviders(t *testing.T) {
	spectest.Proves(t, "job/execution-context", "a-supervisor-launch-names-what-it-supervises", "the-supervisor-sets-are-read-as-written")
	t.Parallel()
	ctx, diags := ParseAndValidate(readFixture(t, "fixtures", "v2", "valid", "supervisor.json"))
	if diag.HasErrors(diags) {
		t.Fatalf("valid fixture rejected: %v", diags)
	}
	if ctx.Supervisor == nil || ctx.Supervisor.Verb != "serve" {
		t.Fatalf("supervisor = %+v, want the serve verb", ctx.Supervisor)
	}
	for _, set := range []struct {
		name      string
		got, want []string
	}{
		{"serveable", ctx.Supervisor.Serveable, []string{"/apps/api", "/apps/web", "/tools/debug"}},
		{"selected", ctx.Supervisor.Selected, []string{"/apps/web", "/clients/api"}},
		{"excluded", ctx.Supervisor.Excluded, []string{"/tools/debug"}},
	} {
		if !slices.Equal(set.got, set.want) {
			t.Errorf("supervisor.%s = %q, want %q", set.name, set.got, set.want)
		}
	}
	for i, want := range []string{"", "", "/apps/api", ""} {
		if got := ctx.WorkspaceProjects[i].BoundProvider; got != want {
			t.Errorf("workspaceProjects[%d].boundProvider = %q, want %q", i, got, want)
		}
	}
}

// Empty sets are answers and encode as arrays; an absent supervisor and an
// absent bound provider are omitted.
func TestV2SupervisorEncoding(t *testing.T) {
	spectest.Proves(t, "job/execution-context", "a-supervisor-launch-names-what-it-supervises", "only-a-supervisor-launch-carries-the-member")
	t.Parallel()
	encoded, err := json.Marshal(Supervisor{Verb: "serve", Serveable: []string{}, Selected: []string{}, Excluded: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"verb":"serve","serveable":[],"selected":[],"excluded":[]}`; string(encoded) != want {
		t.Errorf("encoded supervisor = %s, want %s", encoded, want)
	}
	encoded, err = json.Marshal(Context{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "supervisor") {
		t.Errorf("encoded context = %s, want supervisor omitted when absent", encoded)
	}
	encoded, err = json.Marshal(ProjectRef{Name: "a", Path: "a", FullPath: "/ws/a"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "boundProvider") {
		t.Errorf("encoded reference = %s, want boundProvider omitted when empty", encoded)
	}
}
