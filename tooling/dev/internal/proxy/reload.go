package proxy

import (
	"bytes"
	"crypto/rand"
	"html/template"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// Paths a reloading member address answers itself, ahead of its serve step.
const (
	// ReloadScriptPath is the module script the address adds to a navigation.
	ReloadScriptPath = "/_putnami/serve/page.js"
	// ReloadEventsPath is the address's events channel: server-sent events,
	// one {"type":"reload"} each time the member serves again.
	ReloadEventsPath = "/_putnami/serve/events"
)

// reloadScript reads the run and the count its page was served at from its
// own URL, and reloads the page on each reload event of the channel. The
// channel sends one at once when the page is of another run, or of an earlier
// count. A hidden page holds no channel, and opens one when it shows again:
// over HTTP/1.1 a browser opens at most six connections to a host, and each
// open channel holds one.
const reloadScript = `// putnami serve: reloads this page once its member serves again.
const page = new URL(import.meta.url).searchParams;
const events = '` + ReloadEventsPath + `?' + new URLSearchParams({ run: page.get('run') ?? '', served: page.get('served') ?? '' });
let channel = null;
const open = () => {
  if (channel || document.visibilityState === 'hidden') return;
  const source = new EventSource(events);
  channel = source;
  source.onerror = () => {
    if (source.readyState !== EventSource.CLOSED || channel !== source) return;
    channel = null;
    setTimeout(open, 1000);
  };
  source.onmessage = (message) => {
    let event;
    try {
      event = JSON.parse(message.data);
    } catch {
      return;
    }
    if (event.type === 'reload') location.reload();
  };
};
const close = () => {
  channel?.close();
  channel = null;
};
document.addEventListener('visibilitychange', () => (document.visibilityState === 'hidden' ? close() : open()));
open();
`

// reloadEvent is the one event the channel sends.
const reloadEvent = "data: {\"type\":\"reload\"}\n\n"

// navigationKey carries, from the handler to the response, the count of serve
// steps a navigation's page is served at.
type navigationKey struct{}

// pages reloads the pages open on a member address: it counts the times the
// member served again, and wakes each events channel on each.
type pages struct {
	on atomic.Bool
	// run names this address's run: a page another run served reloads as
	// soon as its channel opens, as the count starts again at each run.
	run string

	mu sync.Mutex
	// served counts the times the member served again. It only grows.
	served uint64
	// changed is closed, and replaced, each time served grows.
	changed chan struct{}
	// closed is closed when the address closes: every channel ends.
	closed    chan struct{}
	closeOnce sync.Once
}

func newPages() *pages {
	return &pages{run: rand.Text(), changed: make(chan struct{}), closed: make(chan struct{})}
}

// found records that the member serves again.
func (p *pages) found() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.served++
	close(p.changed)
	p.changed = make(chan struct{})
}

// state is the current count and the channel closed when it grows.
func (p *pages) state() (uint64, <-chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.served, p.changed
}

func (p *pages) close() { p.closeOnce.Do(func() { close(p.closed) }) }

// isNavigation reports whether r is a browser's navigation to a document.
func isNavigation(r *http.Request) bool {
	return r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Dest") == "document"
}

// serveScript answers the reload script.
func serveScript(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.WriteString(w, reloadScript)
}

// serveEvents answers the events channel until the client leaves or the
// address closes. A client whose page another run served, or that names a
// count below the current one, receives reload at once.
func (p *pages) serveEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	current, changed := p.state()
	query := r.URL.Query()
	pending := query.Get("run") != p.run
	if served, err := strconv.ParseUint(query.Get("served"), 10, 64); err == nil && served < current {
		pending = true
	}
	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher := http.NewResponseController(w)
	_ = flusher.Flush()
	for {
		if pending {
			if _, err := io.WriteString(w, reloadEvent); err != nil {
				return
			}
			if err := flusher.Flush(); err != nil {
				return
			}
			pending = false
		}
		select {
		case <-changed:
			_, changed = p.state()
			pending = true
		case <-r.Context().Done():
			return
		case <-p.closed:
			return
		}
	}
}

