package http

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
)

func TestRequestContextProbesTheCancellationKey(t *testing.T) {
	if cancelCtxKey == nil {
		t.Fatal("the probe found no cancellation key: context.Cause would read the parent's cause")
	}
}

func TestRequestContextEndsAtItsDeadlineWithoutAWaiter(t *testing.T) {
	ctx := newRequestContext(context.Background(), 20*time.Millisecond)
	defer ctx.cancel()
	if err := ctx.Err(); err != nil {
		t.Fatalf("Err() = %v before the deadline, want nil", err)
	}
	if ctx.watched {
		t.Fatal("Err registered the context with the sweeper before anything waited on it")
	}
	time.Sleep(30 * time.Millisecond)
	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v past the deadline, want context.DeadlineExceeded", err)
	}
	if err := context.Cause(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Cause() = %v past the deadline, want context.DeadlineExceeded", err)
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("Done() is open past the deadline")
	}
}

func TestRequestContextWakesAWaiterAtItsDeadline(t *testing.T) {
	ctx := newRequestContext(context.Background(), 20*time.Millisecond)
	defer ctx.cancel()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done() did not close at the deadline")
	}
	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
	}
}

func TestRequestContextEndsADerivedContextAtItsDeadline(t *testing.T) {
	ctx := newRequestContext(context.Background(), 20*time.Millisecond)
	defer ctx.cancel()
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	select {
	case <-child.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the derived context did not end at the deadline")
	}
	if err := child.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("derived Err() = %v, want context.DeadlineExceeded", err)
	}
}

func TestRequestContextFollowsItsParent(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	ctx := newRequestContext(parent, time.Minute)
	defer ctx.cancel()
	cancelParent()
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() = %v after the parent ended, want context.Canceled", err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done() did not close after the parent ended")
	}
}

func TestRequestContextCancelEndsItBeforeAndAfterArming(t *testing.T) {
	unarmed := newRequestContext(context.Background(), time.Minute)
	unarmed.cancel()
	if err := unarmed.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() = %v after cancel, want context.Canceled", err)
	}
	select {
	case <-unarmed.Done():
	default:
		t.Fatal("Done() is open after cancel")
	}

	armed := newRequestContext(context.Background(), time.Minute)
	done := armed.Done()
	armed.cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Done() did not close on cancel")
	}
	if err := armed.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() = %v after cancel, want context.Canceled", err)
	}
}

func TestRequestContextKeepsAnEarlierParentDeadline(t *testing.T) {
	parent, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	want, _ := parent.Deadline()
	ctx := newRequestContext(parent, time.Hour)
	defer ctx.cancel()
	if got, ok := ctx.Deadline(); !ok || !got.Equal(want) {
		t.Fatalf("Deadline() = %v, %v, want the parent's %v", got, ok, want)
	}
}

func TestRequestContextResolvesParentValues(t *testing.T) {
	type key struct{}
	parent := context.WithValue(context.Background(), key{}, "value")
	ctx := newRequestContext(parent, time.Minute)
	defer ctx.cancel()
	if got := ctx.Value(key{}); got != "value" {
		t.Fatalf("Value() = %v, want the parent's value", got)
	}
	if ctx.watched {
		t.Fatal("a value lookup registered the context with the sweeper")
	}
}

func TestRequestContextCanceledBeforeItsDeadlineStaysCanceled(t *testing.T) {
	ctx := newRequestContext(context.Background(), 10*time.Millisecond)
	ctx.cancel()
	time.Sleep(20 * time.Millisecond)
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() = %v past the deadline after cancel, want context.Canceled", err)
	}
}

func TestRequestContextDerivedContextsStartNoGoroutine(t *testing.T) {
	ctx := newRequestContext(context.Background(), time.Minute)
	defer ctx.cancel()
	before := runtime.NumGoroutine()
	cancels := make([]context.CancelFunc, 0, 100)
	for range 100 {
		_, cancel := context.WithCancel(ctx)
		cancels = append(cancels, cancel)
	}
	after := runtime.NumGoroutine()
	for _, cancel := range cancels {
		cancel()
	}
	if after-before >= 50 {
		t.Fatalf("100 derived contexts started %d goroutines: the cancellation key probe found the wrong key", after-before)
	}
}

func TestRequestContextCanceledAfterItsDeadlineKeepsDeadlineExceeded(t *testing.T) {
	ctx := newRequestContext(context.Background(), 10*time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	ctx.cancel()
	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v after a cancel past the deadline, want context.DeadlineExceeded", err)
	}
}

func TestRequestContextCanceledBeforeItsParentEndsStaysCanceled(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	ctx := newRequestContext(parent, time.Minute)
	ctx.cancel()
	cancelParent()
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() = %v after a cancel before the parent's deadline, want context.Canceled", err)
	}
}

