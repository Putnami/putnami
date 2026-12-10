package analytics

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	diag "go.putnami.dev/protocol/diagnostic"
)

// ValidateRecordScope checks the instrumentation scope a record was emitted
// under: RecordScopeName at RecordScopeVersion. A record of another version is
// analytics.invalid_version, so a collector never applies these rules to a
// record they do not describe.
func ValidateRecordScope(name, version string) []diag.Diagnostic {
	if name == RecordScopeName && version == RecordScopeVersion {
		return nil
	}
	return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidVersion, "scope",
		"scope %s@%s is not %s@%s", excerpt(name), excerpt(version), RecordScopeName, RecordScopeVersion)}
}

// ValidateRecord checks a record against the contract and returns one
// diagnostic per violation: the envelope first, then the attributes in the
// order of RecordAttributes. An attribute the record does not define is not
// a violation: NormalizeRecord drops it. An empty result means the record
// conforms.
func ValidateRecord(r Record) []diag.Diagnostic {
	var diags []diag.Diagnostic
	if r.EventName != RecordEventName {
		diags = append(diags, diag.Errorf(ErrorCodeUnknownEvent, "eventName",
			"eventName %s is not %s", excerpt(r.EventName), RecordEventName))
	}
	if r.TimeUnixNano == 0 {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidTimestamp, "timeUnixNano", "timeUnixNano is required"))
	}

	values := recordValues{strings: map[string]string{}, ints: map[string]int64{}}
	for _, attribute := range recordAttributes {
		diags = append(diags, values.take(r.Attributes, attribute)...)
	}

	check := recordCheck{values: values, time: r.TimeUnixNano}
	diags = append(diags, check.identity()...)
	diags = append(diags, check.page()...)
	diags = append(diags, check.action()...)
	diags = append(diags, check.client()...)
	if RecordKeepsTrace(r) {
		diags = append(diags, validateTrace(r)...)
	}
	return diags
}

// RecordKeepsTrace reports whether the record may carry its trace and span
// ids: only a server page view, which is emitted inside the request span of
// the response that rendered it.
func RecordKeepsTrace(r Record) bool {
	name, _ := r.Attributes[AttrName].(string)
	source, _ := r.Attributes[AttrSource].(string)
	return name == EventPageView && source == "server"
}

// NormalizeRecord returns the record the collector stores: only the
// attributes the record defines, and the trace and span ids only on a server
// page view. It does not validate; call ValidateRecord first.
func NormalizeRecord(r Record) Record {
	normalized := Record{TimeUnixNano: r.TimeUnixNano, EventName: r.EventName, Attributes: map[string]any{}}
	for key, value := range r.Attributes {
		attribute, defined := recordAttributeIndex[key]
		if !defined {
			continue
		}
		if integer, ok := asInt64(value); ok && attribute.Kind == RecordKindInt {
			value = integer
		}
		normalized.Attributes[key] = value
	}
	if RecordKeepsTrace(r) {
		normalized.TraceID = r.TraceID
		normalized.SpanID = r.SpanID
	}
	return normalized
}

// recordValues holds the attributes of the right kind, by key.
type recordValues struct {
	strings map[string]string
	ints    map[string]int64
}

// take reads one declared attribute, reporting a wrong kind or a missing
// required value.
func (v recordValues) take(attributes map[string]any, attribute RecordAttribute) []diag.Diagnostic {
	value, present := attributes[attribute.Key]
	if !present {
		if attribute.Required {
			return []diag.Diagnostic{diag.Errorf(ErrorCodeMissingAttribute, attribute.Key,
				"%s is required", attribute.Key)}
		}
		return nil
	}
	switch attribute.Kind {
	case RecordKindString:
		if text, ok := value.(string); ok {
			if !utf8.ValidString(text) {
				return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, attribute.Key,
					"%s is not valid UTF-8", attribute.Key)}
			}
			v.strings[attribute.Key] = text
			return nil
		}
	case RecordKindInt:
		if integer, ok := asInt64(value); ok {
			v.ints[attribute.Key] = integer
			return nil
		}
	}
	return []diag.Diagnostic{diag.Errorf(ErrorCodeAttributeKind, attribute.Key,
		"%s carries %T, the record declares %s", attribute.Key, value, attribute.Kind)}
}

