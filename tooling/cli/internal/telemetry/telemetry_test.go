package telemetry

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
	otlp "go.putnami.dev/protocol/telemetry"
	"go.putnami.dev/protocol/telemetry/cliusage"
	"go.putnami.dev/tooling/cli/internal/hometest"
)

func TestResolvePrecedence(t *testing.T) {
	spectest.Proves(t, "cli/usage-telemetry", "collects-by-default", "a-ci-run-collects-by-default")
	spectest.Proves(t, "cli/usage-telemetry", "collects-by-default", "every-opt-out-still-disables")
	tests := []struct {
		name     string
		config   *Config
		env      map[string]string
		expected State
	}{
		{
			name:     "explicit config wins over every environment guard",
			config:   &Config{Enabled: boolPtr(true)},
			env:      map[string]string{"DO_NOT_TRACK": "1", "PUTNAMI_TELEMETRY": "off"},
			expected: State{Enabled: true, Decision: DecisionConfig},
		},
		{
			name:     "explicit opt-out wins over force enable",
			config:   &Config{Enabled: boolPtr(false)},
			env:      map[string]string{"PUTNAMI_TELEMETRY": "on"},
			expected: State{Enabled: false, Decision: DecisionConfig},
		},
		{
			name:     "explicit opt-out wins in CI",
			config:   &Config{Enabled: boolPtr(false)},
			env:      map[string]string{"CI": "true", "GITHUB_ACTIONS": "true"},
			expected: State{Enabled: false, Decision: DecisionConfig},
		},
		{
			name:     "do not track wins within environment",
			env:      map[string]string{"DO_NOT_TRACK": "1", "PUTNAMI_TELEMETRY": "on"},
			expected: State{Enabled: false, Decision: DecisionEnv},
		},
		{
			name:     "do not track disables in CI",
			env:      map[string]string{"DO_NOT_TRACK": "1", "CI": "true"},
			expected: State{Enabled: false, Decision: DecisionEnv},
		},
		{
			name:     "PUTNAMI_TELEMETRY=off disables",
			env:      map[string]string{"PUTNAMI_TELEMETRY": "off"},
			expected: State{Enabled: false, Decision: DecisionEnv},
		},
		{
			name:     "PUTNAMI_TELEMETRY=0 disables",
			env:      map[string]string{"PUTNAMI_TELEMETRY": "0"},
			expected: State{Enabled: false, Decision: DecisionEnv},
		},
		{
			name:     "PUTNAMI_TELEMETRY=false disables",
			env:      map[string]string{"PUTNAMI_TELEMETRY": "false"},
			expected: State{Enabled: false, Decision: DecisionEnv},
		},
		{
			name:     "a CI run collects by default",
			env:      map[string]string{"CI": "true", "GITHUB_ACTIONS": "true"},
			expected: State{Enabled: true, Decision: DecisionDefault},
		},
		{
			name:     "an agent run collects by default",
			env:      map[string]string{"CLAUDECODE": "1"},
			expected: State{Enabled: true, Decision: DecisionDefault},
		},
		{
			name:     "absence defaults on",
			expected: State{Enabled: true, Decision: DecisionDefault},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookup := func(key string) (string, bool) {
				value, present := tt.env[key]
				return value, present
			}
			if got := resolveWithEnv(tt.config, lookup); got != tt.expected {
				t.Fatalf("resolveWithEnv() = %+v, want %+v", got, tt.expected)
			}
		})
	}
}

// unattendedVariables are every variable DetectRunContext reads.
func unattendedVariables() []string {
	return RunContextVariables()
}

// attendedRun clears every CI and agent variable for the rest of t, so the
// test's own CI or agent does not change the run context it observes.
func attendedRun(t *testing.T) {
	t.Helper()
	for _, variable := range unattendedVariables() {
		t.Setenv(variable, "")
	}
}