func TestRequestContextParentEndedThenCanceledKeepsTheParentEnd(t *testing.T) {
	parent, cancelParent := context.WithCancelCause(context.Background())
	ctx := newRequestContext(parent, time.Minute)
	cancelParent(nil)
	ctx.cancel()
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() = %v after the parent ended, want context.Canceled", err)
	}
}

func TestRequestContextPastItsDeadlineWhenTheParentEndsEndsWithDeadlineExceeded(t *testing.T) {
	spectest.Proves(t, "go/http-services", "caller-withdrawal", "a-stalled-request-ends-on-its-deadline-at-error")
	parent, cancelParent := context.WithCancel(context.Background())
	ctx := newRequestContext(parent, 10*time.Millisecond)
	defer ctx.cancel()
	time.Sleep(20 * time.Millisecond)
	cancelParent()
	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v past the deadline after the parent ended, want context.DeadlineExceeded", err)
	}
	if err := context.Cause(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Cause() = %v, want context.DeadlineExceeded", err)
	}
}

func TestRequestContextCanceledBeforeAnEarlierParentDeadlineStaysCanceled(t *testing.T) {
	parent, cancelParent := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancelParent()
	ctx := newRequestContext(parent, time.Hour)
	ctx.cancel()
	<-parent.Done()
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() = %v after a cancel before the parent's deadline, want context.Canceled", err)
	}
}

func TestRequestContextParentEndReadBeforeTheDeadlineKeepsCanceled(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	ctx := newRequestContext(parent, 10*time.Millisecond)
	defer ctx.cancel()
	cancelParent()
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() = %v after the parent ended, want context.Canceled", err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() = %v past the deadline, want the context.Canceled read before it", err)
	}
}

func TestRequestContextParentEndFirstReadPastTheDeadlineEndsWithDeadlineExceeded(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	ctx := newRequestContext(parent, 10*time.Millisecond)
	defer ctx.cancel()
	cancelParent()
	time.Sleep(20 * time.Millisecond)
	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v first read past the deadline, want context.DeadlineExceeded as ADR 0006 states", err)
	}
}

func TestRequestContextParentEndFirstWaitPastTheDeadlineEndsWithDeadlineExceeded(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	ctx := newRequestContext(parent, 10*time.Millisecond)
	defer ctx.cancel()
	cancelParent()
	time.Sleep(20 * time.Millisecond)
	<-ctx.Done()
	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v armed by a wait past the deadline, want context.DeadlineExceeded as ADR 0006 states", err)
	}
}

func TestRequestContextAWaiterLearnsItsParentEndedWithinOnePoll(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	ctx := newRequestContext(parent, time.Minute)
	defer ctx.cancel()
	done := ctx.Done()
	start := time.Now()
	cancelParent()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Done() did not close after the parent ended")
	}
	if waited := time.Since(start); waited > 10*parentPollInterval {
		t.Fatalf("the waiter learned of its parent's end after %v, want about %v", waited, parentPollInterval)
	}
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() = %v, want context.Canceled", err)
	}
}

func TestRequestContextRunsAnAfterFuncAtItsEnd(t *testing.T) {
	ctx := newRequestContext(context.Background(), 20*time.Millisecond)
	defer ctx.cancel()
	ran := make(chan struct{})
	context.AfterFunc(ctx, func() { close(ran) })
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("the function registered with AfterFunc did not run at the deadline")
	}
}

func TestRequestContextStopsAnAfterFunc(t *testing.T) {
	ctx := newRequestContext(context.Background(), time.Minute)
	ran := make(chan struct{}, 1)
	stop := context.AfterFunc(ctx, func() { ran <- struct{}{} })
	if !stop() {
		t.Fatal("stop() = false before the context ended")
	}
	if stop() {
		t.Fatal("a second stop() = true")
	}
	ctx.cancel()
	select {
	case <-ran:
		t.Fatal("a stopped function ran")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestRequestContextRunsAnAfterFuncRegisteredAfterItsEnd(t *testing.T) {
	ctx := newRequestContext(context.Background(), time.Minute)
	ctx.cancel()
	ran := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { close(ran) })
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("a function registered after the end did not run")
	}
	if stop() {
		t.Fatal("stop() = true after the context ended")
	}
}

func TestRequestContextLeavesTheSweeperWhenItEnds(t *testing.T) {
	ctx := newRequestContext(context.Background(), time.Minute)
	_ = ctx.Done()
	if !sweepHolds(ctx) {
		t.Fatal("a waited-on context is not registered with the sweeper")
	}
	ctx.cancel()
	if sweepHolds(ctx) {
		t.Fatal("an ended context stays registered with the sweeper")
	}
}

