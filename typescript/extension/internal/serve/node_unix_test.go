//go:build !windows

package serve

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/typescript/extension/internal/errs"
)

const toolchainFeature = "typescript/typescript-project-toolchain"

// fakeNodeLogEnv turns the test binary into the node program of a watch
// fixture: it names the log the program appends its starts to.
const fakeNodeLogEnv = "PUTNAMI_TEST_FAKE_NODE_LOG"

// What the fake node does after it logged its start, beyond staying up. The
// behavior is the content of the file fakeNodeBehavior names, read at each
// start.
const (
	// fakeNodeLeavesAChild starts a background process that holds its stdout.
	fakeNodeLeavesAChild = "leaves a child"
	// fakeNodeWritesALongLine writes a line longer than the forwarder reads.
	fakeNodeWritesALongLine = "writes a long line"
)

func fakeNodeBehavior(log string) string { return log + ".behavior" }

// The fake node is the test binary itself, never a script written for a test:
// macOS scans a program file at its first start and holds that start until the
// scan ends, which on a loaded host outlasts waitFor.
func TestMain(m *testing.M) {
	if log := os.Getenv(fakeNodeLogEnv); log != "" {
		if err := runFakeNode(log); err != nil {
			fmt.Fprintln(os.Stderr, "fake node:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// runFakeNode appends its PORT and arguments to log, one line per start, then
// stays up until it is stopped.
func runFakeNode(log string) error {
	behavior, err := os.ReadFile(fakeNodeBehavior(log))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(f, "start PORT=%s %s\n", os.Getenv("PORT"), strings.Join(os.Args[1:], " ")); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	switch string(behavior) {
	case fakeNodeLeavesAChild:
		child := exec.Command("sleep", "20")
		child.Stdout = os.Stdout
		if err := child.Start(); err != nil {
			return err
		}
	case fakeNodeWritesALongLine:
		if _, err := fmt.Printf("%s\nafter\n", strings.Repeat("x", 70000)); err != nil {
			return err
		}
	}
	time.Sleep(30 * time.Second)
	return nil
}

// setFakeNodeBehavior sets what the fake node does from its next start on.
func setFakeNodeBehavior(t *testing.T, log, behavior string) {
	t.Helper()
	if err := os.WriteFile(fakeNodeBehavior(log), []byte(behavior), 0o644); err != nil {
		t.Fatal(err)
	}
}

// readStarts returns the starts written to log, one per complete line: an
// empty file and a last line without its newline count for no start.
func readStarts(t *testing.T, log string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	return lines[:len(lines)-1]
}

func TestReadStartsCountsOnlyCompleteLines(t *testing.T) {
	log := filepath.Join(t.TempDir(), "starts.log")
	for _, c := range []struct {
		name, content string
		want          []string
	}{
		{"an empty file", "", nil},
		{"a line without its newline", "start a", nil},
		{"one complete line", "start a\n", []string{"start a"}},
		{"a complete line then a partial one", "start a\nstart b", []string{"start a"}},
		{"two complete lines", "start a\nstart b\n", []string{"start a", "start b"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := os.WriteFile(log, []byte(c.content), 0o644); err != nil {
				t.Fatal(err)
			}
			if got := readStarts(t, log); !slices.Equal(got, c.want) {
				t.Errorf("readStarts = %q, want %q", got, c.want)
			}
		})
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// edit replaces a source of the project with new content in one step: it
// writes the content beside the source and renames it over the source, so a
// watch reads either the previous file or the new one, never a truncated one.
func edit(t *testing.T, project, content string) {
	t.Helper()
	source := filepath.Join(project, "src", "main.ts")
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	next := source + ".next"
	if err := os.WriteFile(next, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, source); err != nil {
		t.Fatal(err)
	}
}

type watchFixture struct {
	project string
	log     string
	serve   NodeServe
	bundles atomic.Int32
	failing atomic.Bool
	sigCh   chan os.Signal
	done    chan bool
	once    sync.Once
	stopped bool
	// events holds the message of every log and diagnostic the watch emitted.
	eventsMu sync.Mutex
	events   []string
	// returned is set once the watch returned.
	returned atomic.Bool
}

// reportOnFailure logs, when the test failed, what the watch left behind: the
// start log as written, the bundle count, whether the watch returned, and the
// events it emitted, among them a node that did not start.
func (f *watchFixture) reportOnFailure(t *testing.T) {
	if !t.Failed() {
		return
	}
	starts, err := os.ReadFile(f.log)
	if err != nil {
		starts = []byte(err.Error())
	}
	f.eventsMu.Lock()
	events := slices.Clone(f.events)
	f.eventsMu.Unlock()
	t.Logf("start log: %q; bundles: %d; watch returned: %t; watch events: %q",
		starts, f.bundles.Load(), f.returned.Load(), events)
}

// build is the bundle the fixture's bundler returns: built from src/main.ts.
func (f *watchFixture) build() NodeBuild {
	return NodeBuild{Entry: "/bundle/src/main.js", Inputs: []string{filepath.Join(f.project, "src", "main.ts")}}
}

// stop sends the watch a termination signal once and returns what it
// reported.
func (f *watchFixture) stop() bool {
	f.once.Do(func() {
		f.sigCh <- syscall.SIGTERM
		f.stopped = <-f.done
	})
	return f.stopped
}

func startWatch(t *testing.T) *watchFixture {
	t.Helper()
	previous := watchInterval
	watchInterval = 20 * time.Millisecond
	t.Cleanup(func() { watchInterval = previous })

	f := &watchFixture{project: t.TempDir(), sigCh: make(chan os.Signal, 1), done: make(chan bool, 1)}
	f.log = filepath.Join(t.TempDir(), "starts.log")
	edit(t, f.project, "v1")
	nodeBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f.serve = NodeServe{
		NodeBin:     nodeBin,
		ProjectPath: f.project,
		Port:        4321,
		Params:      Params{Watch: true},
		Bundle: func() (NodeBuild, []string, error) {
			f.bundles.Add(1)
			if f.failing.Load() {
				return NodeBuild{}, []string{"src/main.ts: unexpected token"}, nil
			}
			return f.build(), nil, nil
		},
	}
	env := append(NodeEnv(os.Environ(), f.project, f.serve.Port), fakeNodeLogEnv+"="+f.log)
	emit := jsonl.New()
	emit.Observe(func(message string) {
		f.eventsMu.Lock()
		f.events = append(f.events, message)
		f.eventsMu.Unlock()
	})
	go func() {
		stopped := watchNode(emit, f.serve, f.build(), env, f.sigCh)
		f.returned.Store(true)
		f.done <- stopped
	}()
	t.Cleanup(func() {
		stopped := make(chan struct{})
		go func() {
			f.stop()
			close(stopped)
		}()
		select {
		case <-stopped:
		case <-time.After(2 * terminateGrace):
			t.Error("the watch did not stop")
		}
	})
	t.Cleanup(func() { f.reportOnFailure(t) })
	waitFor(t, "the first start", func() bool { return len(readStarts(t, f.log)) == 1 })
	return f
}

func TestNodeServeAnswersOnThePortAndRestartsAfterAnEdit(t *testing.T) {
	spectest.Proves(t, toolchainFeature, "node-runtime", "node-serve-answers-on-the-port-and-restarts-after-an-edit")
	f := startWatch(t)
	starts := readStarts(t, f.log)
	if want := "start PORT=4321 --enable-source-maps /bundle/src/main.js"; starts[0] != want {
		t.Fatalf("first start = %q, want %q", starts[0], want)
	}
	edit(t, f.project, "v2, a longer source")
	waitFor(t, "the restart", func() bool { return len(readStarts(t, f.log)) == 2 })
	if got := f.bundles.Load(); got != 1 {
		t.Errorf("bundles after one edit = %d, want 1: the start bundles before watchNode", got)
	}
	if !f.stop() {
		t.Error("a stopped watch did not report the stop")
	}
}

func TestAChildHoldingNodeOutputDoesNotHoldARestart(t *testing.T) {
	previous := nodeOutputDelay
	nodeOutputDelay = 100 * time.Millisecond
	t.Cleanup(func() { nodeOutputDelay = previous })
	f := startWatch(t)
	// The next node leaves a background process holding its stdout for
	// longer than the restart may take.
	setFakeNodeBehavior(t, f.log, fakeNodeLeavesAChild)
	edit(t, f.project, "v2, a longer source")
	waitFor(t, "the first restart", func() bool { return len(readStarts(t, f.log)) == 2 })
	restart := time.Now()
	edit(t, f.project, "v3, a still longer source")
	waitFor(t, "the restart of a node whose child holds its output", func() bool { return len(readStarts(t, f.log)) == 3 })
	if elapsed := time.Since(restart); elapsed > terminateGrace {
		t.Errorf("the restart took %s, past the %s grace: it waited for the child", elapsed, terminateGrace)
	}
	if !f.stop() {
		t.Error("the watch did not stop")
	}
}

func TestALineLongerThanTheForwarderReadsDoesNotHoldAStop(t *testing.T) {
	f := startWatch(t)
	setFakeNodeBehavior(t, f.log, fakeNodeWritesALongLine)
	edit(t, f.project, "v2, a longer source")
	waitFor(t, "the node that writes a long line", func() bool { return len(readStarts(t, f.log)) == 2 })
	time.Sleep(100 * time.Millisecond)
	stopped := make(chan bool, 1)
	go func() { stopped <- f.stop() }()
	select {
	case ok := <-stopped:
		if !ok {
			t.Error("the watch did not report the stop")
		}
	case <-time.After(2 * terminateGrace):
		t.Fatal("a stop after a long line did not return")
	}
}

func TestNodeOutputDelayStaysBelowTheGrace(t *testing.T) {
	if nodeOutputDelay >= terminateGrace {
		t.Fatalf("nodeOutputDelay %s is not below terminateGrace %s", nodeOutputDelay, terminateGrace)
	}
}

func TestAFileTheWorkloadWritesDoesNotRestartNode(t *testing.T) {
	f := startWatch(t)
	for _, name := range []string{"dev.db", "logs/app.log", "src/uploads.json"} {
		path := filepath.Join(f.project, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("written at run time"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(200 * time.Millisecond)
	if got := f.bundles.Load(); got != 0 {
		t.Fatalf("files outside the bundle's inputs bundled %d times", got)
	}
	if starts := readStarts(t, f.log); len(starts) != 1 {
		t.Fatalf("files outside the bundle's inputs restarted node: %v", starts)
	}
}

func TestAFailedRebuildKeepsTheRunningProcess(t *testing.T) {
	spectest.Proves(t, toolchainFeature, "node-runtime", "a-failed-rebuild-keeps-the-running-process")
	f := startWatch(t)
	f.failing.Store(true)
	edit(t, f.project, "v2 does not parse")
	waitFor(t, "the failed bundle", func() bool { return f.bundles.Load() == 1 })
	time.Sleep(100 * time.Millisecond)
	if starts := readStarts(t, f.log); len(starts) != 1 {
		t.Fatalf("a failed bundle restarted node: %v", starts)
	}
	f.failing.Store(false)
	edit(t, f.project, "v3 parses again")
	waitFor(t, "the restart after the fix", func() bool { return len(readStarts(t, f.log)) == 2 })
}

func TestLookNodeWithoutNodeFailsNamingNode(t *testing.T) {
	spectest.Proves(t, toolchainFeature, "node-runtime", "serve-and-run-without-node-fail-naming-node")
	t.Setenv("PATH", t.TempDir())
	_, err := LookNode()
	if err == nil {
		t.Fatal("LookNode succeeded with no node on PATH")
	}
	if errs.CodeOf(err) != errs.CodeNodeNotFound || !strings.Contains(err.Error(), "node is not on PATH") {
		t.Fatalf("LookNode error = %q (%s)", err, errs.CodeOf(err))
	}
}

func TestNodeServeArgs(t *testing.T) {
	if got := strings.Join(nodeServeArgs("/b/main.js", Params{InspectBrk: true}, false), " "); got != "--enable-source-maps --inspect-brk /b/main.js" {
		t.Errorf("dev args = %q", got)
	}
	if got := strings.Join(nodeServeArgs("/b/main.js", Params{Inspect: true}, true), " "); got != "--enable-source-maps /b/main.js" {
		t.Errorf("production args = %q", got)
	}
}

func TestWatchSnapshotReadsTheInputsOutsideNodeModules(t *testing.T) {
	root := t.TempDir()
	edit(t, root, "v1")
	source := filepath.Join(root, "src", "main.ts")
	dependency := filepath.Join(root, "node_modules", "x", "index.js")
	if err := os.MkdirAll(filepath.Dir(dependency), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dependency, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	inputs := []string{source, dependency}
	before := WatchSnapshot(inputs)
	if err := os.WriteFile(dependency, []byte("a longer x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if WatchSnapshot(inputs) != before {
		t.Error("an input under node_modules moved the snapshot")
	}
	edit(t, root, "v2, longer")
	if WatchSnapshot(inputs) == before {
		t.Error("an edited input did not move the snapshot")
	}
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	if WatchSnapshot(inputs) == WatchSnapshot([]string{dependency}) {
		t.Error("a removed input reads as no input")
	}
}

// TestARealNodeAnswersOnThePortAfterEachEdit serves a module with the node on
// PATH and reads its answer before and after an edit.
func TestARealNodeAnswersOnThePortAfterEachEdit(t *testing.T) {
	spectest.Proves(t, toolchainFeature, "node-runtime", "node-serve-answers-on-the-port-and-restarts-after-an-edit")
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH")
	}
	previous := watchInterval
	watchInterval = 20 * time.Millisecond
	t.Cleanup(func() { watchInterval = previous })

	// Only a process that names the port (unassignedPort) can take it before
	// node binds it: node then reports that it could not, and the serve runs
	// again on a new port, at most three times.
	const attempts = 3
	for attempt := 1; ; attempt++ {
		port, taken := serveNodeAndEdit(t, nodeBin, t.TempDir())
		if !taken {
			return
		}
		if attempt == attempts {
			t.Fatalf("another process held the port of each of %d serves, the last %d", attempts, port)
		}
	}
}

// nodeServer is the module serveNodeAndEdit serves: it answers with answer on
// PORT, and reports to the file at report "listening <answer>" once it holds
// the port, or the code of the error that kept it from holding it.
const nodeServer = `import { renameSync, writeFileSync } from "node:fs";
import http from "node:http";
const answer = %s;
const report = (outcome) => {
  writeFileSync(%[2]s + ".next", outcome);
  renameSync(%[2]s + ".next", %[2]s);
};
http
  .createServer((_request, response) => response.end(answer))
  .on("error", (error) => { report(error.code); throw error; })
  .listen(Number(process.env.PORT), "127.0.0.1", () => report("listening " + answer));
`

// unassignedPort is a free port of 127.0.0.1 below the default ephemeral
// ranges of Linux (from 32768) and macOS (from 49152), where the kernel hands
// none to a server another test starts on port 0, and above the ports of the
// development proxy (to 29999).
func unassignedPort(t *testing.T) int {
	t.Helper()
	const first, count, tries = 30000, 2768, 100
	for range tries {
		port := first + rand.IntN(count)
		listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err == nil {
			_ = listener.Close()
			return port
		}
	}
	t.Fatalf("no free port between %d and %d in %d tries", first, first+count, tries)
	return 0
}

// serveNodeAndEdit serves a module of project with watchNode on an
// unassignedPort and reads its answer before and after an edit. It sends a request only
// once the module reported that this node holds the port (nodeServer), so no
// other server receives one, and each answer names the project. It answers the
// port, and whether another process held it.
func serveNodeAndEdit(t *testing.T, nodeBin, project string) (int, bool) {
	t.Helper()
	entry := filepath.Join(project, "server.mjs")
	report := filepath.Join(project, "report")
	quoted := func(value string) string {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	write := func(version string) {
		source := fmt.Sprintf(nodeServer, quoted(version+" from "+project), quoted(report))
		if err := os.WriteFile(entry+".next", []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(entry+".next", entry); err != nil {
			t.Fatal(err)
		}
	}
	write("v1")
	port := unassignedPort(t)

	built := NodeBuild{Entry: entry, Inputs: []string{entry}}
	s := NodeServe{NodeBin: nodeBin, ProjectPath: project, Port: port, Params: Params{Watch: true},
		Bundle: func() (NodeBuild, []string, error) { return built, nil, nil }}
	sigCh := make(chan os.Signal, 1)
	done := make(chan bool, 1)
	go func() { done <- watchNode(jsonl.New(), s, built, NodeEnv(os.Environ(), project, port), sigCh) }()
	defer func() {
		sigCh <- syscall.SIGTERM
		<-done
	}()

	client := &http.Client{Timeout: 10 * time.Second}
	// await reads the answer of version once this node holds the port, and
	// answers false when another process holds it.
	await := func(version string) bool {
		want := version + " from " + project
		var outcome string
		for deadline := time.Now().Add(10 * time.Second); outcome != "listening "+want; time.Sleep(10 * time.Millisecond) {
			data, err := os.ReadFile(report)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if outcome = string(data); outcome == "EADDRINUSE" {
				return false
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for node to listen for %q on port %d; it reported %q", want, port, outcome)
			}
		}
		response, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
		if err != nil {
			t.Fatalf("node reported that it listens on port %d: %v", port, err)
		}
		defer response.Body.Close() //nolint:errcheck // the body is read whole
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != want {
			t.Fatalf("node answered %q on port %d, want %q", body, port, want)
		}
		return true
	}
	if !await("v1") {
		return port, true
	}
	write("v2 after an edit")
	if !await("v2 after an edit") {
		return port, true
	}
	return port, false
}