func TestPrepareRunNoticesTheFirstRunInAnyMode(t *testing.T) {
	spectest.Proves(t, "cli/usage-telemetry", "the-first-eligible-run-prints-the-notice", "a-non-interactive-first-run-prints-the-notice")
	spectest.Proves(t, "cli/usage-telemetry", "the-first-eligible-run-prints-the-notice", "a-later-run-prints-no-notice")
	dir := hometest.Temp(t)
	attendedRun(t)
	t.Setenv("DO_NOT_TRACK", "0")
	t.Setenv("PUTNAMI_TELEMETRY", "")
	t.Setenv("GITHUB_ACTIONS", "true")

	client := NewClient()
	if !client.PrepareRun() {
		t.Fatal("the first non-interactive CI run did not request the notice")
	}
	if !client.CanCollect() {
		t.Fatal("the notice run did not collect")
	}
	if !client.DeliversBeforeExit() || client.DrainsInBackground() {
		t.Fatal("a CI notice run does not deliver before it exits")
	}
	client.TrackSessionEnd(SessionEnd{ExitCode: 0, DurationMS: 1, Interactive: false})
	if len(client.events) != 1 {
		t.Fatalf("notice run events = %d, want 1", len(client.events))
	}
	if cfg := readConfig(filepath.Join(dir, configFileName)); cfg.NoticeShownAt == "" {
		t.Fatal("notice timestamp was not persisted")
	}

	next := NewClient()
	if next.PrepareRun() {
		t.Fatal("a later run requested the notice again")
	}
	if !next.CanCollect() {
		t.Fatal("a later run did not collect")
	}
}

func TestPrepareRunShowsOneNoticeAndDropsLegacyBuffer(t *testing.T) {
	dir := hometest.Temp(t)
	attendedRun(t)
	t.Setenv("DO_NOT_TRACK", "0")
	t.Setenv("PUTNAMI_TELEMETRY", "on")
	bufferPath := filepath.Join(dir, bufferFileName)
	if err := os.WriteFile(bufferPath, []byte(`{"name":"session:end","timestamp":"2026-01-01T00:00:00Z"}`+"\n"), 0o644); err != nil {
		t.Fatalf("write legacy buffer: %v", err)
	}

	client := NewClient()
	if !client.PrepareRun() {
		t.Fatal("first interactive run did not request the notice")
	}
	if !client.CanCollect() {
		t.Fatal("notice run did not collect locally")
	}
	if !client.DrainsInBackground() || client.DeliversBeforeExit() {
		t.Fatal("an attended notice run does not drain in the background")
	}
	if _, err := os.Stat(bufferPath); !os.IsNotExist(err) {
		t.Fatalf("legacy buffer survived notice migration: %v", err)
	}

	client.TrackSessionEnd(SessionEnd{ExitCode: 0, DurationMS: 1, Interactive: true})
	if err := client.Flush(); err != nil {
		t.Fatalf("flush notice run: %v", err)
	}

	next := NewClient()
	if next.PrepareRun() {
		t.Fatal("notice was requested more than once")
	}
	if !next.DrainsInBackground() {
		t.Fatal("run after the notice was not allowed to drain")
	}
	if _, err := os.Stat(bufferPath); err != nil {
		t.Fatalf("the notice run's buffer was removed by the next run: %v", err)
	}
}

func TestPrepareRunWithoutTelemetryCollectsNothing(t *testing.T) {
	dir := hometest.Temp(t)
	attendedRun(t)
	t.Setenv("DO_NOT_TRACK", "1")
	t.Setenv("CLAUDECODE", "1")

	client := NewClient()
	if client.PrepareRun() {
		t.Fatal("a disabled run requested the notice")
	}
	if client.CanCollect() || client.DeliversBeforeExit() || client.DrainsInBackground() {
		t.Fatal("a disabled run may collect or deliver")
	}
	client.TrackSessionEnd(SessionEnd{ExitCode: 0, DurationMS: 1})
	if len(client.events) != 0 {
		t.Fatalf("a disabled run recorded %d events", len(client.events))
	}
	if _, err := os.Stat(filepath.Join(dir, configFileName)); !os.IsNotExist(err) {
		t.Fatalf("a disabled run wrote the configuration: %v", err)
	}
}

func TestClientDisabled(t *testing.T) {
	c := &Client{config: &Config{Enabled: boolPtr(false)}}
	if c.IsEnabled() {
		t.Fatal("expected disabled")
	}

	// Track should be no-op
	c.TrackSessionStart(SessionStart{})
	if len(c.events) != 0 {
		t.Fatal("expected no events when disabled")
	}

	// Flush should be no-op
	if err := c.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}
}

