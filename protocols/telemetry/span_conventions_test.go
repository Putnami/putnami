package telemetry

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

const spanFeature = "telemetry/otlp-push-contract"

// readSpanFixture strictly decodes a fixture of fixtures/conventions, which
// the TypeScript runtime reads too.
func readSpanFixture(t *testing.T, name string, v any) {
	t.Helper()
	data, err := os.ReadFile("fixtures/conventions/" + name)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(v); err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
}

// normalized turns the json.Number attribute values of a decoded fixture
// span into the int64 the builders return.
func normalized(t *testing.T, span SpanShape) SpanShape {
	t.Helper()
	attrs := map[string]any{}
	for key, value := range span.Attributes {
		if number, ok := value.(json.Number); ok {
			n, err := number.Int64()
			if err != nil {
				t.Fatalf("attribute %s = %v is no integer", key, number)
			}
			value = n
		}
		attrs[key] = value
	}
	span.Attributes = attrs
	return span
}

func assertSpan(t *testing.T, got, want SpanShape) {
	t.Helper()
	want = normalized(t, want)
	if !reflect.DeepEqual(got, want) {
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(want)
		t.Errorf("span\n got %s\nwant %s", gotJSON, wantJSON)
	}
	if violations := CheckSubResourceSpan(got); len(violations) != 0 {
		t.Errorf("CheckSubResourceSpan = %+v, want none", violations)
	}
}

type attributeSets struct {
	Required []string `json:"required"`
	Optional []string `json:"optional"`
}

func assertAttributeSets(t *testing.T, family string, got attributeSets) {
	t.Helper()
	rules := spanFamilies[family]
	if !slices.Equal(got.Required, rules.required) || !slices.Equal(got.Optional, rules.optional) {
		t.Errorf("%s attributes = %+v, want required %v optional %v", family, got, rules.required, rules.optional)
	}
}

type invalidSpan struct {
	Name       string          `json:"name"`
	Span       SpanShape       `json:"span"`
	Violations []SpanViolation `json:"violations"`
}

type databaseFixture struct {
	Kind           SpanKind      `json:"kind"`
	System         string        `json:"system"`
	BatchOperation string        `json:"batchOperation"`
	FailureMessage string        `json:"failureMessage"`
	Attributes     attributeSets `json:"attributes"`
	Transaction    struct {
		Name     string   `json:"name"`
		Kind     SpanKind `json:"kind"`
		Outcomes []string `json:"outcomes"`
		attributeSets
	} `json:"transaction"`
	MaxQueryTextLength int `json:"maxQueryTextLength"`
	QueryText          []struct {
		Name      string `json:"name"`
		Statement string `json:"statement"`
		Text      string `json:"text"`
	} `json:"queryText"`
	Summaries []struct {
		Name       string `json:"name"`
		Statement  string `json:"statement"`
		Operation  string `json:"operation"`
		Collection string `json:"collection"`
	} `json:"summaries"`
	Cases []struct {
		Name      string            `json:"name"`
		Operation DatabaseOperation `json:"operation"`
		Span      SpanShape         `json:"span"`
	} `json:"cases"`
	Transactions []struct {
		Name        string              `json:"name"`
		Transaction DatabaseTransaction `json:"transaction"`
		Span        SpanShape           `json:"span"`
	} `json:"transactions"`
	Invalid []invalidSpan `json:"invalid"`
}

