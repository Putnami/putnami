package proxy

import (
	"bufio"
	"compress/gzip"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
)

const reloadRequirement = "a-reloading-address-reloads-its-open-pages"

// reloadWait bounds every wait of these tests. It detects a hang; it is not a
// latency assertion.
const reloadWait = 10 * time.Second

// rawClient sends what the request carries and reads the body as sent: it
// neither asks for nor undoes a compression of its own.
var rawClient = &http.Client{Timeout: reloadWait, Transport: &http.Transport{DisableCompression: true}}

// fetch sends method to url with header, and returns the answer and its body.
func fetch(t *testing.T, method, url string, header map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range header {
		req.Header.Set(name, value)
	}
	resp, err := rawClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(body)
}

// navigation is the header of a browser's navigation to a document.
func navigation(extra map[string]string) map[string]string {
	header := map[string]string{"Sec-Fetch-Dest": "document", "Accept-Encoding": "gzip, br"}
	for name, value := range extra {
		header[name] = value
	}
	return header
}

// openEvents opens the events channel at url and returns each event's data,
// in order; the channel closes when the stream ends.
func openEvents(t *testing.T, url string) <-chan string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("events: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	events := make(chan string, 16)
	go func() {
		defer close(events)
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			if data, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
				events <- data
			}
		}
	}()
	return events
}

// nextEvent is the next event of events, failing the test when the channel
// ends or none comes.
func nextEvent(t *testing.T, events <-chan string) string {
	t.Helper()
	select {
	case event, ok := <-events:
		if !ok {
			t.Fatal("the events channel ended")
		}
		return event
	case <-time.After(reloadWait):
		t.Fatal("no event")
	}
	return ""
}

func reloadingMember(t *testing.T) *Member {
	t.Helper()
	member, err := ListenMember("app", 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = member.Close(context.Background()) })
	member.ReloadPages()
	return member
}

// freePort is a port of 127.0.0.1 nothing listens on.
func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	return port
}

const reloadEventData = `{"type":"reload"}`

