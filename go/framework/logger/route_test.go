package logger

import (
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// countingSink records its entries and counts its flushes and closes.
type countingSink struct {
	MemorySink
	flushes, closes int
}

func (s *countingSink) Flush() error { s.flushes++; return nil }
func (s *countingSink) Close() error { s.closes++; return nil }

// withStdout swaps the default logger's stdout output for a memory sink for
// the duration of the test.
func withStdout(t *testing.T) *MemorySink {
	t.Helper()
	Default()
	stdout := NewMemorySink()
	defaultRoute.mu.Lock()
	previous := defaultRoute.base
	defaultRoute.base = []Sink{stdout}
	defaultRoute.mu.Unlock()
	t.Cleanup(func() {
		defaultRoute.mu.Lock()
		defaultRoute.base = previous
		defaultRoute.mu.Unlock()
	})
	return stdout
}

func TestRouteDefaultReachesLoggersDerivedBeforeIt(t *testing.T) {
	spectest.Proves(t, "go/structured-logging", "default-route", "a-route-reaches-loggers-derived-before-it")
	stdout := withStdout(t)
	derived := Default().Named("orders").With("tenant", "acme")
	routed := &countingSink{}
	release := RouteDefault(func() Sink { return routed }, nil)
	defer release() //nolint:errcheck // released again below

	derived.Error("routed", nil)
	Default().Named("later").Error("also routed", nil)

	if got := routed.Len(); got != 2 {
		t.Fatalf("routed sink got %d records, want 2", got)
	}
	if got := stdout.Len(); got != 0 {
		t.Fatalf("stdout got %d records while a route holds, want 0", got)
	}
	standalone := NewMemorySink()
	New("own", LevelInfo, standalone).Error("kept", nil)
	if standalone.Len() != 1 || routed.Len() != 2 {
		t.Fatalf("a logger New builds must keep its own sinks")
	}
}

func TestRouteDefaultKeepsSelectedRecordsOnStdout(t *testing.T) {
	spectest.Proves(t, "go/structured-logging", "default-route", "a-kept-record-also-reaches-stdout")
	stdout := withStdout(t)
	routed := &countingSink{}
	release := RouteDefault(func() Sink { return routed }, func(e LogEntry) bool { return e.Message == "ready" })
	defer release() //nolint:errcheck // test cleanup

	Default().Error("ready", nil)
	Default().Error("other", nil)

	if routed.Len() != 2 {
		t.Fatalf("routed sink got %d records, want 2", routed.Len())
	}
	if stdout.Len() != 1 || stdout.Last().Message != "ready" {
		t.Fatalf("stdout must get only the kept record, got %d", stdout.Len())
	}
}

func TestRouteDefaultLastReleaseRestoresStdout(t *testing.T) {
	spectest.Proves(t, "go/structured-logging", "default-route", "the-last-release-restores-stdout-and-closes-the-sink")
	stdout := withStdout(t)
	routed := &countingSink{}
	opened := 0
	open := func() Sink { opened++; return routed }
	first := RouteDefault(open, nil)
	second := RouteDefault(open, nil)
	if opened != 1 {
		t.Fatalf("open called %d times, want 1: later holds share the route", opened)
	}

	if err := first(); err != nil {
		t.Fatal(err)
	}
	if err := first(); err != nil { // idempotent
		t.Fatal(err)
	}
	if routed.closes != 0 {
		t.Fatalf("an earlier release closed the shared sink")
	}
	Default().Error("still routed", nil)
	if stdout.Len() != 0 {
		t.Fatalf("stdout got a record while a hold remains")
	}

	if err := second(); err != nil {
		t.Fatal(err)
	}
	if routed.closes != 1 || routed.flushes == 0 {
		t.Fatalf("last release: closes=%d flushes=%d, want the sink flushed and closed once", routed.closes, routed.flushes)
	}
	Default().Error("back on stdout", nil)
	if stdout.Len() != 1 || routed.Len() != 1 {
		t.Fatalf("after the last release, stdout=%d routed=%d, want 1 and 1", stdout.Len(), routed.Len())
	}

	if release := RouteDefault(func() Sink { return nil }, nil); release() != nil {
		t.Fatalf("a nil sink routes nothing and releases cleanly")
	}
}