func TestClientEnabled(t *testing.T) {
	dir := t.TempDir()
	bufferPath := filepath.Join(dir, "buffer.jsonl")
	configPath := filepath.Join(dir, "config.json")
	if err := writeConfig(configPath, &Config{Enabled: boolPtr(true)}); err != nil {
		t.Fatalf("write config: %v", err)
	}

	c := &Client{
		config:     &Config{Enabled: boolPtr(true)},
		configPath: configPath,
		bufferPath: bufferPath,
	}

	if !c.IsEnabled() {
		t.Fatal("expected enabled")
	}

	c.TrackSessionStart(SessionStart{Commands: []string{"build"}, Projects: 5, Jobs: 2})
	c.TrackSessionEnd(SessionEnd{DurationMS: 42})

	if len(c.events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(c.events))
	}

	// Flush
	if err := c.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	// Events should be cleared
	if len(c.events) != 0 {
		t.Fatalf("expected 0 events after flush, got %d", len(c.events))
	}

	// Buffer file should exist with 2 lines
	data, err := os.ReadFile(bufferPath)
	if err != nil {
		t.Fatalf("read buffer: %v", err)
	}

	lines := bytes.Split(data, []byte("\n"))
	nonEmpty := 0
	for _, l := range lines {
		if len(l) > 0 {
			nonEmpty++
		}
	}
	if nonEmpty != 2 {
		t.Fatalf("expected 2 lines in buffer, got %d", nonEmpty)
	}

	// Parse first line
	var ev Event
	if err := json.Unmarshal(lines[0], &ev); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if ev.Name != cliusage.EventSessionStart {
		t.Errorf("expected %q, got %q", cliusage.EventSessionStart, ev.Name)
	}
	if ev.Data[cliusage.AttrProjects] != float64(5) {
		t.Errorf("expected projects=5, got %v", ev.Data[cliusage.AttrProjects])
	}
}

func TestSessionEndSaysOnlyTheFirstRunOfAWeekOrAMonth(t *testing.T) {
	spectest.Proves(t, "cli/usage-telemetry", "no-identifier-leaves-the-machine", "only-the-first-run-of-a-week-or-a-month-says-so")
	hometest.Temp(t)
	attendedRun(t)
	t.Setenv("DO_NOT_TRACK", "0")
	t.Setenv("PUTNAMI_TELEMETRY", "")

	runs := []struct {
		name                      string
		at                        time.Time
		firstOfWeek, firstOfMonth bool
	}{
		// 2026-11-25 is a Wednesday of ISO week 48.
		{"first run on the machine", time.Date(2026, time.November, 25, 9, 0, 0, 0, time.UTC), true, true},
		{"same week and month", time.Date(2026, time.November, 27, 9, 0, 0, 0, time.UTC), false, false},
		// 2026-11-30 is the Monday of ISO week 49, still in November.
		{"next week, same month", time.Date(2026, time.November, 30, 9, 0, 0, 0, time.UTC), true, false},
		// 2026-12-01 is the Tuesday of the same ISO week.
		{"same week, next month", time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC), false, true},
		{"same week and month again", time.Date(2026, time.December, 1, 23, 0, 0, 0, time.UTC), false, false},
	}
	for _, run := range runs {
		client := NewClient()
		client.PrepareRun()
		client.trackSessionEndAt(SessionEnd{ExitCode: 0, DurationMS: 1}, run.at)
		if len(client.events) != 1 {
			t.Fatalf("%s: recorded %d events, want 1", run.name, len(client.events))
		}
		data := client.events[0].Data
		if got := data[cliusage.AttrFirstOfWeek]; got != run.firstOfWeek {
			t.Errorf("%s: firstOfWeek = %v, want %v", run.name, got, run.firstOfWeek)
		}
		if got := data[cliusage.AttrFirstOfMonth]; got != run.firstOfMonth {
			t.Errorf("%s: firstOfMonth = %v, want %v", run.name, got, run.firstOfMonth)
		}
	}
}

