package output

import (
	"bytes"
	"strings"
	"testing"

	"go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/protocol/features/spectest"
)

func progressEvent(current, total float64, message string) jobs.RawJobEvent {
	event := logEvent("", message)
	delete(event.Data, "level") // The runtime's progress event has none.
	event.Type = jobs.EventTypeProgress
	event.Data["current"], event.Data["total"] = current, total
	return event
}

func TestATaskMessagePrintsAsItArrives(t *testing.T) {
	spectest.Proves(t, "cli/diagnostics-results", "a-task-message-prints-while-it-runs", "a-message-prints-as-it-arrives-on-and-off-a-terminal")
	job := makeLiveTestJob("web", "test~e2e")

	live, liveOut := newTestRenderer(t, 120, job)
	live.JobEvent(job, progressEvent(2, 5, ""))
	live.JobEvent(job, progressEvent(0, 0, "failed: home"))
	if !strings.Contains(liveOut.String(), "failed: home\n") {
		t.Errorf("live output = %q, want the message on a line", liveOut.String())
	}
	if got := live.runningValue(live.rowByID[job.Project.ID].commands[commandName(job)]); got != "2/5" {
		t.Errorf("the row shows %q after a message, want its count 2/5", got)
	}

	var out, errOut bytes.Buffer
	text := NewTextRenderer(&out, &errOut, TextRendererConfig{})
	text.JobEvent(job, progressEvent(2, 5, "Running tests"))
	text.JobEvent(job, progressEvent(0, 0, "failed: home"))
	if got := errOut.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "test") || !strings.Contains(got, "failed: home") || strings.Contains(got, levelTag("debug")) {
		t.Errorf("text output = %q, want the message alone, on one line that names its task", got)
	}

	var quietOut bytes.Buffer
	NewTextRenderer(&quietOut, &quietOut, TextRendererConfig{Quiet: true}).JobEvent(job, progressEvent(0, 0, "failed: home"))
	if quietOut.Len() != 0 {
		t.Errorf("quiet output = %q, want none", quietOut.String())
	}
}
