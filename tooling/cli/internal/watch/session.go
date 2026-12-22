package watch

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/cli/model/workspace"
	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/sdk/extension/gitread"
	"go.putnami.dev/tooling/cli/internal/iox"
)

// IterationResult is the verdict of ONE replanned run.
//
// It is deliberately tiny: the loop decides when to re-run, not what a run
// means. Everything richer — the plan, the canonical session, the job results —
// belongs to whoever implements RunIteration.
type IterationResult struct {
	// ExitCode is the run's exit code in the go.putnami.dev/protocol/cli
	// taxonomy. The adapter that produced it has already normalized it, so the
	// loop only ever compares it against protocolcli.ExitSuccess.
	ExitCode int
	// Aborted reports that the run was cut short — a signal, or the serve loop's
	// own restart cancel — before it could be either a success or a failure.
	Aborted bool
}

// RunIteration executes one watch iteration for the given projects, rendering
// through sink, and reports the verdict.
//
// It is the ENGINE SEAM. Watch is a trigger and replan policy: it decides
// WHEN to run and over WHICH projects, and the engine owns
// what a run is — workspace and extension resolution, planning, contract
// validation, the missing-extension guards, cache setup, scheduling, the session
// file and the exit code. internal/engine binds this to Engine.Run and cannot be
// imported from here: the engine already imports this package to enter the loop,
// so a direct call back would close an import cycle. The callback is the same
// inversion commands.LifecycleEnv.RunJob uses for `putnami install`.
type RunIteration func(ctx context.Context, projects []*workspace.Project, sink jobs.Renderer) IterationResult

// SessionConfig holds all configuration for a watch session.
type SessionConfig struct {
	// Workspace is the loaded workspace the change classification maps against.
	Workspace *workspace.Workspace
	// SelectedProjects are the projects the INITIAL iteration runs for. Later
	// iterations run for the projects the changed files map to.
	SelectedProjects []*workspace.Project
	// CommandParams are the run's job params. The loop reads exactly one of them,
	// "port", to wait for a serve port to be released between restarts. A port
	// of 0 waits on the port the last ready claim announced
	// (watchRenderer.BoundPort).
	CommandParams map[string]any
	// WorkspaceInputPatterns are the workspace-scoped task input patterns
	// (lockfiles, root compiler config) that make a change affect every project.
	// They are the one thing the shared change→project mapping needs that a git
	// diff does not carry; see workspace.ChangeImpactOptions.
	WorkspaceInputPatterns []string
	// Renderer is the run's base renderer, wrapped with the watch chrome.
	Renderer jobs.Renderer
	// RunIteration runs one iteration. A nil runner fails the session loudly
	// rather than turning watch into a silent no-op that never rebuilds.
	RunIteration RunIteration
	// ServeMode selects the serve loop (process lifecycle, readiness gating,
	// port-release waits) over the plain re-run loop. It is passed in rather than
	// re-derived from the commands: the engine already decided this fact when it
	// force-enabled watch for serve, and deriving it twice let the two disagree.
	ServeMode bool
	// PagesReload says that serve-up supervises the run: the member's address
	// reloads the pages a browser holds open on it after a restart, and the
	// restart line says so.
	PagesReload bool
}

// Session manages the watch loop: initial run, file watching,
// change classification, re-planning, and re-execution.
type Session struct {
	cfg       SessionConfig
	watcher   *Watcher
	watchRend *watchRenderer
	iteration int
	// restarting is set while the serve loop stops the running iteration to
	// start the next one: that iteration's end is the restart, which the loop
	// reports itself, not a verdict.
	restarting atomic.Bool
	// portAvailable answers whether a port can be bound, for the wait between
	// restarts; nil means isPortAvailable. A test whose fake server holds no
	// socket sets it, so that the wait never touches a port another process
	// may own.
	portAvailable func(port int) bool
	// quietClock is the time source of waitForWorkspaceQuiet; its zero value
	// reads the wall clock.
	quietClock quietClock
}

