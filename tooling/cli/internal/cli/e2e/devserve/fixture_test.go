//go:build unix

// Package devserve starts real systems through `putnami serve`: the CLI built
// from this tree hands the verb to @putnami/dev's serve-up, built from this
// tree too, which serves every member as a nested `putnami serve` run of the
// same CLI behind its stable address and the worktree's front proxy (ADR 0005
// of @putnami/dev). The members are this test binary in fixture mode. The
// tests start processes and signal them, so they run in their own test
// binary.
package devserve

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"go.putnami.dev/sdk/extension/scratch"
	"go.putnami.dev/tooling/cli/internal/fixtureproc"
)

// fixtureModeEnv runs this binary as a member's serve step: it reads what it
// is from fixture.json in its working directory, the project directory.
const fixtureModeEnv = "PUTNAMI_DEV_SERVE_FIXTURE"

// fixtureStartsEnv names a directory outside the workspace where each member
// records its start, in <pid>.json. runEnv drops every PUTNAMI_ variable, so
// the name has no PUTNAMI_ prefix.
const fixtureStartsEnv = "DEV_SERVE_FIXTURE_STARTS"

// fixtureStart is a member's start record.
type fixtureStart struct {
	Member     string `json:"member"`
	PID        int    `json:"pid"`
	ConfigData string `json:"configData"`
}

func TestMain(m *testing.M) {
	if os.Getenv(fixtureModeEnv) != "" {
		os.Exit(runFixtureWorkload())
	}
	dir, err := scratch.New("putnami-dev-serve-test-")
	if err == nil {
		_ = os.Setenv("PUTNAMI_STORE_DIR", filepath.Join(dir.Path(), "store"))
		_ = os.Setenv("PUTNAMI_ARTIFACT_DIR", filepath.Join(dir.Path(), "artifacts"))
	}
	code := m.Run()
	fixtureproc.Remove()
	if dir != nil {
		_ = dir.Remove()
	}
	os.Exit(code)
}

// fixtureEvent is one runtime protocol v2 line a member prints.
type fixtureEvent struct {
	V       int    `json:"v"`
	Type    string `json:"type"`
	Level   string `json:"level,omitempty"`
	Message string `json:"message,omitempty"`
	Data    any    `json:"data,omitempty"`
}

type readyEndpoint struct {
	Scheme string `json:"scheme"`
	Host   string `json:"host"`
	Port   int    `json:"port"`
}

type readyData struct {
	Target    string          `json:"target"`
	Endpoints []readyEndpoint `json:"endpoints"`
}

func emit(event fixtureEvent) {
	data, _ := json.Marshal(event)
	fmt.Println(string(data))
}

