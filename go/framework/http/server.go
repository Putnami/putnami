package http

import (
	"context"
	stderrors "errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.putnami.dev/app"
	"go.putnami.dev/errors"
	"go.putnami.dev/inject"
	"go.putnami.dev/logger"
	httproutes "go.putnami.dev/protocol/http-routes"
	runtimeproto "go.putnami.dev/protocol/runtime"
)

// defaultShutdownTimeout bounds the graceful drain when
// ServerConfig.ShutdownTimeout is left unset, mirroring the struct tag's
// documented default so both construction paths behave identically.
const defaultShutdownTimeout = 10 * time.Second

// defaultIdleTimeout bounds an idle keep-alive connection when
// ServerConfig.IdleTimeout is left unset. It exceeds the fixed 600-second
// backend keepalive timeout of Google Cloud application load balancers, so a
// proxy that pools connections to the server closes an idle one first.
const defaultIdleTimeout = 620 * time.Second

// ServerConfig holds HTTP server configuration.
type ServerConfig struct {
	// Port is the TCP port to listen on. Default: 8080. Overridden by PORT env var.
	Port int `json:"port" default:"8080" env:"PORT"`
	// ReadTimeout is the maximum duration for reading the entire request. Zero
	// means the 30s default; a negative value turns it off (not recommended),
	// and with it the bound on reading the request headers unless the
	// http.Server sets its own ReadHeaderTimeout. Default: 30s.
	ReadTimeout time.Duration `json:"readTimeout" default:"30s"`
	// WriteTimeout is the maximum duration for writing the response. Default: 30s.
	// Each request context ends with context.DeadlineExceeded at nine tenths of
	// it, so a stalled handler can still answer 5xx; WebSocket, Server-Sent
	// Events, gRPC and Connect streams run without that deadline. A request
	// body not received by that deadline ends its read there, and the request
	// answers 408. A route registered WithWriteTimeout answers under its own
	// bound instead. Zero means the 30s default; a negative value turns the
	// write timeout and the request deadline off (not recommended).
	WriteTimeout time.Duration `json:"writeTimeout" default:"30s"`
	// IdleTimeout is how long a keep-alive connection, HTTP/1.1 or HTTP/2 (h2c
	// included), stays open while it waits for its next request. Keep it above
	// the idle timeout of every proxy in front of the server, so the proxy
	// closes an idle connection first. Zero means the documented 620s default:
	// unlike net/http, an unset IdleTimeout never falls back to ReadTimeout.
	// Default: 620s.
	IdleTimeout time.Duration `json:"idleTimeout" default:"620s"`
	// ShutdownTimeout is the maximum duration to wait for in-flight requests
	// during graceful shutdown. Zero means the documented 10s default, so a
	// directly constructed ServerConfig drains exactly like a config-loaded one.
	// Set a negative value to drain under the caller's context deadline alone.
	ShutdownTimeout time.Duration `json:"shutdownTimeout" default:"10s"`
	// MaxBodySize is the maximum request body size in bytes. Requests exceeding
	// this are rejected with 413. Zero means the 1 MiB default; a negative value
	// turns the server-wide limit off (not recommended), while a route
	// registered WithMaxBodySize keeps its own. Default: 1 MiB.
	MaxBodySize int64 `json:"maxBodySize" default:"1048576"`
	// MaxHeaderBytes is the maximum size of request headers in bytes. Default: 64 KiB.
	MaxHeaderBytes int `json:"maxHeaderBytes" default:"65536"`
	// WebSocketIdleTimeout bounds how long a hijacked WebSocket connection may
	// stay idle. The server arms a read deadline of this duration and pings the
	// client at half the interval; a connection that neither sends data nor
	// answers a ping within the window is dropped. This prevents idle/slow
	// clients from holding goroutines and file descriptors open indefinitely
	// (Server.ReadTimeout does not apply to hijacked connections). Default: 60s.
	// Set to a negative value to disable (not recommended).
	WebSocketIdleTimeout time.Duration `json:"webSocketIdleTimeout" default:"60s"`
	// StreamWriteTimeout bounds each individual SSE write. The server disables
	// the server-wide WriteTimeout for the stream's lifetime (so it does not
	// kill a long-lived stream) and instead re-arms a write deadline of this
	// duration before flushing every event. A client that stops reading trips
	// this deadline rather than blocking the handler's write indefinitely and
	// pinning a goroutine and file descriptor. Default: 30s. Set to a negative
	// value to disable (not recommended).
	StreamWriteTimeout time.Duration `json:"streamWriteTimeout" default:"30s"`
	// OriginGuard configures the origin guard the server installs by default,
	// which answers 403 to a cross-origin POST, PUT, PATCH or DELETE (see
	// OriginGuard). Its zero value keeps the guard on; set Disabled to turn it
	// off, or TrustedOrigins to let named origins through.
	OriginGuard OriginGuardOptions `json:"originGuard"`
	// SecurityHeaders configures the security headers the server sets on every
	// response by default (see SecurityHeadersWith). Its zero value keeps them
	// on; set Disabled to turn them off.
	SecurityHeaders SecurityHeadersOptions `json:"securityHeaders"`
	// TraceResponse configures the request ids the server takes at entry
	// (telemetry/request-logs). Its zero value keeps them on: every response
	// carries traceresponse. Set Disabled to take none and write none.
	TraceResponse TraceResponseOptions `json:"traceResponse"`
}

// TraceResponseOptions configures the request ids the server takes at entry.
type TraceResponseOptions struct {
	// Disabled takes no ids at entry: the server reads no traceparent and
	// writes no traceresponse, and a request's ids are what a middleware
	// gives it, such as RequestID() or the telemetry span.
	Disabled bool `json:"disabled"`
}

