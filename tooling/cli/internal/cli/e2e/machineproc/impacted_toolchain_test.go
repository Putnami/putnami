package machineproc_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/lockfile"
	"go.putnami.dev/tooling/cli/internal/machineproc"
)

// toolchainFixture writes a workspace of two projects under an in-workspace
// extension whose test task declares the optional runtime toolchain "tool"
// and whose lint task declares none, with the lock pinning tool at version
// for this host and other as another platform's integrity, and commits it.
func toolchainFixture(t *testing.T, version, other string) string {
	t.Helper()
	root := t.TempDir()
	clitest.WriteFile(t, filepath.Join(root, "putnami.workspace.json"),
		`{"name":"toolchain-fixture","includes":["extension","apps/p000","apps/p001"]}`)
	clitest.WriteFile(t, filepath.Join(root, "extension", "putnami.json"), `{"name":"@fixture/tool"}`)
	clitest.WriteFile(t, filepath.Join(root, "extension", "bin", "tool-runtime"), "#!/bin/sh\nexit 0\n")
	if err := os.Chmod(filepath.Join(root, "extension", "bin", "tool-runtime"), 0o755); err != nil {
		t.Fatal(err)
	}
	enabled := true
	task := func(toolchains []string) extensionproto.TaskDefinition {
		return extensionproto.TaskDefinition{
			Kind: "command", Command: "/bin/sh", Args: []string{"-c", "exit 0"}, TimeoutMs: -1, Toolchains: toolchains,
			Reads:    []extensionproto.ResourceRef{{ID: extensionproto.ResourceIDSources}},
			Cache:    &extensionproto.TaskCachePolicy{Enabled: &enabled, Deterministic: true, NoOutput: true},
			Declares: &extensionproto.TaskDeclaration{},
		}
	}
	manifest := extensionproto.Manifest{
		Name: "@fixture/tool", Version: "1.0.0", CLIContract: protocolcli.CommandKindContract,
		Runtime: &extensionproto.RuntimeDefinition{
			Executable: "bin/tool-runtime",
			Toolchains: map[string]extensionproto.RuntimeToolchain{"tool": {
				Lock: "tool", Optional: true,
				Candidates: []extensionproto.RuntimeToolchainCandidate{{From: extensionproto.RuntimeToolchainCandidatePath, Path: "putnami-fixture-tool-absent"}},
				Probe:      extensionproto.RuntimeToolchainProbe{Args: []string{"--version"}, Expect: "{version}"},
			}},
		},
		Commands: map[string]extensionproto.CommandDefinition{
			"lint": {ActivationFiles: []string{"src.txt"}, Run: []extensionproto.PipelineStep{{ID: "lint", Task: "lint"}}},
			"test": {ActivationFiles: []string{"src.txt"}, Run: []extensionproto.PipelineStep{{ID: "test", Task: "test"}}},
		},
		Tasks: map[string]extensionproto.TaskDefinition{"lint": task(nil), "test": task([]string{"tool"})},
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, filepath.Join(root, "extension", "putnami.extension.json"), string(data))
	for _, project := range []string{"p000", "p001"} {
		clitest.WriteFile(t, filepath.Join(root, "apps", project, "putnami.json"), `{"name":"`+project+`","extensions":["@fixture/tool"]}`)
		clitest.WriteFile(t, filepath.Join(root, "apps", project, "src.txt"), project+"\n")
	}
	clitest.WriteFile(t, filepath.Join(root, ".gitignore"), ".putnami\n.gen\n")
	writeToolLock(t, root, version, other)
	clitest.InitGitRepo(t, root)
	return root
}

