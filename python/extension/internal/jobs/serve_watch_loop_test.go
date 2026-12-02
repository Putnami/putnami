package jobs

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

// The start helper is the server of the restart tests: each time it starts,
// it prints the readiness marker when startHelperReadyEnv is set, appends one
// line to the file named by startHelperLogEnv, runs for startHelperLife and
// exits cleanly.
const (
	startHelperEnv      = "PUTNAMI_PYTHON_SERVE_START_HELPER"
	startHelperLogEnv   = "PUTNAMI_PYTHON_SERVE_START_HELPER_LOG"
	startHelperReadyEnv = "PUTNAMI_PYTHON_SERVE_START_HELPER_READY"
	startHelperLife     = 3 * time.Second
)

// TestServeStartHelperProcess is not a test: it is the start helper, and it
// returns at once unless a test started it as one.
func TestServeStartHelperProcess(t *testing.T) {
	if os.Getenv(startHelperEnv) != "server" {
		return
	}
	if os.Getenv(startHelperReadyEnv) != "" {
		line, err := listeningRecord()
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

// listeningRecord is a structured log line with the readiness marker beside
// its message, as a server that announces readiness writes it.
func listeningRecord() (string, error) {
	encoded, err := json.Marshal(map[string]any{
		"severity": "INFO",
		"message":  "listening http://localhost:3000",
		runtimeproto.ReadyLogKey: runtimeproto.ReadyMarker(runtimeproto.ReadyData{
			Target:    runtimeproto.ReadyTargetServer,
			Endpoints: []runtimeproto.ReadyEndpoint{{Scheme: runtimeproto.ReadySchemeHTTP, Host: "localhost", Port: 3000}},
		}),
	})
	return string(encoded), err
}

// Only a line with a valid readiness marker hands the restarts to the loop.
func TestAnnouncesReadiness(t *testing.T) {
	line, err := listeningRecord()
	if err != nil {
		t.Fatal(err)
	}
	if !announcesReadiness(line) {
		t.Errorf("the listening record %s announces no readiness", line)
	}
	for _, other := range []string{
		"INFO:     Uvicorn running on http://127.0.0.1:3000",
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

// Under the CLI's watch loop, a serve watches files until its server
// announces readiness, the event that arms the loop's own watcher, and then
// leaves every restart to the loop: an edit after readiness starts no second
// server. A server that announces no readiness, such as the python-server
// template's uvicorn, keeps the serve's watcher, the only one that restarts
// it. Outside the loop the serve restarts the server after an edit, as before.
func TestWatchServer_HandsRestartsToTheWatchLoopOnceReady(t *testing.T) {
	spectest.Proves(t, "python/experimental-workspace-integration", "a-serve-the-watch-loop-restarts-runs-no-watcher", "the-serve-hands-restarts-to-the-watch-loop-once-the-server-is-ready")
	spectest.Proves(t, "python/experimental-workspace-integration", "a-serve-the-watch-loop-restarts-runs-no-watcher", "an-edit-after-readiness-under-the-watch-loop-starts-no-second-server")
	spectest.Proves(t, "python/experimental-workspace-integration", "a-serve-the-watch-loop-restarts-runs-no-watcher", "a-server-that-announces-no-readiness-still-restarts-under-the-watch-loop")
	if testing.Short() {
		t.Skip("runs the server for several seconds")
	}
	for _, tc := range []struct {
		name                   string
		announceReady, handOff bool
		wantStarts             int
	}{
		{name: "a ready server under the watch loop", announceReady: true, handOff: true, wantStarts: 1},
		{name: "a silent server under the watch loop", announceReady: false, handOff: true, wantStarts: 2},
		{name: "a ready server outside the watch loop", announceReady: true, handOff: false, wantStarts: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := serverStartsAfterOneEdit(t, tc.announceReady, tc.handOff); got != tc.wantStarts {
				t.Errorf("one edit: the server started %d times, want %d", got, tc.wantStarts)
			}
		})
	}
}

// serverStartsAfterOneEdit serves the start helper from a project with one
// Python file, edits that file once the server runs, and returns how many
// times the server started before the serve returned.
func serverStartsAfterOneEdit(t *testing.T, announceReady, handOff bool) int {
	t.Helper()
	project := t.TempDir()
	source := filepath.Join(project, "main.py")
	if err := os.WriteFile(source, []byte("print('hello')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	startLog := filepath.Join(t.TempDir(), "starts.log")
	env := append(os.Environ(), startHelperEnv+"=server", startHelperLogEnv+"="+startLog)
	if announceReady {
		env = append(env, startHelperReadyEnv+"=1")
	}
	emit := jsonl.NewForVersion(runtimeproto.ProtocolVersion)

	returned := make(chan string, 1)
	go func() {
		returned <- watchServer(emit, []string{os.Args[0], "-test.run=^TestServeStartHelperProcess$"}, project, env, make(chan os.Signal), handOff)
	}()

	deadline := time.Now().Add(30 * time.Second)
	for countServerStarts(t, startLog) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the server did not start within 30s")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The server printed its readiness before it logged its start; leave the
	// forwarder time to read it.
	time.Sleep(200 * time.Millisecond)
	if err := os.WriteFile(source, []byte("print('changed')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(source, later, later); err != nil {
		t.Fatal(err)
	}

	select {
	case status := <-returned:
		if status != "OK" {
			t.Fatalf("the serve returned %s, want OK", status)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("the serve did not return within 60s")
	}
	return countServerStarts(t, startLog)
}

func countServerStarts(t *testing.T, startLog string) int {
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
