package configcli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	clicore "go.putnami.dev/cloud/extension/internal/clicore"
	"go.putnami.dev/protocol/features/spectest"
)

// An environment selects a project the way the CLI resolves its workload
// rules, as far as the project, putnami.workspace.json and the document answer
// it; a selector that depends on anything else declares the member, with a
// note. prod is always first.
func TestConfigEnvironmentsSelectTheProject(t *testing.T) {
	spectest.Proves(t, "cloud/config-member-per-environment", "each-selecting-environment-has-a-member", "the-probe-declares-a-member-per-selecting-environment")
	root := t.TempDir()
	project := ConfigProject{Path: "sites/(web)/storefront", Name: "storefront", Tags: []string{"web"}}
	if got, notes := ConfigEnvironments(root, project); !slices.Equal(got, []string{"prod"}) || len(notes) != 0 {
		t.Fatalf("without putnami.ci.json: %v, %v; want prod alone", got, notes)
	}
	writeJSONFile(t, filepath.Join(root, "putnami.workspace.json"), map[string]any{
		"projectAliases": map[string]any{"shop": "/sites/storefront"}, "groups": map[string]any{"frontends": "/sites/..."},
	})
	rule := func(selectors ...string) map[string]any {
		return map[string]any{"workloads": []any{map[string]any{"select": selectors}}}
	}
	writeJSONFile(t, filepath.Join(root, "putnami.ci.json"), map[string]any{
		"version": 3, "commands": []string{"build"},
		"envs": map[string]any{
			"prod":         rule("/sites/other"),
			"all":          map[string]any{"channel": "canary"},
			"by-id":        rule("/sites/storefront"),
			"by-prefix":    rule("/sites/..."),
			"by-name":      rule("storefront"),
			"by-tag":       rule("tag:api", "tag:web"),
			"other-id":     rule("/sites/other"),
			"other-name":   rule("checkout"),
			"logical-bare": rule("sites/storefront"),
			"other-prefix": rule("/apps/..."),
			"other-tag":    rule("tag:api"),
			"by-group":     rule("group:sites"),
			"by-scope":     rule("scope:sites"),
			"by-alias":     rule("shop"),
		},
	})
	got, notes := ConfigEnvironments(root, project)
	want := []string{"prod", "all", "by-alias", "by-group", "by-id", "by-name", "by-prefix", "by-scope", "by-tag"}
	if !slices.Equal(got, want) {
		t.Fatalf("environments = %v; want %v (notes %q)", got, want, notes)
	}
	// Each environment declared without an exact answer is reported, with the
	// selector that made it so and the id that would declare it exactly.
	for _, environment := range []string{"by-alias", "by-group", "by-scope"} {
		if !slices.ContainsFunc(notes, func(note string) bool {
			return strings.Contains(note, `"`+environment+`"`) && strings.Contains(note, `"/sites/storefront"`)
		}) {
			t.Fatalf("no note for %s in %q", environment, notes)
		}
	}
	if len(notes) != 3 {
		t.Fatalf("notes = %q; want one per inexact environment", notes)
	}

	// A bare word also matches the project's physical path and its basename,
	// never the logical id without its slash.
	if got, _ := ConfigEnvironments(root, ConfigProject{Path: "apps/storefront", Name: "shop-front"}); !slices.Contains(got, "by-name") {
		t.Fatalf("a basename must select the project: %v", got)
	}

	// putnami.json declares the project's tags, so the CLI uses them exactly:
	// another tag does not select it, even with an empty list. Without the
	// key, the CLI reads provider and scope tags, so the member is declared.
	if got, _ := ConfigEnvironments(root, ConfigProject{Path: "sites/(web)/storefront", Name: "storefront", Tags: []string{}}); slices.Contains(got, "other-tag") {
		t.Fatalf("declared empty tags must not select tag:api: %v", got)
	}
	if got, _ := ConfigEnvironments(root, ConfigProject{Path: "sites/(web)/storefront", Name: "storefront"}); !slices.Contains(got, "other-tag") {
		t.Fatalf("an undeclared tags key must declare tag:api: %v", got)
	}

	// Without a putnami.json name, a name is the CLI's provider name, which
	// the extension does not read.
	unnamed := ConfigProject{Path: "sites/(web)/storefront"}
	if got, _ := ConfigEnvironments(root, unnamed); !slices.Contains(got, "other-name") {
		t.Fatalf("an unnamed project must not exclude a name selector: %v", got)
	}

	// prod never depends on the document: it is declared whatever the file holds.
	if err := os.WriteFile(filepath.Join(root, "putnami.ci.json"), []byte(`{"version": 3`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, notes := ConfigEnvironments(root, project); !slices.Equal(got, []string{"prod"}) || len(notes) != 1 || !strings.Contains(notes[0], "does not parse") {
		t.Fatalf("an invalid putnami.ci.json: %v, %q; want prod alone and a note", got, notes)
	}
}

// local holds the machine-local overrides, and a config segment could give two
// projects one coordinate (project a in b-config and project a-config-b in prod
// would both be a-config-b-config): neither environment gets a member.
func TestConfigEnvironmentsReserveNames(t *testing.T) {
	spectest.Proves(t, "cloud/config-member-per-environment", "each-selecting-environment-has-a-member", "the-probe-declares-a-member-per-selecting-environment")
	root := t.TempDir()
	writeJSONFile(t, filepath.Join(root, "putnami.ci.json"), map[string]any{
		"version": 3, "commands": []string{"build"},
		"envs": map[string]any{
			"local": map[string]any{}, "b-config": map[string]any{}, "config-x": map[string]any{}, "Staging": map[string]any{}, "staging": map[string]any{},
		},
	})
	got, notes := ConfigEnvironments(root, ConfigProject{Path: "a", Name: "a"})
	if !slices.Equal(got, []string{"prod", "staging"}) || len(notes) != 4 {
		t.Fatalf("environments = %v, notes = %q; want prod and staging, and a note for each refused name", got, notes)
	}
	for _, name := range []string{"local", "b-config", "config-x", "Staging"} {
		if _, err := AuthoredConfigEnvironmentCoordinate("acme", "a", name); err == nil {
			t.Fatalf("environment %q mapped to a coordinate", name)
		}
	}
	collides, _ := AuthoredConfigEnvironmentCoordinate("acme", "a-config-b", "prod")
	if collides != "acme/a-config-b-config" {
		t.Fatalf("prod coordinate of a-config-b = %q", collides)
	}
}

// The prod member keeps <namespace>/<project>-config; another environment's
// is <namespace>/<project>-config-<env>.
func TestAuthoredConfigEnvironmentCoordinate(t *testing.T) {
	spectest.Proves(t, "cloud/config-member-per-environment", "each-selecting-environment-has-a-member", "the-probe-declares-a-member-per-selecting-environment")
	for environment, want := range map[string]string{
		"prod":    "acme/sites-web-config",
		"staging": "acme/sites-web-config-staging",
		"dev":     "acme/sites-web-config-dev",
	} {
		got, err := AuthoredConfigEnvironmentCoordinate("acme", "sites/web", environment)
		if err != nil || got != want {
			t.Fatalf("%s coordinate = %q, %v; want %q", environment, got, err, want)
		}
	}
	if _, err := AuthoredConfigEnvironmentCoordinate("acme", "sites/web", "Staging"); err == nil {
		t.Fatal("a non-canonical environment name mapped to a coordinate")
	}
}

// Without --env, the package step writes the member of each environment that
// selects the project: prod at its path, staging under config-member/staging,
// each built from its own values file and naming its environment.
func TestPackageAuthoredConfigWritesAMemberPerEnvironment(t *testing.T) {
	spectest.Proves(t, "cloud/config-member-per-environment", "each-member-reads-its-environment-values", "the-package-step-writes-a-member-per-environment")
	root := authoredConfigWorkspace(t)
	stubAuthoredGit(t)
	writeJSONFile(t, filepath.Join(root, "putnami.ci.json"), map[string]any{
		"version": 3, "commands": []string{"build"},
		"envs": map[string]any{
			"prod":    map[string]any{"channel": "latest", "workloads": []any{map[string]any{"select": "my-app"}}},
			"staging": map[string]any{"channel": "canary", "workloads": []any{map[string]any{"select": "my-app"}}},
		},
	})
	if err := os.WriteFile(filepath.Join(root, "conf", "env.staging.yaml"), []byte("server:\n  port: 9090\n  options:\n    enabled: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	packaged, err := PackageAuthoredConfig(map[string]any{"app": "my-app", "namespace": "workspace-native"}, nil, root, clicore.IO{})
	if err != nil {
		t.Fatal(err)
	}
	if len(packaged) != 2 {
		t.Fatalf("packaged %d members, want prod and staging", len(packaged))
	}
	prod, staging := packaged[0], packaged[1]
	if prod.Environment != "prod" || prod.Coordinate != "workspace-native/my-app-config" || prod.PackagedMemberPath != AuthoredConfigMemberPath(root, "my-app") {
		t.Fatalf("prod member = %s %s at %s", prod.Environment, prod.Coordinate, prod.PackagedMemberPath)
	}
	if staging.Environment != "staging" || staging.Coordinate != "workspace-native/my-app-config-staging" ||
		staging.PackagedMemberPath != filepath.Join(root, ".putnami", "out", "my-app", "config-member", "staging", "member.json") {
		t.Fatalf("staging member = %s %s at %s", staging.Environment, staging.Coordinate, staging.PackagedMemberPath)
	}
	if staging.Member.Descriptor.Environment != "staging" || prod.Member.Descriptor.Environment != "prod" {
		t.Fatalf("descriptors name %q and %q", prod.Member.Descriptor.Environment, staging.Member.Descriptor.Environment)
	}
	if !bytes.Contains(staging.Member.Bytes, []byte(`"server.port":9090`)) || !bytes.Contains(prod.Member.Bytes, []byte(`"server.port":8080`)) {
		t.Fatalf("each member must read its own values:\nprod %s\nstaging %s", prod.Member.Bytes, staging.Member.Bytes)
	}
	for _, member := range packaged {
		if err := VerifyPackagedAuthoredConfig(t.Context(), member); err != nil {
			t.Fatalf("%s: %v", member.Environment, err)
		}
	}

	// An explicit --env still prepares that environment's member alone.
	alone, err := PrepareAuthoredConfigs(map[string]any{"app": "my-app", "namespace": "workspace-native", "env": "staging"}, nil, root, clicore.IO{})
	if err != nil || len(alone) != 1 || alone[0].Coordinate != "workspace-native/my-app-config-staging" {
		t.Fatalf("--env staging prepared %v, %v", alone, err)
	}
	// An environment that does not select the project has no member.
	if _, err := PrepareAuthoredConfig(map[string]any{"app": "my-app", "namespace": "workspace-native", "env": "dev"}, nil, root, clicore.IO{}); err == nil ||
		!strings.Contains(err.Error(), "prod, staging, not dev") {
		t.Fatalf("--env dev error = %v", err)
	}
}

// The prod member never depends on putnami.ci.json: a document that does not
// parse, that carries a field this build does not know, or that names a
// refused environment leaves prod's package and validation as they were.
func TestThePRODMemberIgnoresPutnamiCIJSON(t *testing.T) {
	spectest.Proves(t, "cloud/config-member-per-environment", "each-member-reads-its-environment-values", "the-package-step-writes-a-member-per-environment")
	for name, document := range map[string]string{
		"does not parse": `{"version": 3`,
		"unknown field":  `{"version": 3, "commands": ["build"], "futureField": true}`,
		"refused name":   `{"version": 3, "commands": ["build"], "envs": {"Staging": {}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			root := authoredConfigWorkspace(t)
			stubAuthoredGit(t)
			if err := os.WriteFile(filepath.Join(root, "putnami.ci.json"), []byte(document), 0o644); err != nil {
				t.Fatal(err)
			}
			packaged, err := PackageAuthoredConfig(map[string]any{"app": "my-app", "namespace": "workspace-native"}, nil, root, clicore.IO{})
			if err != nil || len(packaged) != 1 || packaged[0].Environment != "prod" {
				t.Fatalf("package = %v, %v; want the prod member alone", packaged, err)
			}
			if _, err := PrepareAuthoredConfig(map[string]any{"app": "my-app", "namespace": "workspace-native", "env": "prod"}, nil, root, clicore.IO{}); err != nil {
				t.Fatalf("prod validation: %v", err)
			}
		})
	}
}

// An alias or a group declared in a scope's putnami.json is a target of the
// CLI's scope index: a rule naming it declares the member, with a note.
func TestConfigEnvironmentsSeeScopeAliasesAndGroups(t *testing.T) {
	spectest.Proves(t, "cloud/config-member-per-environment", "each-selecting-environment-has-a-member", "the-probe-declares-a-member-per-selecting-environment")
	root := t.TempDir()
	mustMkdir(t, filepath.Join(root, "apps"))
	writeJSONFile(t, filepath.Join(root, "apps", "putnami.json"), map[string]any{
		"includes": []string{"*"}, "projectAliases": map[string]any{"gateway": "/apps/edge-api"}, "groups": map[string]any{"edges": "/apps/..."},
	})
	writeJSONFile(t, filepath.Join(root, "putnami.ci.json"), map[string]any{
		"version": 3, "commands": []string{"build"},
		"envs": map[string]any{
			"staging": map[string]any{"workloads": []any{map[string]any{"select": "gateway"}}},
			"dev":     map[string]any{"workloads": []any{map[string]any{"select": "edges"}}},
			"qa":      map[string]any{"workloads": []any{map[string]any{"select": "checkout"}}},
		},
	})
	got, notes := ConfigEnvironments(root, ConfigProject{Path: "apps/edge-api", Name: "edge-api"})
	if !slices.Equal(got, []string{"prod", "dev", "staging"}) || len(notes) != 2 {
		t.Fatalf("environments = %v, notes = %q; want dev and staging declared with a note each, and qa left out", got, notes)
	}
}

// A union selects when an included target does and no subtracted one does;
// a relative path resolves from the workspace root.
func TestSelectorUnionsAndRelativePaths(t *testing.T) {
	spectest.Proves(t, "cloud/config-member-per-environment", "each-selecting-environment-has-a-member", "the-probe-declares-a-member-per-selecting-environment")
	project := ConfigProject{Path: "apps/web", Name: "web", Tags: []string{}}
	root := t.TempDir()
	writeJSONFile(t, filepath.Join(root, "putnami.workspace.json"), map[string]any{"projectAliases": map[string]any{"group-alias": "/apps/web"}})
	workspace := &WorkspaceTargets{root: root}
	for selector, want := range map[string]selection{
		"/apps/other,/apps/web":  selectionYes,
		"/apps/...,-/apps/web":   selectionNo,
		"/apps/...,-/apps/other": selectionYes,
		"/apps/...,-group-alias": selectionUnknown,
		"/apps/other,-/apps/web": selectionNo,
		"./apps/web":             selectionYes,
		"./apps/...":             selectionYes,
		"./sites/...":            selectionNo,
		"../apps/web":            selectionUnknown,
		"/apps/..., - /apps/web": selectionNo,
		".":                      selectionNo,
	} {
		if got := selectorSelects(selector, project, workspace); got != want {
			t.Errorf("selector %q = %d, want %d", selector, got, want)
		}
	}
	if got := selectorSelects(".", ConfigProject{Path: "", Name: "root", Tags: []string{}}, workspace); got != selectionYes {
		t.Errorf(`selector "." = %d for the root project, want yes`, got)
	}
}

// The CLI trims each declared tag, so a stray space still selects.
func TestDeclaredTagsAreTrimmed(t *testing.T) {
	spectest.Proves(t, "cloud/config-member-per-environment", "each-selecting-environment-has-a-member", "the-probe-declares-a-member-per-selecting-environment")
	workspace := NewWorkspaceTargets(t.TempDir())
	if got := selectorSelects("tag:web", ConfigProject{Path: "apps/web", Name: "web", Tags: []string{"web "}}, workspace); got != selectionYes {
		t.Fatalf(`tag:web against ["web "] = %d, want yes`, got)
	}
}

// An alias wins over a project name in the CLI, so a name that is also an
// alias is unresolved; an alias declared under a skipped directory such as
// node_modules is not a target.
func TestAliasesWinAndSkippedDirectoriesAreIgnored(t *testing.T) {
	spectest.Proves(t, "cloud/config-member-per-environment", "each-selecting-environment-has-a-member", "the-probe-declares-a-member-per-selecting-environment")
	root := t.TempDir()
	writeJSONFile(t, filepath.Join(root, "putnami.workspace.json"), map[string]any{"projectAliases": map[string]any{"storefront": "/sites/other"}})
	mustMkdir(t, filepath.Join(root, "node_modules", "x"))
	writeJSONFile(t, filepath.Join(root, "node_modules", "x", "putnami.json"), map[string]any{"projectAliases": map[string]any{"checkout": "/apps/checkout"}})
	writeJSONFile(t, filepath.Join(root, "putnami.ci.json"), map[string]any{
		"version": 3, "commands": []string{"build"},
		"envs": map[string]any{
			"staging": map[string]any{"workloads": []any{map[string]any{"select": "storefront"}}},
			"dev":     map[string]any{"workloads": []any{map[string]any{"select": "checkout"}}},
		},
	})
	workspace := NewWorkspaceTargets(root)
	got, notes := ConfigEnvironmentsWith(root, ConfigProject{Path: "sites/storefront", Name: "storefront", Tags: []string{}}, workspace)
	if !slices.Equal(got, []string{"prod", "staging"}) || len(notes) != 1 || !strings.Contains(notes[0], `"storefront"`) {
		t.Fatalf("environments = %v, notes = %q; want staging declared with a note for the alias, and dev left out", got, notes)
	}
	// The shared targets answer a second project without another walk.
	if err := os.Remove(filepath.Join(root, "putnami.workspace.json")); err != nil {
		t.Fatal(err)
	}
	if got, _ := ConfigEnvironmentsWith(root, ConfigProject{Path: "apps/storefront", Name: "storefront", Tags: []string{}}, workspace); !slices.Contains(got, "staging") {
		t.Fatalf("shared targets were read again: %v", got)
	}
}
