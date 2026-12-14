package orchestration

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// goTidyFiles is a workspace of two Go modules that need no module download,
// checked with fix on, so build plans the tidy that rewrites go.mod and
// go.sum, which it names in declares.rewrites. Each go.mod is tidy.
var goTidyFiles = map[string]string{
	".gitignore": ".putnami\n.gen\n",
	"putnami.workspace.json": `{"name": "tidy", "extensions": ["/.ext/go", "/.ext/dev"],` +
		` "includes": ["libs", "app"], "options": {"@putnami/go": {"fix": true}}}` + "\n",
	"libs/core/putnami.json": `{"name": "core", "extensions": ["@putnami/go"]}` + "\n",
	"libs/core/go.mod":       "module example.com/core\n\ngo 1.26\n",
	"libs/core/core.go":      "// Package core names a value.\npackage core\n\n// Name is a name.\nconst Name = \"core\"\n",
	"app/putnami.json":       `{"name": "app", "extensions": ["@putnami/go"]}` + "\n",
	"app/go.mod":             "module example.com/app\n\ngo 1.26\n",
	"app/main.go":            "// Package main serves.\npackage main\n\nfunc main() {}\n",
}

// TestATidyRunTwiceOnAnUncommittedTreeExecutesNoTask holds what declaring
// tidy's writes must keep: build-tidy declares that it rewrites go.mod and
// go.sum, so the CLI reuses only a tidy result that left those files as it
// found them, and an unchanged run on a tree with uncommitted changes still
// executes no task. The first run executes tidy on a tree whose edits are not
// committed; the second, unchanged, executes nothing.
func TestATidyRunTwiceOnAnUncommittedTreeExecutesNoTask(t *testing.T) {
	repotest.Require(t)
	clitest.RequireShell(t)
	root, command := prepareGoTidyCase(t, nil)
	if executed := tidyRun(t, root, everyWorker(command)); !containsTidy(executed) {
		t.Fatalf("the first run executed %v; the case no longer holds a tidy that runs", executed)
	}
	clitest.ForgetTaskHistory(t, root)
	if executed := tidyRun(t, root, command); len(executed) > 0 {
		t.Errorf("an unchanged run on a tree with uncommitted changes executed %v, want no task", executed)
	}
}

// TestATidyThatRewritesItsModuleSettlesInOneRun starts from a go.mod tidy
// formats: the first run rewrites it, the second keys the file tidy left, and
// the third, unchanged, executes nothing.
func TestATidyThatRewritesItsModuleSettlesInOneRun(t *testing.T) {
	repotest.Require(t)
	clitest.RequireShell(t)
	root, command := prepareGoTidyCase(t, map[string]string{"app/go.mod": "module example.com/app\ngo 1.26\n"})
	before := readFile(t, root, "app/go.mod")
	tidyRun(t, root, everyWorker(command))
	if readFile(t, root, "app/go.mod") == before {
		t.Fatal("the first run did not rewrite app/go.mod; the case no longer holds a tidy that rewrites")
	}
	clitest.ForgetTaskHistory(t, root)
	second := tidyRun(t, root, command)
	t.Logf("the run after the rewrite executed %v", second)
	clitest.ForgetTaskHistory(t, root)
	if executed := tidyRun(t, root, command); len(executed) > 0 {
		t.Errorf("an unchanged run after the run that rewrote go.mod executed %v, want no task", executed)
	}
}

// withGoProxy returns files with the workspace's registries.go.proxy set to
// proxy, which routes every go command the run starts, in place of the
// shell's GOPROXY the Go catalog refuses.
func withGoProxy(files map[string]string, proxy string) map[string]string {
	out := make(map[string]string, len(files))
	for path, content := range files {
		out[path] = content
	}
	const head = `{"name": `
	ws := out["putnami.workspace.json"]
	if !strings.HasPrefix(ws, head) || strings.Contains(ws, `"registries"`) {
		panic("withGoProxy: the workspace file does not start with its name, or already names registries: " + ws)
	}
	out["putnami.workspace.json"] = `{"registries": {"go": {"proxy": [` + strconv.Quote(proxy) + `]}}, ` + ws[1:]
	return out
}

// prepareGoTidyCase writes goTidyFiles with overrides, commits it, and leaves
// uncommitted edits in the tree: a modified tracked file and an untracked one.
func prepareGoTidyCase(t *testing.T, overrides map[string]string) (string, []string) {
	t.Helper()
	files := make(map[string]string, len(goTidyFiles)+len(overrides))
	for path, content := range goTidyFiles {
		files[path] = content
	}
	for path, content := range overrides {
		files[path] = content
	}
	tc := extensionCase{
		name:       "go-tidy-dirty-tree",
		extensions: []string{"@putnami/go"},
		links:      map[string]string{".ext/go": "go/extension", ".ext/dev": "tooling/dev"},
		tools:      []string{"go"},
		toolchains: []string{"go"},
		files:      files,
		setup:      [][]string{{"projects", "sync"}},
		command:    []string{"test,build", "--all", "--max-parallel", "1"},
	}
	// No module is downloaded: the proxy answers 404 to any lookup, so a
	// tidy that needed one would fail instead of reaching the network.
	proxy := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(proxy.Close)
	tc.files = withGoProxy(files, proxy.URL)
	root := prepareExtensionCase(t, t.TempDir(), tc)
	for rel, content := range map[string]string{
		"app/main.go":        "// Package main serves.\npackage main\n\n// Version is uncommitted.\nconst Version = \"dev\"\n\nfunc main() {}\n",
		"libs/core/extra.go": "package core\n\n// Extra is untracked.\nconst Extra = 1\n",
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if status := clitest.GitOutput(t, root, "status", "--porcelain"); status == "" {
		t.Fatal("the tree holds no uncommitted change")
	}
	return root, tc.command
}

// tidyRun runs the gate and returns the tasks it executed.
func tidyRun(t *testing.T, root string, command []string) []string {
	t.Helper()
	var executed []string
	for _, record := range runGateRecords(t, root, command) {
		if record.Task.Reuse == protocolcli.TaskReuseNone && record.Task.ExecutionID != "" {
			executed = append(executed, record.Task.Identity.Key)
		}
	}
	return executed
}

func containsTidy(keys []string) bool {
	for _, key := range keys {
		if strings.HasPrefix(key, "/app:build~") && strings.HasSuffix(key, "~tidy") {
			return true
		}
	}
	return false
}

func readFile(t *testing.T, root, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
