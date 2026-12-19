package orchestration

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"

	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// goCallLedgerFile is the ledger of the go calls a cold run of the Go witness
// makes, relative to the repository root.
const goCallLedgerFile = "tooling/cli/go-call-ledger.json"

// goCallEngine is the ledger's name for the calls no task started: the
// engine's toolchain probes and settings commands.
const goCallEngine = "engine"

// goCallDetached names the calls that descend neither from a task nor from the
// test process. The ledger lists none: such a call fails the test.
const goCallDetached = "detached"

// goCallLedger is the ledger the check reads. Calls holds, for each task by
// step name (or goCallEngine), for each go subcommand, the calls with the
// reason that requires each.
type goCallLedger struct {
	Calls map[string]map[string][]goCallEntry `json:"calls"`
}

// goCallEntry is one call of the ledger, or Count calls that share a reason,
// such as the go commands a Go tool starts for its own loading.
type goCallEntry struct {
	Count  int    `json:"count,omitempty"`
	Reason string `json:"reason"`
}

// calls is how many calls the entry stands for.
func (e goCallEntry) calls() int {
	if e.Count == 0 {
		return 1
	}
	return e.Count
}

// goCallsCommand is the gate a cold run of the Go witness runs: every task
// executed, on one worker.
var goCallsCommand = []string{"lint,test,build,validate", "--all", "--max-parallel", "1", "--no-cache"}

