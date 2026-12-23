package output

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/workspace_state"
)

const serveLogReadyLine = `{"v":2,"type":"ready","target":"server","name":"api","endpoints":[{"scheme":"http","host":"127.0.0.1","port":43120}],"durationMs":420}`

func serveLogTestJob() *jobmodel.ScheduledJob {
	return &jobmodel.ScheduledJob{
		Project:   &workspacemodel.Project{ID: "/api", Name: "api", Path: "api"},
		Extension: &extensionmodel.ExtensionDescription{Name: "@putnami/go", Path: "/ext"},
		JobDef:    &extensionmodel.JobDefinition{Name: "serve~serve", ExtensionName: "@putnami/go"},
	}
}

func serveLogEvent(t *testing.T, line string) jobmodel.RawJobEvent {
	t.Helper()
	event, ok := jobmodel.ParseRawEvent(line)
	if !ok {
		t.Fatalf("parse %s", line)
	}
	return event
}

// serveLogRun renders one serve step that logs logs lines and then claims
// readiness, through renderer recorded into a session, and returns the live
// stream and the session artifact.
func serveLogRun(t *testing.T, renderer jobmodel.Renderer, live *bytes.Buffer, logs int) ([]byte, []byte) {
	t.Helper()
	lines := make([]string, 0, logs+1)
	for i := 0; i < logs; i++ {
		lines = append(lines, `{"v":2,"type":"log","level":"info","message":"api request `+strings.Repeat("detail ", 140)+`"}`)
	}
	lines = append(lines, `{"v":2,"type":"log","level":"info","message":"listening on 127.0.0.1:43120"}`)
	return serveLogRunLines(t, renderer, live, lines)
}

// serveLogRunLines is serveLogRun with the step's lines before its ready
// claim.
func serveLogRunLines(t *testing.T, renderer jobmodel.Renderer, live *bytes.Buffer, lines []string) ([]byte, []byte) {
	t.Helper()
	session, err := workspace_state.NewSession(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	renderer = WithSessionRecording(renderer, session, false)
	job := serveLogTestJob()
	result := &jobmodel.JobResult{Status: string(jobmodel.TaskStatusSuccess)}
	renderer.Start([]*jobmodel.ScheduledJob{job})
	renderer.JobStart(job)
	for _, line := range lines {
		renderer.JobEvent(job, serveLogEvent(t, line))
	}
	renderer.JobEvent(job, serveLogEvent(t, serveLogReadyLine))
	renderer.JobComplete(job, result)
	renderer.Finish(map[string]*jobmodel.JobResult{job.Key(): result}, jobmodel.SessionOutcome{})
	session.Close()
	artifact, err := os.ReadFile(filepath.Join(session.Dir(), protocolcli.MachineOutputArtifactPath))
	if err != nil {
		t.Fatal(err)
	}
	return live.Bytes(), artifact
}

// recordShapes reduces a stream to what does not vary between two runs: each
// record's kind and, for a task event, the event's type and message.
func recordShapes(t *testing.T, stream []byte) []string {
	t.Helper()
	var shapes []string
	for _, line := range bytes.Split(bytes.TrimSpace(stream), []byte{'\n'}) {
		var record protocolcli.SessionStreamRecord
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatalf("parse stream record: %v (line: %q)", err, line)
		}
		shape := record.Record
		if record.Event != nil {
			eventType, _ := record.Event["type"].(string)
			message, _ := record.Event["message"].(string)
			shape += " " + eventType + " " + message
		}
		shapes = append(shapes, shape)
	}
	return shapes
}

