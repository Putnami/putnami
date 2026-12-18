package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
)

// The command tests run serve-up, the supervisor of `putnami serve`, as the
// dev runtime does, against a fixture workspace whose members' serve runs are
// the fake CLI. They pin the start, exit and failure documents byte for byte
// against their goldens, after normalizing what differs between runs: the
// composition id, ports and durations.
//
// PUTNAMI_UPDATE_COMPOSE_GOLDENS=1 rewrites the goldens.

const composeGoldenDir = "testdata/serve-run"

var updateComposeGoldens = os.Getenv("PUTNAMI_UPDATE_COMPOSE_GOLDENS") == "1"

// documentLines is a writer that hands each complete line to a channel.
type documentLines struct {
	mu      sync.Mutex
	pending bytes.Buffer
	lines   chan string
}

func newDocumentLines() *documentLines {
	return &documentLines{lines: make(chan string, 16)}
}

func (d *documentLines) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pending.Write(p)
	for {
		line, err := d.pending.ReadString('\n')
		if err != nil {
			d.pending.Reset()
			d.pending.WriteString(line)
			return len(p), nil
		}
		d.lines <- strings.TrimSuffix(line, "\n")
	}
}

// commandRun is one Run of the command in a goroutine.
type commandRun struct {
	stdout *documentLines
	stderr *lockedBuffer
	code   chan int
	cancel context.CancelFunc
}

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

func startCommand(t *testing.T, fixture *compositionFixture, mode protocolcli.OutputMode, args ...string) *commandRun {
	t.Helper()
	return startRequest(t, fixture, Request{Args: args, Output: mode})
}

// selectFirst turns a leading positional of args, a project name or id, into
// the selection putnami hands serve-up, as the CLI promotes it to the
// selector, and returns the remaining arguments.
func selectFirst(ws *Workspace, req Request) Request {
	if req.Selection.Selected != nil || len(req.Args) == 0 || strings.HasPrefix(req.Args[0], "-") {
		return req
	}
	project := ws.ProjectByName(req.Args[0])
	if project == nil {
		project = ws.ProjectByID(req.Args[0])
	}
	if project != nil {
		req.Selection = Selection{Selected: []string{project.ID}}
	}
	req.Args = req.Args[1:]
	return req
}

// startRequest runs req in the fixture's workspace, with the fixture's
// executable and the run's own context and streams.
func startRequest(t *testing.T, fixture *compositionFixture, req Request) *commandRun {
	t.Helper()
	req = selectFirst(fixture.ws, req)
	ctx, cancel := context.WithCancel(context.Background())
	run := &commandRun{stdout: newDocumentLines(), stderr: &lockedBuffer{}, code: make(chan int, 1), cancel: cancel}
	req.Ctx, req.Workspace, req.Executable = ctx, fixture.ws, fixture.executable
	req.Stdout, req.Stderr = run.stdout, run.stderr
	go func() { run.code <- Run(req) }()
	t.Cleanup(cancel)
	return run
}

// line returns the next stdout line, failing the test when none arrives.
func (r *commandRun) line(t *testing.T) string {
	t.Helper()
	select {
	case line := <-r.stdout.lines:
		return line
	case code := <-r.code:
		r.code <- code
		select {
		case line := <-r.stdout.lines:
			return line
		default:
		}
		t.Fatalf("compose exited %d before the next document\nstderr:\n%s", code, r.stderr.String())
	case <-time.After(hangDetector):
		t.Fatalf("no document on stdout within %s\nstderr:\n%s", hangDetector, r.stderr.String())
	}
	return ""
}

// wait returns the exit code and the stdout lines not read yet.
func (r *commandRun) wait(t *testing.T) (int, []string) {
	t.Helper()
	var code int
	select {
	case code = <-r.code:
	case <-time.After(hangDetector):
		t.Fatalf("compose did not return within %s\nstderr:\n%s", hangDetector, r.stderr.String())
	}
	var rest []string
	for {
		select {
		case line := <-r.stdout.lines:
			rest = append(rest, line)
		default:
			return code, rest
		}
	}
}