func (f *databaseFixture) UnmarshalJSON(data []byte) error {
	type plain databaseFixture
	var raw struct {
		plain
		Transaction struct {
			Name     string   `json:"name"`
			Kind     SpanKind `json:"kind"`
			Outcomes []string `json:"outcomes"`
			Required []string `json:"required"`
			Optional []string `json:"optional"`
		} `json:"transaction"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(&raw); err != nil {
		return err
	}
	*f = databaseFixture(raw.plain)
	f.Transaction.Name, f.Transaction.Kind, f.Transaction.Outcomes = raw.Transaction.Name, raw.Transaction.Kind, raw.Transaction.Outcomes
	f.Transaction.Required, f.Transaction.Optional = raw.Transaction.Required, raw.Transaction.Optional
	return nil
}

// TestSpanConventions_Database keeps DatabaseSpan and DatabaseTransactionSpan
// equal to fixtures/conventions/database-spans.json.
func TestSpanConventions_Database(t *testing.T) {
	spectest.Proves(t, spanFeature, "database-spans-are-shared", "the-database-span-convention-matches-its-fixture")
	spectest.Proves(t, spanFeature, "database-transactions-parent-their-queries", "the-database-span-convention-matches-its-fixture")
	var fixture databaseFixture
	readSpanFixture(t, "database-spans.json", &fixture)
	if fixture.Kind != SpanKindClient || fixture.System != DBSystemPostgreSQL || fixture.BatchOperation != DBOperationBatch ||
		fixture.FailureMessage != DBFailureMessage || fixture.MaxQueryTextLength != MaxQueryTextLength {
		t.Errorf("database constants = %+v", fixture)
	}
	assertAttributeSets(t, SpanFamilyDatabase, fixture.Attributes)
	tx := fixture.Transaction
	if tx.Name != DBTransactionSpanName || tx.Kind != SpanKindInternal || !slices.Equal(tx.Outcomes, []string{DBTransactionCommit, DBTransactionRollback}) {
		t.Errorf("transaction = %+v", tx)
	}
	assertAttributeSets(t, SpanFamilyTransaction, tx.attributeSets)
	if len(fixture.Cases) == 0 || len(fixture.Transactions) == 0 {
		t.Fatal("the fixture holds no database or no transaction case")
	}
	for _, c := range fixture.Cases {
		t.Run(c.Name, func(t *testing.T) { assertSpan(t, DatabaseSpan(c.Operation), c.Span) })
	}
	for _, c := range fixture.Transactions {
		t.Run(c.Name, func(t *testing.T) { assertSpan(t, DatabaseTransactionSpan(c.Transaction), c.Span) })
	}
}

type httpClientFixture struct {
	Kind                  SpanKind `json:"kind"`
	KnownMethods          []string `json:"knownMethods"`
	OtherMethod           string   `json:"otherMethod"`
	OtherMethodNamePrefix string   `json:"otherMethodNamePrefix"`
	FailureMessage        string   `json:"failureMessage"`
	ErrorStatusFrom       int      `json:"errorStatusFrom"`
	Propagation           struct {
		Headers []string `json:"headers"`
		Rule    string   `json:"rule"`
	} `json:"propagation"`
	Attributes       attributeSets `json:"attributes"`
	MaxURLFullLength int           `json:"maxURLFullLength"`
	URLs             []struct {
		Name     string `json:"name"`
		URL      string `json:"url"`
		Redacted string `json:"redacted"`
	} `json:"urls"`
	Cases []struct {
		Name    string            `json:"name"`
		Request HTTPClientRequest `json:"request"`
		Span    SpanShape         `json:"span"`
	} `json:"cases"`
	Invalid []invalidSpan `json:"invalid"`
}

// TestSpanConventions_HTTPClient keeps HTTPClientSpan equal to
// fixtures/conventions/http-client-spans.json.
func TestSpanConventions_HTTPClient(t *testing.T) {
	spectest.Proves(t, spanFeature, "outbound-http-spans-are-shared", "the-outbound-http-span-convention-matches-its-fixture")
	var fixture httpClientFixture
	readSpanFixture(t, "http-client-spans.json", &fixture)
	if fixture.Kind != SpanKindClient || !slices.Equal(fixture.KnownMethods, HTTPClientKnownMethods()) ||
		fixture.OtherMethod != HTTPMethodOther || fixture.OtherMethodNamePrefix != "HTTP" ||
		fixture.FailureMessage != HTTPClientFailureMessage || fixture.ErrorStatusFrom != 400 ||
		fixture.MaxURLFullLength != MaxURLFullLength {
		t.Errorf("http client constants = %+v", fixture)
	}
	if !slices.Equal(fixture.Propagation.Headers, []string{"traceparent", HeaderPutnamiTraceparent}) {
		t.Errorf("propagation headers = %v", fixture.Propagation.Headers)
	}
	if _, err := os.Stat("fixtures/conventions/" + fixture.Propagation.Rule); err != nil {
		t.Errorf("propagation rule: %v", err)
	}
	assertAttributeSets(t, SpanFamilyHTTPClient, fixture.Attributes)
	if len(fixture.Cases) == 0 {
		t.Fatal("the fixture holds no case")
	}
	for _, c := range fixture.Cases {
		t.Run(c.Name, func(t *testing.T) { assertSpan(t, HTTPClientSpan(c.Request), c.Span) })
	}
}

type storageFixture struct {
	Kind               SpanKind      `json:"kind"`
	Operations         []string      `json:"operations"`
	Systems            []string      `json:"systems"`
	ErrorTypes         []string      `json:"errorTypes"`
	CredentialMarkers  []string      `json:"credentialMarkers"`
	FailureMessage     string        `json:"failureMessage"`
	Attributes         attributeSets `json:"attributes"`
	MaxObjectKeyLength int           `json:"maxObjectKeyLength"`
	Keys               []struct {
		Name     string  `json:"name"`
		Key      string  `json:"key"`
		Recorded *string `json:"recorded"`
	} `json:"keys"`
	Cases []struct {
		Name      string           `json:"name"`
		Operation StorageOperation `json:"operation"`
		Span      SpanShape        `json:"span"`
	} `json:"cases"`
	Invalid []invalidSpan `json:"invalid"`
}

// TestSpanConventions_Storage keeps StorageSpan equal to
// fixtures/conventions/storage-spans.json.
func TestSpanConventions_Storage(t *testing.T) {
	spectest.Proves(t, spanFeature, "storage-spans-are-shared", "the-storage-span-convention-matches-its-fixture")
	var fixture storageFixture
	readSpanFixture(t, "storage-spans.json", &fixture)
	if fixture.Kind != SpanKindClient || !slices.Equal(fixture.Operations, StorageOperations()) ||
		!slices.Equal(fixture.Systems, StorageSystems()) || !slices.Equal(fixture.ErrorTypes, StorageErrorTypes()) ||
		!slices.Equal(fixture.CredentialMarkers, CredentialMarkers()) || fixture.FailureMessage != StorageFailureMessage ||
		fixture.MaxObjectKeyLength != MaxObjectKeyLength {
		t.Errorf("storage constants = %+v", fixture)
	}
	assertAttributeSets(t, SpanFamilyStorage, fixture.Attributes)
	if len(fixture.Cases) == 0 {
		t.Fatal("the fixture holds no case")
	}
	for _, c := range fixture.Cases {
		t.Run(c.Name, func(t *testing.T) { assertSpan(t, StorageSpan(c.Operation), c.Span) })
	}
}

type publishFixture struct {
	Kind           SpanKind          `json:"kind"`
	NamePrefix     string            `json:"namePrefix"`
	Operation      string            `json:"operation"`
	OperationType  string            `json:"operationType"`
	Systems        map[string]string `json:"systems"`
	FailureMessage string            `json:"failureMessage"`
	TraceContext   string            `json:"traceContext"`
	Attributes     attributeSets     `json:"attributes"`
	Cases          []struct {
		Name      string           `json:"name"`
		Operation PublishOperation `json:"operation"`
		Span      SpanShape        `json:"span"`
	} `json:"cases"`
	Invalid []invalidSpan `json:"invalid"`
}

// TestSpanConventions_Publish keeps PublishSpan equal to
// fixtures/conventions/publish-spans.json.
func TestSpanConventions_Publish(t *testing.T) {
	spectest.Proves(t, spanFeature, "publish-spans-are-shared", "the-publish-span-convention-matches-its-fixture")
	var fixture publishFixture
	readSpanFixture(t, "publish-spans.json", &fixture)
	if fixture.Kind != SpanKindProducer || fixture.NamePrefix != PublishSpanNamePrefix ||
		fixture.Operation != MessagingOperationPublish || fixture.OperationType != MessagingOperationTypeSend ||
		fixture.FailureMessage != PublishFailureMessage {
		t.Errorf("publish constants = %+v", fixture)
	}
	for transport, system := range fixture.Systems {
		if got := MessagingSystemOf(transport); got != system {
			t.Errorf("MessagingSystemOf(%q) = %q, want %q", transport, got, system)
		}
	}
	if got := MessagingSystemOf("memory"); got != "memory" {
		t.Errorf("MessagingSystemOf(memory) = %q", got)
	}
	if _, err := os.Stat("fixtures/conventions/" + fixture.TraceContext); err != nil {
		t.Errorf("trace context rule: %v", err)
	}
	assertAttributeSets(t, SpanFamilyPublish, fixture.Attributes)
	if len(fixture.Cases) == 0 {
		t.Fatal("the fixture holds no case")
	}
	for _, c := range fixture.Cases {
		t.Run(c.Name, func(t *testing.T) { assertSpan(t, PublishSpan(c.Operation), c.Span) })
	}
}

// TestSpanConventions_Redaction keeps SanitizeQueryText, SummarizeQuery,
// RedactURL and StorageObjectKey equal to their fixture cases, and each
// redacted value stable when redacted again.
func TestSpanConventions_Redaction(t *testing.T) {
	spectest.Proves(t, spanFeature, "sub-resource-span-attributes-are-redacted", "the-redaction-rules-match-their-fixtures")
	var db databaseFixture
	readSpanFixture(t, "database-spans.json", &db)
	for _, c := range db.QueryText {
		t.Run("query/"+c.Name, func(t *testing.T) {
			got := SanitizeQueryText(c.Statement)
			if got != c.Text {
				t.Errorf("SanitizeQueryText(%q) = %q, want %q", c.Statement, got, c.Text)
			}
			if again := SanitizeQueryText(got); again != got {
				t.Errorf("SanitizeQueryText is not stable: %q then %q", got, again)
			}
		})
	}
	for _, c := range db.Summaries {
		t.Run("summary/"+c.Name, func(t *testing.T) {
			operation, collection := SummarizeQuery(SanitizeQueryText(c.Statement))
			if operation != c.Operation || collection != c.Collection {
				t.Errorf("SummarizeQuery(%q) = %q, %q, want %q, %q", c.Statement, operation, collection, c.Operation, c.Collection)
			}
		})
	}
	var http httpClientFixture
	readSpanFixture(t, "http-client-spans.json", &http)
	for _, c := range http.URLs {
		t.Run("url/"+c.Name, func(t *testing.T) {
			got := RedactURL(c.URL)
			if got != c.Redacted {
				t.Errorf("RedactURL(%q) = %q, want %q", c.URL, got, c.Redacted)
			}
			if got != "" && RedactURL(got) != got {
				t.Errorf("RedactURL is not stable for %q", got)
			}
		})
	}
	var storage storageFixture
	readSpanFixture(t, "storage-spans.json", &storage)
	for _, c := range storage.Keys {
		t.Run("key/"+c.Name, func(t *testing.T) {
			got, ok := StorageObjectKey(c.Key)
			switch {
			case c.Recorded == nil && ok:
				t.Errorf("StorageObjectKey(%q) = %q, want it left out", c.Key, got)
			case c.Recorded != nil && (!ok || got != *c.Recorded):
				t.Errorf("StorageObjectKey(%q) = %q, %v, want %q", c.Key, got, ok, *c.Recorded)
			}
		})
	}
}

type sharedSpanFixture struct {
	Rules               []string            `json:"rules"`
	Families            []string            `json:"families"`
	MaxAttributeLength  int                 `json:"maxAttributeLength"`
	TruncationMarker    string              `json:"truncationMarker"`
	TransportErrorTypes []string            `json:"transportErrorTypes"`
	SuccessStatus       string              `json:"successStatus"`
	ErrorStatusCode     StatusCode          `json:"errorStatusCode"`
	ViolationOrder      map[string][]string `json:"violationOrder"`
	Invalid             []invalidSpan       `json:"invalid"`
}

// TestSpanConventions_InvalidSpansAreRefused runs the invalid spans of every
// span fixture through CheckSubResourceSpan, which must report exactly the
// rules each one names, and holds the shared bounds to
// fixtures/conventions/sub-resource-spans.json.
func TestSpanConventions_InvalidSpansAreRefused(t *testing.T) {
	spectest.Proves(t, spanFeature, "an-invalid-sub-resource-span-is-refused", "an-invalid-sub-resource-span-is-refused")
	var shared sharedSpanFixture
	readSpanFixture(t, "sub-resource-spans.json", &shared)
	if !slices.Equal(shared.Rules, SpanRules()) || shared.MaxAttributeLength != MaxAttributeLength ||
		shared.TruncationMarker != TruncationMarker || !slices.Equal(shared.TransportErrorTypes, TransportErrorTypes()) ||
		shared.SuccessStatus != "unset" || shared.ErrorStatusCode != StatusError {
		t.Errorf("shared constants = %+v", shared)
	}
	for _, family := range []string{"common", SpanFamilyDatabase, SpanFamilyTransaction, SpanFamilyHTTPClient, SpanFamilyStorage, SpanFamilyPublish} {
		if len(shared.ViolationOrder[family]) == 0 {
			t.Errorf("violationOrder names no order for %s", family)
		}
	}
	invalid := map[string][]invalidSpan{"sub-resource-spans.json": shared.Invalid}
	var db databaseFixture
	readSpanFixture(t, "database-spans.json", &db)
	invalid["database-spans.json"] = db.Invalid
	var http httpClientFixture
	readSpanFixture(t, "http-client-spans.json", &http)
	invalid["http-client-spans.json"] = http.Invalid
	var storage storageFixture
	readSpanFixture(t, "storage-spans.json", &storage)
	invalid["storage-spans.json"] = storage.Invalid
	var publish publishFixture
	readSpanFixture(t, "publish-spans.json", &publish)
	invalid["publish-spans.json"] = publish.Invalid
	if !slices.Equal(shared.Families, []string{"database-spans.json", "http-client-spans.json", "storage-spans.json", "publish-spans.json"}) {
		t.Errorf("families = %v", shared.Families)
	}
	broken := map[string]bool{}
	for _, file := range slices.Sorted(maps.Keys(invalid)) {
		if len(invalid[file]) == 0 {
			t.Errorf("%s holds no invalid span", file)
		}
		for _, c := range invalid[file] {
			t.Run(strings.TrimSuffix(file, ".json")+"/"+c.Name, func(t *testing.T) {
				got := CheckSubResourceSpan(normalized(t, c.Span))
				if !slices.Equal(got, c.Violations) {
					t.Errorf("CheckSubResourceSpan = %+v, want %+v", got, c.Violations)
				}
				for _, v := range c.Violations {
					broken[v.Rule] = true
				}
			})
		}
	}
	for _, rule := range SpanRules() {
		if !broken[rule] {
			t.Errorf("no invalid span breaks the rule %q", rule)
		}
	}
}

// TestSpanShapeOf maps an exported OTLP span to the shape the check reads.
func TestSpanShapeOf(t *testing.T) {
	str := func(v string) *string { return &v }
	yes := true
	ratio := 0.5
	span := Span{
		Name: "GET api.example.com",
		Kind: SpanKindClient,
		Attributes: []KeyValue{
			{Key: AttrHTTPRequestMethod, Value: AnyValue{StringValue: str("GET")}},
			{Key: AttrServerAddress, Value: AnyValue{StringValue: str("api.example.com")}},
			{Key: AttrServerPort, Value: AnyValue{IntValue: str("443")}},
			{Key: AttrURLFull, Value: AnyValue{StringValue: str("https://api.example.com/")}},
		},
		Status: &SpanStatus{},
	}
	shape := SpanShapeOf(span)
	if shape.Status != nil || shape.Attributes[AttrServerPort] != int64(443) {
		t.Errorf("SpanShapeOf = %+v", shape)
	}
	if violations := CheckSubResourceSpan(shape); len(violations) != 0 {
		t.Errorf("CheckSubResourceSpan = %+v", violations)
	}
	span.Attributes = append(span.Attributes,
		KeyValue{Key: AttrHTTPResponseStatusCode, Value: AnyValue{IntValue: str("x")}},
		KeyValue{Key: "flag", Value: AnyValue{BoolValue: &yes}},
		KeyValue{Key: "ratio", Value: AnyValue{DoubleValue: &ratio}},
		KeyValue{Key: "empty"},
	)
	span.Status = &SpanStatus{Code: StatusError, Message: HTTPClientFailureMessage}
	shape = SpanShapeOf(span)
	want := []SpanViolation{
		{Rule: SpanRuleAttributeUnknown, Attribute: "empty"},
		{Rule: SpanRuleAttributeUnknown, Attribute: "flag"},
		{Rule: SpanRuleAttributeType, Attribute: AttrHTTPResponseStatusCode},
		{Rule: SpanRuleAttributeUnknown, Attribute: "ratio"},
		{Rule: SpanRuleStatus},
	}
	if got := CheckSubResourceSpan(shape); !slices.Equal(got, want) {
		t.Errorf("CheckSubResourceSpan = %+v, want %+v", got, want)
	}
}

// TestSpanConventions_Edges covers the bounds and the refusals no fixture
// case reaches.
func TestSpanConventions_Edges(t *testing.T) {
	if got := TruncateCodePoints("héllo", 3); got != "hé…" {
		t.Errorf("TruncateCodePoints = %q", got)
	}
	if got := TruncateCodePoints("héllo", 5); got != "héllo" {
		t.Errorf("TruncateCodePoints = %q", got)
	}
	for _, raw := range []string{"http://[::1/a", "http://[::1]x/a", "http://host:0/", "http://host:70000/", "http://host:+80/", "http://:80/", "http://a b/"} {
		if got := RedactURL(raw); got != "" {
			t.Errorf("RedactURL(%q) = %q, want empty", raw, got)
		}
	}
	if got := SanitizeQueryText("SELECT $tag$ never closed"); got != "SELECT ?" {
		t.Errorf("unterminated dollar quote = %q", got)
	}
	if got := SanitizeQueryText(`SELECT "never closed`); got != "SELECT ?" {
		t.Errorf("unterminated identifier = %q", got)
	}
	if got := SanitizeQueryText("SELECT 1 /* never closed"); got != "SELECT ?" {
		t.Errorf("unterminated comment = %q", got)
	}
	if got := SanitizeQueryText("SELECT $ , $a FROM t WHERE x = 1e5 AND y = 2e"); got != "SELECT $ , $a FROM t WHERE x = ? AND y = ?e" {
		t.Errorf("dollar signs and exponents = %q", got)
	}
	if got := SanitizeQueryText(`SELECT E'a\`); got != "SELECT ?" {
		t.Errorf("unterminated escape string = %q", got)
	}
	if op, coll := SummarizeQuery("INSERT INTO"); op != "INSERT" || coll != "" {
		t.Errorf("SummarizeQuery = %q, %q", op, coll)
	}
	if op, coll := SummarizeQuery("SELECT * FROM s."); op != "SELECT" || coll != "" {
		t.Errorf("SummarizeQuery = %q, %q", op, coll)
	}
	if op, coll := SummarizeQuery("DELETE"); op != "DELETE" || coll != "" {
		t.Errorf("SummarizeQuery = %q, %q", op, coll)
	}
	if span := DatabaseSpan(DatabaseOperation{Statements: nil, Collection: "tasks"}); span.Name != "tasks" {
		t.Errorf("DatabaseSpan name = %q", span.Name)
	}
	if span := HTTPClientSpan(HTTPClientRequest{Method: "GET", URL: "/relative"}); span.Name != "GET" {
		t.Errorf("HTTPClientSpan name = %q", span.Name)
	}
	if span := DatabaseTransactionSpan(DatabaseTransaction{System: "mysql", Outcome: DBTransactionCommit}); span.Attributes[AttrDBSystemName] != "mysql" {
		t.Errorf("DatabaseTransactionSpan = %+v", span)
	}
	checks := []struct {
		span SpanShape
		want []SpanViolation
	}{
		{
			SpanShape{Name: "GET api.example.com", Kind: SpanKindClient, Attributes: map[string]any{
				AttrHTTPRequestMethod: "GET", AttrHTTPRequestMethodOriginal: "GET", AttrServerAddress: "api.example.com",
				AttrServerPort: int64(443), AttrURLFull: "https://api.example.com/", AttrHTTPResponseStatusCode: int64(200), AttrErrorType: "timeout",
			}, Status: &SpanStatus{Code: StatusError, Message: HTTPClientFailureMessage}},
			[]SpanViolation{{Rule: SpanRuleAttributeUnknown, Attribute: AttrHTTPRequestMethodOriginal}},
		},
		{
			SpanShape{Name: "GET api.example.com", Kind: SpanKindClient, Attributes: map[string]any{
				AttrHTTPRequestMethod: "GET", AttrServerAddress: "api.example.com", AttrServerPort: int64(443),
				AttrURLFull: "https://api.example.com/", AttrErrorType: "dns",
			}, Status: &SpanStatus{Code: StatusError, Message: HTTPClientFailureMessage}},
			[]SpanViolation{{Rule: SpanRuleAttributeValue, Attribute: AttrErrorType}},
		},
		{
			SpanShape{Name: "get uploads", Kind: SpanKindClient, Attributes: map[string]any{
				AttrStorageSystem: "gcs", AttrStorageBucket: "uploads", AttrStorageOperation: "get", AttrErrorType: "boom",
			}, Status: &SpanStatus{Code: StatusError, Message: StorageFailureMessage}},
			[]SpanViolation{{Rule: SpanRuleAttributeValue, Attribute: AttrErrorType}},
		},
		{
			SpanShape{Name: "publish t", Kind: SpanKindProducer, Attributes: map[string]any{
				AttrMessagingOperation: "send", AttrMessagingOperationType: MessagingOperationTypeSend, AttrMessagingDestination: "t",
			}},
			[]SpanViolation{{Rule: SpanRuleAttributeValue, Attribute: AttrMessagingOperation}},
		},
		{
			SpanShape{Name: "SELECT", Kind: SpanKindClient, Attributes: map[string]any{
				AttrDBSystemName: "postgresql", AttrDBOperationName: "SELECT", AttrDBResponseStatusCode: "23505", AttrServerPort: int64(-1),
			}},
			[]SpanViolation{{Rule: SpanRuleAttributeType, Attribute: AttrServerPort}, {Rule: SpanRuleAttributeValue, Attribute: AttrDBResponseStatusCode}, {Rule: SpanRuleName}},
		},
		{
			SpanShape{Name: "transaction", Kind: SpanKindInternal, Attributes: map[string]any{AttrDBSystemName: "postgresql", AttrDBTransactionOutcome: ""}},
			[]SpanViolation{{Rule: SpanRuleAttributeType, Attribute: AttrDBTransactionOutcome}},
		},
		{
			SpanShape{Name: "tx", Kind: SpanKindInternal, Attributes: map[string]any{AttrDBSystemName: "postgresql", AttrDBTransactionOutcome: "commit"}},
			[]SpanViolation{{Rule: SpanRuleName}},
		},
		{
			SpanShape{Name: "GET api.example.com", Kind: SpanKindClient, Attributes: map[string]any{
				AttrHTTPRequestMethod: "GET", AttrServerAddress: "api.example.com", AttrServerPort: int64(443), AttrURLFull: "https://api.example.com/",
			}, Status: &SpanStatus{Code: StatusOK}},
			[]SpanViolation{{Rule: SpanRuleStatus}},
		},
	}
	for i, c := range checks {
		if got := CheckSubResourceSpan(c.span); !slices.Equal(got, c.want) {
			t.Errorf("check %d = %+v, want %+v", i, got, c.want)
		}
	}
}
