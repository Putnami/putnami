package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	toolchainmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	extproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
)

// TestTheHeldRecordWitnessesTheIdentitiesTheKeysFolded pins where the record
// a run holds takes its environment witness: from the identities the run's
// keys folded (cachekey.RunJobEnvironment), not from a second read after the
// tasks. A machine file that changes between the keys and the hold is the
// one the record does not hold, so the next run, which reads the machine
// again, refuses the record and runs; without the change, it answers.
func TestTheHeldRecordWitnessesTheIdentitiesTheKeysFolded(t *testing.T) {
	spectest.Proves(t, "cli/task-environment", "a-run-reads-each-environment-once", "the-held-record-reads-the-identities-the-keys-folded")
	config := filepath.Join(t.TempDir(), "tool.conf")
	if err := os.WriteFile(config, []byte("mirror = a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SAMPLE_TOOL_CONFIG", config)
	root := heldTestStore(t)
	ext := &toolchainmodel.ExtensionDescription{Name: "@putnami/test", Path: "/ext/test",
		Environment: &extproto.EnvironmentCatalog{
			MachineFiles: []extproto.MachineFile{{Path: "{env:SAMPLE_TOOL_CONFIG}"}},
		}}
	plan := func() []*jobmodel.ScheduledJob {
		planned := heldTestPlan()
		for _, job := range planned {
			job.Extension = ext
		}
		return planned
	}
	hold := func(edit bool) (any, RunRequest) {
		t.Helper()
		kept := plan()
		req := heldTestRequest(t, root, kept, &mockRenderer{}, nil)
		// The run keys its tasks, which reads the machine file.
		for _, job := range kept {
			if _, _, err := cachekey.RunJobEnvironment(req.Cache, req.Workspace, job); err != nil {
				t.Fatal(err)
			}
		}
		if edit {
			if err := os.WriteFile(config, []byte("mirror = b\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		held := holdRecord(req, servedResult(t, root, kept))
		if held == nil {
			t.Fatal("a plan served from the local cache left no record to hold")
		}
		return held, req
	}

	held, req := hold(false)
	next := heldTestRequest(t, root, plan(), &mockRenderer{}, nil)
	next.Workspace = req.Workspace
	if result, _, refused := answerHeld(context.Background(), next, held); result == nil {
		t.Fatalf("an unchanged machine file: refused %q, want answered", refused)
	}

	held, req = hold(true)
	next = heldTestRequest(t, root, plan(), &mockRenderer{}, nil)
	next.Workspace = req.Workspace
	result, _, refused := answerHeld(context.Background(), next, held)
	if result != nil || refused != "a toolchain's settings or a machine input moved: /app:build" {
		t.Fatalf("a machine file changed after the keys: answered %v, refused %q; want refused naming the first job", result != nil, refused)
	}
}