// ServerPlugin implements the HTTP server as a framework plugin.
// It manages route registration, middleware composition, and server lifecycle.
type ServerPlugin struct {
	config             ServerConfig
	routes             *RouteController
	routeBodyLimits    map[routeID]int64
	routeWriteTimeouts map[routeID]time.Duration
	routeOrigins       map[routeID][]string
	refusalHeaders     Middleware
	httpRouteFacts     []httpRouteFact
	projectName        string
	middlewares        []Middleware
	composedChain      func(Handler) Handler
	log                *logger.Logger
	server             *http.Server
	readyEndpoints     []runtimeproto.ReadyEndpoint
	cc                 *inject.ContainerContext
	pending            []*InjectedHandler
	routesWrapped      bool
	drain              chan struct{}
	drainOnce          sync.Once
	mu                 sync.RWMutex
}

// drainSignal returns the channel that closes when this server begins a
// graceful stop. Hijacked connections are outside http.Server's own drain, so a
// long-lived socket watches this to end its conversation deliberately instead
// of being cut mid-frame.
func (p *ServerPlugin) drainSignal() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.drain == nil {
		p.drain = make(chan struct{})
	}
	return p.drain
}

// beginDrain announces the graceful stop to every hijacked connection. It is
// idempotent.
func (p *ServerPlugin) beginDrain() {
	p.mu.Lock()
	if p.drain == nil {
		p.drain = make(chan struct{})
	}
	signal := p.drain
	p.mu.Unlock()
	p.drainOnce.Do(func() { close(signal) })
}

// NewServerPlugin creates a new HTTP server plugin.
func NewServerPlugin(config ServerConfig) *ServerPlugin {
	return &ServerPlugin{
		config:             config,
		routes:             newRouteController(),
		routeBodyLimits:    make(map[routeID]int64),
		routeWriteTimeouts: make(map[routeID]time.Duration),
		log:                logger.Default().Named("http"),
	}
}

// Name returns the plugin name.
func (p *ServerPlugin) Name() string { return "http" }

// SingleServer returns the one ServerPlugin of the module tree owner belongs
// to. A plugin that contributes routes calls it from Configure to mount itself
// when the application passed it no server with RegisterOn. plugin is the name
// of the calling plugin.
//
// A tree that holds no ServerPlugin returns a CodeNoServer error, and a tree
// that holds several returns a CodeAmbiguousServer error. Both messages name
// plugin and RegisterOn, the call that chooses a server explicitly.
func SingleServer(owner *app.Module, plugin string) (*ServerPlugin, error) {
	var servers []*ServerPlugin
	if owner != nil {
		servers = app.Collect[*ServerPlugin](owner.Root())
	}
	switch len(servers) {
	case 1:
		return servers[0], nil
	case 0:
		return nil, errors.Newf(CodeNoServer,
			"the %s plugin has no HTTP server to mount its routes on: add an http.ServerPlugin to the application, or call RegisterOn(server)",
			plugin)
	default:
		return nil, errors.Newf(CodeAmbiguousServer,
			"the %s plugin finds %d HTTP servers in the application: call RegisterOn(server) to choose one",
			plugin, len(servers))
	}
}

// Route registers a handler for the given method and path.
// handler can be a Handler (func(*Context) *Response) or an *InjectedHandler from http.Inject1 to Inject4 or http.Inject.
func (p *ServerPlugin) Route(method, path string, handler any, opts ...RouteOption) *ServerPlugin {
	h := p.toHandler(handler)
	cfg := routeConfig{}
	for _, opt := range opts {
		opt(&cfg)
	}
	h = applyRouteOptions(h, cfg)
	p.routes.Add(method, path, h)
	p.recordRouteBounds(method, path, cfg)
	p.httpRouteFacts = append(p.httpRouteFacts, httpRouteFact{method: method, path: path, source: routeSourceManual})
	return p
}

// RouteMount registers handler as the owner of an entire path prefix: it serves
// every request whose method matches and whose path begins with prefix. prefix
// must be absolute and end in "/". Unlike Route, the route inventory records the
// mount as a single MatchPrefix / static-mount route at prefix rather than the
// named catch-all used internally — the only shape the http-routes describe surface accepts for a mount
// that owns a subtree. At runtime the router still matches the whole subtree.
func (p *ServerPlugin) RouteMount(method, prefix string, handler any, opts ...RouteOption) *ServerPlugin {
	h := p.toHandler(handler)
	cfg := routeConfig{}
	for _, opt := range opts {
		opt(&cfg)
	}
	h = applyRouteOptions(h, cfg)
	// prefix ends in "/", so the internal named catch-all owns the subtree while
	// the public inventory records one prefix mount.
	pattern := prefix + "{mountPath...}"
	p.routes.Add(method, pattern, h)
	p.recordRouteBounds(method, pattern, cfg)
	p.httpRouteFacts = append(p.httpRouteFacts, httpRouteFact{
		method: method, path: prefix, source: routeSourceStaticMount, match: httproutes.MatchPrefix,
	})
	return p
}

// GET registers a GET handler.
func (p *ServerPlugin) GET(path string, handler any) *ServerPlugin {
	return p.Route("GET", path, handler)
}

// POST registers a POST handler.
func (p *ServerPlugin) POST(path string, handler any) *ServerPlugin {
	return p.Route("POST", path, handler)
}

// PUT registers a PUT handler.
func (p *ServerPlugin) PUT(path string, handler any) *ServerPlugin {
	return p.Route("PUT", path, handler)
}

