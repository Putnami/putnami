// Package jsonl provides JSONL event emission for Putnami orchestrator integration.
//
// Events follow the Putnami runtime event protocol defined by
// go.putnami.dev/protocol/runtime: each line is a self-contained JSON
// object with a type, timestamp, and type-specific payload. This package
// is a stdout-bound convenience wrapper around the protocol emitter —
// the wire format is owned by the protocol package.
//
// The stream's protocol version is NEGOTIATED once, when the emitter is built:
// New reads the invoking CLI's advertisement (runtime.AcceptedVersionEnv) and
// every line the emitter writes carries that version, because the protocol
// rejects a stream that mixes versions. No advertisement means
// runtime.ProtocolVersion, so an extension run by hand writes the stream the CLI
// reads.
package jsonl

import (
	"io"
	"os"
	"strconv"
	"sync/atomic"

	proto "go.putnami.dev/protocol/extension"
	runtime "go.putnami.dev/protocol/runtime"
)

// Emitter writes JSONL events to stdout, or to the writer NewWriter names.
type Emitter struct {
	version int
	// out, when set, receives the events in place of os.Stdout.
	out io.Writer
	// timedOut is set by MarkTimedOut and read by Result.
	timedOut atomic.Bool
	// hostUnsupported is set by MarkHostUnsupported and read by Result.
	hostUnsupported atomic.Bool
	// observer, when set, sees the message of every log and diagnostic event.
	observer atomic.Pointer[func(message string)]
}

// New creates a JSONL emitter whose stream speaks the protocol version the
// invoking CLI advertised, defaulting to runtime.ProtocolVersion.
func New() *Emitter { return NewForVersion(runtime.NegotiatedVersionFromEnv(os.Getenv)) }

// NewForVersion creates a JSONL emitter pinned to an explicit protocol version,
// bypassing the environment. It exists for tests and for callers that already
// resolved the negotiation themselves. The protocol emitter resolves the
// version, so a version no emitter writes, version 1 included, falls back to
// runtime.ProtocolVersion.
func NewForVersion(version int) *Emitter {
	return &Emitter{version: runtime.NewEmitterForVersion(io.Discard, version).Version()}
}

// NewWriter creates a JSONL emitter that writes its events to w in place of
// os.Stdout, in the protocol version the invoking CLI advertised. A job that
// runs another job in its own process reads that job's events from w. Each
// event is one Write of one line; w serializes concurrent writes itself.
func NewWriter(w io.Writer) *Emitter {
	e := New()
	e.out = w
	return e
}

// Observe registers fn to receive the message of every log and diagnostic event
// this emitter emits from now on, before the event is written. A job wrapper
// uses it to read the failure text a job reports, such as the output of a failed
// `go` command, without owning the job's code. fn may emit events itself: those
// reach fn too, so it must not reach itself again for the same message. A nil fn
// stops the observation.
func (e *Emitter) Observe(fn func(message string)) {
	if fn == nil {
		e.observer.Store(nil)
		return
	}
	e.observer.Store(&fn)
}

// observe hands message to the registered observer.
func (e *Emitter) observe(message string) {
	if fn := e.observer.Load(); fn != nil {
		(*fn)(message)
	}
}

// Version reports the protocol version this emitter stamps on every event.
func (e *Emitter) Version() int { return e.version }

// rt binds a protocol emitter to the emitter's writer, else to the current
// os.Stdout at emit time so callers (and tests) that swap os.Stdout see
// events on the new writer.
func (e *Emitter) rt() *runtime.Emitter {
	if e.out != nil {
		return runtime.NewEmitterForVersion(e.out, e.version)
	}
	return runtime.NewEmitterForVersion(os.Stdout, e.version)
}

// Meta emits a meta event identifying the extension and job.
func (e *Emitter) Meta(extension, job string) {
	_ = e.rt().Meta(extension, job)
}

// Log emits a log event. Level: debug, info, warn, error.
func (e *Emitter) Log(level, message string) {
	e.observe(message)
	_ = e.rt().Log(runtime.LogLevel(level), message)
}

// LogEvent emits a log event with optional context and error fields.
// This is used to forward structured log output from child processes.
func (e *Emitter) LogEvent(level, message string, context map[string]any, errInfo map[string]any) {
	e.observe(message)
	var info *runtime.ErrorInfo
	if len(errInfo) > 0 {
		info = &runtime.ErrorInfo{}
		if msg, ok := errInfo["message"].(string); ok {
			info.Message = msg
		}
		if stack, ok := errInfo["stack"].(string); ok {
			info.Stack = stack
		}
	}
	_ = e.rt().LogContext(runtime.LogLevel(level), message, context, info)
}

// Info emits an info-level log event.
func (e *Emitter) Info(message string) { e.Log("info", message) }

// Warn emits a warn-level log event.
func (e *Emitter) Warn(message string) { e.Log("warn", message) }

// Error emits an error-level log event.
func (e *Emitter) Error(message string) { e.Log("error", message) }

// Debug emits a debug-level log event.
func (e *Emitter) Debug(message string) { e.Log("debug", message) }

