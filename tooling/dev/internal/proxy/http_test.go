package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/porttest"
)

func get(t *testing.T, url, host, accept string) (int, string, http.Header) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), resp.Header
}

func backendPort(t *testing.T, server *httptest.Server) int {
	t.Helper()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(port)
	return n
}

func TestMemberListenerAnswersUnavailableThenForwards(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "a-member-listener-answers-unavailable-until-bound", "the-member-listener-answers-unavailable-then-forwards")
	member, err := ListenMember("app", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = member.Close(context.Background()) }()
	if !strings.HasPrefix(member.Address(), "http://127.0.0.1:") || member.ProjectID() != "app" {
		t.Fatalf("address %q", member.Address())
	}

	status, body, header := get(t, member.Address()+"/health", "", "")
	if status != http.StatusServiceUnavailable || body != BackendNotReadyBody || header.Get("Content-Type") != "application/json" {
		t.Fatalf("before bind: %d %q", status, body)
	}

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Host+" "+r.URL.Path)
	}))
	member.SetBackend(backendPort(t, backend))
	if member.Backend() != backendPort(t, backend) {
		t.Fatal("Backend")
	}
	status, body, _ = get(t, member.Address()+"/hello", "app.localhost:3000", "")
	if status != http.StatusOK || body != "app.localhost:3000 /hello" {
		t.Fatalf("bound: %d %q", status, body)
	}

	// The backend goes away: its port is one that refuses every connection.
	backend.Close()
	member.SetBackend(porttest.Refusing(t).Port)
	status, body, _ = get(t, member.Address()+"/hello", "", "")
	if status != http.StatusServiceUnavailable || body != BackendUnreachableBody {
		t.Fatalf("backend gone: %d %q", status, body)
	}
	member.SetBackend(0)
	if status, body, _ = get(t, member.Address(), "", ""); body != BackendNotReadyBody {
		t.Fatalf("unbound again: %d %q", status, body)
	}
}

func TestAMemberPortInUseFailsTheListen(t *testing.T) {
	t.Parallel()
	first, err := ListenMember("a", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close(context.Background()) }()
	if portFree(first.Port()) {
		t.Fatal("PortFree reports a bound port free")
	}
	_, err = ListenMember("b", first.Port())
	var failure *Error
	if !errors.As(err, &failure) || failure.Code != CodeProxyFailed {
		t.Fatalf("err %v", err)
	}
}

func startFront(t *testing.T) (*Front, *Member, *httptest.Server) {
	t.Helper()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "app "+r.Host+" "+r.URL.Path)
	}))
	t.Cleanup(backend.Close)
	member, err := ListenMember("go-app", 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = member.Close(context.Background()) })
	member.SetBackend(backendPort(t, backend))

	serveable := []Project{
		{ID: "go-app", Path: "/go/samples/application"},
		{ID: "ts-app", Path: "/typescript/samples/application"},
		{ID: "api", Path: "/cloud/api"},
	}
	names := DeriveNames(serveable, serveable)
	front, err := ListenFront(0, []Entry{
		{ProjectID: "go-app", Path: serveable[0].Path, Names: names["go-app"], Address: member.Address(), State: StateReady},
		{ProjectID: "api", Path: serveable[2].Path, Names: names["api"], Address: "http://127.0.0.1:1", State: StateExcluded,
			Command: "putnami serve api --port 21234"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = front.Close(context.Background()) })
	return front, member, backend
}

func TestFrontProxyRoutesByHost(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "one-front-proxy-routes-by-host", "the-front-proxy-routes-by-host")
	front, _, _ := startFront(t)
	port := strconv.Itoa(front.Port())
	base := "http://127.0.0.1:" + port

	status, body, _ := get(t, base+"/x", "Application.Samples.Go.localhost:"+port, "")
	if status != http.StatusOK || body != "app Application.Samples.Go.localhost:"+port+" /x" {
		t.Fatalf("full name: %d %q", status, body)
	}
	// The short name is shared with ts-app, so it routes nowhere.
	if status, _, _ = get(t, base+"/", "application.localhost:"+port, ""); status != http.StatusNotFound {
		t.Fatalf("shared short name: %d", status)
	}
	if status, body, _ = get(t, base+"/", "api.localhost:"+port, ""); status != http.StatusServiceUnavailable || body != BackendUnreachableBody {
		t.Fatalf("excluded project not running: %d %q", status, body)
	}
	status, body, _ = get(t, base+"/", "nope.localhost:"+port, "application/json")
	if status != http.StatusNotFound {
		t.Fatalf("unknown: %d", status)
	}
	var index Index
	if err := json.Unmarshal([]byte(body), &index); err != nil || index.Unknown != "nope" || len(index.Members) != 2 {
		t.Fatalf("unknown index %q: %v", body, err)
	}
	status, body, _ = get(t, base+"/", "example.com", "application/json")
	if status != http.StatusMisdirectedRequest || strings.Contains(body, "go-app") {
		t.Fatalf("foreign host: %d %q", status, body)
	}
}

