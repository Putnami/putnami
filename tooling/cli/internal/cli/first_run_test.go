package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/protocol/telemetry/cliusage"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/abort"
	"go.putnami.dev/tooling/cli/internal/hometest"
	"go.putnami.dev/tooling/cli/internal/telemetry"
)

// armedTelemetryHome points the telemetry client at a temp home where
// telemetry is on, the notice was shown, and both first runs are armed. The
// run is attended, so it keeps its events in the local buffer.
func armedTelemetryHome(t *testing.T) {
	t.Helper()
	attendedTelemetryRun(t)
	home := hometest.Temp(t)
	cfg := `{"enabled":true,"noticeShownAt":"2026-01-01T00:00:00Z","firstRunsPending":["init","serve"]}`
	if err := os.WriteFile(filepath.Join(home, ".putnami-telemetry.json"), []byte(cfg), 0o600); err != nil {
		t.Fatalf("write telemetry config: %v", err)
	}
}

// interactiveStderr makes the run see a terminal on stderr.
func interactiveStderr(t *testing.T) {
	t.Helper()
	original := stderrIsTTY
	stderrIsTTY = func() bool { return true }
	t.Cleanup(func() { stderrIsTTY = original })
}

// firstRunOutcomes returns the "<command>:<success>" of each first-run:outcome
// event of the local buffer.
func firstRunOutcomes(t *testing.T) []string {
	t.Helper()
	events, err := telemetry.Show()
	if err != nil {
		t.Fatalf("show telemetry: %v", err)
	}
	var outcomes []string
	for _, event := range events {
		if event.Name != cliusage.EventFirstRunOutcome {
			continue
		}
		command, _ := event.Data[cliusage.AttrCommand].(string)
		success, _ := event.Data[cliusage.AttrSuccess].(bool)
		outcome := command + ":failure"
		if success {
			outcome = command + ":success"
		}
		outcomes = append(outcomes, outcome)
	}
	return outcomes
}

func runInit(t *testing.T, wsRoot string, args ...string) (string, error) {
	t.Helper()
	var err error
	stderr := captureStderr(t, func() {
		captureStdout(t, func() {
			err = cmdInit(&commandEnv{Ctx: context.Background(), WsRoot: wsRoot, Args: args})
		})
	})
	return stderr, err
}

func TestInitShowsTheNoticeAndReportsItsExit(t *testing.T) {
	spectest.Proves(t, "cli/first-use-path", "first-runs-are-reported", "init-shows-the-notice-and-reports-its-exit")
	interactiveStderr(t)

	t.Run("a first init that exits 0 reports a success", func(t *testing.T) {
		hometest.Temp(t)
		if err := telemetry.Enable(); err != nil {
			t.Fatalf("enable telemetry: %v", err)
		}
		// An init inside a workspace skips and exits 0.
		stderr, err := runInit(t, t.TempDir())
		if err != nil {
			t.Fatalf("init in a workspace: %v", err)
		}
		if !strings.Contains(stderr, telemetry.FirstRunNotice) {
			t.Fatalf("first interactive init did not show the notice: %q", stderr)
		}
		if got := strings.Join(firstRunOutcomes(t), ","); got != "init:success" {
			t.Fatalf("first-run outcomes = %q, want init:success", got)
		}

		stderr, err = runInit(t, t.TempDir(), "--from", "unknown-tool")
		if err == nil {
			t.Fatal("init --from unknown-tool succeeded")
		}
		if strings.Contains(stderr, telemetry.FirstRunNotice) {
			t.Fatalf("a second init showed the notice again: %q", stderr)
		}
		if got := strings.Join(firstRunOutcomes(t), ","); got != "init:success" {
			t.Fatalf("first-run outcomes after a second init = %q, want init:success only", got)
		}
	})

	t.Run("a first init that fails reports a failure", func(t *testing.T) {
		hometest.Temp(t)
		if err := telemetry.Enable(); err != nil {
			t.Fatalf("enable telemetry: %v", err)
		}
		stderr, err := runInit(t, t.TempDir(), "--from", "unknown-tool")
		if err == nil {
			t.Fatal("init --from unknown-tool succeeded")
		}
		if !strings.Contains(stderr, telemetry.FirstRunNotice) {
			t.Fatalf("first interactive init did not show the notice: %q", stderr)
		}
		if got := strings.Join(firstRunOutcomes(t), ","); got != "init:failure" {
			t.Fatalf("first-run outcomes = %q, want init:failure", got)
		}
	})
}

