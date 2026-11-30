package documentset

import (
	"os"
	"testing"
)

// TestMain runs the tests of this project with usage telemetry off: they run
// whole CLI sessions in process, and none records, prints the notice, or sends.
// The endpoint refuses, so even a test whose configuration turns telemetry on
// reaches no receiver.
func TestMain(m *testing.M) {
	os.Setenv("DO_NOT_TRACK", "1")
	os.Setenv("PUTNAMI_TELEMETRY_ENDPOINT", "http://127.0.0.1:1")
	os.Exit(m.Run())
}