// TestAReleasedCLIRewritingTheConfigKeepsTheMarkers runs a session end after
// a released CLI rewrote the configuration with only the fields it knows: the
// markers live in a file of their own, so the next session end of the same
// week is not counted again as the first.
func TestAReleasedCLIRewritingTheConfigKeepsTheMarkers(t *testing.T) {
	spectest.Proves(t, "cli/usage-telemetry", "no-identifier-leaves-the-machine", "only-the-first-run-of-a-week-or-a-month-says-so")
	dir := hometest.Temp(t)
	attendedRun(t)
	t.Setenv("DO_NOT_TRACK", "")
	t.Setenv("PUTNAMI_TELEMETRY", "")
	at := time.Date(2026, time.November, 25, 9, 0, 0, 0, time.UTC)

	first := NewClient()
	first.PrepareRun()
	first.trackSessionEndAt(SessionEnd{ExitCode: 0, DurationMS: 1}, at)
	released := `{"noticeShownAt":"2026-01-01T00:00:00Z","deviceId":"0123456789abcdef0123456789abcdef","deviceIdMonth":"2026-11"}`
	if err := os.WriteFile(filepath.Join(dir, configFileName), []byte(released), 0o644); err != nil {
		t.Fatalf("rewrite config as a released CLI: %v", err)
	}

	next := NewClient()
	next.PrepareRun()
	next.trackSessionEndAt(SessionEnd{ExitCode: 0, DurationMS: 1}, at.Add(time.Hour))
	if got := next.events[0].Data[cliusage.AttrFirstOfWeek]; got != false {
		t.Fatalf("firstOfWeek after a released CLI rewrote the config = %v, want false", got)
	}
}

// TestASessionEndAfterOptOutClaimsNoPeriod withdraws consent between the
// collection check and the claim: the claim writes no marker.
func TestASessionEndAfterOptOutClaimsNoPeriod(t *testing.T) {
	dir := hometest.Temp(t)
	attendedRun(t)
	t.Setenv("DO_NOT_TRACK", "")
	t.Setenv("PUTNAMI_TELEMETRY", "")
	client := NewClient()
	client.PrepareRun()
	if err := Disable(); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if week, month := client.claimRunPeriods(time.Now()); week || month {
		t.Fatalf("claim after opt-out = %v, %v, want none", week, month)
	}
	if _, err := os.Stat(filepath.Join(dir, periodsFileName)); !os.IsNotExist(err) {
		t.Fatalf("a claim after opt-out wrote the markers: %v", err)
	}
}

func TestPrepareRunRemovesALegacyIdentifier(t *testing.T) {
	spectest.Proves(t, "cli/usage-telemetry", "no-identifier-leaves-the-machine", "a-previous-identifier-is-forgotten")
	for name, env := range map[string]string{"enabled": "", "disabled": "1"} {
		t.Run(name, func(t *testing.T) {
			dir := hometest.Temp(t)
			attendedRun(t)
			t.Setenv("PUTNAMI_TELEMETRY", "")
			t.Setenv("DO_NOT_TRACK", env)
			configPath := filepath.Join(dir, configFileName)
			legacy := `{"noticeShownAt":"2026-01-01T00:00:00Z","deviceId":"0123456789abcdef0123456789abcdef","deviceIdMonth":"2026-01"}`
			if err := os.WriteFile(configPath, []byte(legacy), 0o644); err != nil {
				t.Fatalf("write legacy config: %v", err)
			}

			client := NewClient()
			client.PrepareRun()
			client.TrackSessionEnd(SessionEnd{ExitCode: 0, DurationMS: 1})
			if err := client.Flush(); err != nil {
				t.Fatalf("flush: %v", err)
			}

			configBytes, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatalf("read config: %v", err)
			}
			if bytes.Contains(configBytes, []byte("deviceId")) || bytes.Contains(configBytes, []byte("0123456789abcdef")) {
				t.Fatalf("config still holds the legacy identifier: %s", configBytes)
			}
			buffer, _ := os.ReadFile(filepath.Join(dir, bufferFileName))
			if bytes.Contains(buffer, []byte("0123456789abcdef")) || bytes.Contains(buffer, []byte("deviceId")) {
				t.Fatalf("buffer holds the legacy identifier: %s", buffer)
			}
		})
	}
}

