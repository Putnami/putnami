package serve

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	runtimeproto "go.putnami.dev/protocol/runtime"
	"go.putnami.dev/sdk/extension/jsonl"
)

// The start helper is the served program of the restart tests: each time it
// starts, it prints the readiness marker when startHelperReadyEnv is set,
// appends one line to the file named by startHelperLogEnv, runs for
// startHelperLife and exits cleanly.
const (
	startHelperEnv      = "PUTNAMI_GO_SERVE_START_HELPER"
	startHelperLogEnv   = "PUTNAMI_GO_SERVE_START_HELPER_LOG"
	startHelperReadyEnv = "PUTNAMI_GO_SERVE_START_HELPER_READY"
	startHelperLife     = 3 * time.Second
)

// TestStartHelperProcess is not a test: it is the start helper, and it returns
// at once unless a test started it as one.
func TestStartHelperProcess(t *testing.T) {
	if os.Getenv(startHelperEnv) != "program" {
		return
	}
	if os.Getenv(startHelperReadyEnv) != "" {
		line, err := readyLine()
		if err != nil {
			os.Exit(5)
		}
		os.Stdout.WriteString(line + "\n")
	}
	log, err := os.OpenFile(os.Getenv(startHelperLogEnv), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		os.Exit(5)
	}
	if _, err := log.WriteString("started\n"); err != nil {
		os.Exit(5)
	}
	_ = log.Close()
	time.Sleep(startHelperLife)
	os.Exit(0)
}

// readyLine is the listening record a first-party framework writes: a log line
// with the readiness marker beside its message.
func readyLine() (string, error) {
	encoded, err := json.Marshal(map[string]any{
		"severity": "INFO",
		"message":  "listening http://localhost:8080",
		runtimeproto.ReadyLogKey: runtimeproto.ReadyMarker(runtimeproto.ReadyData{
			Target:    runtimeproto.ReadyTargetServer,
			Endpoints: []runtimeproto.ReadyEndpoint{{Scheme: runtimeproto.ReadySchemeHTTP, Host: "localhost", Port: 8080}},
		}),
	})
	return string(encoded), err
}

// Only a line with a valid readiness marker hands the restarts to the loop.
func TestAnnouncesReadiness(t *testing.T) {
	line, err := readyLine()
	if err != nil {
		t.Fatal(err)
	}
	if !announcesReadiness(line) {
		t.Errorf("the listening record %s announces no readiness", line)
	}
	for _, other := range []string{
		"listening on :8080",
		`{"severity":"INFO","message":"listening"}`,
		`{"message":"listening","putnami.ready":{}}`,
		`{"severity":"INFO","message":"listening","putnami.ready":"yes"}`,
		"{not json",
	} {
		if announcesReadiness(other) {
			t.Errorf("%q announces readiness", other)
		}
	}
}

// Under the CLI's watch loop, a serve watches files until its program
// announces readiness, the event that arms the loop's own watcher, and then
// leaves every restart to the loop: an edit after readiness starts no second
// program. A program that announces no readiness keeps the serve's watcher,
// the only one that restarts it. Outside the loop the serve restarts the
// program after an edit, as before.
func TestRunWithWatch_HandsRestartsToTheWatchLoopOnceReady(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "explicit-entrypoint", "the-serve-hands-restarts-to-the-watch-loop-once-the-server-is-ready")
	spectest.Proves(t, "go/go-project-toolchain", "explicit-entrypoint", "an-edit-after-readiness-under-the-watch-loop-starts-no-second-server")
	spectest.Proves(t, "go/go-project-toolchain", "explicit-entrypoint", "a-server-that-announces-no-readiness-still-restarts-under-the-watch-loop")
	if testing.Short() {
		t.Skip("runs the served program for several seconds")
	}
	for _, tc := range []struct {
		name                   string
		announceReady, handOff bool
		wantStarts             int
	}{
		{name: "a ready program under the watch loop", announceReady: true, handOff: true, wantStarts: 1},
		{name: "a silent program under the watch loop", announceReady: false, handOff: true, wantStarts: 2},
		{name: "a ready program outside the watch loop", announceReady: true, handOff: false, wantStarts: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := startsAfterOneEdit(t, tc.announceReady, tc.handOff); got != tc.wantStarts {
				t.Errorf("one edit: the program started %d times, want %d", got, tc.wantStarts)
			}
		})
	}
}

// startsAfterOneEdit serves the start helper from a project with one Go file,
// edits that file once the program runs, and returns how many times the
// program started before the serve returned.
func startsAfterOneEdit(t *testing.T, announceReady, handOff bool) int {
	t.Helper()
	project := t.TempDir()
	source := filepath.Join(project, "main.go")
	if err := os.WriteFile(source, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	startLog := filepath.Join(t.TempDir(), "starts.log")
	env := append(os.Environ(), startHelperEnv+"=program", startHelperLogEnv+"="+startLog)
	if announceReady {
		env = append(env, startHelperReadyEnv+"=1")
	}
	emit := jsonl.NewForVersion(runtimeproto.ProtocolVersion)

	returned := make(chan int, 1)
	go func() {
		returned <- runWithWatch([]string{os.Args[0], "-test.run=^TestStartHelperProcess$"}, project, env, emit, handOff)
	}()

	deadline := time.Now().Add(30 * time.Second)
	for countStarts(t, startLog) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the served program did not start within 30s")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The program printed its readiness before it logged its start; leave the
	// forwarder time to read it.
	time.Sleep(200 * time.Millisecond)
	// The serve polls modification times once a second. Give the edit its
	// content and its later time in one rename, so a poll never sees the
	// write and the time change as two edits.
	edited := filepath.Join(project, "main.go.edit")
	if err := os.WriteFile(edited, []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(edited, later, later); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(edited, source); err != nil {
		t.Fatal(err)
	}

	select {
	case code := <-returned:
		if code != 0 {
			t.Fatalf("the serve returned %d, want 0", code)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("the serve did not return within 60s")
	}
	return countStarts(t, startLog)
}

func countStarts(t *testing.T, startLog string) int {
	t.Helper()
	data, err := os.ReadFile(startLog)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "started\n")
}
