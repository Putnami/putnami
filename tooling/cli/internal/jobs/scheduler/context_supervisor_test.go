package scheduler

import (
	"encoding/json"
	"slices"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
	protocoljob "go.putnami.dev/protocol/job"
	wsproto "go.putnami.dev/protocol/workspace"
)

// A supervisor's launch carries the sets it was handed, and every
// workspaceProjects entry of a generated client names the provider the
// contract edge binds it to; a planned job carries no supervisor member.
func TestBuildJobContext_SupervisorLaunchAndBoundProviders(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "job/execution-context", "a-supervisor-launch-names-what-it-supervises", "the-cli-writes-the-supervisor-sets")
	provider := &workspacemodel.Project{ID: "/apps/api", Name: "api", Path: "apps/api", Config: &wsproto.ProjectConfig{Name: "api"},
		ContractServiceID: "api"}
	// A client generated from its own contract binds to nothing: the graph
	// never binds a client to itself.
	self := &workspacemodel.Project{ID: "/apps/self", Name: "self", Path: "apps/self", ContractServiceID: "self",
		Config:          &wsproto.ProjectConfig{Name: "self", GeneratedFrom: &wsproto.GeneratedFrom{Service: "self", Language: "ts"}},
		GeneratedClient: &workspacemodel.GeneratedClientBinding{ServiceID: "self", Language: "ts", ProviderID: "/apps/self"}}
	bound := &workspacemodel.Project{ID: "/clients/api", Name: "api-client", Path: "clients/api",
		Config:          &wsproto.ProjectConfig{Name: "api-client", GeneratedFrom: &wsproto.GeneratedFrom{Service: "api", Language: "ts"}},
		GeneratedClient: &workspacemodel.GeneratedClientBinding{ServiceID: "api", Language: "ts", ProviderID: "/apps/api"}}
	unbound := &workspacemodel.Project{ID: "/clients/billing", Name: "billing-client", Path: "clients/billing",
		Config:          &wsproto.ProjectConfig{Name: "billing-client", GeneratedFrom: &wsproto.GeneratedFrom{Service: "billing", Language: "ts"}},
		GeneratedClient: &workspacemodel.GeneratedClientBinding{ServiceID: "billing", Language: "ts", ContractSHA256: workspacemodel.UnresolvedContractDigest}}
	ws := workspacemodel.NewWorkspace("/workspace", &wsproto.Config{}, []*workspacemodel.Project{provider, self, bound, unbound})
	ws.Name = "ws"
	sets := &protocoljob.Supervisor{Verb: "serve", Serveable: []string{"/apps/api"}, Selected: []string{"/apps/api"}, Excluded: []string{}}
	job := &jobmodel.ScheduledJob{
		Project:    &workspacemodel.Project{ID: "ws", Name: "ws", Path: "."},
		Extension:  &extensionmodel.ExtensionDescription{Name: "@putnami/dev", Path: "/workspace/dev"},
		JobDef:     &extensionmodel.JobDefinition{Name: "serve-up", ExtensionName: "@putnami/dev"},
		Supervisor: sets,
	}
	data, err := json.Marshal(BuildJobContext(ws, job, nil, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	parsed, diags := protocoljob.ParseAndValidate(data)
	if diag.HasErrors(diags) {
		t.Fatalf("a supervisor launch violates the job protocol: %v", diags)
	}
	if parsed.Supervisor == nil || parsed.Supervisor.Verb != "serve" || !slices.Equal(parsed.Supervisor.Selected, []string{"/apps/api"}) {
		t.Fatalf("supervisor = %+v, want the sets the launch was handed", parsed.Supervisor)
	}
	providers := map[string]string{}
	for _, ref := range parsed.WorkspaceProjects {
		providers[ref.ID] = ref.BoundProvider
	}
	for id, want := range map[string]string{"/apps/api": "", "/apps/self": "", "/clients/api": "/apps/api", "/clients/billing": ""} {
		if got := providers[id]; got != want {
			t.Errorf("workspaceProjects %s boundProvider = %q, want %q", id, got, want)
		}
	}

	job.Supervisor = nil
	data, err = json.Marshal(BuildJobContext(ws, job, nil, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if parsed, _ := protocoljob.ParseAndValidate(data); parsed.Supervisor != nil {
		t.Errorf("a planned job carries supervisor = %+v", parsed.Supervisor)
	}
}

// The supervisor marker reaches only the launch that names it, last, so a
// manifest cannot restate it; every other job, such as a member's serve step
// and the application it serves, drops an inherited value.
func TestJobInvocation_SupervisorMarkerReachesOnlyTheSupervisorLaunch(t *testing.T) {
	spectest.Proves(t, "cli/supervised-serve-run", "the-bare-verb-runs-its-supervisor", "refusals-come-before-the-supervisor")
	t.Setenv(SupervisorEnv, "serve")
	ws, job := interactiveTestJob(t, "")
	job.JobDef.Env = map[string]string{SupervisorEnv: "from-the-manifest"}

	planned := buildJobInvocation(ws, job, BuildJobContext(ws, job, nil, nil, nil), nil, "")
	if got := envValues(planned.env, SupervisorEnv); len(got) != 0 {
		t.Fatalf("%s reaches a planned job: %q", SupervisorEnv, got)
	}
	launch := buildJobInvocation(ws, job, BuildJobContext(ws, job, nil, nil, nil), []string{SupervisorEnv + "=run"}, "")
	if got := envValues(launch.env, SupervisorEnv); len(got) != 1 || got[0] != "run" {
		t.Fatalf("%s values = %q, want exactly the launch's [run]", SupervisorEnv, got)
	}
}
