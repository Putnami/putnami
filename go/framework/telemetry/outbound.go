package telemetry

import (
	"context"
	stderrors "errors"
	"io"
	"net"
	"net/http"
	"sync"
	"syscall"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"go.putnami.dev/ctxutil"
	otlp "go.putnami.dev/protocol/telemetry"
)

// outboundInstrumentation names the tracer of the outbound HTTP, storage and
// publish spans.
const outboundInstrumentation = "go.putnami.dev/telemetry"

// outboundPropagator writes the span context of an outbound request by the
// proxy-safe trace context rule, whatever propagator the process installed.
var outboundPropagator = propagation.NewCompositeTextMapPropagator(ProxySafeTraceContext{}, propagation.Baggage{})

// Transport returns base, or http.DefaultTransport as it is at each request
// when base is nil, made to trace each
// request it sends by the telemetry protocol's outbound HTTP convention. Wrap
// the clients the application builds itself, such as a GitHub or third-party
// API client, in one line:
//
//	github := &http.Client{Transport: telemetry.Transport(nil)}
//
// A request inside a sampled span is a client span, child of that span and
// recorded by its tracer provider, named "<method> <host>", with url.full
// stripped of its query string and credentials. The request carries the
// span's context in traceparent and x-putnami-traceparent. A request outside a
// span records nothing; in a trace that is not sampled it records nothing and
// carries the trace context, so the server follows the decision.
//
// The clients the framework builds already trace once the plugin is
// configured; a transport wrapped twice records one span.
func Transport(base http.RoundTripper) http.RoundTripper {
	if traced, ok := base.(*tracingTransport); ok {
		return traced
	}
	return &tracingTransport{base: base}
}

type tracingTransport struct {
	base http.RoundTripper
}

// RoundTrip sends req through the base transport inside its client span.
func (t *tracingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return roundTripTraced(req, t.transport())
}