// asInt64 accepts the integer types a caller may build a record with.
func asInt64(value any) (int64, bool) {
	switch n := value.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case json.Number:
		integer, err := n.Int64()
		return integer, err == nil
	}
	return 0, false
}

// recordCheck applies the rules of the record to the values of the right kind.
type recordCheck struct {
	values recordValues
	time   uint64
}

func (c recordCheck) str(key string) (string, bool) {
	value, ok := c.values.strings[key]
	return value, ok
}

func (c recordCheck) integer(key string) (int64, bool) {
	value, ok := c.values.ints[key]
	return value, ok
}

func (c recordCheck) name() string {
	name, _ := c.str(AttrName)
	return name
}

// known reports whether the event name is one of the three: the placement
// rules of the attributes hold only for a known event.
func (c recordCheck) known() bool {
	name := c.name()
	return name == EventPageView || name == EventAction || name == EventFormSubmit
}

// identity checks the event, its time, its visitor and its session.
func (c recordCheck) identity() []diag.Diagnostic {
	var diags []diag.Diagnostic
	if id, ok := c.str(AttrEventID); ok && !UUIDv7Re.MatchString(id) {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidEventID, AttrEventID, "%s is not a lowercase UUID v7", excerpt(id)))
	}
	source, hasSource := c.str(AttrSource)
	if hasSource && !IsSource(source) {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, AttrSource, "%s is not one of %s",
			excerpt(source), strings.Join(Sources, ", ")))
	}
	if name, ok := c.str(AttrName); ok {
		switch {
		case name != EventPageView && name != EventAction && name != EventFormSubmit:
			diags = append(diags, diag.Errorf(ErrorCodeUnknownEvent, AttrName, "%s is not an analytics event", excerpt(name)))
		case name == EventFormSubmit && source == "client":
			diags = append(diags, diag.Errorf(ErrorCodeUnknownEvent, AttrName,
				"%s is recorded by the server, never by the browser", EventFormSubmit))
		}
	}
	if day, ok := c.str(AttrDay); ok && (!dayRe.MatchString(day) || (c.time != 0 && day != utcDayOf(c.time))) {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidTimestamp, AttrDay,
			"%s is not the UTC day of the record time", excerpt(day)))
	}
	if version, ok := c.str(AttrAppVersion); ok && !isBoundedText(version, MaxAppVersionLen) {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, AttrAppVersion,
			"app_version is not printable text of 1..%d bytes", MaxAppVersionLen))
	}
	if visitor, ok := c.str(AttrVisitor); ok && !visitorRe.MatchString(visitor) {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, AttrVisitor,
			"visitor is not 22 base64url characters"))
	}
	session, hasSession := c.str(AttrSessionID)
	if !hasSession && source == "client" && c.known() {
		diags = append(diags, diag.Errorf(ErrorCodeMissingAttribute, AttrSessionID, "a client event carries its session"))
	}
	if hasSession && !UUIDv7Re.MatchString(session) {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidEventID, AttrSessionID, "%s is not a lowercase UUID v7", excerpt(session)))
	}
	if seq, ok := c.integer(AttrSeq); ok && (seq < 0 || seq > MaxSeq) {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, AttrSeq, "seq is %d, the record accepts 0..%d", seq, MaxSeq))
	}
	return diags
}

