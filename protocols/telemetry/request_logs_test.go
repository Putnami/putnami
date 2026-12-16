package telemetry

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// RequestLogsFixture is fixtures/conventions/request-logs.json, which the Go
// and TypeScript runtimes read too.
type RequestLogsFixture struct {
	Levels      []string    `json:"levels"`
	Defaults    AccessTable `json:"defaults"`
	AccessCases []struct {
		Name          string      `json:"name"`
		Status        int         `json:"status"`
		Route         AccessTable `json:"route"`
		Service       AccessTable `json:"service"`
		Directive     string      `json:"directive"`
		MayAddRecords bool        `json:"mayAddRecords"`
		Level         string      `json:"level"`
	} `json:"accessCases"`
	LoweringScenarios []struct {
		Name          string            `json:"name"`
		Level         string            `json:"level"`
		Levels        map[string]string `json:"levels"`
		MayAddRecords bool              `json:"mayAddRecords"`
		Events        []struct {
			AtSecond  int64  `json:"atSecond"`
			Directive string `json:"directive"`
			Logger    string `json:"logger"`
			Record    string `json:"record"`
			Emitted   bool   `json:"emitted"`
		} `json:"events"`
	} `json:"loweringScenarios"`
	Trace struct {
		Header           string `json:"header"`
		CloudTraceHeader string `json:"cloudTraceHeader"`
		Fields           struct {
			TraceID   string `json:"traceId"`
			SpanID    string `json:"spanId"`
			RequestID string `json:"requestId"`
		} `json:"fields"`
		MaxRequestIDBytes int `json:"maxRequestIdBytes"`
		IdentityCases     []struct {
			Name    string            `json:"name"`
			Headers map[string]string `json:"headers"`
			Source  string            `json:"source"`
			TraceID string            `json:"traceId"`
		} `json:"identityCases"`
		ResponseCases []struct {
			TraceID string `json:"traceId"`
			SpanID  string `json:"spanId"`
			Sampled bool   `json:"sampled"`
			Header  string `json:"header"`
		} `json:"responseCases"`
	} `json:"trace"`
}

func readRequestLogsFixture(t *testing.T) RequestLogsFixture {
	t.Helper()
	data, err := os.ReadFile("fixtures/conventions/request-logs.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture RequestLogsFixture
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&fixture); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	return fixture
}

func TestRequestLogs_TheConventionsMatchTheirFixture(t *testing.T) {
	fixture := readRequestLogsFixture(t)
	if !slices.Equal(fixture.Levels, AccessLevels()) {
		t.Errorf("levels = %v, want %v", fixture.Levels, AccessLevels())
	}
	if !maps.Equal(fixture.Defaults, DefaultAccessTable()) {
		t.Errorf("defaults = %v, want %v", fixture.Defaults, DefaultAccessTable())
	}
	trace := fixture.Trace
	if trace.Header != HeaderTraceResponse || trace.CloudTraceHeader != HeaderCloudTraceContext {
		t.Errorf("headers = %q, %q", trace.Header, trace.CloudTraceHeader)
	}
	if trace.Fields.TraceID != AttrLogTraceID || trace.Fields.SpanID != AttrLogSpanID || trace.Fields.RequestID != AttrLogRequestID {
		t.Errorf("fields = %+v", trace.Fields)
	}
	if trace.MaxRequestIDBytes != MaxRequestIDBytes {
		t.Errorf("maxRequestIdBytes = %d, want %d", trace.MaxRequestIDBytes, MaxRequestIDBytes)
	}
	for _, c := range trace.IdentityCases {
		id, source := RequestTraceID(c.Headers[HeaderTraceparent], c.Headers[HeaderPutnamiTraceparent], c.Headers[HeaderCloudTraceContext])
		if source != c.Source || id != c.TraceID {
			t.Errorf("%s: RequestTraceID = %q from %q, want %q from %q", c.Name, id, source, c.TraceID, c.Source)
		}
	}
	for _, c := range trace.ResponseCases {
		if got := FormatTraceResponse(c.TraceID, c.SpanID, c.Sampled); got != c.Header {
			t.Errorf("FormatTraceResponse(%s, %s, %v) = %q, want %q", c.TraceID, c.SpanID, c.Sampled, got, c.Header)
		}
	}
}

func TestRequestLogs_ResolvesTheFixtureAccessLevels(t *testing.T) {
	spectest.Proves(t, "telemetry/request-logs", "access-level-lookup", "the-go-runtime-resolves-the-fixture-access-levels")
	fixture := readRequestLogsFixture(t)
	if len(fixture.AccessCases) == 0 {
		t.Fatal("the fixture holds no access case")
	}
	for _, c := range fixture.AccessCases {
		var directive AccessTable
		if c.Directive != "" {
			table, ok := ParseLogAccess(c.Directive)
			if !ok {
				t.Fatalf("%s: ParseLogAccess(%q) is void", c.Name, c.Directive)
			}
			directive = table
		}
		got := ResolveAccessLevel(c.Status, directive, AccessTableFromConfig(c.Route), AccessTableFromConfig(c.Service), c.MayAddRecords)
		if got != c.Level {
			t.Errorf("%s: level = %q, want %q", c.Name, got, c.Level)
		}
	}
}

func TestRequestLogs_AConfigTableDropsUnknownEntries(t *testing.T) {
	got := AccessTableFromConfig(map[string]string{"4XX": " Warn ", "404": "off", "6xx": "info", "200": "loud", "abc": "info"})
	if want := (AccessTable{"4xx": "warn", "404": "off"}); !maps.Equal(got, want) {
		t.Errorf("table = %v, want %v", got, want)
	}
}

func TestRequestLogs_AnUnknownVisibilityIsBelowEveryLevel(t *testing.T) {
	if AccessVisibility("loud") != -1 || AccessVisibility(AccessOff) != 0 || AccessVisibility("error") != 4 {
		t.Error("visibility ranks changed")
	}
	if _, ok := (AccessTable{}).Entry(200); ok {
		t.Error("an empty table has an entry")
	}
}

func TestRequestLogs_LowerLogLevelNeedsTheOptIn(t *testing.T) {
	directive := mustParseDirective(t, "log-level-lower=debug, ttl=60")
	if got := directive.LowerLogLevel("warn", false); got != "warn" {
		t.Errorf("without the opt-in = %q, want warn", got)
	}
	if got := directive.LowerLogLevel("warn", true); got != "debug" {
		t.Errorf("with the opt-in = %q, want debug", got)
	}
	if got := mustParseDirective(t, "log-level-lower=error, ttl=60").LowerLogLevel("info", true); got != "info" {
		t.Errorf("a lowering raised the level to %q", got)
	}
}
