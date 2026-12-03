package telemetry

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/app"
	"go.putnami.dev/logger"
	"go.putnami.dev/protocol/features/spectest"
	otlp "go.putnami.dev/protocol/telemetry"
)

// envLogsHelper names the variable that turns TestHelperEnvironmentLogs into
// the body of a child process; envLogsExplicit adds an explicit Plugin.
const (
	envLogsHelper   = "PUTNAMI_TELEMETRY_LOGS_HELPER"
	envLogsExplicit = "PUTNAMI_TELEMETRY_LOGS_EXPLICIT"
	// envLogsFail names the phase, configure or start, a plugin fails in.
	envLogsFail = "PUTNAMI_TELEMETRY_LOGS_FAIL"
)

// failingPlugin fails the phase envLogsFail names.
type failingPlugin struct{ phase string }

func (f failingPlugin) Name() string { return "failing" }

func (f failingPlugin) Configure(context.Context, *app.Module) error {
	if f.phase == "configure" {
		return stderrors.New("cannot configure")
	}
	return nil
}

func (f failingPlugin) Start(context.Context, *app.Module) error {
	if f.phase == "start" {
		return stderrors.New("cannot start")
	}
	return nil
}

// TestHelperEnvironmentLogs is not a test of its own: run as a child process
// with envLogsHelper set, it logs before, while and after an application with
// the environment's telemetry runs, through a logger derived before the
// application configures.
func TestHelperEnvironmentLogs(t *testing.T) {
	if os.Getenv(envLogsHelper) != "1" {
		t.Skip("runs only as the child process of a logs-from-environment test")
	}
	derived := logger.Default().Named("orders")
	derived.Info("before start")

	server := helloServer()
	a := app.New("hello")
	a.Use(FromEnvironment(EnvironmentOptions{}))
	if os.Getenv(envLogsExplicit) == "1" {
		a.Use(NewPlugin(Config{ServiceName: "hello"}))
	}
	a.Use(server)
	if phase := os.Getenv(envLogsFail); phase != "" {
		a.Use(failingPlugin{phase: phase})
		if err := a.Start(context.Background()); err == nil {
			t.Fatal("start succeeded, want a failure")
		}
		derived.Error("final fatal", nil)
		return
	}
	a.Run(func(context.Context) error {
		derived.Info("while running")
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/hello", nil))
		return nil
	})
	if err := a.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := a.Stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	derived.Error("final fatal", nil)
}

// childLogs is what one helper process wrote and pushed.
type childLogs struct {
	stdout    []map[string]any // JSON lines of stdout
	stderr    string
	collected []string // bodies of the log records the collector received
	resources []map[string]string
	metricIDs []string // service.instance.id of the metrics and spans pushes
}

func (c childLogs) stdoutMessages() []string {
	var out []string
	for _, line := range c.stdout {
		if msg, ok := line["message"].(string); ok {
			out = append(out, msg)
		}
	}
	return out
}

func (c childLogs) readyOnStdout() bool {
	for _, line := range c.stdout {
		if _, ok := line[readyLogKey]; ok {
			return true
		}
	}
	return false
}

