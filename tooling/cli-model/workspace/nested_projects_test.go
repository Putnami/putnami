package workspace

import (
	"slices"
	"testing"
)

func TestNestedProjectRootsAreTheOutermostProjectsBelowAProject(t *testing.T) {
	ws := &Workspace{Projects: []*Project{
		{ID: "a", Path: "go/framework/migration"},
		{ID: "b", Path: "go/framework/migration/migratecli"},
		{ID: "c", Path: "go/framework/migration/migratecli/deeper"},
		{ID: "d", Path: "go/framework/migration-other"},
		{ID: "e", Path: "go/framework/migration/clients/go"},
		{ID: "root", Path: "."},
	}}
	if got, want := NestedProjectRoots(ws, ws.Projects[0]), []string{"clients/go", "migratecli"}; !slices.Equal(got, want) {
		t.Fatalf("NestedProjectRoots(migration) = %v, want %v", got, want)
	}
	if got := NestedProjectRoots(ws, ws.Projects[2]); len(got) != 0 {
		t.Fatalf("NestedProjectRoots(leaf) = %v, want none", got)
	}
	if got, want := NestedProjectRoots(ws, ws.Projects[5]), []string{"go/framework/migration", "go/framework/migration-other"}; !slices.Equal(got, want) {
		t.Fatalf("NestedProjectRoots(root) = %v, want %v", got, want)
	}
	// The synthetic project a workspace-once job runs under is the workspace,
	// in which no project is nested.
	if got := NestedProjectRoots(ws, &Project{ID: "workspace", Name: "workspace", Path: "."}); len(got) != 0 {
		t.Fatalf("NestedProjectRoots(workspace-once project) = %v, want none", got)
	}
}

func TestNestedProjectStopsSpareTheRootsAPatternNames(t *testing.T) {
	roots := []string{"clients/go", "clients/ts"}
	for _, c := range []struct {
		name     string
		patterns []string
		want     []string
	}{
		{"a recursive glob names none", []string{"**/*.go", "!**/.gen/**"}, []string{"!clients/go/**", "!clients/ts/**"}},
		{"a literal prefix names its root", []string{"**/*.ts", "clients/ts/src/**"}, []string{"!clients/go/**"}},
		{"a git pattern names its root", []string{"git:clients/go/**"}, []string{"!clients/ts/**"}},
		{"a prefix above a root names none", []string{"clients/**"}, []string{"!clients/go/**", "!clients/ts/**"}},
		{"an exclusion names none", []string{"src/**", "!clients/go/**"}, []string{"!clients/go/**", "!clients/ts/**"}},
		{"a selector names none", []string{"decisions:project"}, []string{"!clients/go/**", "!clients/ts/**"}},
		{"an empty set gets no stop", nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := NestedProjectStops(roots, c.patterns); !slices.Equal(got, c.want) {
				t.Fatalf("NestedProjectStops(%v) = %v, want %v", c.patterns, got, c.want)
			}
		})
	}
	if root, ok := UnderNestedRoot(roots, "clients/go/client.go"); !ok || root != "clients/go" {
		t.Fatalf("UnderNestedRoot = %q, %v", root, ok)
	}
	if _, ok := UnderNestedRoot(roots, "clients/gox/a.go"); ok {
		t.Fatal("UnderNestedRoot matched a sibling that only shares a prefix")
	}
}

// NestedProjectRoots answers from its memo only while the workspace holds the
// projects, IDs and paths the memo was computed from: a moved path, an added,
// removed or replaced project, and a caller that edits the returned roots
// each leave the next answer what the workspace now says.
func TestNestedProjectRootsFollowTheWorkspaceItsMemoWasComputedFrom(t *testing.T) {
	svc := &Project{ID: "/svc", Path: "svc"}
	client := &Project{ID: "/svc/client", Path: "svc/client"}
	ws := &Workspace{Projects: []*Project{svc, client, {ID: "/app", Path: "app"}}}
	roots := func(project *Project) []string { return NestedProjectRoots(ws, project) }
	if got, want := roots(svc), []string{"client"}; !slices.Equal(got, want) {
		t.Fatalf("roots(svc) = %v, want %v", got, want)
	}
	roots(svc)[0] = "edited"
	if got, want := roots(svc), []string{"client"}; !slices.Equal(got, want) {
		t.Fatalf("roots(svc) after the caller edited an answer = %v, want %v", got, want)
	}

	client.Path = "svc/clients/go"
	if got, want := roots(svc), []string{"clients/go"}; !slices.Equal(got, want) {
		t.Fatalf("roots(svc) after a path moved = %v, want %v", got, want)
	}
	ws.Projects = append(ws.Projects, &Project{ID: "/svc/admin", Path: "svc/admin"})
	if got, want := roots(svc), []string{"admin", "clients/go"}; !slices.Equal(got, want) {
		t.Fatalf("roots(svc) after a project was added = %v, want %v", got, want)
	}
	ws.Projects[1] = &Project{ID: "/svc/worker", Path: "svc/worker"}
	if got, want := roots(svc), []string{"admin", "worker"}; !slices.Equal(got, want) {
		t.Fatalf("roots(svc) after a project was replaced = %v, want %v", got, want)
	}
	ws.Projects = ws.Projects[:1]
	if got := roots(svc); len(got) != 0 {
		t.Fatalf("roots(svc) after its nested projects were removed = %v, want none", got)
	}

	// A project the workspace no longer holds has none, and an equal one it
	// holds under another pointer has the roots of the held one.
	removed := &Project{ID: "/gone", Path: "gone"}
	ws.Projects = []*Project{svc, {ID: "/gone/sub", Path: "gone/sub"}}
	if got := roots(removed); len(got) != 0 {
		t.Fatalf("roots(project the workspace does not hold) = %v, want none", got)
	}
	ws.Projects = append(ws.Projects, &Project{ID: "/gone", Path: "gone"})
	if got, want := roots(removed), []string{"sub"}; !slices.Equal(got, want) {
		t.Fatalf("roots(equal project) = %v, want %v", got, want)
	}
	removed.ID = "/elsewhere"
	if got := roots(removed); len(got) != 0 {
		t.Fatalf("roots(project whose ID changed) = %v, want none", got)
	}

	// The synthetic project a plan makes anew for each workspace-once job is
	// not remembered, however many ask.
	held := len(ws.nested.roots)
	for range 100 {
		if got := roots(&Project{ID: "workspace", Name: "workspace", Path: "."}); len(got) != 0 {
			t.Fatalf("roots(workspace-once project) = %v, want none", got)
		}
	}
	if got := len(ws.nested.roots); got != held {
		t.Fatalf("the memo holds %d projects after synthetic ones asked, want %d", got, held)
	}
}
