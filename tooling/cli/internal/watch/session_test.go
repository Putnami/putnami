package watch

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	runtimeproto "go.putnami.dev/protocol/runtime"
	wsproto "go.putnami.dev/protocol/workspace"
)

func makeTestWorkspace() *workspacemodel.Workspace {
	projects := []*workspacemodel.Project{
		{ID: "/packages/app", Name: "app", Path: "packages/app", Dependencies: []string{"lib"}},
		{ID: "/packages/lib", Name: "lib", Path: "packages/lib"},
		{ID: "/packages/utils", Name: "utils", Path: "packages/utils"},
	}
	ws := workspacemodel.NewWorkspace("/workspace", nil, projects)
	ws.Name = "test-ws"
	return ws
}

// recordingRunner is a fake engine seam: it records the projects each iteration
// was asked to run and returns a scripted verdict.
type recordingRunner struct {
	mu      sync.Mutex
	calls   [][]string
	outcome IterationResult
}

func (r *recordingRunner) run(_ context.Context, projects []*workspacemodel.Project, _ jobs.Renderer) IterationResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	names := make([]string, len(projects))
	for i, p := range projects {
		names[i] = p.Name
	}
	r.calls = append(r.calls, names)
	return r.outcome
}

func (r *recordingRunner) snapshot() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([][]string, len(r.calls))
	copy(out, r.calls)
	return out
}

func newIterationSession(cfg SessionConfig) *Session {
	if cfg.Workspace == nil {
		cfg.Workspace = makeTestWorkspace()
	}
	if cfg.Renderer == nil {
		cfg.Renderer = &fakeRenderer{}
	}
	return &Session{
		cfg:       cfg,
		watchRend: newWatchRenderer(cfg.Renderer, &syncBuffer{}, cfg.ServeMode),
	}
}

// The loop replans over the SHARED change→project calculation
// (workspace.ProjectsForChangedFiles), not a private classifier: a changed file
// selects its project plus every transitive dependent.
func TestSessionAffectedProjects_UsesSharedImpactCalculation(t *testing.T) {
	s := newIterationSession(SessionConfig{})

	got := s.affectedProjects([]string{"packages/lib/src/index.ts"})

	names := make([]string, len(got))
	for i, p := range got {
		names[i] = p.Name
	}
	if len(names) != 2 || names[0] != "app" || names[1] != "lib" {
		t.Fatalf("affected = %v, want [app lib] (lib plus its dependent)", names)
	}
}

// The one rule the deleted classifier had that --impacted does not: a
// workspace-scoped task input (a lockfile, a root tsconfig) belongs to no project
// by path but re-runs every project. It reaches the shared calculation as
// SessionConfig.WorkspaceInputPatterns; dropping it silently stops watch from
// rebuilding on `bun install`.
func TestSessionAffectedProjects_WorkspaceInputPatternsStillAffectEveryProject(t *testing.T) {
	s := newIterationSession(SessionConfig{
		WorkspaceInputPatterns: []string{"bun.lock", "tsconfig.base.json"},
	})

	if got := s.affectedProjects([]string{"bun.lock"}); len(got) != 3 {
		t.Fatalf("lockfile change affected %d projects, want all 3", len(got))
	}

	bare := newIterationSession(SessionConfig{})
	if got := bare.affectedProjects([]string{"bun.lock"}); len(got) != 0 {
		t.Fatalf("without patterns a lockfile affected %d projects, want 0", len(got))
	}
}

// A watch session whose engine seam is unwired would report a clean iteration
// forever while never rebuilding anything.
func TestRunIterationForProjects_NilRunnerFailsLoudly(t *testing.T) {
	s := newIterationSession(SessionConfig{})

	code := s.runIterationForProjects(context.Background(), s.cfg.Workspace.Projects, nil)

	if code != protocolcli.ExitFailure {
		t.Fatalf("nil runner exit = %d, want %d (ExitFailure)", code, protocolcli.ExitFailure)
	}
}

// Iteration exit codes are the protocol/cli taxonomy. A failed iteration used
// to return a raw 2, which is ExitUsage — "you used the CLI wrong" — for a
// build that merely failed.
func TestRunIterationForProjects_ExitCodes(t *testing.T) {
	tests := []struct {
		name    string
		outcome IterationResult
		want    int
		chrome  string
	}{
		{"success", IterationResult{ExitCode: protocolcli.ExitSuccess}, protocolcli.ExitSuccess, "done"},
		{"failure", IterationResult{ExitCode: protocolcli.ExitFailure}, protocolcli.ExitFailure, "failed"},
		{
			"aborted keeps the session code for the caller",
			IterationResult{ExitCode: protocolcli.ExitSignal, Aborted: true},
			protocolcli.ExitSuccess,
			"interrupted",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runner := &recordingRunner{outcome: tc.outcome}
			out := &syncBuffer{}
			s := newIterationSession(SessionConfig{RunIteration: runner.run})
			s.watchRend = newWatchRenderer(&fakeRenderer{}, out, false)

			code := s.runIterationForProjects(context.Background(), s.cfg.Workspace.Projects, nil)

			if code != tc.want {
				t.Fatalf("exit = %d, want %d", code, tc.want)
			}
			if code == protocolcli.ExitUsage {
				t.Fatalf("an iteration must never return ExitUsage (%d)", protocolcli.ExitUsage)
			}
			if !strings.Contains(out.String(), tc.chrome) {
				t.Fatalf("watch chrome = %q, want it to mention %q", out.String(), tc.chrome)
			}
		})
	}
}

