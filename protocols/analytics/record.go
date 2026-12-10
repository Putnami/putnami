package analytics

import (
	"regexp"
	"slices"
)

// The forwarded record.
//
// A workload that composes no database, on Putnami Cloud, forwards each event
// it accepted to the platform as one OTLP log record: this file is that
// record's contract. The workload's collector routes the records by their
// instrumentation scope, checks it with ValidateRecordScope, validates each
// record against ValidateRecord, keeps what
// NormalizeRecord keeps, and stores nothing else. The TypeScript sink of
// `@putnami/analytics` builds the records and is held to the same corpus,
// `fixtures/record/`.
//
// The record carries the bounded columns of an analytics event and nothing
// that identifies a person on its own: no IP address, no raw user agent, no
// query string beyond the five utm values, no referrer path, no cookie visitor
// id, no user id, no action property, no e-mail. The visitor is the daily
// HMAC, keyed on the event's own UTC day, `analytics.day`.

// Scope, event name and version of a forwarded record.
const (
	// RecordScopeName is the instrumentation scope every forwarded record is
	// emitted under; the collector routes on it.
	RecordScopeName = "putnami.analytics"
	// RecordScopeVersion is the scope version: the version of this record.
	RecordScopeVersion = "1"
	// RecordEventName is the OTLP event name of every forwarded record.
	RecordEventName = "putnami.analytics.event"
)

// Bounds of the record that the browser wire does not already fix.
const (
	// MaxReferrerHostLen bounds analytics.referrer_host: a DNS name's length.
	MaxReferrerHostLen = 253
	// MaxAppVersionLen bounds analytics.app_version.
	MaxAppVersionLen = 128
	// MaxBrowserMajor bounds analytics.browser_major.
	MaxBrowserMajor = 9999
	// MaxRenderMs bounds analytics.render_ms.
	MaxRenderMs = 86_400_000
)

// Values the record shares with the event table.
const (
	// FormSubmitAction is the analytics.action of a form submission. A
	// declared action name starts with a letter, so none takes it.
	FormSubmitAction = "__form_submit__"
	// RouteUnmatched is the route of a server view no route pattern matched.
	RouteUnmatched = "__unmatched__"
	// RouteUnknown is the route of a client view outside the known routes, and
	// the route the sink forwards for a server route outside the record's grammar.
	RouteUnknown = "__unknown__"
	// RouteNone is the route of an event that has no page.
	RouteNone = "__none__"
)

// Attribute keys of a forwarded record.
const (
	AttrEventID       = "analytics.event_id"
	AttrName          = "analytics.name"
	AttrSource        = "analytics.source"
	AttrDay           = "analytics.day"
	AttrAppVersion    = "analytics.app_version"
	AttrVisitor       = "analytics.visitor"
	AttrSessionID     = "analytics.session_id"
	AttrSeq           = "analytics.seq"
	AttrRoute         = "analytics.route"
	AttrPath          = "analytics.path"
	AttrReferrerHost  = "analytics.referrer_host"
	AttrReferrerType  = "analytics.referrer_type"
	AttrUTMSource     = "analytics.utm_source"
	AttrUTMMedium     = "analytics.utm_medium"
	AttrUTMCampaign   = "analytics.utm_campaign"
	AttrUTMContent    = "analytics.utm_content"
	AttrUTMTerm       = "analytics.utm_term"
	AttrStatusCode    = "analytics.status_code"
	AttrRenderMs      = "analytics.render_ms"
	AttrEngagementMs  = "analytics.engagement_ms"
	AttrAction        = "analytics.action"
	AttrOutcome       = "analytics.outcome"
	AttrBrowser       = "analytics.browser"
	AttrBrowserMajor  = "analytics.browser_major"
	AttrOS            = "analytics.os"
	AttrDeviceType    = "analytics.device_type"
	AttrLanguage      = "analytics.language"
	AttrViewportClass = "analytics.viewport_class"
	AttrCountry       = "analytics.country"
)

// RecordAttributeKind is the OTLP value kind of a record attribute.
type RecordAttributeKind string

const (
	// RecordKindString is an OTLP stringValue.
	RecordKindString RecordAttributeKind = "string"
	// RecordKindInt is an OTLP intValue.
	RecordKindInt RecordAttributeKind = "int"
)

// RecordAttribute declares one attribute of the record.
type RecordAttribute struct {
	// Key is the attribute key, under the analytics. prefix.
	Key string `json:"key"`
	// Kind is the attribute's value kind.
	Kind RecordAttributeKind `json:"kind"`
	// Required says that every record carries it.
	Required bool `json:"required"`
}

// RecordAttributes returns the closed list of the record's attributes, in the
// order of `fixtures/record/attributes.json`, which it equals. It is a copy.
func RecordAttributes() []RecordAttribute {
	return slices.Clone(recordAttributes)
}

