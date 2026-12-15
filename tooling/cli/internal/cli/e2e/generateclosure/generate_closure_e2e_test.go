// Package generateclosure drives the generate step of a TypeScript application
// whose scan root lives in a workspace library, through the real CLI:
// @putnami/typescript and @putnami/dev, loaded from this tree, run the app,
// and an edit to the library's route file or to its package.json must run the
// app's generate step again rather than serve the loader it generated before
// from the cache. `putnami run` plans no job for the library, so no key of the
// library reaches the app's: the app's own generate key must read them. These
// tests swap the process streams and the working directory, so they run in
// their own test binary.
package generateclosure

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

func TestMain(m *testing.M) {
	abs, err := filepath.Abs("../../../../../..")
	if err != nil {
		panic(err)
	}
	repoRoot = abs
	os.Exit(clitest.Main(m))
}

// repoRoot is the root of this repository, absolute, since the CLI runs
// change the working directory.
var repoRoot string

// files is a workspace of lib, a library that exports a route folder, and app,
// an application that depends on it.
var files = map[string]string{
	".gitignore":                    "node_modules\ndist\n.putnami\n.gen\n",
	"package.json":                  `{"name": "ws", "private": true, "packageManager": "bun@1.4.5", "workspaces": ["libs/lib", "apps/app"]}` + "\n",
	"putnami.workspace.json":        `{"name": "ws", "extensions": ["/.ext/typescript", "/.ext/dev"], "includes": ["libs/lib", "apps/app"]}` + "\n",
	"libs/lib/putnami.json":         `{"name": "lib", "type": "library", "main": "src/index.ts", "extensions": ["@putnami/typescript"]}` + "\n",
	"libs/lib/package.json":         `{"name": "lib", "type": "module", "main": "src/index.ts"}` + "\n",
	"libs/lib/src/index.ts":         "export const routes = new URL('./api', import.meta.url).pathname;\n",
	"libs/lib/src/api/items/get.ts": "export default (): string[] => [];\n",
	"apps/app/putnami.json": `{"name": "app", "type": "application", "main": "src/main.ts", "extensions": ["@putnami/typescript"],` +
		` "dependencies": ["/libs/lib"]}` + "\n",
	"apps/app/package.json": `{"name": "app", "type": "module", "main": "src/main.ts", "dependencies": {"lib": "workspace:*"}}` + "\n",
	"apps/app/src/main.ts":  "import { routes } from 'lib';\n\nconsole.log(routes.length > 0 ? 'mounted' : 'none');\n",
}

// writeWorkspace writes files under a new Git work tree, links
// @putnami/typescript and @putnami/dev from this tree under .ext, which the
// project scan never enters, and links lib into the workspace's node_modules
// under its name, as a package manager would.
func writeWorkspace(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for rel, content := range files {
		clitest.WriteFile(t, filepath.Join(root, rel), content)
	}
	links := map[string]string{
		".ext/typescript":         filepath.Join(repoRoot, "typescript/extension"),
		".ext/dev":                filepath.Join(repoRoot, "tooling/dev"),
		"node_modules/lib":        filepath.Join(root, "libs/lib"),
		"node_modules/typescript": filepath.Join(repoRoot, "node_modules/typescript"),
		"node_modules/@types/bun": filepath.Join(repoRoot, "node_modules/@types/bun"),
	}
	for rel, target := range links {
		real, err := filepath.EvalSymlinks(target)
		if err != nil {
			t.Skipf("%s is not installed: %v", target, err)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, filepath.Join(root, rel)); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	pinToolchains(t, root, "bun", "go")
	return root
}

// pinToolchains copies this repository's pins of the toolchains into the
// workspace lock: the extensions loaded from this tree compile their runtimes
// with the Go release it pins, and the Bun pin keeps the run offline.
func pinToolchains(t *testing.T, root string, names ...string) {
	t.Helper()
	var source map[string]json.RawMessage
	data, err := os.ReadFile(filepath.Join(repoRoot, "putnami.lock.json"))
	if err != nil || json.Unmarshal(data, &source) != nil {
		t.Fatalf("read this repository's lock: %v", err)
	}
	var from map[string]json.RawMessage
	if err := json.Unmarshal(source["toolchains"], &from); err != nil {
		t.Fatal(err)
	}
	into := map[string]json.RawMessage{}
	for _, name := range names {
		into[name] = from[name]
	}
	lock := struct {
		Version    json.RawMessage            `json:"version"`
		Toolchains map[string]json.RawMessage `json:"toolchains"`
	}{source["version"], into}
	if data, err = json.MarshalIndent(lock, "", "  "); err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, filepath.Join(root, "putnami.lock.json"), string(data)+"\n")
}

