package extension

import (
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
)

// TestTreeFactInputsBindTheirTask pins the tree-fact rule of protocols/job a
// manifest can break: the workspace's cut is read only by a task whose key
// holds it. History reaches a cached task too, under the floor of
// KeyedChangeHistoryContract (TestKeyedChangeHistoryRequiresContract36).
func TestTreeFactInputsBindTheirTask(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-tree-fact-input-binds-its-task", "a-workspace-cut-needs-a-workspace-git-input-and-cached-history-rung-36")
	disabled := false
	runtime := TaskInputPort{From: TaskInputFromRuntime}
	for _, tc := range []struct {
		name  string
		task  TaskDefinition
		field string
	}{
		{"workspace cut keyed", TaskDefinition{Inputs: map[string]TaskInputPort{
			"repository":                        {From: TaskInputFromWorkspace, Files: []string{"git:**"}},
			RuntimeInputWorkspaceCandidateFiles: runtime,
		}}, ""},
		{"workspace cut through the cache key", TaskDefinition{Cache: &TaskCachePolicy{Key: &TaskCacheKey{
			WorkspaceFiles: []string{"git:**"}, Runtime: []string{RuntimeInputWorkspaceCandidateFiles},
		}}}, ""},
		{"workspace cut unkeyed", TaskDefinition{Inputs: map[string]TaskInputPort{
			"repository":                        {From: TaskInputFromProject, Files: []string{"git:**"}},
			RuntimeInputWorkspaceCandidateFiles: runtime,
		}}, "tasks.t.inputs." + RuntimeInputWorkspaceCandidateFiles},
		{"workspace cut keyed by a narrower pattern", TaskDefinition{Inputs: map[string]TaskInputPort{
			"repository":                        {From: TaskInputFromWorkspace, Files: []string{"git:**/*.md"}},
			RuntimeInputWorkspaceCandidateFiles: runtime,
		}}, "tasks.t.inputs." + RuntimeInputWorkspaceCandidateFiles},
		{"history uncached", TaskDefinition{Cache: &TaskCachePolicy{Enabled: &disabled},
			Inputs: map[string]TaskInputPort{RuntimeInputChangeHistory: runtime}}, ""},
		{"history cached by default", TaskDefinition{
			Inputs: map[string]TaskInputPort{RuntimeInputChangeHistory: runtime}}, ""},
		{"candidate cut needs no other input", TaskDefinition{
			Inputs: map[string]TaskInputPort{RuntimeInputCandidateFiles: runtime}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diags := ValidateTreeFactInputs(&Manifest{Tasks: map[string]TaskDefinition{"t": tc.task}})
			if tc.field == "" {
				if diag.HasErrors(diags) {
					t.Fatalf("refused: %v", diags)
				}
				return
			}
			if len(diags) != 1 || diags[0].Field != tc.field || !strings.Contains(diags[0].Message, "task \"t\"") {
				t.Fatalf("diagnostics = %v, want one on %s", diags, tc.field)
			}
		})
	}
}

// TestKeyedChangeHistoryRequiresContract36 pins the floor of a cached task
// that reads the change history: a reader below 36 would key it without the
// history, so the manifest is stamped 36 and a lower stamp does not load. An
// uncached task that reads it keeps the stamp its other vocabulary requires.
func TestKeyedChangeHistoryRequiresContract36(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-tree-fact-input-binds-its-task", "a-workspace-cut-needs-a-workspace-git-input-and-cached-history-rung-36")
	disabled := false
	history := map[string]TaskInputPort{RuntimeInputChangeHistory: {From: TaskInputFromRuntime}}
	manifest := func(cache *TaskCachePolicy) *Manifest {
		return &Manifest{
			Name:     "@acme/history",
			Commands: map[string]CommandDefinition{"check": {Description: "Check.", Run: []PipelineStep{{ID: "check", Task: "check"}}}},
			Tasks:    map[string]TaskDefinition{"check": {Description: "Check.", Kind: "command", Command: "true", Inputs: history, Cache: cache}},
		}
	}
	cached := manifest(nil)
	if !DeclaresKeyedChangeHistory(cached) {
		t.Fatal("DeclaresKeyedChangeHistory = false for a cached task that reads the history")
	}
	if got := RequiredCLIContract(cached); got != protocolcli.KeyedChangeHistoryContract {
		t.Fatalf("RequiredCLIContract = %d, want %d", got, protocolcli.KeyedChangeHistoryContract)
	}
	cached.CLIContract = protocolcli.KeyedChangeHistoryContract
	if _, err := NegotiateManifest("putnami.extension.json", marshalManifest(t, cached)); err != nil {
		t.Fatalf("a cached history stamped 36 must load: %v", err)
	}
	cached.CLIContract = protocolcli.RuntimeToolchainSettingsContract
	m, err := NegotiateManifest("putnami.extension.json", marshalManifest(t, cached))
	if err == nil || m != nil {
		t.Fatalf("a cached history stamped %d loaded", protocolcli.RuntimeToolchainSettingsContract)
	}
	if !strings.Contains(err.Error(), "requires 36 for a cached task that reads the change history") {
		t.Errorf("error %q does not name the rung and its reason", err)
	}
	uncached := manifest(&TaskCachePolicy{Enabled: &disabled})
	if DeclaresKeyedChangeHistory(uncached) || RequiredCLIContract(uncached) >= protocolcli.KeyedChangeHistoryContract {
		t.Fatalf("an uncached task that reads the history raised the stamp to %d", RequiredCLIContract(uncached))
	}
}