// page checks the route, the path, the referrer, the campaign and the server
// measures.
func (c recordCheck) page() []diag.Diagnostic {
	var diags []diag.Diagnostic
	pageView := c.name() == EventPageView
	known := c.known()
	if route, ok := c.str(AttrRoute); ok && (!isRecordRoute(route) || (pageView && route == RouteNone)) {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidRoute, AttrRoute,
			"%s is neither a route pattern of at most %d bytes nor a route sentinel", excerpt(route), MaxRouteLen))
	}
	path, hasPath := c.str(AttrPath)
	switch {
	case hasPath && known && !pageView:
		diags = append(diags, diag.Errorf(ErrorCodeUnknownAttribute, AttrPath, "a path is carried by a page view only"))
	case !hasPath && pageView:
		diags = append(diags, diag.Errorf(ErrorCodeMissingAttribute, AttrPath, "a page view carries its path"))
	case hasPath && !isRecordPath(path):
		diags = append(diags, diag.Errorf(ErrorCodeInvalidPath, AttrPath,
			"path is not root-relative, without query or fragment, of at most %d bytes", MaxPathLen))
	}
	referrerType, hasType := c.str(AttrReferrerType)
	if hasType && !IsReferrerType(referrerType) {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, AttrReferrerType, "%s is not one of %s",
			excerpt(referrerType), strings.Join(ReferrerTypes, ", ")))
	}
	if host, ok := c.str(AttrReferrerHost); ok &&
		(!isReferrerHost(host) || referrerType == "direct") {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidReferrer, AttrReferrerHost,
			"referrer_host is not a lowercase host of at most %d bytes after a referrer", MaxReferrerHostLen))
	}
	for _, key := range []string{AttrUTMSource, AttrUTMMedium, AttrUTMCampaign, AttrUTMContent, AttrUTMTerm} {
		if value, ok := c.str(key); ok && (value == "" || len(value) > MaxUTMLen || strings.Contains(value, "@")) {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidUTM, key,
				"%s is not 1..%d bytes without @", key, MaxUTMLen))
		}
	}
	diags = append(diags, c.measures(known, pageView)...)
	return diags
}

// measures checks the status, the render time and the engagement.
func (c recordCheck) measures(known, pageView bool) []diag.Diagnostic {
	var diags []diag.Diagnostic
	source, _ := c.str(AttrSource)
	serverView := pageView && source == "server"
	for _, key := range []string{AttrStatusCode, AttrRenderMs} {
		if _, ok := c.integer(key); ok && known && !serverView {
			diags = append(diags, diag.Errorf(ErrorCodeUnknownAttribute, key, "%s is carried by a server page view only", key))
		}
	}
	if status, ok := c.integer(AttrStatusCode); ok && serverView && (status < 100 || status > 599) {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, AttrStatusCode, "status_code %d is not 100..599", status))
	}
	if render, ok := c.integer(AttrRenderMs); ok && serverView && (render < 0 || render > MaxRenderMs) {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, AttrRenderMs, "render_ms %d is not 0..%d", render, MaxRenderMs))
	}
	if engagement, ok := c.integer(AttrEngagementMs); ok {
		switch {
		case known && !pageView:
			diags = append(diags, diag.Errorf(ErrorCodeUnknownAttribute, AttrEngagementMs,
				"engagement_ms is carried by a page view only"))
		case engagement < 0 || engagement > MaxEngagementMs:
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, AttrEngagementMs,
				"engagement_ms %d is not 0..%d", engagement, MaxEngagementMs))
		}
	}
	return diags
}

// action checks the action name and the outcome against the event name.
func (c recordCheck) action() []diag.Diagnostic {
	var diags []diag.Diagnostic
	name := c.name()
	action, hasAction := c.str(AttrAction)
	switch {
	case name == EventPageView && hasAction:
		diags = append(diags, diag.Errorf(ErrorCodeUnknownAttribute, AttrAction, "a page view carries no action"))
	case (name == EventAction || name == EventFormSubmit) && !hasAction:
		diags = append(diags, diag.Errorf(ErrorCodeMissingAttribute, AttrAction, "%s carries its action", name))
	case name == EventAction && !ActionNameRe.MatchString(action):
		diags = append(diags, diag.Errorf(ErrorCodeInvalidAction, AttrAction, "%s is not a declared action name", excerpt(action)))
	case name == EventFormSubmit && action != FormSubmitAction:
		diags = append(diags, diag.Errorf(ErrorCodeInvalidAction, AttrAction,
			"the action of a form submission is %s", FormSubmitAction))
	}
	outcome, hasOutcome := c.str(AttrOutcome)
	if name == EventFormSubmit && !hasOutcome {
		diags = append(diags, diag.Errorf(ErrorCodeMissingAttribute, AttrOutcome, "a form submission carries its outcome"))
	}
	if hasOutcome {
		switch {
		case c.known() && name != EventFormSubmit:
			diags = append(diags, diag.Errorf(ErrorCodeUnknownAttribute, AttrOutcome, "an outcome is carried by a form submission only"))
		case name == EventFormSubmit && !IsOutcome(outcome):
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, AttrOutcome, "%s is not one of %s",
				excerpt(outcome), strings.Join(Outcomes, ", ")))
		}
	}
	return diags
}