// jobLine returns the status the run printed for a job, such as done or
// cached, or "" when it printed none.
func jobLine(out, project, job string) string {
	m := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(project+" "+job) + `\s+(\S+)`).FindStringSubmatch(out)
	if m == nil {
		return ""
	}
	return m[1]
}

// TestALibraryScanRootEditRunsTheAppGenerateAgain runs the app three times: a
// first run generates, a second run with nothing changed serves generate from
// the cache, and after each edit of the library, a route file of its scan
// root and then its package.json, the next run generates again.
func TestALibraryScanRootEditRunsTheAppGenerateAgain(t *testing.T) {
	repotest.Require(t)
	clitest.RequireShell(t)
	for _, tool := range []string{"bun", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("the run starts %s, which is not on PATH: %v", tool, err)
		}
	}
	t.Setenv("PUTNAMI_NO_AUTO_INSTALL", "1")
	// A store of its own: the first run generates, whatever another run of
	// this test, such as the race run, stored before.
	t.Setenv("PUTNAMI_STORE_DIR", filepath.Join(t.TempDir(), "store"))
	root := writeWorkspace(t)

	run := func(want string) {
		t.Helper()
		code, out := clitest.RunGateArgs(t, root, "run", "--projects", "app")
		if code != 0 {
			t.Fatalf("run exit %d:\n%s", code, out)
		}
		if status := jobLine(out, "app", "run~generate"); status != want {
			t.Fatalf("app run~generate = %q, want %s:\n%s", status, want, out)
		}
	}
	run("done")
	run("cached")

	clitest.WriteFile(t, filepath.Join(root, "libs/lib/src/api/items/get.ts"), "export default (): string[] => ['one'];\n")
	run("done")
	run("cached")

	clitest.WriteFile(t, filepath.Join(root, "libs/lib/package.json"),
		`{"name": "lib", "type": "module", "main": "src/index.ts", "exports": {".": "./src/index.ts", "./api/*": "./src/api/*.ts"}}`+"\n")
	run("done")
}

// TestATS6059OnALibraryFileNamesTheExportThatResolves builds an application
// that imports a library's route file by a relative path while the library's
// exports map hides it, as a generated loader does then: build~types fails
// with TS6059, and the failure the run prints names the library and the
// exports entry that would expose the file.
func TestATS6059OnALibraryFileNamesTheExportThatResolves(t *testing.T) {
	repotest.Require(t)
	clitest.RequireShell(t)
	for _, tool := range []string{"bun", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("the build runs %s, which is not on PATH: %v", tool, err)
		}
	}
	t.Setenv("PUTNAMI_NO_AUTO_INSTALL", "1")
	t.Setenv("PUTNAMI_STORE_DIR", filepath.Join(t.TempDir(), "store"))
	root := writeWorkspace(t)
	clitest.WriteFile(t, filepath.Join(root, "libs/lib/package.json"),
		`{"name": "lib", "type": "module", "main": "src/index.ts", "exports": {".": "./src/index.ts"}}`+"\n")
	clitest.WriteFile(t, filepath.Join(root, "apps/app/src/main.ts"),
		"import get from '../../../libs/lib/src/api/items/get';\n\nconsole.log(get().length);\n")

	code, out := clitest.RunGateArgs(t, root, "build", "--projects", "app")
	if code == 0 {
		t.Fatalf("build exit 0, want the types step to fail with TS6059:\n%s", out)
	}
	for _, want := range []string{
		"TS6059",
		"It belongs to the workspace package lib, whose exports map does not expose it",
		`Expose it, for example with "./api/items/*": "./src/api/items/*.ts"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("build output does not contain %q:\n%s", want, out)
		}
	}
}
