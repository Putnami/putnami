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

// Member is one member's stable address: a listener on 127.0.0.1 that forwards
// to the port the member's serve step bound.
type Member struct {
	projectID string
	server    *server
	backend   atomic.Int64
}

// ListenMember opens the stable address of projectID on 127.0.0.1:port (0
// picks an ephemeral port). It answers 503 with the readiness envelope until
// SetBackend names a port.
func ListenMember(projectID string, port int) (*Member, error) {
	m := &Member{projectID: projectID}
	reverse := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			target, _ := r.In.Context().Value(backendKey{}).(*url.URL)
			r.SetURL(target)
			r.Out.Host = r.In.Host
		},
		ErrorHandler: unreachable,
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backend := int(m.backend.Load())
		if backend == 0 {
			writeUnavailable(w, BackendNotReadyBody)
			return
		}
		target := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(backend))}
		reverse.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), backendKey{}, target)))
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

// Backend is the port the listener forwards to, 0 while none is bound.
func (m *Member) Backend() int { return int(m.backend.Load()) }

// Close stops accepting, lets in-flight requests finish briefly, then cuts
// the rest.
func (m *Member) Close(ctx context.Context) error { return m.server.close(ctx) }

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
	name string
	port int
	http *http.Server
	done chan struct{}
}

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
	s := &server{
		name: name,
		port: address.Port,
		http: &http.Server{Handler: handler, ReadHeaderTimeout: readHeaderTimeout},
		done: make(chan struct{}),
	}
	go func() {
		defer close(s.done)
		_ = s.http.Serve(listener)
	}()
	return s, nil
}

func (s *server) close(ctx context.Context) error {
	shutdown, cancel := context.WithTimeout(ctx, shutdownTimeout)
	defer cancel()
	if err := s.http.Shutdown(shutdown); err != nil {
		_ = s.http.Close()
	}
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("listener of %s on port %d did not stop: %w", s.name, s.port, ctx.Err())
	}
}