// DELETE registers a DELETE handler.
func (p *ServerPlugin) DELETE(path string, handler any) *ServerPlugin {
	return p.Route("DELETE", path, handler)
}

// PATCH registers a PATCH handler.
func (p *ServerPlugin) PATCH(path string, handler any) *ServerPlugin {
	return p.Route("PATCH", path, handler)
}

// Handle registers a typed Handler for the given method and path. It is the structural
// counterpart to Route that satisfies the api.Server contract: an api.Plugin (or any other
// transport-agnostic consumer) can register routes without depending on the variadic
// RouteOption shape.
func (p *ServerPlugin) Handle(method, path string, handler Handler) {
	p.routes.Add(method, path, handler)
	p.httpRouteFacts = append(p.httpRouteFacts, httpRouteFact{method: method, path: path, source: routeSourceTypedAPI})
}

// HandleWithBodyLimit registers a typed API handler whose request body has its
// own byte bound. This lets a binary endpoint accept its declared payload size
// without weakening the global JSON-body guard for unrelated routes.
func (p *ServerPlugin) HandleWithBodyLimit(method, path string, handler Handler, maxBytes int64) {
	if maxBytes <= 0 {
		panic(fmt.Sprintf("http: route %s %s needs a strictly positive body limit, got %d", method, path, maxBytes))
	}
	p.Handle(method, path, handler)
	p.routeBodyLimits[routeKey(method, path)] = maxBytes
}

// TrustOrigins makes the origin guard trust origins on the route method and
// pattern, as it trusts ServerConfig.OriginGuard.TrustedOrigins on every
// route. The api package calls it for an endpoint that declares CORS origins.
// Call it before the server starts.
func (p *ServerPlugin) TrustOrigins(method, pattern string, origins []string) {
	var named []string
	for _, origin := range origins {
		if origin != "" && origin != "*" {
			named = append(named, origin)
		}
	}
	if len(named) == 0 {
		return
	}
	if p.routeOrigins == nil {
		p.routeOrigins = make(map[routeID][]string)
	}
	key := routeKey(method, pattern)
	p.routeOrigins[key] = append(p.routeOrigins[key], named...)
}

// routeTrustsOrigin reports whether the route ctx matched trusts origin.
func (p *ServerPlugin) routeTrustsOrigin(ctx *Context, origin string) bool {
	return slices.Contains(p.routeOrigins[routeKey(ctx.Method, ctx.Route)], origin)
}

// secureRefusal gives a refusal the server answers before any route, such as
// a 404, the security headers every routed answer carries.
func (p *ServerPlugin) secureRefusal(w http.ResponseWriter, r *http.Request, refusal *Response) *Response {
	if p.refusalHeaders == nil {
		return refusal
	}
	return p.refusalHeaders(NewContext(w, r), func(*Context) *Response { return refusal })
}

// recordRouteBounds keeps the route's own body limit and write timeout, which
// buildHandler reads once the request matches the route's pattern.
func (p *ServerPlugin) recordRouteBounds(method, pattern string, cfg routeConfig) {
	if cfg.maxBodySize > 0 {
		p.routeBodyLimits[routeKey(method, pattern)] = cfg.maxBodySize
	}
	if cfg.writeTimeout > 0 {
		p.routeWriteTimeouts[routeKey(method, pattern)] = cfg.writeTimeout
	}
}

// AddPendingInjectedHandler registers an InjectedHandler for DI finalization. If the
// server plugin has not yet configured (no container yet acquired), the handler is
// queued and finalized when Configure runs. If the container is already available, the
// handler is finalized immediately so the request path never sees an unfinalised handler.
//
// Used by api.Plugin to forward handlers built by api.Endpoint().Inject(...). Because
// plugins configure in registration order, an api plugin registered after the http
// server will hit the immediate-finalization path.
func (p *ServerPlugin) AddPendingInjectedHandler(ih *InjectedHandler) error {
	if ih == nil {
		return nil
	}
	p.mu.Lock()
	p.pending = append(p.pending, ih)
	cc := p.cc
	p.mu.Unlock()
	if cc != nil {
		return ih.Finalize(cc)
	}
	return nil
}

// toHandler converts any to a Handler, tracking InjectedHandlers for finalization.
func (p *ServerPlugin) toHandler(handler any) Handler {
	switch h := handler.(type) {
	case Handler:
		return h
	case func(*Context) *Response:
		return h
	case *InjectedHandler:
		p.pending = append(p.pending, h)
		return h.Handle
	default:
		panic(fmt.Sprintf("http: unsupported handler type %T, expected Handler or *InjectedHandler", handler))
	}
}

// Use adds a middleware to the chain.
func (p *ServerPlugin) Use(mw Middleware) *ServerPlugin {
	p.middlewares = append(p.middlewares, mw)
	return p
}

// UseOutermost adds a middleware in front of every middleware already added,
// so it sees each request first and each response last, including the ones an
// inner middleware refuses. A plugin that instruments every request calls it
// while the application configures; the chain is composed once, before the
// first request, so a later call has no effect.
func (p *ServerPlugin) UseOutermost(mw Middleware) *ServerPlugin {
	p.middlewares = append([]Middleware{mw}, p.middlewares...)
	return p
}

