//go:build linux && (amd64 || arm64)

package machineproc_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
)

// hookTimeoutMs bounds the fixture's hook far beyond the two minutes a test
// waits for its run: a run that ends proves the hook did not wait it out.
const hookTimeoutMs = 600000

// hookTerminalUseFixture is the fixture of terminalUseFixture whose tasks
// write and use no terminal, with a workspace hook, hooks.cli.before, that
// runs the test binary in the terminal-use mode and reports to
// hook-report.txt at the workspace root.
func hookTerminalUseFixture(t *testing.T, mode string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := clitest.WritingCountsFixture(t, 1)
	clitest.WriteFile(t, filepath.Join(root, ".gitignore"), ".putnami\n.gen\nhook-report.txt\n")
	path := filepath.Join(root, "putnami.workspace.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var workspace map[string]json.RawMessage
	if err := json.Unmarshal(data, &workspace); err != nil {
		t.Fatal(err)
	}
	command := `'` + strings.ReplaceAll(exe, `'`, `'\''`) + `' ` + terminalUseArg + ` ` + mode +
		` "$PUTNAMI_WORKSPACE_ROOT/hook-report.txt"`
	quoted, err := json.Marshal(command)
	if err != nil {
		t.Fatal(err)
	}
	workspace["hooks"] = json.RawMessage(fmt.Sprintf(`{"cli":{"before":[%s],"timeoutMs":%d}}`, quoted, hookTimeoutMs))
	data, err = json.Marshal(workspace)
	if err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, path, string(data))
	clitest.RunGit(t, root, "add", "-A")
	clitest.RunGit(t, root, "commit", "-m", "a hook uses the terminal")
	return root
}

// checkHookReport fails t unless the hook wrote want to its report.
func checkHookReport(t *testing.T, root, want string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "hook-report.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(data)); got != want {
		t.Errorf("the hook reported %q, want %q", got, want)
	}
}

// stoppedHookReport is what the run says of a hook that job control stopped.
var stoppedHookReport = []string{"hook hooks.cli.before was stopped by job control", "received SIGTTOU"}

// checkStoppedHookReported fails t unless the run failed and said which hook
// job control stopped, by which signal, and not that it timed out.
func checkStoppedHookReported(t *testing.T, code int, out string) {
	t.Helper()
	if code == 0 {
		t.Fatalf("exit 0 for a hook that job control stopped\n%s", out)
	}
	flat := strings.Join(strings.Fields(stripEscapes(out)), " ")
	if !containsAll(flat, stoppedHookReport...) {
		t.Fatalf("the run did not report the stopped hook and its signal:\n%s", flat)
	}
	if strings.Contains(flat, "timed out") {
		t.Fatalf("the run reported a timeout for a stopped hook:\n%s", flat)
	}
}

// A workspace hook runs in a process group of its own, in the background of
// the CLI's terminal, like a job that is not interactive.

func TestAHookThatSetsTheTerminalAttributesEndsInItsOwnProcess(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "a-background-job-is-never-held-by-its-terminal",
		"a-hook-that-sets-the-terminal-ends-before-its-timeout")
	code, out, root := runInItsOwnProcess(t, hookTerminalUseFixture, "set")
	if code != 0 {
		t.Fatalf("exit %d at the terminal\n%s", code, out)
	}
	checkHookReport(t, root, "set")
}

func TestAHookThatSetsTheTerminalAttributesEndsInAWorker(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "a-background-job-is-never-held-by-its-terminal",
		"a-hook-that-sets-the-terminal-ends-before-its-timeout")
	code, out, root := runInAWorker(t, hookTerminalUseFixture, "set")
	if code != 0 {
		t.Fatalf("exit %d at the terminal\n%s", code, out)
	}
	checkHookReport(t, root, "set")
}

func TestAHookThatReadsTheTerminalFailsToReadItInsteadOfStopping(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "a-background-job-is-never-held-by-its-terminal",
		"a-hook-that-reads-the-terminal-gets-eio")
	code, out, root := runInItsOwnProcess(t, hookTerminalUseFixture, "read")
	if code != 0 {
		t.Fatalf("exit %d at the terminal\n%s", code, out)
	}
	checkHookReport(t, root, "EIO")
}

func TestAHookWhoseProcessRestoresTheStopSignalsIsReportedAsStopped(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "a-background-job-is-never-held-by-its-terminal",
		"a-hook-stopped-by-job-control-is-reported-as-stopped")
	code, out, _ := runInItsOwnProcess(t, hookTerminalUseFixture, "set-default", stoppedHookReport...)
	checkStoppedHookReported(t, code, out)
}

func TestAHookWhoseProcessRestoresTheStopSignalsIsReportedAsStoppedInAWorker(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "a-background-job-is-never-held-by-its-terminal",
		"a-hook-stopped-by-job-control-is-reported-as-stopped")
	code, out, _ := runInAWorker(t, hookTerminalUseFixture, "set-default", stoppedHookReport...)
	checkStoppedHookReported(t, code, out)
}