func TestFrontProxyAnswersTheIndex(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "one-front-proxy-routes-by-host", "the-front-proxy-answers-the-index")
	front, member, _ := startFront(t)
	port := strconv.Itoa(front.Port())
	if front.URL() != "http://localhost:"+port+"/" {
		t.Fatalf("URL %q", front.URL())
	}
	front.SetState("go-app", StateDown)

	status, body, _ := get(t, "http://127.0.0.1:"+port+"/", "localhost:"+port, "application/json")
	if status != http.StatusOK {
		t.Fatalf("index %d", status)
	}
	var index Index
	if err := json.Unmarshal([]byte(body), &index); err != nil {
		t.Fatal(err)
	}
	if len(index.Members) != 2 {
		t.Fatalf("members %+v", index.Members)
	}
	api, app := index.Members[0], index.Members[1]
	if app.ProjectID != "go-app" || app.State != StateDown || app.Address != member.Address() ||
		len(app.URLs) != 1 || app.URLs[0] != "http://application.samples.go.localhost:"+port+"/" ||
		len(app.Names.ShortSharedWith) != 1 {
		t.Fatalf("go-app row %+v", app)
	}
	if api.ProjectID != "api" || api.State != StateExcluded || api.Command == "" || len(api.URLs) != 2 {
		t.Fatalf("api row %+v", api)
	}

	status, page, header := get(t, "http://127.0.0.1:"+port+"/", "localhost:"+port, "text/html")
	if status != http.StatusOK || !strings.HasPrefix(header.Get("Content-Type"), "text/html") ||
		!strings.Contains(page, "application.samples.go.localhost") || !strings.Contains(page, "putnami serve api --port 21234") ||
		!strings.Contains(page, "shared with ts-app") {
		t.Fatalf("html index %d %q", status, page)
	}
}

func TestProxyPackageImportsNoSupervisor(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "the-proxy-package-stands-alone", "the-proxy-package-imports-no-supervisor")
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := parser.ParseFile(fset, file, source, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range parsed.Imports {
			path, _ := strconv.Unquote(spec.Path.Value)
			if strings.HasPrefix(path, "go.putnami.dev/tooling/dev/") {
				t.Fatalf("%s imports %s", file, path)
			}
		}
	}
}

func TestPortFreeSeesAnAcceptingListener(t *testing.T) {
	t.Parallel()
	// A released port reads free. Each attempt releases a new port, as another
	// process may take one before portFree reads it.
	const attempts = 5
	for attempt := 1; ; attempt++ {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := listener.Addr().(*net.TCPAddr).Port
		if portFree(port) {
			_ = listener.Close()
			t.Fatal("PortFree reports an accepting port free")
		}
		_ = listener.Close()
		if portFree(port) {
			return
		}
		if attempt == attempts {
			t.Fatalf("PortFree reports %d released ports busy", attempts)
		}
	}
}

