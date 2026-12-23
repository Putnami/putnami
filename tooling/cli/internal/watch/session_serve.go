package watch

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.putnami.dev/tooling/cli/internal/depschange"
)

const (
	// DefaultServeRecoveryQuietFor is the quiet window required before we
	// re-arm watching after a failed serve iteration.
	DefaultServeRecoveryQuietFor = 300 * time.Millisecond
	// DefaultServeRecoveryMaxWait bounds how long we wait for the workspace
	// to settle after a failed serve iteration.
	DefaultServeRecoveryMaxWait = 5 * time.Second
	// DefaultServePortReleaseWait is how long we wait for the serve port to
	// become available before starting the next serve iteration.
	DefaultServePortReleaseWait = 2 * time.Second
	// DefaultServePortPollInterval is the poll cadence while waiting for port
	// release between serve restarts.
	DefaultServePortPollInterval = 50 * time.Millisecond
)

// runServeLoop runs the watch loop for serve mode with process lifecycle management.
// It starts the serve in a goroutine and watches for file changes concurrently.
// When changes are detected, it cancels the current iteration (sending SIGTERM
// to the serve process) and starts a new one.
func (s *Session) runServeLoop(ctx context.Context) int {
	type watchStream struct {
		changes <-chan []string
		stop    func()
	}

	closedChanges := func() <-chan []string {
		ch := make(chan []string)
		close(ch)
		return ch
	}

	newWatchStream := func(closeSignals ...<-chan struct{}) watchStream {
		watchDone := make(chan struct{})
		var once sync.Once
		stop := func() {
			once.Do(func() {
				close(watchDone)
			})
		}

		for _, sig := range closeSignals {
			if sig == nil {
				continue
			}
			go func(ch <-chan struct{}) {
				select {
				case <-ch:
					stop()
				case <-watchDone:
				}
			}(sig)
		}

		return watchStream{
			changes: s.watcher.Watch(watchDone),
			stop:    stop,
		}
	}

	// startIteration launches generate + serve in a goroutine and returns:
	// - a cancel function for the running iteration
	// - an iteration completion channel
	// - a watch stream that is armed only once serve reports readiness
	// It also reports whether serve reported readiness.
	startIteration := func(changedFiles []string) (context.CancelFunc, <-chan struct{}, watchStream, bool) {
		iterCtx, iterCancel := context.WithCancel(ctx)
		iterDone := make(chan struct{})
		serveReady := s.watchRend.ResetServeReadySignal()

		go func() {
			s.runIteration(iterCtx, changedFiles)
			close(iterDone)
		}()

		// In serve mode, only arm the watcher after the server is actually
		// listening. If iteration exits before that, return a closed stream
		// and let the main loop switch to passive waiting.
		select {
		case <-ctx.Done():
			return iterCancel, iterDone, watchStream{changes: closedChanges(), stop: func() {}}, false
		case <-iterDone:
			return iterCancel, iterDone, watchStream{changes: closedChanges(), stop: func() {}}, false
		case <-serveReady:
		}

		_ = s.watcher.TakeSnapshot()
		return iterCancel, iterDone, newWatchStream(ctx.Done(), iterDone), true
	}

	// Passive watch is used when serve is not running (failed/stopped) so we
	// wait for an explicit file change before attempting another restart. A
	// file that changed since the watch last looked, while the start failed or
	// the workspace settled, is such a change once: the fix it may hold would
	// otherwise be lost. A start that fails again waits, so the files a start
	// writes itself never loop it.
	missedTried := false
	startPassiveWatch := func() watchStream {
		missed := s.waitForWorkspaceQuiet(ctx, DefaultServeRecoveryQuietFor, DefaultServeRecoveryMaxWait)
		if missedTried || len(s.affectedProjects(missed)) == 0 {
			missedTried = false
			return newWatchStream(ctx.Done())
		}
		missedTried = true
		changes := make(chan []string, 1)
		changes <- missed
		return watchStream{changes: changes, stop: func() {}}
	}

	// An install, a deps add or an upgrade edits the manifests before it links
	// the packages: a start in between fails on what is not linked yet.
	waitForDependencies := func() {
		depschange.Wait(ctx, s.cfg.Workspace.Root, s.watchRend.WaitingForDependencies)
	}

	waitForDependencies()
	s.watchRend.IterationStart(0, nil)
	iterCancel, iterDone, watch, _ := startIteration(nil)

	for {
		select {
		case <-ctx.Done():
			watch.stop()
			iterCancel()
			<-iterDone
			s.watchRend.Shutdown()
			return 0

		case changedFiles, ok := <-watch.changes:
			if !ok {
				select {
				case <-ctx.Done():
					watch.stop()
					iterCancel()
					<-iterDone
					s.watchRend.Shutdown()
					return 0
				default:
					// Iteration ended (startup failure or server exit).
					// Don't spin-restart; wait for the next real file change.
					watch = startPassiveWatch()
					continue
				}
			}

			s.iteration++

			affectedProjects := s.affectedProjects(changedFiles)
			if len(affectedProjects) == 0 {
				continue
			}

			// The running server keeps serving meanwhile.
			waitForDependencies()
			if ctx.Err() != nil {
				continue
			}

			watch.stop()

			// Say why before the server's own stop lines: the reader sees the
			// change, then the stop, then the new start.
			s.watchRend.ServeRestarting(changedFiles)

			// Cancel current iteration (sends SIGTERM to serve process).
			s.restarting.Store(true)
			iterCancel()
			<-iterDone
			s.restarting.Store(false)
			s.waitForServePortRelease(ctx)

			// Start new iteration — watcher is armed only once serve is ready.
			var ready bool
			iterCancel, iterDone, watch, ready = startIteration(changedFiles)
			if ready {
				missedTried = false
				s.watchRend.ServeRestarted(s.cfg.PagesReload)
			}
		}
	}
}

