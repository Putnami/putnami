// Package depsgraph runs `putnami deps add` twice in a row through the real
// App.Run over a fixture extension, then reads the project graph. The
// extension's runtime is a copy of this test binary: it answers the workspace
// probe from each project's deps.txt and runs the deps-edit job, which appends
// the modules it is given to that file.
package depsgraph

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	runtimeproto "go.putnami.dev/protocol/runtime"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/fixtureproc"
	"go.putnami.dev/tooling/cli/internal/hometest"
)

const (
	extensionName    = "@fixture/deps"
	extensionVersion = "0.1.0"
	// depsFile is the manifest of a fixture project: one workspace-relative
	// project path per line, each a dependency.
	depsFile = "deps.txt"
	// devFile receives the modules of a dev add (deps add --dev), which add
	// no edge.
	devFile = "dev.txt"
)

// TestMain runs the tests, or, in a copy placed as the fixture extension's
// runtime, its runtime-info handshake, its workspace probe or its deps-edit
// job.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "__putnami" && os.Args[2] == "runtime-info" {
		fmt.Printf(`{"extension":%q,"version":%q,"platform":%q,"cliContract":%d,"runtimeProtocol":%d,"runtimeABI":%d}`+"\n",
			extensionName, extensionVersion, runtime.GOOS+"/"+runtime.GOARCH, protocolcli.CurrentContract,
			runtimeproto.MaxKnownProtocolVersion, runtimeproto.RuntimeABIVersion)
		os.Exit(0)
	}
	if wsproto.IsProbeInvocation(os.Args[1:]) {
		os.Exit(runProbe())
	}
	if len(os.Args) > 1 && os.Args[1] == "deps-edit" {
		os.Exit(runDepsEdit(os.Args[2:]))
	}
	os.Exit(clitest.Main(m))
}

// runProbe answers, for each candidate path that holds deps.txt, a project
// whose dependencies are the lines of that file.
func runProbe() int {
	handled, err := wsproto.ServeProbe(os.Args[1:], os.Stdin, os.Stdout, func(request wsproto.ProbeRequest) (wsproto.ProbeResult, error) {
		// The CLI starts the probe in the workspace root.
		root, _ := os.Getwd()
		result := wsproto.ProbeResult{Extension: extensionName}
		for _, path := range request.Paths {
			data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path), depsFile))
			if err != nil {
				continue
			}
			result.Projects = append(result.Projects, wsproto.ProbeProject{
				Path:         path,
				SourceName:   filepath.Base(path),
				SourceFile:   path + "/" + depsFile,
				Dependencies: strings.Fields(string(data)),
			})
		}
		return result, nil
	})
	if !handled || err != nil {
		fmt.Fprintln(os.Stderr, "probe:", err)
		return 1
	}
	return 0
}

// runDepsEdit is the deps-edit job: it reads its params from the job context
// the CLI names with --putnamiContext, and appends each module of an add to
// the deps.txt of its project.
func runDepsEdit(args []string) int {
	var contextFile string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--putnamiContext" {
			contextFile = args[i+1]
		}
	}
	data, err := os.ReadFile(contextFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "deps-edit: read the job context:", err)
		return 1
	}
	var jobContext struct {
		WorkspaceRoot string `json:"workspaceRoot"`
		Params        struct {
			Action string `json:"action"`
			Dev    bool   `json:"dev"`
			Edits  []struct {
				Path    string   `json:"path"`
				Modules []string `json:"modules"`
			} `json:"edits"`
		} `json:"params"`
	}
	if err := json.Unmarshal(data, &jobContext); err != nil || jobContext.Params.Action != "add" {
		fmt.Fprintf(os.Stderr, "deps-edit: want an add, got %s (%v)\n", data, err)
		return 1
	}
	root := jobContext.WorkspaceRoot
	if root == "" {
		root, _ = os.Getwd()
	}
	for _, edit := range jobContext.Params.Edits {
		name := depsFile
		if jobContext.Params.Dev {
			name = devFile
		}
		path := filepath.Join(root, filepath.FromSlash(edit.Path), name)
		file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintln(os.Stderr, "deps-edit:", err)
			return 1
		}
		for _, module := range edit.Modules {
			_, _ = fmt.Fprintln(file, module)
		}
		if err := file.Close(); err != nil {
			return 1
		}
	}
	return 0
}

// depsGraphFixture writes a workspace with three projects of the fixture
// extension, app, liba and libb, none of which depends on another yet.
func depsGraphFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	clitest.WriteFile(t, filepath.Join(root, "putnami.workspace.json"), `{"name":"deps-graph","includes":["ext","app","liba","libb"]}`)
	for _, project := range []string{"app", "liba", "libb"} {
		clitest.WriteFile(t, filepath.Join(root, project, "putnami.json"), fmt.Sprintf(`{"name":%q,"extensions":[%q]}`, project, extensionName))
		clitest.WriteFile(t, filepath.Join(root, project, depsFile), "")
	}
	ext := filepath.Join(root, "ext")
	clitest.WriteFile(t, filepath.Join(ext, "putnami.json"), fmt.Sprintf(`{"name":%q}`, extensionName))
	clitest.WriteFile(t, filepath.Join(ext, "putnami.extension.json"), fmt.Sprintf(`{
  "name": %q,
  "version": %q,
  "cliContract": %d,
  "runtime": { "executable": "compiled/runtime" },
  "workspace": { "markers": [%q], "inputs": [%q] },
  "commands": {
    "deps-edit": {
      "description": "Edit the dependencies of a fixture project.",
      "visibility": "internal",
      "run": [{ "id": "deps-edit", "task": "deps-edit-exec" }]
    }
  },
  "tasks": {
    "deps-edit-exec": {
      "kind": "command",
      "command": "{extensionRuntime}",
      "args": ["deps-edit"],
      "cwd": "{workspaceRoot}",
      "cache": false,
      "timeoutMs": -1
    }
  }
}`, extensionName, extensionVersion, protocolcli.CurrentContract, depsFile, depsFile))
	fixtureproc.Warm(t, fixtureproc.Binary(t, filepath.Join(ext, "compiled", "runtime")), "__putnami", "runtime-info")
	clitest.InitGitRepo(t, root)
	return root
}

