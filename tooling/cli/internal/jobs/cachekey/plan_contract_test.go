package cachekey

import (
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
)

func contractWorkspace(t *testing.T, extensionName string) (*workspacemodel.Workspace, *workspacemodel.Project) {
	t.Helper()
	proj := &workspacemodel.Project{ID: "/app", Name: "app", Path: "packages/app", Extensions: []string{extensionName}}
	ws := workspacemodel.NewWorkspace("/ws", nil, []*workspacemodel.Project{proj})
	ws.Name = "contract-ws"
	return ws, proj
}

// TestResolveDeclaredOutput_PortRefsCompareByPort pins the unresolved half of
// the contract: an output whose path comes from a task output port is compared
// by port under the resolved root, and is never comparable to a literal path.
func TestResolveDeclaredOutput_PortRefsCompareByPort(t *testing.T) {
	t.Parallel()
	ws, proj := contractWorkspace(t, "@test/decl")
	job := &jobmodel.ScheduledJob{
		Project:   proj,
		Extension: &extensionmodel.ExtensionDescription{Name: "@test/decl"},
		JobDef:    &extensionmodel.JobDefinition{Name: "build~step"},
	}

	port, ok := resolveDeclaredOutput(job, extensionmodel.DeclaredOutput{
		Kind: extensionmodel.OutputKindDirectory, Root: extensionmodel.OutputRootProject, PathFrom: "clientDir",
	}, ws)
	if !ok {
		t.Fatal("port-backed output did not resolve")
	}
	if port.Resolved() {
		t.Errorf("port-backed ref %+v claims to be resolved", port)
	}

	samePort, _ := resolveDeclaredOutput(job, extensionmodel.DeclaredOutput{
		Kind: extensionmodel.OutputKindDirectory, Root: extensionmodel.OutputRootProject, PathFrom: "clientDir",
	}, ws)
	if !extensionmodel.OutputsOverlap(port, samePort) {
		t.Error("the same port under the same root does not overlap itself")
	}

	literal, _ := resolveDeclaredOutput(job, extensionmodel.DeclaredOutput{
		Kind: extensionmodel.OutputKindDirectory, Root: extensionmodel.OutputRootProject, Path: "clients",
	}, ws)
	if extensionmodel.OutputsOverlap(port, literal) {
		t.Error("an unresolved port was compared against a literal path")
	}

	otherPort, _ := resolveDeclaredOutput(job, extensionmodel.DeclaredOutput{
		Kind: extensionmodel.OutputKindDirectory, Root: extensionmodel.OutputRootProject, PathFrom: "docsDir",
	}, ws)
	if extensionmodel.OutputsOverlap(port, otherPort) {
		t.Error("two different ports overlap")
	}
}

// TestResolveDeclaredOutput_SkipsUnownablePaths pins that a path the contract
// cannot own (a glob, an escape) yields no ownership claim at all: guessing at
// the region such a declaration covers would be worse than saying nothing, and
// manifest validation reports the path itself.
func TestResolveDeclaredOutput_SkipsUnownablePaths(t *testing.T) {
	t.Parallel()
	ws, proj := contractWorkspace(t, "@test/decl")
	job := &jobmodel.ScheduledJob{
		Project:   proj,
		Extension: &extensionmodel.ExtensionDescription{Name: "@test/decl"},
		JobDef:    &extensionmodel.JobDefinition{Name: "build~step"},
	}
	for _, path := range []string{"dist/**/*.js", "../outside", "."} {
		if _, ok := resolveDeclaredOutput(job, extensionmodel.DeclaredOutput{
			Kind: extensionmodel.OutputKindDirectory, Root: extensionmodel.OutputRootProject, Path: path,
		}, ws); ok {
			t.Errorf("unownable path %q produced an ownership claim", path)
		}
	}
	if _, ok := resolveDeclaredOutput(job, extensionmodel.DeclaredOutput{
		Kind: extensionmodel.OutputKindDirectory, Root: "invented-root", Path: "dist",
	}, ws); ok {
		t.Error("an unknown output root produced an ownership claim")
	}
}