func runLogsChild(t *testing.T, status int, extra ...string) childLogs {
	t.Helper()
	col := &testCollector{status: status}
	srv := col.server(t)
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestHelperEnvironmentLogs$", "-test.count=1")
	cmd.Env = append(os.Environ(), envLogsHelper+"=1", EnvOTLPEndpoint+"="+srv.URL, EnvSDKDisabled+"=", "LOG_LEVEL=info")
	cmd.Env = append(cmd.Env, extra...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("child process: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	got := childLogs{stderr: stderr.String()}
	scanner := bufio.NewScanner(&stdout)
	for scanner.Scan() {
		var line map[string]any
		if json.Unmarshal(scanner.Bytes(), &line) == nil {
			got.stdout = append(got.stdout, line)
		}
	}
	col.mu.Lock()
	defer col.mu.Unlock()
	for _, req := range col.reqs {
		switch req.path {
		case otlp.PathLogs:
			parsed, _ := otlp.ParseAndValidateLogs(req.body)
			if parsed == nil {
				t.Fatalf("log push is not OTLP logs: %s", req.body)
			}
			for _, rl := range parsed.ResourceLogs {
				attrs := map[string]string{}
				for _, kv := range rl.Resource.Attributes {
					if kv.Value.StringValue != nil {
						attrs[kv.Key] = *kv.Value.StringValue
					}
				}
				got.resources = append(got.resources, attrs)
				for _, sl := range rl.ScopeLogs {
					for _, rec := range sl.LogRecords {
						if rec.Body != nil && rec.Body.StringValue != nil {
							got.collected = append(got.collected, *rec.Body.StringValue)
						}
					}
				}
			}
		default:
			var body struct {
				ResourceMetrics []pushedResource `json:"resourceMetrics"`
				ResourceSpans   []pushedResource `json:"resourceSpans"`
			}
			if json.Unmarshal(req.body, &body) == nil {
				for _, pushed := range append(body.ResourceMetrics, body.ResourceSpans...) {
					for _, a := range pushed.Resource.Attributes {
						if a.Key == otlp.AttrServiceInstanceID {
							got.metricIDs = append(got.metricIDs, a.Value.StringValue)
						}
					}
				}
			}
		}
	}
	return got
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if strings.Contains(s, want) {
			return true
		}
	}
	return false
}

func TestTheEnvironmentRoutesTheDefaultLoggerToTheCollector(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "logs-from-environment", "the-environment-plugin-routes-the-default-logger-to-the-collector")
	spectest.Proves(t, "go/service-telemetry", "logs-from-environment", "a-logger-derived-before-configure-follows-the-route")
	got := runLogsChild(t, 0)
	if !contains(got.collected, "while running") {
		t.Fatalf("the collector did not receive the record written while running: %v", got.collected)
	}
	if contains(got.stdoutMessages(), "while running") {
		t.Fatalf("a record written while the application runs reached stdout: %v", got.stdoutMessages())
	}
}

func TestAnExplicitPluginKeepsTheEnvironmentLogSink(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "logs-from-environment", "an-explicit-plugin-keeps-the-environment-log-sink")
	got := runLogsChild(t, 0, envLogsExplicit+"=1")
	if !contains(got.collected, "while running") || contains(got.stdoutMessages(), "while running") {
		t.Fatalf("with an explicit plugin: collected %v, stdout %v", got.collected, got.stdoutMessages())
	}
}

func TestAReadyRecordReachesStdoutAndTheCollector(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "readiness-on-stdout", "a-ready-record-reaches-stdout-and-the-collector")
	got := runLogsChild(t, 0)
	if !got.readyOnStdout() {
		t.Fatalf("no record on stdout carries %s: %v", readyLogKey, got.stdoutMessages())
	}
	if !contains(got.collected, "ready") {
		t.Fatalf("the collector did not receive the ready record: %v", got.collected)
	}
}

func TestTheLastStopFlushesTheLogSinkAndRestoresStdout(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "logs-flushed-on-stop", "the-last-stop-flushes-the-log-sink-and-restores-stdout")
	got := runLogsChild(t, 0)
	// The sink flushes every 10 s; a record pushed by a short run proves the
	// stop flushed it.
	if !contains(got.collected, "while running") {
		t.Fatalf("stopping did not flush the log sink: %v", got.collected)
	}
	stdout := got.stdoutMessages()
	if !contains(stdout, "before start") || !contains(stdout, "final fatal") {
		t.Fatalf("records before the exporter starts and after it stops must reach stdout: %v", stdout)
	}
	if contains(got.collected, "final fatal") || contains(got.collected, "before start") {
		t.Fatalf("records outside the route reached the collector: %v", got.collected)
	}
}

