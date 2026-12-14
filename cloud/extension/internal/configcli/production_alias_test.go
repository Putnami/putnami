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

// Putnami Cloud reads production as prod: an environment named production
// adds no member, and its coordinate and package path are prod's.
func TestConfigEnvironmentsReadProductionAsProd(t *testing.T) {
	spectest.Proves(t, "cloud/config-member-per-environment", "production-is-prod", "production-declares-only-the-prod-member")
	root := t.TempDir()
	writeJSONFile(t, filepath.Join(root, "putnami.ci.json"), map[string]any{
		"version": 3, "commands": []string{"build"},
		"envs": map[string]any{
			"production": map[string]any{}, "Production": map[string]any{}, "PROD": map[string]any{}, "staging": map[string]any{},
		},
	})
	got, notes := configEnvironments(root, ConfigProject{Path: "a", Name: "a"})
	if !slices.Equal(got, []string{"prod", "staging"}) || len(notes) != 0 {
		t.Fatalf("environments = %v, notes = %q; want prod and staging, with no note", got, notes)
	}
	for _, name := range []string{"production", "Production", " production "} {
		coordinate, err := AuthoredConfigEnvironmentCoordinate("acme", "sites/web", name)
		if err != nil || coordinate != "acme/sites-web-config" {
			t.Fatalf("%q coordinate = %q, %v; want the prod member", name, coordinate, err)
		}
		if path := authoredConfigEnvironmentMemberPath(root, "sites/web", name); path != authoredConfigMemberPath(root, "sites/web") {
			t.Fatalf("%q member path = %q; want prod's", name, path)
		}
	}
}

// The package step writes no -config-production member, and --env production
// prepares the prod member from the prod values files.
func TestPackageAuthoredConfigWritesNoProductionMember(t *testing.T) {
	spectest.Proves(t, "cloud/config-member-per-environment", "production-is-prod", "production-declares-only-the-prod-member")
	root := authoredConfigWorkspace(t)
	stubAuthoredGit(t)
	writeJSONFile(t, filepath.Join(root, "putnami.ci.json"), map[string]any{
		"version": 3, "commands": []string{"build"},
		"envs": map[string]any{
			"production": map[string]any{"channel": "latest", "workloads": []any{map[string]any{"select": "my-app"}}},
		},
	})
	if err := os.WriteFile(filepath.Join(root, "conf", ".env.production.yaml"), []byte("server:\n  port: 9999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	packaged, err := PackageAuthoredConfig(map[string]any{"app": "my-app", "namespace": "workspace-native"}, nil, root, clicore.IO{})
	if err != nil || len(packaged) != 1 {
		t.Fatalf("package = %v, %v; want the prod member alone", packaged, err)
	}
	if prod := packaged[0]; prod.Environment != "prod" || prod.Coordinate != "workspace-native/my-app-config" ||
		!bytes.Contains(prod.Member.Bytes, []byte(`"server.port":8080`)) {
		t.Fatalf("member = %s %s %s; want prod from conf/env.prod.yaml", prod.Environment, prod.Coordinate, prod.Member.Bytes)
	}
	if _, err := os.Stat(filepath.Join(root, ".putnami", "out", "my-app", "config-member", "production")); !os.IsNotExist(err) {
		t.Fatalf("a production member directory exists: %v", err)
	}
	explicit, err := PrepareAuthoredConfigs(map[string]any{"app": "my-app", "namespace": "workspace-native", "env": "production"}, nil, root, clicore.IO{})
	if err != nil || len(explicit) != 1 || explicit[0].Environment != "prod" || explicit[0].Coordinate != "workspace-native/my-app-config" ||
		slices.ContainsFunc(explicit[0].ValuesPaths, func(path string) bool { return strings.Contains(path, "production") }) {
		t.Fatalf("--env production prepared %+v, %v; want the prod member from the prod files", explicit, err)
	}
}

// A values file named after production is never published: the probe's notes
// and the compatibility publisher's warnings name it and the prod file to use.
func TestProductionValuesFilesGiveAWarning(t *testing.T) {
	spectest.Proves(t, "cloud/config-member-per-environment", "production-is-prod", "alias-values-files-give-a-warning")
	root := t.TempDir()
	writeProjectFile(t, root, "my-app")
	mustMkdir(t, filepath.Join(root, "conf"))
	if _, notes := configEnvironments(root, ConfigProject{Name: "my-app"}); len(notes) != 0 {
		t.Fatalf("notes without production files = %q", notes)
	}
	for _, name := range []string{"env.production.yaml", ".env.production.yaml"} {
		if err := os.WriteFile(filepath.Join(root, "conf", name), []byte("server:\n  port: 9999\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{
		"conf/env.production.yaml is not published in a Config member: Putnami Cloud reads the production environment as prod, whose member reads conf/env.prod.yaml; write there the values the deploy reads from Config",
		"conf/.env.production.yaml is not published in a Config member: Putnami Cloud reads the production environment as prod, whose member reads conf/.env.prod.yaml; write there the values the deploy reads from Config",
	}
	// The note does not depend on putnami.ci.json.
	if _, notes := configEnvironments(root, ConfigProject{Name: "my-app"}); !slices.Equal(notes, want) {
		t.Fatalf("notes = %q; want %q", notes, want)
	}
	if notes := aliasValuesFileNotes(root, "apps/my-app"); !strings.HasPrefix(notes[0], "apps/my-app/conf/env.production.yaml is not published") {
		t.Fatalf("notes = %q; want each file under the project path", notes)
	}
	if warnings := publishAliasValuesFileNotes(root, "my-app"); !slices.Equal(warnings, want) {
		t.Fatalf("publish warnings = %q; want %q", warnings, want)
	}
}

// The compatibility publisher and drift read --env production as prod, so
// they read conf/env.prod.yaml and write its placeholders there.
func TestPublishAndDriftReadProductionAsProd(t *testing.T) {
	spectest.Proves(t, "cloud/config-member-per-environment", "production-is-prod", "publish-and-drift-read-production-as-prod")
	root := t.TempDir()
	writeLinkFile(t, root)
	writeProjectFile(t, root, "my-app")
	publish, err := newPublishCtxForApp(map[string]any{"env": "production", "dry-run": true}, root, nil, clicore.IO{}, "my-app")
	if err != nil || publish.environment != "prod" {
		t.Fatalf("publish environment = %v, %v; want prod", publish, err)
	}
	if target, err := publishEnvPath(root, "my-app", publish.environment); err != nil || filepath.Base(target) != "env.prod.yaml" {
		t.Fatalf("placeholder target = %q, %v; want conf/env.prod.yaml", target, err)
	}
	drift, err := driftCtxWithBearer(map[string]any{"env": "Production", "app": "my-app"}, root, nil, clicore.IO{}, clicore.NewBearer(""))
	if err != nil || drift.environment != "prod" {
		t.Fatalf("drift environment = %v, %v; want prod", drift, err)
	}
}
