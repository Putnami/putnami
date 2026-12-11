package scheduler

import (
	"testing"

	extproto "go.putnami.dev/protocol/extension"
	protocoljob "go.putnami.dev/protocol/job"
	"go.putnami.dev/tooling/cli/internal/extension"
)

// A cached task that reads the change history of a run whose history the CLI
// cannot read, here because the workspace is no Git work tree, has no key:
// it executes on every run and stores nothing, so no entry is ever served for
// a range nobody read.
func TestAnUnreadableHistoryLeavesTheTaskUncached(t *testing.T) {
	f := newEmptyingFixture(t, false)
	for _, job := range f.planned {
		job.JobDef.TaskCachePolicy = &extension.TaskCachePolicy{Deterministic: true,
			Key: &extension.TaskCacheKey{Runtime: []string{extproto.RuntimeInputChangeHistory}}}
		job.Selection = &protocoljob.Selection{Mode: protocoljob.SelectionModeImpacted, Baseline: "main"}
	}
	f.setPages(t, "index")
	f.executed(t, "the first run", f.run(t, SchedulerConfig{}))
	f.executed(t, "the same run again", f.run(t, SchedulerConfig{}))
	if got := invocationLog(t, f.logPath); len(got) != 2 {
		t.Fatalf("invocations = %v, want one execution per run", got)
	}
	if got := countTaskEntryDescriptors(t, f.storeRoot); got != 0 {
		t.Fatalf("entries stored = %d, want none", got)
	}
}