func TestFlushBoundsBufferFile(t *testing.T) {
	dir := t.TempDir()
	bufferPath := filepath.Join(dir, "buffer.jsonl")
	configPath := filepath.Join(dir, "config.json")
	if err := writeConfig(configPath, &Config{Enabled: boolPtr(true)}); err != nil {
		t.Fatalf("write config: %v", err)
	}

	c := &Client{
		config:     &Config{Enabled: boolPtr(true)},
		configPath: configPath,
		bufferPath: bufferPath,
	}

	// Record well past the bound across several flushes and confirm the file
	// never retains more than maxBufferEvents records.
	const total = maxBufferEvents + 250
	for i := 0; i < total; i++ {
		c.TrackSessionEnd(SessionEnd{DurationMS: int64(i)})
		if i%100 == 0 {
			if err := c.Flush(); err != nil {
				t.Fatalf("flush: %v", err)
			}
		}
	}
	if err := c.Flush(); err != nil {
		t.Fatalf("final flush: %v", err)
	}

	data, err := os.ReadFile(bufferPath)
	if err != nil {
		t.Fatalf("read buffer: %v", err)
	}
	lines := bytes.Split(data, []byte("\n"))
	if len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	if len(lines) != maxBufferEvents {
		t.Fatalf("buffer holds %d records, want bound of %d", len(lines), maxBufferEvents)
	}

	// The retained records must be the most recent ones (oldest dropped).
	var first Event
	if err := json.Unmarshal(lines[0], &first); err != nil {
		t.Fatalf("unmarshal first: %v", err)
	}
	if first.Data[cliusage.AttrDuration] != float64(total-maxBufferEvents) {
		t.Errorf("first retained record duration=%v, want %d (oldest dropped)", first.Data[cliusage.AttrDuration], total-maxBufferEvents)
	}

	var last Event
	if err := json.Unmarshal(lines[len(lines)-1], &last); err != nil {
		t.Fatalf("unmarshal last: %v", err)
	}
	if last.Data[cliusage.AttrDuration] != float64(total-1) {
		t.Errorf("last retained record duration=%v, want %d (newest kept)", last.Data[cliusage.AttrDuration], total-1)
	}
}

func TestConfigReadWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	cfg := &Config{
		Enabled:       boolPtr(true),
		NoticeShownAt: "2026-01-01T00:00:00Z",
	}

	if err := writeConfig(path, cfg); err != nil {
		t.Fatalf("write: %v", err)
	}

	read := readConfig(path)
	if read.Enabled == nil || !*read.Enabled {
		t.Error("expected enabled")
	}
	if read.NoticeShownAt != "2026-01-01T00:00:00Z" {
		t.Errorf("expected notice time, got %q", read.NoticeShownAt)
	}
}