func sweepHolds(c *requestContext) bool {
	sweep.mu.Lock()
	defer sweep.mu.Unlock()
	for _, held := range sweep.ctxs {
		if held == c {
			return true
		}
	}
	return false
}

func TestRequestContextEndsManyWaitersAtTheirOwnDeadlines(t *testing.T) {
	const n = 50
	ctxs := make([]*requestContext, n)
	for i := range ctxs {
		ctxs[i] = newRequestContext(context.Background(), time.Duration(10+i)*time.Millisecond)
		_ = ctxs[i].Done()
	}
	for i, ctx := range ctxs {
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
			t.Fatalf("waiter %d did not end", i)
		}
		if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waiter %d: Err() = %v, want context.DeadlineExceeded", i, err)
		}
		if late := time.Since(ctx.deadline); late < 0 {
			t.Fatalf("waiter %d ended %v before its deadline", i, -late)
		}
	}
}

// TestRequestContextAQueryWatchAllocatesNoTimer pins the cost of a database
// query's watch on the request context, as pgx registers it with
// context.AfterFunc: no runtime timer and no registration on the parent.
func TestRequestContextAQueryWatchAllocatesNoTimer(t *testing.T) {
	got := testing.AllocsPerRun(100, func() {
		reqCtx := newRequestContext(context.Background(), time.Minute)
		_ = reqCtx.Done()
		stop := context.AfterFunc(reqCtx, func() {})
		stop()
		reqCtx.cancel()
	})
	// The request context itself, which the server allocates in its request
	// state; its done channel; the request context's stop function; and four
	// objects of context.AfterFunc over a context that is not the context
	// package's own: its context, its stop function, the function it registers
	// and the parent it records.
	if got > 7 {
		t.Fatalf("a request context with a query watch allocates %.0f objects, want at most 7", got)
	}
}

func TestRequestContextAWatchThroughValueLayersStartsNoGoroutine(t *testing.T) {
	ctx := newRequestContext(context.Background(), time.Minute)
	defer ctx.cancel()
	type key struct{}
	layered := context.WithValue(context.WithValue(ctx, key{}, 1), key{}, 2)
	before := runtime.NumGoroutine()
	stops := make([]func() bool, 0, 100)
	for range 100 {
		stops = append(stops, context.AfterFunc(layered, func() {}))
	}
	after := runtime.NumGoroutine()
	for _, stop := range stops {
		stop()
	}
	if after-before >= 50 {
		t.Fatalf("100 watches through value layers started %d goroutines", after-before)
	}
}

func TestRequestContextNestedInAnotherEndsWithItsCaller(t *testing.T) {
	parent, leave := context.WithCancel(context.Background())
	outer := newRequestContext(parent, time.Minute)
	defer outer.cancel()
	_ = outer.Done()
	inner := newRequestContext(outer, time.Minute)
	defer inner.cancel()
	done := inner.Done()
	leave()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a request context nested in another did not end after the caller left")
	}
	unrelated := newRequestContext(context.Background(), 20*time.Millisecond)
	defer unrelated.cancel()
	select {
	case <-unrelated.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the sweeper stopped ending other contexts")
	}
}

func TestRequestContextACallerLeavingJustBeforeTheDeadlineStaysCanceled(t *testing.T) {
	parent, leave := context.WithCancel(context.Background())
	ctx := newRequestContext(parent, 30*time.Millisecond)
	defer ctx.cancel()
	done := ctx.Done()
	time.Sleep(10 * time.Millisecond)
	leave()
	<-done
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() = %v for a caller that left before the deadline, want context.Canceled", err)
	}
}

func TestRequestContextKeepsItsParentsCause(t *testing.T) {
	cause := errors.New("client went away")
	parent, leave := context.WithCancelCause(context.Background())
	ctx := newRequestContext(parent, time.Minute)
	defer ctx.cancel()
	done := ctx.Done()
	leave(cause)
	<-done
	if got := context.Cause(ctx); !errors.Is(got, cause) {
		t.Fatalf("Cause() = %v, want the parent's cause", got)
	}
}

func TestRequestContextADerivedContextKeepsDeadlineExceededAndItsCause(t *testing.T) {
	ctx := newRequestContext(context.Background(), 20*time.Millisecond)
	defer ctx.cancel()
	type key struct{}
	child, cancel := context.WithCancel(context.WithValue(ctx, key{}, 1))
	defer cancel()
	<-child.Done()
	if err := child.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("derived Err() = %v, want context.DeadlineExceeded", err)
	}
	if err := context.Cause(child); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("derived Cause() = %v, want context.DeadlineExceeded", err)
	}
}
