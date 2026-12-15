package deliverycli

import (
	"os"
	"testing"

	"go.putnami.dev/cloud/extension/internal/deliverycli/internal/remotecache"
)

// Unit tests choose their own cache source. An agent session exports its
// workspace machine token; a test that reads the cache with one sets it itself.
// A hosted runner exports the cache URL, mode and read-only overrides to its
// gate, and the cache status builds its config from them, so no test inherits
// those either. Its ingest URL marks a hosted launch, which changes the default
// session mode.
func TestMain(m *testing.M) {
	for _, name := range []string{
		remotecache.TokenEnv,
		remotecache.URLEnv,
		remotecache.ModeEnv,
		remotecache.ReadOnlyEnv,
		cloudTokenEnv,
		SessionReporterIngestURLEnv,
	} {
		_ = os.Unsetenv(name)
	}
	os.Exit(m.Run())
}