func TestTheLogResourceTakesTheEnvironmentIdentity(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "log-resource", "the-log-resource-takes-the-environment-identity")
	got := runLogsChild(t, 0, "OTEL_SERVICE_NAME=orders", "OTEL_RESOURCE_ATTRIBUTES=deployment.environment=prod")
	if len(got.resources) == 0 || len(got.metricIDs) == 0 {
		t.Fatalf("want log and metrics pushes, got %d log resources and %d metric ids", len(got.resources), len(got.metricIDs))
	}
	for _, res := range got.resources {
		if res[otlp.AttrServiceName] != "orders" || res["deployment.environment"] != "prod" {
			t.Fatalf("log resource = %v, want the identity from the environment", res)
		}
		if res[otlp.AttrServiceInstanceID] == "" || res[otlp.AttrServiceInstanceID] != got.metricIDs[0] {
			t.Fatalf("log service.instance.id = %q, want the metrics one %q", res[otlp.AttrServiceInstanceID], got.metricIDs[0])
		}
		if res[otlp.AttrPutnamiFramework] != otlp.FrameworkGo {
			t.Fatalf("log resource lacks putnami.framework=go: %v", res)
		}
	}
}

func TestADroppedLogBatchIsReportedOnStderrOnly(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "exporter-diagnostics", "a-dropped-log-batch-is-reported-on-stderr-only")
	got := runLogsChild(t, http.StatusInternalServerError)
	if !strings.Contains(got.stderr, "dropped log batch") {
		t.Fatalf("stderr does not report the dropped log batch:\n%s", got.stderr)
	}
	stdout := got.stdoutMessages()
	if contains(stdout, "dropped") || contains(stdout, "while running") {
		t.Fatalf("a dropped batch or its diagnostic reached stdout: %v", stdout)
	}
}

func TestAFailedStartLeavesItsFatalErrorOnStdout(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "logs-flushed-on-stop", "the-last-stop-flushes-the-log-sink-and-restores-stdout")
	for _, phase := range []string{"configure", "start"} {
		got := runLogsChild(t, 0, envLogsFail+"="+phase)
		if !contains(got.stdoutMessages(), "final fatal") {
			t.Fatalf("a start that fails in %s must leave its fatal error on stdout: %v", phase, got.stdoutMessages())
		}
		if contains(got.collected, "final fatal") {
			t.Fatalf("a fatal error after a failed %s reached the collector instead: %v", phase, got.collected)
		}
	}
}

func TestOTLPLogSinkReportsTheRecordsItsQueueDrops(t *testing.T) {
	col := &testCollector{}
	srv := col.server(t)
	sink := NewOTLPLogSink(OTLPConfig{Endpoint: srv.URL, FlushInterval: time.Hour})
	warnings := logger.NewMemorySink()
	sink.log = logger.New("telemetry.otlp.logs", logger.LevelDebug, warnings)
	sink.maxQueue = 2
	for range 5 {
		sink.Write(logger.LogEntry{Level: logger.LevelInfo, Message: "record", Timestamp: time.Now()})
	}
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	last := warnings.Last()
	if last == nil || !strings.Contains(last.Message, "queue was full") {
		t.Fatalf("the sink did not report its dropped records: %+v", last)
	}
	if got := last.Attrs[0].Value.Int64(); got != 3 {
		t.Fatalf("dropped records reported = %d, want 3", got)
	}
}

func TestOTLPLogSinkPushesAFullBatchBeforeItsTicker(t *testing.T) {
	col := &testCollector{}
	srv := col.server(t)
	sink := NewOTLPLogSink(OTLPConfig{Endpoint: srv.URL, FlushInterval: time.Hour})
	defer sink.Close() //nolint:errcheck // test cleanup
	for range logBatchSize {
		sink.Write(logger.LogEntry{Level: logger.LevelInfo, Message: "record", Timestamp: time.Now()})
	}
	deadline := time.Now().Add(5 * time.Second)
	for col.countPath(otlp.PathLogs) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("a full batch was not pushed before the hourly ticker")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
