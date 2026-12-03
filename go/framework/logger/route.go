package logger

import "sync"

// RouteDefault sends the records of the default logger, and of every logger
// derived from it before or after the call, to one sink instead of the default
// logger's stdout output. A record for which keep returns true also reaches
// stdout; keep may be nil.
//
// The first hold calls open and routes to the sink it returns; a nil sink
// routes nothing. Later holds share that route, whatever their arguments. The
// returned release gives the hold up, and is idempotent: the last release
// brings stdout back, then flushes and closes the sink, returning the first
// error. A logger New builds keeps its own sinks.
//
//	release := logger.RouteDefault(func() logger.Sink { return sink }, nil)
//	defer release()
func RouteDefault(open func() Sink, keep func(LogEntry) bool) (release func() error) {
	Default()
	return defaultRoute.hold(open, keep)
}

// defaultRoute is the sink the default logger writes through, so a route
// reaches the loggers derived from it before the route was held: Named and With
// copy the sink slice, never the route behind it.
var defaultRoute = &routeSink{}

// routeSink writes to its base sinks, or, while a route holds, to the routed
// sink and to the base sinks for the records the route keeps.
type routeSink struct {
	mu      sync.RWMutex
	base    []Sink
	routed  Sink
	keep    func(LogEntry) bool
	holders int
}

func (r *routeSink) hold(open func() Sink, keep func(LogEntry) bool) func() error {
	r.mu.Lock()
	if r.routed == nil {
		// open runs without the lock, so a sink that logs while it opens
		// writes to stdout instead of deadlocking.
		r.mu.Unlock()
		var sink Sink
		if open != nil {
			sink = open()
		}
		if sink == nil {
			return func() error { return nil }
		}
		r.mu.Lock()
		if r.routed == nil {
			r.routed, r.keep = sink, keep
		} else {
			// Another hold routed meanwhile: share its route.
			defer closeUnused(sink)
		}
	}
	r.holders++
	held := r.routed
	r.mu.Unlock()

	var once sync.Once
	return func() error {
		var err error
		once.Do(func() { err = r.release(held) })
		return err
	}
}

// closeUnused closes a sink a hold opened but did not route to.
func closeUnused(sink Sink) {
	_ = sink.Close() //nolint:errcheck // nothing was written to it
}

func (r *routeSink) release(held Sink) error {
	r.mu.Lock()
	if r.routed != held {
		r.mu.Unlock()
		return nil
	}
	r.holders--
	if r.holders > 0 {
		r.mu.Unlock()
		return held.Flush()
	}
	r.routed, r.keep = nil, nil
	r.mu.Unlock()
	flushErr := held.Flush()
	closeErr := held.Close()
	if flushErr != nil {
		return flushErr
	}
	return closeErr
}

// Write sends entry to the routed sink, and to the base sinks when no route
// holds or the route keeps it there. Each write is isolated like any sink
// write, so a failing routed sink does not hide a kept record. The read lock
// is held for the whole write, so the last release, which takes the write
// lock, never closes a sink a record is still being written to.
func (r *routeSink) Write(entry LogEntry) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	routed, keep, base := r.routed, r.keep, r.base
	if routed != nil {
		writeToSink(routed, entry)
		if keep == nil || !keep(entry) {
			return
		}
	}
	for _, sink := range base {
		writeToSink(sink, entry)
	}
}

// Flush flushes the routed sink, if any, then the base sinks.
func (r *routeSink) Flush() error {
	return r.each(Sink.Flush)
}

// Close closes the routed sink, if any, then the base sinks.
func (r *routeSink) Close() error {
	return r.each(Sink.Close)
}

func (r *routeSink) each(op func(Sink) error) error {
	r.mu.RLock()
	sinks := append([]Sink(nil), r.base...)
	if r.routed != nil {
		sinks = append([]Sink{r.routed}, sinks...)
	}
	r.mu.RUnlock()
	var firstErr error
	for _, sink := range sinks {
		if err := op(sink); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
