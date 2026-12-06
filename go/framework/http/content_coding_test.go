package http

import (
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

func TestNegotiateContentEncodingAnswersGzipOnlyToAHeaderThatAcceptsIt(t *testing.T) {
	spectest.Proves(t, "go/http-services", "response-encoding", "a-coding-weighted-zero-is-refused")
	cases := []struct {
		header string
		want   string
	}{
		{"", ""},
		{"identity", ""},
		{"gzip", "gzip"},
		{"gzip;q=0", ""},
		{"br, gzip", "gzip"},
		{"br", ""},
		{"GZIP", "gzip"},
		{"x-gzip", "gzip"},
		{"*", "gzip"},
		{"*;q=0", ""},
		{"gzip;q=0, *", ""},
		{"br;q=1, gzip;q=0.000", ""},
		{"gzip; q=0.5", "gzip"},
		{"gzip;Q=1.000", "gzip"},
		{"gzip;q=0.5, identity", ""},
		{"gzip, identity;q=0.5", "gzip"},
		{"gzip;q=2", ""},
		{"gzip;q=abc", ""},
		{"gzip, gzip;q=0", "gzip"},
	}
	for _, c := range cases {
		if got := NegotiateContentEncoding(c.header, "gzip"); got != c.want {
			t.Errorf("NegotiateContentEncoding(%q) = %q, want %q", c.header, got, c.want)
		}
	}
}

func TestNegotiateContentEncodingChoosesTheHighestQualityThenTheFirstOffered(t *testing.T) {
	spectest.Proves(t, "go/http-services", "response-encoding", "a-coding-weighted-zero-is-refused")
	cases := []struct {
		header string
		want   string
	}{
		{"gzip, deflate", "gzip"},
		{"deflate, gzip", "gzip"},
		{"gzip;q=0.5, deflate", "deflate"},
		{"gzip;q=0, deflate", "deflate"},
		{"gzip;q=0, deflate;q=0", ""},
	}
	for _, c := range cases {
		if got := NegotiateContentEncoding(c.header, "gzip", "deflate"); got != c.want {
			t.Errorf("NegotiateContentEncoding(%q) = %q, want %q", c.header, got, c.want)
		}
	}
}

func TestCompressionGzipsOnlyForARequestThatAcceptsGzip(t *testing.T) {
	spectest.Proves(t, "go/http-services", "response-encoding", "a-large-body-is-gzipped-only-for-a-request-that-accepts-gzip")
	data := strings.Repeat("hello world ", 200)
	handler := Chain(Compression(CompressionOptions{Threshold: 100}))(func(*Context) *Response {
		resp := Text(data)
		resp.Header().Set("Vary", "Cookie")
		return resp
	})
	cases := []struct {
		lines   []string
		gzipped bool
	}{
		{nil, false},
		{[]string{"identity"}, false},
		{[]string{"gzip"}, true},
		{[]string{"gzip;q=0"}, false},
		{[]string{"br, gzip"}, true},
		{[]string{"br", "gzip"}, true},
	}
	for _, c := range cases {
		req := httptest.NewRequest("GET", "/", nil)
		for _, line := range c.lines {
			req.Header.Add("Accept-Encoding", line)
		}
		w := httptest.NewRecorder()
		if err := handler(NewContext(w, req)).WriteTo(w); err != nil {
			t.Fatal(err)
		}
		encoding := w.Header().Get("Content-Encoding")
		if c.gzipped && encoding != "gzip" {
			t.Errorf("Accept-Encoding %q: Content-Encoding = %q, want gzip", c.lines, encoding)
		}
		if !c.gzipped && (encoding != "" || w.Body.String() != data) {
			t.Errorf("Accept-Encoding %q: Content-Encoding = %q, want the plain body", c.lines, encoding)
		}
		// Both answers vary by Accept-Encoding, and keep the field the handler named.
		if vary := w.Header().Values("Vary"); strings.Join(vary, ", ") != "Cookie, Accept-Encoding" {
			t.Errorf("Accept-Encoding %q: Vary = %q, want Cookie and Accept-Encoding", c.lines, vary)
		}
	}
}

func TestAddVaryKeepsTheFieldsAlreadyNamed(t *testing.T) {
	spectest.Proves(t, "go/http-services", "response-encoding", "a-large-body-is-gzipped-only-for-a-request-that-accepts-gzip")
	cases := []struct {
		existing []string
		want     string
	}{
		{nil, "Accept-Encoding"},
		{[]string{"Origin"}, "Origin, Accept-Encoding"},
		{[]string{"origin, accept-encoding"}, "origin, accept-encoding"},
		{[]string{"*"}, "*"},
	}
	for _, c := range cases {
		header := stdhttp.Header{}
		for _, line := range c.existing {
			header.Add("Vary", line)
		}
		addVary(header, "Accept-Encoding")
		if got := strings.Join(header.Values("Vary"), ", "); got != c.want {
			t.Errorf("addVary on %q = %q, want %q", c.existing, got, c.want)
		}
	}
}
