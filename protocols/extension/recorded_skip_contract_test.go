package extension

import (
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
)

// recordedSkipManifest is a manifest whose one task declares the given cache
// policy and effects.
func recordedSkipManifest(deterministic, recordsSkips bool, effects ...string) *Manifest {
	enabled := true
	return &Manifest{
		Name:     "sample/recorded-skip",
		Commands: map[string]CommandDefinition{"build": {Run: []PipelineStep{{ID: "check", Task: "check"}}}},
		Tasks: map[string]TaskDefinition{"check": {
			Kind:     "command",
			Command:  "check",
			Cache:    &TaskCachePolicy{Enabled: &enabled, Deterministic: deterministic, RecordsSkips: recordsSkips},
			Declares: &TaskDeclaration{Effects: effects},
		}},
	}
}

// A task that records its skips marks the ones its key does not explain, so
// only a reader that never records a skip marked host-unsupported may load it:
// below contract 37 the manifest does not load.
func TestRequiredCLIContract_ATaskThatRecordsItsSkipsRequires37(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-task-that-records-its-skips-requires-rung-37",
		"a-task-that-records-its-skips-below-contract-37-does-not-load")
	with := recordedSkipManifest(true, true, EffectNetwork, EffectToolchainCache)
	if !DeclaresRecordedSkips(with) {
		t.Fatal("DeclaresRecordedSkips = false for a task that declares cache.recordsSkips")
	}
	if got := RequiredCLIContract(with); got != protocolcli.RecordedSkipContract {
		t.Fatalf("RequiredCLIContract = %d, want %d", got, protocolcli.RecordedSkipContract)
	}
	with.CLIContract = protocolcli.RecordedSkipContract
	if _, err := NegotiateManifest("putnami.extension.json", marshalManifest(t, with)); err != nil {
		t.Fatalf("a task that records its skips, stamped 37, must load: %v", err)
	}
	with.CLIContract = protocolcli.RuntimeToolchainSettingsContract
	m, err := NegotiateManifest("putnami.extension.json", marshalManifest(t, with))
	if err == nil || m != nil {
		t.Fatalf("a task that records its skips, stamped %d, loaded", protocolcli.RuntimeToolchainSettingsContract)
	}
	if !strings.Contains(err.Error(), "requires 37 for a task that declares cache.recordsSkips") {
		t.Errorf("error %q does not name the rung and its reason", err)
	}
}

// The rung is additive: a deterministic task that reaches the network without
// declaring recordsSkips, such as the Go build's describe and compile steps
// published at contract 34, keeps the stamp it had and still loads.
func TestRequiredCLIContract_ADeterministicNetworkTaskThatRecordsNoSkipKeepsItsStamp(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-task-that-records-its-skips-requires-rung-37",
		"a-deterministic-network-task-that-records-no-skip-keeps-its-stamp")
	for name, m := range map[string]*Manifest{
		"deterministic, network":     recordedSkipManifest(true, false, EffectNetwork, EffectToolchainCache),
		"deterministic, no network":  recordedSkipManifest(true, false, EffectToolchainCache),
		"network, not deterministic": recordedSkipManifest(false, false, EffectNetwork),
	} {
		if DeclaresRecordedSkips(m) {
			t.Errorf("%s: DeclaresRecordedSkips = true", name)
		}
		if got := RequiredCLIContract(m); got >= protocolcli.RecordedSkipContract {
			t.Errorf("%s: RequiredCLIContract = %d, want below %d", name, got, protocolcli.RecordedSkipContract)
		}
	}
	stamped := recordedSkipManifest(true, false, EffectNetwork, EffectToolchainCache)
	stamped.CLIContract = protocolcli.RuntimeToolchainSettingsContract
	if _, err := NegotiateManifest("putnami.extension.json", marshalManifest(t, stamped)); err != nil {
		t.Fatalf("a deterministic network task stamped %d must still load: %v", protocolcli.RuntimeToolchainSettingsContract, err)
	}
}

// recordsSkips without deterministic is a contradiction: the CLI records no
// skip of a task that is not deterministic.
func TestValidateTaskContracts_RecordsSkipsRequiresDeterministic(t *testing.T) {
	m := recordedSkipManifest(false, true, EffectNetwork)
	if !hasCode(ValidateTaskContracts(m), "effect-conflict") {
		t.Fatalf("recordsSkips without deterministic: diagnostics %v lack effect-conflict", ValidateTaskContracts(m))
	}
	if diags := ValidateTaskContracts(recordedSkipManifest(true, true, EffectNetwork)); hasCode(diags, "effect-conflict") {
		t.Fatalf("recordsSkips with deterministic reported a conflict: %v", diags)
	}
}
