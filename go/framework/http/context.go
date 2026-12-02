package http

import (
	"context"
	"encoding/json"
	"io"
	"iter"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.putnami.dev/errors"
)

// DefaultMaxBodySize is the request-body limit a server applies when
// ServerConfig.MaxBodySize is unset. RawBody also applies it to a Context built
// outside a server, for example with NewContext in a test.
const DefaultMaxBodySize int64 = 1 << 20 // 1 MiB — matches ServerConfig.MaxBodySize default

// Context holds per-request data including the parsed request, route
// parameters, authenticated user, and scoped DI container access.
type Context struct {
	// Request is the underlying HTTP request.
	Request *http.Request
	// Writer is the response writer.
	Writer http.ResponseWriter
	// Method is the HTTP method (GET, POST, etc.).
	Method string
	// Path is the URL path.
	Path string
	// Route is the matched route pattern (e.g., "/users/{id}").
	Route string
	// User holds authenticated user claims (set by identity middleware).
	User *Claims
	// RequestID is the correlation ID for this request, set by the RequestID
	// middleware (propagated from an inbound header or generated when absent).
	// Handlers can read it to tag application logs with the same value that
	// appears in the access log and the X-Request-ID response header.
	RequestID string
	// StatusCode can be set before writing the response.
	StatusCode int

	queryParsed bool
	queryParams url.Values
	ctx         context.Context
	// maxBodySize is the request-body limit the server applied to this
	// request's route. Zero means the Context was built outside a server, and
	// a negative value that the server applies no limit.
	maxBodySize int64
	// startedAt is when the server routed the request, read once and shared by
	// the request deadline and the access record. Zero means the Context was
	// built outside a server.
	startedAt time.Time
	// state is the storage the server allocated this Context in. Nil means the
	// Context was built outside a server.
	state *requestState
	// corsOrigin is the request's Origin when a CORS middleware allowed it by
	// an explicit AllowOrigins entry; the origin guard trusts it.
	corsOrigin string
	// params are the route's path parameters, held in paramBuf while they fit.
	params   []routeParam
	paramBuf [2]routeParam
}

type forwardedBearerContextKey struct{}

// ContextWithForwardedBearer records an inbound bearer token in request scope
// so a generated client whose binding explicitly enables forwarded-user-token
// can propagate it without handler-level header extraction. The value is never
// global and is only observable through ForwardedBearerTokenFromContext.
func ContextWithForwardedBearer(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, forwardedBearerContextKey{}, strings.TrimSpace(token))
}

// ForwardedBearerTokenFromContext returns the request-scoped inbound bearer.
func ForwardedBearerTokenFromContext(ctx context.Context) (string, bool) {
	token, ok := ctx.Value(forwardedBearerContextKey{}).(string)
	return token, ok && token != ""
}

// NewContext creates a request context from an HTTP request.
func NewContext(w http.ResponseWriter, r *http.Request) *Context {
	c := &Context{}
	c.init(w, r)
	return c
}

// init sets up c, which nothing uses yet, as NewContext states.
func (c *Context) init(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	authorization := strings.TrimSpace(firstHeaderValue(r.Header, "Authorization"))
	if scheme, token, ok := strings.Cut(authorization, " "); ok && strings.EqualFold(scheme, "Bearer") && strings.TrimSpace(token) != "" {
		ctx = ContextWithForwardedBearer(ctx, token)
	}
	c.Request = r
	c.Writer = w
	c.Method = r.Method
	c.Path = r.URL.Path
	c.ctx = ctx
}

// Context returns the underlying context.Context (for DI scope, cancellation, etc.).
func (c *Context) Context() context.Context {
	return c.ctx
}

// SetContext updates the internal context.Context. Use this in middleware that
// needs to propagate context changes (e.g., transactions, tenant isolation)
// to downstream handlers via ctx.Context().
func (c *Context) SetContext(ctx context.Context) {
	c.ctx = ctx
}

// WithContext returns a copy with a new context.Context. The copy holds its
// own path parameters: SetParam on one leaves the other's as they are.
func (c *Context) WithContext(ctx context.Context) *Context {
	c2 := *c
	c2.ctx = ctx
	c2.params = nil
	c2.setParams(c.params)
	return &c2
}

