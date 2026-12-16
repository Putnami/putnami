package orchestration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// parseTaskEnds returns the task:end records of a --output=jsonl stream.
func parseTaskEnds(out string) []*protocolcli.TaskRecord {
	var ends []*protocolcli.TaskRecord
	for _, line := range strings.Split(out, "\n") {
		var record protocolcli.SessionStreamRecord
		if line = strings.TrimSpace(line); !strings.HasPrefix(line, "{") || json.Unmarshal([]byte(line), &record) != nil ||
			record.Record != protocolcli.RecordTaskEnd || record.Task == nil {
			continue
		}
		ends = append(ends, record.Task)
	}
	return ends
}

// A source the key of a cached task cannot read fails that task before it
// runs, naming the file and the error, after a run that stored its entry:
// the run exits non-zero, the task neither executes nor restores the entry,
// and the other project's task does not execute again.
func TestAnUnreadableInputFailsTheRunNamingThePath(t *testing.T) {
	repotest.Require(t)
	proves := keepFragmentDir(t)
	clitest.RequireShell(t)
	if _, err := os.Stat("/proc/self/mem"); err != nil {
		t.Skipf("no /proc/self/mem: %v", err)
	}
	tc := extensionCase{name: "unreadable-input", tools: []string{"sh"}, files: environmentFiles}
	t.Setenv("HOME", t.TempDir())
	root := prepareExtensionCase(t, t.TempDir(), tc)
	if code, out, _ := taskEnds(t, root, "build", "--all", "--max-parallel", "1"); code != 0 {
		t.Fatalf("the readable run exit %d:\n%s", code, out)
	}
	// Every user, root included, opens /proc/self/mem, and none reads it at
	// offset 0.
	link := filepath.Join(root, "lib", "broken.c")
	if err := os.Symlink("/proc/self/mem", link); err != nil {
		t.Fatal(err)
	}
	code, out, ends := taskEnds(t, root, "build", "--all", "--max-parallel", "1")
	if code == 0 {
		t.Fatalf("a run with an unreadable source exited 0:\n%s", out)
	}
	lib, plain := ends["lib"], ends["plain"]
	if lib == nil || lib.Status != "failed" || lib.Error == nil || lib.ExecutionID != "" || lib.Reuse != protocolcli.TaskReuseNone {
		t.Fatalf("the task with the unreadable source was not failed unexecuted: %+v\n%s", lib, out)
	}
	for _, want := range []string{"read the key input " + link, "input/output error"} {
		if !strings.Contains(lib.Error.Message, want) {
			t.Errorf("the failure %q does not name %q", lib.Error.Message, want)
		}
	}
	// The other project's task is served, or canceled when the failure ends
	// the run first; it never executes again.
	if plain != nil && plain.ExecutionID != "" {
		t.Errorf("the other project's task executed again: %+v", plain)
	}
	if !t.Failed() {
		proves("cli/task-key-failures", "a-key-that-cannot-be-computed-fails-the-task", "an-unreadable-input-fails-the-run-naming-the-path")
	}
}

// taskEnds returns the terminal records of a `putnami` run with
// --output=jsonl, by project, whatever its exit code.
func taskEnds(t *testing.T, root string, args ...string) (int, string, map[string]*protocolcli.TaskRecord) {
	t.Helper()
	code, out := clitest.RunGateArgs(t, root, append(args, "--output=jsonl")...)
	ends := map[string]*protocolcli.TaskRecord{}
	for _, record := range parseTaskEnds(out) {
		ends[record.Identity.Project.Name] = record
	}
	return code, out, ends
}