// The normalizers replace what changes between runs. A port of 0 stays: the
// exit document reports it for a stopped backend. Every timing is replaced,
// 0 included: a member can claim readiness within a millisecond.
var (
	loopbackPort  = regexp.MustCompile(`127\.0\.0\.1:[0-9]+`)
	localhostPort = regexp.MustCompile(`localhost:[0-9]+/`)
	compositionID = regexp.MustCompile(`\b[0-9a-f]{16}\b`)
	portMember    = regexp.MustCompile(`"(backendPort|port)":[1-9][0-9]*`)
	timingMember  = regexp.MustCompile(`"(readyMs|durationMs|pid)":[0-9]+`)
)

// normalizeDocument rewrites, in the document's own bytes, what differs
// between two runs of the same composition: the composition id, ports,
// durations and the temporary root. Member order and key order stay as the
// command wrote them.
func normalizeDocument(t *testing.T, root, line string) string {
	t.Helper()
	if !json.Valid([]byte(line)) {
		t.Fatalf("stdout line is not one JSON document:\n%s", line)
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		line = strings.ReplaceAll(line, resolved, "<root>")
	}
	line = strings.ReplaceAll(line, root, "<root>")
	line = loopbackPort.ReplaceAllString(line, "127.0.0.1:<port>")
	line = localhostPort.ReplaceAllString(line, "localhost:<front>/")
	line = compositionID.ReplaceAllString(line, "<composition>")
	line = portMember.ReplaceAllString(line, `"$1":"<port>"`)
	return timingMember.ReplaceAllString(line, `"$1":"<$1>"`)
}

// assertGolden compares a run's exit code and normalized documents with the
// golden named name.
func assertGolden(t *testing.T, name string, code int, documents []string) {
	t.Helper()
	got := fmt.Sprintf("exit %d\n", code) + strings.Join(documents, "\n") + "\n"
	path := filepath.Join(composeGoldenDir, name+".golden")
	if updateComposeGoldens {
		writeFile(t, path, got)
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v (regenerate with: PUTNAMI_UPDATE_COMPOSE_GOLDENS=1 ./putnamiw test --projects /tooling/dev --run Command --no-cache --no-enforce-coverage)", path, err)
	}
	if string(want) != got {
		t.Errorf("%s drifted from its golden.\n--- want\n%s\n--- got\n%s", path, want, got)
	}
}

