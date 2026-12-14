package engine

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
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// unavailableServiceScript is a cached task that counts its runs and, while
// the marker file outside the workspace exists, reports that the service its
// result depends on did not answer. The marker is no input of its key.
const unavailableServiceScript = `#!/bin/sh
echo run >> "$1"
if [ -f "$2" ]; then
  printf '%s\n' '{"v":2,"type":"diagnostic","severity":"warning","code":"service-unavailable","message":"1 suite(s) skipped because their test database did not answer"}'
fi
: > out.txt
`

// unavailableServiceFixture writes a workspace whose app project builds with
// that task, and returns its root, the run log and the marker path.
func unavailableServiceFixture(t *testing.T) (root, runs, marker string) {
	t.Helper()
	root = rootWithoutRepository(t)
	tools := t.TempDir()
	script := filepath.Join(tools, "check.sh")
	runs, marker = filepath.Join(tools, "runs"), filepath.Join(tools, "service-down")
	write := func(path string, data []byte, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, mode); err != nil {
			t.Fatal(err)
		}
	}
	write(script, []byte(unavailableServiceScript), 0o755)
	enabled := true
	manifest, err := json.Marshal(extensionproto.Manifest{
		Name: "@test/check", Version: "1.0.0", CLIContract: protocolcli.EnvironmentContract,
		Commands: map[string]extensionproto.CommandDefinition{
			"build": {Run: []extensionproto.PipelineStep{{ID: "build", Task: "check"}}},
		},
		Tasks: map[string]extensionproto.TaskDefinition{
			"check": {
				Kind: "command", Command: script, Args: []string{runs, marker}, Cwd: "{projectRoot}",
				Inputs: map[string]extensionproto.TaskInputPort{"sources": {From: "project", Files: []string{"src.txt"}}},
				Cache:  &extensionproto.TaskCachePolicy{Enabled: &enabled},
				Declares: &extensionproto.TaskDeclaration{Outputs: map[string]extensionproto.DeclaredOutput{
					"out": {Kind: extensionproto.OutputKindFile, Root: extensionproto.OutputRootProject, Path: "out.txt"},
				}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(root, "putnami.workspace.json"), []byte(`{"name":"unavailable-service","includes":["app","extension"]}`), 0o644)
	write(filepath.Join(root, "app", "putnami.json"), []byte(`{"name":"app","extensions":["/extension"]}`), 0o644)
	write(filepath.Join(root, "app", "src.txt"), []byte("source\n"), 0o644)
	write(filepath.Join(root, "extension", "putnami.json"), []byte(`{"name":"@test/check"}`), 0o644)
	write(filepath.Join(root, "extension", "putnami.extension.json"), manifest, 0o644)
	workspace.InvalidateLoadCache(root)
	return root, runs, marker
}

// TestARunAfterAnUnavailableServiceExecutesTheTaskAgain runs a cached task
// while the service it depends on does not answer, then while it answers,
// then unchanged: the first result is not cached, so the second run executes
// the task; the second result is cached, so the third run serves it.
func TestARunAfterAnUnavailableServiceExecutesTheTaskAgain(t *testing.T) {
	spectest.Proves(t, "cli/unavailable-service-results", "a-result-that-names-an-unavailable-service-is-not-cached",
		"a-run-after-an-unavailable-service-executes-the-task-again")
	if runtime.GOOS == "windows" {
		t.Skip("the fixture task is a POSIX shell script")
	}
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("the fixture task runs through /bin/sh")
	}
	t.Setenv("PUTNAMI_STORE_DIR", filepath.Join(t.TempDir(), "store"))
	t.Setenv(scheduler.RecordSessionsWholeEnv, "")
	t.Setenv(protocolcli.SessionReporterEnv, "")
	t.Setenv(protocolcli.LogReporterEnv, "")
	root, runs, marker := unavailableServiceFixture(t)
	count := func() int {
		t.Helper()
		data, err := os.ReadFile(runs)
		if err != nil {
			return 0
		}
		return strings.Count(string(data), "run\n")
	}
	build := func(name string, wantRuns, wantHits int) {
		t.Helper()
		code, stderr, session := buildOnce(t, root)
		if code != ExitSuccess || count() != wantRuns || session.Run.Reuse.LocalCache != wantHits {
			t.Fatalf("%s = exit %d, %d run(s), %d hit(s) (stderr %q), want a success with %d run(s) and %d hit(s)",
				name, code, count(), session.Run.Reuse.LocalCache, stderr, wantRuns, wantHits)
		}
	}

	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	build("the run while the service does not answer", 1, 0)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	build("the run after the service answers", 2, 0)
	build("the unchanged run", 2, 1)
}