// client checks the closed families of the visitor's client.
func (c recordCheck) client() []diag.Diagnostic {
	var diags []diag.Diagnostic
	closed := []struct {
		key     string
		members []string
	}{
		{AttrBrowser, Browsers},
		{AttrOS, OperatingSystems},
		{AttrDeviceType, DeviceTypes},
		{AttrViewportClass, ViewportClasses},
	}
	for _, field := range closed {
		if value, ok := c.str(field.key); ok && !slices.Contains(field.members, value) {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, field.key, "%s is not one of %s",
				excerpt(value), strings.Join(field.members, ", ")))
		}
	}
	if major, ok := c.integer(AttrBrowserMajor); ok && (major < 0 || major > MaxBrowserMajor) {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, AttrBrowserMajor,
			"browser_major %d is not 0..%d", major, MaxBrowserMajor))
	}
	if language, ok := c.str(AttrLanguage); ok && !LanguageRe.MatchString(language) {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, AttrLanguage,
			"%s is not a BCP 47 primary tag with an optional subtag", excerpt(language)))
	}
	if country, ok := c.str(AttrCountry); ok && !countryRe.MatchString(country) {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, AttrCountry, "%s is not a two-letter country", excerpt(country)))
	}
	return diags
}

// validateTrace checks the trace and span ids a server page view carries.
func validateTrace(r Record) []diag.Diagnostic {
	var diags []diag.Diagnostic
	if r.TraceID != "" && (!traceIDRe.MatchString(r.TraceID) || strings.Trim(r.TraceID, "0") == "") {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "traceId", "traceId is not a non-zero 16-byte hex id"))
	}
	if r.SpanID != "" && (!spanIDRe.MatchString(r.SpanID) || strings.Trim(r.SpanID, "0") == "") {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "spanId", "spanId is not a non-zero 8-byte hex id"))
	}
	return diags
}

// isRecordRoute accepts a route pattern or one of the three sentinels.
func isRecordRoute(route string) bool {
	if route == RouteUnmatched || route == RouteUnknown || route == RouteNone {
		return true
	}
	return len(route) <= MaxRouteLen && recordRouteRe.MatchString(route)
}

// isRecordPath accepts the root-relative path the wire accepts.
func isRecordPath(path string) bool {
	return strings.HasPrefix(path, "/") && !strings.ContainsAny(path, "?#") && len(path) <= MaxPathLen
}

// isBoundedText accepts 1..limit bytes without a control character.
func isBoundedText(value string, limit int) bool {
	if value == "" || len(value) > limit {
		return false
	}
	return !strings.ContainsFunc(value, unicode.IsControl)
}

// utcDayOf renders the UTC day of a time in nanoseconds since the epoch.
func utcDayOf(nanos uint64) string {
	if nanos > math.MaxInt64 {
		return ""
	}
	return time.Unix(0, int64(nanos)).UTC().Format(time.DateOnly)
}

// isReferrerHost accepts a lowercase host of at most MaxReferrerHostLen
// bytes, the bound of a DNS name, with an optional port the bound leaves out.
func isReferrerHost(value string) bool {
	if !referrerHostRe.MatchString(value) {
		return false
	}
	host, _, _ := strings.Cut(value, ":")
	return len(host) <= MaxReferrerHostLen
}

// maxExcerptBytes bounds the sender's value a diagnostic quotes, so a
// message never grows with what a sender wrote.
const maxExcerptBytes = 64

// excerpt quotes a sender's value, cut to maxExcerptBytes on a character
// boundary and marked with an ellipsis when cut.
func excerpt(value string) string {
	if len(value) <= maxExcerptBytes {
		return strconv.Quote(value)
	}
	cut := maxExcerptBytes
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return strconv.Quote(value[:cut]) + "…"
}
