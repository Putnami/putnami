package watch

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/depschange"
)

// recoverySession is a serve session over a temporary workspace whose starts
// run start, given their number from 1.
func recoverySession(t *testing.T, start func(ctx context.Context, n int32, sink jobs.Renderer) IterationResult) (session *Session, appSrc string, out *syncBuffer, starts *atomic.Int32) {
	t.Helper()
	root := t.TempDir()
	appSrc = filepath.Join(root, "packages", "app", "src")
	// RunWatch creates .putnami before it starts a session.
	for _, dir := range []string{appSrc, filepath.Join(root, ".putnami")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	out, starts = &syncBuffer{}, &atomic.Int32{}
	session, _ = newLoopTestSession(t, root, out, true)
	session.cfg.Workspace.Root = root
	session.portAvailable = func(int) bool { return true }
	session.cfg.RunIteration = func(ctx context.Context, _ []*workspacemodel.Project, sink jobs.Renderer) IterationResult {
		return start(ctx, starts.Add(1), sink)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- session.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(hangGuard):
			t.Error("the serve loop did not stop on cancel")
		}
	})
	return session, appSrc, out, starts
}

// serveUntilStopped reports a start ready and serves until the loop stops it.
func serveUntilStopped(ctx context.Context, sink jobs.Renderer) IterationResult {
	ready, _ := jobs.ParseRawEvent(`{"v":2,"type":"ready","data":{"target":"server","name":"app","endpoints":[{"scheme":"http","host":"localhost","port":4000}]}}`)
	sink.JobEvent(nil, ready)
	<-ctx.Done()
	return IterationResult{Aborted: true}
}

func eventually(t *testing.T, out *syncBuffer, what string, holds func() bool) {
	t.Helper()
	for deadline := time.Now().Add(hangGuard); !holds(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("never: %s\noutput:\n%s", what, out.String())
		}
	}
}

func writeSource(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
		t.Error(err)
	}
}

// The file a failing start would need lands before the loop watches again:
// the loop starts once more, with no other change.
func TestServeLoop_StartsAgainForAChangeMadeDuringAFailedStart(t *testing.T) {
	spectest.Proves(t, "cli/serve-watch-recovery", "a-failed-start-reads-what-changed-meanwhile", "a-change-made-during-a-failed-start-starts-again")
	var appSrc atomic.Value
	release := make(chan struct{})
	_, src, out, starts := recoverySession(t, func(ctx context.Context, n int32, sink jobs.Renderer) IterationResult {
		if n > 1 {
			return serveUntilStopped(ctx, sink)
		}
		<-release
		writeSource(t, appSrc.Load().(string), "fix.ts")
		return IterationResult{ExitCode: protocolcli.ExitFailure}
	})
	appSrc.Store(src)
	close(release)
	eventually(t, out, "the application serves after the failed start", func() bool {
		return starts.Load() == 2 && strings.Contains(out.String(), "server restarted")
	})
}

// A start that writes files and fails each time runs twice, then waits for a
// change of someone else.
func TestServeLoop_AFailingStartThatWritesFilesDoesNotLoop(t *testing.T) {
	spectest.Proves(t, "cli/serve-watch-recovery", "a-failed-start-reads-what-changed-meanwhile", "a-start-that-keeps-failing-waits-for-the-next-change")
	var appSrc atomic.Value
	release := make(chan struct{})
	_, src, out, starts := recoverySession(t, func(_ context.Context, n int32, _ jobs.Renderer) IterationResult {
		<-release
		writeSource(t, appSrc.Load().(string), "generated-"+strconv.Itoa(int(n))+".ts")
		return IterationResult{ExitCode: protocolcli.ExitFailure}
	})
	appSrc.Store(src)
	close(release)
	eventually(t, out, "the second start fails", func() bool {
		return strings.Count(out.String(), "failed in") == 2
	})
	// Longer than the quiet window after which a third start would have come.
	time.Sleep(3 * DefaultServeRecoveryQuietFor)
	if got := starts.Load(); got != 2 {
		t.Fatalf("starts = %d, want 2: the files a start writes must not loop it\noutput:\n%s", got, out.String())
	}
	writeSource(t, src, "edit.ts")
	eventually(t, out, "the next change starts again", func() bool { return starts.Load() > 2 })
}

// The manifest of a running deps add changes: the server keeps serving until
// the command ends, then restarts once.
func TestServeLoop_ARestartWaitsForTheRunningDependencyChange(t *testing.T) {
	spectest.Proves(t, "cli/serve-watch-recovery", "a-restart-waits-for-a-dependency-change", "a-restart-waits-for-the-running-dependency-change")
	session, src, out, starts := recoverySession(t, func(ctx context.Context, _ int32, sink jobs.Renderer) IterationResult {
		return serveUntilStopped(ctx, sink)
	})
	eventually(t, out, "the application serves", func() bool { return starts.Load() == 1 && session.watchRend.BoundPort() == 4000 })

	release := depschange.Hold(session.cfg.Workspace.Root)
	defer release()
	for attempt := 0; !strings.Contains(out.String(), "waiting for the dependency install"); attempt++ {
		if attempt > 400 {
			t.Fatalf("the restart never waited\noutput:\n%s", out.String())
		}
		writeSource(t, src, "package-"+string(rune('a'+attempt%26))+".json")
		time.Sleep(25 * time.Millisecond)
	}
	if strings.Contains(out.String(), "restarting server") || starts.Load() != 1 {
		t.Fatalf("the server stopped while the dependencies changed\noutput:\n%s", out.String())
	}
	release()
	eventually(t, out, "the server restarts once the command ended", func() bool {
		return starts.Load() == 2 && strings.Contains(out.String(), "server restarted")
	})
}
