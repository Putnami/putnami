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
