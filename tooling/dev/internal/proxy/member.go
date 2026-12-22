package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// readHeaderTimeout bounds a client that never finishes its headers.
	readHeaderTimeout = 10 * time.Second
	// shutdownTimeout bounds the graceful half of closing a listener; open
	// streams are cut after it.
	shutdownTimeout = 2 * time.Second
	// RestartWait bounds how long a request that reaches a member during a
	// watch restart waits for the next serve step before the listener answers
	// 503.
	RestartWait = 30 * time.Second
	// refusedGrace bounds how long a request the backend refused waits for
	// the member to say that its serve step stopped: a watch restart stops the
	// process before its end reaches the member.
	refusedGrace = time.Second
)

// Bodies a member listener answers while its member cannot serve. They follow
// the platform readiness envelope, so a readiness poller reads "unavailable"
// rather than a transport error.
const (
	BackendNotReadyBody    = `{"status":"unavailable","checks":{"serve":"backend not ready"}}`
	BackendUnreachableBody = `{"status":"unavailable","checks":{"serve":"backend unreachable"}}`
)

// backendKey carries the backend address the handler chose into the rewrite,
// so the two never disagree about a backend that changed between them.
type backendKey struct{}

// retriedKey marks a request the listener already forwarded again after its
// backend refused it, so it is forwarded again at most once.
type retriedKey struct{}

// bodyKey carries the inbound request's body, as a heldBody, to the error
// handler, which receives the outbound request.
type bodyKey struct{}

// Member is one member's stable address: a listener on 127.0.0.1, and on ::1
// at the same port where the machine has one, that forwards to the port the
// member's serve step bound.
type Member struct {
	projectID string
	server    *server
	backend   atomic.Int64
	pages     *pages
	// mu guards the members below and every write of backend. generation
	// counts the changes of the backend, so a refused request tells the next
	// serve step from the one that refused it even on the same port.
	// restarting is set between a serve step the watch loop stopped and the
	// next one's claim, since restartedAt; changed is closed and replaced at
	// each change.
	mu          sync.Mutex
	generation  uint64
	restarting  bool
	restartedAt time.Time
	changed     chan struct{}
	// restartWait is RestartWait; a test shortens it.
	restartWait time.Duration
}

// generationKey carries the generation of the backend a request was
// forwarded to.
type generationKey struct{}

// ListenMember opens the stable address of projectID on 127.0.0.1:port (0
// picks an ephemeral port), and on [::1]:port where the machine has an IPv6
// loopback. It answers 503 with the readiness envelope until
// SetBackend names a port; once ReloadPages turned reloading on, it answers a
// browser's navigation with a page that reloads once Serving is called.
func ListenMember(projectID string, port int) (*Member, error) {
	m := &Member{projectID: projectID, pages: newPages(), changed: make(chan struct{}), restartWait: RestartWait}
	// The error handler forwards a refused request again, so it names the
	// proxy it belongs to.
	var reverse *httputil.ReverseProxy
	reverse = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			target, _ := r.In.Context().Value(backendKey{}).(*url.URL)
			r.SetURL(target)
			r.Out.Host = r.In.Host
			if _, ok := r.In.Context().Value(navigationKey{}).(uint64); ok {
				prepareNavigation(r.Out)
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			if served, ok := resp.Request.Context().Value(navigationKey{}).(uint64); ok {
				addScript(resp, m.pages.scriptSource(served))
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, context.Canceled) {
				return
			}
			if retry, ok := m.retryRefused(r, err); ok {
				reverse.ServeHTTP(w, retry)
				return
			}
			if served, ok := r.Context().Value(navigationKey{}).(uint64); ok {
				writeWaiting(w, projectID, m.pages.scriptSource(served))
				return
			}
			writeUnavailable(w, BackendUnreachableBody)
		},
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !loopbackHost(requestHost(r.Host)) {
			// Member ports derive from public project ids: a page whose name
			// rebinds to the loopback would otherwise reach the member past
			// the front proxy's guard.
			http.Error(w, "unknown host", http.StatusMisdirectedRequest)
			return
		}
		reload := m.pages.on.Load()
		if reload {
			switch r.URL.Path {
			case ReloadScriptPath:
				serveScript(w, r)
				return
			case ReloadEventsPath:
				m.pages.serveEvents(w, r)
				return
			}
		}
		// A navigation reads the count before the backend: a serve step that
		// serves between the two then reloads a page it already served, and
		// never leaves a page of the previous step without a reload.
		navigation := reload && isNavigation(r)
		var served uint64
		if navigation {
			served, _ = m.pages.state()
		}
		backend, generation := m.current()
		if backend == 0 && !navigation {
			// A watch restart stopped the serve step: the request waits for
			// the next one rather than failing in the gap.
			backend, generation = m.awaitBackend(r.Context(), generation, 0)
		}
		if backend == 0 {
			if navigation {
				writeWaiting(w, projectID, m.pages.scriptSource(served))
				return
			}
			writeUnavailable(w, BackendNotReadyBody)
			return
		}
		ctx := r.Context()
		if r.Body != nil && r.Body != http.NoBody {
			// The error handler forwards a refused request again with this
			// body, unless the refused attempt read from it.
			held := &heldBody{ReadCloser: r.Body}
			r.Body = held
			ctx = context.WithValue(ctx, bodyKey{}, held)
		}
		ctx = context.WithValue(ctx, backendKey{}, &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(backend))})
		ctx = context.WithValue(ctx, generationKey{}, generation)
		if navigation {
			ctx = context.WithValue(ctx, navigationKey{}, served)
		}
		reverse.ServeHTTP(w, r.WithContext(ctx))
	})
	srv, err := listen(projectID, port, handler)
	if err != nil {
		return nil, err
	}
	m.server = srv
	return m, nil
}

