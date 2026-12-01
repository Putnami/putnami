package http

import (
	"sync"
	"time"
)

// parentPollInterval is how often the sweeper reads the parent of each
// request context something waits on: a client that leaves ends its request
// context, and the query it waits on, within this interval (ADR 0006).
const parentPollInterval = 50 * time.Millisecond

// sweep is the one sweeper of the process.
var sweep sweeper

// sweeper ends the request contexts something waits on, with one runtime
// timer for all of them: at the earliest deadline among them, and at least
// every parentPollInterval while any is registered, when it reads each
// parent. A request context registers on its first Done or AfterFunc and
// leaves when it ends.
type sweeper struct {
	mu    sync.Mutex
	ctxs  []*requestContext
	timer *time.Timer
	// wake is when the timer fires; zero when it is stopped.
	wake time.Time
}

// add registers c. The caller holds c.mu.
func (s *sweeper) add(c *requestContext) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c.sweepIndex = len(s.ctxs)
	s.ctxs = append(s.ctxs, c)
	now := time.Now()
	wake := now.Add(parentPollInterval)
	if c.deadline.Before(wake) {
		wake = c.deadline
	}
	if s.wake.IsZero() || wake.Before(s.wake) {
		s.armLocked(now, wake)
	}
}

// remove unregisters c, which ended. Once the last context leaves, the timer
// fires once more and stops.
func (s *sweeper) remove(c *requestContext) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := c.sweepIndex
	if i >= len(s.ctxs) || s.ctxs[i] != c {
		return
	}
	last := len(s.ctxs) - 1
	s.ctxs[i] = s.ctxs[last]
	s.ctxs[i].sweepIndex = i
	s.ctxs[last] = nil
	s.ctxs = s.ctxs[:last]
}

// armLocked sets the timer to fire at wake. The caller holds s.mu.
func (s *sweeper) armLocked(now, wake time.Time) {
	s.wake = wake
	d := wake.Sub(now)
	if s.timer == nil {
		s.timer = time.AfterFunc(d, s.fire)
		return
	}
	s.timer.Reset(d)
}

// fire ends each registered context past its deadline or whose parent
// ended, and sets the timer for the next one.
func (s *sweeper) fire() {
	now := time.Now()
	var ended []*requestContext
	var ends []uint32

	s.mu.Lock()
	next := now.Add(parentPollInterval)
	for _, c := range s.ctxs {
		if end := c.observedEnd(now); end != running {
			ended = append(ended, c)
			ends = append(ends, end)
			continue
		}
		if c.deadline.Before(next) {
			next = c.deadline
		}
	}
	if len(s.ctxs) > len(ended) {
		s.armLocked(now, next)
	} else {
		s.wake = time.Time{}
	}
	s.mu.Unlock()

	for i, c := range ended {
		c.finish(ends[i])
	}
}