func TestServeSucceedsWhenAStepIsReady(t *testing.T) {
	spectest.Proves(t, "cli/first-use-path", "first-runs-are-reported", "a-serve-succeeds-when-a-step-is-ready")

	t.Run("a readiness claim reports a success, sends it, and the end reports nothing", func(t *testing.T) {
		armedTelemetryHome(t)
		drains := stubTelemetryDrain(t)
		parsed := parseArgs([]string{"serve"}, commandAliases{}, nil)
		if !reportsFirstServe(parsed) || !reportsFirstServeFailure(parsed) {
			t.Fatal("a serve run does not report the first serve")
		}
		tc := telemetry.NewClient()
		tc.PrepareRun()
		observer := newSessionObserver(tc, parsed.OriginalArgs, false, reportsFirstServe(parsed))
		observer.ServeReady(context.Background())
		select {
		case <-drains:
		case <-time.After(2 * time.Second):
			t.Fatal("the first serve's success did not start a drain")
		}
		observer.ServeReady(context.Background())
		select {
		case <-drains:
			t.Fatal("a readiness claim that reported nothing started a drain")
		case <-time.After(100 * time.Millisecond):
		}
		// The end of the run reports a failure only for a serve never ready.
		if tc.ReportFirstRun(telemetry.FirstRun{Command: telemetry.FirstRunServe, Success: false}) {
			t.Fatal("the end of a ready serve claimed the first serve")
		}

		if got := strings.Join(firstRunOutcomes(t), ","); got != "serve:success" {
			t.Fatalf("first-run outcomes = %q, want serve:success", got)
		}
	})

	t.Run("a serve that ends before a step is ready reports a failure", func(t *testing.T) {
		armedTelemetryHome(t)
		parsed := parseArgs([]string{"serve"}, commandAliases{}, nil)
		cfg := &wsproto.Config{Hooks: &wsproto.HooksConfig{
			CLI: &wsproto.HookPhaseConfig{Before: []string{"false"}},
		}}
		captureStderr(t, func() {
			if code := (&App{}).runTerminalSession(context.Background(), cfg, parsed, t.TempDir(), nil, nil); code != ExitError {
				t.Fatalf("serve exit code = %d, want %d", code, ExitError)
			}
		})
		if got := strings.Join(firstRunOutcomes(t), ","); got != "serve:failure" {
			t.Fatalf("first-run outcomes = %q, want serve:failure", got)
		}
	})

	t.Run("a supervised member reports only its readiness", func(t *testing.T) {
		spectest.Proves(t, "cli/first-use-path", "first-runs-are-reported", "a-supervised-member-reports-only-its-readiness")
		parsed := parseArgs([]string{"serve", "--serve-env", "-", "--output", "jsonl"}, commandAliases{}, nil)
		if !reportsFirstServe(parsed) || reportsFirstServeFailure(parsed) {
			t.Fatal("a supervised member run must report its readiness and not its failure")
		}

		armedTelemetryHome(t)
		pipeStdin(t, "{}")
		// The member run records that a supervisor runs it.
		t.Cleanup(abort.Reset)
		cfg := &wsproto.Config{Hooks: &wsproto.HooksConfig{
			CLI: &wsproto.HookPhaseConfig{Before: []string{"false"}},
		}}
		captureStderr(t, func() {
			if code := (&App{}).runTerminalSession(context.Background(), cfg, parsed, t.TempDir(), nil, nil); code != ExitError {
				t.Fatalf("member exit code = %d, want %d", code, ExitError)
			}
		})
		if got := firstRunOutcomes(t); len(got) != 0 {
			t.Fatalf("first-run outcomes of a member that ended before ready = %v, want none", got)
		}

		armedTelemetryHome(t)
		drains := stubTelemetryDrain(t)
		tc := telemetry.NewClient()
		tc.PrepareRun()
		newSessionObserver(tc, parsed.OriginalArgs, false, reportsFirstServe(parsed)).ServeReady(context.Background())
		// The drain goroutine reads the stub, so the stub stays until it ran.
		select {
		case <-drains:
		case <-time.After(2 * time.Second):
			t.Fatal("a ready member's success did not start a drain")
		}
		if got := strings.Join(firstRunOutcomes(t), ","); got != "serve:success" {
			t.Fatalf("first-run outcomes of a ready member = %q, want serve:success", got)
		}
	})

	t.Run("a run that is not a serve reports no serve", func(t *testing.T) {
		armedTelemetryHome(t)
		for _, args := range [][]string{{"run"}, {"serve", "--dry-run"}, {"serve", "--plan"}} {
			parsed := parseArgs(args, commandAliases{}, nil)
			if reportsFirstServe(parsed) {
				t.Fatalf("%v reports the first serve", args)
			}
			tc := telemetry.NewClient()
			tc.PrepareRun()
			newSessionObserver(tc, parsed.OriginalArgs, false, reportsFirstServe(parsed)).ServeReady(context.Background())
		}
		if got := firstRunOutcomes(t); len(got) != 0 {
			t.Fatalf("first-run outcomes = %v, want none", got)
		}
	})
}

// stubTelemetryDrain replaces the background drain for the test, and returns
// the channel that receives one value per started drain.
func stubTelemetryDrain(t *testing.T) <-chan struct{} {
	t.Helper()
	original := drainTelemetry
	t.Cleanup(func() { drainTelemetry = original })
	drains := make(chan struct{}, 4)
	drainTelemetry = func(context.Context) { drains <- struct{}{} }
	return drains
}

// pipeStdin makes the process's stdin a pipe that holds content.
func pipeStdin(t *testing.T, content string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe stdin: %v", err)
	}
	if _, err := w.WriteString(content); err != nil {
		t.Fatalf("write stdin: %v", err)
	}
	_ = w.Close()
	original := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = original
		_ = r.Close()
	})
}