// ProjectID is the member this address serves.
func (m *Member) ProjectID() string { return m.projectID }

// Port is the member port.
func (m *Member) Port() int { return m.server.port }

// Address is the member's stable address, for programs.
func (m *Member) Address() string { return addressOf(m.server.port) }

// SetBackend records the port the member's serve step bound, or 0 while it
// has none. It ends a restart: a request waiting for the next serve step
// goes to port, or, for 0, is answered unavailable.
func (m *Member) SetBackend(port int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.backend.Store(int64(port))
	m.restarting = false
	m.notifyLocked()
}

// current is the backend port and its generation.
func (m *Member) current() (int, uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return int(m.backend.Load()), m.generation
}

// Restarting records that the watch loop stopped the member's serve step to
// start the next one: until SetBackend names a port, for up to RestartWait
// from now, a request waits for it instead of being answered unavailable. A
// restart that reaches no serve step, such as one whose iteration failed
// before any task ran, holds no request past that bound.
func (m *Member) Restarting() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.backend.Store(0)
	m.restarting = true
	m.restartedAt = time.Now()
	m.notifyLocked()
}

// notifyLocked records a change and wakes every request waiting on one.
// Callers hold m.mu.
func (m *Member) notifyLocked() {
	m.generation++
	close(m.changed)
	m.changed = make(chan struct{})
}

// awaitBackend returns a backend port of a generation other than after, and
// that generation. It waits while the member restarts, until RestartWait from
// the restart, and while the member still names the backend of generation
// after, for up to grace; it returns 0 when none comes, the member stopped,
// or ctx ended.
func (m *Member) awaitBackend(ctx context.Context, after uint64, grace time.Duration) (int, uint64) {
	graceEnd := time.Now().Add(grace)
	for {
		m.mu.Lock()
		backend, generation, restarting, since, changed := int(m.backend.Load()), m.generation, m.restarting, m.restartedAt, m.changed
		restartWait := m.restartWait
		m.mu.Unlock()
		if backend != 0 && generation != after {
			return backend, generation
		}
		until := since.Add(restartWait)
		if !restarting {
			if backend == 0 {
				return 0, generation
			}
			until = graceEnd
		}
		wait := time.Until(until)
		if wait <= 0 {
			return 0, generation
		}
		timer := time.NewTimer(wait)
		select {
		case <-changed:
		case <-ctx.Done():
			timer.Stop()
			return 0, generation
		case <-timer.C:
		}
		timer.Stop()
	}
}

// retryRefused answers whether a request the backend refused can go to the
// next serve step, and the request to forward there: its backend refused the
// connection, so nothing of it reached the server, it read no byte of its
// body, it was not forwarded again already, and it is no browser navigation,
// which gets the page that reloads once the member serves. The request waits
// for the next backend as awaitBackend does.
func (m *Member) retryRefused(r *http.Request, err error) (*http.Request, bool) {
	var dial *net.OpError
	if !errors.As(err, &dial) || dial.Op != "dial" || r.Context().Value(retriedKey{}) != nil {
		return nil, false
	}
	if _, navigation := r.Context().Value(navigationKey{}).(uint64); navigation {
		return nil, false
	}
	body, _ := r.Context().Value(bodyKey{}).(*heldBody)
	if body != nil && body.read {
		return nil, false
	}
	refused, ok := r.Context().Value(generationKey{}).(uint64)
	if !ok {
		return nil, false
	}
	backend, generation := m.awaitBackend(r.Context(), refused, refusedGrace)
	if backend == 0 {
		return nil, false
	}
	ctx := context.WithValue(r.Context(), backendKey{}, &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(backend))})
	ctx = context.WithValue(ctx, generationKey{}, generation)
	retry := r.WithContext(context.WithValue(ctx, retriedKey{}, true))
	if body != nil {
		retry.Body = body
	}
	return retry, true
}

// heldBody is an inbound request body that records whether any byte of it
// was read: a body nothing read can be forwarded again. The reverse proxy
// never closes an inbound body, and the server closes the one it made.
type heldBody struct {
	io.ReadCloser
	read bool
}

func (b *heldBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.read = true
	}
	return n, err
}

// Serving reloads the pages open on a reloading address: the member serves
// again. serve-up calls it once a serve step is up, after SetBackend.
func (m *Member) Serving() { m.pages.found() }

