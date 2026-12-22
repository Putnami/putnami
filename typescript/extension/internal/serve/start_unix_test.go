//go:build !windows

package serve

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/typescript/extension/internal/toolchain"
)

// A server started for a suite either listens, or the wait says why it did
// not: it exited first, or it never listened in time, and Stop then ends it.
func TestStartedServerWaitsForItsPortAndStops(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-end-to-end-suite", "the-suite-runs-against-the-served-project", "the-suite-reaches-the-served-project-and-its-failure-fails-the-step")
	bun, err := toolchain.ResolveBun()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name, source string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	start := func(entry string) *Server {
		t.Helper()
		port, err := FreePort()
		if err != nil {
			t.Fatal(err)
		}
		server, err := Start(bun, dir, entry, port, Params{}, os.Stderr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(server.Stop)
		return server
	}

	exits := start(write("exits.ts", "process.exit(3);\n"))
	if err := exits.WaitListening(30 * time.Second); err == nil || !strings.Contains(err.Error(), "exited before it listened") {
		t.Fatalf("an exiting server: %v", err)
	}

	idle := start(write("idle.ts", "setInterval(() => {}, 1000);\n"))
	if err := idle.WaitListening(500 * time.Millisecond); err == nil || !strings.Contains(err.Error(), "did not listen") {
		t.Fatalf("a server that never listens: %v", err)
	}
	stopped := make(chan struct{})
	go func() { idle.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("Stop did not end the server")
	}
	select {
	case <-idle.exited:
	default:
		t.Fatal("the server still runs after Stop")
	}

	serves := start(write("serves.ts", "Bun.serve({ port: Number(process.env.PORT), fetch: () => new Response(\"ok\") });\n"))
	if err := serves.WaitListening(30 * time.Second); err != nil {
		t.Fatalf("a serving server: %v", err)
	}
}