// TestTheColdRunGoCallsHoldTheirLedger holds the go calls a cold run makes,
// without measuring time: the Go witness of TestTheExtensionCounts, its tasks
// all executed with an empty Go build and module cache and empty caches of the
// Go lint tools, makes exactly the calls of go-call-ledger.json, by task and by
// subcommand. Each go call starts a program, and many start more: an extra
// call fails, and a removed one asks for the ledger to shrink.
//
// The go command is a fake one that records each call and runs the real one:
// the test binary, as bin/go of a Go root whose other entries link to the real
// root's. The engine resolves Go through GOROOT and puts its bin directory
// first on each task's PATH, so every go call of the run is the fake's, the
// ones the Go lint tools start included. A call is named by the task of the
// nearest extension runtime it descends from, read from the process tree, so
// the test runs on Linux only.
func TestTheColdRunGoCallsHoldTheirLedger(t *testing.T) {
	repotest.Require(t)
	clitest.RequireShell(t)
	if runtime.GOOS != "linux" {
		t.Skip("the fake go command reads the process tree from /proc")
	}
	var ledger goCallLedger
	readJSON(t, goCallLedgerFile, &ledger)
	if len(ledger.Calls) == 0 {
		t.Fatalf("%s lists no call", goCallLedgerFile)
	}
	tc := goWitnessCase(t)
	// The counts follow no Go setting of the host: no go env -w file, no
	// inherited GOFLAGS, and no packages driver in place of go list.
	t.Setenv("GOENV", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPACKAGESDRIVER", "off")
	root := prepareExtensionCase(t, t.TempDir(), tc)
	logPath := filepath.Join(t.TempDir(), "go-calls.jsonl")
	fakeRoot := writeFakeGoRoot(t, goRoot(t), logPath, false)
	t.Setenv("GOROOT", fakeRoot)
	t.Setenv("PATH", filepath.Join(fakeRoot, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))

	// The first run builds the extension runtimes with the fake go and
	// records it as the workspace's Go, as a machine that ran before has.
	if code, out := clitest.RunGateArgs(t, root, everyWorker(tc.command)...); code != 0 {
		t.Fatalf("putnami %v exit %d:\n%s", tc.command, code, out)
	}
	clitest.ForgetTaskHistory(t, root)
	clitest.SettleWorkTree(t, root)
	// The counted run finds no settings record of the fake go, as the first
	// run after the go command changed: the first run records the settings
	// answer only when its parts were older than the file index's margin as
	// it started. So the counted run runs the settings command, and asks
	// putnami-go, whose runtime it prepares, what the answer read.
	forgetSettingsRecords(t, root, fakeRoot)
	// Cold: the Go build and module caches, and the caches golangci-lint and
	// staticcheck keep under the user cache directory, are empty.
	goCache := t.TempDir()
	chmodCleanup(t, goCache)
	t.Setenv("PUTNAMI_GO_CACHE_DIR", goCache)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if err := os.WriteFile(logPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	executed, _ := clitest.ExecutedTasks(t, root, goCallsCommand...)

	records := readGoCalls(t, logPath)
	steps := readGoExtensionSteps(t)
	got := map[string]map[string][]string{}
	var problems []string
	for _, record := range records {
		task, err := steps.task(record, executed)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		subcommand := "(none)"
		if len(record.Args) > 0 {
			subcommand = record.Args[0]
		}
		if got[task] == nil {
			got[task] = map[string][]string{}
		}
		got[task][subcommand] = append(got[task][subcommand], strings.Join(record.Args, " "))
	}
	problems = append(problems, goCallDifferences(got, ledger)...)
	t.Logf("a cold run made %d go calls: %s", len(records), goCallSummary(got))
	if len(problems) > 0 {
		sort.Strings(problems)
		t.Fatalf("the go calls of a cold run and %s differ:\n%s", goCallLedgerFile, strings.Join(problems, "\n"))
	}
}

// goWitnessCase is the go case of TestTheExtensionCounts.
func goWitnessCase(t *testing.T) extensionCase {
	t.Helper()
	for _, tc := range extensionCases {
		if tc.name == "go" {
			return tc
		}
	}
	t.Fatal("extensionCases has no go case")
	return extensionCase{}
}

// goCallDifferences compares the calls a run made, by task and subcommand,
// with the ledger's, both ways, and checks that every ledger entry has a
// reason.
func goCallDifferences(got map[string]map[string][]string, ledger goCallLedger) []string {
	var problems []string
	for task, subcommands := range ledger.Calls {
		for subcommand, entries := range subcommands {
			want := 0
			for _, entry := range entries {
				if strings.TrimSpace(entry.Reason) == "" || entry.Count < 0 {
					problems = append(problems, fmt.Sprintf("%s: go %s: a ledger entry has no reason or a negative count", task, subcommand))
				}
				want += entry.calls()
			}
			if n := len(got[task][subcommand]); n < want {
				problems = append(problems, fmt.Sprintf("%s: go %s ran %d times and the ledger lists %d: a call is gone, shrink the ledger", task, subcommand, n, want))
			}
		}
	}
	for task, subcommands := range got {
		for subcommand, calls := range subcommands {
			want := 0
			for _, entry := range ledger.Calls[task][subcommand] {
				want += entry.calls()
			}
			if len(calls) > want {
				problems = append(problems, fmt.Sprintf("%s: go %s ran %d times and the ledger lists %d: remove the extra call, or add it to the ledger with its reason; the calls:\n  go %s",
					task, subcommand, len(calls), want, strings.Join(calls, "\n  go ")))
			}
		}
	}
	return problems
}

// goCallSummary is "task subcommand n" for each task and subcommand, sorted.
func goCallSummary(got map[string]map[string][]string) string {
	var parts []string
	for task, subcommands := range got {
		for subcommand, calls := range subcommands {
			parts = append(parts, fmt.Sprintf("%s %s %d", task, subcommand, len(calls)))
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, " · ")
}

// readGoCalls reads the records the fake go command wrote.
func readGoCalls(t *testing.T, path string) []goCallRecord {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	var records []goCallRecord
	reader := bufio.NewReader(file)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			var record goCallRecord
			if jsonErr := json.Unmarshal(line, &record); jsonErr != nil {
				t.Fatalf("a record of the fake go command does not decode: %v: %s", jsonErr, line)
			}
			records = append(records, record)
		}
		if err == io.EOF {
			return records
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// writeFakeGoRoot writes a Go root whose entries link to the real root's,
// but bin/go, a copy of this test binary that runs as the fake go command
// (runAsFakeGo), recording each call in logPath. A copy, not a link: the
// engine records a toolchain executable with one link once it probed it, as
// it records the real go. With tools, the fake root also records the calls of
// fakeTools: each is a copy of this test binary too (runAsFakeTool).
func writeFakeGoRoot(t *testing.T, realRoot, logPath string, tools bool) string {
	t.Helper()
	fakeRoot := t.TempDir()
	linkEntries(t, realRoot, fakeRoot, "bin", "pkg")
	bin := filepath.Join(fakeRoot, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(realRoot, "bin", "gofmt"), filepath.Join(bin, "gofmt")); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	copyExecutable(t, self, filepath.Join(bin, "go"))
	config := fakeGoConfig{Real: filepath.Join(realRoot, "bin", "go"), Log: logPath, Test: os.Getpid()}
	if !tools {
		if err := os.Symlink(filepath.Join(realRoot, "pkg"), filepath.Join(fakeRoot, "pkg")); err != nil {
			t.Fatal(err)
		}
	} else {
		// pkg and pkg/tool are directories of links, and so is the tool
		// directory of this platform, but for the recorded tools.
		platform := runtime.GOOS + "_" + runtime.GOARCH
		config.Tools = filepath.Join(realRoot, "pkg", "tool", platform)
		toolDir := filepath.Join(fakeRoot, "pkg", "tool", platform)
		if err := os.MkdirAll(toolDir, 0o755); err != nil {
			t.Fatal(err)
		}
		linkEntries(t, filepath.Join(realRoot, "pkg"), filepath.Join(fakeRoot, "pkg"), "tool")
		linkEntries(t, filepath.Join(realRoot, "pkg", "tool"), filepath.Join(fakeRoot, "pkg", "tool"), platform)
		linkEntries(t, config.Tools, toolDir, fakeTools...)
		for _, tool := range fakeTools {
			copyExecutable(t, self, filepath.Join(toolDir, tool))
		}
	}
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, filepath.Join(fakeRoot, fakeGoConfigFile), string(data))
	return fakeRoot
}

// linkEntries links each entry of dir from into the existing directory to,
// but the ones skip names.
func linkEntries(t *testing.T, from, to string, skip ...string) {
	t.Helper()
	entries, err := os.ReadDir(from)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if slices.Contains(skip, entry.Name()) {
			continue
		}
		if err := os.Symlink(filepath.Join(from, entry.Name()), filepath.Join(to, entry.Name())); err != nil {
			t.Fatal(err)
		}
	}
}

// copyExecutable copies the file at from to a new executable file at to.
func copyExecutable(t *testing.T, from, to string) {
	t.Helper()
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

// chmodCleanup gives the owner write access to every entry under root before
// the test directory is removed: go writes the module cache read-only.
func chmodCleanup(t *testing.T, root string) {
	t.Helper()
	t.Cleanup(func() {
		_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err == nil {
				_ = os.Chmod(path, info.Mode()|0o200)
			}
			return nil
		})
	})
}

// goExtensionSteps maps a task process to its step: for each command of the
// Go extension's manifest, the steps it runs, each with its task's runtime
// executable and arguments.
type goExtensionSteps map[string][]goExtensionStep

type goExtensionStep struct {
	name    string
	runtime []string
}

// readGoExtensionSteps reads the Go extension's manifest.
func readGoExtensionSteps(t *testing.T) goExtensionSteps {
	t.Helper()
	var manifest struct {
		Runtime struct {
			Executable string `json:"executable"`
			Entries    map[string]struct {
				Executable string `json:"executable"`
			} `json:"entries"`
		} `json:"runtime"`
		Commands map[string]struct {
			Run []struct {
				ID   string `json:"id"`
				Task string `json:"task"`
			} `json:"run"`
		} `json:"commands"`
		Tasks map[string]struct {
			Command      string   `json:"command"`
			RuntimeEntry string   `json:"runtimeEntry"`
			Args         []string `json:"args"`
		} `json:"tasks"`
	}
	readJSON(t, "go/extension/putnami.extension.json", &manifest)
	steps := goExtensionSteps{}
	for command, def := range manifest.Commands {
		for _, run := range def.Run {
			task, ok := manifest.Tasks[run.Task]
			if !ok || task.Command != "{extensionRuntime}" {
				continue
			}
			executable := manifest.Runtime.Executable
			if task.RuntimeEntry != "" {
				executable = manifest.Runtime.Entries[task.RuntimeEntry].Executable
			}
			steps[command] = append(steps[command], goExtensionStep{
				name:    command + "~" + run.ID,
				runtime: append([]string{filepath.Base(executable)}, task.Args...),
			})
		}
	}
	return steps
}

// task names the task a call belongs to: goCallDetached when it descends from
// no task and not from the test process, goCallEngine when no task process
// started it, else the step of its command whose task runs the runtime the
// call descends from, among the steps the run executed when several steps
// share that task.
func (s goExtensionSteps) task(record goCallRecord, executed []string) (string, error) {
	if record.Detached {
		return goCallDetached, nil
	}
	if len(record.Runtime) == 0 {
		return goCallEngine, nil
	}
	var candidates []string
	for _, step := range s[record.Command] {
		if slices.Equal(step.runtime, record.Runtime) {
			candidates = append(candidates, step.name)
		}
	}
	if len(candidates) > 1 {
		var ran []string
		for _, name := range candidates {
			if slices.ContainsFunc(executed, func(key string) bool { return strings.HasSuffix(key, ":"+name) }) {
				ran = append(ran, name)
			}
		}
		candidates = ran
	}
	if len(candidates) != 1 {
		return "", fmt.Errorf("go %s descends from %s of the %s command, which names %d executed steps of the Go extension: %v",
			strings.Join(record.Args, " "), strings.Join(record.Runtime, " "), record.Command, len(candidates), candidates)
	}
	return candidates[0], nil
}