// A stopped composition writes its start document, then its exit document
// with the clean teardown, and exits 0. Each member's environment document
// travels on its serve run's stdin alone: no argument and no file the
// composition wrote holds it.
func TestRun_TheStartAndExitDocumentsKeepTheirBytes(t *testing.T) {
	spectest.Proves(t, "tooling/workload-qualification", serveRunRequirement, "the-start-exit-and-verdict-documents-keep-their-bytes")
	spectest.Proves(t, "tooling/workload-qualification", serveRunRequirement, "the-environment-document-reaches-no-session-file")
	spectest.Proves(t, "tooling/local-system", "the-start-document-names-addresses-and-urls", "the-start-document-names-addresses-and-urls")
	fixture := newCompositionFixture(t,
		fixtureProject{id: "/provider", name: "provider"},
		fixtureProject{id: "/app", name: "app", runsWith: []string{"provider"}},
	)
	writeFile(t, filepath.Join(fixture.root, "provider", "schema", "openapi.json"),
		`{"x-putnami-client":{"protocolVersion":1,"service":{"id":"items","audience":"urn:acme:items"},"credentials":{}}}`)
	run := startCommand(t, fixture, protocolcli.OutputJSONL, "app", "--port", "0", "--no-watch", "--ready-timeout", "60s")
	start := run.line(t)

	var envelope struct {
		Data Status `json:"data"`
	}
	if err := json.Unmarshal([]byte(start), &envelope); err != nil || len(envelope.Data.Members) != 2 {
		t.Fatalf("start document = %s (%v)\nstderr:\n%s", start, err, run.stderr.String())
	}
	if code, body := get(t, envelope.Data.Members[1].Address+"/whoami"); code != 200 || !strings.HasPrefix(body, "/app host=127.0.0.1:") {
		t.Errorf("the target's proxy answered %d %q", code, body)
	}
	if record := fixture.record(t, "/app"); len(record.ServiceKeys) != 2 || record.ConfigSections[0] != SectionClients {
		t.Errorf("the target's document = %+v, want the clients section naming its provider", record)
	}

	run.cancel()
	code, rest := run.wait(t)
	if code != 0 || len(rest) != 1 {
		t.Fatalf("exit %d with %d more documents %q\nstderr:\n%s", code, len(rest), rest, run.stderr.String())
	}
	assertGolden(t, "start-and-exit", code, []string{normalizeDocument(t, fixture.root, start), normalizeDocument(t, fixture.root, rest[0])})
	if dirs := leaseDirs(t, fixture.root); len(dirs) != 0 {
		t.Errorf("lease directories left after a clean stop: %v", dirs)
	}

	for _, id := range []string{"/provider", "/app"} {
		argv := fixture.argv(t, id)
		if !strings.Contains(strings.Join(argv, " "), "--serve-env -") {
			t.Errorf("%s started as %v, without its document on stdin", id, argv)
		}
		assertHoldsNoDocument(t, filepath.Join(fixture.root, strings.TrimPrefix(id, "/"), fakeCLIArgsFile))
	}
	_ = filepath.WalkDir(filepath.Join(fixture.root, ".putnami"), func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			assertHoldsNoDocument(t, path)
		}
		return nil
	})
}

// assertHoldsNoDocument fails when the file at path holds the environment
// document: its CONFIG_DATA variable or a section of the document.
func assertHoldsNoDocument(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, needle := range []string{configDataEnv, `"clients":{"services"`} {
		if bytes.Contains(data, []byte(needle)) {
			t.Errorf("%s holds %s of the environment document", path, needle)
		}
	}
}