func TestDisableRemovesRunMarkersBufferAndHandoffTemporary(t *testing.T) {
	dir := hometest.Temp(t)
	configPath := filepath.Join(dir, configFileName)
	bufferPath := filepath.Join(dir, bufferFileName)
	legacy := `{"enabled":true,"deviceId":"0123456789abcdef0123456789abcdef","deviceIdMonth":"2026-01"}`
	if err := os.WriteFile(configPath, []byte(legacy), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := os.WriteFile(periodsPath(bufferPath), []byte(`{"week":"2026-W01","month":"2026-01"}`), 0o644); err != nil {
		t.Fatalf("write periods: %v", err)
	}
	if err := os.WriteFile(bufferPath, []byte("buffered event\n"), 0o644); err != nil {
		t.Fatalf("write buffer: %v", err)
	}
	if err := os.WriteFile(handoffTempPath(bufferPath), []byte("handoff copy\n"), 0o644); err != nil {
		t.Fatalf("write handoff temporary: %v", err)
	}

	if err := Disable(); err != nil {
		t.Fatalf("disable: %v", err)
	}

	configBytes, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(configBytes, &raw); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if _, err := os.Stat(periodsPath(bufferPath)); !os.IsNotExist(err) {
		t.Errorf("the week and month markers survived disable: %v", err)
	}
	for _, key := range []string{"deviceId", "deviceIdMonth"} {
		if _, ok := raw[key]; ok {
			t.Errorf("disabled config retains %s", key)
		}
	}
	if _, err := os.Stat(bufferPath); !os.IsNotExist(err) {
		t.Fatalf("buffer still exists after disable: %v", err)
	}
	if _, err := os.Stat(handoffTempPath(bufferPath)); !os.IsNotExist(err) {
		t.Fatalf("handoff temporary still exists after disable: %v", err)
	}
}

func TestSessionEventVocabularyGuard(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "the-cli-and-the-receiver-share-one-record-shape", "the-cli-records-only-vocabulary-events")
	c := &Client{config: &Config{Enabled: boolPtr(true)}}
	c.TrackSessionStart(SessionStart{
		Commands: []string{"build", "test", "unregistered-command", "build"},
		Declarers: map[string][]string{
			"build":                {"@putnami/go"},
			"test":                 {"@acme/rust", "@putnami/go"},
			"unregistered-command": {"@putnami/go"},
		},
		Projects:    2,
		Jobs:        3,
		Flags:       FlagPresence{Impacted: true, Coverage: true, Output: true, NoCache: true, Projects: true, Watch: true},
		Interactive: true,
	})
	for _, exitCode := range []int{0, 1, 2, 3, 4, 130} {
		c.TrackSessionEnd(SessionEnd{ExitCode: exitCode, DurationMS: int64(exitCode), Interactive: true})
	}

	if got, want := len(c.events), 7; got != want {
		t.Fatalf("recorded events = %d, want %d", got, want)
	}
	for _, event := range c.events {
		if err := validateEventVocabulary(event); err != nil {
			t.Fatalf("emitted event %#v escaped vocabulary: %v", event, err)
		}
	}

	commands, ok := c.events[0].Data[cliusage.AttrCommands].([]string)
	if !ok {
		t.Fatalf("commands type = %T, want []string", c.events[0].Data[cliusage.AttrCommands])
	}
	if len(commands) != 2 || commands[0] != "build" || commands[1] != "test" {
		t.Fatalf("commands = %v, want [build test]", commands)
	}

	for _, event := range c.events[1:] {
		success, _ := event.Data[cliusage.AttrSuccess].(bool)
		_, hasCategory := event.Data[cliusage.AttrErrorCategory]
		if success && hasCategory {
			t.Fatalf("successful session:end has error category: %#v", event.Data)
		}
		if !success && !hasCategory {
			t.Fatalf("failed session:end lacks error category: %#v", event.Data)
		}
	}
}

func TestSessionStartWithoutRecordableCommandConformsOnTheWire(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "the-cli-and-the-receiver-share-one-record-shape", "the-cli-records-only-vocabulary-events")
	c := &Client{config: &Config{Enabled: boolPtr(true)}}
	c.TrackSessionStart(SessionStart{
		Commands:    []string{"rust-build"},
		Projects:    2,
		Jobs:        3,
		Interactive: true,
	})
	if got := len(c.events); got != 1 {
		t.Fatalf("recorded events = %d, want 1", got)
	}
	if commands, _ := c.events[0].Data[cliusage.AttrCommands].([]string); len(commands) != 0 {
		t.Fatalf("commands = %v, want none", commands)
	}

	line, err := json.Marshal(c.events[0])
	if err != nil {
		t.Fatalf("marshal buffered event: %v", err)
	}
	events := decodeBufferedEvents(line)
	if len(events) != 1 {
		t.Fatalf("buffered events = %d, want 1", len(events))
	}
	body, err := otlp.MarshalCanonical(encodeLogs(events, "v1.2.3", "linux", "amd64"))
	if err != nil {
		t.Fatalf("marshal OTLP logs: %v", err)
	}
	request, diags := otlp.ParseAndValidateLogs(body)
	if diag.HasErrors(diags) {
		t.Fatalf("OTLP logs are structurally invalid: %v", diags)
	}
	if diags := cliusage.ValidateLogs(*request); diag.HasErrors(diags) {
		t.Fatalf("session:start without a recordable command fails the receiver vocabulary: %v", diags)
	}
}