// servePortToRelease is the port the serve loop waits on between restarts,
// and false when there is none. A pinned port (the "port" param, else
// defaultServePort) is that port, whatever the workload announced. Port 0 is not a
// listener: the port is the one the previous iteration's last ready claim
// announced (watchRenderer.BoundPort), and none announced means nothing to
// release.
func (s *Session) servePortToRelease() (int, bool) {
	raw, ok := s.cfg.CommandParams["port"]
	if !ok {
		return defaultServePort, true
	}
	if !isEphemeralPort(raw) {
		return parsePortValue(raw, defaultServePort), true
	}
	port := s.watchRend.BoundPort()
	return port, port > 0
}

func (s *Session) waitForServePortRelease(ctx context.Context) {
	port, ok := s.servePortToRelease()
	if !ok {
		return
	}

	available := s.portAvailable
	if available == nil {
		available = isPortAvailable
	}
	if available(port) {
		return
	}

	deadline := time.Now().Add(DefaultServePortReleaseWait)
	for {
		if available(port) {
			return
		}
		if time.Now().After(deadline) {
			return
		}

		timer := time.NewTimer(DefaultServePortPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// isEphemeralPort reports whether a "port" param asks the workload to pick its
// own port. parsePortValue cannot say so: it maps 0 to its fallback, like any
// other out-of-range value.
func isEphemeralPort(raw any) bool {
	switch v := raw.(type) {
	case int:
		return v == 0
	case int64:
		return v == 0
	case float64:
		return v == 0
	case string:
		return strings.TrimSpace(v) == "0"
	default:
		return false
	}
}

func parsePortValue(raw any, fallback int) int {
	switch v := raw.(type) {
	case int:
		return ParsePort(strconv.Itoa(v), fallback)
	case int64:
		return ParsePort(strconv.FormatInt(v, 10), fallback)
	case float64:
		return ParsePort(strconv.Itoa(int(v)), fallback)
	case string:
		return ParsePort(v, fallback)
	default:
		return fallback
	}
}

// quietClock is the time source of waitForWorkspaceQuiet. A nil now or after
// reads the wall clock; a test sets both to drive the wait without sleeping.
type quietClock struct {
	now   func() time.Time
	after func(time.Duration) <-chan time.Time
}

func (c quietClock) Now() time.Time {
	if c.now == nil {
		return time.Now()
	}
	return c.now()
}

func (c quietClock) After(d time.Duration) <-chan time.Time {
	if c.after == nil {
		return time.After(d)
	}
	return c.after(d)
}

// waitForWorkspaceQuiet drains pending filesystem updates until no new changes
// are observed for quietFor, or until maxWait elapses, and returns the paths
// that changed since the watcher last looked.
func (s *Session) waitForWorkspaceQuiet(ctx context.Context, quietFor, maxWait time.Duration) (changed []string) {
	if quietFor <= 0 {
		return nil
	}
	if maxWait <= 0 {
		maxWait = quietFor
	}

	poll := s.watcher.cfg.PollInterval
	if poll <= 0 {
		poll = DefaultPollInterval
	}

	clock := s.quietClock
	deadline := clock.Now().Add(maxWait)
	quietSince := clock.Now()

	for {
		select {
		case <-ctx.Done():
			return changed
		default:
		}

		if seen := s.watcher.dropIgnored(s.watcher.detectChanges()); len(seen) > 0 {
			changed = mergeChanges(changed, seen)
			quietSince = clock.Now()
		} else if clock.Now().Sub(quietSince) >= quietFor {
			return changed
		}

		if clock.Now().After(deadline) {
			return changed
		}

		wait := poll
		if remaining := deadline.Sub(clock.Now()); remaining < wait {
			wait = remaining
		}
		if wait <= 0 {
			return changed
		}

		select {
		case <-ctx.Done():
			return changed
		case <-clock.After(wait):
		}
	}
}
