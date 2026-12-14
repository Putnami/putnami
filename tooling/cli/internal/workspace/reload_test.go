package workspace

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	workspacemodel "go.putnami.dev/cli/model/workspace"
)

// reloadFixture is a workspace with a scope of two libraries, a direct
// application and a project nested in another.
var reloadFixture = map[string]string{
	"putnami.workspace.json":    `{"name":"ws","includes":["libs","apps/svc","tools","tools/nested"]}`,
	"libs/putnami.json":         `{"$schema":"https://putnami.dev/schemas/putnami-scope.json","tags":["lib"],"includes":["a","b"]}`,
	"libs/a/putnami.json":       `{"name":"a","type":"library"}`,
	"libs/b/putnami.json":       `{"name":"b","type":"library","dependencies":["a"]}`,
	"apps/svc/putnami.json":     `{"name":"svc","type":"application","dependencies":["b"]}`,
	"tools/putnami.json":        `{"name":"tools","type":"library"}`,
	"tools/nested/putnami.json": `{"name":"nested","type":"library"}`,
}

func writeReloadFixture(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for rel, content := range reloadFixture {
		writeReloadFile(t, root, rel, content)
	}
	InvalidateLoadCache(root)
	t.Cleanup(func() { InvalidateLoadCache(root) })
	return root
}

func writeReloadFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func loadFresh(t *testing.T, root string) *workspacemodel.Workspace {
	t.Helper()
	InvalidateLoadCache(root)
	ws, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

// assertSameWorkspace fails when reloaded is not what a load computes.
func assertSameWorkspace(t *testing.T, cold, reloaded *workspacemodel.Workspace) {
	t.Helper()
	if len(cold.Projects) != len(reloaded.Projects) {
		t.Fatalf("the reload holds %v, a load %v", reloaded.ProjectPaths(), cold.ProjectPaths())
	}
	for i := range cold.Projects {
		if !reflect.DeepEqual(cold.Projects[i], reloaded.Projects[i]) {
			t.Fatalf("project %s differs:\nload:   %+v\nreload: %+v", cold.Projects[i].Path, *cold.Projects[i], *reloaded.Projects[i])
		}
		if cold.MetadataDigestFor(cold.Projects[i]) != reloaded.MetadataDigestFor(reloaded.Projects[i]) {
			t.Fatalf("project %s has another metadata digest", cold.Projects[i].Path)
		}
	}
	for name, pair := range map[string][2]any{
		"name":        {cold.Name, reloaded.Name},
		"config":      {cold.Config, reloaded.Config},
		"graph":       {cold.Graph, reloaded.Graph},
		"warnings":    {cold.Warnings, reloaded.Warnings},
		"scope index": {cold.ScopeIndex, reloaded.ScopeIndex},
		"lines":       {cold.Lines, reloaded.Lines},
		"registries":  {cold.Registries, reloaded.Registries},
		"identity":    {cold.IdentityDigest(), reloaded.IdentityDigest()},
	} {
		if !reflect.DeepEqual(pair[0], pair[1]) {
			t.Fatalf("the reload's %s differs from the load's:\nload:   %+v\nreload: %+v", name, pair[0], pair[1])
		}
	}
}

func TestAReloadOfChangedProjectConfigurationsIsTheLoadOfTheTree(t *testing.T) {
	for _, edit := range []struct {
		name  string
		files map[string]string
	}{
		{"an option", map[string]string{"apps/svc/putnami.json": `{"name":"svc","type":"application","dependencies":["b"],"options":{"test":{"race":true}}}`}},
		{"a dependency", map[string]string{"apps/svc/putnami.json": `{"name":"svc","type":"application","dependencies":["b","a"]}`}},
		{"a rename its dependents follow", map[string]string{
			"libs/a/putnami.json": `{"name":"alpha","type":"library"}`,
			"libs/b/putnami.json": `{"name":"b","type":"library","dependencies":["alpha"]}`,
		}},
		{"tags and a type", map[string]string{"libs/b/putnami.json": `{"name":"b","type":"application","tags":["x"],"dependencies":["a"]}`}},
		{"a nested project", map[string]string{"tools/nested/putnami.json": `{"name":"nested","type":"application","dependencies":["svc"]}`}},
	} {
		t.Run(edit.name, func(t *testing.T) {
			root := writeReloadFixture(t)
			held := loadFresh(t, root)
			heldProjects := make([]workspacemodel.Project, len(held.Projects))
			for i, project := range held.Projects {
				heldProjects[i] = *project
			}
			var changed []string
			for rel, content := range edit.files {
				writeReloadFile(t, root, rel, content)
				changed = append(changed, filepath.Join(root, filepath.FromSlash(rel)))
			}
			before := ProjectsReloaded()
			reloaded, err := ReloadProjects(held, changed)
			if err != nil {
				t.Fatalf("reload: %v", err)
			}
			if got := ProjectsReloaded() - before; got != int64(len(changed)) {
				t.Fatalf("the reload read %d project configurations, want %d", got, len(changed))
			}
			if loaded, err := Load(root); err != nil || loaded != reloaded {
				t.Fatalf("a Load after the reload returns %p (%v), want the reloaded workspace %p", loaded, err, reloaded)
			}
			assertSameWorkspace(t, loadFresh(t, root), reloaded)
			for i, project := range held.Projects {
				if !reflect.DeepEqual(*project, heldProjects[i]) {
					t.Fatalf("the reload mutated the held project %s", project.Path)
				}
				if project == reloaded.Projects[i] {
					t.Fatalf("the reload shares the held project %s", project.Path)
				}
			}
		})
	}
}

func TestAReloadRefusesAChangeThatIsNotOneProjectsConfiguration(t *testing.T) {
	for _, refused := range []struct {
		name, rel, content, reason string
	}{
		{"a scope", "libs/putnami.json", `{"$schema":"https://putnami.dev/schemas/putnami-scope.json","tags":["core"],"includes":["a","b"]}`, "configures no project"},
		{"a project above another", "tools/putnami.json", `{"name":"tools","type":"application"}`, "configures a scope of"},
		{"a project that declares includes", "apps/svc/putnami.json", `{"name":"svc","includes":["x"]}`, "now declares includes"},
		{"another file", "apps/svc/go.mod", "module svc\n", "is not a project configuration"},
		{"a new client", "apps/svc/putnami.json", `{"name":"svc","generatedFrom":{"service":"items","language":"go"}}`, "client of a contract"},
	} {
		t.Run(refused.name, func(t *testing.T) {
			root := writeReloadFixture(t)
			held := loadFresh(t, root)
			writeReloadFile(t, root, refused.rel, refused.content)
			_, err := ReloadProjects(held, []string{filepath.Join(root, filepath.FromSlash(refused.rel))})
			if err == nil || !strings.Contains(err.Error(), refused.reason) {
				t.Fatalf("the reload answers %v, want a refusal that names %q", err, refused.reason)
			}
		})
	}
}