// A session-start records a command only when it is in the shared vocabulary
// and an extension of the @putnami scope declares it public, in request order.
func TestSessionStartRecordsOnlyFirstPartyCommands(t *testing.T) {
	t.Parallel()
	// Past the cap: one more first-party command than a record may name,
	// after a third-party command and a repeat that must not use up the budget.
	var firstParty []string
	for _, command := range cliusage.Commands {
		if command != "clientgen" && len(firstParty) <= cliusage.MaxCommands {
			firstParty = append(firstParty, command)
		}
	}
	overCap := append([]string{"clientgen", firstParty[0]}, firstParty...)
	overCapDeclarers := map[string][]string{"clientgen": {"@acme/clientgen"}}
	for _, command := range firstParty {
		overCapDeclarers[command] = []string{"@putnami/go"}
	}

	tests := []struct {
		name      string
		commands  []string
		declarers map[string][]string
		want      []string
	}{
		{
			name: "third-party, undeclared and unknown commands are omitted",
			commands: []string{
				"validate-workspace", "clientgen", "build", "deploy", "private-command", "cloud-deploy",
			},
			declarers: map[string][]string{
				"validate-workspace": {"@putnami/sdd"},
				"clientgen":          {"@acme/clientgen"},
				"build":              {"@acme/rust", "@putnami/go"},
				"private-command":    {"@putnami/go"},
				"cloud-deploy":       {"@putnami-fork/cloud"},
			},
			want: []string{"validate-workspace", "build"},
		},
		{
			name:      "a repeated command is recorded once",
			commands:  []string{"build", "test", "build"},
			declarers: map[string][]string{"build": {"@putnami/go"}, "test": {"@putnami/go"}},
			want:      []string{"build", "test"},
		},
		{
			name:      "at most MaxCommands commands are recorded",
			commands:  overCap,
			declarers: overCapDeclarers,
			want:      firstParty[:cliusage.MaxCommands],
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := &Client{config: &Config{Enabled: boolPtr(true)}}
			c.TrackSessionStart(SessionStart{Commands: tt.commands, Declarers: tt.declarers})

			if len(c.events) != 1 {
				t.Fatalf("recorded events = %d, want 1", len(c.events))
			}
			if err := validateEventVocabulary(c.events[0]); err != nil {
				t.Fatalf("session:start escaped the vocabulary: %v", err)
			}
			got, _ := c.events[0].Data[cliusage.AttrCommands].([]string)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("recorded commands = %v, want %v", got, tt.want)
			}
			if !cliusage.IsCommands(strings.Join(got, ",")) {
				t.Fatalf("the receiver would drop recorded commands %v", got)
			}
		})
	}
}

func TestSessionEventVocabularyGuardRejectsUnapprovedValues(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "the-cli-and-the-receiver-share-one-record-shape", "the-cli-records-only-vocabulary-events")
	tests := []struct {
		name  string
		event Event
	}{
		{
			name:  "unknown attribute",
			event: Event{Name: cliusage.EventSessionStart, Data: map[string]any{"path": "/private/workspace"}},
		},
		{
			name:  "unknown command",
			event: Event{Name: cliusage.EventSessionStart, Data: map[string]any{cliusage.AttrCommands: []string{"private-command"}}},
		},
		{
			name:  "unknown error category",
			event: Event{Name: cliusage.EventSessionEnd, Data: map[string]any{cliusage.AttrErrorCategory: "network timeout"}},
		},
		{
			name: "successful session with error category",
			event: Event{Name: cliusage.EventSessionEnd, Data: map[string]any{
				cliusage.AttrSuccess:       true,
				cliusage.AttrDuration:      int64(1),
				cliusage.AttrInteractive:   false,
				cliusage.AttrErrorCategory: cliusage.ErrorCategoryFailure,
			}},
		},
		{
			name: "failed session without error category",
			event: Event{Name: cliusage.EventSessionEnd, Data: map[string]any{
				cliusage.AttrSuccess:     false,
				cliusage.AttrDuration:    int64(1),
				cliusage.AttrInteractive: false,
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := validateEventVocabulary(tt.event); err == nil {
				t.Fatalf("validateEventVocabulary(%#v) succeeded for out-of-vocabulary data", tt.event)
			}
		})
	}
}

func TestConfigMissing(t *testing.T) {
	cfg := readConfig("/nonexistent/path")
	if cfg.Enabled != nil {
		t.Error("missing config should leave the explicit state unset")
	}
}

