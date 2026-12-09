package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	extensionproto "go.putnami.dev/protocol/extension"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/fixtureproc"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/workspace"
	"go.putnami.dev/tooling/cli/internal/workspace_state"
)

// TestASettlingRunRunsNoHook pins what makes a run's hooks refuse its
// settling: any command a hook phase lists, for the CLI or for one of the
// run's commands.
func TestASettlingRunRunsNoHook(t *testing.T) {
	cases := map[string]struct {
		hooks *wsproto.HooksConfig
		want  bool
	}{
		"no hooks":              {nil, false},
		"empty phases":          {&wsproto.HooksConfig{CLI: &wsproto.HookPhaseConfig{}, Commands: map[string]*wsproto.HookPhaseConfig{"build": nil}}, false},
		"a CLI before hook":     {&wsproto.HooksConfig{CLI: &wsproto.HookPhaseConfig{Before: []string{"echo"}}}, true},
		"a command after hook":  {&wsproto.HooksConfig{Commands: map[string]*wsproto.HookPhaseConfig{"test": {After: []string{"echo"}}}}, true},
		"another command's one": {&wsproto.HooksConfig{Commands: map[string]*wsproto.HookPhaseConfig{"deploy": {Before: []string{"echo"}}}}, false},
	}
	for name, c := range cases {
		if got := hooksConfigured(c.hooks, []string{"build", "test"}); got != c.want {
			t.Errorf("%s: hooksConfigured = %v, want %v", name, got, c.want)
		}
	}
}

// settlingMemory is a worker's memory whose runs are settling runs, and that
// records what each engine run reports of its shape.
type settlingMemory struct {
	fakeHeldRuns
	reports []bool
	refused []string
}

func (m *settlingMemory) Settling(string) bool { return true }

func (m *settlingMemory) Settleable(_ string, ok bool) { m.reports = append(m.reports, ok) }

// TestAWorkspaceLifecycleRunTellsTheWorkerNothingOfItsShape pins that the
// first-use install a job command runs, which a settling run never runs,
// neither allows nor refuses the settling of the request.
func TestAWorkspaceLifecycleRunTellsTheWorkerNothingOfItsShape(t *testing.T) {
	memory := &settlingMemory{}
	reportSettleable(memory, "/ws", &Request{WorkspaceLifecycle: true}, false)
	reportSettleable(memory, "/ws", &Request{}, true)
	reportSettleable(memory, "/ws", &Request{Hooks: &wsproto.HooksConfig{CLI: &wsproto.HookPhaseConfig{After: []string{"echo"}}}}, true)
	if len(memory.reports) != 2 || !memory.reports[0] || memory.reports[1] {
		t.Fatalf("reports %v, want the job run settleable and the hooked one not, and nothing of the install", memory.reports)
	}
}

func (m *settlingMemory) Refused(_, reason string) { m.refused = append(m.refused, reason) }

// settlingPlans is a worker's memory as the scheduler reads it whose runs are
// settling runs: it offers no record and keeps none.
type settlingPlans struct{}

func (settlingPlans) Take(string) any        { return nil }
func (settlingPlans) Keep(string, any, bool) {}
func (settlingPlans) Refused(string, string) {}
func (settlingPlans) Settling(string) bool   { return true }

