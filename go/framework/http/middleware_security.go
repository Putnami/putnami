package http

import (
	"fmt"
	"strings"
)

// CORSOptions configures CORS behavior.
type CORSOptions struct {
	// AllowOrigins is the list of allowed origins. Use "*" to allow all.
	AllowOrigins []string
	// AllowMethods is the list of allowed HTTP methods. Defaults to GET, POST, PUT, PATCH, DELETE.
	AllowMethods []string
	// AllowHeaders is the list of allowed request headers. Defaults to Content-Type, Authorization.
	AllowHeaders []string
	// ExposeHeaders is the list of headers clients can access.
	ExposeHeaders []string
	// AllowCredentials indicates whether credentials (cookies, auth headers) are allowed.
	AllowCredentials bool
	// MaxAge is the preflight cache duration in seconds. Defaults to 86400 (24h).
	MaxAge int
}

// CORS returns a middleware that handles Cross-Origin Resource Sharing.
func CORS(opts CORSOptions) Middleware {
	if len(opts.AllowOrigins) == 0 {
		opts.AllowOrigins = []string{"*"}
	}
	if len(opts.AllowMethods) == 0 {
		opts.AllowMethods = defaultCORSMethods
	}
	if len(opts.AllowHeaders) == 0 {
		opts.AllowHeaders = []string{"Content-Type", "Authorization"}
	}
	if opts.MaxAge == 0 {
		opts.MaxAge = 86400
	}

	methods := strings.Join(opts.AllowMethods, ", ")
	headers := strings.Join(opts.AllowHeaders, ", ")
	maxAge := fmt.Sprintf("%d", opts.MaxAge)

	return func(ctx *Context, next Handler) *Response {
		origin := ctx.Header("Origin")
		if origin == "" {
			return next(ctx)
		}

		allowed := false
		matchedExplicit := false
		for _, o := range opts.AllowOrigins {
			if o == origin {
				allowed = true
				matchedExplicit = true
				break
			}
			if o == "*" {
				allowed = true
			}
		}
		if !allowed {
			return next(ctx)
		}

		ctx.SetHeader("Access-Control-Allow-Origin", origin)
		// The reflected Access-Control-Allow-Origin varies by request Origin, so
		// a shared/CDN cache keyed on method+URL must key on Origin too —
		// otherwise it can replay one origin's ACAO (or credentialed grant) to
		// another. Append rather than Set so an existing Vary (e.g. compression's
		// Accept-Encoding) is preserved.
		ctx.Writer.Header().Add("Vary", "Origin")
		// Secure-by-default: never combine credentials with a wildcard origin.
		// Reflecting an arbitrary Origin together with
		// Access-Control-Allow-Credentials: true lets any site read
		// authenticated responses — the misconfiguration the "* + credentials"
		// rule in the CORS spec forbids. Only emit the credentials header when
		// the origin matched an explicit (non-wildcard) allowlist entry.
		if matchedExplicit && opts.allowsMethod(ctx.Method) {
			// The origin guard trusts an origin allowed by name for the
			// request's method, never one that only a wildcard allows.
			ctx.corsOrigin = origin
		}
		if opts.AllowCredentials && matchedExplicit {
			ctx.SetHeader("Access-Control-Allow-Credentials", "true")
		}
		if len(opts.ExposeHeaders) > 0 {
			ctx.SetHeader("Access-Control-Expose-Headers", strings.Join(opts.ExposeHeaders, ", "))
		}

		// Handle preflight
		if ctx.Method == "OPTIONS" {
			ctx.SetHeader("Access-Control-Allow-Methods", methods)
			ctx.SetHeader("Access-Control-Allow-Headers", headers)
			ctx.SetHeader("Access-Control-Max-Age", maxAge)
			return NoContent()
		}

		return next(ctx)
	}
}

// defaultCORSMethods are the methods CORS allows when AllowMethods is empty.
var defaultCORSMethods = []string{"GET", "POST", "PUT", "PATCH", "DELETE"}

// allowsMethod reports whether o allows method, AllowMethods or, when empty,
// the default methods.
func (o CORSOptions) allowsMethod(method string) bool {
	allowed := o.AllowMethods
	if len(allowed) == 0 {
		allowed = defaultCORSMethods
	}
	for _, m := range allowed {
		if strings.EqualFold(m, method) {
			return true
		}
	}
	return false
}

// TrustedOrigins returns the origins o names by an explicit AllowOrigins
// entry, never "*", when o allows method; nil otherwise. The origin guard
// trusts them for a request with that method.
func (o CORSOptions) TrustedOrigins(method string) []string {
	if !o.allowsMethod(method) {
		return nil
	}
	var named []string
	for _, origin := range o.AllowOrigins {
		if origin != "" && origin != "*" {
			named = append(named, origin)
		}
	}
	return named
}
