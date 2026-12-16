package extensions

import (
	"errors"
	"testing"

	"go.putnami.dev/tooling/cli/internal/commands/sharedtest"
)

// What a structured command records after its result runs only once the
// result carrying its warnings is written: a failed command writes none.
func TestWithActionRecords_RunsAfterResultOnlyOnceWritten(t *testing.T) {
	for _, tc := range []struct {
		name    string
		format  string
		fail    bool
		wantRan bool
	}{
		{"structured success", "json", false, true},
		{"structured failure", "json", true, false},
		{"human", "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ran := false
			_, _ = sharedtest.CaptureStdout(t, func() error {
				return WithActionRecords(tc.format, "extensions install", func(records *ActionRecords) error {
					records.warn("extensions.platform_unpublished", "darwin/amd64")
					records.afterResult(func() { ran = true })
					if tc.fail {
						return errors.New("a later step failed")
					}
					return nil
				})
			})
			if ran != tc.wantRan {
				t.Errorf("after-result step ran = %v, want %v", ran, tc.wantRan)
			}
		})
	}
}