func TestANavigationGetsTheReloadScript(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, reloadRequirement, "a-navigation-gets-the-reload-script")
	const page = "<!doctype html><html><body><p>hello</p></body></html>"
	const policy = "default-src 'self'; script-src 'self' 'nonce-r4nd0m+/='"
	release := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/":
			header.Set("Content-Security-Policy", policy)
			header.Set("ETag", `"v1"`)
			header.Set("Last-Modified", "Wed, 02 Dec 2026 10:00:00 GMT")
			if r.Header.Get("If-None-Match") == `"v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
				header.Set("Content-Encoding", "gzip")
				compressed := gzip.NewWriter(w)
				_, _ = io.WriteString(compressed, page)
				_ = compressed.Close()
				return
			}
			_, _ = io.WriteString(w, page)
		case "/stream":
			_, _ = io.WriteString(w, "<!doctype html><p>first</p>")
			_ = http.NewResponseController(w).Flush()
			<-release
			_, _ = io.WriteString(w, "<p>last</p>")
		}
	}))
	defer backend.Close()
	member := reloadingMember(t)
	member.SetBackend(backendPort(t, backend))
	member.Serving()
	source := "/_putnami/serve/page.js?run=" + member.pages.run + "&served=1"

	// A page the browser revalidates comes back whole, uncompressed and
	// uncached, with the tag after its last byte and the policy's nonce.
	resp, body := fetch(t, http.MethodGet, member.Address()+"/", navigation(map[string]string{"If-None-Match": `"v1"`}))
	wantTag := `<script type="module" nonce="r4nd0m+/=" src="` + source + `"></script>`
	if resp.StatusCode != http.StatusOK || body != page+wantTag {
		t.Fatalf("navigation: %d %q, want 200 %q", resp.StatusCode, body, page+wantTag)
	}
	for _, name := range []string{"Content-Encoding", "Content-Length", "ETag", "Last-Modified"} {
		if value := resp.Header.Get(name); value != "" {
			t.Errorf("navigation answered %s: %q", name, value)
		}
	}
	if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Content-Security-Policy") != policy {
		t.Errorf("navigation: Cache-Control %q, policy %q", resp.Header.Get("Cache-Control"), resp.Header.Get("Content-Security-Policy"))
	}

	// A streamed page keeps streaming: its first bytes arrive before the step
	// writes its last.
	req, err := http.NewRequest(http.MethodGet, member.Address()+"/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Sec-Fetch-Dest", "document")
	streamed, err := rawClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer streamed.Body.Close()
	first := make([]byte, len("<!doctype html><p>first</p>"))
	if _, err := io.ReadFull(streamed.Body, first); err != nil || string(first) != "<!doctype html><p>first</p>" {
		t.Fatalf("first bytes: %q, %v", first, err)
	}
	close(release)
	rest, err := io.ReadAll(streamed.Body)
	if err != nil || string(rest) != `<p>last</p><script type="module" src="`+source+`"></script>` {
		t.Fatalf("rest: %q, %v", rest, err)
	}

	// The script listens to the channel while its page shows, and reloads the
	// page.
	resp, script := fetch(t, http.MethodGet, member.Address()+source, nil)
	for _, part := range []string{"'" + ReloadEventsPath + "?'", "new EventSource(events)", "EventSource.CLOSED", "'visibilitychange'", "location.reload()"} {
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/javascript") || !strings.Contains(script, part) {
			t.Fatalf("script: %d %q, want %s in %q", resp.StatusCode, resp.Header.Get("Content-Type"), part, script)
		}
	}
}

func TestTheEventsChannelSendsReloadWhenAServeStepReturns(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, reloadRequirement, "the-events-channel-sends-reload-when-a-serve-step-returns")
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<p>page</p>")
	}))
	defer backend.Close()
	member := reloadingMember(t)
	port := backendPort(t, backend)
	member.SetBackend(port)
	member.Serving()
	run := member.pages.run
	servedAt := func() string {
		t.Helper()
		_, body := fetch(t, http.MethodGet, member.Address()+"/", navigation(nil))
		_, tag, _ := strings.Cut(body, "?run="+run+"&served=")
		served, _, _ := strings.Cut(tag, `"`)
		return served
	}
	if served := servedAt(); served != "1" {
		t.Fatalf("a page of the first serve step is served at %q, want 1", served)
	}
	open := openEvents(t, member.Address()+ReloadEventsPath+"?run="+run+"&served=1")

	// A backend alone moves no count: serve-up says when the member serves.
	member.SetBackend(0)
	member.SetBackend(port)
	if served := servedAt(); served != "1" {
		t.Fatalf("a new backend moved the count to %q", served)
	}
	// The next serve step serves: the open page reloads.
	member.Serving()
	if event := nextEvent(t, open); event != reloadEventData {
		t.Fatalf("event %q, want %q", event, reloadEventData)
	}
	if served := servedAt(); served != "2" {
		t.Fatalf("a page of the second serve step is served at %q, want 2", served)
	}
	// A page served before a restart whose channel opens after it reloads at
	// once.
	late := openEvents(t, member.Address()+ReloadEventsPath+"?run="+run+"&served=1")
	if event := nextEvent(t, late); event != reloadEventData {
		t.Fatalf("late event %q, want %q", event, reloadEventData)
	}
	// A page an earlier run of the address served reloads at once, whatever
	// its count.
	earlier := openEvents(t, member.Address()+ReloadEventsPath+"?run=EARLIER&served=2")
	if event := nextEvent(t, earlier); event != reloadEventData {
		t.Fatalf("event of a page of an earlier run %q, want %q", event, reloadEventData)
	}

	// Closing the address ends every channel, without the shutdown's wait.
	started := time.Now()
	if err := member.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed >= shutdownTimeout {
		t.Errorf("Close took %s with open channels", elapsed)
	}
	for _, events := range []<-chan string{open, late, earlier} {
		select {
		case event, ok := <-events:
			if ok {
				t.Fatalf("event %q after Close", event)
			}
		case <-time.After(reloadWait):
			t.Fatal("a channel stays open after Close")
		}
	}
}

func TestANavigationToAnUnboundAddressReloadsOnceBound(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, reloadRequirement, "a-navigation-to-an-unbound-address-reloads-once-bound")
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "served")
	}))
	defer backend.Close()
	member := reloadingMember(t)
	run := member.pages.run

	resp, body := fetch(t, http.MethodGet, member.Address()+"/", navigation(nil))
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") ||
		resp.Header.Get("Cache-Control") != "no-store" || !strings.Contains(body, "<code>app</code> is not serving yet") ||
		!strings.Contains(body, `<script type="module" src="/_putnami/serve/page.js?run=`+run+`&amp;served=0"></script>`) {
		t.Fatalf("waiting page: %d %q %q", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	if resp, body := fetch(t, http.MethodGet, member.Address()+"/health", nil); resp.StatusCode != http.StatusServiceUnavailable || body != BackendNotReadyBody {
		t.Fatalf("a request that is no navigation: %d %q", resp.StatusCode, body)
	}

	waiting := openEvents(t, member.Address()+ReloadEventsPath+"?run="+run+"&served=0")
	member.SetBackend(backendPort(t, backend))
	member.Serving()
	if event := nextEvent(t, waiting); event != reloadEventData {
		t.Fatalf("event %q, want %q", event, reloadEventData)
	}

	// A serve step that no longer answers: the navigation waits for the next.
	member.SetBackend(0)
	member.SetBackend(freePort(t))
	member.Serving()
	resp, body = fetch(t, http.MethodGet, member.Address()+"/", navigation(nil))
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, `src="/_putnami/serve/page.js?run=`+run+`&amp;served=2"`) {
		t.Fatalf("navigation to an unreachable step: %d %q", resp.StatusCode, body)
	}
	if resp, body := fetch(t, http.MethodGet, member.Address()+"/health", nil); resp.StatusCode != http.StatusServiceUnavailable || body != BackendUnreachableBody {
		t.Fatalf("a request that is no navigation, to an unreachable step: %d %q", resp.StatusCode, body)
	}
}