// transport returns the base, or http.DefaultTransport without one.
func (t *tracingTransport) transport() http.RoundTripper {
	if t.base != nil {
		return t.base
	}
	// http.DefaultTransport may be such a transport itself: resolving it
	// again would recurse, so its own base, or the process's original
	// default transport, answers instead.
	if wrapper, ok := http.DefaultTransport.(*tracingTransport); ok {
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

// CloseIdleConnections closes the idle connections of the base transport.
func (t *tracingTransport) CloseIdleConnections() {
	if closer, ok := t.transport().(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

// outboundObserver traces the requests of the clients the framework builds;
// the plugin installs it with ctxutil.InstallOutboundObserver.
type outboundObserver struct{}

func (outboundObserver) RoundTrip(req *http.Request, next http.RoundTripper) (*http.Response, error) {
	return roundTripTraced(req, next)
}

// requestSpanKey marks, in a context, the span that stands for the HTTP
// request sent on it: an outbound span, or a publish span.
type requestSpanKey struct{}

// withRequestSpan marks span as the one that stands for the request sent on
// ctx, so a transport beneath it adds no span of its own.
func withRequestSpan(ctx context.Context, span trace.Span) context.Context {
	return context.WithValue(ctx, requestSpanKey{}, span.SpanContext())
}

// standsForRequest reports whether the span active on ctx already stands for
// the request sent on it.
func standsForRequest(ctx context.Context) bool {
	marked, ok := ctx.Value(requestSpanKey{}).(trace.SpanContext)
	return ok && marked.IsValid() && marked.Equal(trace.SpanContextFromContext(ctx))
}

// sampledParent returns the span active on ctx when a sub-resource span may be
// recorded beneath it: a sampled span this process records.
func sampledParent(ctx context.Context) (trace.Span, bool) {
	parent := trace.SpanFromContext(ctx)
	if !parent.SpanContext().IsSampled() || !parent.IsRecording() {
		return nil, false
	}
	return parent, true
}

func roundTripTraced(req *http.Request, next http.RoundTripper) (*http.Response, error) {
	ctx := req.Context()
	if standsForRequest(ctx) || ctxutil.InstrumentedRequest(ctx) {
		return next.RoundTrip(req)
	}
	parent, ok := sampledParent(ctx)
	if !ok {
		if trace.SpanContextFromContext(ctx).IsValid() {
			req = req.Clone(ctx)
			outboundPropagator.Inject(ctx, propagation.HeaderCarrier(req.Header))
		}
		return next.RoundTrip(req)
	}

	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	// Go holds only the parsed URL: its serialization is the input, as the
	// convention says for such a runtime.
	request := otlp.HTTPClientRequest{Method: method, URL: req.URL.String()}
	shape := otlp.HTTPClientSpan(request)
	ctx, span := parent.TracerProvider().Tracer(outboundInstrumentation).Start(ctx, shape.Name,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(shapeAttributes(shape)...),
	)
	ctx = withRequestSpan(ctx, span)
	out := req.Clone(ctx)
	outboundPropagator.Inject(ctx, propagation.HeaderCarrier(out.Header))

	resp, err := next.RoundTrip(out)
	if err != nil {
		request.ErrorType = transportErrorType(ctx, err)
		endShapedSpan(span, otlp.HTTPClientSpan(request))
		return resp, err
	}
	request.StatusCode = resp.StatusCode
	if resp.Body == nil || resp.Body == http.NoBody || method == http.MethodHead || resp.StatusCode == http.StatusSwitchingProtocols {
		endShapedSpan(span, otlp.HTTPClientSpan(request))
		return resp, nil
	}
	resp.Body = &tracedBody{ReadCloser: resp.Body, ctx: ctx, span: span, request: request}
	return resp, nil
}

// tracedBody ends the span of its request once the body is read to its end,
// fails or is closed; a failed read records the transport failure.
type tracedBody struct {
	io.ReadCloser
	ctx     context.Context
	span    trace.Span
	request otlp.HTTPClientRequest
	once    sync.Once
}

func (b *tracedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	switch {
	case err == io.EOF:
		b.end("")
	case err != nil:
		b.end(transportErrorType(b.ctx, err))
	}
	return n, err
}

func (b *tracedBody) Close() error {
	err := b.ReadCloser.Close()
	b.end("")
	return err
}

func (b *tracedBody) end(errorType string) {
	b.once.Do(func() {
		request := b.request
		request.ErrorType = errorType
		endShapedSpan(b.span, otlp.HTTPClientSpan(request))
	})
}

// transportErrorType returns the error.type of a failure that has no status
// of its own: one of otlp.TransportErrorTypes.
func transportErrorType(ctx context.Context, err error) string {
	if ctx != nil {
		switch {
		case stderrors.Is(ctx.Err(), context.Canceled):
			return "canceled"
		case stderrors.Is(ctx.Err(), context.DeadlineExceeded):
			return "timeout"
		}
	}
	var netErr net.Error
	var opErr *net.OpError
	var dnsErr *net.DNSError
	switch {
	case stderrors.Is(err, context.Canceled):
		return "canceled"
	case stderrors.Is(err, context.DeadlineExceeded), stderrors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	case stderrors.As(err, &opErr), stderrors.As(err, &dnsErr),
		stderrors.Is(err, syscall.ECONNREFUSED), stderrors.Is(err, syscall.ECONNRESET),
		stderrors.Is(err, syscall.EPIPE), stderrors.Is(err, io.ErrUnexpectedEOF):
		return "connection"
	}
	return otlp.ErrorTypeOther
}

// shapeAttributes returns the attributes of a convention span shape.
func shapeAttributes(shape otlp.SpanShape) []attribute.KeyValue {
	attrs := make([]attribute.KeyValue, 0, len(shape.Attributes))
	for key, value := range shape.Attributes {
		switch v := value.(type) {
		case string:
			attrs = append(attrs, attribute.String(key, v))
		case int64:
			attrs = append(attrs, attribute.Int64(key, v))
		}
	}
	return attrs
}

// endShapedSpan sets the final attributes and status of a convention span
// shape on span and ends it. A success leaves the status unset, as the
// convention says.
func endShapedSpan(span trace.Span, shape otlp.SpanShape) {
	span.SetAttributes(shapeAttributes(shape)...)
	if shape.Status != nil && shape.Status.Code == otlp.StatusError {
		span.SetStatus(codes.Error, shape.Status.Message)
	}
	span.End()
}