// Two deps add in a row, then `projects deps`, which reads the recorded graph
// and runs no job: both edges are there.
func TestTwoDepsAddsInARowLeaveBothEdgesInTheGraph(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "project-extension-jobs",
		"two-deps-adds-in-a-row-leave-both-edges-in-the-graph")
	t.Setenv("PUTNAMI_STORE_DIR", filepath.Join(t.TempDir(), "store"))
	hometest.Temp(t)
	root := depsGraphFixture(t)

	run := func(args ...string) string {
		t.Helper()
		code, output := clitest.RunGateArgs(t, root, args...)
		if code != 0 {
			t.Fatalf("putnami %s exited %d:\n%s", strings.Join(args, " "), code, output)
		}
		return output
	}
	run("deps", "add", "liba", "--projects", "app")
	run("deps", "add", "libb", "--projects", "app")
	if got := strings.Fields(readFile(t, filepath.Join(root, "app", depsFile))); strings.Join(got, ",") != "liba,libb" {
		t.Fatalf("app/%s = %v, want liba and libb", depsFile, got)
	}

	output := run("projects", "deps", "app")
	for _, dependency := range []string{"/liba", "/libb"} {
		if !strings.Contains(output, dependency) {
			t.Errorf("projects deps app does not list %s after the two adds:\n%s", dependency, output)
		}
	}
}

// A deps add that closes a cycle fails, names it and writes no manifest, even
// when the edge back was written by hand since the last command; the workspace
// still loads, and the add passes once that edge is gone.
func TestARefusedCycleLeavesTheWorkspaceUnchanged(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "project-extension-jobs",
		"a-refused-cycle-leaves-the-workspace-unchanged")
	t.Setenv("PUTNAMI_STORE_DIR", filepath.Join(t.TempDir(), "store"))
	hometest.Temp(t)
	root := depsGraphFixture(t)

	if code, output := clitest.RunGateArgs(t, root, "deps", "add", "liba", "--projects", "app"); code != 0 {
		t.Fatalf("deps add liba exited %d:\n%s", code, output)
	}
	clitest.WriteFile(t, filepath.Join(root, "liba", depsFile), "libb\n")

	code, output := clitest.RunGateArgs(t, root, "deps", "add", "app", "--projects", "libb")
	if code != protocolcli.ExitUsage || !strings.Contains(output, "app would close a dependency cycle: libb → app → liba → libb") {
		t.Fatalf("deps add app exited %d, want the cycle refused and named:\n%s", code, output)
	}
	if got := readFile(t, filepath.Join(root, "libb", depsFile)); got != "" {
		t.Errorf("libb/%s = %q after a refused add, want it untouched", depsFile, got)
	}
	if code, output := clitest.RunGateArgs(t, root, "projects", "deps", "app"); code != 0 {
		t.Errorf("projects deps app exited %d after a refused add:\n%s", code, output)
	}

	clitest.WriteFile(t, filepath.Join(root, "liba", depsFile), "")
	if code, output := clitest.RunGateArgs(t, root, "deps", "add", "app", "--projects", "libb"); code != 0 {
		t.Errorf("deps add app exited %d once no edge leads back:\n%s", code, output)
	}
}

// deps add --dev, typed on the command line, reaches the deps-edit job as the
// param dev; --dev=true is a usage error that runs no job.
func TestDepsAddDevReachesTheDepsEditJob(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "project-extension-jobs",
		"deps-add-forwards-dev-to-the-deps-edit-job")
	t.Setenv("PUTNAMI_STORE_DIR", filepath.Join(t.TempDir(), "store"))
	hometest.Temp(t)
	root := depsGraphFixture(t)

	if code, output := clitest.RunGateArgs(t, root, "deps", "add", "liba", "--dev=true", "--projects", "app"); code != protocolcli.ExitUsage ||
		!strings.Contains(output, "--dev takes no value") {
		t.Fatalf("deps add --dev=true exited %d, want a usage error naming --dev:\n%s", code, output)
	}
	if _, err := os.Stat(filepath.Join(root, "app", devFile)); err == nil {
		t.Fatal("deps add --dev=true ran the deps-edit job")
	}

	if code, output := clitest.RunGateArgs(t, root, "deps", "add", "--dev", "liba", "--projects", "app"); code != 0 {
		t.Fatalf("deps add --dev exited %d:\n%s", code, output)
	}
	if got := strings.Fields(readFile(t, filepath.Join(root, "app", devFile))); strings.Join(got, ",") != "liba" {
		t.Errorf("app/%s = %v, want liba: the job did not receive dev, or received --dev as a module", devFile, got)
	}
	if got := readFile(t, filepath.Join(root, "app", depsFile)); got != "" {
		t.Errorf("app/%s = %q, want it untouched by a dev add", depsFile, got)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
