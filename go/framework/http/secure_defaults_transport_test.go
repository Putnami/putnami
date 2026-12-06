package http

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// secureDefaultsMeasured holds the allocations per request the secure
// defaults add, client and server together, through each real transport, for
// a JSON answer and an HTML page.
var secureDefaultsMeasured = map[string]float64{
	"http1-plain /tasks": 4, "http1-plain /page": 13,
	"http1-tls /tasks": 6, "http1-tls /page": 20,
	"http2-tls /tasks": 7, "http2-tls /page": 27,
	"h2c /tasks": 6, "h2c /page": 21,
}

// TestSecureDefaultsAllocationsThroughRealTransports measures what the secure
// defaults add to a request through a real HTTP/1.1, HTTP/2 and h2c server,
// against the same server with both turned off: net/http copies every
// response header, so each one costs on the wire. It runs only with
// PUTNAMI_HTTP_MEASURE=1, since the figures depend on the Go toolchain, and
// fails when one moves from the figures secureDefaultsMeasured holds, naming
// them all.
func TestSecureDefaultsAllocationsThroughRealTransports(t *testing.T) {
	if os.Getenv("PUTNAMI_HTTP_MEASURE") != "1" {
		t.Skip("set PUTNAMI_HTTP_MEASURE=1 to measure the secure defaults through real transports")
	}
	plugin := func(config ServerConfig) http.Handler {
		p := NewServerPlugin(config)
		p.Use(RequestID())
		resp := JSON(map[string]string{"ok": "yes"})
		p.GET("/tasks", func(*Context) *Response { return resp })
		p.GET("/page", func(*Context) *Response { return Bytes(200, "text/html", []byte("<p>x</p>")) })
		return p.Handler()
	}
	off := ServerConfig{OriginGuard: OriginGuardOptions{Disabled: true}, SecurityHeaders: SecurityHeadersOptions{Disabled: true}}
	type transport struct {
		name  string
		start func(h http.Handler) (string, *http.Client, func())
	}
	transports := []transport{
		{"http1-plain", func(h http.Handler) (string, *http.Client, func()) {
			ts := httptest.NewServer(h)
			return ts.URL, ts.Client(), ts.Close
		}},
		{"http1-tls", func(h http.Handler) (string, *http.Client, func()) {
			ts := httptest.NewTLSServer(h)
			return ts.URL, ts.Client(), ts.Close
		}},
		{"http2-tls", func(h http.Handler) (string, *http.Client, func()) {
			ts := httptest.NewUnstartedServer(h)
			ts.EnableHTTP2 = true
			ts.StartTLS()
			return ts.URL, ts.Client(), ts.Close
		}},
		{"h2c", func(h http.Handler) (string, *http.Client, func()) {
			var protos http.Protocols
			protos.SetHTTP1(true)
			protos.SetUnencryptedHTTP2(true)
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			srv := &http.Server{Handler: h, Protocols: &protos}
			go func() { _ = srv.Serve(ln) }()
			var cp http.Protocols
			cp.SetUnencryptedHTTP2(true)
			c := &http.Client{Transport: &http.Transport{Protocols: &cp}}
			return "http://" + ln.Addr().String(), c, func() { _ = srv.Close() }
		}},
	}
	out, moved := "", false
	for _, tr := range transports {
		for _, path := range []string{"/tasks", "/page"} {
			measure := func(config ServerConfig) float64 {
				url, client, stop := tr.start(plugin(config))
				defer stop()
				get := func() {
					resp, err := client.Get(url + path)
					if err != nil {
						t.Fatal(err)
					}
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
				}
				for range 50 {
					get()
				}
				return testing.AllocsPerRun(2000, get)
			}
			var on, base float64
			for range 3 {
				on += measure(ServerConfig{})
				base += measure(off)
			}
			key := tr.name + " " + path
			delta := (on - base) / 3
			out += fmt.Sprintf("%s: defaults %.1f, off %.1f, delta %.1f; ", key, on/3, base/3, delta)
			if delta != secureDefaultsMeasured[key] {
				moved = true
			}
		}
	}
	if moved {
		t.Errorf("the measured allocations moved from secureDefaultsMeasured: %s", out)
	}
}