// steppedClock is a quietClock the test advances by hand: each wait the code
// arms is handed to the test on armed, and fires only when the test fires it.
// Time moves only when the test moves it, so a loaded machine cannot change
// what the wait observes.
type steppedClock struct {
	mu    sync.Mutex
	now   time.Time
	armed chan steppedWait
}

type steppedWait struct {
	d    time.Duration
	fire chan time.Time
}

func newSteppedClock() *steppedClock {
	return &steppedClock{now: time.Unix(1_700_000_000, 0), armed: make(chan steppedWait)}
}

func (c *steppedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *steppedClock) After(d time.Duration) <-chan time.Time {
	fire := make(chan time.Time, 1)
	c.armed <- steppedWait{d: d, fire: fire}
	return fire
}

func (c *steppedClock) advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	return c.now
}

func (c *steppedClock) quietClock() quietClock {
	return quietClock{now: c.Now, after: c.After}
}

// hangGuard bounds how long a test waits on the code under test before it
// reports a hang. It never decides a pass: the stepped clock does.
const hangGuard = 10 * time.Second

func newQuietSession(t *testing.T, clock *steppedClock) *Session {
	t.Helper()
	w := NewWatcher(watcherConfig{
		Roots:        []string{t.TempDir()},
		PollInterval: 5 * time.Millisecond,
	})
	if err := w.TakeSnapshot(); err != nil {
		t.Fatalf("TakeSnapshot: %v", err)
	}
	return &Session{watcher: w, quietClock: clock.quietClock()}
}

// The wait between polls returns on cancel: the clock never moves, so neither
// the quiet window nor maxWait can end it.
func TestWaitForWorkspaceQuiet_ReturnsOnContextCancel(t *testing.T) {
	clock := newSteppedClock()
	s := newQuietSession(t, clock)
	start := clock.Now()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		s.waitForWorkspaceQuiet(ctx, 300*time.Millisecond, 2*time.Second)
		close(done)
	}()

	select {
	case <-clock.armed:
	case <-done:
		t.Fatal("wait returned before it waited between polls")
	case <-time.After(hangGuard):
		t.Fatal("wait never waited between polls")
	}
	cancel()

	select {
	case <-done:
	case <-time.After(hangGuard):
		t.Fatal("wait did not return on cancel")
	}
	if elapsed := clock.Now().Sub(start); elapsed != 0 {
		t.Fatalf("clock moved by %s, want the return to come from the cancel alone", elapsed)
	}
}

// The wait returns at the first poll that finds the workspace quiet for
// quietFor, well before maxWait.
func TestWaitForWorkspaceQuiet_ReturnsAfterQuietPeriod(t *testing.T) {
	const quietFor, poll = 30 * time.Millisecond, 5 * time.Millisecond
	clock := newSteppedClock()
	s := newQuietSession(t, clock)
	start := clock.Now()

	done := make(chan struct{})
	go func() {
		s.waitForWorkspaceQuiet(context.Background(), quietFor, 500*time.Millisecond)
		close(done)
	}()

	for waiting := true; waiting; {
		select {
		case w := <-clock.armed:
			if w.d != poll {
				t.Fatalf("wait armed %s, want the poll interval %s", w.d, poll)
			}
			w.fire <- clock.advance(w.d)
		case <-done:
			waiting = false
		case <-time.After(hangGuard):
			t.Fatal("wait never returned")
		}
	}

	if elapsed := clock.Now().Sub(start); elapsed != quietFor {
		t.Fatalf("wait returned after %s, want exactly the quiet window %s", elapsed, quietFor)
	}
}

