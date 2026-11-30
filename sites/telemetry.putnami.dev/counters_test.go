package main

import (
	"context"
	"encoding/json"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"go.putnami.dev/protocol/features/spectest"
	telemetry "go.putnami.dev/protocol/telemetry"
	cliusage "go.putnami.dev/protocol/telemetry/cliusage"
	ptelemetry "go.putnami.dev/telemetry"
)

// testCounters returns counters on a meter whose data points the returned
// reader collects.
func testCounters(t *testing.T) (*cliCounters, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	counters, err := newCLICounters(provider.Meter(meterName))
	if err != nil {
		t.Fatalf("create counters: %v", err)
	}
	return counters, reader
}

// points collects the data points of the counter name, keyed by their sorted
// "key=value" attributes joined with commas.
func points(t *testing.T, reader *sdkmetric.ManualReader, name string) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	out := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s is %T, want an int64 sum", name, m.Data)
			}
			for _, dp := range sum.DataPoints {
				out[attributesKey(dp.Attributes.ToSlice())] += dp.Value
			}
		}
	}
	return out
}

func attributesKey(attrs []attribute.KeyValue) string {
	parts := make([]string, 0, len(attrs))
	for _, kv := range attrs {
		parts = append(parts, string(kv.Key)+"="+kv.Value.Emit())
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// sessionStart is a sanitized session:start of a CLI run under a coding agent.
func sessionStart() map[string]telemetry.AnyValue {
	return map[string]telemetry.AnyValue{
		cliusage.AttrEventName:    telemetry.StringVal(cliusage.EventSessionStart),
		cliusage.AttrCLIVersion:   telemetry.StringVal("v1.2.3"),
		cliusage.AttrOS:           telemetry.StringVal("linux"),
		cliusage.AttrArch:         telemetry.StringVal("amd64"),
		cliusage.AttrCommands:     telemetry.StringVal("build,test"),
		cliusage.AttrProjects:     telemetry.IntVal(7),
		cliusage.AttrJobs:         telemetry.IntVal(130),
		cliusage.AttrInteractive:  telemetry.BoolVal(false),
		cliusage.AttrFlagImpacted: telemetry.BoolVal(true),
		cliusage.AttrFlagCoverage: telemetry.BoolVal(false),
		cliusage.AttrFlagOutput:   telemetry.BoolVal(false),
		cliusage.AttrFlagNoCache:  telemetry.BoolVal(false),
		cliusage.AttrFlagProjects: telemetry.BoolVal(true),
		cliusage.AttrFlagWatch:    telemetry.BoolVal(false),
		cliusage.AttrCI:           telemetry.StringVal(cliusage.None),
		cliusage.AttrAgent:        telemetry.StringVal(cliusage.AgentClaudeCode),
	}
}

// sessionEnd is a sanitized, failed session:end of a CI run.
func sessionEnd() map[string]telemetry.AnyValue {
	return map[string]telemetry.AnyValue{
		cliusage.AttrEventName:     telemetry.StringVal(cliusage.EventSessionEnd),
		cliusage.AttrCLIVersion:    telemetry.StringVal("v1.2.3"),
		cliusage.AttrOS:            telemetry.StringVal("linux"),
		cliusage.AttrArch:          telemetry.StringVal("amd64"),
		cliusage.AttrSuccess:       telemetry.BoolVal(false),
		cliusage.AttrErrorCategory: telemetry.StringVal(cliusage.ErrorCategoryFailure),
		cliusage.AttrDuration:      telemetry.IntVal(45_000),
		cliusage.AttrInteractive:   telemetry.BoolVal(false),
		cliusage.AttrCI:            telemetry.StringVal(cliusage.CIGitHubActions),
		cliusage.AttrAgent:         telemetry.StringVal(cliusage.None),
		cliusage.AttrFirstOfWeek:   telemetry.BoolVal(true),
		cliusage.AttrFirstOfMonth:  telemetry.BoolVal(false),
	}
}

// cliLogs is the OTLP/JSON logs request a CLI sends with these records.
func cliLogs(t *testing.T, records ...map[string]telemetry.AnyValue) []byte {
	t.Helper()
	logRecords := make([]telemetry.LogRecord, 0, len(records))
	for _, attrs := range records {
		kvs := make([]telemetry.KeyValue, 0, len(attrs))
		for key, value := range attrs {
			kvs = append(kvs, telemetry.Attr(key, value))
		}
		event := *attrs[cliusage.AttrEventName].StringValue
		body := telemetry.StringVal(event)
		logRecords = append(logRecords, telemetry.LogRecord{
			TimeUnixNano:   "1767323045000000000",
			SeverityNumber: telemetry.SeverityInfo,
			SeverityText:   "info",
			Body:           &body,
			Attributes:     telemetry.SortAttrs(kvs),
		})
	}
	data, err := telemetry.MarshalCanonical(telemetry.LogsRequest{ResourceLogs: []telemetry.ResourceLogs{{
		Resource: telemetry.ResourceFromStrings(map[string]string{
			telemetry.AttrServiceName:    cliusage.ServiceName,
			telemetry.AttrServiceVersion: "v1.2.3",
		}),
		ScopeLogs: []telemetry.ScopeLogs{{Scope: telemetry.Scope{Name: cliusage.ScopeName}, LogRecords: logRecords}},
	}}})
	if err != nil {
		t.Fatalf("marshal logs: %v", err)
	}
	return data
}

// accept posts body to a receiver whose emitter is counters, and wants a 202.
func accept(t *testing.T, counters Emitter, body []byte, headers map[string]string) {
	t.Helper()
	ts := newServer(permissiveConfig(), counters).TestServer()
	defer ts.Close()
	resp := post(t, ts, telemetry.PathLogs, body, headers)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST %s = %d, want 202", telemetry.PathLogs, resp.StatusCode)
	}
}

func TestEverySentFieldReachesACounter(t *testing.T) {
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "sent-fields-are-aggregated", "every-sent-field-reaches-a-counter")
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "sent-fields-are-aggregated", "run-shape-fields-are-folded-into-fixed-ranges")
	counters, reader := testCounters(t)
	accept(t, counters, cliLogs(t, sessionStart(), sessionEnd()), nil)

	agent := "agent=claude-code,ci=none,interactive=false"
	want := map[string]map[string]int64{
		MetricSessionStarts: {agent + ",jobs=101-500,projects=6-20": 1},
		MetricCommands: {
			"agent=claude-code,ci=none,command=build": 1,
			"agent=claude-code,ci=none,command=test":  1,
		},
		MetricFlags: {
			"agent=claude-code,ci=none,flag=impacted": 1,
			"agent=claude-code,ci=none,flag=projects": 1,
		},
		MetricSessionEnds: {
			"agent=none,ci=github-actions,duration=30s-2m,interactive=false,outcome=failure": 1,
		},
		MetricActiveMachines: {"agent=none,ci=github-actions,interactive=false,period=week": 1},
		MetricPlatforms:      {"arch=amd64,cli.version=v1.2.3,os=linux": 1},
	}
	for name, wantPoints := range want {
		got := points(t, reader, name)
		if len(got) != len(wantPoints) {
			t.Errorf("%s = %v, want %v", name, got, wantPoints)
			continue
		}
		for key, value := range wantPoints {
			if got[key] != value {
				t.Errorf("%s{%s} = %d, want %d (all: %v)", name, key, got[key], value, got)
			}
		}
	}
}

