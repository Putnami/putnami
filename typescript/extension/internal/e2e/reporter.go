package e2e

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// envReporter names a reporter Playwright adds to those of the config, which
// keep running: --reporter would replace them.
const envReporter = "PW_TEST_REPORTER"

// envEvents names the file the reporter appends its events to.
const envEvents = "PUTNAMI_E2E_EVENTS"

// followInterval is how often Follow reads the events the reporter appended.
const followInterval = 200 * time.Millisecond

//go:embed reporter.cjs
var reporterScript []byte

// Counts are the tests of one Playwright run. A flaky test, which passed on a
// retry, is one of the passed ones. A test the run never reached is skipped.
type Counts struct {
	Passed  int `json:"passed"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
	Flaky   int `json:"flaky"`
}

// Failure is one attempt of a test that failed.
type Failure struct {
	// Title is the project of the config, when it has a name, and the test's own path of titles.
	Title string `json:"title"`
	// File is the test's file and line, relative to the project.
	File     string `json:"file"`
	Attempt  int    `json:"attempt"`
	Attempts int    `json:"attempts"`
	// Error is the first line of the failure's message.
	Error string `json:"error"`
}

// String is the line that reports the failure while the suite runs.
func (f Failure) String() string {
	line := "failed"
	if f.Attempts > 1 {
		line += fmt.Sprintf(" (attempt %d of %d)", f.Attempt, f.Attempts)
	}
	line += ": " + f.File + " " + f.Title
	if f.Error != "" {
		line += ": " + f.Error
	}
	return line
}

// Event is one line the reporter wrote: an attempt of a test that ended, with
// the tests done and failed so far, or the counts of the whole run.
type Event struct {
	Done    int      `json:"done"`
	Total   int      `json:"total"`
	Failed  int      `json:"failed"`
	Failure *Failure `json:"failure"`
	Counts  *Counts  `json:"counts"`
}

// Reporter is the reporter that follows one run, in a scratch directory of
// its own. A file carries its events: the reporters of the config own the
// output, and no pipe beyond it reaches Playwright's program on Windows.
type Reporter struct{ dir string }

// NewReporter writes the reporter to a scratch directory, which Remove
// deletes.
func NewReporter() (*Reporter, error) {
	dir, err := os.MkdirTemp("", "putnami-e2e-")
	if err != nil {
		return nil, fmt.Errorf("follow the end-to-end tests: %w", err)
	}
	reporter := &Reporter{dir: dir}
	if err := os.WriteFile(reporter.script(), reporterScript, 0o600); err != nil {
		reporter.Remove()
		return nil, fmt.Errorf("follow the end-to-end tests: %w", err)
	}
	return reporter, nil
}

func (r *Reporter) script() string { return filepath.Join(r.dir, "reporter.cjs") }
func (r *Reporter) events() string { return filepath.Join(r.dir, "events.jsonl") }

// Env is what makes Playwright run the reporter.
func (r *Reporter) Env() []string {
	return []string{envReporter + "=" + r.script(), envEvents + "=" + r.events()}
}

// Follow hands each event to handle as the reporter writes it, in order, and
// once ended is closed, the ones left. It returns when it has read them all.
func (r *Reporter) Follow(ended <-chan struct{}, handle func(Event)) {
	var offset int64
	ticker := time.NewTicker(followInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ended:
			r.readFrom(offset, handle)
			return
		case <-ticker.C:
			offset = r.readFrom(offset, handle)
		}
	}
}

// readFrom hands the complete lines after offset to handle and returns the
// offset after the last one. No file, as when Playwright ended on a config
// that does not load, holds no event.
func (r *Reporter) readFrom(offset int64, handle func(Event)) int64 {
	file, err := os.Open(r.events())
	if err != nil {
		return offset
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.NewSectionReader(file, offset, 1<<62))
	if err != nil {
		return offset
	}
	for {
		line, rest, complete := bytes.Cut(data, []byte("\n"))
		if !complete {
			return offset
		}
		offset += int64(len(line)) + 1
		data = rest
		var event Event
		if json.Unmarshal(line, &event) == nil {
			handle(event)
		}
	}
}

// Remove deletes the scratch directory.
func (r *Reporter) Remove() { _ = os.RemoveAll(r.dir) }
