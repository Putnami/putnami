package machineproc_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/machineproc"
)

// rootShareFixture writes and commits a workspace of the projects named, under
// an in-workspace extension whose probe answers each directory under apps
// with deps.lock among its watchedFiles, p002 depending on p001, and whose
// runtime answers the root-share call: a project's share of deps.lock is the
// hex of its lines, those that start with its name, padded to a digest, and
// a deps.lock that holds an "anything" line is unattributed as a whole.
func rootShareFixture(t *testing.T, projects ...string) string {
	t.Helper()
	root := t.TempDir()
	includes := []string{"extension"}
	for _, project := range projects {
		includes = append(includes, "apps/"+project)
		writeRootShareProject(t, root, project)
	}
	data, err := json.Marshal(rootShareWorkspaceDocument{Name: "root-share-fixture", Includes: includes})
	if err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, filepath.Join(root, "putnami.workspace.json"), string(data))
	clitest.WriteFile(t, filepath.Join(root, "extension", "putnami.json"), `{"name":"@fixture/lock"}`)
	enabled := true
	task := extensionproto.TaskDefinition{
		Kind: "command", Command: "/bin/sh", Args: []string{"-c", "exit 0"}, TimeoutMs: -1,
		Reads:    []extensionproto.ResourceRef{{ID: extensionproto.ResourceIDSources}},
		Cache:    &extensionproto.TaskCachePolicy{Enabled: &enabled, Deterministic: true, NoOutput: true},
		Declares: &extensionproto.TaskDeclaration{},
	}
	manifest := extensionproto.Manifest{
		Name: "@fixture/lock", Version: "1.0.0", CLIContract: protocolcli.CommandKindContract,
		Runtime: &extensionproto.RuntimeDefinition{Executable: "bin/runtime"},
		Workspace: &extensionproto.WorkspaceAdapter{
			Markers: []string{"src.txt"}, Inputs: []string{"src.txt"}, RootShares: []string{"deps.lock"},
		},
		Commands: map[string]extensionproto.CommandDefinition{
			"test": {ActivationFiles: []string{"src.txt"}, Run: []extensionproto.PipelineStep{{ID: "test", Task: "test"}}},
		},
		Tasks: map[string]extensionproto.TaskDefinition{"test": task},
	}
	data, err = json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, filepath.Join(root, "extension", "putnami.extension.json"), string(data))
	clitest.WriteFile(t, filepath.Join(root, "extension", "bin", "runtime"), fmt.Sprintf(`#!/bin/sh
if [ "$1" = "__putnami" ] && [ "$2" = "runtime-info" ]; then
  printf '%%s\n' '{"extension":"@fixture/lock","version":"1.0.0","platform":"%s/%s","cliContract":4,"runtimeProtocol":2,"runtimeABI":1}'
  exit 0
fi
if [ "$1" = "__putnami" ] && [ "$2" = "workspace-probe" ]; then
  cat >/dev/null
  printf '{"version":%d,"extension":"@fixture/lock","projects":['
  separator=""
  for dir in apps/*; do
    edge=""
    if [ "$dir" = "apps/p002" ]; then edge=',"dependencies":["apps/p001"]'; fi
    printf '%%s{"path":"%%s","watchedFiles":["deps.lock"]%%s}' "$separator" "$dir" "$edge"
    separator=","
  done
  printf ']}\n'
  exit 0
fi
if [ "$1" = "__putnami" ] && [ "$2" = "root-share" ]; then
  request=$(cat)
  content=$(printf '%%s' "$request" | sed -n 's/.*"content":"\([^"]*\)".*/\1/p' | base64 -d)
  projects=$(printf '%%s' "$request" | sed -n 's/.*"projects":\[\([^]]*\)\].*/\1/p' | tr -d '"' | tr ',' ' ')
  if printf '%%s\n' "$content" | grep -q '^anything$'; then
    printf '{"version":%d,"extension":"@fixture/lock","files":[{"path":"deps.lock","unattributed":"deps.lock: an unknown member changed"}]}\n'
    exit 0
  fi
  printf '{"version":%d,"extension":"@fixture/lock","files":[{"path":"deps.lock","shares":['
  separator=""
  for project in $projects; do
    lines=$(printf '%%s\n' "$content" | grep "^${project#apps/} " || true)
    hex=$(printf 'x%%s' "$lines" | od -An -tx1 | tr -d ' \n')
    digest=$(printf '%%s%%064d' "$hex" 0 | cut -c1-64)
    printf '%%s{"project":"%%s","digest":"%%s"}' "$separator" "$project" "$digest"
    separator=","
  done
  printf ']}]}\n'
  exit 0
fi
exit 2
`, runtime.GOOS, runtime.GOARCH, wsproto.ProbeProtocolVersion, wsproto.RootShareProtocolVersion, wsproto.RootShareProtocolVersion))
	if err := os.Chmod(filepath.Join(root, "extension", "bin", "runtime"), 0o755); err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, filepath.Join(root, "deps.lock"), "base\n")
	clitest.WriteFile(t, filepath.Join(root, ".gitignore"), ".putnami\n.gen\n")
	clitest.InitGitRepo(t, root)
	return root
}

// rootShareWorkspaceDocument is the fixture's putnami.workspace.json.
type rootShareWorkspaceDocument struct {
	Name     string   `json:"name"`
	Includes []string `json:"includes"`
}

