package http

import (
	"net/http"
	"strings"
)

// Default security header values, which SecurityHeaders sets.
const (
	// DefaultContentSecurityPolicy is the policy of a response that is not
	// JSON, such as an HTML page.
	DefaultContentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'"
	// JSONContentSecurityPolicy is the policy of a JSON response: no browser
	// renders its body as a document, so only framing needs forbidding.
	JSONContentSecurityPolicy = "frame-ancestors 'none'"
	// DefaultPermissionsPolicy turns off the powerful browser features.
	DefaultPermissionsPolicy = "camera=(), microphone=(), geolocation=(), payment=()"
	// DefaultStrictTransportSecurity is sent only on a request that arrived
	// over TLS.
	DefaultStrictTransportSecurity = "max-age=31536000; includeSubDomains"
)

// OmitHeader is the SecurityHeadersOptions value that omits a header.
const OmitHeader = "-"

// SecurityHeadersOptions configures the security headers middleware. Its zero
// value is the header set a server installs by default. A field left empty
// takes its default and keeps a value the response already carries; a field
// set to a value replaces any value the response carries; a field set to
// OmitHeader ("-") omits the header.
type SecurityHeadersOptions struct {
	// Disabled turns the headers off. A server built with it adds none.
	Disabled bool `json:"disabled"`
	// ContentSecurityPolicy is the Content-Security-Policy of a response that
	// is not JSON. Default: DefaultContentSecurityPolicy. A JSON response
	// carries JSONContentSecurityPolicy unless this field is set.
	ContentSecurityPolicy string `json:"contentSecurityPolicy"`
	// ContentTypeOptions is X-Content-Type-Options. Default: nosniff.
	ContentTypeOptions string `json:"contentTypeOptions"`
	// FrameOptions is X-Frame-Options. Default: DENY.
	FrameOptions string `json:"frameOptions"`
	// ReferrerPolicy is Referrer-Policy. Default: strict-origin-when-cross-origin.
	ReferrerPolicy string `json:"referrerPolicy"`
	// PermissionsPolicy is Permissions-Policy. Default: DefaultPermissionsPolicy.
	PermissionsPolicy string `json:"permissionsPolicy"`
	// StrictTransportSecurity is Strict-Transport-Security, sent only on a
	// request that arrived over TLS or with X-Forwarded-Proto https. Default:
	// DefaultStrictTransportSecurity.
	StrictTransportSecurity string `json:"strictTransportSecurity"`
	// XSSProtection is X-XSS-Protection. Default: 0, which turns off the
	// legacy filter in favor of the Content-Security-Policy.
	XSSProtection string `json:"xssProtection"`
}

// securityHeader is one header the middleware sets, resolved once.
type securityHeader struct {
	// name is the canonical header name.
	name string
	// value holds the header's single value, shared by every response: its
	// capacity is its length, so an append on it copies.
	value []string
	// forced is true when an option set the value, which then replaces a
	// value the response carries.
	forced bool
}

// resolveSecurityHeader returns the header name with the option value, or its
// default when the option is empty; ok is false when the option omits it.
func resolveSecurityHeader(name, option, fallback string) (h securityHeader, ok bool) {
	switch option {
	case OmitHeader:
		return securityHeader{}, false
	case "":
		return securityHeader{name: name, value: []string{fallback}}, true
	default:
		return securityHeader{name: name, value: []string{option}, forced: true}, true
	}
}

// SecurityHeaders returns a middleware that sets X-Content-Type-Options,
// X-Frame-Options, Referrer-Policy, Permissions-Policy and X-XSS-Protection on
// every response before the rest of the chain runs, as it always has, and
// adds Strict-Transport-Security over TLS and the Content-Security-Policy of
// SecurityHeadersWith. A server already sets the headers by default; see
// SecurityHeadersWith for the set it uses.
func SecurityHeaders() Middleware {
	return newSecurityHeaders(SecurityHeadersOptions{}, true)
}

// SecurityHeadersWith returns a middleware that sets security headers on every
// response: X-Content-Type-Options, and Strict-Transport-Security on a request
// that arrived over TLS, before the rest of the chain runs; then, once the
// response is known, Content-Security-Policy: frame-ancestors 'none' on a JSON
// response (application/json or a +json type), or, on any other response, the
// document policy, X-Frame-Options, Referrer-Policy, Permissions-Policy and
// X-XSS-Protection. A JSON body is never rendered as a document, so it takes
// no document header unless opts set one. A header the response carries is
// kept unless opts set it.
//
// A server installs it by default (see ServerConfig.SecurityHeaders). A handler
// that writes to Context.Writer and returns a nil *Response answers with the
// headers set before the chain ran only. With Disabled set, it sets no header.
func SecurityHeadersWith(opts SecurityHeadersOptions) Middleware {
	return newSecurityHeaders(opts, false)
}