// A supervised serve run's stdout is the session stream it would be without the
// serve log, recorded into the session the same way, and the serve log carries
// the workload's output rendered as `putnami serve` renders it in text mode.
func TestServeLogRendererKeepsTheStreamAndRendersTheServeLog(t *testing.T) {
	spectest.Proves(t, "cli/supervised-serve-run", "a-supervised-serve-run-splits-its-output", "stdout-keeps-the-stream-and-stderr-renders-the-serve-steps")
	var live, serveLog, plainLive bytes.Buffer
	supervised := NewRenderer(Config{Output: "jsonl", Command: "serve", Out: &live, NoColor: true, ServeMode: true, ServeLog: &serveLog})
	if _, ok := supervised.(*serveLogRenderer); !ok {
		t.Fatalf("a jsonl run with a serve log renders through %T, want the serve log fan-out", supervised)
	}
	stream, artifact := serveLogRun(t, supervised, &live, 0)
	plain, _ := serveLogRun(t, NewRenderer(Config{Output: "jsonl", Command: "serve", Out: &plainLive, NoColor: true, ServeMode: true}), &plainLive, 0)

	if violations := protocolcli.ValidateSessionStream(stream, artifact); len(violations) != 0 {
		t.Fatalf("the supervised stream breaks the session stream contract: %+v", violations)
	}
	got, want := recordShapes(t, stream), recordShapes(t, plain)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("the supervised stream differs from the plain one:\n got %q\nwant %q", got, want)
	}
	text := serveLog.String()
	if !strings.Contains(text, "listening on 127.0.0.1:43120") {
		t.Errorf("the serve log does not carry the workload's log line:\n%s", text)
	}
	if strings.Contains(text, `"record"`) || bytes.Contains(stream, []byte("\n  ")) {
		t.Errorf("a stream leaked into the other:\nserve log:\n%s", text)
	}
	if _, fans := NewRenderer(Config{Output: "json", Out: &bytes.Buffer{}, ServeLog: &serveLog}).(*serveLogRenderer); fans {
		t.Error("an aggregated json run fans out to the serve log, whose envelope is written once at the end")
	}
}

