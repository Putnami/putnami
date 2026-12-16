package http

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"math/rand/v2"
	"net/http"

	"go.putnami.dev/logger"
	"go.putnami.dev/protocol/telemetry"
)

// The canonical forms of the trace headers a request is read from and a
// response is written with, as net/http stores them.
const (
	traceparentHeader        = "Traceparent"
	putnamiTraceparentHeader = "X-Putnami-Traceparent"
	traceResponseHeader      = "Traceresponse"
)

// The offsets of the ids and the flags in a traceresponse value,
// 00-<trace id>-<span id>-<flags>.
const (
	traceResponseLen = 55
	traceIDStart     = 3
	spanIDStart      = 36
	flagsStart       = 53
)

// requestTraceIDs are the W3C ids a request takes at entry
// (telemetry/request-logs): header is its traceresponse value, and the ids
// are its parts, so one string holds them all.
type requestTraceIDs struct {
	header string
	// value is the one-element slice the response header holds, so setting
	// it allocates no slice.
	value [1]string
}

// takeRequestTraceIDs returns the ids of a request with headers h: the trace
// id of a valid traceparent, by the proxy-safe rule, else the trace part of
// X-Cloud-Trace-Context, else a random one, and a random span id, unsampled.
func takeRequestTraceIDs(h http.Header) string {
	traceID, _ := telemetry.RequestTraceID(
		firstHeaderValue(h, traceparentHeader),
		firstHeaderValue(h, putnamiTraceparentHeader),
		firstHeaderValue(h, cloudTraceHeader),
	)
	var b [traceResponseLen]byte
	copy(b[:], "00-")
	if traceID != "" {
		copy(b[traceIDStart:], traceID)
	} else {
		putRandomHex(b[traceIDStart : spanIDStart-1])
	}
	b[spanIDStart-1] = '-'
	putRandomHex(b[spanIDStart : flagsStart-1])
	b[flagsStart-1] = '-'
	b[flagsStart], b[flagsStart+1] = '0', '0'
	return string(b[:])
}

// putRandomHex fills dst, 16 or 32 bytes, with the hex digits of a random id
// that is not all zeros, as W3C Trace Context requires.
func putRandomHex(dst []byte) {
	var raw [8]byte
	for i := 0; i < len(dst); i += 16 {
		binary.BigEndian.PutUint64(raw[:], rand.Uint64())
		hex.Encode(dst[i:i+16], raw[:])
	}
	for _, c := range dst {
		if c != '0' {
			return
		}
	}
	dst[len(dst)-1] = '1'
}

// set records header as the request's ids and writes it on the response.
func (ids *requestTraceIDs) set(w http.ResponseWriter, header string) {
	ids.header = header
	ids.value[0] = header
	w.Header()[traceResponseHeader] = ids.value[:]
}

// RequestTraceIDs returns the request's trace id and span id, and no request
// id: a RequestID middleware adds that one.
func (ids *requestTraceIDs) RequestTraceIDs() (traceID, spanID, requestID string) {
	if len(ids.header) != traceResponseLen {
		return "", "", ""
	}
	return ids.header[traceIDStart : spanIDStart-1], ids.header[spanIDStart : flagsStart-1], ""
}

// traceIDsContext answers the ids of a request whose context has no
// deadline, so no requestContext answers them.
type traceIDsContext struct {
	context.Context
	ids *requestTraceIDs
}

// Value returns the request's ids for logger.RequestTraceIDsKey and the
// parent's value for any other key.
func (c *traceIDsContext) Value(key any) any {
	if _, ok := key.(logger.RequestTraceIDsKey); ok {
		return c.ids
	}
	return c.Context.Value(key)
}

// RequestTraceIDs returns the W3C trace id and span id the request took at
// entry, as its traceresponse header carries them (telemetry/request-logs),
// or "" outside a request the server routed.
func (c *Context) RequestTraceIDs() (traceID, spanID string) {
	if c.state == nil {
		return "", ""
	}
	traceID, spanID, _ = c.state.traceIDs.RequestTraceIDs()
	return traceID, spanID
}

// SetTraceSampled sets the flags of the request's traceresponse header: 01
// when its server span is sampled, else 00. Telemetry calls it once it has
// started the request's server span, before the handler writes the response.
func (c *Context) SetTraceSampled(sampled bool) {
	if c.state == nil || len(c.state.traceIDs.header) != traceResponseLen {
		return
	}
	ids := &c.state.traceIDs
	flags := "00"
	if sampled {
		flags = "01"
	}
	if ids.header[flagsStart:] == flags {
		return
	}
	ids.set(c.Writer, ids.header[:flagsStart]+flags)
}