// Configure implements the Configurer interface. Finalizes injected handlers
// by resolving their DI dependencies from the container.
func (p *ServerPlugin) Configure(_ context.Context, owner *app.Module) error {
	// Acquire the DI container from the owning module (set by auto-wire phase).
	if owner != nil {
		p.projectName = owner.Root().Name()
		if cc := owner.Container(); cc != nil {
			p.mu.Lock()
			p.cc = cc
			p.mu.Unlock()
		}
	}

	// Finalize injected handlers.
	// Always attempt finalization — Finalize handles nil cc gracefully
	// for context-only handlers and returns a clear error for handlers
	// that need DI deps but have no container.
	// Finalize is idempotent, so re-running Configure (e.g., after Validate)
	// safely skips already-finalized handlers.
	if len(p.pending) > 0 {
		p.mu.RLock()
		cc := p.cc
		p.mu.RUnlock()
		for _, ih := range p.pending {
			if err := ih.Finalize(cc); err != nil {
				return err
			}
		}
		p.log.Debug(fmt.Sprintf("finalized %d injected handlers", len(p.pending)))
	}

	return nil
}

// Start implements the Starter interface — starts the HTTP server.
func (p *ServerPlugin) Start(_ context.Context, owner *app.Module) error {
	startedAt := time.Now()

	// Pre-compose the middleware chain with all registered route handlers.
	p.wrapRoutesOnce()

	addr, server := p.buildServer(rootHandler(p.buildHandler()))
	p.mu.Lock()
	p.server = server
	p.mu.Unlock()

	// Start listening
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return errors.Wrapf(err, CodeListen, "listen failed", errors.String("addr", addr))
	}

	attrs, endpoints := listening(ln, time.Since(startedAt).Milliseconds())
	p.mu.Lock()
	p.readyEndpoints = endpoints
	p.mu.Unlock()
	// The line names the bound port: with PORT=0, as under putnami serve, the
	// configured address is ":0", which nothing answers on.
	shown := addr
	if len(endpoints) == 1 {
		shown = fmt.Sprintf(":%d", endpoints[0].Port)
	}
	p.log.Info(fmt.Sprintf("⚡️ listening http://localhost%s", shown), attrs...)

	go func() {
		if err := server.Serve(ln); err != nil && err != http.ErrServerClosed {
			p.log.Error("server error", err)
		}
	}()

	return nil
}

// listening returns the attributes of the listening log record and the
// endpoints the listener accepts traffic on.
//
// An addressable listener adds a server claim under the reserved key
// runtimeproto.ReadyLogKey. A served workload's stdout is a LOG stream — the
// extension that spawned it re-emits each line as a log event — so this is how
// the framework reaches the runtime event stream it does not own: the
// extension's forwarder recognizes the key and emits the typed `ready` event
// (protocols/runtime/ready_marker.go). The human message is untouched.
//
// The port comes from the LISTENER, not from the configured address: `PORT=0`
// binds an ephemeral port, and a readiness claim carrying the requested port
// instead of the bound one would send a client to the wrong address. A listener
// whose bound address is not an addressable TCP port adds no marker and reports
// no endpoint; the application's own ready record announces completed startup.
func listening(ln net.Listener, durationMs int64) ([]slog.Attr, []runtimeproto.ReadyEndpoint) {
	attrs := append(make([]slog.Attr, 0, 2), slog.Int64("durationMs", durationMs))
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || tcpAddr.Port < 1 || tcpAddr.Port > 65535 {
		return attrs, nil
	}
	// "localhost" matches the address the log message prints and the one a
	// developer can actually open; the listener binds every interface.
	endpoints := []runtimeproto.ReadyEndpoint{{
		Scheme: runtimeproto.ReadySchemeHTTP,
		Host:   "localhost",
		Port:   tcpAddr.Port,
	}}
	claim := runtimeproto.ReadyMarker(runtimeproto.ReadyData{
		Target:     runtimeproto.ReadyTargetServer,
		Endpoints:  endpoints,
		DurationMs: durationMs,
	})
	return append(attrs, slog.Any(runtimeproto.ReadyLogKey, claim)), endpoints
}

// ReadyEndpoints implements app.EndpointReporter: the address the server's
// listener bound, from Start until Stop. A listener that is not addressable
// reports none.
func (p *ServerPlugin) ReadyEndpoints() []runtimeproto.ReadyEndpoint {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return slices.Clone(p.readyEndpoints)
}

var _ app.EndpointReporter = (*ServerPlugin)(nil)

func (p *ServerPlugin) wrapRoutesOnce() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.routesWrapped {
		return
	}
	// The secure defaults run after every middleware the application added,
	// so its logging, tracing and recovery see the requests they refuse.
	middlewares := slices.Clip(p.middlewares)
	if !p.config.SecurityHeaders.Disabled {
		headers := SecurityHeadersWith(p.config.SecurityHeaders)
		middlewares = append(middlewares, headers)
		p.refusalHeaders = headers
	}
	if !p.config.OriginGuard.Disabled {
		middlewares = append(middlewares, newOriginGuard(p.config.OriginGuard, p.routeTrustsOrigin))
	}
	chain := Chain(middlewares...)
	p.routes.wrapAll(func(handler Handler) Handler { return chain(p.answerBodyRefusal(handler)) })
	// Retain the composed chain so synthesized handlers (e.g. the OPTIONS
	// preflight fallback in buildHandler) run the same middleware stack —
	// crucially the CORS middleware — as registered routes.
	p.composedChain = chain
	p.routesWrapped = true
}

// Handler returns this server's composed request handler, with the registered
// middleware chain applied. A host that owns its own listener — an embedding
// runtime, or a test that needs a real port — mounts this instead of calling
// Start.
func (p *ServerPlugin) Handler() http.Handler {
	p.wrapRoutesOnce()
	return p.buildHandler()
}