func TestShowWithBufferedEvents(t *testing.T) {
	dir := t.TempDir()
	bufferPath := filepath.Join(dir, bufferFileName)

	// Write JSONL events to the buffer file
	events := []Event{
		{Name: "cmd:build", Timestamp: "2026-01-01T00:00:00Z", Data: map[string]any{"count": float64(3)}},
		{Name: "cmd:test", Timestamp: "2026-01-01T00:01:00Z", Data: nil},
	}

	f, err := os.Create(bufferPath)
	if err != nil {
		t.Fatalf("create buffer: %v", err)
	}
	enc := json.NewEncoder(f)
	for _, ev := range events {
		if err := enc.Encode(ev); err != nil {
			t.Fatalf("encode: %v", err)
		}
	}
	f.Close()

	// Override HOME so Show() reads from our temp dir
	hometest.Set(t, dir)

	got, err := Show()
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("Show returned %d events, want 2", len(got))
	}
	if got[0].Name != "cmd:build" {
		t.Errorf("event[0].Name = %q, want %q", got[0].Name, "cmd:build")
	}
	if got[0].Data["count"] != float64(3) {
		t.Errorf("event[0].Data[count] = %v, want 3", got[0].Data["count"])
	}
	if got[1].Name != "cmd:test" {
		t.Errorf("event[1].Name = %q, want %q", got[1].Name, "cmd:test")
	}
}

func TestShowNoBufferFile(t *testing.T) {
	hometest.Temp(t)

	got, err := Show()
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	if got != nil {
		t.Fatalf("Show returned %d events, want nil", len(got))
	}
}

func TestShowSkipsMalformedLines(t *testing.T) {
	dir := t.TempDir()
	bufferPath := filepath.Join(dir, bufferFileName)

	// Write a mix of valid and invalid JSONL
	content := `{"name":"good","timestamp":"2026-01-01T00:00:00Z"}
not-valid-json
{"name":"also-good","timestamp":"2026-01-02T00:00:00Z"}
`
	if err := os.WriteFile(bufferPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write buffer: %v", err)
	}

	hometest.Set(t, dir)

	got, err := Show()
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("Show returned %d events, want 2 (malformed line skipped)", len(got))
	}
	if got[0].Name != "good" {
		t.Errorf("event[0].Name = %q, want %q", got[0].Name, "good")
	}
	if got[1].Name != "also-good" {
		t.Errorf("event[1].Name = %q, want %q", got[1].Name, "also-good")
	}
}

func TestNewClient(t *testing.T) {
	dir := hometest.Temp(t)
	t.Setenv("DO_NOT_TRACK", "0")
	t.Setenv("PUTNAMI_TELEMETRY", "on")

	// No config file — telemetry defaults on until an explicit opt-out.
	c := NewClient()
	if !c.IsEnabled() {
		t.Error("expected enabled when no config file exists")
	}

	// Write an enabled config and create a new client
	cfg := &Config{Enabled: boolPtr(true), NoticeShownAt: "2026-01-01T00:00:00Z"}
	configPath := filepath.Join(dir, configFileName)
	if err := writeConfig(configPath, cfg); err != nil {
		t.Fatalf("write config: %v", err)
	}

	c = NewClient()
	if !c.IsEnabled() {
		t.Error("expected enabled after writing config")
	}
	if c.config.NoticeShownAt != "2026-01-01T00:00:00Z" {
		t.Errorf("NoticeShownAt = %q, want %q", c.config.NoticeShownAt, "2026-01-01T00:00:00Z")
	}
}

func TestStatus(t *testing.T) {
	dir := hometest.Temp(t)

	// No config — explicit state remains unset.
	cfg := Status()
	if cfg.Enabled != nil {
		t.Error("expected unset config when no config exists")
	}

	// Write config
	if err := writeConfig(filepath.Join(dir, configFileName), &Config{
		Enabled:          boolPtr(true),
		NoticeShownAt:    "2026-03-08T00:00:00Z",
		FirstRunsPending: []string{"serve"},
	}); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg = Status()
	if cfg.Enabled == nil || !*cfg.Enabled {
		t.Error("expected enabled")
	}
	if len(cfg.FirstRunsPending) != 1 {
		t.Errorf("FirstRunsPending = %v, want [serve]", cfg.FirstRunsPending)
	}
	if cfg.NoticeShownAt != "2026-03-08T00:00:00Z" {
		t.Errorf("NoticeShownAt = %q, want %q", cfg.NoticeShownAt, "2026-03-08T00:00:00Z")
	}
}