// The serve log carries the tasks alone: a failed serve step's output, end and
// details, and no session summary, such as an opening line, the failure hint,
// the abort line or the counts, which the supervisor renders for its own
// session.
func TestServeLogCarriesTheTasksAlone(t *testing.T) {
	spectest.Proves(t, "cli/supervised-serve-run", "a-supervised-serve-run-splits-its-output", "the-serve-log-carries-no-session-summary")
	var live, serveLog bytes.Buffer
	renderer := NewRenderer(Config{Output: "jsonl", Command: "serve", Out: &live, NoColor: true, ServeMode: true, ServeLog: &serveLog})
	job := serveLogTestJob()
	result := &jobmodel.JobResult{
		Status: string(jobmodel.TaskStatusFailed),
		Error:  &jobmodel.JobError{Message: "api cannot start"},
	}
	renderer.Start([]*jobmodel.ScheduledJob{job})
	renderer.JobStart(job)
	renderer.JobEvent(job, serveLogEvent(t, `{"v":2,"type":"log","level":"info","message":"api starting"}`))
	renderer.JobComplete(job, result)
	renderer.Finish(map[string]*jobmodel.JobResult{job.Key(): result}, jobmodel.SessionOutcome{Aborted: true, AbortedBy: jobmodel.SourceSignal})

	lines := strings.Split(strings.TrimSuffix(serveLog.String(), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("the serve log has %d lines, want the log line, the failed end and its detail:\n%s", len(lines), serveLog.String())
	}
	if !strings.Contains(lines[0], "api starting") {
		t.Errorf("the serve log opens with %q, want the step's log line", lines[0])
	}
	if !strings.Contains(lines[1], "serve~serve") || !strings.Contains(lines[2], "api cannot start") {
		t.Errorf("the serve log does not end the step with its failure:\n%s", serveLog.String())
	}
	for _, sessionText := range []string{"Hint:", "1/1 failed", "Session ", "succeeded"} {
		if strings.Contains(serveLog.String(), sessionText) {
			t.Errorf("the serve log carries the session summary text %q:\n%s", sessionText, serveLog.String())
		}
	}
	if !bytes.Contains(live.Bytes(), []byte(`"record":"session:end"`)) {
		t.Errorf("the stream lost its session:end record:\n%s", live.String())
	}
}

// A workload that logged past the stream's ordinary partition still delivers
// its ready claim live: the claim is the control event a supervisor waits on.
func TestServeLogRendererKeepsAReadyClaimLiveAfterTheOrdinaryPartition(t *testing.T) {
	spectest.Proves(t, "cli/supervised-serve-run", "ready-claims-are-never-elided", "a-ready-claim-uses-the-failure-reserve")
	var live, serveLog bytes.Buffer
	renderer := NewRenderer(Config{Output: "jsonl", Command: "serve", Out: &live, NoColor: true, ServeMode: true, ServeLog: &serveLog})
	stream, artifact := serveLogRun(t, renderer, &live, 900)

	if violations := protocolcli.ValidateSessionStream(stream, artifact); len(violations) != 0 {
		t.Fatalf("bounded stream violations: %+v", violations)
	}
	lines := bytes.Split(bytes.TrimSpace(stream), []byte{'\n'})
	var final protocolcli.BoundedSessionEndRecord
	if err := json.Unmarshal(lines[len(lines)-1], &final); err != nil {
		t.Fatal(err)
	}
	if final.MachineOutput.Elided.Ordinary.Records == 0 {
		t.Fatalf("the flood elided nothing, so it did not spend the ordinary partition: %+v", final.MachineOutput.Elided)
	}
	if !bytes.Contains(stream, []byte(`"type":"ready"`)) || !bytes.Contains(stream, []byte(`"port":43120`)) {
		t.Error("the ready claim was elided from the live stream")
	}
	if got := strings.Count(serveLog.String(), "api request"); got != 900 {
		t.Errorf("the serve log carries %d of the 900 log lines, want every one", got)
	}
}

// The failure reserve bounds a ready claim: the claim shares it with failure
// evidence, so once 256 error records spent it in normal mode, a later claim
// is elided from the live stream, counted as a failure elision, and kept in
// the session artifact.
func TestServeLogRendererElidesAReadyClaimOnceTheFailureReserveIsSpent(t *testing.T) {
	spectest.Proves(t, "cli/supervised-serve-run", "ready-claims-are-never-elided", "a-ready-claim-shares-the-bounded-failure-reserve")
	budget, ok := protocolcli.MachineOutputBudgetFor(protocolcli.MachineOutputModeNormal)
	if !ok || budget.FailureReserveRecords != 256 || budget.FailureReserveBytes != 256<<10 {
		t.Fatalf("normal failure reserve = %d records / %d bytes, want the documented 256 / 256 KiB", budget.FailureReserveRecords, budget.FailureReserveBytes)
	}
	verbose, ok := protocolcli.MachineOutputBudgetFor(protocolcli.MachineOutputModeVerbose)
	if !ok || verbose.FailureReserveRecords != 2048 || verbose.FailureReserveBytes != 2<<20 {
		t.Fatalf("verbose failure reserve = %d records / %d bytes, want the documented 2048 / 2 MiB", verbose.FailureReserveRecords, verbose.FailureReserveBytes)
	}
	var live, serveLog bytes.Buffer
	renderer := NewRenderer(Config{Output: "jsonl", Command: "serve", Out: &live, NoColor: true, ServeMode: true, ServeLog: &serveLog})
	lines := make([]string, 0, budget.FailureReserveRecords)
	for i := 0; i < budget.FailureReserveRecords; i++ {
		lines = append(lines, `{"v":2,"type":"log","level":"error","message":"api failure"}`)
	}
	stream, artifact := serveLogRunLines(t, renderer, &live, lines)

	if violations := protocolcli.ValidateSessionStream(stream, artifact); len(violations) != 0 {
		t.Fatalf("bounded stream violations: %+v", violations)
	}
	streamLines := bytes.Split(bytes.TrimSpace(stream), []byte{'\n'})
	var final protocolcli.BoundedSessionEndRecord
	if err := json.Unmarshal(streamLines[len(streamLines)-1], &final); err != nil {
		t.Fatal(err)
	}
	if final.MachineOutput.Elided.Failure.Records != 1 {
		t.Errorf("failure elisions = %+v, want the one ready claim past the reserve", final.MachineOutput.Elided.Failure)
	}
	if bytes.Contains(stream, []byte(`"type":"ready"`)) {
		t.Error("the live stream carries a ready claim past the spent failure reserve")
	}
	if !bytes.Contains(artifact, []byte(`"type":"ready"`)) {
		t.Error("the session artifact lost the elided ready claim")
	}
}

// A warning of several lines, such as the refusals of a page's
// Content-Security-Policy, stands apart from the request lines around it; a
// one-line warning and a table a program logs keep their place.
func TestServeLogSetsAMultiLineWarningApart(t *testing.T) {
	var serveLog bytes.Buffer
	renderer := NewRenderer(Config{Output: "jsonl", Command: "serve", Out: &bytes.Buffer{}, NoColor: true, ServeMode: true, ServeLog: &serveLog})
	job := serveLogTestJob()
	renderer.Start([]*jobmodel.ScheduledJob{job})
	for _, line := range []string{
		`{"v":2,"type":"log","level":"info","message":"GET /a"}`,
		`{"v":2,"type":"log","level":"warn","message":"refused\n  link x: add x"}`,
		`{"v":2,"type":"log","level":"warn","message":"slow"}`,
		`{"v":2,"type":"log","level":"info","message":"Route\n/"}`,
	} {
		renderer.JobEvent(job, serveLogEvent(t, line))
	}
	label := "  serve(" + job.Project.Name + ") "
	want := label + "INF GET /a\n" +
		"\n" + label + "WRN refused\n  link x: add x\n\n" +
		label + "WRN slow\n" +
		label + "INF Route\n/\n"
	if got := serveLog.String(); got != want {
		t.Errorf("serve log = %q, want %q", got, want)
	}
}