// rootHandler serves every request with handler, as a ServeMux that mounts it
// on "/" does, without the mux's pattern match on the common request: one
// whose path is already clean, in origin or absolute form. It sets the
// request's Pattern to "/", as the mux does. A CONNECT, an asterisk-form
// request or a path the mux would clean or redirect goes through the mux.
func rootHandler(handler http.HandlerFunc) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", handler)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect && r.RequestURI != "*" && isCleanPath(r.URL.Path) {
			r.Pattern = "/"
			handler(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// isCleanPath reports whether ServeMux would serve path as it is: absolute,
// with no empty, "." or ".." segment.
func isCleanPath(path string) bool {
	if path == "" || path[0] != '/' {
		return false
	}
	for i := 1; i < len(path); i++ {
		if path[i] != '/' && path[i] != '.' {
			continue
		}
		if path[i] == '/' && path[i-1] == '/' {
			return false
		}
		if path[i] == '.' && path[i-1] == '/' {
			rest := path[i:]
			if rest == "." || rest == ".." || strings.HasPrefix(rest, "./") || strings.HasPrefix(rest, "../") {
				return false
			}
		}
	}
	return true
}

func (p *ServerPlugin) buildHandler() http.HandlerFunc {
	maxBody := p.config.MaxBodySize
	if maxBody == 0 {
		maxBody = DefaultMaxBodySize
	}
	// A negative MaxBodySize turns the server-wide body limit off.

	requestDeadline := p.config.requestDeadline()

	return func(w http.ResponseWriter, r *http.Request) {
		// Match route
		matchedMethod := r.Method
		var match *routeMatch[Handler]
		found, ok := p.routes.find(r.Method, r.URL.Path)
		if ok {
			match = &found
		}
		if match == nil {
			if r.Method == "HEAD" {
				match = p.routes.lookup("GET", r.URL.Path)
				matchedMethod = "GET"
			}
			// An OPTIONS request to a known path with no explicit OPTIONS
			// handler must still run the middleware chain so the CORS
			// middleware can answer the preflight (analogous to HEAD→GET).
			// Without this, routing is method-keyed and the preflight 404s
			// before any middleware runs, silently breaking CORS.
			var allowed []string
			if match == nil {
				allowed = p.routes.allowedMethods(r.URL.Path)
			}
			if match == nil && r.Method == "OPTIONS" && len(allowed) > 0 {
				// The preflight carries the pattern of a route the path
				// matches, never the path itself: telemetry and logging label
				// the request with it, and a path is unbounded.
				match = &routeMatch[Handler]{
					Handlers: []Handler{p.preflightHandler(allowed)},
					Pattern:  p.routes.lookup(allowed[0], r.URL.Path).Pattern,
				}
			}
			if match == nil {
				// A path that only an OPTIONS route matches, such as a CORS
				// catch-all, is not a resource: it answers 404.
				refusal := NotFound()
				if slices.ContainsFunc(allowed, func(method string) bool { return method != http.MethodOptions }) {
					refusal = methodNotAllowed(allowed)
				}
				refusal = p.secureRefusal(w, r, refusal)
				if !p.config.TraceResponse.Disabled {
					w.Header()[traceResponseHeader] = []string{takeRequestTraceIDs(r.Header)}
				}
				if err := writeResponse(w, r, refusal); err != nil {
					p.logWriteFailure(r, "write response", err)
				}
				return
			}
		}

		// One clock read per routed request, shared by the request deadline
		// and the access record; a refusal above reads none.
		startedAt := time.Now()
		route := routeKey(matchedMethod, match.Pattern)
		state := &requestState{}
		// The request's W3C ids, taken before any middleware runs, so every
		// record and every response of the request carries them.
		if !p.config.TraceResponse.Disabled {
			state.traceIDs.set(w, takeRequestTraceIDs(r.Header))
		}
		// readBy is when a stalled body read ends: the request deadline. Zero
		// means the request has none. lateBy, halfway from it to the write
		// timeout, ends a read that started after it.
		var readBy, lateBy time.Time
		if !longLivedRequest(r) {
			deadline := requestDeadline
			writeTimeout := p.config.writeTimeout()
			if timeout := p.routeWriteTimeouts[route]; timeout > 0 {
				writeTimeout = timeout
				// The route answers under its own bound: move the write deadline
				// the server armed from WriteTimeout. A writer that does not
				// expose its deadline, such as a recorder, keeps the bound its
				// host set.
				_ = http.NewResponseController(w).SetWriteDeadline(startedAt.Add(timeout)) //nolint:errcheck
				deadline = deadlineWithin(timeout)
			}
			if deadline > 0 {
				reqCtx := &state.deadline
				reqCtx.init(r.Context(), deadline, startedAt)
				reqCtx.ids = &state.traceIDs
				defer reqCtx.cancel()
				r = r.WithContext(reqCtx)
				readBy = reqCtx.deadline
				lateBy = readBy.Add((writeTimeout - deadline) / 2)
			}
		}
		if state.deadline.ids == nil {
			// No deadline context answers the request's ids: a context of
			// their own does.
			state.traceCtx = traceIDsContext{Context: r.Context(), ids: &state.traceIDs}
			r = r.WithContext(&state.traceCtx)
		}
		ctx := &state.ctx
		ctx.init(w, r)
		ctx.state = state
		ctx.startedAt = startedAt
		ctx.Route = match.Pattern
		ctx.setParams(match.params())
		bodyLimit := maxBody
		if routeLimit := p.routeBodyLimits[route]; routeLimit > 0 {
			bodyLimit = routeLimit
		}
		// A request without a body has nothing to bound.
		var body *requestBody
		if r.Body != nil && r.Body != http.NoBody {
			body = &state.body
			body.init(w, r.Body, bodyLimit, readBy, lateBy)
			defer body.stop()
			r.Body = body
		}
		// RawBody reads up to the same limit the reader above enforces.
		ctx.maxBodySize = bodyLimit

		// Create scoped DI context if container is available
		p.mu.RLock()
		cc := p.cc
		p.mu.RUnlock()
		var scope *inject.DetachedScope
		var scopeCtx context.Context
		if cc != nil {
			s, err := cc.CreateScope()
			if err != nil {
				p.log.Error("create DI scope", err)
				resp := InternalError("Internal Server Error")
				if writeErr := writeResponse(w, r, resp); writeErr != nil {
					p.logWriteFailure(r, "write error response", writeErr)
				}
				return
			}
			scope = s
			scopeCtx = scope.Context(r.Context())
			ctx.SetContext(scopeCtx)
		}

		// finalize reconciles a request-scoped UnitOfWork with the handler outcome
		// (commit on success, roll back on error/panic) and then closes the scope.
		// It is a no-op when there is no DI scope, and idempotent so the panic path
		// and the normal path never double-finalize. When the handler succeeded but
		// committing its work failed it records that in commitErr so the caller can
		// downgrade the success response to a 500 rather than lie to the client.
		finalized := false
		deferScopeClose := false
		var commitErr error
		closeScope := func() {
			if scope != nil {
				if cerr := scope.Close(); cerr != nil {
					p.log.Error("close scope", cerr)
				}
			}
		}
		finalize := func(outcome error) {
			if scope == nil || finalized {
				return
			}
			finalized = true
			if ferr := scope.Finalize(scopeCtx, outcome); ferr != nil {
				if stderrors.Is(outcome, context.Canceled) {
					// The caller withdrew, so the work rolls back on a request
					// whose connections may already be closed: a rollback that
					// cannot reach them is expected, and the server ends the
					// transaction with the connection. It is no server fault.
					p.log.WarnCtx(r.Context(), "finalize the request scope of a canceled request", logger.ErrorAttr(ferr))
				} else {
					p.log.Error("finalize request scope", ferr)
				}
				if outcome == nil {
					commitErr = ferr
				}
			}
			if !deferScopeClose {
				closeScope()
			}
		}
		defer func() {
			if rec := recover(); rec != nil {
				// No middleware converted this panic to a response: roll the request
				// scope back (releasing every open transaction/connection) before
				// re-panicking so the existing recovery behavior stands.
				finalize(errRequestPanic)
				panic(rec)
			}
		}()

		// Execute pre-composed handler (middleware chain applied at Start time)
		resp := match.Handlers[0](ctx)
		if body != nil && !body.guarded {
			// A middleware answered without calling the route handler, after
			// reading the body itself: its refusal still carries the security
			// headers.
			if answered := body.answer(p, resp, false); answered != resp {
				resp = p.secureRefusal(w, r, answered)
			}
		}
		if resp != nil && resp.stream != nil {
			// Commit before headers so a failed transaction still answers 500,
			// but retain scoped resources until the last body read completes.
			deferScopeClose = true
			defer closeScope()
			stream := resp.stream
			closeStream := func() {
				if err := stream.Close(); err != nil {
					p.log.Error("close response stream", err)
				}
			}
			defer closeStream()
		}
		outcome := requestOutcome(r.Context(), resp)
		finalize(outcome)
		if scope != nil && resp != nil && resp.Status < http.StatusInternalServerError &&
			stderrors.Is(outcome, context.DeadlineExceeded) && (body == nil || !body.refused) {
			// The request deadline rolled the work back while the caller is
			// still waiting: a success answer would report discarded work. A
			// refused body rolls its work back too, and answers its refusal.
			commitErr = outcome
		}
		if commitErr != nil {
			// The handler succeeded but committing its work failed: never report
			// success. Replace the response with a sanitized 500.
			resp = scopeFailureResponse(scopeCtx, commitErr)
		}
		if resp != nil {
			if err := writeResponse(w, r, resp); err != nil {
				p.logWriteFailure(r, "write response", err)
			}
		}
	}
}

// streamTeardownGrace bounds how long a failed HTTP/2 write waits for its
// request context to end. When a client closes the connection, HTTP/2 fails the
// handler's pending write before it cancels the stream context.
const streamTeardownGrace = 100 * time.Millisecond

// logWriteFailure logs a response write that failed. A request whose context
// ended with context.Canceled has lost its caller, since the request deadline
// ends a stalled request with context.DeadlineExceeded instead: the write
// failed because the caller left, and the record is INFO. Any other failure is
// a server fault, logged at ERROR.
func (p *ServerPlugin) logWriteFailure(r *http.Request, msg string, err error) {
	ctx := r.Context()
	if r.ProtoMajor >= 2 && ctx.Err() == nil {
		timer := time.NewTimer(streamTeardownGrace)
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
		timer.Stop()
	}
	if stderrors.Is(ctx.Err(), context.Canceled) {
		p.log.InfoCtx(ctx, msg, logger.ErrorAttr(err))
		return
	}
	p.log.ErrorCtx(ctx, msg, err)
}

func payloadTooLargeResponse() *Response {
	return ErrorResponse(errors.New(errors.CodePayloadTooLarge, "Request body exceeds the declared bound"))
}

// requestTimeoutResponse answers a request whose body was not received by its
// deadline.
func requestTimeoutResponse() *Response {
	return errorEnvelope(http.StatusRequestTimeout, errors.CodeTimeout, "The request body was not received within the request deadline")
}

// routeID identifies a route by its method and pattern.
type routeID struct {
	method  string
	pattern string
}

// routeKey returns the routeID of method and path. strings.ToUpper returns an
// upper-case method as it is, so a request method costs no allocation.
func routeKey(method, path string) routeID {
	return routeID{method: strings.ToUpper(method), pattern: path}
}

// requestOutcome classifies a handler's result for the request-scope
// transaction boundary: a canceled/timed-out request context, or a server-error
// (5xx) response, is a failure that rolls back; anything else is a success that
// commits. Client errors (4xx) commit — a 4xx is a normal, handled outcome, and
// any write the handler chose to persist alongside it (an audit row, a rate
// counter) is kept; a handler that wants a 4xx to roll back marks the unit of
// work rollback-only. A nil response (the handler wrote to the ResponseWriter
// directly) is a success unless the request context was canceled.
func requestOutcome(reqCtx context.Context, resp *Response) error {
	if err := reqCtx.Err(); err != nil {
		return err
	}
	if resp != nil && resp.Status >= http.StatusInternalServerError {
		return errServerErrorResponse
	}
	return nil
}

// preflightHandler builds the fallback OPTIONS handler for a known path that
// has no explicit OPTIONS route. It runs the composed middleware chain so a
// configured CORS middleware intercepts and emits the Access-Control-* preflight
// response; absent CORS, it answers 204 with an Allow header listing the
// registered methods plus OPTIONS.
func (p *ServerPlugin) preflightHandler(allowed []string) Handler {
	allow := allowHeader(allowed)
	base := func(ctx *Context) *Response {
		ctx.SetHeader("Allow", allow)
		return NoContent()
	}
	if p.composedChain != nil {
		return p.composedChain(base)
	}
	return base
}

// allowHeader returns the Allow header value for a path that routes methods:
// those methods, HEAD when they include GET, and OPTIONS.
func allowHeader(methods []string) string {
	allow := slices.Clone(methods)
	if slices.Contains(allow, http.MethodGet) && !slices.Contains(allow, http.MethodHead) {
		allow = append(allow, http.MethodHead)
	}
	if !slices.Contains(allow, http.MethodOptions) {
		allow = append(allow, http.MethodOptions)
	}
	return strings.Join(allow, ", ")
}

// methodNotAllowed creates the 405 a known path answers for a method it does
// not route: the canonical error envelope with the code
// http.method_not_allowed, and an Allow header naming what the path routes.
func methodNotAllowed(methods []string) *Response {
	resp := errorEnvelope(http.StatusMethodNotAllowed, errors.CodeMethodNotAllowed, "The requested method is not allowed for this resource")
	resp.Header().Set("Allow", allowHeader(methods))
	return resp
}

func (p *ServerPlugin) buildServer(handler http.Handler) (string, *http.Server) {
	port := p.config.Port
	if envPort := os.Getenv("PORT"); envPort != "" {
		if v, err := strconv.Atoi(envPort); err == nil {
			port = v
		}
	}
	addr := fmt.Sprintf(":%d", port)
	maxHeaderBytes := p.config.MaxHeaderBytes
	if maxHeaderBytes == 0 {
		maxHeaderBytes = 64 << 10 // 64 KiB
	}
	readTimeout := p.config.ReadTimeout
	if readTimeout == 0 {
		readTimeout = 30 * time.Second
	}
	writeTimeout := p.config.writeTimeout()
	// Always enable h2c (HTTP/2 cleartext) alongside HTTP/1.1.
	// This is required for container platforms (Cloud Run, Fargate) that
	// forward HTTP/2 without TLS to the container. HTTP/1.1 clients are
	// unaffected — the server negotiates the protocol automatically.
	var protos http.Protocols
	protos.SetHTTP1(true)
	protos.SetHTTP2(true)
	protos.SetUnencryptedHTTP2(true)

	return addr, &http.Server{
		Addr:           addr,
		Handler:        handler,
		ReadTimeout:    readTimeout,
		WriteTimeout:   writeTimeout,
		IdleTimeout:    p.config.idleTimeout(),
		MaxHeaderBytes: maxHeaderBytes,
		Protocols:      &protos,
	}
}

// Stop implements the Stopper interface — gracefully shuts down the server.
//
// The drain deadline is resolved through shutdownTimeout so an unset
// ShutdownTimeout gets the documented default instead of an already-expired
// context. A zero-duration deadline would make Shutdown return
// context.DeadlineExceeded before any in-flight request could finish, which is
// the opposite of a graceful stop.
func (p *ServerPlugin) Stop(ctx context.Context, _ *app.Module) error {
	// Hijacked WebSocket connections are not drained by http.Server.Shutdown,
	// so they are told first and end their conversations themselves.
	p.beginDrain()
	p.mu.Lock()
	server := p.server
	p.readyEndpoints = nil
	p.mu.Unlock()
	if server == nil {
		return nil
	}
	p.log.Debug("shutting down HTTP server")
	if timeout := p.config.shutdownTimeout(); timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return server.Shutdown(ctx)
}

// shutdownTimeout resolves the graceful-drain deadline. Zero — the value a
// directly constructed ServerConfig carries, because `default:"10s"` is only
// applied by config loading — resolves to defaultShutdownTimeout. A negative
// value opts out of the framework-owned bound and drains under the caller's
// context alone.
func (c ServerConfig) shutdownTimeout() time.Duration {
	if c.ShutdownTimeout == 0 {
		return defaultShutdownTimeout
	}
	return c.ShutdownTimeout
}

// idleTimeout resolves the keep-alive idle bound. Zero — the value a directly
// constructed ServerConfig carries, because `default:"620s"` is only applied
// by config loading — resolves to defaultIdleTimeout, never to ReadTimeout.
// net/http copies the resolved value into its HTTP/2 server, so one bound
// covers HTTP/1.1 and HTTP/2 connections alike.
func (c ServerConfig) idleTimeout() time.Duration {
	if c.IdleTimeout == 0 {
		return defaultIdleTimeout
	}
	return c.IdleTimeout
}

// setContainerContext provides the DI container for per-request scoping.
// Used in tests; production code acquires the container via owner.Container() in Configure.
func (p *ServerPlugin) setContainerContext(cc *inject.ContainerContext) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cc = cc
}