func TestRangesFoldEveryValue(t *testing.T) {
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "sent-fields-are-aggregated", "run-shape-fields-are-folded-into-fixed-ranges")
	for _, tc := range []struct {
		ranges []sizeRange
		n      int64
		want   string
	}{
		{projectRanges, -3, "0"},
		{projectRanges, 0, "0"},
		{projectRanges, 5, "2-5"},
		{projectRanges, 501, "501+"},
		{jobRanges, 2000, "501-2000"},
		{jobRanges, 2001, "2001+"},
		{durationRanges, 999, "0-1s"},
		{durationRanges, 1_800_000, "30m+"},
	} {
		if got := rangeKey(tc.ranges, tc.n); got != tc.want {
			t.Errorf("rangeKey(%d) = %q, want %q", tc.n, got, tc.want)
		}
	}
}

// TestCIRunAndAgentRunReachTheCollector sends a CI run and an agent run
// through the receiver, and reads them in the OTLP metrics request a stub
// collector receives from the framework's exporter.
func TestCIRunAndAgentRunReachTheCollector(t *testing.T) {
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "ci-and-agent-runs-are-counted", "a-ci-run-and-an-agent-run-reach-the-collector")
	var mu sync.Mutex
	var requests []telemetry.MetricsRequest
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != telemetry.PathMetrics {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		data, _ := io.ReadAll(r.Body)
		request, diags := telemetry.ParseMetricsRequest(data)
		if len(diags) != 0 {
			t.Errorf("collector received an invalid metrics request: %v", diags)
		}
		mu.Lock()
		requests = append(requests, *request)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(
		ptelemetry.NewOTLPMetricReader(ptelemetry.OTLPConfig{Endpoint: collector.URL}),
	))
	defer func() { _ = provider.Shutdown(context.Background()) }()
	counters, err := newCLICounters(provider.Meter(meterName))
	if err != nil {
		t.Fatalf("create counters: %v", err)
	}

	ciRun := sessionEnd()
	agentRun := sessionEnd()
	agentRun[cliusage.AttrCI] = telemetry.StringVal(cliusage.None)
	agentRun[cliusage.AttrAgent] = telemetry.StringVal(cliusage.AgentClaudeCode)
	accept(t, counters, cliLogs(t, ciRun), nil)
	accept(t, counters, cliLogs(t, agentRun), nil)
	if err := provider.ForceFlush(context.Background()); err != nil {
		t.Fatalf("flush: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	seen := map[string]bool{}
	for _, request := range requests {
		for _, rm := range request.ResourceMetrics {
			for _, sm := range rm.ScopeMetrics {
				for _, m := range sm.Metrics {
					if m.Name != MetricSessionEnds || m.Sum == nil {
						continue
					}
					for _, dp := range m.Sum.DataPoints {
						values := map[string]string{}
						for _, kv := range dp.Attributes {
							if kv.Value.StringValue != nil {
								values[kv.Key] = *kv.Value.StringValue
							}
						}
						seen[values[cliusage.AttrCI]+"/"+values[cliusage.AttrAgent]] = true
					}
				}
			}
		}
	}
	for _, want := range []string{"github-actions/none", "none/claude-code"} {
		if !seen[want] {
			t.Errorf("the collector received no %s point for ci/agent %s (saw %v)", MetricSessionEnds, want, seen)
		}
	}
}

func TestARecordWithoutCIOrAgentIsStillCounted(t *testing.T) {
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "ci-and-agent-runs-are-counted", "a-record-without-ci-or-agent-is-still-counted")
	counters, reader := testCounters(t)
	released := sessionEnd()
	for _, key := range []string{cliusage.AttrCI, cliusage.AttrAgent, cliusage.AttrFirstOfWeek, cliusage.AttrFirstOfMonth} {
		delete(released, key)
	}
	released["device.id"] = telemetry.StringVal("0123456789abcdef0123456789abcdef")
	accept(t, counters, cliLogs(t, released), nil)

	got := points(t, reader, MetricSessionEnds)
	if want := "duration=30s-2m,interactive=false,outcome=failure"; got[want] != 1 || len(got) != 1 {
		t.Fatalf("%s = %v, want one point %s", MetricSessionEnds, got, want)
	}
	for key := range points(t, reader, MetricPlatforms) {
		if strings.Contains(key, "0123456789abcdef") {
			t.Fatalf("a device identifier reached a counter: %s", key)
		}
	}
}