// NewSession creates a watch session.
func NewSession(cfg SessionConfig) *Session {
	ws := cfg.Workspace

	// Set up file watcher on all project directories + workspace root
	watchRoots := []string{ws.Root}

	watcher := NewWatcher(watcherConfig{
		Roots:    watchRoots,
		Debounce: defaultDebounce,
		Ignored:  gitIgnored(ws.Root),

		OutputDirIgnored: gitIgnoredDir(ws.Root),
		DirTracked:       gitTrackedDir(ws.Root),
	})

	watchRend := newWatchRenderer(cfg.Renderer, os.Stderr, cfg.ServeMode)

	return &Session{
		cfg:       cfg,
		watcher:   watcher,
		watchRend: watchRend,
	}
}

// gitIgnored answers the watcher's Ignored question with `git check-ignore`
// run in root: a log in `.context/` or `log/`, a browser snapshot in
// `.playwright-mcp/`. A dotenv or local secrets file still counts though Git
// ignores it: `.env`, `conf/.env.local.yaml` and `conf/.secrets.local.yaml` are
// ignored because they hold local values, and a runtime or a config-merge task
// reads them. A tracked path is never reported.
// When Git cannot answer (no repository, no git binary), nothing is ignored and
// every change counts, as it did before.
func gitIgnored(root string) func(paths []string) map[string]bool {
	return func(paths []string) map[string]bool {
		queries := make([]string, 0, len(paths))
		for _, path := range paths {
			if !readsLocalValues(filepath.Base(path)) {
				queries = append(queries, filepath.ToSlash(path))
			}
		}
		answer, err := ignoredPaths(context.Background(), root, queries)
		if err != nil || len(answer) == 0 {
			return nil
		}
		ignored := make(map[string]bool, len(answer))
		for _, path := range paths {
			if answer[filepath.ToSlash(path)] {
				ignored[path] = true
			}
		}
		return ignored
	}
}

// readsLocalValues reports whether name is a file Git ignores for its local
// values while a runtime or a config-merge task reads it: a dotenv file, or a
// local secrets file such as .secrets.local.yaml.
func readsLocalValues(name string) bool {
	return strings.HasPrefix(name, ".env") || strings.HasPrefix(name, ".secrets.")
}

// gitIgnoredDir answers the watcher's OutputDirIgnored question with `git
// check-ignore` run in root: a dist directory Git ignores holds build output,
// while a build directory Git tracks, such as a Go internal/build package,
// holds sources. When Git cannot answer, the answer is unknown and the
// watcher skips the directory, as it did before.
func gitIgnoredDir(root string) func(path string) (bool, bool) {
	return func(path string) (bool, bool) {
		rel := filepath.ToSlash(path)
		answer, err := ignoredPaths(context.Background(), root, []string{rel})
		if err != nil {
			return false, false
		}
		return answer[rel], true
	}
}

// gitTrackedDir answers the watcher's DirTracked question with `git ls-files`
// run in root: a coverage directory that holds a tracked Go package is a
// source, while the test-results a Playwright run writes is not tracked. When
// Git cannot answer, the answer is unknown and the watcher skips the
// directory.
func gitTrackedDir(root string) func(path string) (bool, bool) {
	return func(path string) (bool, bool) {
		output, err := gitread.Run(root, "-c", "core.fsmonitor=false", "ls-files", "-z", "--", filepath.ToSlash(path))
		if err != nil {
			return false, false
		}
		return output != "", true
	}
}

// Run starts the watch session. It blocks until the context is canceled
// (Ctrl+C). Returns the exit code.
func (s *Session) Run(ctx context.Context) int {
	// Take initial file system snapshot
	if err := s.watcher.TakeSnapshot(); err != nil {
		iox.Fprintf(os.Stderr, "putnami: watch: snapshot failed: %v\n", err)
		return protocolcli.ExitFailure
	}

	if s.cfg.ServeMode {
		return s.runServeLoop(ctx)
	}

	// Initial run (non-serve)
	s.watchRend.IterationStart(0, nil)
	s.runIteration(ctx, nil)

	return s.runJobLoop(ctx)
}

// RunWatch is the top-level entry point for --watch mode: it creates and runs a
// watch session. The engine calls it after planning the initial run, and every
// iteration goes back through Engine.Run via cfg.RunIteration.
func RunWatch(ctx context.Context, cfg SessionConfig) int {
	// Create output directory for watch
	outDir := filepath.Join(cfg.Workspace.Root, ".putnami", "out")
	_ = os.MkdirAll(outDir, 0o755)

	return NewSession(cfg).Run(ctx)
}
