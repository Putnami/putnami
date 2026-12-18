// Package routedrift drives a build after a route change through the real
// CLI: the build regenerates the project's committed route inventory, which
// declares drift `fail`, and passes the first time on a developer's machine.
// These tests swap the process streams and the working directory, so they run
// in their own test binary.
package routedrift

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
)

func TestMain(m *testing.M) {
	os.Exit(clitest.Main(m))
}

// routes is a committed route inventory holding the given paths.
func routes(paths ...string) string {
	return `{"protocol":"putnami.http-routes.v1","routes":["` + strings.Join(paths, `","`) + `"]}` + "\n"
}

// routeWorkspace writes a workspace whose one project, app, builds with a
// local extension: its build regenerates schema/http-routes.json from the
// routes app/routes.json declares, as a framework's route producer does, and
// appends a line to runs.log at the workspace root on each execution. The
// inventory is a committed output with drift `fail`, as the TypeScript and Go
// extensions declare it.
func routeWorkspace(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, filepath.Join(root, "putnami.workspace.json"), `{"name":"route-drift","includes":["extension","app"]}`)
	clitest.WriteFile(t, filepath.Join(root, "extension", "putnami.json"), `{"name":"@fixture/routes"}`)
	clitest.WriteFile(t, filepath.Join(root, "app", "putnami.json"), `{"name":"app","extensions":["@fixture/routes"]}`)
	clitest.WriteFile(t, filepath.Join(root, "app", "build.project"), "")
	clitest.WriteFile(t, filepath.Join(root, "app", "routes.json"), routes("/items"))
	clitest.WriteFile(t, filepath.Join(root, "app", "schema", "http-routes.json"), routes("/items"))
	disabled := false
	manifest := extensionproto.Manifest{
		Name: "@fixture/routes", Version: "1.0.0", CLIContract: protocolcli.CurrentContract,
		Commands: map[string]extensionproto.CommandDefinition{"build": {
			ActivationFiles: []string{"build.project"},
			Run:             []extensionproto.PipelineStep{{ID: "generate", Task: "build-generate"}},
		}},
		Tasks: map[string]extensionproto.TaskDefinition{"build-generate": {
			Kind: "command", Command: "/bin/sh",
			Args:      []string{"-c", "mkdir -p schema && cp routes.json schema/http-routes.json && echo run >> ../runs.log"},
			Cache:     &extensionproto.TaskCachePolicy{Enabled: &disabled},
			TimeoutMs: -1,
			Declares: &extensionproto.TaskDeclaration{Outputs: map[string]extensionproto.DeclaredOutput{
				"httpRoutes": {
					Kind: extensionproto.OutputKindFile, Root: extensionproto.OutputRootProject,
					Path: "schema/http-routes.json", OptionalEmpty: true, Drift: extensionproto.OutputDriftFail,
				},
			}},
		}},
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, filepath.Join(root, "extension", "putnami.extension.json"), string(data))
	return root
}

type tree struct {
	Dirty   bool   `json:"dirty"`
	HeadSHA string `json:"headSHA"`
}

// sessionTree returns the tree the latest session recorded, or nil.
func sessionTree(t *testing.T, root string) *tree {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, ".putnami", "sessions", "latest", "session.json"))
	if err != nil {
		t.Fatalf("read the run's session: %v", err)
	}
	var session struct {
		Tree *tree `json:"tree"`
	}
	if err := json.Unmarshal(data, &session); err != nil {
		t.Fatal(err)
	}
	return session.Tree
}