func TestActiveMachinesComeFromTheFirstRunValues(t *testing.T) {
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "ci-and-agent-runs-are-counted", "active-machines-come-from-the-first-run-values")
	counters, reader := testCounters(t)
	var records []map[string]telemetry.AnyValue
	// Three machines run in the week: two of them for the first time this
	// month. One of them runs twice more.
	for _, first := range []struct{ week, month bool }{{true, true}, {true, true}, {true, false}, {false, false}, {false, false}} {
		end := sessionEnd()
		end[cliusage.AttrFirstOfWeek] = telemetry.BoolVal(first.week)
		end[cliusage.AttrFirstOfMonth] = telemetry.BoolVal(first.month)
		records = append(records, end)
	}
	accept(t, counters, cliLogs(t, records...), nil)

	var runs int64
	for _, value := range points(t, reader, MetricSessionEnds) {
		runs += value
	}
	active := points(t, reader, MetricActiveMachines)
	weekly := active["agent=none,ci=github-actions,interactive=false,period=week"]
	monthly := active["agent=none,ci=github-actions,interactive=false,period=month"]
	if runs != 5 || weekly != 3 || monthly != 2 || len(active) != 2 {
		t.Fatalf("runs, weekly and monthly active machines = %d, %d, %d (%v), want 5, 3, 2", runs, weekly, monthly, active)
	}
}

