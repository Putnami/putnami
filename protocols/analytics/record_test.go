package analytics

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
)

const recordFeature = "analytics/forwarded-record"

// TestRecord_ScopeEventNameAndVersion pins what the collector routes on: a
// change to any of the three is a change every deployed sink keeps sending
// the old value of.
func TestRecord_ScopeEventNameAndVersion(t *testing.T) {
	spectest.Proves(t, recordFeature, "the-record-names-its-scope-and-attributes", "the-scope-event-name-and-version-are-pinned")
	if RecordScopeName != "putnami.analytics" || RecordScopeVersion != "1" || RecordEventName != "putnami.analytics.event" {
		t.Fatalf("scope %q@%q, event %q", RecordScopeName, RecordScopeVersion, RecordEventName)
	}
	var shared struct {
		Scope struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"scope"`
		EventName string `json:"eventName"`
	}
	if err := json.Unmarshal(readRecordFixture(t, filepath.Join("fixtures", "record", "attributes.json")), &shared); err != nil {
		t.Fatal(err)
	}
	if diags := ValidateRecordScope(RecordScopeName, RecordScopeVersion); len(diags) > 0 {
		t.Fatalf("the record's own scope: %v", diags)
	}
	for _, scope := range [][2]string{{RecordScopeName, "2"}, {"putnami", RecordScopeVersion}, {RecordScopeName, ""}} {
		diags := ValidateRecordScope(scope[0], scope[1])
		if len(diags) != 1 || diags[0].Code != ErrorCodeInvalidVersion {
			t.Errorf("scope %s@%s: %v, want invalid_version", scope[0], scope[1], diags)
		}
	}
	if _, hasBody := reflect.TypeFor[Record]().FieldByName("Body"); hasBody {
		t.Error("a record has no body; Record must define none")
	}
	if record, diags := parseRecordJSON([]byte(`{"timeUnixNano":"1","eventName":"putnami.analytics.event","body":{},"attributes":{}}`)); record != nil ||
		len(diags) != 1 || diags[0].Code != ErrorCodeUnknownAttribute {
		t.Errorf("a record document with a body: %v", diags)
	}
	if shared.Scope.Name != RecordScopeName || shared.Scope.Version != RecordScopeVersion || shared.EventName != RecordEventName {
		t.Fatalf("attributes.json names %+v, the Go constants differ", shared)
	}
}

// TestRecord_AttributesEqualTheFixture holds the Go table and the shared list
// together: the TypeScript sink reads the same file.
func TestRecord_AttributesEqualTheFixture(t *testing.T) {
	spectest.Proves(t, recordFeature, "the-record-names-its-scope-and-attributes", "the-attribute-list-is-the-shared-fixture")
	var shared struct {
		Attributes []RecordAttribute `json:"attributes"`
	}
	if err := json.Unmarshal(readRecordFixture(t, filepath.Join("fixtures", "record", "attributes.json")), &shared); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(shared.Attributes, RecordAttributes()) {
		t.Fatalf("attributes.json differs from RecordAttributes:\n%+v\n%+v", shared.Attributes, RecordAttributes())
	}
	if len(RecordAttributes()) != 29 {
		t.Errorf("the record defines %d attributes, want 29", len(RecordAttributes()))
	}
	required := []string{}
	for _, attribute := range RecordAttributes() {
		if !strings.HasPrefix(attribute.Key, "analytics.") {
			t.Errorf("%s is outside the analytics. prefix", attribute.Key)
		}
		if attribute.Required {
			required = append(required, strings.TrimPrefix(attribute.Key, "analytics."))
		}
	}
	want := []string{"event_id", "name", "source", "day", "visitor", "route", "referrer_type", "browser", "os", "device_type"}
	if !reflect.DeepEqual(required, want) {
		t.Errorf("required attributes %v, want %v", required, want)
	}
}

// TestRecord_Corpus runs every valid record and every invalid one: a valid
// record yields nothing, an invalid one yields its file-name code and no other.
func TestRecord_Corpus(t *testing.T) {
	spectest.Proves(t, recordFeature, "a-record-is-decoded-strictly-and-validated", "every-valid-record-validates-and-every-invalid-one-is-refused")
	valid := recordFixturePaths(t, "valid")
	if len(valid) < 4 {
		t.Fatalf("%d valid records, want at least 4", len(valid))
	}
	for _, path := range valid {
		if _, diags := parseAndValidateRecord(readRecordFixture(t, path)); len(diags) > 0 {
			t.Errorf("%s: %s", filepath.Base(path), diag.ErrorText(diags))
		}
	}
	for _, path := range recordFixturePaths(t, "invalid") {
		want := strings.TrimSuffix(filepath.Base(path), ".json")
		_, diags := parseAndValidateRecord(readRecordFixture(t, path))
		if len(diags) == 0 {
			t.Errorf("%s validates; want analytics.%s", filepath.Base(path), want)
			continue
		}
		for _, d := range diags {
			if d.Code != "analytics."+want {
				t.Errorf("%s yields %s (%s); want only analytics.%s", filepath.Base(path), d.Code, d.Message, want)
			}
		}
	}
}

// TestRecord_EveryCodeHasAFixture keeps the invalid corpus exhaustive over the
// codes a record yields, parse_error aside: a corpus of JSON files cannot hold
// a body that is not JSON, which TestRecord_DecodeFailuresAreClassified pins.
func TestRecord_EveryCodeHasAFixture(t *testing.T) {
	spectest.Proves(t, recordFeature, "a-record-is-decoded-strictly-and-validated", "every-record-code-has-a-fixture")
	have := map[string]bool{}
	for _, path := range recordFixturePaths(t, "invalid") {
		have["analytics."+strings.TrimSuffix(filepath.Base(path), ".json")] = true
	}
	for _, code := range RecordErrorCodes() {
		if !ValidErrorCodes[code] {
			t.Errorf("%s is not a code of the closed set", code)
		}
		if code != ErrorCodeParseError && code != ErrorCodeInvalidVersion && !have[code] {
			t.Errorf("no invalid record produces %s", code)
		}
	}
	for code := range have {
		if !slices.Contains(RecordErrorCodes(), code) {
			t.Errorf("fixtures/record/invalid names %s, which RecordErrorCodes does not list", code)
		}
	}
}

// TestRecord_DecodeFailuresAreClassified pins the three decode outcomes.
func TestRecord_DecodeFailuresAreClassified(t *testing.T) {
	spectest.Proves(t, recordFeature, "a-record-is-decoded-strictly-and-validated", "a-record-decode-failure-is-classified")
	cases := []struct {
		body string
		code string
	}{
		{`{"timeUnixNano":"1","eventName":"putnami.analytics.event","body":"x","attributes":{}}`, ErrorCodeUnknownAttribute},
		{`{"timeUnixNano":1,"eventName":"putnami.analytics.event","attributes":{}}`, ErrorCodeParseError},
		{`not json`, ErrorCodeParseError},
		{`{"timeUnixNano":"1","eventName":1,"attributes":{}}`, ErrorCodeAttributeKind},
	}
	for _, c := range cases {
		record, diags := parseRecordJSON([]byte(c.body))
		if record != nil || len(diags) != 1 || diags[0].Code != c.code {
			t.Errorf("%s: got %v, want one %s", c.body, diags, c.code)
		}
	}
	for _, value := range []string{`true`, `1.5`, `{"a":1}`, `["x"]`, `null`} {
		body := `{"timeUnixNano":"1788343198250000000","eventName":"putnami.analytics.event","attributes":{"analytics.seq":` + value + `}}`
		record, diags := parseRecordJSON([]byte(body))
		if len(diags) > 0 {
			t.Fatalf("%s: %v", value, diags)
		}
		if got := codesWith(ValidateRecord(*record), AttrSeq); !reflect.DeepEqual(got, []string{ErrorCodeAttributeKind}) {
			t.Errorf("seq %s: %v, want attribute_kind", value, got)
		}
	}
}

// TestRecord_DayIsTheUTCDayOfTheTime holds analytics.day to the record time,
// on both sides of a UTC midnight.
func TestRecord_DayIsTheUTCDayOfTheTime(t *testing.T) {
	spectest.Proves(t, recordFeature, "a-record-is-decoded-strictly-and-validated", "the-day-is-the-utc-day-of-the-record-time")
	record, _ := parseRecordJSON(readRecordFixture(t, recordFixture("valid", "form-submit.json")))
	if record.Attributes[AttrDay] != "2026-09-02" || len(ValidateRecord(*record)) > 0 {
		t.Fatal("the form submission one millisecond before midnight is dated 2026-09-02")
	}
	record.TimeUnixNano += 1_000_000
	if got := codesWith(ValidateRecord(*record), AttrDay); !reflect.DeepEqual(got, []string{ErrorCodeInvalidTimestamp}) {
		t.Errorf("a record past midnight dated the day before: %v", got)
	}
	record.Attributes[AttrDay] = "2026-09-03"
	if diags := ValidateRecord(*record); len(diags) > 0 {
		t.Errorf("the next day: %v", diags)
	}
	record.TimeUnixNano = 0
	if got := codesWith(ValidateRecord(*record), "timeUnixNano"); !reflect.DeepEqual(got, []string{ErrorCodeInvalidTimestamp}) {
		t.Errorf("a zero time: %v", got)
	}
}

// TestRecord_NormalizeStripsUndefinedAttributes runs the normalize corpus: a
// sender's own attribute, such as an address, never reaches the store.
func TestRecord_NormalizeStripsUndefinedAttributes(t *testing.T) {
	spectest.Proves(t, recordFeature, "the-collector-keeps-only-what-the-record-defines", "undefined-attributes-are-stripped")
	paths := recordFixturePaths(t, "normalize")
	if len(paths) == 0 {
		t.Fatal("no normalize fixture")
	}
	for _, path := range paths {
		var pair struct {
			Record     json.RawMessage `json:"record"`
			Normalized json.RawMessage `json:"normalized"`
		}
		if err := json.Unmarshal(readRecordFixture(t, path), &pair); err != nil {
			t.Fatal(err)
		}
		input, diags := parseAndValidateRecord(pair.Record)
		if input == nil || len(diags) > 0 {
			t.Fatalf("%s: the input does not validate: %v", filepath.Base(path), diags)
		}
		want, _ := parseRecordJSON(pair.Normalized)
		got := NormalizeRecord(*input)
		if !reflect.DeepEqual(got, *want) {
			t.Errorf("%s:\n got %+v\nwant %+v", filepath.Base(path), got, *want)
		}
		for key := range got.Attributes {
			if !IsRecordAttribute(key) {
				t.Errorf("%s keeps %s", filepath.Base(path), key)
			}
		}
	}
}

// TestRecord_OnlyAServerPageViewKeepsItsTrace holds the one join the record
// carries to a server page view.
func TestRecord_OnlyAServerPageViewKeepsItsTrace(t *testing.T) {
	spectest.Proves(t, recordFeature, "the-collector-keeps-only-what-the-record-defines", "only-a-server-page-view-keeps-its-trace")
	want := map[string]bool{
		"server-page-view.json":  true,
		"minimal-page-view.json": true,
		"client-page-view.json":  false,
		"action.json":            false,
		"form-submit.json":       false,
	}
	for name, keeps := range want {
		record, _ := parseRecordJSON(readRecordFixture(t, recordFixture("valid", name)))
		record.TraceID, record.SpanID = "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7"
		normalized := NormalizeRecord(*record)
		if RecordKeepsTrace(*record) != keeps || (normalized.TraceID != "") != keeps || (normalized.SpanID != "") != keeps {
			t.Errorf("%s: keeps the trace %v, want %v", name, normalized.TraceID != "", keeps)
		}
	}
	record, _ := parseRecordJSON(readRecordFixture(t, recordFixture("valid", "server-page-view.json")))
	record.TraceID = strings.Repeat("0", 32)
	if got := codesWith(ValidateRecord(*record), "traceId"); !reflect.DeepEqual(got, []string{ErrorCodeInvalidValue}) {
		t.Errorf("a zero trace id: %v", got)
	}
}

// TestRecord_MappingRecordsValidate checks the Go side of the mapping corpus:
// the record the TypeScript sink must build for each event is one the
// collector admits, and none of the event's private columns reaches it.
func TestRecord_MappingRecordsValidate(t *testing.T) {
	spectest.Proves(t, recordFeature, "the-typescript-mapping-follows-the-corpus", "every-mapping-fixture-validates")
	paths := recordFixturePaths(t, "mapping")
	if len(paths) < 4 {
		t.Fatalf("%d mapping fixtures, want at least 4", len(paths))
	}
	for _, path := range paths {
		var pair struct {
			Event   map[string]any  `json:"event"`
			Visitor string          `json:"visitor"`
			Record  json.RawMessage `json:"record"`
		}
		if err := json.Unmarshal(readRecordFixture(t, path), &pair); err != nil {
			t.Fatal(err)
		}
		record, diags := parseAndValidateRecord(pair.Record)
		if record == nil || len(diags) > 0 {
			t.Errorf("%s: %v", filepath.Base(path), diags)
			continue
		}
		if record.Attributes[AttrVisitor] != pair.Visitor {
			t.Errorf("%s: the visitor is not the daily hash given", filepath.Base(path))
		}
		for _, column := range []string{"user_id", "props", "referrer", "visitor_id"} {
			if _, ok := record.Attributes["analytics."+column]; ok {
				t.Errorf("%s forwards %s", filepath.Base(path), column)
			}
		}
		if !RecordKeepsTrace(*record) && record.TraceID != "" {
			t.Errorf("%s carries a trace it may not keep", filepath.Base(path))
		}
	}
}

func recordFixture(kind, name string) string {
	return filepath.Join("fixtures", "record", kind, name)
}

func recordFixturePaths(t *testing.T, kind string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("fixtures", "record", kind, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(paths)
	return paths
}

func readRecordFixture(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// codesWith lists the codes of the diagnostics on one field.
func codesWith(diags []diag.Diagnostic, field string) []string {
	var codes []string
	for _, d := range diags {
		if d.Field == field {
			codes = append(codes, d.Code)
		}
	}
	return codes
}

// TestRecord_EventRules holds the rules that tie an attribute to its event:
// a client event carries its session, a form submission its outcome, and a
// page view a route of its own.
func TestRecord_EventRules(t *testing.T) {
	spectest.Proves(t, recordFeature, "a-record-is-decoded-strictly-and-validated", "every-valid-record-validates-and-every-invalid-one-is-refused")
	cases := []struct {
		fixture string
		mutate  func(map[string]any)
		field   string
		code    string
	}{
		{"client-page-view.json", func(a map[string]any) { delete(a, AttrSessionID) }, AttrSessionID, ErrorCodeMissingAttribute},
		{"form-submit.json", func(a map[string]any) { delete(a, AttrOutcome) }, AttrOutcome, ErrorCodeMissingAttribute},
		{"server-page-view.json", func(a map[string]any) { a[AttrRoute] = RouteNone }, AttrRoute, ErrorCodeInvalidRoute},
		{"server-page-view.json", func(a map[string]any) { a[AttrRoute] = "/docs/*/x" }, AttrRoute, ErrorCodeInvalidRoute},
		{"server-page-view.json", func(a map[string]any) { a[AttrSeq] = json.Number("2") }, AttrSeq, ""},
		{"server-page-view.json", func(a map[string]any) { a[AttrSeq] = 2.0 }, AttrSeq, ErrorCodeAttributeKind},
	}
	for _, c := range cases {
		record, _ := parseRecordJSON(readRecordFixture(t, recordFixture("valid", c.fixture)))
		c.mutate(record.Attributes)
		got := codesWith(ValidateRecord(*record), c.field)
		var want []string
		if c.code != "" {
			want = []string{c.code}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s, %s: %v, want %v", c.fixture, c.field, got, want)
		}
	}
	for _, route := range []string{"/*", "/docs/*", "/a/[id]/*", "/"} {
		if !isRecordRoute(route) {
			t.Errorf("route %q refused", route)
		}
	}
}

// parseRecordJSON decodes one record document, the JSON shape of the corpus
// (`fixtures/record/`), not an OTLP request: a collector builds a Record from
// the OTLP log record it decoded. It rejects an undefined top-level member. An attribute decodes to
// a string or an int64; any other JSON value is left as decoded, and
// ValidateRecord reports it as analytics.attribute_kind. It returns only
// decode diagnostics.
func parseRecordJSON(data []byte) (*Record, []diag.Diagnostic) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	dec.UseNumber()

	var record Record
	if err := dec.Decode(&record); err != nil {
		return nil, []diag.Diagnostic{decodeDiagnostic(err)}
	}
	for key, value := range record.Attributes {
		if number, ok := value.(json.Number); ok {
			if integer, err := number.Int64(); err == nil {
				record.Attributes[key] = integer
			}
		}
	}
	return &record, nil
}

// parseAndValidateRecord decodes a record document strictly and, when it
// decodes, validates it.
func parseAndValidateRecord(data []byte) (*Record, []diag.Diagnostic) {
	record, diags := parseRecordJSON(data)
	if diag.HasErrors(diags) {
		return nil, diags
	}
	return record, ValidateRecord(*record)
}

// grammarCase is one row of fixtures/record/grammar.json, the edge corpus the
// TypeScript sink's guards run too.
type grammarCase struct {
	Attribute string `json:"attribute"`
	Value     any    `json:"value"`
	Valid     bool   `json:"valid"`
	Case      string `json:"case"`
}

// TestRecord_GrammarCorpus holds each bound and pattern the sink guards to
// the shared edge corpus: a value the corpus calls valid validates on a
// server page view, and one it refuses yields a diagnostic on its field.
func TestRecord_GrammarCorpus(t *testing.T) {
	spectest.Proves(t, recordFeature, "a-record-is-decoded-strictly-and-validated", "every-valid-record-validates-and-every-invalid-one-is-refused")
	var corpus struct {
		Base  string        `json:"base"`
		Cases []grammarCase `json:"cases"`
	}
	dec := json.NewDecoder(bytes.NewReader(readRecordFixture(t, filepath.Join("fixtures", "record", "grammar.json"))))
	dec.UseNumber()
	if err := dec.Decode(&corpus); err != nil {
		t.Fatal(err)
	}
	if len(corpus.Cases) < 40 {
		t.Fatalf("%d grammar cases, want at least 40", len(corpus.Cases))
	}
	for _, c := range corpus.Cases {
		record, _ := parseRecordJSON(readRecordFixture(t, filepath.Join("fixtures", "record", corpus.Base)))
		switch c.Attribute {
		case "traceId":
			record.TraceID = c.Value.(string)
		case "spanId":
			record.SpanID = c.Value.(string)
		default:
			record.Attributes[c.Attribute] = c.Value
		}
		got := codesWith(ValidateRecord(*record), c.Attribute)
		if (len(got) == 0) != c.Valid {
			t.Errorf("%s %v (%s): diagnostics %v, valid %v", c.Attribute, c.Value, c.Case, got, c.Valid)
		}
	}
}

// TestRecord_MessagesAndEncoding keeps a sender's value from growing a
// diagnostic, and refuses a string that is not UTF-8, which the store would
// refuse with the whole batch.
func TestRecord_MessagesAndEncoding(t *testing.T) {
	spectest.Proves(t, recordFeature, "a-record-is-decoded-strictly-and-validated", "every-valid-record-validates-and-every-invalid-one-is-refused")
	record, _ := parseRecordJSON(readRecordFixture(t, recordFixture("valid", "server-page-view.json")))
	record.Attributes[AttrEventID] = strings.Repeat("x", 1<<20)
	record.Attributes[AttrAppVersion] = "\xff\xfe"
	diags := ValidateRecord(*record)
	if got := codesWith(diags, AttrAppVersion); !reflect.DeepEqual(got, []string{ErrorCodeInvalidValue}) {
		t.Errorf("invalid UTF-8: %v", got)
	}
	for _, d := range diags {
		if len(d.Message) > 200 {
			t.Errorf("%s: a %d-byte message", d.Field, len(d.Message))
		}
	}
	if got := excerpt("a" + strings.Repeat("é", 40)); !strings.HasSuffix(got, "…") || !utf8.ValidString(got) {
		t.Errorf("excerpt cuts a character: %q", got)
	}
	normalized := NormalizeRecord(Record{Attributes: map[string]any{AttrSeq: json.Number("3"), AttrRoute: "/"}})
	if normalized.Attributes[AttrSeq] != int64(3) {
		t.Errorf("NormalizeRecord keeps %T for an integer", normalized.Attributes[AttrSeq])
	}
}