// PhaseStart emits the start of a named phase.
func (e *Emitter) PhaseStart(name string) {
	_ = e.rt().Phase(name, runtime.PhaseStart, "")
}

// PhaseEnd emits the end of a named phase. Status: success, failed, skipped.
func (e *Emitter) PhaseEnd(name, status string) {
	_ = e.rt().Phase(name, runtime.PhaseEnd, runtime.PhaseStatus(status))
}

// Progress emits a progress event.
func (e *Emitter) Progress(current, total int, message string) {
	_ = e.rt().Progress(current, total, message)
}

// Diagnostic emits a diagnostic event. Severity: error, warning, info, hint.
func (e *Emitter) Diagnostic(severity, message string, file string, line int) {
	e.observe(message)
	var loc *runtime.SourceLocation
	if file != "" {
		loc = &runtime.SourceLocation{File: file, Line: line}
	}
	_ = e.rt().Diagnostic(runtime.DiagnosticSeverity(severity), message, "", loc)
}

// DiagnosticWithCode emits a diagnostic with optional location and code.
func (e *Emitter) DiagnosticWithCode(severity, message string, file string, line, column int, code string) {
	e.observe(message)
	var loc *runtime.SourceLocation
	if file != "" {
		loc = &runtime.SourceLocation{File: file, Line: line, Column: column}
	}
	_ = e.rt().Diagnostic(runtime.DiagnosticSeverity(severity), message, code, loc)
}

// Metric emits a metric event. Unit: ms, bytes, count, percent.
//
// The protocol requires numeric metric values; numeric strings are
// converted, and non-numeric values are dropped with a debug log
// instead of emitting a malformed metric.
func (e *Emitter) Metric(name string, value any, unit string) {
	num, ok := toFloat64(value)
	if !ok {
		e.Debug("dropping metric " + name + ": non-numeric value")
		return
	}
	_ = e.rt().Metric(name, num, unit)
}

func toFloat64(value any) (float64, bool) {
	switch v := value.(type) {
	case int:
		return float64(v), true
	case int8:
		return float64(v), true
	case int16:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint:
		return float64(v), true
	case uint8:
		return float64(v), true
	case uint16:
		return float64(v), true
	case uint32:
		return float64(v), true
	case uint64:
		return float64(v), true
	case float32:
		return float64(v), true
	case float64:
		return v, true
	case string:
		f, err := strconv.ParseFloat(v, 64)
		return f, err == nil
	default:
		return 0, false
	}
}

// Artifact emits an artifact event.
func (e *Emitter) Artifact(id, name, kind, path string) {
	_ = e.rt().Artifact(id, name, kind, path)
}

// ArtifactWithData emits an artifact event with additional data.
func (e *Emitter) ArtifactWithData(id, name, kind, path string, data map[string]any) {
	_ = e.rt().ArtifactData(id, name, kind, path, data)
}

// Summary emits a human-readable summary label for the job.
func (e *Emitter) Summary(message string) {
	_ = e.rt().Summary(message)
}

// SummaryWithData emits a summary event with additional top-level fields.
func (e *Emitter) SummaryWithData(message string, data map[string]any) {
	_ = e.rt().SummaryData(message, data)
}

// MarkTimedOut records that the job's tool enforced its own deadline and
// stopped the job. A FAILED result emitted afterwards carries error.timedOut,
// so the CLI never records the failure for replay. It never changes an OK or
// SKIP result. It is safe to call from any goroutine.
func (e *Emitter) MarkTimedOut() { e.timedOut.Store(true) }

// MarkHostUnsupported records that the result describes the host, not the
// job's inputs: this host cannot run the job at all, such as a race detector
// run without the C compiler it needs, or a skip the host's network caused. A
// FAILED or SKIP result emitted afterwards carries error.code
// proto.HostUnsupportedFailureCode, and the CLI never records that failure for
// replay, nor that skip as a cache entry. It never changes an OK result. It is
// safe to call from any goroutine.
func (e *Emitter) MarkHostUnsupported() { e.hostUnsupported.Store(true) }

// Result emits a result event. Status: OK, FAILED, SKIP.
func (e *Emitter) Result(status string, data map[string]any) {
	var jobErr *runtime.JobError
	switch runtime.ResultStatus(status) {
	case runtime.ResultFailed:
		if e.timedOut.Load() || e.hostUnsupported.Load() {
			jobErr = &runtime.JobError{TimedOut: e.timedOut.Load()}
			if e.hostUnsupported.Load() {
				jobErr.Code = proto.HostUnsupportedFailureCode
			}
		}
	case runtime.ResultSkip:
		// A skip the host caused, such as a network failure, is no verdict of
		// the task's inputs: a CLI at protocolcli.RecordedSkipContract never
		// records it.
		if e.hostUnsupported.Load() {
			jobErr = &runtime.JobError{Code: proto.HostUnsupportedFailureCode}
		}
	}
	_ = e.rt().Result(runtime.ResultStatus(status), data, jobErr)
}

// Ready emits the typed readiness event and reports whether it was written.
func (e *Emitter) Ready(data runtime.ReadyData) bool {
	return e.rt().Ready(data) == nil
}
