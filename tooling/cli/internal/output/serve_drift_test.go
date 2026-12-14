package output

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
)

const serveDriftMessage = `generated output "httpRoutes" at api/schema/http-routes.json differs from the bytes present before the task ran: 0 added, 0 removed, 1 changed; changed . — the worktree now holds the regenerated files; commit them`

// serveDriftResult is a passing generate step whose drift verdict warned, as a
// local serve run judges it.
func serveDriftResult(t *testing.T) *scheduler.JobResult {
	t.Helper()
	line, err := json.Marshal(struct {
		V        int    `json:"v"`
		Type     string `json:"type"`
		Severity string `json:"severity"`
		Code     string `json:"code"`
		Message  string `json:"message"`
		File     string `json:"file"`
	}{2, scheduler.EventTypeDiagnostic, "warning", extensionproto.OutputDriftDiagnosticCode, serveDriftMessage, "api/schema/http-routes.json"})
	if err != nil {
		t.Fatal(err)
	}
	return &scheduler.JobResult{
		Status: string(scheduler.TaskStatusSuccess),
		Events: []scheduler.RawJobEvent{serveLogEvent(t, string(line))},
	}
}

// renderServeDrift renders a generate step that warned on drift, then the end
// of the session, through renderer.
func renderServeDrift(t *testing.T, renderer scheduler.Renderer) {
	job := serveLogTestJob()
	job.JobDef.Name = "serve~generate"
	result := serveDriftResult(t)
	renderer.Start([]*scheduler.ScheduledJob{job})
	renderer.JobStart(job)
	renderer.JobComplete(job, result)
	renderer.Finish(map[string]*scheduler.JobResult{job.Key(): result}, scheduler.SessionOutcome{})
}

// A serve session ends when the server stops, so the drift warning of a step
// shows as the step ends, and the session's end does not repeat it.
func TestServeRendersADriftWarningOnceAsTheStepEnds(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "generated-output-drift", "a-local-serve-warns-on-drift-and-serves")
	for _, test := range []struct {
		name   string
		render func(*bytes.Buffer) scheduler.Renderer
	}{
		{"supervised", func(log *bytes.Buffer) scheduler.Renderer {
			return NewRenderer(Config{Output: "jsonl", Command: "serve", Out: &bytes.Buffer{}, NoColor: true, ServeMode: true, ServeLog: log})
		}},
		{"text", func(log *bytes.Buffer) scheduler.Renderer {
			return NewTextRenderer(log, log, TextRendererConfig{ServeMode: true})
		}},
		{"verbose text", func(log *bytes.Buffer) scheduler.Renderer {
			return NewTextRenderer(log, log, TextRendererConfig{ServeMode: true, Verbose: true})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var log bytes.Buffer
			renderer := test.render(&log)
			job := serveLogTestJob()
			job.JobDef.Name = "serve~generate"
			result := serveDriftResult(t)
			renderer.Start([]*scheduler.ScheduledJob{job})
			renderer.JobStart(job)
			renderer.JobComplete(job, result)
			if !strings.Contains(log.String(), "warning: "+serveDriftMessage) {
				t.Fatalf("the step's end did not show its drift warning:\n%s", log.String())
			}
			renderer.Finish(map[string]*scheduler.JobResult{job.Key(): result}, scheduler.SessionOutcome{})
			if got := strings.Count(log.String(), serveDriftMessage); got != 1 {
				t.Fatalf("the drift warning shows %d times, want once:\n%s", got, log.String())
			}
		})
	}

	// A run that is not a serve run keeps the warning in its summary.
	var plain bytes.Buffer
	renderServeDrift(t, NewTextRenderer(&plain, &plain, TextRendererConfig{}))
	if got := strings.Count(plain.String(), serveDriftMessage); got != 1 {
		t.Fatalf("a build shows its drift warning %d times, want once in its summary:\n%s", got, plain.String())
	}
}

// The live view writes a serve step's drift warning to the scrollback above
// its table as the step ends, and its summary does not repeat it.
func TestLiveServeRendersADriftWarningOnceAsTheStepEnds(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "generated-output-drift", "a-local-serve-warns-on-drift-and-serves")
	job := makeLiveTestJob("api", "serve")
	r, errOut := newTestRenderer(t, 120, job)
	r.serveMode = true
	result := serveDriftResult(t)
	r.JobComplete(job, result)
	if !strings.Contains(errOut.String(), "warning: "+serveDriftMessage) {
		t.Fatalf("the step's end did not show its drift warning:\n%s", errOut.String())
	}
	r.Finish(map[string]*scheduler.JobResult{job.Key(): result}, scheduler.SessionOutcome{})
	if got := strings.Count(errOut.String(), serveDriftMessage); got != 1 {
		t.Fatalf("the drift warning shows %d times, want once:\n%s", got, errOut.String())
	}
}
