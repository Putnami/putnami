package engine

import (
	"reflect"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extensionproto "go.putnami.dev/protocol/extension"
)

// TestPlannedDriftPolicyInputs pins what a run hands the scheduler's local
// drift policy: the contracts its planned generated clients read, and whether
// it plans a task with side effects, which keeps every drift failure.
func TestPlannedDriftPolicyInputs(t *testing.T) {
	provider := &jobmodel.ScheduledJob{
		Project: &workspacemodel.Project{ID: "/api", Name: "api"},
		JobDef:  &extensionmodel.JobDefinition{Name: "build"},
	}
	client := &jobmodel.ScheduledJob{
		Project: &workspacemodel.Project{ID: "/client", Name: "client", GeneratedClient: &workspacemodel.GeneratedClientBinding{
			ServiceID: "items", ContractPath: "api/schema/openapi.json",
		}},
		JobDef: &extensionmodel.JobDefinition{Name: "client-generate"},
	}
	unresolved := &jobmodel.ScheduledJob{
		Project: &workspacemodel.Project{ID: "/other", Name: "other", GeneratedClient: &workspacemodel.GeneratedClientBinding{ServiceID: "missing"}},
		JobDef:  &extensionmodel.JobDefinition{Name: "client-generate"},
	}
	plan := []*jobmodel.ScheduledJob{provider, client, unresolved, nil}
	if got, want := plannedClientContracts(plan), map[string]bool{"api/schema/openapi.json": true}; !reflect.DeepEqual(got, want) {
		t.Fatalf("plannedClientContracts = %v, want %v", got, want)
	}
	if plannedClientContracts([]*jobmodel.ScheduledJob{provider})["api/schema/openapi.json"] {
		t.Fatal("a contract no planned client reads was kept failing")
	}

	if plansEffects(plan) {
		t.Fatal("a build plan counted as one with side effects")
	}
	publish := &jobmodel.ScheduledJob{
		Project: &workspacemodel.Project{ID: "/api", Name: "api"},
		JobDef: &extensionmodel.JobDefinition{Name: "publish", Traits: extensionmodel.CommandTraits{
			SideEffects: extensionproto.SideEffectsRegistry,
		}},
	}
	if !plansEffects(append(plan, publish)) {
		t.Fatal("a publish plan did not keep its drift failures")
	}
}
