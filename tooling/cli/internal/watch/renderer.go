package watch

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/tooling/cli/internal/iox"
)

// watchRenderer wraps a base renderer with watch-specific behavior:
// terminal clearing between iterations and displaying changed files.
type watchRenderer struct {
	base      jobs.Renderer
	out       io.Writer
	serveMode bool
	mu        sync.Mutex
	// ready is the typed serve-readiness adapter (serve_ready.go). It is wired
	// here because JobEvent is the only place the serve job's event stream passes
	// through; what counts as readiness lives in exactly one file.
	ready serveReadySignal
}

// newWatchRenderer creates a watch-aware renderer that delegates to the
// given base renderer for actual job output.
func newWatchRenderer(base jobs.Renderer, out io.Writer, serveMode bool) *watchRenderer {
	return &watchRenderer{
		base:      base,
		out:       out,
		serveMode: serveMode,
	}
}

// IterationStart is called at the beginning of each watch iteration.
// It clears the terminal (unless in serve mode) and prints changed files.
func (r *watchRenderer) IterationStart(iteration int, changedFiles []string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if iteration > 0 && !r.serveMode {
		// Clear terminal for non-serve modes
		iox.Fprint(r.out, "\033[2J\033[H")
	}

	if iteration == 0 {
		iox.Fprintf(r.out, "\n  [watch] starting...\n")
	} else {
		iox.Fprintf(r.out, "\n  [watch] change detected — re-running\n")
		if len(changedFiles) > 0 {
			maxFiles := 5
			shown := changedFiles
			if len(shown) > maxFiles {
				shown = shown[:maxFiles]
			}
			for _, f := range shown {
				iox.Fprintf(r.out, "    %s\n", f)
			}
			if len(changedFiles) > maxFiles {
				iox.Fprintf(r.out, "    ... and %d more\n", len(changedFiles)-maxFiles)
			}
		}
	}
	iox.Fprintln(r.out)
}

// IterationEnd is called after each watch iteration completes.
func (r *watchRenderer) IterationEnd(iteration int, success bool, duration time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if success {
		iox.Fprintf(r.out, "\n  [watch] done in %s — waiting for changes...\n", formatDuration(duration))
	} else {
		iox.Fprintf(r.out, "\n  [watch] failed in %s — waiting for changes...\n", formatDuration(duration))
	}
}

// IterationInterrupted reports an iteration a signal cut short. It is neither
// "done" nor "failed": the jobs were killed before they could be either, and
// the session is stopping rather than waiting for the next change.
func (r *watchRenderer) IterationInterrupted(duration time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()

	iox.Fprintf(r.out, "\n  [watch] interrupted after %s\n", formatDuration(duration))
}

// ServeRestarting is called when the server is about to restart. The line
// names the first changed path, relative to the workspace root, and how many
// more changed, so a reader sees which write restarted the server.
func (r *watchRenderer) ServeRestarting(changedFiles []string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if len(changedFiles) == 0 {
		iox.Fprintf(r.out, "\n  [watch] restarting server...\n")
		return
	}
	cause := filepath.ToSlash(changedFiles[0]) + " changed"
	if len(changedFiles) > 1 {
		cause += fmt.Sprintf(" (+%d more)", len(changedFiles)-1)
	}
	iox.Fprintf(r.out, "\n  [watch] restarting server: %s\n", cause)
}

// WaitingForDependencies is called when a start waits for the command that
// changes the workspace's dependencies.
func (r *watchRenderer) WaitingForDependencies() {
	r.mu.Lock()
	defer r.mu.Unlock()
	iox.Fprintf(r.out, "\n  [watch] waiting for the dependency install to end...\n")
}