// writeRootShareProject writes one project of the fixture under apps.
func writeRootShareProject(t *testing.T, root, project string) {
	t.Helper()
	clitest.WriteFile(t, filepath.Join(root, "apps", project, "putnami.json"), `{"name":"`+project+`","extensions":["@fixture/lock"]}`)
	clitest.WriteFile(t, filepath.Join(root, "apps", project, "src.txt"), project+"\n")
}

// keyedAndRun splits the latest session's tasks into the projects it keyed
// and the projects whose task ran.
func keyedAndRun(tasks []string) (keyed, ran []string) {
	for _, task := range tasks {
		fields := strings.Fields(task)
		var identity struct {
			Project struct {
				Name string `json:"name"`
			} `json:"project"`
		}
		if json.Unmarshal([]byte(fields[0]), &identity) != nil {
			continue
		}
		keyed = append(keyed, identity.Project.Name)
		if len(fields) >= 3 && fields[2] == "success" {
			ran = append(ran, identity.Project.Name)
		}
	}
	slices.Sort(keyed)
	slices.Sort(ran)
	return keyed, ran
}

// TestARootFileChangeKeysAndRunsOnlyWhatItReaches changes a lockfile every
// project watches, as a dependency added to one project, then a project
// added, does: through a worker and in its own process, the impacted run keys
// and runs only the projects whose share of the lockfile moved and their
// dependents. A file the provider cannot share out keeps every project, and
// the run says why.
func TestARootFileChangeKeysAndRunsOnlyWhatItReaches(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-root-file-comparison",
		"a-root-file-change-keys-and-runs-only-what-it-reaches-with-and-without-the-machine-process")
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-root-file-comparison",
		"a-project-without-a-share-on-either-side-is-selected-and-the-run-says-why")
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("the machine process runs on Linux and macOS only")
	}
	clitest.RequireShell(t)
	clitest.UnsetHostRunEnvironment(t)
	aHomeOfItsOwn(t)
	root := rootShareFixture(t, "p000", "p001", "p002", "p003")
	startSupervisor(t)

	rounds := []struct {
		name  string
		write func(t *testing.T)
		want  []string
		says  string
	}{
		{
			name:  "a dependency added to one project",
			write: func(t *testing.T) { clitest.WriteFile(t, filepath.Join(root, "deps.lock"), "base\np001 dependency\n") },
			want:  []string{"p001", "p002"},
			says:  "  --impacted: deps.lock changed: @fixture/lock finds the share of 1 of the 4 project(s) it watches it for moved.",
		},
		{
			name:  "a file it cannot share out",
			write: func(t *testing.T) { clitest.WriteFile(t, filepath.Join(root, "deps.lock"), "base\nanything\n") },
			want:  []string{"p000", "p001", "p002", "p003"},
			says:  "  --impacted: deps.lock changed: @fixture/lock keeps the 4 project(s) it watches it for (deps.lock: an unknown member changed).",
		},
		{
			name: "a project added",
			write: func(t *testing.T) {
				clitest.WriteFile(t, filepath.Join(root, "deps.lock"), "base\n")
				writeRootShareProject(t, root, "p004")
				data, err := json.Marshal(rootShareWorkspaceDocument{Name: "root-share-fixture", Includes: []string{
					"extension", "apps/p000", "apps/p001", "apps/p002", "apps/p003", "apps/p004",
				}})
				if err != nil {
					t.Fatal(err)
				}
				clitest.WriteFile(t, filepath.Join(root, "putnami.workspace.json"), string(data))
				clitest.WriteFile(t, filepath.Join(root, "deps.lock"), "base\np004 entry\n")
			},
			want: []string{"p004"},
			says: "  --impacted: deps.lock changed: @fixture/lock finds the share of 1 of the 5 project(s) it watches it for moved.",
		},
	}
	args := []string{"test", "--impacted", "--baseline", "main", "--verbose"}
	for _, round := range rounds {
		round.write(t)
		results := map[string][]string{}
		for _, mode := range []string{"off", "on"} {
			before, _ := workerRuns(t)
			t.Setenv(machineproc.Env, mode)
			code, out := clitest.RunGateArgs(t, root, args...)
			if code != 0 {
				t.Fatalf("%s (machine %s): exit %d\n%s", round.name, mode, code, out)
			}
			if after, _ := workerRuns(t); mode == "on" && after-before != 1 {
				t.Fatalf("%s: the worker served %d runs, want 1\n%s", round.name, after-before, out)
			}
			if !strings.Contains(out, round.says) {
				t.Errorf("%s (machine %s): the run does not say %q:\n%s", round.name, mode, round.says, out)
			}
			keyed, ran := keyedAndRun(latestTasks(t, root))
			if !slices.Equal(keyed, round.want) {
				t.Errorf("%s (machine %s): keyed %v, want %v", round.name, mode, keyed, round.want)
			}
			for _, project := range ran {
				if !slices.Contains(round.want, project) {
					t.Errorf("%s (machine %s): ran %v, want only some of %v", round.name, mode, ran, round.want)
				}
			}
			results[mode] = normalize(latestTasks(t, root))
		}
		if got, want := strings.Join(results["on"], "\n"), strings.Join(results["off"], "\n"); got != want {
			t.Errorf("%s: tasks differ\nthrough the worker:\n%s\nin its own process:\n%s", round.name, got, want)
		}
	}
}
