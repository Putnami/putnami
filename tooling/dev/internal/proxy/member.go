package proxy

import (
	"context"
	"errors"
	"fmt"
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

// Member is one member's stable address: a listener on 127.0.0.1, and on ::1
// at the same port where the machine has one, that forwards to the port the
// member's serve step bound.
type Member struct {
	projectID string
	server    *server
	backend   atomic.Int64
	pages     *pages
}

// ListenMember opens the stable address of projectID on 127.0.0.1:port (0
// picks an ephemeral port), and on [::1]:port where the machine has an IPv6
// loopback. It answers 503 with the readiness envelope until
// SetBackend names a port; once ReloadPages turned reloading on, it answers a
// browser's navigation with a page that reloads once Serving is called.
func ListenMember(projectID string, port int) (*Member, error) {
	m := &Member{projectID: projectID, pages: newPages()}
	reverse := &httputil.ReverseProxy{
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
		backend := int(m.backend.Load())
		if backend == 0 {
			if navigation {
				writeWaiting(w, projectID, m.pages.scriptSource(served))
				return
			}
			writeUnavailable(w, BackendNotReadyBody)
			return
		}
		ctx := context.WithValue(r.Context(), backendKey{}, &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(backend))})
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
// has none.
func (m *Member) SetBackend(port int) { m.backend.Store(int64(port)) }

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