// ServeRestarted is called once a restarted server reported readiness. Under
// serve-up (pagesReload), the member's address reloads each page a browser
// holds open on it, so the line says that open pages reload; otherwise
// nothing reloads them, so the line says to.
func (r *watchRenderer) ServeRestarted(pagesReload bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if pagesReload {
		iox.Fprintf(r.out, "\n  [watch] server restarted — open pages reload\n")
		return
	}
	iox.Fprintf(r.out, "\n  [watch] server restarted — reload any open page to see the change\n")
}

// Shutdown is called when watch mode exits.
func (r *watchRenderer) Shutdown() {
	r.mu.Lock()
	defer r.mu.Unlock()
	iox.Fprintf(r.out, "\n  [watch] stopped\n\n")
}

// AffectedProjects displays which projects will be re-run.
func (r *watchRenderer) AffectedProjects(projects []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(projects) > 0 {
		iox.Fprintf(r.out, "  [watch] affected: %s\n", strings.Join(projects, ", "))
	}
}

// ResetServeReadySignal creates a new readiness signal channel for the current
// serve iteration. The channel is closed on the iteration's first typed `ready`
// event from the serve job (serve_ready.go).
func (r *watchRenderer) ResetServeReadySignal() <-chan struct{} {
	return r.ready.reset()
}

// BoundPort is the port the current serve iteration's last typed `ready`
// claim announced (readyClaim), or 0 when none announced one. It is the
// listener a `--port 0` serve waits on between restarts.
func (r *watchRenderer) BoundPort() int {
	return r.ready.lastPort()
}

// --- Delegate to base renderer ---

func (r *watchRenderer) Start(planned []*jobs.ScheduledJob) {
	r.base.Start(planned)
}

func (r *watchRenderer) JobStart(job *jobs.ScheduledJob) {
	r.base.JobStart(job)
}

func (r *watchRenderer) JobEvent(job *jobs.ScheduledJob, event jobs.RawJobEvent) {
	if r.serveMode {
		r.ready.observe(event)
	}
	r.base.JobEvent(job, event)
}

// BatchJobEvent forwards the physical batch stream to a session-aware base.
func (r *watchRenderer) BatchJobEvent(job *jobs.ScheduledJob, event jobs.RawJobEvent) {
	if recorder, ok := r.base.(interface {
		BatchJobEvent(*jobs.ScheduledJob, jobs.RawJobEvent)
	}); ok {
		recorder.BatchJobEvent(job, event)
	}
}

// BatchMemberJobEvent preserves human member projection while allowing a
// machine base to suppress the duplicate through its optional capability.
func (r *watchRenderer) BatchMemberJobEvent(job *jobs.ScheduledJob, event jobs.RawJobEvent) {
	if renderer, ok := r.base.(interface {
		BatchMemberJobEvent(*jobs.ScheduledJob, jobs.RawJobEvent)
	}); ok {
		renderer.BatchMemberJobEvent(job, event)
		return
	}
	r.base.JobEvent(job, event)
}

func (r *watchRenderer) JobComplete(job *jobs.ScheduledJob, result *jobs.JobResult) {
	r.base.JobComplete(job, result)
}

func (r *watchRenderer) Finish(results map[string]*jobs.JobResult, outcome jobs.SessionOutcome) {
	r.base.Finish(results, outcome)
}

// SessionRecordingRenderer exposes the delegated renderer so the engine can
// attach a child session directly to a machine renderer without inserting a
// second recorder between watch and its live output.
func (r *watchRenderer) SessionRecordingRenderer() jobs.Renderer {
	return r.base
}

// RecordSessionEvent forwards scheduler/recovery audit signals when the base
// renderer records the complete v2 session stream.
func (r *watchRenderer) RecordSessionEvent(record jobs.SessionRecord) {
	if recorder, ok := r.base.(interface {
		RecordSessionEvent(jobs.SessionRecord)
	}); ok {
		recorder.RecordSessionEvent(record)
	}
}

// formatDuration formats a duration for display.
func formatDuration(d time.Duration) string {
	if d < time.Millisecond {
		return "<1ms"
	}
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return fmt.Sprintf("%.1fm", d.Minutes())
}