// recordAttributes is the list RecordAttributes copies and the index reads.
var recordAttributes = []RecordAttribute{
	{AttrEventID, RecordKindString, true},
	{AttrName, RecordKindString, true},
	{AttrSource, RecordKindString, true},
	{AttrDay, RecordKindString, true},
	{AttrAppVersion, RecordKindString, false},
	{AttrVisitor, RecordKindString, true},
	{AttrSessionID, RecordKindString, false},
	{AttrSeq, RecordKindInt, false},
	{AttrRoute, RecordKindString, true},
	{AttrPath, RecordKindString, false},
	{AttrReferrerHost, RecordKindString, false},
	{AttrReferrerType, RecordKindString, true},
	{AttrUTMSource, RecordKindString, false},
	{AttrUTMMedium, RecordKindString, false},
	{AttrUTMCampaign, RecordKindString, false},
	{AttrUTMContent, RecordKindString, false},
	{AttrUTMTerm, RecordKindString, false},
	{AttrStatusCode, RecordKindInt, false},
	{AttrRenderMs, RecordKindInt, false},
	{AttrEngagementMs, RecordKindInt, false},
	{AttrAction, RecordKindString, false},
	{AttrOutcome, RecordKindString, false},
	{AttrBrowser, RecordKindString, true},
	{AttrBrowserMajor, RecordKindInt, false},
	{AttrOS, RecordKindString, true},
	{AttrDeviceType, RecordKindString, true},
	{AttrLanguage, RecordKindString, false},
	{AttrViewportClass, RecordKindString, false},
	{AttrCountry, RecordKindString, false},
}

// RecordErrorCodes returns, sorted, the subset of ValidErrorCodes a record can
// yield. The record corpus carries one invalid record per code, but
// parse_error, which a JSON corpus cannot hold, and invalid_version, which
// ValidateRecordScope yields for the scope rather than for one record.
func RecordErrorCodes() []string {
	codes := make([]string, 0, len(recordErrorCodes))
	for code := range recordErrorCodes {
		codes = append(codes, code)
	}
	slices.Sort(codes)
	return codes
}

// recordErrorCodes is the set RecordErrorCodes lists.
var recordErrorCodes = map[string]bool{
	ErrorCodeParseError:       true,
	ErrorCodeInvalidVersion:   true,
	ErrorCodeUnknownEvent:     true,
	ErrorCodeUnknownAttribute: true,
	ErrorCodeMissingAttribute: true,
	ErrorCodeAttributeKind:    true,
	ErrorCodeInvalidValue:     true,
	ErrorCodeInvalidTimestamp: true,
	ErrorCodeInvalidEventID:   true,
	ErrorCodeInvalidPath:      true,
	ErrorCodeInvalidRoute:     true,
	ErrorCodeInvalidReferrer:  true,
	ErrorCodeInvalidUTM:       true,
	ErrorCodeInvalidAction:    true,
}

// Regular expressions of the record, compiled once.
var (
	// dayRe accepts a calendar day, YYYY-MM-DD.
	dayRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	// visitorRe accepts the 22 base64url characters of the daily visitor hash.
	visitorRe = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)
	// referrerHostRe accepts a lowercase host with an optional port.
	referrerHostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$`)
	// countryRe accepts a two-letter uppercase ISO country.
	countryRe = regexp.MustCompile(`^[A-Z]{2}$`)
	// traceIDRe accepts a lowercase 16-byte trace id in hex.
	traceIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)
	// spanIDRe accepts a lowercase 8-byte span id in hex.
	spanIDRe = regexp.MustCompile(`^[0-9a-f]{16}$`)
	// recordRouteRe accepts a route as the server matched it: the wire's
	// route pattern, which may end in the /* of a catch-all page, or /* alone.
	recordRouteRe = regexp.MustCompile(`^/$|^/\*$|^(/([A-Za-z0-9._~\-]+|\[[A-Za-z0-9_]+\]|\[\.\.\.[A-Za-z0-9_]+\]))+(/\*)?$`)
)

// Record is one forwarded record: the fields of the OTLP log record the
// contract fixes. Its body is empty and its scope is RecordScopeName.
type Record struct {
	// TimeUnixNano is the event time, nanoseconds since the epoch.
	TimeUnixNano uint64 `json:"timeUnixNano,string"`
	// EventName must equal RecordEventName.
	EventName string `json:"eventName"`
	// TraceID is the trace of the response that rendered a server page view.
	TraceID string `json:"traceId,omitempty"`
	// SpanID is the span the server page view was recorded in.
	SpanID string `json:"spanId,omitempty"`
	// Attributes maps an attribute key to a string or an int64.
	Attributes map[string]any `json:"attributes"`
}

// IsRecordAttribute reports whether key is an attribute the record defines.
func IsRecordAttribute(key string) bool {
	_, ok := recordAttributeIndex[key]
	return ok
}

// recordAttributeIndex maps each defined key to its declaration.
var recordAttributeIndex = func() map[string]RecordAttribute {
	index := make(map[string]RecordAttribute, len(recordAttributes))
	for _, attribute := range recordAttributes {
		index[attribute.Key] = attribute
	}
	return index
}()
