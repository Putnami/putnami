package main

import (
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
)

// A serve the CLI's watch loop restarts runs no watcher of its own: the loop
// already restarts it after every change, so a second watcher would restart it
// twice. Outside the loop the watch flag decides as before.
func TestServeWatchesOnlyWhenTheWatchLoopDoesNotRestartIt(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "a-serve-the-watch-loop-restarts-runs-no-watcher", "the-serve-process-watches-only-outside-the-watch-loop")
	for _, tc := range []struct {
		watch, restartedByWatch, want bool
	}{
		{watch: true, restartedByWatch: false, want: true},
		{watch: true, restartedByWatch: true, want: false},
		{watch: false, restartedByWatch: false, want: false},
		{watch: false, restartedByWatch: true, want: false},
	} {
		if got := serveWatches(tc.watch, tc.restartedByWatch); got != tc.want {
			t.Errorf("serveWatches(watch=%v, restartedByWatch=%v) = %v, want %v", tc.watch, tc.restartedByWatch, got, tc.want)
		}
	}

	t.Setenv(protocolcli.ServeRestartsEnv, protocolcli.ServeRestartsWatch)
	if serveWatches(true, protocolcli.ServeRestartedByWatch()) {
		t.Errorf("with %s=%s the served process still watches its files", protocolcli.ServeRestartsEnv, protocolcli.ServeRestartsWatch)
	}
}