// A member that fails before it is ready leaves the others running: its
// dependant still starts, the start document marks it down with its failure,
// stderr names it, and the run exits 1 at the stop since it is still down.
func TestRun_AMemberThatFailsLeavesTheOthersRunning(t *testing.T) {
	spectest.Proves(t, "tooling/local-system", "a-failed-member-keeps-the-system-running",
		"a-member-that-fails-before-ready-leaves-the-others-running")
	spectest.Proves(t, "tooling/local-system", "a-failed-member-keeps-the-system-running",
		"a-member-down-at-stop-exits-one")
	spectest.Proves(t, "tooling/workload-qualification", serveRunRequirement, "the-start-exit-and-verdict-documents-keep-their-bytes")
	for _, tc := range []struct {
		name string
		mode string
		cli  string
	}{
		{"ready-timeout", fixtureNeverReady, ""},
		{"member-exited", fixtureExitEarly, ""},
		{"prepare-failed", "", fakeCLIFailPrepare},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newCompositionFixture(t,
				fixtureProject{id: "/provider", name: "provider", mode: tc.mode, cli: tc.cli},
				fixtureProject{id: "/app", name: "app", runsWith: []string{"provider"}},
			)
			run := startCommand(t, fixture, protocolcli.OutputJSONL, "app", "--port", "0", "--no-watch", "--ready-timeout", "2s")
			start := run.line(t)
			var envelope struct {
				Data Status `json:"data"`
			}
			if err := json.Unmarshal([]byte(start), &envelope); err != nil || len(envelope.Data.Members) != 2 {
				t.Fatalf("start document = %s (%v)\nstderr:\n%s", start, err, run.stderr.String())
			}
			provider, app := envelope.Data.Members[0], envelope.Data.Members[1]
			wantCode := "serve." + strings.ReplaceAll(tc.name, "-", "_")
			if provider.State != StateDown || provider.Failure == nil || provider.Failure.Code != wantCode || app.State != StateReady {
				t.Errorf("members = %+v, want the provider down with %s and the app ready", envelope.Data.Members, wantCode)
			}
			if code, body := get(t, app.Address+"/whoami"); code != 200 || !strings.HasPrefix(body, "/app host=") {
				t.Errorf("the app's proxy answered %d %q", code, body)
			}
			if code, _ := get(t, provider.Address+"/whoami"); code != 503 {
				t.Errorf("the failed provider's proxy answered %d, want 503", code)
			}
			if want := "putnami: " + wantCode + ": /provider: "; !strings.Contains(run.stderr.String(), want) {
				t.Errorf("stderr = %q, want the error line %q", run.stderr.String(), want)
			}
			// One failure, one report: the serve run's exit after its failed
			// step is not told again.
			time.Sleep(200 * time.Millisecond)
			if got := strings.Count(run.stderr.String(), ": /provider: "); got != 1 {
				t.Errorf("stderr reports the provider %d times, want once:\n%s", got, run.stderr.String())
			}
			run.cancel()
			code, documents := run.wait(t)
			if code != protocolcli.ExitFailure || len(documents) != 1 {
				t.Fatalf("exit %d with documents %q\nstderr:\n%s", code, documents, run.stderr.String())
			}
			assertGolden(t, tc.name, code, []string{normalizeDocument(t, fixture.root, start), normalizeDocument(t, fixture.root, documents[0])})
			if dirs := leaseDirs(t, fixture.root); len(dirs) != 0 {
				t.Errorf("lease directories left after the stop: %v", dirs)
			}
		})
	}
}

// A refused invocation exits 2 with its usage error before anything starts;
// in text mode the error is the one line on stderr.
func TestRun_RefusesAnInvocationBeforeAnythingStarts(t *testing.T) {
	fixture := newCompositionFixture(t, fixtureProject{id: "/app", name: "app"}, fixtureProject{id: "/lib", name: "lib"})
	one := Selection{Selected: []string{"/app"}}
	two := Selection{Selected: []string{"/app", "/lib"}}
	cases := map[string]struct {
		sel  Selection
		args []string
		want string
	}{
		"bad port":            {one, []string{"--port", "web"}, `--port "web" is not a TCP port`},
		"port of two members": {two, []string{"--port", "4100"}, "--port sets the port of one member"},
		"bad ready timeout":   {one, []string{"--ready-timeout=-5s"}, `--ready-timeout "-5s" is not a positive duration`},
		"bad watch":           {one, []string{"--watch=sometimes"}, `"sometimes" is not a boolean for --watch`},
		"flag without value":  {one, []string{"--port"}, "flag --port requires a value"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run(Request{Ctx: t.Context(), Workspace: fixture.ws, Selection: tc.sel, Args: tc.args, Executable: fixture.executable, Stdout: &stdout, Stderr: &stderr})
			if code != protocolcli.ExitUsage || stdout.Len() != 0 || !strings.HasPrefix(stderr.String(), "putnami: "+tc.want) {
				t.Errorf("exit %d, stdout %q, stderr %q, want 2 and %q", code, stdout.String(), stderr.String(), tc.want)
			}
		})
	}
	var stdout, stderr bytes.Buffer
	code := Run(Request{Ctx: t.Context(), Workspace: fixture.ws, Selection: two, Args: []string{"--port", "1"}, Output: protocolcli.OutputJSON, Executable: fixture.executable, Stdout: &stdout, Stderr: &stderr})
	var envelope protocolcli.Result
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil || code != protocolcli.ExitUsage || envelope.Command != CommandPath ||
		envelope.Error == nil || envelope.Error.Code != "usage" {
		t.Errorf("json refusal: exit %d, envelope %s (%v)", code, stdout.String(), err)
	}
	if _, err := os.Stat(filepath.Join(fixture.root, "app", fakeCLIArgsFile)); err == nil {
		t.Error("a refused invocation started a serve run")
	}
}

