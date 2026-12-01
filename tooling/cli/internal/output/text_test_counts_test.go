package output

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/protocol/features/spectest"
)

// testResult is a passing test step's result: four of five tests passed and
// one was skipped, with the summary its task gave when there is one.
func testResult(t *testing.T, reuse jobs.ReuseKind, summary string) *jobs.JobResult {
	t.Helper()
	result := &jobs.JobResult{Status: "success", Reuse: reuse}
	if err := json.Unmarshal([]byte(`{"testSummary":{"total":5,"passed":4,"failed":0,"skipped":1}}`), &result.Data); err != nil {
		t.Fatal(err)
	}
	if summary != "" {
		event := jobs.RawJobEvent{Type: jobs.EventTypeSummary}
		raw, _ := json.Marshal(struct {
			Message string `json:"message"`
		}{summary})
		if err := json.Unmarshal(raw, &event.Data); err != nil {
			t.Fatal(err)
		}
		result.Events = append(result.Events, event)
	}
	return result
}

// A passing test step prints its counts on its line, in single-job and
// multi-job runs and on a cache hit: before, only a failure printed them, and
// an agent ran the tests again with --output=jsonl to read them.
func TestTextRendererPrintsTheCountsOfAPassingTest(t *testing.T) {
	spectest.Proves(t, "cli/diagnostics-results", "a-passing-test-prints-its-counts", "the-text-output-prints-the-test-counts-of-a-passing-run")

	t.Run("single job, the task's summary", func(t *testing.T) {
		var out, errOut bytes.Buffer
		r := NewTextRenderer(&out, &errOut, TextRendererConfig{})
		job := makeLiveTestJob("api", "test~test")
		r.Start([]*jobs.ScheduledJob{job})
		r.JobComplete(job, testResult(t, "", "4/5 passed, 1 skipped, database default (postgres)"))
		if got := errOut.String(); !strings.Contains(got, "api test~test done") ||
			!strings.Contains(got, "4/5 passed, 1 skipped, database default (postgres)") {
			t.Fatalf("output = %q, want the step line with its summary", got)
		}
	})

	t.Run("multi job, the counts the result carries", func(t *testing.T) {
		var out, errOut bytes.Buffer
		r := NewTextRenderer(&out, &errOut, TextRendererConfig{})
		job := makeLiveTestJob("api", "test~test")
		r.Start([]*jobs.ScheduledJob{job, makeLiveTestJob("api", "test~generate")})
		r.JobComplete(job, testResult(t, "", ""))
		if got := errOut.String(); !strings.Contains(got, "4/5 passed, 1 skipped") {
			t.Fatalf("output = %q, want the counts of the result", got)
		}
	})

	t.Run("a cache hit", func(t *testing.T) {
		var out, errOut bytes.Buffer
		r := NewTextRenderer(&out, &errOut, TextRendererConfig{})
		job := makeLiveTestJob("api", "test~test")
		r.Start([]*jobs.ScheduledJob{job, makeLiveTestJob("api", "test~generate")})
		r.JobComplete(job, testResult(t, jobs.ReuseLocalCache, ""))
		if got := errOut.String(); !strings.Contains(got, "api test~test cached  4/5 passed, 1 skipped") {
			t.Fatalf("output = %q, want the cached line with its counts", got)
		}
	})

	t.Run("debug prints the summary once, and the counts of a step without one", func(t *testing.T) {
		var out, errOut bytes.Buffer
		r := NewTextRenderer(&out, &errOut, TextRendererConfig{Debug: true})
		job := makeLiveTestJob("api", "test~test")
		r.Start([]*jobs.ScheduledJob{job})
		r.JobComplete(job, testResult(t, "", "4/5 passed, 1 skipped, database default (postgres)"))
		if got := strings.Count(errOut.String(), "4/5 passed"); got != 1 {
			t.Fatalf("debug output = %q, want the summary once", errOut.String())
		}
		errOut.Reset()
		r.JobComplete(job, testResult(t, "", ""))
		if !strings.Contains(errOut.String(), "4/5 passed, 1 skipped") {
			t.Fatalf("debug output = %q, want the counts of the result", errOut.String())
		}
	})

	t.Run("a step without test counts prints as before", func(t *testing.T) {
		var out, errOut bytes.Buffer
		r := NewTextRenderer(&out, &errOut, TextRendererConfig{})
		job := makeLiveTestJob("api", "build~transpile")
		r.Start([]*jobs.ScheduledJob{job})
		r.JobComplete(job, &jobs.JobResult{Status: "success"})
		if got := strings.TrimSpace(errOut.String()); got != "" {
			t.Fatalf("output = %q, want nothing for a passing single job without counts", got)
		}
	})
}
