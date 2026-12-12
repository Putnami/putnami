//go:build linux || darwin

package machineproc

import (
	"context"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"go.putnami.dev/tooling/cli/internal/abort"
	"go.putnami.dev/tooling/cli/internal/fileindex"
)

// A worker settles a job command it served and could not hold (keep): the
// run executed tasks, or the tree had changed before it. While it waits for
// its next request, it runs the same request again, answer-only, and holds
// that run.
//
// A settling run is the request run again in the same context: its
// arguments, environment, working directory and umask, its standard streams
// on /dev/null. What it holds is what any run of that request computes on
// that tree, and the next request is decided answerable, or not, as after any
// held run. It differs from a run of the user's in what it leaves outside the
// worker, never in what it computes:
//
//   - its scheduler executes no task, asks no remote cache, rewrites no build
//     stamp, and serves a task only from a local entry whose restore leaves
//     the tree as it stands; a task it cannot serve that way ends it failed,
//     unexecuted, and the worker holds nothing of it (scheduler.Settling);
//   - its engine records no session, starts no session reporter, publishes no
//     run marker, runs no hook and collects no machine cache; App.Run collects
//     no telemetry and runs no first-use install (engine.HeldSettling).
//
// It starts once the outputs the run wrote are older than the file index's
// margin, so that it records their digests and the entries it serves are
// witnessed (store.EntryWitness). A request that arrives while the worker
// waits or settles stops it, and is served once it returned. A run another
// worker serves defers it, and one that starts while it runs stops it, which
// then starts again once no other run is served (others_unix.go).

// maxSettles bounds the settling runs that follow one request: the first holds
// the plans, the second, answered from them, holds what the engine computed.
// A settling run another worker's run stopped does not count.
const maxSettles = 2

// maxYields bounds the settling runs other workers' runs stop: past it, a
// settling run still waits for no other run to be served, but runs to its end,
// so that a worktree whose runs keep coming cannot keep another from settling.
const maxYields = 3

// settleStopped is the code a settling run a request stopped ends with.
const settleStopped = 130

// pendingSettle is a run the worker settles while it waits for a request.
type pendingSettle struct {
	req  request
	root string
	// seq is the worktree's journal sequence when the run it settles
	// returned: a change after it means the user moved on, and the worker
	// does not settle a tree that changes under it.
	seq uint64
	// after is when the settling run may start: once what the run wrote is
	// older than the file index's margin.
	after time.Time
	// count is the settling runs of this request so far.
	count int
	// yields is how many of its settling runs other workers' runs stopped.
	yields int
}

// settleAfter is how long after a run returned its settling run starts: past
// the file index's margin, so that an output the run wrote is recorded.
const settleAfter = fileindex.Margin + 250*time.Millisecond

// settleWanted says whether the command's environment lets the worker settle
// it: SettleEnv set to "off" does not.
func settleWanted(env []string) bool {
	for _, kv := range env {
		if value, ok := strings.CutPrefix(kv, SettleEnv+"="); ok {
			switch strings.ToLower(strings.TrimSpace(value)) {
			case "off", "0", "false", "no":
				return false
			}
			return true
		}
	}
	return true
}

// newPendingSettle is the settling of req, a run in root that just returned.
func newPendingSettle(req request, root string) *pendingSettle {
	w := memoryWatcher()
	if w == nil || w.Sync(root, memorySyncTimeout) != nil {
		return nil
	}
	return &pendingSettle{req: req, root: root, seq: w.Since(root, ^uint64(0)).Seq, after: time.Now().Add(settleAfter)}
}

// settleUntilRequest settles p until a request arrives on runs. It returns the
// request when one arrived (arrived), whether runs is still open (ok), and the
// settling run that follows, or nil. A request that arrives stops the
// settling run, which then holds nothing, and is returned once that run
// returned: the worker runs one run at a time.
//
// The settling run starts once p.after passed and no other worker serves a
// run (others_unix.go). A run that another worker starts meanwhile stops it,
// up to maxYields times; it then returns p itself, which settles again once
// no other run was served for settleAfter.
func settleUntilRequest(run RunFunc, p *pendingSettle, runs <-chan forwarded) (next forwarded, arrived, ok bool, follow *pendingSettle) {
	busy := false
	for {
		quiet, moved := others.quiet()
		// After a stop, the quiet period counts from when the last other run
		// ended.
		if p.yields > 0 && quiet && busy {
			p.after = time.Now().Add(settleAfter)
		}
		busy = !quiet
		wait := time.Until(p.after)
		if quiet && wait <= 0 {
			break
		}
		var timer *time.Timer
		var timeout <-chan time.Time
		if wait > 0 {
			timer = time.NewTimer(wait)
			timeout = timer.C
		}
		received := false
		select {
		case next, ok = <-runs:
			received = true
		case <-timeout:
		case <-moved:
		}
		if timer != nil {
			timer.Stop()
		}
		if received {
			return next, ok, ok, nil
		}
	}
	select {
	case next, ok = <-runs:
		return next, ok, ok, nil
	default:
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan *pendingSettle, 1)
	go func() { done <- settleOnce(ctx, run, p) }()
	for {
		quiet, moved := others.quiet()
		if !quiet && p.yields < maxYields {
			select {
			case follow = <-done:
				return forwarded{}, false, true, follow
			default:
			}
			cancel()
			<-done
			p.yields++
			p.after = time.Now().Add(settleAfter)
			return forwarded{}, false, true, p
		}
		select {
		case follow = <-done:
			return forwarded{}, false, true, follow
		case next, ok = <-runs:
			cancel()
			<-done
			return next, ok, ok, nil
		case <-moved:
		}
	}
}

// settleOnce runs p's request as a settling run and returns the settling run
// that follows it, or nil. It runs nothing when the worktree changed since
// the run it settles returned.
func settleOnce(ctx context.Context, run RunFunc, p *pendingSettle) *pendingSettle {
	w := memoryWatcher()
	if w == nil || p.count >= maxSettles {
		return nil
	}
	if err := w.Sync(p.root, memorySyncTimeout); err != nil {
		return nil
	}
	if worktreeChanges(w.Since(p.root, p.seq), p.root) != "" {
		return nil
	}
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil
	}
	defer null.Close() //nolint:errcheck // read-write /dev/null
	restore, err := apply(p.req, []*os.File{null, null, null})
	if err != nil {
		return nil
	}
	abort.Reset()
	check, decision := beforeRun(p.req, true)
	code := run(ctx, p.req.Args)
	restore()
	abort.Reset()
	stopped := ctx.Err() != nil
	if stopped {
		// What a stopped run computed is not the run's whole: it holds
		// nothing, and its sampled answers are dropped unchecked rather than
		// delay the request that stopped it.
		code = settleStopped
		fileindex.TakeDeferredSamples()
	} else {
		checkSamples(p.req)
	}
	again := afterRun(check, decision, code)
	if !stopped {
		debug.FreeOSMemory()
	}
	if !again || check == nil || p.count+1 >= maxSettles {
		return nil
	}
	return &pendingSettle{req: p.req, root: p.root, seq: w.Since(p.root, ^uint64(0)).Seq, after: time.Now(), count: p.count + 1}
}