func TestOtherTrafficPassesUnchanged(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, reloadRequirement, "other-traffic-passes-unchanged")
	const page = "<!doctype html><p>page</p>"
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		switch r.URL.Path {
		case "/":
			header.Set("Content-Type", "text/html")
			header.Set("ETag", `"v1"`)
			if r.Header.Get("If-None-Match") == `"v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			if r.Header.Get("Accept-Encoding") == "gzip, br" {
				header.Set("Content-Encoding", "gzip")
				compressed := gzip.NewWriter(w)
				_, _ = io.WriteString(compressed, page)
				_ = compressed.Close()
				return
			}
			_, _ = io.WriteString(w, page)
		case "/data":
			header.Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"page":false}`)
		case "/br":
			header.Set("Content-Type", "text/html")
			header.Set("Content-Encoding", "br")
			_, _ = io.WriteString(w, "not brotli")
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "backend "+r.URL.Path)
		}
	}))
	defer backend.Close()
	gzipped := func(t *testing.T, body string) string {
		t.Helper()
		reader, err := gzip.NewReader(strings.NewReader(body))
		if err != nil {
			t.Fatalf("gzip: %v", err)
		}
		plain, _ := io.ReadAll(reader)
		return string(plain)
	}

	reloading := reloadingMember(t)
	reloading.SetBackend(backendPort(t, backend))
	// A request that is no navigation keeps its encoding and validators.
	resp, body := fetch(t, http.MethodGet, reloading.Address()+"/", map[string]string{"Accept-Encoding": "gzip, br"})
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != "gzip" || resp.Header.Get("ETag") != `"v1"` || gzipped(t, body) != page {
		t.Fatalf("fetch: %d %v", resp.StatusCode, resp.Header)
	}
	if resp, _ := fetch(t, http.MethodGet, reloading.Address()+"/", map[string]string{"If-None-Match": `"v1"`}); resp.StatusCode != http.StatusNotModified {
		t.Fatalf("revalidation that is no navigation: %d", resp.StatusCode)
	}
	// A HEAD, a document that is not HTML, and a page the step still
	// compressed pass as the step sent them.
	if resp, _ := fetch(t, http.MethodHead, reloading.Address()+"/", navigation(nil)); resp.Header.Get("ETag") != `"v1"` || resp.Header.Get("Cache-Control") != "" {
		t.Fatalf("HEAD: %v", resp.Header)
	}
	if _, body := fetch(t, http.MethodGet, reloading.Address()+"/data", navigation(nil)); body != `{"page":false}` {
		t.Fatalf("JSON document: %q", body)
	}
	if resp, body := fetch(t, http.MethodGet, reloading.Address()+"/br", navigation(nil)); resp.Header.Get("Content-Encoding") != "br" || body != "not brotli" {
		t.Fatalf("compressed page: %v %q", resp.Header, body)
	}

	// An address that does not reload forwards every request, a navigation
	// and the reload paths included.
	plain, err := ListenMember("app", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = plain.Close(context.Background()) }()
	if resp, body := fetch(t, http.MethodGet, plain.Address()+"/", navigation(nil)); resp.StatusCode != http.StatusServiceUnavailable || body != BackendNotReadyBody {
		t.Fatalf("navigation to an unbound address that does not reload: %d %q", resp.StatusCode, body)
	}
	plain.SetBackend(backendPort(t, backend))
	resp, body = fetch(t, http.MethodGet, plain.Address()+"/", navigation(nil))
	if resp.Header.Get("Content-Encoding") != "gzip" || resp.Header.Get("ETag") != `"v1"` || gzipped(t, body) != page {
		t.Fatalf("navigation to an address that does not reload: %v", resp.Header)
	}
	for _, path := range []string{ReloadScriptPath, ReloadEventsPath} {
		if resp, body := fetch(t, http.MethodGet, plain.Address()+path, nil); resp.StatusCode != http.StatusNotFound || body != "backend "+path {
			t.Errorf("%s: %d %q, want the step's answer", path, resp.StatusCode, body)
		}
	}
}