// --- RouteController ---

// RouteController manages per-method routers.
type RouteController struct {
	routers map[string]*Router[Handler]
}

// newRouteController creates a new route controller.
func newRouteController() *RouteController {
	return &RouteController{
		routers: make(map[string]*Router[Handler]),
	}
}

// Add registers a handler for a method and path.
func (rc *RouteController) Add(method, path string, handler Handler) {
	r, ok := rc.routers[method]
	if !ok {
		r = NewRouter[Handler]()
		rc.routers[method] = r
	}
	r.Add(path, handler)
}

// wrapAll applies the middleware chain to all registered handlers in-place.
// This pre-composes the chain once per route, so a request walks it without
// composing it again or allocating for it.
func (rc *RouteController) wrapAll(chain func(Handler) Handler) {
	for _, r := range rc.routers {
		r.wrapAll(chain)
	}
}

// lookup finds a handler for the given method and path.
func (rc *RouteController) lookup(method, path string) *routeMatch[Handler] {
	r, ok := rc.routers[method]
	if !ok {
		return nil
	}
	return r.lookup(path)
}

// find matches method and path like lookup, and returns the match by value.
func (rc *RouteController) find(method, path string) (routeMatch[Handler], bool) {
	r, ok := rc.routers[method]
	if !ok {
		return routeMatch[Handler]{}, false
	}
	return r.find(path)
}

