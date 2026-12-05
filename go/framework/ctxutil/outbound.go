package ctxutil

import (
	"context"
	"net/http"
	"sync/atomic"
)

// OutboundObserver observes every request an http.Client the framework builds
// sends: it sends req through next and returns what next returns. The
// telemetry plugin installs one that traces each request; without it, the
// request goes straight to next.
type OutboundObserver interface {
	RoundTrip(req *http.Request, next http.RoundTripper) (*http.Response, error)
}

type outboundObserverHolder struct {
	observer OutboundObserver
}

var installedOutboundObserver atomic.Pointer[outboundObserverHolder]

// InstallOutboundObserver installs observer for every transport
// OutboundTransport returns, those built before the call included, and returns
// the function that removes it. The removal restores the previous
// installation, unless another one replaced it since.
func InstallOutboundObserver(observer OutboundObserver) func() {
	previous := installedOutboundObserver.Load()
	installed := &outboundObserverHolder{observer: observer}
	installedOutboundObserver.Store(installed)
	return func() {
		installedOutboundObserver.CompareAndSwap(installed, previous)
	}
}

// OutboundTransport returns the transport of an http.Client the framework
// builds: base, or http.DefaultTransport as it is at each request when base
// is nil, observed by the installed
// OutboundObserver at each request. CloseIdleConnections reaches base, so a
// client that owns its transport still releases its connections.
//
// Only framework clients use it. An application wraps its own client with
// telemetry.Transport, which traces whether or not the plugin installed an
// observer.
func OutboundTransport(base http.RoundTripper) http.RoundTripper {
	if observed, ok := base.(*outboundTransport); ok {
		return observed
	}
	return &outboundTransport{base: base}
}

// OutboundBase returns the transport OutboundTransport wraps, or rt itself
// when rt is no such transport, so a caller can tune the underlying
// *http.Transport.
func OutboundBase(rt http.RoundTripper) http.RoundTripper {
	if observed, ok := rt.(*outboundTransport); ok {
		return observed.transport()
	}
	return rt
}

type outboundTransport struct {
	base http.RoundTripper
}

// transport returns the base, or http.DefaultTransport without one.
func (t *outboundTransport) transport() http.RoundTripper {
	if t.base != nil {
		return t.base
	}
	// http.DefaultTransport may be such a transport itself: resolving it
	// again would recurse, so its own base, or the process's original
	// default transport, answers instead.
	if wrapper, ok := http.DefaultTransport.(*outboundTransport); ok {
		if wrapper.base != nil {
			return wrapper.base
		}
		return originalDefaultTransport
	}
	return http.DefaultTransport
}

// originalDefaultTransport is http.DefaultTransport as the standard library set it,
// read before any package of the program could replace it.
var originalDefaultTransport = http.DefaultTransport

// RoundTrip sends req through the installed observer, or straight to the base
// transport without one.
func (t *outboundTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if holder := installedOutboundObserver.Load(); holder != nil && holder.observer != nil {
		return holder.observer.RoundTrip(req, t.transport())
	}
	return t.transport().RoundTrip(req)
}

// CloseIdleConnections closes the idle connections of the base transport.
func (t *outboundTransport) CloseIdleConnections() {
	if closer, ok := t.transport().(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

type instrumentedRequestKey struct{}

// WithInstrumentedRequest marks ctx for the request a caller sends on it
// inside a span of its own whose trace context it already wrote, such as a
// generated client's attempt: the outbound observer then adds no span and
// writes no header for that request.
func WithInstrumentedRequest(ctx context.Context) context.Context {
	return context.WithValue(ctx, instrumentedRequestKey{}, true)
}

// InstrumentedRequest reports whether ctx was marked by
// WithInstrumentedRequest.
func InstrumentedRequest(ctx context.Context) bool {
	return ctx.Value(instrumentedRequestKey{}) == true
}