// QueryParams returns parsed query parameters (lazy-parsed).
func (c *Context) QueryParams() url.Values {
	if !c.queryParsed {
		c.queryParams = c.Request.URL.Query()
		c.queryParsed = true
	}
	return c.queryParams
}

// Query returns a single query parameter value.
func (c *Context) Query(key string) string {
	return c.QueryParams().Get(key)
}

// Param returns the value of the path parameter name, or "" when the route
// has no parameter by that name.
func (c *Context) Param(name string) string {
	return paramValue(c.params, name)
}

// Params yields the route's path parameters, name and value, in the order the
// route's pattern names them, then the ones SetParam added, in the order it
// added them.
func (c *Context) Params() iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		for _, param := range c.params {
			if !yield(param.name, param.value) {
				return
			}
		}
	}
}

// SetParam sets the path parameter name to value: it replaces the value Param
// answers for name, or adds the parameter after the others.
func (c *Context) SetParam(name, value string) {
	for i := len(c.params) - 1; i >= 0; i-- {
		if c.params[i].name == name {
			c.params[i].value = value
			return
		}
	}
	if c.params == nil {
		c.params = c.paramBuf[:0]
	}
	c.params = append(c.params, routeParam{name: name, value: value})
}

// setParams sets c's path parameters to a copy of params, held in c's own
// buffer while they fit.
func (c *Context) setParams(params []routeParam) {
	c.params = append(c.paramBuf[:0], params...)
}

// Header returns a request header value.
func (c *Context) Header(key string) string {
	return c.Request.Header.Get(key)
}

// Host returns the request host.
func (c *Context) Host() string {
	return c.Request.Host
}

// Body reads and decodes the request body as JSON into the given target.
// Under a server, it reads at most the body limit of the request's route; see
// RawBody.
func (c *Context) Body(target any) (retErr error) {
	defer func() {
		if cerr := c.Request.Body.Close(); cerr != nil && retErr == nil {
			retErr = errors.Wrap(cerr, CodeBody)
		}
	}()
	return json.NewDecoder(c.Request.Body).Decode(target)
}

// RawBody reads the whole request body. It reads at most the body limit of the
// request's route: the route's own limit (WithMaxBodySize or
// HandleWithBodyLimit), otherwise ServerConfig.MaxBodySize, with no limit
// when a negative MaxBodySize turned it off. A Context built outside a server
// reads at most DefaultMaxBodySize.
//
// A body past the limit returns an error, and a server answers the request
// with 413 Payload Too Large. To read less for one request, wrap Request.Body
// in http.MaxBytesReader with a smaller limit before calling RawBody.
func (c *Context) RawBody() (_ []byte, retErr error) {
	defer func() {
		if cerr := c.Request.Body.Close(); cerr != nil && retErr == nil {
			retErr = errors.Wrap(cerr, CodeBody)
		}
	}()
	limit := c.bodyLimit()
	// Read one byte past the limit to detect overflow, unless limit+1 would
	// overflow int64.
	readLimit := limit
	if readLimit < math.MaxInt64 {
		readLimit++
	}
	data, err := io.ReadAll(io.LimitReader(c.Request.Body, readLimit))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New(CodeBody, "request body too large")
	}
	return data, nil
}

// bodyLimit returns the request-body limit RawBody applies: the limit the
// server recorded for the request's route, no limit when the server's
// negative MaxBodySize turned it off, or DefaultMaxBodySize when no server
// recorded one.
func (c *Context) bodyLimit() int64 {
	switch {
	case c.maxBodySize > 0:
		return c.maxBodySize
	case c.maxBodySize < 0:
		return math.MaxInt64
	}
	return DefaultMaxBodySize
}

// ContentType returns the Content-Type header of the request.
func (c *Context) ContentType() string {
	ct := firstHeaderValue(c.Request.Header, "Content-Type")
	if idx := strings.IndexByte(ct, ';'); idx != -1 {
		ct = ct[:idx]
	}
	return strings.TrimSpace(ct)
}

// Accept returns the Accept header of the request.
func (c *Context) Accept() string {
	return firstHeaderValue(c.Request.Header, "Accept")
}

// IsSecured returns true if the user has been authenticated.
func (c *Context) IsSecured() bool {
	return c.User != nil
}

// SetHeader sets a response header.
func (c *Context) SetHeader(key, value string) {
	c.Writer.Header().Set(key, value)
}
