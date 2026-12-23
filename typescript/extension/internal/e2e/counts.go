package e2e

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// envReporter names a reporter Playwright adds to those of the config, which
// keep running: --reporter would replace them.
const envReporter = "PW_TEST_REPORTER"

// envCounts names the file the counts reporter writes.
const envCounts = "PUTNAMI_E2E_COUNTS"

//go:embed reporter.cjs
var countsReporter []byte

// Counts are the tests of one Playwright run. A flaky test, which passed on a
// retry, is one of the passed ones. A test the run never reached is skipped.
type Counts struct {
	Passed  int `json:"passed"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
	Flaky   int `json:"flaky"`
}

// CountsReporter is the reporter that counts one run, in a scratch directory
// of its own.
type CountsReporter struct{ dir string }

// NewCountsReporter writes the reporter to a scratch directory, which Remove
// deletes.
func NewCountsReporter() (*CountsReporter, error) {
	dir, err := os.MkdirTemp("", "putnami-e2e-")
	if err != nil {
		return nil, fmt.Errorf("count the end-to-end tests: %w", err)
	}
	reporter := &CountsReporter{dir: dir}
	if err := os.WriteFile(reporter.script(), countsReporter, 0o600); err != nil {
		reporter.Remove()
		return nil, fmt.Errorf("count the end-to-end tests: %w", err)
	}
	return reporter, nil
}

func (r *CountsReporter) script() string { return filepath.Join(r.dir, "reporter.cjs") }
func (r *CountsReporter) counts() string { return filepath.Join(r.dir, "counts.json") }

// Env is what makes Playwright run the reporter.
func (r *CountsReporter) Env() []string {
	return []string{envReporter + "=" + r.script(), envCounts + "=" + r.counts()}
}

// Read returns the counts of the run, or false when Playwright ended before
// it reported any, such as on a config that does not load.
func (r *CountsReporter) Read() (Counts, bool) {
	var counts Counts
	data, err := os.ReadFile(r.counts())
	if err != nil || json.Unmarshal(data, &counts) != nil {
		return Counts{}, false
	}
	return counts, true
}

// Remove deletes the scratch directory.
func (r *CountsReporter) Remove() { _ = os.RemoveAll(r.dir) }