// A selection whose projects are none of them serveable is refused before
// anything starts, and names the projects it skipped.
func TestRun_ASelectionWithNoServeableProjectIsRefused(t *testing.T) {
	spectest.Proves(t, "tooling/local-system", "members-are-the-selection-and-its-upstream",
		"a-selection-with-no-serveable-project-is-refused")
	fixture := newCompositionFixture(t, fixtureProject{id: "/app", name: "app"}, fixtureProject{id: "/client", name: "client"})
	var stdout, stderr bytes.Buffer
	code := Run(Request{
		Ctx: t.Context(), Workspace: fixture.ws, Executable: fixture.executable, Output: protocolcli.OutputJSON,
		Selection: Selection{Serveable: []string{"/app"}, Selected: []string{"/client"}},
		Stdout:    &stdout, Stderr: &stderr,
	})
	var envelope protocolcli.Result
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil || code != protocolcli.ExitFailure ||
		!strings.Contains(stdout.String(), `"serve.nothing_to_serve"`) || !strings.Contains(stdout.String(), "not serveable: /client") {
		t.Errorf("exit %d, envelope %s (%v)", code, stdout.String(), err)
	}
	if _, err := os.Stat(filepath.Join(fixture.root, "client", fakeCLIArgsFile)); err == nil {
		t.Error("a refused selection started a serve run")
	}
}

