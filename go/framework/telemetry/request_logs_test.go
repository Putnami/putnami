package telemetry

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	puthttp "go.putnami.dev/http"
	"go.putnami.dev/logger"
	"go.putnami.dev/logger/logtest"
	"go.putnami.dev/protocol/features/spectest"
	otlp "go.putnami.dev/protocol/telemetry"
)

const requestLogsFixturePath = "../../../protocols/telemetry/fixtures/conventions/request-logs.json"

type requestLogsFixture struct {
	AccessCases []struct {
		Name          string            `json:"name"`
		Status        int               `json:"status"`
		Route         map[string]string `json:"route"`
		Service       map[string]string `json:"service"`
		Directive     *string           `json:"directive"`
		MayAddRecords bool              `json:"mayAddRecords"`
		Level         string            `json:"level"`
	} `json:"accessCases"`
	LoweringScenarios []struct {
		Name          string            `json:"name"`
		Level         string            `json:"level"`
		Levels        map[string]string `json:"levels"`
		MayAddRecords bool              `json:"mayAddRecords"`
		Events        []struct {
			AtSecond  int64   `json:"atSecond"`
			Directive string  `json:"directive"`
			Logger    *string `json:"logger"`
			Record    string  `json:"record"`
			Emitted   bool    `json:"emitted"`
		} `json:"events"`
	} `json:"loweringScenarios"`
}

func readRequestLogsFixture(t *testing.T) requestLogsFixture {
	t.Helper()
	data, err := os.ReadFile(requestLogsFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var fixture requestLogsFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.AccessCases) == 0 || len(fixture.LoweringScenarios) == 0 {
		t.Fatal("the fixture holds no access case or no lowering scenario")
	}
	return fixture
}

// useLoggerSettings restores the hot logger settings when the test ends.
func useLoggerSettings(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		logger.ApplySettings(logger.Settings{})
	})
}

func TestRequestLogs_TheGoRuntimeAppliesTheFixtureAccessDirectives(t *testing.T) {
	spectest.Proves(t, "telemetry/request-logs", "log-access-directive", "the-go-runtime-applies-the-fixture-access-directives")
	useLoggerSettings(t)
	rec := logtest.NewRecorder(t)
	server := puthttp.NewServerPlugin(puthttp.ServerConfig{})
	server.Use(puthttp.Logging(puthttp.LoggerOptions{Logger: rec.Named("http")}))
	server.GET("/case/{status}", func(ctx *puthttp.Context) *puthttp.Response {
		status, _ := strconv.Atoi(ctx.Param("status"))
		return puthttp.NewResponse(status)
	})
	levelOf := func(t *testing.T, status int) string {
		t.Helper()
		rec.Reset()
		server.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/case/"+strconv.Itoa(status), nil))
		lines := rec.Records("http", "[GET] /case/{status}")
		if len(lines) == 0 {
			return otlp.AccessOff
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(lines[0]), &record); err != nil {
			t.Fatal(err)
		}
		return map[any]string{"DEBUG": "debug", "INFO": "info", "WARNING": "warn", "ERROR": "error"}[record["severity"]]
	}

	clock := &testClock{now: time.Unix(1000, 0)}
	for _, c := range readRequestLogsFixture(t).AccessCases {
		t.Run(c.Name, func(t *testing.T) {
			receiver := useDirectiveReceiver(t, clock)
			access := logger.AccessSettings{Levels: c.Service}
			if c.Route != nil {
				access.Routes = map[string]map[string]string{"/case/{status}": c.Route}
			}
			logger.ApplySettings(logger.Settings{DirectiveMayAddRecords: c.MayAddRecords, Access: access})
			if c.Directive != nil {
				receiver.observe(http.Header{otlp.HeaderExportDirective: {"log-access=" + *c.Directive + ", ttl=10"}})
			}
			if got := levelOf(t, c.Status); got != c.Level {
				t.Errorf("status %d: level = %s, want %s", c.Status, got, c.Level)
			}
			// Once the ttl ends, the service's tables decide again.
			clock.Set(clock.Now().Add(10 * time.Second))
			var route, service otlp.AccessTable
			if c.Route != nil {
				route = otlp.AccessTableFromConfig(c.Route)
			}
			service = otlp.AccessTableFromConfig(c.Service)
			if got, want := levelOf(t, c.Status), otlp.ResolveAccessLevel(c.Status, nil, route, service, false); got != want {
				t.Errorf("status %d after the ttl: level = %s, want %s", c.Status, got, want)
			}
		})
	}
}

func TestRequestLogs_TheGoRuntimeAppliesTheFixtureLoweringDirectives(t *testing.T) {
	spectest.Proves(t, "telemetry/request-logs", "log-level-lower-directive", "the-go-runtime-applies-the-fixture-lowering-directives")
	useLoggerSettings(t)
	for _, scenario := range readRequestLogsFixture(t).LoweringScenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			clock := &testClock{}
			receiver := useDirectiveReceiver(t, clock)
			logger.ApplySettings(logger.Settings{Levels: scenario.Levels, DirectiveMayAddRecords: scenario.MayAddRecords})
			var buf bytes.Buffer
			loggers := map[string]*logger.Logger{}
			for i, event := range scenario.Events {
				clock.Set(time.Unix(event.AtSecond, 0))
				if event.Directive != "" {
					receiver.observe(http.Header{otlp.HeaderExportDirective: {event.Directive}})
					continue
				}
				name := ""
				if event.Logger != nil {
					name = *event.Logger
				}
				log, ok := loggers[name]
				if !ok {
					log = logger.New(name, logger.ParseLevel(scenario.Level), logger.NewJSONSinkWriter(&buf))
					loggers[name] = log
				}
				buf.Reset()
				logAt(log, event.Record)
				if emitted := buf.Len() > 0; emitted != event.Emitted {
					t.Errorf("event %d at %ds: a %s record of %q emitted = %v, want %v", i, event.AtSecond, event.Record, name, emitted, event.Emitted)
				}
			}
		})
	}
}
