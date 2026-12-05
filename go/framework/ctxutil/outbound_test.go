package ctxutil

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type recordingTransport struct {
	requests  int
	closeIdle int
}

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.requests++
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok")), Request: req}, nil
}

func (r *recordingTransport) CloseIdleConnections() { r.closeIdle++ }

type countingObserver struct{ seen []string }

func (o *countingObserver) RoundTrip(req *http.Request, next http.RoundTripper) (*http.Response, error) {
	o.seen = append(o.seen, req.URL.String())
	return next.RoundTrip(req)
}

func send(t *testing.T, rt http.RoundTripper) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "https://api.example.com/items", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
}

// TestOutboundTransport_TheInstalledObserverSeesEachRequest proves a transport
// built before the observer is installed reaches it, and goes straight to its
// base once the observer is removed.
func TestOutboundTransport_TheInstalledObserverSeesEachRequest(t *testing.T) {
	base := &recordingTransport{}
	transport := OutboundTransport(base)

	send(t, transport)
	observer := &countingObserver{}
	remove := InstallOutboundObserver(observer)
	send(t, transport)
	remove()
	send(t, transport)

	if base.requests != 3 {
		t.Errorf("base requests = %d, want 3", base.requests)
	}
	if len(observer.seen) != 1 || observer.seen[0] != "https://api.example.com/items" {
		t.Errorf("observed = %v, want the one request sent while installed", observer.seen)
	}
}

// TestOutboundTransport_ARemovalRestoresThePreviousObserver proves a stale
// removal never removes a newer installation.
func TestOutboundTransport_ARemovalRestoresThePreviousObserver(t *testing.T) {
	transport := OutboundTransport(&recordingTransport{})
	first, second := &countingObserver{}, &countingObserver{}
	removeFirst := InstallOutboundObserver(first)
	removeSecond := InstallOutboundObserver(second)
	removeFirst()
	send(t, transport)
	removeSecond()
	send(t, transport)
	if len(second.seen) != 1 || len(first.seen) != 1 {
		t.Errorf("first saw %d, second saw %d, want 1 each", len(first.seen), len(second.seen))
	}
	removeFirst()
	send(t, transport)
	if len(first.seen) != 1 {
		t.Errorf("first saw %d after its removal, want 1", len(first.seen))
	}
}

// TestOutboundTransport_WrapsOnceAndReleasesItsBase proves the wrapper is
// idempotent, defaults to http.DefaultTransport, exposes its base and forwards
// CloseIdleConnections.
func TestOutboundTransport_WrapsOnceAndReleasesItsBase(t *testing.T) {
	base := &recordingTransport{}
	transport := OutboundTransport(base)
	if OutboundTransport(transport) != transport {
		t.Error("wrapping an outbound transport again made a new one")
	}
	if OutboundBase(transport) != base {
		t.Error("OutboundBase did not return the base transport")
	}
	if OutboundBase(base) != base {
		t.Error("OutboundBase of a plain transport is not the transport itself")
	}
	if OutboundBase(OutboundTransport(nil)) != http.DefaultTransport {
		t.Error("a nil base is not http.DefaultTransport")
	}
	client := &http.Client{Transport: transport}
	client.CloseIdleConnections()
	if base.closeIdle != 1 {
		t.Errorf("CloseIdleConnections reached the base %d times, want 1", base.closeIdle)
	}
	// A base without CloseIdleConnections is left alone.
	(&http.Client{Transport: OutboundTransport(roundTripFunc(base.RoundTrip))}).CloseIdleConnections()
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// TestOutboundTransport_AnInstrumentedRequestIsMarked proves the mark a
// caller sets is read back, and an unmarked context reads as unmarked.
func TestOutboundTransport_AnInstrumentedRequestIsMarked(t *testing.T) {
	if InstrumentedRequest(context.Background()) {
		t.Error("an unmarked context reads as instrumented")
	}
	if !InstrumentedRequest(WithInstrumentedRequest(context.Background())) {
		t.Error("a marked context reads as not instrumented")
	}
}

// TestOutboundTransport_ADefaultTransportReplacedByTheWrapperDoesNotRecurse
// proves a program that installs the wrapper as http.DefaultTransport still
// reaches a real transport.
func TestOutboundTransport_ADefaultTransportReplacedByTheWrapperDoesNotRecurse(t *testing.T) {
	saved := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = saved })
	http.DefaultTransport = OutboundTransport(nil)
	if got := OutboundBase(OutboundTransport(nil)); got != originalDefaultTransport {
		t.Errorf("base = %T, want the original default transport", got)
	}
	base := &recordingTransport{}
	http.DefaultTransport = OutboundTransport(base)
	send(t, OutboundTransport(nil))
	if base.requests != 1 {
		t.Errorf("base requests = %d, want 1", base.requests)
	}
}