// TestEachClosedCounterKeepsEveryCombination holds each counter whose
// attributes are closed values to a limit no real use reaches: the product of
// its value counts, an absent ci or agent included, stays under the bound.
func TestEachClosedCounterKeepsEveryCombination(t *testing.T) {
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "counters-are-bounded", "a-set-past-the-bound-adds-to-the-overflow-set")
	origin := (len(cliusage.CIProviders) + 1) * (len(cliusage.Agents) + 1)
	runContext := origin * 2
	outcomes := 1 + len(cliusage.ErrorCategories)
	for name, product := range map[string]int{
		MetricSessionStarts:  runContext * len(projectRanges) * len(jobRanges),
		MetricCommands:       origin * len(cliusage.Commands),
		MetricFlags:          origin * len(flagKeys),
		MetricSessionEnds:    runContext * outcomes * len(durationRanges),
		MetricActiveMachines: runContext * 2,
		MetricFirstRuns:      origin * len(cliusage.FirstRunCommands) * 2,
	} {
		if product > closedSeriesLimit {
			t.Errorf("%s has %d combinations of closed values, over its limit of %d", name, product, closedSeriesLimit)
		}
	}
}

func TestTheCLIVersionReachesACounterAsItsRelease(t *testing.T) {
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "sent-fields-are-aggregated", "every-sent-field-reaches-a-counter")
	for version, want := range map[string]string{
		"dev":                                    "dev",
		"v1.2.3":                                 "v1.2.3",
		"1.2.3":                                  "v1.2.3",
		"v1.4.0-acme.internal+build.jdoe-laptop": "v1.4.0-pre",
		"0.9.1+sha.405dcd542":                    "v0.9.1-pre",
	} {
		if !cliusage.IsCLIVersion(version) {
			t.Fatalf("%q is outside the vocabulary", version)
		}
		if got := releaseVersion(version); got != want {
			t.Errorf("releaseVersion(%q) = %q, want %q", version, got, want)
		}
	}
	counters, reader := testCounters(t)
	end := sessionEnd()
	end[cliusage.AttrCLIVersion] = telemetry.StringVal("v1.4.0-acme.internal+build.jdoe-laptop")
	accept(t, counters, cliLogs(t, end), nil)
	for key := range points(t, reader, MetricPlatforms) {
		if strings.Contains(key, "acme") || strings.Contains(key, "jdoe") {
			t.Fatalf("a version suffix reached %s: %s", MetricPlatforms, key)
		}
	}
}

