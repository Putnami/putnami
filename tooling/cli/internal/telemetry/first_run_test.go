package telemetry

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
	otlp "go.putnami.dev/protocol/telemetry"
	"go.putnami.dev/protocol/telemetry/cliusage"
	"go.putnami.dev/tooling/cli/internal/hometest"
)

// telemetryHome points the client at a temp home with telemetry on and the
// given config written, and returns the home.
func telemetryHome(t *testing.T, cfg *Config) string {
	t.Helper()
	dir := hometest.Temp(t)
	t.Setenv("DO_NOT_TRACK", "0")
	t.Setenv("PUTNAMI_TELEMETRY", "on")
	if cfg != nil {
		if err := writeConfig(filepath.Join(dir, configFileName), cfg); err != nil {
			t.Fatalf("write telemetry config: %v", err)
		}
	}
	return dir
}

// bufferedFirstRuns returns the first-run:outcome events of the local buffer.
func bufferedFirstRuns(t *testing.T) []Event {
	t.Helper()
	events, err := Show()
	if err != nil {
		t.Fatalf("show telemetry: %v", err)
	}
	var firstRuns []Event
	for _, event := range events {
		if event.Name == cliusage.EventFirstRunOutcome {
			firstRuns = append(firstRuns, event)
		}
	}
	return firstRuns
}

func armedConfig() *Config {
	return &Config{
		NoticeShownAt:    "2026-01-01T00:00:00Z",
		FirstRunsPending: slices.Clone(cliusage.FirstRunCommands),
	}
}

func TestNoticeRunArmsBothFirstRuns(t *testing.T) {
	spectest.Proves(t, "cli/first-use-path", "first-runs-are-reported", "the-notice-run-arms-both-first-runs")
	telemetryHome(t, nil)

	client := NewClient()
	if !client.PrepareRun() {
		t.Fatal("first interactive run did not request the notice")
	}
	if got := Status().FirstRunsPending; !slices.Equal(got, []string{FirstRunInit, FirstRunServe}) {
		t.Fatalf("armed first runs = %v, want [init serve]", got)
	}
	if !slices.Equal([]string{FirstRunInit, FirstRunServe}, cliusage.FirstRunCommands) {
		t.Fatalf("CLI first-run commands differ from the wire vocabulary %v", cliusage.FirstRunCommands)
	}

	if NewClient().PrepareRun() {
		t.Fatal("a second interactive run requested the notice")
	}
	if got := Status().FirstRunsPending; len(got) != 2 {
		t.Fatalf("a run after the notice re-armed the first runs: %v", got)
	}
}

func TestEachFirstRunIsReportedOnce(t *testing.T) {
	spectest.Proves(t, "cli/first-use-path", "first-runs-are-reported", "each-first-run-is-reported-once")
	telemetryHome(t, armedConfig())

	client := NewClient()
	client.PrepareRun()
	client.ReportFirstRun(FirstRun{Command: FirstRunInit, Success: true})
	NewClient().ReportFirstRun(FirstRun{Command: FirstRunInit, Success: false})

	firstRuns := bufferedFirstRuns(t)
	if len(firstRuns) != 1 {
		t.Fatalf("first-run events = %#v, want one", firstRuns)
	}
	if firstRuns[0].Data[cliusage.AttrCommand] != FirstRunInit || firstRuns[0].Data[cliusage.AttrSuccess] != true {
		t.Fatalf("first-run event data = %#v, want the first init's success", firstRuns[0].Data)
	}
	if got := Status().FirstRunsPending; !slices.Equal(got, []string{FirstRunServe}) {
		t.Fatalf("armed first runs = %v, want [serve]", got)
	}

	NewClient().ReportFirstRun(FirstRun{Command: FirstRunServe, Success: false})
	if got := len(bufferedFirstRuns(t)); got != 2 {
		t.Fatalf("first-run events = %d, want 2 after the first serve", got)
	}
	if got := Status().FirstRunsPending; len(got) != 0 {
		t.Fatalf("armed first runs = %v, want none", got)
	}
}

func TestAFirstRunCarriesItsRunContext(t *testing.T) {
	spectest.Proves(t, "cli/usage-telemetry", "ci-and-agent-are-closed-values", "each-agent-is-detected-from-its-variable")
	telemetryHome(t, armedConfig())
	for _, variable := range RunContextVariables() {
		t.Setenv(variable, "")
	}
	t.Setenv("CIRCLECI", "true")
	t.Setenv("CURSOR_AGENT", "1")

	NewClient().ReportFirstRun(FirstRun{Command: FirstRunInit, Success: true})
	firstRuns := bufferedFirstRuns(t)
	if len(firstRuns) != 1 {
		t.Fatalf("first-run events = %#v, want one", firstRuns)
	}
	data := firstRuns[0].Data
	if data[cliusage.AttrCI] != cliusage.CICircleCI || data[cliusage.AttrAgent] != cliusage.AgentCursor {
		t.Fatalf("first-run ci and agent = %v, %v, want circleci and cursor", data[cliusage.AttrCI], data[cliusage.AttrAgent])
	}
}

