package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var sinkResponse *Response

// TestJSONAllocatesOneObject pins that a JSON response is one object: it holds
// no header map until a caller asks for one.
func TestJSONAllocatesOneObject(t *testing.T) {
	data := any("ok")
	if got := testing.AllocsPerRun(100, func() { sinkResponse = JSON(data) }); got != 1 {
		t.Errorf("JSON allocates %v objects, want 1", got)
	}
}

// TestHeaderHoldsTheConstructorsContentType pins that the header map a
// constructor's response returns carries its Content-Type, and that the map
// is what the response writes once it exists.
func TestHeaderHoldsTheConstructorsContentType(t *testing.T) {
	for name, c := range map[string]struct {
		resp *Response
		want string
	}{
		"JSON":       {JSON("ok"), "application/json"},
		"JSONStatus": {JSONStatus(http.StatusCreated, "ok"), "application/json"},
		"JSONBytes":  {JSONBytes([]byte(`"ok"`)), "application/json"},
		"Text":       {Text("ok"), "text/plain; charset=utf-8"},
		"Bytes":      {Bytes(http.StatusOK, "image/png", []byte{1}), "image/png"},
		"Stream":     {Stream(http.StatusOK, "text/csv", nil), "text/csv"},
	} {
		if got := c.resp.Header()["Content-Type"]; len(got) != 1 || got[0] != c.want {
			t.Errorf("%s: Header() Content-Type = %q, want [%q]", name, got, c.want)
		}
	}

	replaced := JSON("ok")
	replaced.Header().Set("Content-Type", "application/vnd.api+json")
	removed := JSON("ok")
	removed.Header().Del("Content-Type")
	for name, c := range map[string]struct {
		resp *Response
		want []string
	}{
		"replaced": {replaced, []string{"application/vnd.api+json"}},
		"removed":  {removed, nil},
	} {
		w := httptest.NewRecorder()
		if err := c.resp.WriteTo(w); err != nil {
			t.Fatalf("%s: WriteTo: %v", name, err)
		}
		if got := w.Header()["Content-Type"]; len(got) != len(c.want) || (len(got) > 0 && got[0] != c.want[0]) {
			t.Errorf("%s: written Content-Type = %q, want %q", name, got, c.want)
		}
	}
}

// TestJSONWritesItsContentTypeWithoutAHeaderMap pins that writing a JSON
// response nobody asked the header map of allocates none, and that a header w
// holds before keeps its values ahead of the response's.
func TestJSONWritesItsContentTypeWithoutAHeaderMap(t *testing.T) {
	resp := JSON("ok")
	w := httptest.NewRecorder()
	if err := resp.WriteTo(w); err != nil {
		t.Fatal(err)
	}
	if resp.header != nil {
		t.Error("writing the response allocated its header map")
	}
	if got := w.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}

	set := httptest.NewRecorder()
	set.Header().Set("Content-Type", "text/html")
	if err := JSON("ok").WriteTo(set); err != nil {
		t.Fatal(err)
	}
	if got := set.Header()["Content-Type"]; len(got) != 2 || got[0] != "text/html" || got[1] != "application/json" {
		t.Errorf("Content-Type = %q, want the writer's value then the response's", got)
	}
}

// TestAWriteThroughAHeaderMapReachesNoOtherResponse pins that each response
// holds its own Content-Type: a write by index through the writer's header map,
// or through a response's own map, changes no other response.
func TestAWriteThroughAHeaderMapReachesNoOtherResponse(t *testing.T) {
	w := httptest.NewRecorder()
	if err := JSON("ok").WriteTo(w); err != nil {
		t.Fatal(err)
	}
	w.Header()["Content-Type"][0] = "text/html"

	resp := JSON("ok")
	resp.Header()["Content-Type"][0] = "text/csv"

	next := httptest.NewRecorder()
	if err := JSON("ok").WriteTo(next); err != nil {
		t.Fatal(err)
	}
	if got := next.Header()["Content-Type"]; len(got) != 1 || got[0] != "application/json" {
		t.Errorf("a later JSON response writes Content-Type %q, want [application/json]", got)
	}
	if got := Text("ok").Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("a later text response carries Content-Type %q", got)
	}
}

// TestWithStatusCopiesTheHeaders pins that WithStatus returns a copy whose
// headers are its own, whether or not the original's map exists yet.
func TestWithStatusCopiesTheHeaders(t *testing.T) {
	original := JSON("ok")
	original.Header().Set("X-Custom", "before")
	copied := original.WithStatus(http.StatusCreated)
	copied.Header().Set("X-Custom", "after")
	if got := original.Header().Get("X-Custom"); got != "before" {
		t.Errorf("the original's X-Custom = %q, want before", got)
	}

	lazy := JSON("ok")
	lazyCopy := lazy.WithStatus(http.StatusCreated)
	lazyCopy.Header().Set("Content-Type", "application/vnd.api+json")
	if got := lazy.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("the original's Content-Type = %q, want application/json", got)
	}
}

// TestCompressedResponseKeepsOneContentType pins that a compressed response
// carries the Content-Type of the response it compresses, once.
func TestCompressedResponseKeepsOneContentType(t *testing.T) {
	handler := Chain(Compression(CompressionOptions{Threshold: 10}))(func(*Context) *Response {
		return JSON(strings.Repeat("compressible ", 50))
	})
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	if err := handler(NewContext(w, req)).WriteTo(w); err != nil {
		t.Fatal(err)
	}
	if got := w.Header()["Content-Type"]; len(got) != 1 || got[0] != "application/json" {
		t.Errorf("Content-Type = %q, want [application/json]", got)
	}
	if got := w.Header().Get("Content-Encoding"); got != "gzip" {
		t.Errorf("Content-Encoding = %q, want gzip", got)
	}
}

// TestWithHeaderCopiesTheHeaders pins that WithHeader returns a copy with its
// own header map, the Content-Type included, and leaves the original as it was.
func TestWithHeaderCopiesTheHeaders(t *testing.T) {
	original := JSON("ok")
	copied := original.WithHeader("X-Custom", "value")

	if got := copied.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("the copy's Content-Type = %q, want application/json", got)
	}
	if got := copied.Header().Get("X-Custom"); got != "value" {
		t.Errorf("the copy's X-Custom = %q, want value", got)
	}
	if original.header != nil {
		t.Error("WithHeader allocated the original's header map")
	}
	if got := original.Header().Get("X-Custom"); got != "" {
		t.Errorf("the original's X-Custom = %q, want none", got)
	}
}
