package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"go.putnami.dev/logger/logtest"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/protocol/telemetry"
)

// traceFixture is the trace section of the telemetry/request-logs fixture.
type traceFixture struct {
	Header string `json:"header"`
	Fields struct {
		TraceID   string `json:"traceId"`
		SpanID    string `json:"spanId"`
		RequestID string `json:"requestId"`
	} `json:"fields"`
	MaxRequestIDBytes int `json:"maxRequestIdBytes"`
	IdentityCases     []struct {
		Name    string            `json:"name"`
		Headers map[string]string `json:"headers"`
		Source  string            `json:"source"`
		TraceID string            `json:"traceId"`
	} `json:"identityCases"`
}

func readTraceFixture(t *testing.T) traceFixture {
	t.Helper()
	data, err := os.ReadFile(requestLogsFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Trace traceFixture `json:"trace"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Trace.IdentityCases) == 0 {
		t.Fatal("the fixture holds no identity case")
	}
	return fixture.Trace
}

// responseIDs returns the trace id and span id of a response's traceresponse
// header, and fails when it is not a valid unsampled value.
func responseIDs(t *testing.T, header http.Header) (string, string) {
	t.Helper()
	value := header.Get(telemetry.HeaderTraceResponse)
	parsed, ok := telemetry.ParseTraceparent(value)
	if !ok || parsed.TraceFlags != "00" {
		t.Fatalf("traceresponse = %q, want 00-<trace id>-<span id>-00", value)
	}
	return parsed.TraceID, parsed.SpanID
}

// idsServer answers /ok, /fail with an error, /panic with a panic, and
// /log, which writes an application record, through Recovery and Logging
// into rec.
func idsServer(rec *logtest.Recorder, middlewares ...Middleware) *ServerPlugin {
	server := NewServerPlugin(ServerConfig{})
	server.Use(Recovery())
	server.Use(Logging(LoggerOptions{Logger: rec.Named("http")}))
	for _, mw := range middlewares {
		server.Use(mw)
	}
	server.GET("/ok", func(*Context) *Response { return JSON("ok") })
	server.POST("/ok", func(*Context) *Response { return JSON("ok") })
	server.GET("/fail", func(*Context) *Response { return InternalError(errors.New("broken").Error()) })
	server.GET("/panic", func(*Context) *Response { panic("broken") })
	server.GET("/log", func(ctx *Context) *Response {
		rec.Named("app").InfoCtx(ctx.Context(), "handled")
		return JSON("ok")
	})
	return server
}

func serve(server *ServerPlugin, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	return w
}

func TestTheGoServerTakesTheFixtureRequestIDs(t *testing.T) {
	spectest.Proves(t, "telemetry/request-logs", "request-trace-identity", "the-go-server-takes-the-fixture-request-ids")
	server := idsServer(logtest.NewRecorder(t))
	for _, c := range readTraceFixture(t).IdentityCases {
		t.Run(c.Name, func(t *testing.T) {
			traceID, spanID := responseIDs(t, serve(server, http.MethodGet, "/ok", c.Headers).Header())
			if c.Source != telemetry.TraceSourceNew && traceID != c.TraceID {
				t.Errorf("trace id = %s, want %s", traceID, c.TraceID)
			}
			if c.Source == telemetry.TraceSourceNew {
				for _, value := range c.Headers {
					if strings.Contains(strings.ToLower(value), traceID) {
						t.Errorf("trace id %s comes from a header, want a new one", traceID)
					}
				}
			}
			for _, value := range c.Headers {
				if strings.Contains(value, spanID) {
					t.Errorf("span id %s comes from a header, want a new one", spanID)
				}
			}
			again, againSpan := responseIDs(t, serve(server, http.MethodGet, "/ok", c.Headers).Header())
			if againSpan == spanID || (c.Source == telemetry.TraceSourceNew && again == traceID) {
				t.Errorf("a second request reused ids %s %s", again, againSpan)
			}
		})
	}
}

func TestEveryResponseCarriesTheRequestIDs(t *testing.T) {
	spectest.Proves(t, "go/http-services", "request-trace-identity", "every-response-carries-the-request-ids")
	rec := logtest.NewRecorder(t)
	server := idsServer(rec)
	for _, c := range []struct {
		name, method, path string
		status             int
	}{
		{"a routed request", http.MethodGet, "/ok", http.StatusOK},
		{"an unknown path", http.MethodGet, "/missing", http.StatusNotFound},
		{"a method the path refuses", http.MethodDelete, "/ok", http.StatusMethodNotAllowed},
		{"a handler error", http.MethodGet, "/fail", http.StatusInternalServerError},
		{"a handler panic", http.MethodGet, "/panic", http.StatusInternalServerError},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := serve(server, c.method, c.path, nil)
			if w.Code != c.status {
				t.Fatalf("status = %d, want %d", w.Code, c.status)
			}
			traceID, spanID := responseIDs(t, w.Header())
			if body := w.Body.String(); strings.Contains(body, traceID) || strings.Contains(body, spanID) {
				t.Errorf("body %q carries the ids", body)
			}
		})
	}
}

func TestRecordsCarryTheRequestIDs(t *testing.T) {
	spectest.Proves(t, "go/http-services", "request-trace-identity", "records-carry-the-request-ids")
	fields := readTraceFixture(t).Fields
	rec := logtest.NewRecorder(t)
	server := idsServer(rec)
	traceID, spanID := responseIDs(t, serve(server, http.MethodGet, "/log", nil).Header())
	for _, line := range append(rec.Records("app", "handled"), rec.Records("http", "[GET] /log")...) {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record[fields.TraceID] != traceID || record[fields.SpanID] != spanID || record["traceId"] != traceID {
			t.Errorf("record %s, want %s %s and traceId %s", line, fields.TraceID, fields.SpanID, traceID)
		}
		if _, ok := record[fields.RequestID]; ok {
			t.Errorf("record %s carries %s without a RequestID middleware", line, fields.RequestID)
		}
	}
	if n := len(rec.Lines()); n != 2 {
		t.Fatalf("want the application and the access record, got %d.%s", n, rec.Dump())
	}
}

func TestTheGoLoggerWritesTheFixtureRequestFields(t *testing.T) {
	spectest.Proves(t, "telemetry/request-logs", "request-log-fields", "the-go-logger-writes-the-fixture-request-fields")
	fixture := readTraceFixture(t)
	rec := logtest.NewRecorder(t)
	server := idsServer(rec, RequestID())
	incoming := strings.Repeat("r", fixture.MaxRequestIDBytes)
	traceID, spanID := responseIDs(t, serve(server, http.MethodGet, "/log", map[string]string{requestIDHeader: incoming}).Header())
	lines := rec.Records("app", "handled")
	if len(lines) != 1 {
		t.Fatalf("want 1 application record, got %d.%s", len(lines), rec.Dump())
	}
	var record map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &record); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{fixture.Fields.TraceID: traceID, fixture.Fields.SpanID: spanID, fixture.Fields.RequestID: incoming, "traceId": traceID}
	for key, value := range want {
		if record[key] != value {
			t.Errorf("%s = %v, want %s", key, record[key], value)
		}
	}
}

func TestAServerWithItsRequestIDsOffWritesNone(t *testing.T) {
	spectest.Proves(t, "go/http-services", "request-trace-identity", "a-server-with-its-request-ids-off-writes-none")
	server := NewServerPlugin(ServerConfig{TraceResponse: TraceResponseOptions{Disabled: true}})
	server.Use(Recovery())
	server.GET("/ok", func(*Context) *Response { return JSON("ok") })
	server.GET("/fail", func(*Context) *Response { return InternalError("broken") })
	for _, c := range []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/ok", http.StatusOK},
		{http.MethodGet, "/fail", http.StatusInternalServerError},
		{http.MethodGet, "/missing", http.StatusNotFound},
		{http.MethodDelete, "/ok", http.StatusMethodNotAllowed},
	} {
		w := serve(server, c.method, c.path, map[string]string{"traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"})
		if w.Code != c.status {
			t.Errorf("%s %s = %d, want %d", c.method, c.path, w.Code, c.status)
		}
		if got := w.Header().Values(traceResponseHeader); len(got) != 0 {
			t.Errorf("%s %s traceresponse = %q, want none", c.method, c.path, got)
		}
	}
}

func TestTheLegacyHeaderEchoesTheIncomingValue(t *testing.T) {
	spectest.Proves(t, "go/http-services", "request-trace-identity", "the-legacy-header-echoes-the-incoming-value")
	fixture := readTraceFixture(t)
	traceparent := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	tooLong := strings.Repeat("r", fixture.MaxRequestIDBytes+1)
	for _, c := range []struct {
		name, incoming, echo, requestID string
	}{
		{"an incoming value is echoed and logged", "client-id", "client-id", "client-id"},
		{"no incoming value echoes the trace id", "", "4bf92f3577b34da6a3ce929d0e0e4736", ""},
		{"an incoming trace id is not logged again", "4bf92f3577b34da6a3ce929d0e0e4736", "4bf92f3577b34da6a3ce929d0e0e4736", ""},
		{"a value past the bound is echoed, not logged", tooLong, tooLong, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := logtest.NewRecorder(t)
			server := idsServer(rec, RequestID())
			headers := map[string]string{"traceparent": traceparent}
			if c.incoming != "" {
				headers[requestIDHeader] = c.incoming
			}
			w := serve(server, http.MethodGet, "/log", headers)
			if got := w.Header().Get(requestIDHeader); got != c.echo {
				t.Errorf("X-Request-Id = %q, want %q", got, c.echo)
			}
			traceID, _ := responseIDs(t, w.Header())
			for _, line := range append(rec.Records("app", "handled"), rec.Records("http", "[GET] /log")...) {
				var record map[string]any
				if err := json.Unmarshal([]byte(line), &record); err != nil {
					t.Fatal(err)
				}
				if record["traceId"] != traceID {
					t.Errorf("traceId = %v, want the trace id %s", record["traceId"], traceID)
				}
				got, _ := record[fixture.Fields.RequestID].(string)
				if got != c.requestID {
					t.Errorf("%s = %q, want %q", fixture.Fields.RequestID, got, c.requestID)
				}
			}
		})
	}
}