// A listener answers localhost:<port> whichever loopback a client resolves
// localhost to: on a machine with an IPv6 loopback it also listens on ::1 at
// its port, and a chosen port whose ::1 twin another listener holds fails
// rather than leave localhost:<port> to that listener. Without an IPv6
// loopback it listens on 127.0.0.1 alone.
func TestListenerAnswersLocalhostOnBothLoopbacks(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "a-member-listener-answers-unavailable-until-bound", "a-listener-answers-localhost-on-both-loopbacks")
	member, err := ListenMember("app", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = member.Close(context.Background()) }()
	hosts := []string{"127.0.0.1"}
	if ipv6Loopback() {
		hosts = append(hosts, "::1")
	}
	for _, host := range hosts {
		status, body, _ := get(t, "http://"+net.JoinHostPort(host, strconv.Itoa(member.Port()))+"/health", "localhost", "")
		if status != http.StatusServiceUnavailable || body != BackendNotReadyBody {
			t.Errorf("%s: %d %q, want the member listener", host, status, body)
		}
	}
	if !ipv6Loopback() {
		return
	}
	held, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	port := held.Addr().(*net.TCPAddr).Port
	if listener, err := ListenMember("app", port); err == nil {
		_ = listener.Close(context.Background())
		t.Errorf("port %d opened although another listener holds [::1]:%d", port, port)
	}
}

// A watch restart stops the serve step before the next one claims its port:
// a request that falls in the gap, or that the stopped server refused before
// the member heard of the stop, waits for the next serve step and reaches it,
// body included, instead of failing with 503. A member that stopped for good
// answers 503 at once.
func TestMemberHoldsARequestDuringARestart(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "a-member-listener-answers-unavailable-until-bound", "a-request-during-a-restart-waits-for-the-next-serve-step")
	member, err := ListenMember("app", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = member.Close(context.Background()) }()
	next := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, _ = io.WriteString(w, r.Method+" "+r.URL.Path+" "+string(body))
	}))
	defer next.Close()
	post := func() (int, string) {
		t.Helper()
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Post(member.Address()+"/api/users", "application/json", strings.NewReader(`{"user":"a"}`))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	// In the gap: the serve step stopped, the next one claims later.
	member.Restarting()
	go func() {
		time.Sleep(200 * time.Millisecond)
		member.SetBackend(backendPort(t, next))
	}()
	if status, body := post(); status != http.StatusOK || body != `POST /api/users {"user":"a"}` {
		t.Fatalf("during a restart: %d %q", status, body)
	}

	// Refused: the stopped server's port refuses before the member hears of
	// the stop, then the restart and the next claim arrive.
	member.SetBackend(porttest.Refusing(t).Port)
	go func() {
		time.Sleep(100 * time.Millisecond)
		member.Restarting()
		time.Sleep(100 * time.Millisecond)
		member.SetBackend(backendPort(t, next))
	}()
	if status, body := post(); status != http.StatusOK || body != `POST /api/users {"user":"a"}` {
		t.Fatalf("refused during a restart: %d %q", status, body)
	}

	// The next serve step binds the port the refusing one held: the
	// generation, not the port, tells them apart.
	same := httptest.NewUnstartedServer(next.Config.Handler)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	samePort := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	member.SetBackend(samePort)
	go func() {
		time.Sleep(100 * time.Millisecond)
		member.Restarting()
		if l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(samePort))); err == nil {
			same.Listener = l
			same.Start()
		}
		member.SetBackend(samePort)
	}()
	if status, body := post(); status != http.StatusOK || body != `POST /api/users {"user":"a"}` {
		t.Fatalf("next step on the same port: %d %q", status, body)
	}
	same.Close()

	// A restart that reaches no serve step holds requests until the bound
	// from the restart, then answers at once.
	setRestartWait := func(wait time.Duration) {
		member.mu.Lock()
		member.restartWait = wait
		member.mu.Unlock()
	}
	setRestartWait(300 * time.Millisecond)
	member.Restarting()
	if status, _ := post(); status != http.StatusServiceUnavailable {
		t.Fatalf("a restart past its bound: %d", status)
	}
	started := time.Now()
	if status, _ := post(); status != http.StatusServiceUnavailable || time.Since(started) > 200*time.Millisecond {
		t.Fatalf("after the bound: %d in %s, want 503 at once", status, time.Since(started))
	}
	setRestartWait(RestartWait)

	// Stopped for good: no wait.
	member.Restarting()
	member.SetBackend(0)
	started = time.Now()
	if status, body := post(); status != http.StatusServiceUnavailable || body != BackendNotReadyBody {
		t.Fatalf("stopped: %d %q", status, body)
	}
	if waited := time.Since(started); waited > 2*time.Second {
		t.Fatalf("a stopped member held the request %s", waited)
	}
}
