package agentctx

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"go.putnami.dev/tooling/cli/internal/repotest"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// frameworkRoot returns the root of this repository, for a test that
// @putnami/cli-repository-framework runs, whose key holds the framework
// packages it reads.
func frameworkRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	for dir := filepath.Dir(file); ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, "putnami.workspace.json")); err == nil {
			return dir
		}
		if filepath.Dir(dir) == dir {
			t.Fatal("no putnami.workspace.json above this test")
		}
	}
}

// The learning page @putnami/web ships, packed for a project with the
// @putnami packages of typescript-web, stays under the bound with its
// references, or is printed whole with a warning that names it.
func TestTheWebAppTaskPackOfTheFrameworkFitsItsBound(t *testing.T) {
	repotest.RequireFramework(t)
	repo := frameworkRoot(t)
	root := t.TempDir()
	writePathFile(t, root, "putnami.workspace.json", `{"name":"fixture","includes":["my-app"]}`)
	writePathFile(t, root, "my-app/putnami.json", `{"name":"my-app"}`)
	writePathFile(t, root, "my-app/package.json", `{"name":"my-app","dependencies":{"@putnami/application":"*","@putnami/runtime":"*","@putnami/ui":"*","@putnami/web":"*"}}`)
	for _, name := range []string{"application", "runtime", "web"} {
		data, err := os.ReadFile(filepath.Join(repo, "typescript", "framework", name, "AI.md"))
		if err != nil {
			t.Fatal(err)
		}
		writePathFile(t, root, "my-app/node_modules/@putnami/"+name+"/AI.md", string(data))
		writePathFile(t, root, "my-app/node_modules/@putnami/"+name+"/doc/.keep", "")
	}
	writePathFile(t, root, "my-app/node_modules/@putnami/ui/AI.md", "# @putnami/ui\n")
	page, err := os.ReadFile(filepath.Join(repo, "typescript", "framework", "web", "doc", "build-a-web-app.md"))
	if err != nil {
		t.Fatal(err)
	}
	writePathFile(t, root, "my-app/node_modules/@putnami/web/doc/build-a-web-app.md", string(page))
	workspace.InvalidateLoadCache(root)

	ws, err := workspace.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	report, err := ContextTaskPack(ws, nil, "web-app")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(report.Content, string(page)) {
		t.Fatal("the task pack does not start with the page @putnami/web ships")
	}
	if len(page) > TaskPackMaxBytes {
		if len(report.Warnings) != 1 || !strings.Contains(report.Warnings[0], "build-a-web-app.md") {
			t.Errorf("a page of %d bytes, over the bound, is printed without a warning that names it: %q", len(page), report.Warnings)
		}
		return
	}
	if len(report.Content) > TaskPackMaxBytes {
		t.Errorf("the web-app task pack prints %d bytes, want at most %d", len(report.Content), TaskPackMaxBytes)
	}
	if !strings.Contains(report.Content, "- @putnami/web: my-app/node_modules/@putnami/web/AI.md") {
		t.Errorf("the task pack does not name the AI.md of @putnami/web:\n%s", strings.TrimPrefix(report.Content, string(page)))
	}
}