// TestARouteChangeBuildsOnce is the acceptance of a route change on a
// developer's machine: the build after a new route regenerates the committed
// inventory, runs once, passes, and asks for the commit of the refreshed file.
// CI and --fail-on-drift keep failing on the same drift.
func TestARouteChangeBuildsOnce(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "generated-output-drift", "a-route-change-builds-once")
	clitest.RequireShell(t)
	t.Setenv("PUTNAMI_NO_AUTO_INSTALL", "1")
	t.Setenv("DO_NOT_TRACK", "1")
	t.Setenv("CI", "")
	t.Setenv("PUTNAMI_STORE_DIR", filepath.Join(t.TempDir(), "store"))
	root := routeWorkspace(t)
	inventory := filepath.Join(root, "app", "schema", "http-routes.json")
	runsLog := filepath.Join(root, "runs.log")

	// A new route, committed with the inventory it left stale.
	clitest.WriteFile(t, filepath.Join(root, "app", "routes.json"), routes("/items", "/items/:id"))
	clitest.WriteFile(t, filepath.Join(root, ".gitignore"), ".putnami\nruns.log\n")
	clitest.InitGitRepo(t, root)
	code, out := clitest.RunGateArgs(t, root, "build", "--all", "--output", "text")
	if code != 0 {
		t.Fatalf("the build after a route change exit %d, want it to pass the first time:\n%s", code, out)
	}
	if got, err := os.ReadFile(inventory); err != nil || string(got) != routes("/items", "/items/:id") {
		t.Fatalf("http-routes.json = %q (%v), want the new route", got, err)
	}
	if got, _ := os.ReadFile(runsLog); strings.Count(string(got), "run") != 1 {
		t.Fatalf("the build ran its generation %d times, want once:\n%s", strings.Count(string(got), "run"), out)
	}
	if strings.Contains(out, "running build again") {
		t.Fatalf("the build ran again:\n%s", out)
	}
	if !strings.Contains(out, "warning: generated output \"httpRoutes\" at app/schema/http-routes.json") || !strings.Contains(out, "commit them") {
		t.Fatalf("the build did not ask for the commit of the refreshed inventory:\n%s", out)
	}

	// The run proved neither the committed tree CI fails on nor the one it
	// left behind: its session records no tree, and no successful-run marker
	// claims HEAD. Once the refreshed inventory is committed, the next build
	// passes on that tree and records it.
	if tree := sessionTree(t, root); tree != nil {
		t.Fatalf("the warned run recorded the tree %+v, want none", tree)
	}
	if _, err := os.Stat(filepath.Join(root, ".putnami", "sessions", "last-build.json")); !os.IsNotExist(err) {
		t.Fatalf("the warned run recorded a successful-run marker (%v)", err)
	}
	clitest.RunGit(t, root, "add", "-A")
	clitest.RunGit(t, root, "commit", "-m", "refresh the route inventory")
	head := strings.TrimSpace(clitest.GitOutput(t, root, "rev-parse", "HEAD"))
	if code, out := clitest.RunGateArgs(t, root, "build", "--all", "--output", "text"); code != 0 || strings.Contains(out, "warning: generated output") {
		t.Fatalf("the build on the committed inventory exit %d, want a clean pass:\n%s", code, out)
	}
	if tree := sessionTree(t, root); tree == nil || tree.Dirty || tree.HeadSHA != head {
		t.Fatalf("the clean run recorded the tree %+v, want the clean tree at %s", tree, head)
	}
	if _, err := os.Stat(filepath.Join(root, ".putnami", "sessions", "last-build.json")); err != nil {
		t.Fatalf("the clean run recorded no successful-run marker: %v", err)
	}
	_ = os.WriteFile(runsLog, []byte("run\n"), 0o644)

	// CI and --fail-on-drift keep the failure on the same drift.
	for _, test := range []struct {
		name string
		ci   string
		args []string
	}{
		{"ci", "true", nil},
		{"--fail-on-drift", "", []string{"--fail-on-drift"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("CI", test.ci)
			clitest.WriteFile(t, inventory, routes("/items"))
			args := append([]string{"build", "--projects", "app", "--output", "text"}, test.args...)
			code, out := clitest.RunGateArgs(t, root, args...)
			if code == 0 || !strings.Contains(out, "error: generated output \"httpRoutes\" at app/schema/http-routes.json differs") {
				t.Fatalf("exit %d, want the drift failure:\n%s", code, out)
			}
			if got, _ := os.ReadFile(runsLog); strings.Count(string(got), "run") != 2 {
				t.Fatalf("the generation ran %d times in all, want once more and no run again:\n%s", strings.Count(string(got), "run"), out)
			}
			_ = os.Remove(runsLog)
			_ = os.WriteFile(runsLog, []byte("run\n"), 0o644)
		})
	}
}
