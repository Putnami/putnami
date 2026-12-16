package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"

	"go.putnami.dev/logger"
	"go.putnami.dev/logger/logtest"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/protocol/telemetry"
)

const requestLogsFixturePath = "../../../protocols/telemetry/fixtures/conventions/request-logs.json"

// accessCase is one access case of the telemetry/request-logs fixture.
type accessCase struct {
	Name          string            `json:"name"`
	Status        int               `json:"status"`
	Route         map[string]string `json:"route"`
	Service       map[string]string `json:"service"`
	Directive     *string           `json:"directive"`
	MayAddRecords bool              `json:"mayAddRecords"`
	Level         string            `json:"level"`
}

func readAccessCases(t *testing.T) []accessCase {
	t.Helper()
	data, err := os.ReadFile(requestLogsFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		AccessCases []accessCase `json:"accessCases"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.AccessCases) == 0 {
		t.Fatal("the fixture holds no access case")
	}
	return fixture.AccessCases
}

// useAccessSettings restores the access settings, the opt-in and the
// directive table when the test ends.
func useAccessSettings(t *testing.T) {
	t.Helper()
	saved := logger.CurrentAccessSettings()
	savedMay := logger.DirectiveMayAddRecords()
	t.Cleanup(func() {
		if saved != nil {
			logger.SetAccessSettings(*saved)
		} else {
			logger.SetAccessSettings(logger.AccessSettings{})
		}
		logger.SetDirectiveMayAddRecords(savedMay)
		SetAccessDirective(nil)
	})
}

// accessServer answers /case/{status} and /other/{status} with the status in
// the path, through Logging into rec.
func accessServer(rec *logtest.Recorder) *ServerPlugin {
	server := NewServerPlugin(ServerConfig{})
	server.Use(Logging(LoggerOptions{Logger: rec.Named("http")}))
	answer := func(ctx *Context) *Response {
		status, _ := strconv.Atoi(ctx.Param("status"))
		return NewResponse(status)
	}
	server.GET("/case/{status}", answer)
	server.GET("/other/{status}", answer)
	return server
}

// accessLevelOf serves one request answered with status under route and
// returns the level of its access record, or off when it wrote none.
func accessLevelOf(t *testing.T, server *ServerPlugin, rec *logtest.Recorder, route string, status int) string {
	t.Helper()
	rec.Reset()
	path := route[:len(route)-len("{status}")] + strconv.Itoa(status)
	server.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
	lines := rec.Records("http", "[GET] "+route)
	switch len(lines) {
	case 0:
		return telemetry.AccessOff
	case 1:
	default:
		t.Fatalf("want at most 1 access record, got %d.%s", len(lines), rec.Dump())
	}
	var record map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &record); err != nil {
		t.Fatal(err)
	}
	switch record["severity"] {
	case "DEBUG":
		return "debug"
	case "INFO":
		return "info"
	case "WARNING":
		return "warn"
	case "ERROR":
		return "error"
	}
	t.Fatalf("unknown severity %v", record["severity"])
	return ""
}

func TestAccessRecordFollowsTheFixtureTable(t *testing.T) {
	spectest.Proves(t, "go/http-services", "access-record-levels", "the-access-record-follows-the-fixture-table")
	useAccessSettings(t)
	rec := logtest.NewRecorder(t)
	server := accessServer(rec)
	for _, c := range readAccessCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			access := logger.AccessSettings{Levels: c.Service}
			if c.Route != nil {
				access.Routes = map[string]map[string]string{"/case/{status}": c.Route}
			}
			logger.SetAccessSettings(access)
			logger.SetDirectiveMayAddRecords(c.MayAddRecords)
			SetAccessDirective(nil)
			if c.Directive != nil {
				table, ok := telemetry.ParseLogAccess(*c.Directive)
				if !ok {
					t.Fatalf("the fixture directive %q is void", *c.Directive)
				}
				SetAccessDirective(func() telemetry.AccessTable { return table })
			}
			if got := accessLevelOf(t, server, rec, "/case/{status}", c.Status); got != c.Level {
				t.Errorf("status %d: level = %s, want %s", c.Status, got, c.Level)
			}
		})
	}
}

func TestAChangedAccessTableAppliesToTheNextRequest(t *testing.T) {
	spectest.Proves(t, "go/http-services", "access-record-levels", "a-changed-access-table-applies-to-the-next-request")
	useAccessSettings(t)
	rec := logtest.NewRecorder(t)
	server := accessServer(rec)
	levels := func() [3]string {
		return [3]string{
			accessLevelOf(t, server, rec, "/case/{status}", 200),
			accessLevelOf(t, server, rec, "/other/{status}", 404),
			accessLevelOf(t, server, rec, "/other/{status}", 503),
		}
	}

	logger.SetAccessSettings(logger.AccessSettings{})
	if got, want := levels(), [3]string{"debug", "info", "error"}; got != want {
		t.Fatalf("defaults: levels = %v, want %v", got, want)
	}

	logger.ApplySettings(logger.Settings{Access: logger.AccessSettings{
		Levels: map[string]string{"4xx": "warn", "5xx": "off"},
		Routes: map[string]map[string]string{"/case/{status}": {"2xx": "info"}},
	}})
	if got, want := levels(), [3]string{"info", "warn", "off"}; got != want {
		t.Fatalf("new table: levels = %v, want %v", got, want)
	}

	logger.ApplySettings(logger.Settings{})
	if got, want := levels(), [3]string{"debug", "info", "error"}; got != want {
		t.Fatalf("table removed: levels = %v, want %v", got, want)
	}
}

func TestAnOffEntryWritesAndCountsNoRecord(t *testing.T) {
	spectest.Proves(t, "go/http-services", "access-record-levels", "an-off-entry-writes-and-counts-no-record")
	useAccessSettings(t)
	rec := logtest.NewRecorder(t)
	server := accessServer(rec)

	if got := accessLevelOf(t, server, rec, "/case/{status}", 200); got != "debug" {
		t.Fatalf("level = %s, want debug", got)
	}

	// No record is counted, emitted or dropped.
	logger.SetAccessSettings(logger.AccessSettings{Levels: map[string]string{"2xx": "off"}})
	before := countedRecords()
	if got := accessLevelOf(t, server, rec, "/case/{status}", 200); got != telemetry.AccessOff {
		t.Fatalf("level = %s, want off", got)
	}
	if after := countedRecords(); after != before {
		t.Fatalf("counted records = %d, want %d", after, before)
	}

	// A route's off entry hides only that route.
	logger.SetAccessSettings(logger.AccessSettings{Routes: map[string]map[string]string{"/case/{status}": {"2xx": "off"}}})
	if got := accessLevelOf(t, server, rec, "/case/{status}", 200); got != telemetry.AccessOff {
		t.Fatalf("route level = %s, want off", got)
	}
	if got := accessLevelOf(t, server, rec, "/other/{status}", 200); got != "debug" {
		t.Fatalf("other route level = %s, want debug", got)
	}

	// A 5xx that recorded an error writes its error record whatever the table says.
	logger.SetAccessSettings(logger.AccessSettings{Levels: map[string]string{"5xx": "off"}})
	failing := NewServerPlugin(ServerConfig{})
	failing.Use(Logging(LoggerOptions{Logger: rec.Named("http")}))
	failing.GET("/boom", func(ctx *Context) *Response {
		logger.SetRequestError(ctx.Context(), errors.New("boom"))
		return NewResponse(http.StatusInternalServerError)
	})
	rec.Reset()
	failing.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/boom", nil))
	if record := terminalRecord(t, rec, "/boom"); record["severity"] != "ERROR" {
		t.Fatalf("severity = %v, want ERROR", record["severity"])
	}
}

// countedRecords is the number of records every logger of the process has
// counted, emitted or dropped.
func countedRecords() uint64 {
	var total uint64
	for _, count := range logger.RecordCounts() {
		total += count.Count
	}
	return total
}
