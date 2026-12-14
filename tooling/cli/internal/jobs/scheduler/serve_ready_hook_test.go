package scheduler

import (
	"context"
	"testing"

	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/protocol/features/spectest"
)

// TestServeReadyHookFollowsTheReadinessClaims proves that the serve-ready hook
// of a run's context is called on the first readiness claim of a
// serve-workload step, once, and only there.
func TestServeReadyHookFollowsTheReadinessClaims(t *testing.T) {
	spectest.Proves(t, "cli/first-use-path", "first-runs-are-reported", "a-serve-succeeds-when-a-step-is-ready")
	ready, ok := jobmodel.ParseRawEvent(`{"v":2,"type":"ready","time":"2026-07-28T09:00:01.000Z","data":{"target":"server","endpoints":[{"scheme":"http","host":"localhost","port":3000}]}}`)
	if !ok {
		t.Fatal("readiness event did not parse")
	}
	log, ok := jobmodel.ParseRawEvent(`{"v":2,"type":"log","time":"2026-07-28T09:00:00.000Z","data":{"level":"info","message":"starting"}}`)
	if !ok {
		t.Fatal("log event did not parse")
	}

	calls := 0
	hooked := WithServeReadyHook(context.Background(), func() { calls++ })
	forwarded := 0
	handler := observeServeReadiness(withServeStep(hooked), func(jobmodel.RawJobEvent) { forwarded++ })
	handler(log)
	if calls != 0 {
		t.Fatalf("hook calls after a log event = %d, want 0", calls)
	}
	handler(ready)
	handler(ready)
	if calls != 1 || forwarded != 3 {
		t.Fatalf("hook calls = %d, forwarded = %d, want 1 and 3", calls, forwarded)
	}

	finite := observeServeReadiness(hooked, nil)
	if finite != nil {
		t.Fatal("a step that is not a serve step got a readiness handler")
	}
	observeServeReadiness(withServeStep(context.Background()), nil)(ready)
}