// ReloadPages makes the address reload the pages a browser opens on it: it
// adds the reload script to each navigation and answers the script and its
// events channel under /_putnami/serve/.
func (m *Member) ReloadPages() { m.pages.on.Store(true) }

// Backend is the port the listener forwards to, 0 while none is bound.
func (m *Member) Backend() int { return int(m.backend.Load()) }

// Close ends every events channel, stops accepting, lets in-flight requests
// finish briefly, then cuts the rest.
func (m *Member) Close(ctx context.Context) error {
	m.pages.close()
	return m.server.close(ctx)
}

// dockerHostName is the name a Docker Desktop container reaches the host by.
// Public DNS cannot serve it, since .internal is reserved, so a page whose
// public name rebinds to the loopback cannot claim it; a hostile resolver of
// this machine could, as it could any name.
const dockerHostName = "host.docker.internal"

// loopbackHost reports whether host, as requestHost returns it, names this
// machine: 127.0.0.1, localhost, ::1, a name under .localhost, or
// host.docker.internal, the host as a container sees it.
func loopbackHost(host string) bool {
	switch host {
	case "127.0.0.1", "localhost", "::1", dockerHostName:
		return true
	}
	name, ok := strings.CutSuffix(host, localhostSuffix)
	return ok && name != ""
}

// addressOf is the address of a port of 127.0.0.1.
func addressOf(port int) string {
	return "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
}

func unreachable(w http.ResponseWriter, _ *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	writeUnavailable(w, BackendUnreachableBody)
}

func writeUnavailable(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(body))
}

// server is one HTTP listener on 127.0.0.1.
type server struct {
	name  string
	port  int
	http  *http.Server
	done  chan struct{}
	conns *connSet
}

// connSet holds every connection a listener accepted and has not closed. A
// connection the HTTP server hands over (a WebSocket, through the reverse
// proxy's upgrade) is out of Shutdown's reach, so close cuts it here.
type connSet struct {
	mu    sync.Mutex
	conns map[*trackedConn]struct{}
}

func (s *connSet) add(c *trackedConn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conns[c] = struct{}{}
}

func (s *connSet) remove(c *trackedConn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.conns, c)
}

// closeAll closes every connection still open.
func (s *connSet) closeAll() {
	s.mu.Lock()
	conns := make([]*trackedConn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

// trackedConn leaves its set when it closes, whoever closes it.
type trackedConn struct {
	net.Conn
	set  *connSet
	once sync.Once
}

func (c *trackedConn) Close() error {
	c.once.Do(func() { c.set.remove(c) })
	return c.Conn.Close()
}

// trackingListener records each connection it accepts in its set.
type trackingListener struct {
	net.Listener
	set *connSet
}

func (l trackingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	tracked := &trackedConn{Conn: conn, set: l.set}
	l.set.add(tracked)
	return tracked, nil
}

// listen opens a listener on 127.0.0.1:port (0 picks an ephemeral port) and,
// where the machine has an IPv6 loopback, on ::1 at the same port, so
// localhost:<port> reaches the listener whichever family a client resolves
// localhost to first: Node tries ::1 before 127.0.0.1 where the system lists
// it first. An ephemeral port whose ::1 twin is taken keeps 127.0.0.1 alone;
// a port the caller chose fails when another listener holds its ::1 twin,
// since localhost:<port> would reach that listener instead.
func listen(name string, port int, handler http.Handler) (*server, error) {
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, newError(CodeProxyFailed, name, fmt.Sprintf("listen on 127.0.0.1:%d", port), err)
	}
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		_ = listener.Close()
		return nil, newError(CodeProxyFailed, name, "the listener has no TCP address", nil)
	}
	listeners := []net.Listener{listener}
	if v6, err := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(address.Port))); err == nil {
		listeners = append(listeners, v6)
	} else if port != 0 && ipv6Loopback() {
		_ = listener.Close()
		return nil, newError(CodeProxyFailed, name, fmt.Sprintf("listen on [::1]:%d, which localhost:%d reaches", port, port), err)
	}
	s := &server{
		name:  name,
		port:  address.Port,
		http:  &http.Server{Handler: handler, ReadHeaderTimeout: readHeaderTimeout},
		done:  make(chan struct{}),
		conns: &connSet{conns: map[*trackedConn]struct{}{}},
	}
	var serving sync.WaitGroup
	for _, l := range listeners {
		serving.Go(func() { _ = s.http.Serve(trackingListener{Listener: l, set: s.conns}) })
	}
	go func() {
		serving.Wait()
		close(s.done)
	}()
	return s, nil
}

func (s *server) close(ctx context.Context) error {
	shutdown, cancel := context.WithTimeout(ctx, shutdownTimeout)
	defer cancel()
	if err := s.http.Shutdown(shutdown); err != nil {
		_ = s.http.Close()
	}
	// Shutdown neither waits for nor closes a hijacked connection.
	s.conns.closeAll()
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("listener of %s on port %d did not stop: %w", s.name, s.port, ctx.Err())
	}
}
