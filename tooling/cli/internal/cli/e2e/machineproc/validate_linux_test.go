//go:build linux

package machineproc_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	protocolcli "go.putnami.dev/protocol/cli"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	"go.putnami.dev/tooling/cli/internal/machineproc"
)

// validateFixture writes a workspace of two projects whose extension runs a
// cached check under validate, and, once for the workspace under
// validate-workspace, which validate also runs, a cached step that reads the
// change history since the run's impacted baseline and the proposed squash
// message, as the breaking marker of @putnami/sdd does (contract 36).
func validateFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	includes := []string{"extension"}
	for _, project := range []string{"p000", "p001"} {
		includes = append(includes, "apps/"+project)
		clitest.WriteFile(t, filepath.Join(root, "apps", project, "putnami.json"), `{"name":"`+project+`","extensions":["@fixture/validate"]}`)
		clitest.WriteFile(t, filepath.Join(root, "apps", project, "src.txt"), project+"\n")
	}
	workspace, err := json.Marshal(struct {
		Name       string   `json:"name"`
		Includes   []string `json:"includes"`
		Extensions []string `json:"extensions"`
	}{"validate-fixture", includes, []string{"@fixture/validate"}})
	if err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, filepath.Join(root, "putnami.workspace.json"), string(workspace))
	clitest.WriteFile(t, filepath.Join(root, "extension", "putnami.json"), `{"name":"@fixture/validate"}`)
	enabled := true
	task := func(inputs map[string]extensionproto.TaskInputPort) extensionproto.TaskDefinition {
		return extensionproto.TaskDefinition{
			Kind: "command", Command: "/bin/sh", Args: []string{"-c", "exit 0"}, TimeoutMs: -1,
			Inputs:   inputs,
			Reads:    []extensionproto.ResourceRef{{ID: extensionproto.ResourceIDSources}},
			Cache:    &extensionproto.TaskCachePolicy{Enabled: &enabled, Deterministic: true, NoOutput: true},
			Declares: &extensionproto.TaskDeclaration{},
		}
	}
	manifest := extensionproto.Manifest{
		Name: "@fixture/validate", Version: "1.0.0", CLIContract: protocolcli.KeyedChangeHistoryContract,
		Commands: map[string]extensionproto.CommandDefinition{
			"validate": {
				ActivationFiles: []string{"src.txt"}, AlsoRuns: []string{"validate-workspace"},
				Run: []extensionproto.PipelineStep{{ID: "check", Task: "check"}},
			},
			"validate-workspace": {
				Activation: "workspace-once",
				Run:        []extensionproto.PipelineStep{{ID: "marker", Task: "marker"}},
			},
		},
		Tasks: map[string]extensionproto.TaskDefinition{
			"check": task(map[string]extensionproto.TaskInputPort{"sources": {From: "project", Files: []string{"src.txt"}}}),
			"marker": task(map[string]extensionproto.TaskInputPort{
				extensionproto.RuntimeInputChangeHistory: {From: extensionproto.TaskInputFromRuntime},
				"PUTNAMI_PROPOSAL_MESSAGE":               {From: extensionproto.TaskInputFromEnv},
			}),
		},
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, filepath.Join(root, "extension", "putnami.extension.json"), string(data))
	clitest.WriteFile(t, filepath.Join(root, ".gitignore"), ".putnami\n.gen\n")
	clitest.InitGitRepo(t, root)
	return root
}

