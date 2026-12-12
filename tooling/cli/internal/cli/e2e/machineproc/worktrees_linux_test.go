package machineproc_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	"go.putnami.dev/tooling/cli/internal/machineproc"
)

// TestTwoWorktreesWithDifferentChangesRunAtOnce serves two worktrees of the
// counts fixture at once, each with a change of its own: the second one's
// build tasks wait for a gate file, so its run is still served when the
// first one's returns. The first run returns while the second is served, and
// its worker starts no settling run until the second run returned: a
// settling run computes on the machine's CPU, which the other worktree's run
// is using. Once the second run returned, the first worktree's run is
// settled. Each run gives the tasks, keys and outcomes a run in its own
// process gives on the same tree. The test counts runs and settling runs; it
// measures no time.
func TestTwoWorktreesWithDifferentChangesRunAtOnce(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "single-engine", "two-worktrees-with-different-changes-run-at-once")
	clitest.RequireShell(t)
	clitest.UnsetHostRunEnvironment(t)
	aHomeOfItsOwn(t)
	gate := filepath.Join(t.TempDir(), "gate")
	first, second := worktreeFixture(t, ""), worktreeFixture(t, gate)
	args := []string{"lint,test,build", "--all"}
	startSupervisor(t)
	local := func(root string) []string {
		t.Helper()
		t.Setenv(machineproc.Env, "off")
		if code, out := clitest.RunGateArgs(t, root, args...); code != 0 {
			t.Fatalf("%s: exit %d in its own process\n%s", root, code, out)
		}
		return latestTasks(t, root)
	}
	// Each worktree's tree is settled in its own process, then changed in a
	// project of its own.
	writeGate(t, gate)
	local(first)
	local(second)
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, filepath.Join(first, "apps", "p001", "src.txt"), "p001 edited in the first worktree\n")
	clitest.WriteFile(t, filepath.Join(second, "apps", "p000", "src.txt"), "p000 edited in the second worktree\n")

	t.Setenv(machineproc.Env, "on")
	t.Setenv(machineproc.SettleEnv, "on")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The second worktree's run is a CLI in a process of its own, whose
	// output is a file. It is not settled, so that every settling run the
	// workers record is the first worktree's.
	output, err := os.Create(filepath.Join(t.TempDir(), "second.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = output.Close() })
	cmd := exec.Command(exe, cliArg, "lint,test,build", "--all")
	cmd.Dir = second
	cmd.Env = append(os.Environ(), machineproc.SettleEnv+"=off")
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	exited := make(chan struct{})
	go func() { waited <- cmd.Wait(); close(exited) }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
	})
	busyWorker(t)

	code, out := clitest.RunGateArgs(t, first, args...)
	if code != 0 {
		t.Fatalf("the first worktree's run: exit %d\n%s", code, out)
	}
	if d := awaitMemoryDecision(t, "the first worktree's run"); d.Root != first {
		t.Fatalf("the last request a worker served is %s's, want the first worktree's", d.Root)
	}
	firstTasks := latestTasks(t, first)
	select {
	case err := <-waited:
		data, _ := os.ReadFile(output.Name())
		t.Fatalf("the second worktree's run returned before its gate opened (%v): the runs did not overlap\n%s", err, data)
	default:
	}
	// The first worktree's worker owes a settling run, which starts a margin
	// after its run returned when no other run is served. None starts while
	// the second worktree's run is.
	for watch := time.Now().Add(2*fileindex.Margin + time.Second); time.Now().Before(watch); time.Sleep(50 * time.Millisecond) {
		if d := machineproc.ReadLastSettle(); d != nil {
			t.Fatalf("a settling run of %s while the second worktree's run is served: %+v", d.Root, d)
		}
	}

	writeGate(t, gate)
	select {
	case err := <-waited:
		if err != nil {
			data, _ := os.ReadFile(output.Name())
			t.Fatalf("the second worktree's run: %v\n%s", err, data)
		}
	case <-time.After(2 * time.Minute):
		t.Fatal("the second worktree's run did not return once its gate opened")
	}
	if last := machineproc.ReadLastLocal(); last != nil {
		t.Fatalf("a run ran in its own process: %+v", last)
	}
	secondTasks := latestTasks(t, second)
	if d := awaitSettled(t, "once the second worktree's run returned"); d.Root != first || d.Kept != "kept" {
		t.Fatalf("the settling run once no other run is served: %+v, want the first worktree's, kept", d)
	}

	for _, c := range []struct {
		name, root string
		served     []string
	}{{"the first worktree", first, firstTasks}, {"the second worktree", second, secondTasks}} {
		own := local(c.root)
		if got, want := strings.Join(normalize(c.served), "\n"), strings.Join(normalize(own), "\n"); got != want || len(own) != 6 {
			t.Errorf("%s: tasks differ, or are not the 6 asked\nthrough its worker:\n%s\nin its own process:\n%s", c.name, got, want)
		}
	}
}

// worktreeFixture is the counts fixture as a committed worktree. With a gate,
// its build tasks wait until the gate file exists.
func worktreeFixture(t *testing.T, gate string) string {
	t.Helper()
	root := clitest.WritingCountsFixture(t, 2)
	clitest.WriteFile(t, filepath.Join(root, ".gitignore"), ".putnami\n.gen\n")
	if gate != "" {
		path := filepath.Join(root, "extension", "putnami.extension.json")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var manifest, tasks, build map[string]json.RawMessage
		unmarshal := func(raw []byte, into *map[string]json.RawMessage) {
			t.Helper()
			if err := json.Unmarshal(raw, into); err != nil {
				t.Fatal(err)
			}
		}
		remarshal := func(v any) json.RawMessage {
			t.Helper()
			out, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			return out
		}
		unmarshal(data, &manifest)
		unmarshal(manifest["tasks"], &tasks)
		unmarshal(tasks["build"], &build)
		build["args"] = remarshal([]string{"-c", `while [ ! -e "$2" ]; do sleep 0.05; done; printf '%s\n' "$0" > "$1"`, "build", "{outputRoot}/report.txt", gate})
		tasks["build"] = remarshal(build)
		manifest["tasks"] = remarshal(tasks)
		data = remarshal(manifest)
		clitest.WriteFile(t, path, string(data))
	}
	clitest.RunGit(t, root, "add", "-A")
	clitest.RunGit(t, root, "commit", "-m", "the worktree")
	// The worker's watcher reaches its sync point through the worktree's
	// .putnami directory, which the first run would otherwise create.
	if err := os.MkdirAll(filepath.Join(root, ".putnami"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func writeGate(t *testing.T, gate string) {
	t.Helper()
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}