// allowedMethods returns the sorted set of HTTP methods registered for path,
// across all per-method routers. It is empty when the path matches no route,
// which lets callers distinguish an unknown path (404) from a known path that
// merely lacks a handler for the requested method.
func (rc *RouteController) allowedMethods(path string) []string {
	var methods []string
	for method, r := range rc.routers {
		if r.lookup(path) != nil {
			methods = append(methods, method)
		}
	}
	sort.Strings(methods)
	return methods
}

// --- Options ---

// RouteOption configures route registration.
type RouteOption func(*routeConfig)

type routeConfig struct {
	accept       []string
	statusCode   int
	maxBodySize  int64
	writeTimeout time.Duration
}

// WithAccept sets acceptable content types for this route.
// Requests with Content-Type not matching any of the given types receive 415 Unsupported Media Type.
func WithAccept(types ...string) RouteOption {
	return func(c *routeConfig) {
		c.accept = types
	}
}

// WithStatusCode sets the default response status code for this route.
// If the handler returns a 200 response, the status code is replaced with this value.
// Useful for POST endpoints that should return 201 Created.
func WithStatusCode(code int) RouteOption {
	return func(c *routeConfig) {
		c.statusCode = code
	}
}

// WithMaxBodySize sets the request-body limit for one manually registered
// route without changing ServerConfig.MaxBodySize for every other endpoint.
func WithMaxBodySize(maxBytes int64) RouteOption {
	if maxBytes <= 0 {
		panic(fmt.Sprintf("http: route body limit must be strictly positive, got %d", maxBytes))
	}
	return func(c *routeConfig) {
		c.maxBodySize = maxBytes
	}
}