func TestMachineNoticedBeforeReportsNoFirstRun(t *testing.T) {
	spectest.Proves(t, "cli/first-use-path", "first-runs-are-reported", "a-machine-noticed-before-reports-no-first-run")
	telemetryHome(t, &Config{Enabled: boolPtr(true), NoticeShownAt: "2026-01-01T00:00:00Z"})

	client := NewClient()
	if client.PrepareRun() {
		t.Fatal("a noticed machine requested the notice again")
	}
	client.ReportFirstRun(FirstRun{Command: FirstRunInit, Success: true})
	client.ReportFirstRun(FirstRun{Command: FirstRunServe, Success: true})

	if got := bufferedFirstRuns(t); len(got) != 0 {
		t.Fatalf("first-run events = %#v, want none", got)
	}
}

func TestTelemetryOffDropsTheArmedFirstRuns(t *testing.T) {
	spectest.Proves(t, "cli/first-use-path", "first-runs-are-reported", "telemetry-off-drops-the-armed-first-runs")
	telemetryHome(t, armedConfig())

	if err := Disable(); err != nil {
		t.Fatalf("disable telemetry: %v", err)
	}
	if got := Status().FirstRunsPending; len(got) != 0 {
		t.Fatalf("armed first runs after telemetry off = %v, want none", got)
	}
	if err := Enable(); err != nil {
		t.Fatalf("enable telemetry: %v", err)
	}
	client := NewClient()
	client.PrepareRun()
	client.ReportFirstRun(FirstRun{Command: FirstRunInit, Success: true})
	if got := bufferedFirstRuns(t); len(got) != 0 {
		t.Fatalf("first-run events after telemetry off = %#v, want none", got)
	}
}

// A first run that this run may not record still disarms its command, so no
// later run reports as the first one.
func TestFirstRunOutsideCollectionDisarmsWithoutRecording(t *testing.T) {
	spectest.Proves(t, "cli/first-use-path", "first-runs-are-reported", "each-first-run-is-reported-once")
	telemetryHome(t, armedConfig())
	t.Setenv("PUTNAMI_TELEMETRY", "off")

	NewClient().ReportFirstRun(FirstRun{Command: FirstRunServe, Success: true})
	if got := Status().FirstRunsPending; !slices.Equal(got, []string{FirstRunInit}) {
		t.Fatalf("armed first runs = %v, want [init]", got)
	}

	t.Setenv("PUTNAMI_TELEMETRY", "on")
	NewClient().ReportFirstRun(FirstRun{Command: FirstRunServe, Success: true})
	if got := bufferedFirstRuns(t); len(got) != 0 {
		t.Fatalf("first-run events = %#v, want none", got)
	}
}

func TestFirstRunOutcomeConformsOnTheWire(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "the-cli-and-the-receiver-share-one-record-shape", "the-cli-records-only-vocabulary-events")
	telemetryHome(t, armedConfig())

	NewClient().ReportFirstRun(FirstRun{Command: FirstRunServe, Success: false})
	firstRuns := bufferedFirstRuns(t)
	if len(firstRuns) != 1 {
		t.Fatalf("first-run events = %d, want 1", len(firstRuns))
	}
	line, err := json.Marshal(firstRuns[0])
	if err != nil {
		t.Fatalf("marshal buffered event: %v", err)
	}
	events := decodeBufferedEvents(line)
	body, err := otlp.MarshalCanonical(encodeLogs(events, "v1.2.3", "linux", "amd64"))
	if err != nil {
		t.Fatalf("marshal OTLP logs: %v", err)
	}
	request, diags := otlp.ParseAndValidateLogs(body)
	if diag.HasErrors(diags) {
		t.Fatalf("OTLP logs are structurally invalid: %v", diags)
	}
	if diags := cliusage.ValidateLogs(*request); diag.HasErrors(diags) {
		t.Fatalf("first-run:outcome fails the receiver vocabulary: %v", diags)
	}
}

func TestFirstRunVocabularyGuard(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "the-cli-and-the-receiver-share-one-record-shape", "the-cli-records-only-vocabulary-events")
	valid := Event{Name: cliusage.EventFirstRunOutcome, Data: map[string]any{
		cliusage.AttrCommand: FirstRunInit,
		cliusage.AttrSuccess: true,
	}}
	if err := validateEventVocabulary(valid); err != nil {
		t.Fatalf("valid first-run event rejected: %v", err)
	}
	// Each refused case changes one attribute of the valid record; a nil value
	// removes it.
	refused := []struct {
		name, attr string
		value      any
	}{
		{"a session command", cliusage.AttrCommand, "build"},
		{"a command list", cliusage.AttrCommand, []string{FirstRunInit}},
		{"a string success", cliusage.AttrSuccess, "true"},
		{"no success", cliusage.AttrSuccess, nil},
		{"no command", cliusage.AttrCommand, nil},
		{"a duration", cliusage.AttrDuration, int64(1)},
	}
	for _, refusal := range refused {
		data := maps.Clone(valid.Data)
		if refusal.value == nil {
			delete(data, refusal.attr)
		} else {
			data[refusal.attr] = refusal.value
		}
		if err := validateEventVocabulary(Event{Name: cliusage.EventFirstRunOutcome, Data: data}); err == nil {
			t.Errorf("%s: first-run event accepted", refusal.name)
		}
	}
	sessionEnd := maps.Clone(valid.Data)
	sessionEnd[cliusage.AttrDuration] = int64(1)
	sessionEnd[cliusage.AttrInteractive] = true
	if err := validateEventVocabulary(Event{Name: cliusage.EventSessionEnd, Data: sessionEnd}); err == nil {
		t.Error("session:end with a command accepted")
	}
}
