package telemetry

import (
	"strings"
)

// Request log conventions: the level of the access record a server writes
// for each request, the directive keys that steer it and every logger's
// level, and the ids that tie a request's records to its response.
//
// fixtures/conventions/request-logs.json holds the same values and cases, and
// fixtures/conventions/export-directives.json the directive parse cases;
// request_logs_test.go keeps them equal. The TypeScript runtime reads both.
const (
	// DirectiveLogLevelLower caps every logger's minimum level while the
	// directive holds, only in a service that sets
	// logger.directiveMayAddRecords: debug, info, warn or error.
	DirectiveLogLevelLower = "log-level-lower"
	// DirectiveLogAccess holds access table entries that win over the
	// service's tables while the directive holds, such as 4xx:off;500:error.
	DirectiveLogAccess = "log-access"

	// AccessOff is the access level that writes and counts no record.
	AccessOff = "off"

	// HeaderTraceResponse is the W3C Trace Context Level 2 response header
	// that carries a request's ids.
	HeaderTraceResponse = "traceresponse"
	// HeaderCloudTraceContext is the Google Cloud trace header, read when a
	// request carries no valid traceparent.
	HeaderCloudTraceContext = "x-cloud-trace-context"

	// AttrLogTraceID and AttrLogSpanID are the keys of a request's ids on
	// every record written for it, as the OpenTelemetry log data model names
	// them.
	AttrLogTraceID = "trace_id"
	AttrLogSpanID  = "span_id"
	// AttrLogRequestID is the key of an incoming legacy request id that
	// differs from the trace id.
	AttrLogRequestID = "request_id"
	// MaxRequestIDBytes is the longest incoming legacy request id a record
	// carries.
	MaxRequestIDBytes = 128
)

// AccessLevels returns the access levels in visibility order, the least
// visible first.
func AccessLevels() []string {
	return []string{AccessOff, "debug", "info", "warn", "error"}
}

// AccessVisibility returns the rank of level in AccessLevels, or -1 for an
// unknown level.
func AccessVisibility(level string) int {
	for rank, known := range AccessLevels() {
		if level == known {
			return rank
		}
	}
	return -1
}

// AccessTable maps a status code, such as "404", or a class, "1xx" to "5xx",
// to an access level. A nil or empty table has no entry.
type AccessTable map[string]string

// DefaultAccessTable returns the defaults: 1xx to 3xx at debug, 4xx at info,
// 499 at debug and 5xx at error.
func DefaultAccessTable() AccessTable {
	return AccessTable{"1xx": "debug", "2xx": "debug", "3xx": "debug", "4xx": "info", "499": "debug", "5xx": "error"}
}

// Entry returns the table's level for status: its code entry, else its class
// entry.
func (t AccessTable) Entry(status int) (string, bool) {
	if len(t) == 0 {
		return "", false
	}
	// Only codes from 100 to 999 have three digits: no other status matches
	// a key. A lookup by string(key[:]) builds no string.
	if status < 100 || status > 999 {
		return "", false
	}
	key := [3]byte{byte('0' + status/100), byte('0' + status/10%10), byte('0' + status%10)}
	if level, ok := t[string(key[:])]; ok {
		return level, true
	}
	if status <= 599 {
		key[1], key[2] = 'x', 'x'
		level, ok := t[string(key[:])]
		return level, ok
	}
	return "", false
}

// AccessKey normalizes a table key: a code from 100 to 599 or a class 1xx to
// 5xx, case and spaces around it ignored. It reports false for any other key.
func AccessKey(raw string) (string, bool) {
	key := strings.ToLower(strings.TrimSpace(raw))
	if len(key) != 3 || key[0] < '1' || key[0] > '5' {
		return "", false
	}
	if key[1:] == "xx" {
		return key, true
	}
	if key[1] < '0' || key[1] > '9' || key[2] < '0' || key[2] > '9' {
		return "", false
	}
	return key, true
}