// A member that stops on its own after it was ready leaves the system
// running: stderr reports it with its output tail, and the run exits 1 at the
// stop since it is down. The members' serve logs reach stderr: stdout holds
// the tables alone.
func TestRun_AMemberThatExitsAfterReadyIsReportedAndTheRunExitsOne(t *testing.T) {
	spectest.Proves(t, "tooling/local-system", "a-failed-member-keeps-the-system-running",
		"a-member-down-at-stop-exits-one")
	fixture := newCompositionFixture(t, fixtureProject{id: "/app", name: "app", mode: fixtureListenThenExit})
	run := startCommand(t, fixture, "", "app", "--port", "0", "--no-watch")
	table := run.line(t)
	if !strings.HasPrefix(table, "  system ") || !strings.HasSuffix(table, ": 1 member(s) (isolation none, primary run)") {
		t.Fatalf("start table = %q", table)
	}
	if index := run.line(t); !strings.HasPrefix(index, "    index http://localhost:") {
		t.Fatalf("index line = %q", index)
	}
	member := run.line(t)
	proxyURL := strings.Fields(member)[1]
	url := strings.TrimSpace(run.line(t))
	if !strings.HasPrefix(url, "http://app.localhost:") {
		t.Fatalf("url line = %q", url)
	}
	if blank, open := run.line(t), run.line(t); blank != "" || open != "  open "+proxyURL+"  or  "+url {
		t.Fatalf("the start output ends with %q, %q, want the addresses to open %s and %s", blank, open, proxyURL, url)
	}
	if index := run.line(t); !strings.HasSuffix(index, "/ is an index of the members, not an app") {
		t.Fatalf("the start output does not say the front is an index: %q", index)
	}
	if code, _ := get(t, proxyURL+"/exit"); code != 200 {
		t.Fatalf("GET /exit answered %d", code)
	}
	deadline := time.Now().Add(hangDetector)
	for !strings.Contains(run.stderr.String(), "putnami: serve.member_exited: /app: ") {
		if time.Now().After(deadline) {
			t.Fatalf("the member's exit was not reported:\n%s", run.stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	run.cancel()
	code, rest := run.wait(t)
	if code != protocolcli.ExitFailure || len(rest) != 1 || !strings.HasSuffix(rest[0], "stopped: cleanup clean") {
		t.Fatalf("exit %d with %q\nstderr:\n%s", code, rest, run.stderr.String())
	}
	stderr := run.stderr.String()
	for _, want := range []string{"[/app:serve~generate] " + fakeCLIGenerated + "\n", "last output of /app:\n", "putnami: serve.member_down: /app: down when the system stopped"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
}

// --port places the one selected project on localhost:<port> for every
// client: the habit of localhost:3000 and a test runner whose request context
// resolves localhost to ::1 or to 127.0.0.1 reach the app, not the front's
// index. Asked for the port the worktree's front held, the front moves to
// another one, and the start document names the project's address on that
// port.
func TestRun_APortAnswersTheProjectOnLocalhostBeforeTheFront(t *testing.T) {
	spectest.Proves(t, "tooling/local-system", "per-project-flags-reach-the-selected-members",
		"port-answers-the-project-on-localhost-before-the-front")
	fixture := newCompositionFixture(t, fixtureProject{id: "/app", name: "app"})
	start := func(args ...string) (Status, *commandRun) {
		t.Helper()
		run := startCommand(t, fixture, protocolcli.OutputJSONL, append([]string{"app", "--no-watch"}, args...)...)
		var envelope struct {
			Data Status `json:"data"`
		}
		if line := run.line(t); json.Unmarshal([]byte(line), &envelope) != nil || len(envelope.Data.Members) != 1 {
			t.Fatalf("start document = %s\nstderr:\n%s", line, run.stderr.String())
		}
		return envelope.Data, run
	}
	stop := func(run *commandRun) {
		t.Helper()
		run.cancel()
		if code, _ := run.wait(t); code != 0 {
			t.Fatalf("exit %d\nstderr:\n%s", code, run.stderr.String())
		}
	}

	first, run := start()
	frontPort := portOf(strings.TrimSuffix(first.Front, "/"))
	stop(run)
	if frontPort == 0 {
		t.Fatalf("the first run opened no front: %+v", first)
	}

	status, run := start("--port", fmt.Sprint(frontPort))
	defer stop(run)
	if want := fmt.Sprintf("http://127.0.0.1:%d", frontPort); status.Members[0].Address != want {
		t.Fatalf("the project's address = %s, want %s", status.Members[0].Address, want)
	}
	if status.Front == "" || portOf(strings.TrimSuffix(status.Front, "/")) == frontPort {
		t.Fatalf("the front = %q, want it moved off port %d", status.Front, frontPort)
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(t.Context(), "localhost")
	if err != nil || len(addrs) == 0 {
		t.Fatalf("resolve localhost: %v %v", addrs, err)
	}
	client := http.Client{Timeout: 10 * time.Second}
	ipv6 := false
	if probe, err := net.Listen("tcp6", "[::1]:0"); err == nil {
		ipv6 = true
		_ = probe.Close()
	}
	for _, addr := range addrs {
		// A host whose /etc/hosts maps localhost to ::1 without an IPv6
		// loopback leaves no client a way to that address.
		if !addr.IP.IsLoopback() || (addr.IP.To4() == nil && !ipv6) {
			continue
		}
		req, err := http.NewRequest(http.MethodGet, "http://"+net.JoinHostPort(addr.IP.String(), fmt.Sprint(frontPort))+"/whoami", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = fmt.Sprintf("localhost:%d", frontPort)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("GET localhost:%d through %s: %v", frontPort, addr.IP, err)
		}
		body := make([]byte, 64)
		n, _ := resp.Body.Read(body)
		_ = resp.Body.Close()
		if resp.StatusCode != 200 || !strings.HasPrefix(string(body[:n]), "/app host=localhost:") {
			t.Errorf("localhost:%d through %s answered %d %q, want the app", frontPort, addr.IP, resp.StatusCode, body[:n])
		}
	}
}