// WithWriteTimeout sets the write timeout for one manually registered route
// without changing ServerConfig.WriteTimeout for every other endpoint. The
// route's response must be written within timeout of the route matching the
// request, and its request context ends with context.DeadlineExceeded at nine
// tenths of timeout. Use it for a route that answers after the server's write
// timeout on purpose, such as one bounded pass of a scheduled job. WebSocket,
// Server-Sent Events, gRPC and Connect requests keep running without a request
// deadline.
func WithWriteTimeout(timeout time.Duration) RouteOption {
	if timeout <= 0 {
		panic(fmt.Sprintf("http: route write timeout must be strictly positive, got %v", timeout))
	}
	return func(c *routeConfig) {
		c.writeTimeout = timeout
	}
}

// applyRouteOptions wraps a handler to enforce route-level options.
func applyRouteOptions(handler Handler, cfg routeConfig) Handler {
	if len(cfg.accept) == 0 && cfg.statusCode == 0 {
		return handler
	}
	return func(ctx *Context) *Response {
		// Check Content-Type against accepted types.
		if len(cfg.accept) > 0 {
			ct := ctx.Request.Header.Get("Content-Type")
			if ct != "" && !matchesAccept(ct, cfg.accept) {
				return NewResponse(415).WithHeader("Accept", strings.Join(cfg.accept, ", "))
			}
		}
		resp := handler(ctx)
		// Apply default status code.
		if cfg.statusCode != 0 && resp != nil && resp.Status == 200 {
			resp.Status = cfg.statusCode
		}
		return resp
	}
}

// matchesAccept checks if a content type matches any of the accepted types.
func matchesAccept(contentType string, accepted []string) bool {
	// Strip parameters (e.g., "application/json; charset=utf-8" → "application/json")
	ct := strings.TrimSpace(contentType)
	if idx := strings.IndexByte(ct, ';'); idx >= 0 {
		ct = strings.TrimSpace(ct[:idx])
	}
	for _, a := range accepted {
		if strings.EqualFold(ct, a) {
			return true
		}
	}
	return false
}