// runFixtureWorkload is one member's serve step: it binds the port it is
// given, announces it with a typed ready event, and answers /, an HTML page
// that shows its pid, /whoami, /pid and /socket, an upgraded stream that
// echoes each line.
func runFixtureWorkload() int {
	var config struct {
		Member string `json:"member"`
	}
	data, err := os.ReadFile("fixture.json")
	if err == nil {
		err = json.Unmarshal(data, &config)
	}
	if err != nil {
		emit(fixtureEvent{V: 2, Type: "log", Level: "error", Message: "fixture.json: " + err.Error()})
		return 2
	}
	if dir := os.Getenv(fixtureStartsEnv); dir != "" {
		record, _ := json.Marshal(fixtureStart{Member: config.Member, PID: os.Getpid(), ConfigData: os.Getenv("CONFIG_DATA")})
		if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(os.Getpid())+".json"), record, 0o600); err != nil {
			return 1
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:"+os.Getenv("PORT"))
	if err != nil {
		return 1
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<!doctype html><title>"+config.Member+"</title><p id=\"pid\">"+strconv.Itoa(os.Getpid())+"</p>")
	})
	mux.HandleFunc("/whoami", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, config.Member) })
	mux.HandleFunc("/pid", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, strconv.Itoa(os.Getpid())) })
	mux.HandleFunc("/socket", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "echo" {
			http.Error(w, "upgrade to echo", http.StatusUpgradeRequired)
			return
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
		_ = rw.Flush()
		for {
			line, err := rw.ReadString('\n')
			if err != nil {
				return
			}
			_, _ = rw.WriteString(config.Member + " " + line)
			_ = rw.Flush()
		}
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	emit(fixtureEvent{V: 2, Type: "ready", Data: readyData{
		Target:    "server",
		Endpoints: []readyEndpoint{{Scheme: "http", Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port}},
	}})
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	for {
		select {
		case <-stop:
			_ = server.Close()
			return 0
		case <-time.After(50 * time.Millisecond):
			if os.Getppid() == 1 {
				return 0
			}
		}
	}
}

// newFixture writes a workspace in a fresh directory, commits it, and returns
// its root: /devserve/provider serves, /devserve/app runs with it, ids no
// other suite serves, so no other test takes their preferred ports; both through
// @acme/serve-fixture, whose serve task is this test binary in fixture mode,
// and the workspace holds @putnami/dev with its tasks running runtimePath.
func newFixture(t *testing.T, runtimePath string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "workspace")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command, _ := json.Marshal(executable)
	for _, file := range [][2]string{
		{".gitignore", ".putnami/\n.gen/\n"},
		{"putnami.workspace.json", `{"name":"dev-serve","includes":["fixture-extension","dev-extension","devserve/provider","devserve/app"]}` + "\n"},
		{"dev-extension/putnami.json", `{"name":"@putnami/dev"}` + "\n"},
		{"dev-extension/putnami.extension.json", devManifest(t, runtimePath)},
		{"fixture-extension/putnami.json", `{"name":"@acme/serve-fixture"}` + "\n"},
		{"fixture-extension/putnami.extension.json", fmt.Sprintf(`{
  "name": "@acme/serve-fixture",
  "version": "0.1.0",
  "cliContract": 11,
  "commands": {
    "serve": {
      "description": "Serve a fixture workload.",
      "traits": {"workload": "serve"},
      "flags": {
        "port": {"type": "number", "default": 3000},
        "watch": {"type": "boolean", "default": true}
      },
      "run": [{"id": "serve", "task": "serve-run"}]
    }
  },
  "tasks": {
    "serve-run": {
      "description": "Long-lived fixture workload that announces typed readiness.",
      "kind": "command",
      "command": %s,
      "env": {%q: "1"},
      "cache": false,
      "timeoutMs": -1,
      "declares": {"effects": ["network", "process"]}
    }
  }
}
`, command, fixtureModeEnv)},
		{"devserve/provider/putnami.json", `{"name":"provider","extensions":["@acme/serve-fixture"]}` + "\n"},
		{"devserve/provider/fixture.json", `{"member":"/devserve/provider"}` + "\n"},
		{"devserve/app/putnami.json", `{"name":"app","extensions":["@acme/serve-fixture"],"runsWith":["provider"]}` + "\n"},
		{"devserve/app/fixture.json", `{"member":"/devserve/app"}` + "\n"},
		{"devserve/app/src/main.txt", "app\n"},
	} {
		writeFixtureFile(t, root, file[0], file[1])
	}
	git(t, root, "init", "-q", "--initial-branch=main")
	git(t, root, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false",
		"add", "-A")
	git(t, root, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false",
		"commit", "-q", "-m", "the workspace")
	return root
}

// devManifest is the shipped @putnami/dev manifest with its runtime replaced
// by the executable at runtimePath.
func devManifest(t *testing.T, runtimePath string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", "dev", "putnami.extension.json"))
	if err != nil {
		t.Fatalf("read the shipped @putnami/dev manifest: %v", err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	delete(manifest, "runtime")
	tasks, _ := manifest["tasks"].(map[string]any)
	for _, task := range tasks {
		if definition, ok := task.(map[string]any); ok && definition["command"] == "{extensionRuntime}" {
			definition["command"] = runtimePath
		}
	}
	out, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(out) + "\n"
}

// devRuntime builds the @putnami/dev executable once, as tooling/dev/bin/prepare
// does, and returns its path.
var devRuntime = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "putnami-dev-runtime-")
	if err != nil {
		return "", err
	}
	output := filepath.Join(dir, "putnami-dev")
	cmd := exec.Command("go", "build", "-o", output, "./cmd/putnami-dev")
	cmd.Dir = filepath.Join("..", "..", "..", "..", "..", "dev")
	cmd.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build the @putnami/dev runtime: %w\n%s", err, out)
	}
	return output, nil
})

func runtimeFor(t *testing.T) string {
	t.Helper()
	path, err := devRuntime()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// runEnv is the environment of one run: this process's, without the
// variables that bind a run to a commit, select an output mode or point git
// elsewhere, with the store and artifact roots TestMain set, and home as the
// Putnami home that holds the worktree records.
func runEnv(t *testing.T, home string) []string {
	t.Helper()
	var env []string
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if name == "HOME" || strings.HasPrefix(name, "GIT_") {
			continue
		}
		if strings.HasPrefix(name, "PUTNAMI_") && name != "PUTNAMI_STORE_DIR" && name != "PUTNAMI_ARTIFACT_DIR" {
			continue
		}
		env = append(env, entry)
	}
	return append(env, "HOME="+t.TempDir(), "PUTNAMI_HOME="+home, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"LC_ALL=C", "DO_NOT_TRACK=1", "PUTNAMI_MACHINE=off")
}

func requireFixtureTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"git", "go"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not available", tool)
		}
	}
}

func writeFixtureFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "LC_ALL=C", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_DATE=2026-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// lockedBuffer is a buffer a process writes while the test reads it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// startDocument is the part of the start document these tests read.
type startDocument struct {
	Data struct {
		Run     string `json:"run"`
		Front   string `json:"front"`
		Members []struct {
			Project string   `json:"project"`
			Address string   `json:"address"`
			URLs    []string `json:"urls"`
			State   string   `json:"state"`
		} `json:"members"`
	} `json:"data"`
}

func (d startDocument) address(project string) string {
	for _, member := range d.Data.Members {
		if member.Project == project {
			return member.Address
		}
	}
	return ""
}

// system is a running `putnami serve`.
type system struct {
	cmd    *exec.Cmd
	stdout *lockedBuffer
	stderr *lockedBuffer
	done   chan error
	start  startDocument
}

// serve starts `putnami serve <args> --output=jsonl` in root under home and
// waits for its start document, every member ready. The test's end stops it
// with SIGTERM.
func serve(t *testing.T, cli, root, home, starts string, args ...string) *system {
	t.Helper()
	s, err := launch(t, cli, root, home, starts, args...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// launch is serve without failing the test, so a goroutine may call it.
func launch(t *testing.T, cli, root, home, starts string, args ...string) (*system, error) {
	cmd := exec.Command(cli, append(append([]string{"serve"}, args...), "--output=jsonl")...)
	cmd.Dir = root
	cmd.Env = append(runEnv(t, home), fixtureStartsEnv+"="+starts)
	s := &system{cmd: cmd, stdout: &lockedBuffer{}, stderr: &lockedBuffer{}, done: make(chan error, 1)}
	cmd.Stdout, cmd.Stderr = s.stdout, s.stderr
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var exited sync.Once
	wait := make(chan struct{})
	go func() {
		err := cmd.Wait()
		s.done <- err
		exited.Do(func() { close(wait) })
	}()
	t.Cleanup(func() {
		select {
		case <-wait:
			return
		default:
		}
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-wait:
		case <-time.After(2 * time.Minute):
			_ = cmd.Process.Kill()
		}
	})
	deadline := time.After(3 * time.Minute)
	for !strings.Contains(s.stdout.String(), "\n") {
		select {
		case <-wait:
			return nil, fmt.Errorf("putnami serve exited before its start document\nstdout:\n%s\nstderr:\n%s", s.stdout.String(), s.stderr.String())
		case <-deadline:
			return nil, fmt.Errorf("no start document within 3m\nstderr:\n%s", s.stderr.String())
		case <-time.After(50 * time.Millisecond):
		}
	}
	line := strings.SplitN(s.stdout.String(), "\n", 2)[0]
	if err := json.Unmarshal([]byte(line), &s.start); err != nil {
		return nil, fmt.Errorf("%w: %s", err, line)
	}
	for _, member := range s.start.Data.Members {
		if member.State != "ready" {
			return nil, fmt.Errorf("%s is %s at start\nstdout:\n%s\nstderr:\n%s", member.Project, member.State, line, s.stderr.String())
		}
	}
	return s, nil
}

// answer is the body /path answers at url, with Host host when set, or "" when
// nothing answers 200.
func answer(url, host string) string {
	request, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return ""
	}
	if host != "" {
		request.Host = host
	}
	response, err := (&http.Client{Timeout: 5 * time.Second}).Do(request)
	if err != nil {
		return ""
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK {
		return ""
	}
	return string(body)
}

// echoThrough opens an upgraded stream at address with Host host, and
// returns what the backend echoes to one line.
func echoThrough(t *testing.T, address, host, line string) string {
	t.Helper()
	conn, err := net.DialTimeout("tcp", strings.TrimPrefix(address, "http://"), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	_, _ = fmt.Fprintf(conn, "GET /socket HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n", host)
	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(status, "101") {
		t.Fatalf("upgrade through %s: %q %v", address, status, err)
	}
	for {
		header, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if header == "\r\n" {
			break
		}
	}
	_, _ = io.WriteString(conn, line+"\n")
	echo, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("echo through %s: %v", address, err)
	}
	return strings.TrimSuffix(echo, "\n")
}
