package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	perrors "go.putnami.dev/errors"
	"go.putnami.dev/logger/logtest"
	"go.putnami.dev/protocol/features/spectest"
)

// stalledBodyDeadline is how long after a connection opens its requests reach
// their deadline in the stalled-body tests. The server's own timeouts are an
// hour away, so the answer never races the write timeout: the tests assert
// what the server answers, never when.
const stalledBodyDeadline = 200 * time.Millisecond

// stalledBodyProbe is a route served through the http.Server that Start
// builds, on a loopback port, with an access log.
type stalledBodyProbe struct {
	config ServerConfig
	// connDeadline, when set, ends each connection's context after it, which
	// sets the request deadline of every request the connection carries.
	connDeadline time.Duration
	// scoped attaches a dependency container, so each request runs in a scope.
	scoped bool
	// handler serves POST /upload; nil reads the whole body with RawBody.
	handler Handler
}

// serve starts the probe and returns the route's URL and its access log.
func (probe stalledBodyProbe) serve(t *testing.T) (string, *logtest.Recorder) {
	t.Helper()
	rec := logtest.NewRecorder(t)
	plugin := NewServerPlugin(probe.config)
	plugin.Use(Logging(LoggerOptions{Logger: rec.Named("http")}))
	if probe.scoped {
		plugin.setContainerContext(startedContainer(t))
	}
	handler := probe.handler
	if handler == nil {
		handler = (&rawBodyRoute{}).handle
	}
	plugin.POST("/upload", handler)
	_, server := plugin.buildServer(plugin.Handler())
	// The header read keeps its own bound, so only the body read meets
	// ReadTimeout however late the client's headers arrive.
	server.ReadHeaderTimeout = time.Hour
	if probe.connDeadline > 0 {
		server.ConnContext = func(ctx context.Context, _ net.Conn) context.Context {
			ctx, cancel := context.WithTimeout(ctx, probe.connDeadline)
			t.Cleanup(cancel)
			return ctx
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return "http://" + listener.Addr().String() + "/upload", rec
}

// postBody sends a POST that declares 100 bytes and sends sent of them, and
// returns the status and body answered. With sent below 100, it stalls without
// closing its body.
func postBody(t *testing.T, url string, h2c bool, sent int) (int, []byte) {
	t.Helper()
	status, _, answer := postBodyHeaders(t, url, h2c, sent)
	return status, answer
}

// postBodyHeaders is postBody that also returns the answer's headers.
func postBodyHeaders(t *testing.T, url string, h2c bool, sent int) (int, http.Header, []byte) {
	t.Helper()
	transport := &http.Transport{}
	wantProto := "HTTP/1.1"
	if h2c {
		var protocols http.Protocols
		protocols.SetUnencryptedHTTP2(true)
		transport.Protocols = &protocols
		wantProto = "HTTP/2.0"
	}
	t.Cleanup(transport.CloseIdleConnections)
	body, stall := io.Pipe()
	t.Cleanup(func() { _ = stall.Close() })
	go func() {
		_, _ = stall.Write(bytes.Repeat([]byte("a"), sent))
		if sent == 100 {
			_ = stall.Close()
		}
	}()

	// The guard only turns a server that never answers into a failure instead
	// of a hung test. It also ends the body: the transport waits for its body
	// write before it returns.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	defer context.AfterFunc(ctx, func() { _ = stall.CloseWithError(ctx.Err()) })()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, body)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = 100
	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		t.Fatalf("POST got no answer: %v", err)
	}
	defer resp.Body.Close()
	if resp.Proto != wantProto {
		t.Fatalf("answered over %s, want %s", resp.Proto, wantProto)
	}
	answer, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, answer
}

// accessStatus returns the status the single access record of the probe logs.
func accessStatus(t *testing.T, rec *logtest.Recorder) any {
	t.Helper()
	lines := rec.Records("http", "[POST] /upload")
	if len(lines) != 1 {
		t.Fatalf("want 1 access record, got %d.%s", len(lines), rec.Dump())
	}
	var record struct {
		HTTP map[string]any `json:"http"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &record); err != nil {
		t.Fatal(err)
	}
	return record.HTTP["status"]
}

func assertStalledBodyAnswers408(t *testing.T, h2c bool) {
	t.Helper()
	for name, probe := range map[string]stalledBodyProbe{
		// The request deadline ends the read, long before ReadTimeout.
		"request deadline": {config: ServerConfig{ReadTimeout: time.Hour, WriteTimeout: time.Hour}, connDeadline: stalledBodyDeadline},
		// A request scope rolls its work back and still answers 408.
		"request scope": {config: ServerConfig{ReadTimeout: time.Hour, WriteTimeout: time.Hour}, connDeadline: stalledBodyDeadline, scoped: true},
		// ReadTimeout ends the read first: the deadline never extends it.
		"read timeout": {config: ServerConfig{ReadTimeout: stalledBodyDeadline, WriteTimeout: time.Hour}},
	} {
		t.Run(name, func(t *testing.T) {
			url, rec := probe.serve(t)
			status, header, answer := postBodyHeaders(t, url, h2c, 5)
			if header.Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("the 408 carries no security headers: %v", header)
			}
			var envelope perrors.HTTPErrorBody
			_ = json.Unmarshal(answer, &envelope)
			if status != http.StatusRequestTimeout || envelope.Code != string(perrors.CodeTimeout) {
				t.Fatalf("stalled body answered %d %s, want 408 with code %q", status, answer, perrors.CodeTimeout)
			}
			if logged := accessStatus(t, rec); logged != float64(http.StatusRequestTimeout) {
				t.Fatalf("access record logs status %v, want 408", logged)
			}
		})
	}
}

func TestStalledRequestBodyAnswers408OverHTTP1(t *testing.T) {
	spectest.Proves(t, "go/http-services", "stalled-request-body", "a-stalled-request-body-answers-408-over-http1")
	assertStalledBodyAnswers408(t, false)
}

func TestStalledRequestBodyAnswers408OverH2C(t *testing.T) {
	spectest.Proves(t, "go/http-services", "stalled-request-body", "a-stalled-request-body-answers-408-over-h2c")
	assertStalledBodyAnswers408(t, true)
}

// A handler that reads the start of its body, then stalls on its own work past
// the deadline, still reads the rest the client sent in time: the server's
// fault keeps its 5xx, never the client's 408.
func TestStalledHandlerPastTheDeadlineKeeps5xx(t *testing.T) {
	spectest.Proves(t, "go/http-services", "stalled-request-body", "a-stalled-handler-past-the-deadline-keeps-5xx")
	for name, h2c := range map[string]bool{"http1": false, "h2c": true} {
		t.Run(name, func(t *testing.T) {
			read := make(chan int, 1)
			url, _ := stalledBodyProbe{
				config:       ServerConfig{ReadTimeout: time.Hour, WriteTimeout: time.Hour},
				connDeadline: stalledBodyDeadline,
				handler: func(ctx *Context) *Response {
					first := make([]byte, 1)
					n, _ := io.ReadFull(ctx.Request.Body, first)
					<-ctx.Context().Done() // a dependency that never answers
					rest, _ := io.ReadAll(ctx.Request.Body)
					read <- n + len(rest)
					return ErrorResponse(ctx.Context().Err())
				},
			}.serve(t)
			status, _ := postBody(t, url, h2c, 100)
			if got := <-read; got != 100 {
				t.Fatalf("handler read %d of the 100 bytes sent in time", got)
			}
			if status < http.StatusInternalServerError {
				t.Fatalf("status = %d, want 5xx", status)
			}
		})
	}
}

// A handler that wrote its own answer to a body read that failed keeps it:
// the refusal is never written after it.
func TestHandlerThatWroteItsAnswerKeepsIt(t *testing.T) {
	spectest.Proves(t, "go/http-services", "stalled-request-body", "a-handler-that-wrote-its-answer-keeps-it")
	url, _ := stalledBodyProbe{
		config:       ServerConfig{ReadTimeout: time.Hour, WriteTimeout: time.Hour},
		connDeadline: stalledBodyDeadline,
		handler: func(ctx *Context) *Response {
			_, _ = io.ReadAll(ctx.Request.Body)
			ctx.Writer.WriteHeader(http.StatusBadRequest)
			_, _ = ctx.Writer.Write([]byte("own"))
			return nil
		},
	}.serve(t)
	status, answer := postBody(t, url, false, 5)
	if status != http.StatusBadRequest || string(answer) != "own" {
		t.Fatalf("answered %d %q, want the handler's own 400 \"own\"", status, answer)
	}
}

func TestNegativeReadTimeoutTurnsTheReadTimeoutOff(t *testing.T) {
	spectest.Proves(t, "go/http-services", "bound-opt-outs", "a-negative-read-timeout-turns-the-read-timeout-off")
	_, server := NewServerPlugin(ServerConfig{ReadTimeout: -1}).buildServer(http.NotFoundHandler())
	// net/http applies no read timeout when it is zero or negative.
	if server.ReadTimeout > 0 {
		t.Fatalf("ReadTimeout = %v, want none", server.ReadTimeout)
	}
	_, server = NewServerPlugin(ServerConfig{}).buildServer(http.NotFoundHandler())
	if server.ReadTimeout != 30*time.Second {
		t.Fatalf("unset ReadTimeout = %v, want the 30s default", server.ReadTimeout)
	}
}

func TestNegativeWriteTimeoutRemovesTheRequestDeadline(t *testing.T) {
	spectest.Proves(t, "go/http-services", "bound-opt-outs", "a-negative-write-timeout-removes-the-request-deadline")
	plugin := NewServerPlugin(ServerConfig{WriteTimeout: -1})
	hasDeadline := true
	plugin.GET("/report", func(ctx *Context) *Response {
		_, hasDeadline = ctx.Context().Deadline()
		return NoContent()
	})
	_, server := plugin.buildServer(plugin.Handler())
	if server.WriteTimeout > 0 {
		t.Fatalf("WriteTimeout = %v, want none", server.WriteTimeout)
	}
	plugin.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/report", nil))
	if hasDeadline {
		t.Fatal("a request runs under a deadline with the write timeout turned off")
	}
}

func TestNegativeMaxBodySizeTurnsTheBodyLimitOff(t *testing.T) {
	spectest.Proves(t, "go/http-services", "bound-opt-outs", "a-negative-max-body-size-turns-the-body-limit-off")
	server := NewServerPlugin(ServerConfig{MaxBodySize: -1})
	global, own := &rawBodyRoute{}, &rawBodyRoute{}
	server.POST("/global", global.handle)
	server.Route(http.MethodPost, "/own", own.handle, WithMaxBodySize(mebibyte))

	size := 2*defaultBodyLimit + 1
	assertRawBodyRead(t, postBytes(t, server, "/global", size), global, size)
	// A route's own limit still applies.
	assertRawBodyRefused(t, postBytes(t, server, "/own", mebibyte+1), own, mebibyte+1)
}

// cutWriter is a response writer whose read deadline ends the read of the body
// it serves, as a connection's does.
type cutWriter struct {
	http.ResponseWriter
	once sync.Once
	cut  chan struct{}
}

func (w *cutWriter) SetReadDeadline(time.Time) error {
	w.once.Do(func() { close(w.cut) })
	return nil
}

// stalledReader is a body whose client stalls: a read waits until the read
// deadline ends it.
type stalledReader struct{ cut <-chan struct{} }

func (r stalledReader) Read([]byte) (int, error) {
	<-r.cut
	return 0, fmt.Errorf("read: %w", os.ErrDeadlineExceeded)
}

func (stalledReader) Close() error { return nil }

// A handler that starts reading only after its deadline, from a client that
// stalls, still has its read ended before the write timeout, at lateBy, and
// answers 408.
func TestLateReadOfAStalledBodyEndsBeforeTheWriteTimeout(t *testing.T) {
	spectest.Proves(t, "go/http-services", "stalled-request-body", "a-late-read-of-a-stalled-body-ends-before-the-write-timeout")
	w := &cutWriter{cut: make(chan struct{})}
	now := time.Now()
	body := &requestBody{}
	// The deadline has passed when the read starts; lateBy is still ahead.
	body.init(w, stalledReader{cut: w.cut}, -1, now.Add(-time.Millisecond), now.Add(20*time.Millisecond))
	defer body.stop()

	done := make(chan error, 1)
	go func() {
		_, err := body.Read(make([]byte, 8))
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("late read ended with %v, want the read deadline", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("a late read of a stalled body was never ended")
	}
	if refusal := body.refusal(); refusal == nil || refusal.Status != http.StatusRequestTimeout {
		t.Fatalf("refusal = %v, want 408", refusal)
	}
}

// slowThenStalledReader answers its first read with one byte, then stalls
// until the read deadline ends it.
type slowThenStalledReader struct {
	cut   <-chan struct{}
	first atomic.Bool
}

func (r *slowThenStalledReader) Read(value []byte) (int, error) {
	if r.first.CompareAndSwap(false, true) {
		value[0] = 'a'
		return 1, nil
	}
	<-r.cut
	return 0, fmt.Errorf("read: %w", os.ErrDeadlineExceeded)
}

func (*slowThenStalledReader) Close() error { return nil }

// The cut at the deadline ends only a read that started before it: a read the
// handler starts after its deadline, counted before the deadline's timer runs,
// is left until lateBy.
func TestTheDeadlineCutSparesAReadStartedAfterIt(t *testing.T) {
	spectest.Proves(t, "go/http-services", "stalled-request-body", "the-deadline-cut-spares-a-read-started-after-it")
	w := &cutWriter{cut: make(chan struct{})}
	reader := &slowThenStalledReader{cut: w.cut}
	body := &requestBody{}
	start := time.Now()
	// readBy is ahead for the first read; lateBy is far enough that only the
	// test decides when a cut runs.
	body.init(w, reader, -1, start.Add(50*time.Millisecond), start.Add(time.Hour))
	defer body.stop()

	if n, err := body.Read(make([]byte, 1)); n != 1 || err != nil {
		t.Fatalf("first read = %d, %v; want one byte", n, err)
	}
	// Wait for the deadline to pass; the timer may or may not have run.
	time.Sleep(time.Until(body.readBy))

	done := make(chan error, 1)
	go func() {
		_, err := body.Read(make([]byte, 8))
		done <- err
	}()
	// The guard only turns a read that is never counted into a failure
	// instead of a hung test.
	guard := time.Now().Add(time.Minute)
	for counted := false; !counted; {
		body.mu.Lock()
		counted = body.late == 1
		body.mu.Unlock()
		if !counted && time.Now().After(guard) {
			t.Fatal("the read started after the deadline was never counted as late")
		}
		runtime.Gosched()
	}
	// The deadline's timer runs now, with the late read in flight.
	body.cutRead()
	select {
	case <-w.cut:
		t.Fatal("the deadline cut ended a read started after the deadline")
	default:
	}
	// The cut at lateBy still ends it.
	body.mu.Lock()
	body.lateBy = time.Now()
	body.mu.Unlock()
	body.cutRead()
	if err := <-done; !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("late read ended with %v, want the read deadline", err)
	}
}