// computed counts the tasks of the latest session of root that the run
// computed: every task neither restored from a cache nor answered as one.
func computed(t *testing.T, root string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, ".putnami", "sessions", clitest.LatestSessionID(t, root), "session.json"))
	if err != nil {
		t.Fatal(err)
	}
	var session struct {
		Tasks []struct {
			Reuse string `json:"reuse"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(data, &session); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, task := range session.Tasks {
		if task.Reuse == "" || task.Reuse == "none" {
			n++
		}
	}
	return n
}

// TestAnUnchangedValidateIsAnsweredFromMemory serves an unchanged validate and
// an unchanged validate-workspace through a warm worker, after a run it
// settled: each is answered from the held state, with no task computed and no
// file read through the file index, and gives the tasks, keys and exit code a
// run in its own process gives on the same tree. The bare validate-workspace
// selects by impact against the last successful run, so its workspace step
// reads the change history of that baseline: its key holds the history, a
// commit moves it, and the commit, which the worktree's journal misses, makes
// the request unanswerable through the witnesses of the held run. The checks
// count tasks and reads, never time.
func TestAnUnchangedValidateIsAnsweredFromMemory(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "the-machine-process-accelerates-and-never-decides", "an-unchanged-validate-is-answered-from-memory")
	clitest.RequireShell(t)
	clitest.UnsetHostRunEnvironment(t)
	aHomeOfItsOwn(t)
	root := validateFixture(t)
	// The worker's watcher reaches its sync point through the worktree's
	// .putnami directory, which the first run would otherwise create.
	if err := os.MkdirAll(filepath.Join(root, ".putnami"), 0o755); err != nil {
		t.Fatal(err)
	}
	startSupervisor(t)
	t.Setenv(machineproc.SettleEnv, "on")
	t.Setenv("PUTNAMI_PROPOSAL_MESSAGE", "feat: a change")

	for _, args := range [][]string{{"validate", "--all"}, {"validate-workspace"}} {
		name := strings.Join(args, " ")
		bare := len(args) == 1
		local := func(step string) (int, []string) {
			t.Helper()
			t.Setenv(machineproc.Env, "off")
			code, out := clitest.RunGateArgs(t, root, args...)
			if code != 0 {
				t.Fatalf("%s, %s: exit %d in its own process\n%s", name, step, code, out)
			}
			return code, latestTasks(t, root)
		}
		served := func(step string) (int, []string, *machineproc.MemoryDecision) {
			t.Helper()
			t.Setenv(machineproc.Env, "on")
			code, out := clitest.RunGateArgs(t, root, args...)
			d := awaitMemoryDecision(t, name+", "+step)
			if code != 0 {
				t.Fatalf("%s, %s: exit %d through the worker\n%s", name, step, code, out)
			}
			return code, latestTasks(t, root), d
		}
		// answered brings the worker to hold the request on the tree as it
		// stands, then serves the unchanged request: it is answered from the
		// held state with no task computed or keyed, and gives what a run in
		// its own process gives on the same tree. A warm worker, past its
		// first answer, reads no file either. It returns that run's tasks.
		answered := func(step string, count int, warm bool) []string {
			t.Helper()
			if bare {
				// A bare run selects its projects from the last successful
				// run's marker, which no witness sees: the worker neither
				// skips its plan nor settles it, and holds the run that
				// served every task from the cache, once the entries it
				// reads are older than the margin a witness needs.
				time.Sleep(fileindex.Margin + 100*time.Millisecond)
				if _, _, d := served(step + ": the run the cache serves"); d.Kept != "kept" || computed(t, root) != 0 {
					t.Fatalf("%s, %s: %+v, want it served from the cache and kept", name, step, d)
				}
			} else if d := awaitSettled(t, name+", "+step); !d.Settle || !d.Answered || d.Kept != "kept" {
				t.Fatalf("%s, %s: the last settling run %+v, want one answered from memory and kept", name, step, d)
			}
			// The request comes once the files the run before it read are
			// older than the file index's margin.
			time.Sleep(fileindex.Margin + 100*time.Millisecond)
			index := fileIndexState(t, root)
			code, tasks, d := served(step + ": the unchanged request")
			if !d.Answerable || !d.Answered || d.Kept != "kept" || d.PlanSkipped == bare {
				t.Fatalf("%s, %s: the unchanged request %+v, want it answered from memory", name, step, d)
			}
			n := computed(t, root)
			t.Logf("%s, %s: %d tasks computed, %d keyed, %d files read", name, step, n, d.TasksKeyed, d.FilesRead)
			if n != 0 || d.TasksKeyed != 0 {
				t.Errorf("%s, %s: %d tasks computed and %d keyed, want none", name, step, n, d.TasksKeyed)
			}
			if warm && (d.FilesRead != 0 || fileIndexState(t, root) != index) {
				t.Errorf("%s, %s: %d files read through the file index, want none", name, step, d.FilesRead)
			}
			localCode, own := local(step + ": a run in its own process on the same tree")
			if localCode != code {
				t.Errorf("%s, %s: exit %d in its own process, %d answered from memory", name, step, localCode, code)
			}
			if got, want := strings.Join(normalize(tasks), "\n"), strings.Join(normalize(own), "\n"); got != want || len(own) != count {
				t.Errorf("%s, %s: tasks differ, or are not the %d asked\nanswered from memory:\n%s\nin its own process:\n%s", name, step, count, got, want)
			}
			if got, want := strings.Join(digests(tasks), "\n"), strings.Join(digests(own), "\n"); got != want {
				t.Errorf("%s, %s: keys differ\nanswered from memory:\n%s\nin its own process:\n%s", name, step, got, want)
			}
			return own
		}
		// movedBaseline serves a bare request once its last run succeeded:
		// the run selects against that run's commit, so the workspace step
		// reads the history of another baseline than the run before it. The
		// worker answers no task from the held run: the step computes, under a
		// key of its own.
		movedBaseline := func(step string) {
			t.Helper()
			if !bare {
				return
			}
			if _, _, d := served(step + ": the run against the last successful run"); d.Answered || d.Kept == "kept" || computed(t, root) != 1 {
				t.Fatalf("%s, %s: %+v, %d tasks computed, want the workspace step computed for its moved baseline", name, step, d, computed(t, root))
			}
		}
		tasks := 3
		if name == "validate-workspace" {
			tasks = 1
		}

		// The first run executes what the cache does not hold; the worker
		// holds nothing then, settles the request, and answers the next.
		if _, _, d := served("the first run"); d.Kept == "kept" && d.Answered {
			t.Fatalf("%s, the first run: %+v, want it computed", name, d)
		}
		movedBaseline("after the first run")
		before := answered("after the first run", tasks, false)

		// A commit moves what the workspace step reads, and Git's state,
		// which the worktree's journal misses and the held run's witnesses
		// see.
		clitest.RunGit(t, root, "commit", "--allow-empty", "-m", "feat: a commit of the change")
		if _, _, d := served("after a commit"); d.Answerable || d.Answered {
			t.Fatalf("%s, after a commit: %+v, want it unanswerable", name, d)
		}
		movedBaseline("after a commit")
		after := answered("after a commit", tasks, true)
		if name == "validate-workspace" && strings.Join(digests(after), "\n") == strings.Join(digests(before), "\n") {
			t.Errorf("validate-workspace: a commit kept the key of the step that reads the change history\n%s", strings.Join(after, "\n"))
		}
	}
}

// TestACommitReKeysTheHistoryStepUnderAFixedBaseline: with the baseline
// fixed on the command line, a commit leaves the baseline the same and moves
// only the history since it, which the workspace step's key holds: the run
// after the commit computes that step again, in its own process as through a
// worker, and the run after it is served from the cache.
func TestACommitReKeysTheHistoryStepUnderAFixedBaseline(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "candidate-cut-and-history-follow-the-key", "history-reaches-a-job-whose-key-holds-it")
	clitest.RequireShell(t)
	clitest.UnsetHostRunEnvironment(t)
	aHomeOfItsOwn(t)
	root := validateFixture(t)
	head, err := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimSpace(string(head))
	t.Setenv(machineproc.Env, "off")
	t.Setenv("PUTNAMI_PROPOSAL_MESSAGE", "feat: a change")
	run := func(step string) int {
		t.Helper()
		code, out := clitest.RunGateArgs(t, root, "validate-workspace", "--baseline", base)
		if code != 0 {
			t.Fatalf("%s: exit %d\n%s", step, code, out)
		}
		return computed(t, root)
	}
	run("the first run")
	if n := run("the same run"); n != 0 {
		t.Fatalf("the same run computed %d tasks, want none", n)
	}
	clitest.RunGit(t, root, "commit", "--allow-empty", "-m", "feat: a commit of the change")
	if n := run("after a commit"); n != 1 {
		t.Errorf("after a commit under the same baseline, %d tasks computed, want the history step", n)
	}
	if n := run("the same run after the commit"); n != 0 {
		t.Errorf("the same run after the commit computed %d tasks, want none", n)
	}
}

// digests are the identity and input digest of each task, sorted as tasks
// are: what a run in its own process and an answer from memory agree on.
func digests(tasks []string) []string {
	out := make([]string, len(tasks))
	for i, task := range tasks {
		fields := strings.Fields(task)
		if len(fields) >= 2 {
			out[i] = fields[0] + " " + fields[1]
		}
	}
	return out
}
