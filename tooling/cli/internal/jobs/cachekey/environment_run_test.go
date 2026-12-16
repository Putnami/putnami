package cachekey

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/store"
)

// keyRun keys every job with one cache manager, as one run does, and returns
// the manager.
func keyRun(t *testing.T, ws *workspacemodel.Workspace, jobs []*jobmodel.ScheduledJob) *store.CacheManager {
	t.Helper()
	cm := store.NewCacheManager(store.NewLocalStore(filepath.Join(ws.Root, ".putnami", "store")))
	for _, job := range jobs {
		if _, err := ComputeJobCacheHash(ws, job, nil, nil, cm, nil); err != nil {
			t.Fatalf("key %s: %v", job.Key(), err)
		}
	}
	return cm
}

func projectNames(n int) []string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("p%03d", i)
	}
	return names
}

// A run of 10 projects and one of 200, every project reading the same
// environment, compute as many identities and resolve as many PATH programs:
// one per distinct input, none per task.
func TestRunEnvironment_TheIdentityWorkDoesNotGrowWithTheTaskCount(t *testing.T) {
	spectest.Proves(t, environmentSpec, runEnvironmentRequirement, "the-identity-work-does-not-grow-with-the-task-count")
	sameRegistry := func(string) string { return "https://proxy.example/shared" }
	work := func(projects int) (int64, int64) {
		ws, jobs := environmentRunFixture(t, projectNames(projects), sameRegistry)
		run := runEnvironmentOf(keyRun(t, ws, jobs))
		return run.computed.Load(), run.resolved.Load()
	}
	smallIdentities, smallTools := work(10)
	largeIdentities, largeTools := work(200)
	// Each project has a compile task, which reads a setting and a registry
	// entry, and a lint task, which reads neither: two distinct inputs.
	if smallIdentities != 2 || largeIdentities != 2 {
		t.Errorf("identities computed = %d for 20 tasks and %d for 400, want 2 for both", smallIdentities, largeIdentities)
	}
	if smallTools != 1 || largeTools != 1 {
		t.Errorf("PATH programs resolved = %d for 20 tasks and %d for 400, want 1 for both", smallTools, largeTools)
	}
}

// A project whose input differs, here its registry entry, gets its own
// identity: the run shares an identity only between equal inputs.
func TestRunEnvironment_ADistinctInputGetsItsOwnIdentity(t *testing.T) {
	spectest.Proves(t, environmentSpec, runEnvironmentRequirement, "the-identity-work-does-not-grow-with-the-task-count")
	ws, jobs := environmentRunFixture(t, projectNames(3), func(name string) string { return "https://proxy.example/" + name })
	run := runEnvironmentOf(keyRun(t, ws, jobs))
	// Three compile tasks with three registry entries, and the lint tasks.
	if got := run.computed.Load(); got != 4 {
		t.Errorf("identities computed = %d, want 4", got)
	}
}

// The record a run holds compares, per job, the identity its key folded:
// reading it after the keys computes nothing again.
func TestRunEnvironment_TheHeldRecordReadsTheIdentitiesTheKeysFolded(t *testing.T) {
	spectest.Proves(t, environmentSpec, runEnvironmentRequirement, "the-held-record-reads-the-identities-the-keys-folded")
	ws, jobs := environmentRunFixture(t, projectNames(20), func(string) string { return "https://proxy.example/shared" })
	cm := keyRun(t, ws, jobs)
	run := runEnvironmentOf(cm)
	keyed := run.computed.Load()
	for _, job := range jobs {
		_, identity, err := RunJobEnvironment(cm, ws, job)
		if err != nil {
			t.Fatal(err)
		}
		if want, _ := EnvironmentIdentity(ws, job, JobBaseEnv(ws, job)); identity != want {
			t.Errorf("the run's identity of %s = %s, want %s", job.Key(), identity, want)
		}
	}
	if got := run.computed.Load(); got != keyed {
		t.Errorf("reading the identities after the keys computed %d more", got-keyed)
	}
}

// A run reads the machine once: a machine file or a PATH program that changes
// during the run moves the next run's identity, not this run's. A machine
// variable is part of the environment the identity is shared on, so a changed
// value is another input.
func TestRunEnvironment_AMachineEditReachesTheNextRun(t *testing.T) {
	spectest.Proves(t, environmentSpec, runEnvironmentRequirement, "a-machine-edit-reaches-the-next-run")
	ws, jobs := environmentRunFixture(t, []string{"alpha"}, func(string) string { return "https://proxy.example/shared" })
	job := jobs[1]
	identity := func(cm *store.CacheManager) string {
		t.Helper()
		_, id, err := RunJobEnvironment(cm, ws, job)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	run := keyRun(t, ws, jobs)
	before := identity(run)

	home := os.Getenv("HOME")
	if err := os.WriteFile(filepath.Join(home, ".tool", "settings.xml"), []byte("<settings><mirror>other</mirror></settings>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if identity(run) != before {
		t.Error("a machine file edit moved the identity of the run that read it")
	}
	afterFile := identity(store.NewCacheManager(nil))
	if afterFile == before {
		t.Error("the next run keeps the identity of a machine file edit")
	}

	other := filepath.Join(home, "other-bin")
	writeExecutable(t, filepath.Join(other, "sample-cc"), "#!/bin/sh\n")
	if err := os.Remove(filepath.Join(home, "bin", "sample-cc")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(other, "sample-cc"), filepath.Join(home, "bin", "sample-cc")); err != nil {
		t.Fatal(err)
	}
	next := store.NewCacheManager(nil)
	afterTool := identity(next)
	if afterTool == afterFile {
		t.Error("the next run keeps the identity of a PATH program that moved")
	}

	t.Setenv("TOOL_LIBS", filepath.Join(ws.Root, "other-libs"))
	if got := identity(next); got == afterTool || got != identity(store.NewCacheManager(nil)) {
		t.Error("a machine variable changed during the run kept the run's identity")
	}
}
