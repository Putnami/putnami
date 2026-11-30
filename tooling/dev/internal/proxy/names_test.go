package proxy

import (
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

func TestFullNameReversesThePath(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "names-derive-from-the-workspace-path", "the-full-name-reverses-the-path")
	long := strings.Repeat("x", 80)
	tooLong := "/" + strings.Repeat(strings.Repeat("y", 60)+"/", 5)
	members := []Project{
		{ID: "app", Path: "/go/samples/application"},
		{ID: "odd", Path: "/TypeScript/My_App.v2"},
		{ID: "long", Path: "/a/" + long},
		{ID: "huge", Path: tooLong},
		{ID: "root", Path: "/"},
	}
	names := DeriveNames(members, members)
	if got := names["app"].Full; got != "application.samples.go" {
		t.Fatalf("app full %q", got)
	}
	if got := names["odd"].Full; got != "my-app-v2.typescript" {
		t.Fatalf("odd full %q", got)
	}
	if got := names["long"].Full; got != strings.Repeat("x", 63)+".a" {
		t.Fatalf("long full %q", got)
	}
	if n := names["huge"]; n.Full != "" || n.FullWithheld == "" {
		t.Fatalf("huge %+v", n)
	}
	if n := names["root"]; n.Full != "" || n.Short != "" {
		t.Fatalf("root %+v", n)
	}
	if urls := names["app"].URLs(3000); !slices.Equal(urls, []string{
		"http://application.samples.go.localhost:3000/", "http://application.localhost:3000/",
	}) {
		t.Fatalf("urls %v", urls)
	}
}

func TestCollidingFullNamesAreWithheld(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "names-derive-from-the-workspace-path", "colliding-full-names-are-withheld")
	members := []Project{
		{ID: "upper", Path: "/go/Api"},
		{ID: "lower", Path: "/go/api"},
		{ID: "other", Path: "/go/web"},
	}
	names := DeriveNames(members, members)
	for _, id := range []string{"upper", "lower"} {
		n := names[id]
		if n.Full != "" || !strings.Contains(n.FullWithheld, "api.go") {
			t.Fatalf("%s: %+v", id, n)
		}
	}
	if names["other"].Full != "web.go" {
		t.Fatalf("other %+v", names["other"])
	}
}

func TestAShortNameIsUniqueAmongServeableProjects(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "names-derive-from-the-workspace-path", "a-short-name-is-unique-among-serveable-projects")
	serveable := []Project{
		{ID: "go-app", Path: "/go/samples/application"},
		{ID: "ts-app", Path: "/typescript/samples/application"},
		{ID: "api", Path: "/cloud/api"},
	}
	// Only one of the two applications runs, and still neither gets the short
	// name, since both are serveable.
	members := []Project{serveable[0], serveable[2]}
	names := DeriveNames(serveable, members)
	if n := names["go-app"]; n.Short != "" || !slices.Equal(n.ShortSharedWith, []string{"ts-app"}) {
		t.Fatalf("go-app %+v", n)
	}
	if n := names["go-app"]; n.Full != "application.samples.go" {
		t.Fatalf("go-app keeps its full name: %+v", n)
	}
	if n := names["api"]; n.Short != "api" {
		t.Fatalf("api %+v", n)
	}
	// A project joining with the same last segment removes it from both.
	joined := append(slices.Clone(serveable), Project{ID: "other-api", Path: "/go/api"})
	if n := DeriveNames(joined, members)["api"]; n.Short != "" || n.Full != "api.cloud" {
		t.Fatalf("api after a join %+v", n)
	}
}
