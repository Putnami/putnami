//go:build linux || darwin

package machineproc

import "sync"

// A worker settles a run only while no other worker of its supervisor serves
// one: a settling run computes what the worker holds for its own worktree, on
// the machine's CPU, and another worktree's run that executes tasks would
// finish later for it. The supervisor tells each worker how many other
// workers serve a run (tellOthers), and the worker waits for none before it
// settles, and stops a settling run once one does (settleUntilRequest). The
// count says only when to settle: what a settling run computes, and what the
// worker then holds, never depends on it. A supervisor of an earlier build
// sends no count, and its workers settle as before.

// otherRuns is the worker's copy of the count its supervisor last sent.
type otherRuns struct {
	mu sync.Mutex
	n  int
	// moved is closed when the count changes, and replaced.
	moved chan struct{}
}

var others = &otherRuns{moved: make(chan struct{})}

// set records the count the supervisor sent.
func (o *otherRuns) set(n int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if n == o.n {
		return
	}
	o.n = n
	close(o.moved)
	o.moved = make(chan struct{})
}

// quiet reports whether no other worker serves a run, and the channel closed
// at the next change of the count.
func (o *otherRuns) quiet() (bool, <-chan struct{}) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.n == 0, o.moved
}

// tellOthers sends each worker the number of other workers that serve a run,
// when it changed since the last count that worker was sent. It is called
// whenever a worker starts or ends serving a run, or ends. tellMu keeps the
// counts each worker receives in the order they were computed.
func (s *supervisor) tellOthers() {
	s.tellMu.Lock()
	defer s.tellMu.Unlock()
	type message struct {
		w *worker
		n int
	}
	var send []message
	s.mu.Lock()
	busy := 0
	for _, w := range s.workers {
		if w.busy {
			busy++
		}
	}
	for _, w := range s.workers {
		n := busy
		if w.busy {
			n--
		}
		if n != w.others {
			w.others = n
			send = append(send, message{w, n})
		}
	}
	s.mu.Unlock()
	for _, m := range send {
		_ = m.w.ctrl.send(request{Protocol: ProtocolVersion, Op: "others", Others: m.n})
	}
}