// scriptTag is the tag that loads the reload script from source, with the
// nonce of the page's policy when it names one.
func scriptTag(source, nonce string) string {
	attribute := ""
	if nonce != "" {
		attribute = ` nonce="` + nonce + `"`
	}
	return `<script type="module"` + attribute + ` src="` + source + `"></script>`
}

// scriptSource is the URL of the reload script of a page this run served at
// count served.
func (p *pages) scriptSource(served uint64) string {
	return ReloadScriptPath + "?run=" + p.run + "&served=" + strconv.FormatUint(served, 10)
}

// nonceValue keeps the characters a CSP nonce may hold.
var nonceValue = regexp.MustCompile(`^[A-Za-z0-9+/=_-]+$`)

// policyNonce is the nonce a Content-Security-Policy grants scripts: the one
// script-src-elem names, else script-src's, else default-src's, the first
// directive that applies to a script element. "" when it names none.
func policyNonce(policy string) string {
	directives := map[string][]string{}
	for _, directive := range strings.Split(policy, ";") {
		fields := strings.Fields(directive)
		if len(fields) == 0 {
			continue
		}
		name := strings.ToLower(fields[0])
		if _, seen := directives[name]; !seen {
			directives[name] = fields[1:]
		}
	}
	for _, name := range []string{"script-src-elem", "script-src", "default-src"} {
		sources, ok := directives[name]
		if !ok {
			continue
		}
		for _, source := range sources {
			value, ok := strings.CutPrefix(source, "'nonce-")
			if !ok {
				continue
			}
			value, ok = strings.CutSuffix(value, "'")
			if ok && nonceValue.MatchString(value) {
				return value
			}
		}
		return ""
	}
	return ""
}

// prepareNavigation asks the serve step for a whole, uncompressed page: no
// Accept-Encoding, so the transport decompresses what it receives, and no
// validators, so the step never answers 304 to a page the address rewrote.
func prepareNavigation(out *http.Request) {
	out.Header.Del("Accept-Encoding")
	for _, name := range []string{"If-None-Match", "If-Modified-Since", "If-Match", "If-Unmodified-Since", "If-Range"} {
		out.Header.Del(name)
	}
}

// addScript adds the tag of the reload script at source after the body of
// resp, when resp answers navigation with an uncompressed HTML document that
// has a body.
func addScript(resp *http.Response, source string) {
	switch {
	case resp.StatusCode == http.StatusNoContent, resp.StatusCode == http.StatusNotModified, resp.StatusCode < 200:
		return
	case resp.Body == nil || resp.Body == http.NoBody:
		return
	}
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || media != "text/html" {
		return
	}
	if encoding := resp.Header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		return
	}
	tag := scriptTag(source, policyNonce(resp.Header.Get("Content-Security-Policy")))
	resp.Body = &appendedBody{ReadCloser: resp.Body, tail: strings.NewReader(tag)}
	resp.ContentLength = -1
	resp.Header.Del("Content-Length")
	resp.Header.Del("ETag")
	resp.Header.Del("Last-Modified")
	resp.Header.Set("Cache-Control", "no-store")
}

// appendedBody reads its body, then its tail.
type appendedBody struct {
	io.ReadCloser
	tail    *strings.Reader
	drained bool
}

func (b *appendedBody) Read(p []byte) (int, error) {
	if b.drained {
		return b.tail.Read(p)
	}
	n, err := b.ReadCloser.Read(p)
	if err != io.EOF {
		return n, err
	}
	b.drained = true
	if n > 0 {
		return n, nil
	}
	return b.tail.Read(p)
}

// writeWaiting answers a navigation the address cannot forward: a page that
// carries the reload script at source, so it reloads once the member serves.
func writeWaiting(w http.ResponseWriter, projectID, source string) {
	var page bytes.Buffer
	_ = waitingPage.Execute(&page, struct {
		ProjectID string
		Script    string
	}{projectID, source})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write(page.Bytes())
}

var waitingPage = template.Must(template.New("waiting").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>{{.ProjectID}} is not serving</title></head>
<body>
<p><code>{{.ProjectID}}</code> is not serving yet. This page reloads once it serves.</p>
<script type="module" src="{{.Script}}"></script>
</body></html>
`))
