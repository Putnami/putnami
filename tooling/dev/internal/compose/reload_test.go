package compose

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	runtimeproto "go.putnami.dev/protocol/runtime"
	"go.putnami.dev/tooling/dev/internal/proxy"
)

const reloadRequirement = "an-open-page-reloads-after-a-restart"

// navigate gets url as a browser's navigation does, and returns the answer's
// status and body.
func navigate(t *testing.T, url string) (int, string) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Sec-Fetch-Dest", "document")
	client := http.Client{Timeout: 10 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(body)
}

// splitScript splits a page the address served into the page the serve step
// answered and the reload script's run and count, "" when the address added
// no script.
func splitScript(body string) (page, run, served string) {
	page, tag, found := strings.Cut(body, `<script type="module" src="`+proxy.ReloadScriptPath+"?run=")
	if !found {
		return body, "", ""
	}
	run, rest, _ := strings.Cut(tag, "&served=")
	served, _, _ = strings.Cut(rest, `"`)
	return page, run, served
}

// firstEvent is the data of the first event of the events channel at url.
func firstEvent(ctx context.Context, t *testing.T, url string) string {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer func() { _ = response.Body.Close() }()
	scanner := bufio.NewScanner(response.Body)
	for scanner.Scan() {
		if data, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
			return data
		}
	}
	t.Fatalf("the events channel at %s ended with no event: %v", url, scanner.Err())
	return ""
}

func TestUp_AWatchedMemberRestartReloadsItsOpenPages(t *testing.T) {
	spectest.Proves(t, localSystem, reloadRequirement, "a-watched-member-restart-reloads-its-open-pages")
	fixture := newCompositionFixture(t, fixtureProject{id: "/app", name: "app", cli: fakeCLIRestart})
	ctx, cancel := context.WithTimeout(context.Background(), hangDetector)
	defer cancel()
	comp, err := up(ctx, Options{Workspace: fixture.ws, Executable: fixture.executable, Selection: selectOne(fixture.projects["/app"]), Watch: true, ReadyTimeout: hangDetector}, fixture.deps(nil))
	if err != nil {
		t.Fatalf("Up: %v", err)
	}
	defer comp.Close(context.Background())
	endpoint, _ := comp.Endpoint("/app")
	waitForRestart(ctx, t, fixture, comp, "/app")

	// A page of the second serve step carries the script, at the second count.
	code, body := navigate(t, endpoint+"/page")
	page, run, served := splitScript(body)
	if code != http.StatusOK || page != fixturePage("/app") || run == "" || served != "2" {
		t.Fatalf("navigation after the restart: %d %q, want the page and the script at the second count", code, body)
	}
	// A page of the first serve step reloads: the member serves again.
	if event := firstEvent(ctx, t, endpoint+proxy.ReloadEventsPath+"?run="+run+"&served=1"); event != `{"type":"reload"}` {
		t.Fatalf("event %q, want reload", event)
	}
}

// A member whose serve step reports its completed startup reloads its open
// pages at that report: a page reloaded once its port listens could show an
// application whose start hooks still run.
func TestMemberRuntime_APageReloadsOnceItsApplicationFinishedItsStartup(t *testing.T) {
	spectest.Proves(t, localSystem, reloadRequirement, "a-page-reloads-once-its-application-finished-its-startup")
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, fixturePage("/app"))
	}))
	defer backend.Close()
	_, portText, _ := net.SplitHostPort(backend.Listener.Addr().String())
	port, _ := strconv.Atoi(portText)
	address, err := proxy.ListenMember("/app", 0)
	if err != nil {
		t.Fatalf("ListenMember: %v", err)
	}
	defer func() { _ = address.Close(context.Background()) }()
	address.ReloadPages()
	rt := newMemberRuntime(&Member{Project: &Project{ID: "/app"}}, address, nil, nil, true)
	rt.observeProcess, rt.releaseProcess = func(int, string) {}, func(int) {}
	listening := &runtimeproto.ReadyData{
		Target:    runtimeproto.ReadyTargetServer,
		Endpoints: []runtimeproto.ReadyEndpoint{{Scheme: runtimeproto.ReadySchemeHTTP, Host: "127.0.0.1", Port: port}},
	}
	started := &runtimeproto.ReadyData{Target: runtimeproto.ReadyTargetWorkload}
	servedAt := func() string {
		t.Helper()
		_, body := navigate(t, address.Address()+"/")
		_, _, served := splitScript(body)
		return served
	}

	// The first serve step: the member has not yet said that it reports its
	// startup, so its listening port reloads the pages, and so does its
	// completed startup.
	rt.observeEvent("/app:serve", map[string]any{"type": eventTypeProcess, "group": float64(4242), "leaderStart": "1"})
	rt.observeClaim(listening)
	if served := servedAt(); served != "1" {
		t.Fatalf("a page once the first step listens is served at %q, want 1", served)
	}
	rt.observeClaim(started)
	if served := servedAt(); served != "2" {
		t.Fatalf("a page once the first step started is served at %q, want 2", served)
	}

	// A change restarts it: the next step reloads the pages at its completed
	// startup only.
	rt.observeTaskEnd("/app:serve", &protocolcli.TaskRecord{Status: protocolcli.TaskStatusCanceled})
	rt.observeEvent("/app:serve", map[string]any{"type": eventTypeProcess, "group": float64(4243), "leaderStart": "2"})
	rt.observeClaim(listening)
	if served := servedAt(); served != "2" {
		t.Fatalf("a page once the second step listens is served at %q, want 2: its application has not started", served)
	}
	rt.observeClaim(started)
	if served := servedAt(); served != "3" {
		t.Fatalf("a page once the second step started is served at %q, want 3", served)
	}
}

func TestUp_AnUnwatchedMemberAddsNoReloadScript(t *testing.T) {
	spectest.Proves(t, localSystem, reloadRequirement, "an-unwatched-member-adds-no-reload-script")
	fixture := newCompositionFixture(t,
		fixtureProject{id: "/provider", name: "provider"},
		fixtureProject{id: "/web", name: "web", runsWith: []string{"provider"}},
	)
	for _, run := range []struct {
		name  string
		watch bool
		// unwatched is the member whose address adds no script.
		unwatched string
	}{
		{name: "a member the run does not watch", watch: true, unwatched: "/provider"},
		{name: "a run that watches no member", watch: false, unwatched: "/web"},
	} {
		t.Run(run.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), hangDetector)
			defer cancel()
			comp, err := up(ctx, Options{Workspace: fixture.ws, Executable: fixture.executable, Selection: selectOne(fixture.projects["/web"]), Watch: run.watch, ReadyTimeout: hangDetector}, fixture.deps(nil))
			if err != nil {
				t.Fatalf("Up: %v", err)
			}
			defer comp.Close(context.Background())
			endpoint, _ := comp.Endpoint(run.unwatched)
			if code, body := navigate(t, endpoint+"/page"); code != http.StatusOK || body != fixturePage(run.unwatched) {
				t.Errorf("navigation: %d %q, want the page alone", code, body)
			}
			// The reload paths reach the serve step, which has none.
			if code, _ := get(t, endpoint+proxy.ReloadScriptPath); code != http.StatusNotFound {
				t.Errorf("%s answered %d, want the serve step's 404", proxy.ReloadScriptPath, code)
			}
			if run.watch {
				watched, _ := comp.Endpoint("/web")
				if code, _ := get(t, watched+proxy.ReloadScriptPath); code != http.StatusOK {
					t.Errorf("the watched member's %s answered %d", proxy.ReloadScriptPath, code)
				}
			}
		})
	}
}