func TestASetPastTheBoundAddsToTheOverflowSet(t *testing.T) {
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "counters-are-bounded", "a-set-past-the-bound-adds-to-the-overflow-set")
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = provider.Shutdown(context.Background()) }()
	counter, err := provider.Meter(meterName).Int64Counter("bounded")
	if err != nil {
		t.Fatal(err)
	}
	bounded := newBoundedCounter(counter, 2)
	ctx := context.Background()
	for _, name := range []string{"linux", "darwin", "linux", "windows", "freebsd", "darwin"} {
		bounded.add(ctx, attribute.String("os", name))
	}

	got := points(t, reader, "bounded")
	want := map[string]int64{"os=linux": 2, "os=darwin": 2, attrOverflow + "=true": 2}
	if len(got) != len(want) {
		t.Fatalf("points = %v, want %v", got, want)
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("point %s = %d, want %d (all: %v)", key, got[key], value, got)
		}
	}
}

func TestTheInfraRequirementsDeclareNoDatabase(t *testing.T) {
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "the-receiver-keeps-no-database", "the-infra-requirements-declare-no-database")
	data, err := os.ReadFile(filepath.Join("infra", "requirements.json"))
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatalf("read infra requirements: %v", err)
	}
	var requirements map[string]json.RawMessage
	if err := json.Unmarshal(data, &requirements); err != nil {
		t.Fatalf("decode infra requirements: %v", err)
	}
	if databases, ok := requirements["databases"]; ok && string(databases) != "[]" {
		t.Fatalf("the receiver declares databases: %s", databases)
	}
}

func TestTheApplicationComposesNoDatabase(t *testing.T) {
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "the-receiver-keeps-no-database", "the-application-composes-no-database")
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	forbidden := []string{"go.putnami.dev/database", "go.putnami.dev/migration", "go.putnami.dev/security"}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for _, spec := range parsed.Imports {
			path := strings.Trim(spec.Path.Value, `"`)
			for _, module := range forbidden {
				if path == module || strings.HasPrefix(path, module+"/") {
					t.Errorf("%s imports %s", file, path)
				}
			}
		}
	}
	if _, err := os.Stat("cliagg"); !os.IsNotExist(err) {
		t.Errorf("the aggregation package is still present: %v", err)
	}
}

func TestAFirstRunOutcomeFoldsByCommandAndOutcome(t *testing.T) {
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "first-runs-are-read-by-outcome", "a-first-run-outcome-folds-by-command-and-outcome")
	counters, reader := testCounters(t)
	firstRun := func(command string, success bool) map[string]telemetry.AnyValue {
		return map[string]telemetry.AnyValue{
			cliusage.AttrEventName:  telemetry.StringVal(cliusage.EventFirstRunOutcome),
			cliusage.AttrCLIVersion: telemetry.StringVal("v1.2.3"),
			cliusage.AttrOS:         telemetry.StringVal("linux"),
			cliusage.AttrArch:       telemetry.StringVal("amd64"),
			cliusage.AttrCommand:    telemetry.StringVal(command),
			cliusage.AttrSuccess:    telemetry.BoolVal(success),
		}
	}
	inCI := firstRun(cliusage.FirstRunCommands[1], true)
	inCI[cliusage.AttrCI] = telemetry.StringVal(cliusage.CIGitHubActions)
	inCI[cliusage.AttrAgent] = telemetry.StringVal(cliusage.None)
	accept(t, counters, cliLogs(t,
		firstRun(cliusage.FirstRunCommands[0], true),
		firstRun(cliusage.FirstRunCommands[1], false),
		firstRun(cliusage.FirstRunCommands[1], true),
		inCI,
	), nil)

	got := points(t, reader, MetricFirstRuns)
	want := map[string]int64{
		"command=init,success=true":                               1,
		"command=serve,success=false":                             1,
		"command=serve,success=true":                              1,
		"agent=none,ci=github-actions,command=serve,success=true": 1,
	}
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", MetricFirstRuns, got, want)
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s{%s} = %d, want %d", MetricFirstRuns, key, got[key], value)
		}
	}
	if ends := points(t, reader, MetricSessionEnds); len(ends) != 0 {
		t.Errorf("a first run added to %s: %v", MetricSessionEnds, ends)
	}
}
