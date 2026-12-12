//go:build linux || darwin

package machineproc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A run is held only when no task of it executed: a skip the task reported
// itself ran, and one the cache does not record, such as a skip marked
// host-unsupported, runs again on the next run, so the machine process may
// not answer that run from memory. A skip the scheduler decided without
// starting the task keeps the run holdable.
func TestASkipThatRanDisqualifiesTheRun(t *testing.T) {
	for name, tc := range map[string]struct {
		task string
		held bool
	}{
		"a skip the task reported":     {`{"identity": {"key": "/app:build~tidy-check"}, "status": "skipped", "reuse": "none", "executionId": "exec-1"}`, false},
		"a skip the scheduler decided": {`{"identity": {"key": "/app:test~test-env"}, "status": "skipped", "reuse": "none"}`, true},
		"a hit":                        {`{"identity": {"key": "/app:lint~docs"}, "status": "success", "reuse": "local-cache", "executionId": "exec-2"}`, true},
		"an execution":                 {`{"identity": {"key": "/app:lint~docs"}, "status": "success", "reuse": "none", "executionId": "exec-3"}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			started := time.Now().Add(-time.Minute)
			dir := filepath.Join(root, ".putnami", "sessions", "20261211-000000-aaaaaa")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "session.json"), []byte(`{"tasks": [`+tc.task+`]}`), 0o600); err != nil {
				t.Fatal(err)
			}
			why := sessionDisqualifies(root, started)
			if held := why == ""; held != tc.held {
				t.Fatalf("sessionDisqualifies = %q, held %t; want held %t", why, held, tc.held)
			}
			if !tc.held && !strings.Contains(why, "tasks executed") {
				t.Errorf("sessionDisqualifies = %q, want it to count the executed task", why)
			}
		})
	}
}
