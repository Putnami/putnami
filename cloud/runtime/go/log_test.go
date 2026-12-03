package runtime

import (
	"bytes"
	"testing"

	"go.putnami.dev/logger"
	"go.putnami.dev/protocol/features/spectest"
)

// captureRuntimeLogs sends the runtime's records to buf as JSON lines for the
// duration of the test.
func captureRuntimeLogs(t *testing.T, buf *bytes.Buffer) {
	t.Helper()
	previous := runtimeLog
	captured := logger.New("cloud.runtime", logger.LevelDebug, logger.NewJSONSinkWriter(buf))
	runtimeLog = func() *logger.Logger { return captured }
	t.Cleanup(func() { runtimeLog = previous })
}

func TestRuntimeRecordsGoThroughTheDefaultLogger(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "runtime-logs", "runtime-records-go-through-the-default-logger")
	routed := logger.NewMemorySink()
	release := logger.RouteDefault(func() logger.Sink { return routed }, nil)
	defer release() //nolint:errcheck // test cleanup

	warnIfInsecureServerURL("http://config.example.com", "config-server")

	last := routed.Last()
	if last == nil || last.Logger != "cloud.runtime" {
		t.Fatalf("the runtime's warning did not reach the default logger's route: %+v", last)
	}
}