// settleFixture is heldRunFixture whose task records each of its runs in the
// file it returns.
func settleFixture(t *testing.T) (string, Request, string) {
	t.Helper()
	root, req := heldRunFixture(t)
	record := filepath.Join(t.TempDir(), "runs")
	enabled := true
	manifest, err := json.Marshal(extensionproto.Manifest{
		Name: "@test/held", Version: "1.0.0", CLIContract: 11,
		Commands: map[string]extensionproto.CommandDefinition{
			"build": {ActivationFiles: []string{"src.txt"}, Run: []extensionproto.PipelineStep{{ID: "build", Task: "build"}}},
		},
		Tasks: map[string]extensionproto.TaskDefinition{
			"build": {
				Kind: "command", Command: fixtureproc.Write(t, filepath.Join(t.TempDir(), "build"), fixtureproc.Program{Record: record}),
				Reads:    []extensionproto.ResourceRef{{ID: extensionproto.ResourceIDSources}},
				Cache:    &extensionproto.TaskCachePolicy{Enabled: &enabled, Deterministic: true, NoOutput: true},
				Declares: &extensionproto.TaskDeclaration{},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "extension", "putnami.extension.json"), manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	workspace.InvalidateLoadCache(root)
	req.Config = wsproto.Load(root)
	return root, req, record
}

// settling makes the test's process a worker whose runs are settling runs,
// for the engine and the scheduler.
func settling(t *testing.T) *settlingMemory {
	t.Helper()
	memory := &settlingMemory{}
	serveHeldRuns(t, memory)
	scheduler.ServeHeldRuns(settlingPlans{})
	t.Cleanup(func() { scheduler.ServeHeldRuns(nil) })
	return memory
}

// TestASettlingEngineRunExecutesNothingAndRecordsNoSession pins a settling
// run through Engine.Run and the scheduler's wiring: with nothing in the
// store it fails without executing its task, and once a run stored the
// task's entry it serves it, executing nothing; neither records a session.
func TestASettlingEngineRunExecutesNothingAndRecordsNoSession(t *testing.T) {
	root, req, record := settleFixture(t)
	settling(t)
	sessions := workspace_state.NewSessionStore(root)
	if result, _ := New().Run(context.Background(), req, discardEvents{}); result.ExitCode == ExitSuccess {
		t.Fatal("a settling run on an empty store succeeded")
	}
	if runs := fixtureproc.Runs(t, record); len(runs) != 0 || sessions.LatestID() != "" {
		t.Fatalf("a settling run executed %d tasks, or recorded session %q", len(runs), sessions.LatestID())
	}

	ServeHeldRuns(nil)
	scheduler.ServeHeldRuns(nil)
	if result, err := New().Run(context.Background(), req, discardEvents{}); err != nil || result.ExitCode != ExitSuccess {
		t.Fatalf("a run: exit=%d err=%v", result.ExitCode, err)
	}
	latest := sessions.LatestID()
	if runs := fixtureproc.Runs(t, record); len(runs) != 1 || latest == "" {
		t.Fatalf("a run executed %d tasks and recorded session %q, want one and a session", len(runs), latest)
	}

	settling(t)
	if result, err := New().Run(context.Background(), req, discardEvents{}); err != nil || result.ExitCode != ExitSuccess {
		t.Fatalf("a settling run served from the store: exit=%d err=%v", result.ExitCode, err)
	}
	if runs := fixtureproc.Runs(t, record); len(runs) != 1 || sessions.LatestID() != latest {
		t.Fatalf("a settling run executed %d tasks in all, or recorded session %q", len(runs), sessions.LatestID())
	}
}

// TestASettlingEngineRunRunsNoHook pins that a settling run of a command with
// a before hook returns before the hook runs, and tells the worker why.
func TestASettlingEngineRunRunsNoHook(t *testing.T) {
	_, req, _ := settleFixture(t)
	memory := settling(t)
	marker := filepath.Join(t.TempDir(), "hooked")
	req.Hooks = &wsproto.HooksConfig{Commands: map[string]*wsproto.HookPhaseConfig{"build": {Before: []string{"touch " + marker}}}}
	if result, _ := New().Run(context.Background(), req, discardEvents{}); result.ExitCode == ExitSuccess {
		t.Fatal("a settling run with a hook succeeded")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the hook ran: %v", err)
	}
	if len(memory.refused) != 1 || memory.refused[0] != "the settling run would run a hook" {
		t.Fatalf("refusals %v, want the hook's", memory.refused)
	}
}