// writeToolLock pins tool at version, with one integrity for this host and
// another platform's made of other.
func writeToolLock(t *testing.T, root, version, other string) {
	t.Helper()
	host := runtime.GOOS + "/" + runtime.GOARCH
	foreign := "windows/arm64"
	archive := lockfile.LockArchive{URL: "https://example.test/tool-" + version + ".tar.gz", Format: "tar.gz", Executable: "tool/bin/tool"}
	data, err := lockfile.MarshalLockFile(&lockfile.LockFile{
		Version: 5,
		Toolchains: map[string]lockfile.LockEntry{"tool": {
			Version:     version,
			Archives:    map[string]lockfile.LockArchive{host: archive, foreign: archive},
			Integrities: map[string]string{host: strings.Repeat("c", 64), foreign: strings.Repeat(other, 64)},
		}},
		Extensions: map[string]lockfile.LockEntry{},
		Templates:  map[string]lockfile.LockEntry{},
	})
	if err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, filepath.Join(root, "putnami.lock.json"), string(data))
}

// selectionLines keeps the lines an impacted run prints about its selection.
func selectionLines(out string) []string {
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "  --impacted:") || strings.HasPrefix(line, "    putnami.lock.json") {
			lines = append(lines, strings.TrimRight(line, " "))
		}
	}
	return lines
}

// TestAToolchainPinMoveSelectsTheSameTasksThroughTheMachineProcess moves the
// pin of a toolchain one task declares, then moves only another platform's
// archive, and runs the same impacted request through a worker and in its
// own process after each: both select the same projects, with the same
// tasks, and give the same results.
func TestAToolchainPinMoveSelectsTheSameTasksThroughTheMachineProcess(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-toolchain-pin-move-selects-the-same-tasks-through-the-machine-process")
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("the machine process runs on Linux and macOS only")
	}
	clitest.RequireShell(t)
	clitest.UnsetHostRunEnvironment(t)
	root := toolchainFixture(t, "1.0.0", "a")
	startSupervisor(t)

	rounds := []struct {
		name, version, other string
		want                 []string
	}{
		{"the pin moved", "1.1.0", "a", []string{
			"  --impacted: the lock moved toolchain pins: @fixture/tool re-keys its tasks that declare tool.",
			"    putnami.lock.json → /apps/p000  [toolchain-pin @fixture/tool]",
		}},
		{"another platform's archive moved", "1.0.0", "b", nil},
	}
	args := []string{"lint,test", "--impacted", "--baseline", "main", "--verbose"}
	for _, round := range rounds {
		writeToolLock(t, root, round.version, round.other)
		t.Setenv(machineproc.Env, "off")
		offCode, offOut := clitest.RunGateArgs(t, root, args...)
		off := latestTasks(t, root)

		before, _ := workerRuns(t)
		t.Setenv(machineproc.Env, "on")
		onCode, onOut := clitest.RunGateArgs(t, root, args...)
		on := latestTasks(t, root)
		if after, _ := workerRuns(t); after-before != 1 {
			t.Fatalf("%s: the worker served %d runs, want 1 (last run in its own process: %+v)\n%s", round.name, after-before, machineproc.ReadLastLocal(), onOut)
		}

		if offCode != 0 || onCode != 0 {
			t.Fatalf("%s: exit %d in its own process, %d through the worker\n%s\n%s", round.name, offCode, onCode, offOut, onOut)
		}
		offLines, onLines := selectionLines(offOut), selectionLines(onOut)
		if got, want := strings.Join(onLines, "\n"), strings.Join(offLines, "\n"); got != want {
			t.Errorf("%s: selections differ\nthrough the worker:\n%s\nin its own process:\n%s", round.name, got, want)
		}
		for _, line := range round.want {
			if !strings.Contains(strings.Join(offLines, "\n"), line) {
				t.Errorf("%s: selection lacks %q:\n%s", round.name, line, strings.Join(offLines, "\n"))
			}
		}
		if round.want == nil {
			for _, out := range []string{offOut, onOut} {
				if strings.Contains(out, "toolchain-pin") || !strings.Contains(out, "No impacted projects found") {
					t.Errorf("%s: a move no key holds selected something:\n%s", round.name, out)
				}
			}
		}
		if got, want := strings.Join(normalize(on), "\n"), strings.Join(normalize(off), "\n"); got != want {
			t.Errorf("%s: tasks differ\nthrough the worker:\n%s\nin its own process:\n%s", round.name, got, want)
		}
	}
}