// AccessTableFromConfig reads a table from configuration, such as
// logger.access.levels: an entry with an unknown key or level counts as
// absent.
func AccessTableFromConfig(entries map[string]string) AccessTable {
	table := AccessTable{}
	for raw, level := range entries {
		key, ok := AccessKey(raw)
		level = strings.ToLower(strings.TrimSpace(level))
		if ok && AccessVisibility(level) >= 0 {
			table[key] = level
		}
	}
	return table
}

// ParseLogAccess parses the value of DirectiveLogAccess: entries separated by
// semicolons, each a key AccessKey accepts, a colon and an access level, case
// and spaces around parts ignored. It reports false, which voids the
// directive, for an empty value or entry, a bad key or level, or a repeated
// key.
func ParseLogAccess(raw string) (AccessTable, bool) {
	table := AccessTable{}
	for _, entry := range strings.Split(raw, ";") {
		rawKey, rawLevel, ok := strings.Cut(entry, ":")
		if !ok {
			return nil, false
		}
		key, ok := AccessKey(rawKey)
		level := strings.ToLower(strings.TrimSpace(rawLevel))
		if !ok || AccessVisibility(level) < 0 {
			return nil, false
		}
		if _, repeated := table[key]; repeated {
			return nil, false
		}
		table[key] = level
	}
	return table, true
}

// ResolveAccessLevel returns the access level of a request with status: the
// first of route, service and DefaultAccessTable with an entry decides, and
// the directive's entry wins over it. Without mayAddRecords, a directive
// entry more visible than that level counts as absent.
func ResolveAccessLevel(status int, directive, route, service AccessTable, mayAddRecords bool) string {
	level, ok := route.Entry(status)
	if !ok {
		level, ok = service.Entry(status)
	}
	if !ok {
		level, _ = defaultAccessTable.Entry(status)
		if level == "" {
			level = "debug"
		}
	}
	if steered, ok := directive.Entry(status); ok && (mayAddRecords || AccessVisibility(steered) <= AccessVisibility(level)) {
		return steered
	}
	return level
}

var defaultAccessTable = DefaultAccessTable()

// CloudTraceID returns the trace id of an X-Cloud-Trace-Context value: its
// part before the first slash, when that part is 32 hex characters, not all
// zero, in lowercase.
func CloudTraceID(value string) (string, bool) {
	id, _, _ := strings.Cut(strings.TrimSpace(value), "/")
	id = strings.ToLower(id)
	if len(id) != 32 || !lowerHex(id) || strings.Trim(id, "0") == "" {
		return "", false
	}
	return id, true
}

// RequestTraceSource names the header a request's trace id came from.
const (
	// TraceSourceTraceparent is a trace id read from traceparent, by the
	// proxy-safe rule.
	TraceSourceTraceparent = "traceparent"
	// TraceSourceCloudTrace is a trace id read from X-Cloud-Trace-Context.
	TraceSourceCloudTrace = "x-cloud-trace-context"
	// TraceSourceNew is a new random trace id.
	TraceSourceNew = "new"
)

// RequestTraceID picks the trace id of a request at entry from its
// traceparent, x-putnami-traceparent and X-Cloud-Trace-Context values: the
// remote parent's by ResolveRemoteParent, else CloudTraceID's, else none, and
// names its source. With TraceSourceNew the id is empty: the runtime draws a
// random one.
func RequestTraceID(traceparent, putnamiTraceparent, cloudTraceContext string) (string, string) {
	if parent, source := ResolveRemoteParent(traceparent, putnamiTraceparent); source != RemoteParentNone {
		return parent.TraceID, TraceSourceTraceparent
	}
	if id, ok := CloudTraceID(cloudTraceContext); ok {
		return id, TraceSourceCloudTrace
	}
	return "", TraceSourceNew
}

// FormatTraceResponse renders the traceresponse value of a request: version
// 00, its trace id, its span id and the flags, 01 when its server span is
// sampled, else 00.
func FormatTraceResponse(traceID, spanID string, sampled bool) string {
	flags := "00"
	if sampled {
		flags = "01"
	}
	return "00-" + traceID + "-" + spanID + "-" + flags
}