// newSecurityHeaders returns the security headers middleware of opts. With
// documentFirst, the document headers are set before the chain runs, on every
// response, as SecurityHeaders always did.
func newSecurityHeaders(opts SecurityHeadersOptions, documentFirst bool) Middleware {
	if opts.Disabled {
		return func(ctx *Context, next Handler) *Response { return next(ctx) }
	}
	var early, document []securityHeader
	if h, ok := resolveSecurityHeader("X-Content-Type-Options", opts.ContentTypeOptions, "nosniff"); ok {
		early = append(early, h)
	}
	for _, h := range []struct{ name, option, fallback string }{
		{"X-Frame-Options", opts.FrameOptions, "DENY"},
		{"Referrer-Policy", opts.ReferrerPolicy, "strict-origin-when-cross-origin"},
		{"Permissions-Policy", opts.PermissionsPolicy, DefaultPermissionsPolicy},
		{"X-Xss-Protection", opts.XSSProtection, "0"},
	} {
		if header, ok := resolveSecurityHeader(h.name, h.option, h.fallback); ok {
			document = append(document, header)
		}
	}
	if documentFirst {
		early, document = append(early, document...), nil
	}
	hsts, withHSTS := resolveSecurityHeader("Strict-Transport-Security", opts.StrictTransportSecurity, DefaultStrictTransportSecurity)
	csp, withCSP := resolveSecurityHeader("Content-Security-Policy", opts.ContentSecurityPolicy, DefaultContentSecurityPolicy)
	jsonCSP := csp
	if !csp.forced {
		jsonCSP.value = []string{JSONContentSecurityPolicy}
	}

	return func(ctx *Context, next Handler) *Response {
		dst := ctx.Writer.Header()
		for _, h := range early {
			if h.forced || len(dst[h.name]) == 0 {
				dst[h.name] = h.value
			}
		}
		secured := withHSTS && requestArrivedOverTLS(ctx.Request)
		if secured && (hsts.forced || len(dst[hsts.name]) == 0) {
			dst[hsts.name] = hsts.value
		}

		resp := next(ctx)
		if resp == nil {
			return nil
		}
		// The response's own headers are added to the writer's when it is
		// written: a header it carries replaces the default set above, and a
		// forced one replaces the response's.
		for _, h := range early {
			resp = keepResponseHeader(dst, resp, h)
		}
		if secured {
			resp = keepResponseHeader(dst, resp, hsts)
		}
		isJSON := isJSONMediaType(resp.headerValue("Content-Type"))
		for _, h := range document {
			if !isJSON || h.forced {
				resp = setAfter(dst, resp, h)
			}
		}
		if withCSP {
			policy := csp
			if isJSON {
				policy = jsonCSP
			}
			resp = setAfter(dst, resp, policy)
		}
		return resp
	}
}

// setAfter sets h on the writer once the response is known: a header the
// response or the writer already carries is kept, unless h is forced. It
// returns the response to write, a copy when it drops a header from it.
func setAfter(dst http.Header, resp *Response, h securityHeader) *Response {
	switch {
	case resp.headerValue(h.name) == "":
		if h.forced || len(dst[h.name]) == 0 {
			dst[h.name] = h.value
		}
	case h.forced:
		resp = withoutHeader(resp, h.name)
		dst[h.name] = h.value
	}
	return resp
}

// keepResponseHeader settles a header the middleware set on the writer before
// the chain ran against the response: a response value replaces a default,
// and a forced value replaces the response's. It returns the response to
// write, a copy when it drops a header from it.
func keepResponseHeader(dst http.Header, resp *Response, h securityHeader) *Response {
	if resp.headerValue(h.name) == "" {
		return resp
	}
	if h.forced {
		return withoutHeader(resp, h.name)
	}
	// Only the value set above goes: one an inner middleware set stays.
	if values := dst[h.name]; len(values) == 1 && &values[0] == &h.value[0] {
		delete(dst, h.name)
	}
	return resp
}

// withoutHeader returns a copy of resp without the header name. A handler may
// return one *Response to every request, so the middleware never changes it.
func withoutHeader(resp *Response, name string) *Response {
	c := *resp
	c.header = resp.header.Clone()
	c.Header().Del(name)
	return &c
}

// requestArrivedOverTLS reports whether r arrived over TLS, directly or
// through a proxy that terminated it and set X-Forwarded-Proto.
func requestArrivedOverTLS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto := r.Header["X-Forwarded-Proto"]
	return len(proto) > 0 && strings.EqualFold(strings.TrimSpace(proto[0]), "https")
}

// isJSONMediaType reports whether a Content-Type names JSON: application/json
// or a +json suffix type such as application/problem+json, with any
// parameters.
func isJSONMediaType(contentType string) bool {
	if contentType == "" {
		return false
	}
	mediaType, _, _ := strings.Cut(contentType, ";")
	mediaType = strings.TrimSpace(mediaType)
	if strings.EqualFold(mediaType, "application/json") {
		return true
	}
	return len(mediaType) > 5 && strings.EqualFold(mediaType[len(mediaType)-5:], "+json")
}
