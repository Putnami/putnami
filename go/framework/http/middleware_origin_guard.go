package http

import (
	"log/slog"
	"slices"
	"strings"

	perrors "go.putnami.dev/errors"
	"go.putnami.dev/logger"
)

// OriginGuardOptions configures the origin guard, the protection against
// cross-site request forgery that refuses a cross-origin state-changing
// request. Its zero value is the guard a server installs by default: on,
// enforcing, with same-site requests allowed.
type OriginGuardOptions struct {
	// Disabled turns the guard off. A server built with it installs no guard.
	Disabled bool `json:"disabled"`
	// TrustedOrigins lists the origins, such as "https://admin.example.com",
	// whose cross-origin requests pass. The origins a CORS middleware ahead of
	// the guard allows by an explicit AllowOrigins entry pass too.
	TrustedOrigins []string `json:"trustedOrigins"`
	// RejectSameSite refuses a request whose Sec-Fetch-Site is same-site, from
	// another subdomain of the same registrable domain, unless its origin is
	// trusted. By default a same-site request passes.
	RejectSameSite bool `json:"rejectSameSite"`
	// ReportOnly logs a request the guard would refuse and lets it through,
	// to observe the guard's effect before enforcing it.
	ReportOnly bool `json:"reportOnly"`
}

// OriginGuard returns the origin guard middleware. A POST, PUT, PATCH or
// DELETE answers 403 with the code forbidden when its Sec-Fetch-Site header is
// cross-site, or same-site under RejectSameSite, or, without that header, when
// its Origin host differs from the request Host, unless the origin is trusted.
// GET, HEAD and OPTIONS pass, and so does a request with neither header, such
// as a call from another server.
//
// A server installs the guard by default (see ServerConfig.OriginGuard); add it
// with Use only to guard a server whose default guard is disabled, or a chain
// built with Chain. With Disabled set, it lets every request through.
func OriginGuard(opts OriginGuardOptions) Middleware {
	return newOriginGuard(opts, nil)
}

// newOriginGuard returns the origin guard of opts. routeTrusts, when set,
// reports whether the route the request matched trusts an origin, as a route
// whose endpoint declares CORS origins does.
func newOriginGuard(opts OriginGuardOptions, routeTrusts func(ctx *Context, origin string) bool) Middleware {
	if opts.Disabled {
		return func(ctx *Context, next Handler) *Response { return next(ctx) }
	}
	trusted := make([]string, 0, len(opts.TrustedOrigins))
	for _, origin := range opts.TrustedOrigins {
		if host := originHost(origin); host != "" {
			trusted = append(trusted, host)
		}
	}
	log := logger.Default().Named("origin-guard")
	return func(ctx *Context, next Handler) *Response {
		if safeMethod(ctx.Method) || originAllowed(ctx, opts.RejectSameSite, trusted, routeTrusts) {
			return next(ctx)
		}
		if opts.ReportOnly {
			log.WarnCtx(ctx.Context(), "Cross-origin request would be blocked",
				slog.String("method", ctx.Method),
				slog.String("path", ctx.Path),
				slog.String("origin", ctx.Header("Origin")),
				slog.String("secFetchSite", ctx.Header("Sec-Fetch-Site")),
				slog.String("host", ctx.Host()),
			)
			return next(ctx)
		}
		return errorEnvelope(403, perrors.CodeForbidden, "Cross-origin request blocked")
	}
}

// safeMethod reports whether method changes no state, so the guard lets it
// through whatever its origin.
func safeMethod(method string) bool {
	return method == "GET" || method == "HEAD" || method == "OPTIONS"
}

// originAllowed reports whether a state-changing request may proceed.
func originAllowed(ctx *Context, rejectSameSite bool, trusted []string, routeTrusts func(*Context, string) bool) bool {
	switch ctx.Header("Sec-Fetch-Site") {
	case "same-origin", "none":
		return true
	case "same-site":
		if !rejectSameSite {
			return true
		}
	case "":
		origin := ctx.Header("Origin")
		// A request with neither header comes from a client that is not a
		// browser, which no other site can drive.
		if origin == "" || originHost(origin) == ctx.Host() {
			return true
		}
	}
	return originTrusted(ctx, trusted, routeTrusts)
}

// originTrusted reports whether the request's Origin is trusted: listed in
// TrustedOrigins, allowed by an explicit entry of a CORS middleware ahead of
// the guard, or trusted by the matched route.
func originTrusted(ctx *Context, trusted []string, routeTrusts func(*Context, string) bool) bool {
	origin := ctx.Header("Origin")
	if origin == "" {
		return false
	}
	if ctx.corsOrigin != "" && ctx.corsOrigin == origin {
		return true
	}
	if host := originHost(origin); host != "" && slices.Contains(trusted, host) {
		return true
	}
	return routeTrusts != nil && routeTrusts(ctx, origin)
}

// originHost returns the host, with its port, of an origin such as
// "https://example.com:8443", or "" when origin has no scheme.
func originHost(origin string) string {
	_, rest, ok := strings.Cut(origin, "://")
	if !ok {
		return ""
	}
	host, _, _ := strings.Cut(rest, "/")
	return host
}
