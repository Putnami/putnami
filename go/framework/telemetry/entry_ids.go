package telemetry

import (
	"context"
	"encoding/binary"
	"math/rand/v2"

	"go.opentelemetry.io/otel/trace"
)

// entryIDsKey marks the context a server span starts from with the ids its
// request took at entry (telemetry/request-logs).
type entryIDsKey struct{}

// entryIDs are the W3C ids a request took at entry.
type entryIDs struct {
	traceID trace.TraceID
	spanID  trace.SpanID
}

// withEntryIDs returns ctx marked with the request ids traceID and spanID,
// hex, so the server span started from it adopts them; ctx itself when they
// do not parse.
func withEntryIDs(ctx context.Context, traceID, spanID string) context.Context {
	tid, err := trace.TraceIDFromHex(traceID)
	if err != nil {
		return ctx
	}
	sid, err := trace.SpanIDFromHex(spanID)
	if err != nil {
		return ctx
	}
	return context.WithValue(ctx, entryIDsKey{}, entryIDs{traceID: tid, spanID: sid})
}

// entryIDGenerator gives the span started from a context withEntryIDs marked
// the request's ids: both for a root span, the span id for a span whose
// remote parent is on the same trace. Any other span takes random ids.
type entryIDGenerator struct{}

// NewIDs returns the ids of a root span.
func (entryIDGenerator) NewIDs(ctx context.Context) (trace.TraceID, trace.SpanID) {
	if ids, ok := ctx.Value(entryIDsKey{}).(entryIDs); ok {
		return ids.traceID, ids.spanID
	}
	var tid trace.TraceID
	for !tid.IsValid() {
		putRandom(tid[:8])
		putRandom(tid[8:])
	}
	return tid, randomSpanID()
}

// NewSpanID returns the span id of a span on trace traceID.
func (entryIDGenerator) NewSpanID(ctx context.Context, traceID trace.TraceID) trace.SpanID {
	if ids, ok := ctx.Value(entryIDsKey{}).(entryIDs); ok && ids.traceID == traceID {
		return ids.spanID
	}
	return randomSpanID()
}

// randomSpanID returns a random span id that is not all zeros.
func randomSpanID() trace.SpanID {
	var sid trace.SpanID
	for !sid.IsValid() {
		putRandom(sid[:])
	}
	return sid
}

// putRandom fills dst, 8 bytes, with random bytes.
func putRandom(dst []byte) {
	binary.LittleEndian.PutUint64(dst, rand.Uint64())
}