// A serve on port 0 learns its real port from the ready event, so the release
// wait between restarts must wait on the port the previous iteration's ready
// claim announced, read from the stream the renderer saw, instead of parsing 0
// into the default port 3000, which may belong to an unrelated process and
// would stall every restart for the whole release deadline. A pinned port never
// consults the claim.
func TestWaitForServePortRelease_EphemeralPortWaitsOnTheAnnouncedPort(t *testing.T) {
	spectest.Proves(t, "cli/supervised-serve-run", "an-ephemeral-port-waits-on-the-announced-port", "the-release-wait-reads-the-announced-port")
	claim := func(port int) jobs.RawJobEvent {
		return readyEventFor(t, runtimeproto.ReadyData{
			Target: runtimeproto.ReadyTargetServer,
			Endpoints: []runtimeproto.ReadyEndpoint{
				{Scheme: runtimeproto.ReadySchemeGRPC, Host: "127.0.0.1", Port: port + 1},
				{Scheme: runtimeproto.ReadySchemeHTTP, Host: "127.0.0.1", Port: port},
			},
		})
	}

	s := newIterationSession(SessionConfig{ServeMode: true, CommandParams: map[string]any{"port": 0}})
	s.watchRend.ResetServeReadySignal()
	if port, ok := s.servePortToRelease(); ok {
		t.Fatalf("port to release = %d before any claim, want none: port 0 names no listener", port)
	}
	s.waitForServePortRelease(context.Background())

	s.watchRend.JobEvent(nil, claim(43120))
	if port, ok := s.servePortToRelease(); !ok || port != 43120 {
		t.Fatalf("port to release = %d, %v, want the announced http port 43120", port, ok)
	}
	// A later claim of the same iteration wins; a workload claim, which names no
	// endpoint, says nothing about where the workload listens.
	s.watchRend.JobEvent(nil, claim(43130))
	s.watchRend.JobEvent(nil, readyEventFor(t, runtimeproto.ReadyData{Target: runtimeproto.ReadyTargetWorkload}))
	if port, _ := s.servePortToRelease(); port != 43130 {
		t.Fatalf("port to release = %d, want the last announced port 43130", port)
	}
	// A new iteration forgets the previous one's port.
	s.watchRend.ResetServeReadySignal()
	if port, ok := s.servePortToRelease(); ok {
		t.Fatalf("port to release = %d after a reset, want none", port)
	}

	for _, pinned := range []any{4310, "4310"} {
		p := newIterationSession(SessionConfig{ServeMode: true, CommandParams: map[string]any{"port": pinned}})
		p.watchRend.ResetServeReadySignal()
		p.watchRend.JobEvent(nil, claim(43120))
		if port, ok := p.servePortToRelease(); !ok || port != 4310 {
			t.Errorf("pinned %#v: port to release = %d, %v, want the pinned 4310", pinned, port, ok)
		}
	}
	if port, ok := newIterationSession(SessionConfig{ServeMode: true}).servePortToRelease(); !ok || port != defaultServePort {
		t.Errorf("no port param: port to release = %d, %v, want defaultServePort", port, ok)
	}
}

func TestIsEphemeralPort(t *testing.T) {
	for _, raw := range []any{0, int64(0), float64(0), "0", " 0 "} {
		if !isEphemeralPort(raw) {
			t.Errorf("isEphemeralPort(%#v) = false", raw)
		}
	}
	for _, raw := range []any{3000, "3000", "", nil, true} {
		if isEphemeralPort(raw) {
			t.Errorf("isEphemeralPort(%#v) = true", raw)
		}
	}
}

func TestParsePortValue(t *testing.T) {
	tests := []struct {
		name     string
		raw      any
		fallback int
		want     int
	}{
		{name: "string", raw: "8081", fallback: 3000, want: 8081},
		{name: "int", raw: 8082, fallback: 3000, want: 8082},
		{name: "int64", raw: int64(8083), fallback: 3000, want: 8083},
		{name: "float64", raw: float64(8084), fallback: 3000, want: 8084},
		{name: "invalid", raw: true, fallback: 3000, want: 3000},
	}

	for _, tt := range tests {
		got := parsePortValue(tt.raw, tt.fallback)
		if got != tt.want {
			t.Fatalf("%s: got %d, want %d", tt.name, got, tt.want)
		}
	}
}

// A web application whose pages live outside its directory, such as the
// repository's src/app, declares them as filePatterns of the TypeScript
// extension; an edit there rebuilds the application, which owns no file of
// that folder.
func TestSessionAffectedProjects_ADeclaredFolderOutsideTheProjectRebuildsIt(t *testing.T) {
	ws := makeTestWorkspace()
	var config wsproto.ProjectConfig
	if err := json.Unmarshal([]byte(`{"options":{"@putnami/typescript":{"filePatterns":["../../src/app/**"]}}}`), &config); err != nil {
		t.Fatal(err)
	}
	ws.ProjectByName("app").Config = &config
	s := newIterationSession(SessionConfig{Workspace: ws})

	got := s.affectedProjects([]string{"src/app/blog/page.tsx"})
	if len(got) != 1 || got[0].Name != "app" {
		names := make([]string, len(got))
		for i, p := range got {
			names[i] = p.Name
		}
		t.Fatalf("an edit under the declared folder affected %v, want [app]", names)
	}

	bare := newIterationSession(SessionConfig{})
	if got := bare.affectedProjects([]string{"src/app/blog/page.tsx"}); len(got) != 0 {
		t.Fatalf("without the declaration the edit affected %d projects, want 0", len(got))
	}
}
