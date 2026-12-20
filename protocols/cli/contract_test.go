package cli

import (
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// TestCurrentContract_Pinned keeps the contract version intentional: bumping it
// requires updating this test, the changelog block on the constant, and — since
// contract 3 replaced adaptation with rejection — shipping the migration that
// moves an extension onto the new contract.
func TestCurrentContract_Pinned(t *testing.T) {
	spectest.Proves(t, "cli/machine-contract", "reserved-flags-and-the-extension-contract", "the-extension-contract-only-moves-forward")
	if CurrentContract != 4 {
		t.Fatalf("CurrentContract = %d, want 4 — a bump must ship the migration for contract N-1 and update the changelog on the constant", CurrentContract)
	}
}

// TestCurrentContract_OnlyMovesForward pins the floor: contract 0 is reserved
// for manifests without a cliContract field (the pre-registry world), so the
// constant can never regress to it.
func TestCurrentContract_OnlyMovesForward(t *testing.T) {
	spectest.Proves(t, "cli/machine-contract", "reserved-flags-and-the-extension-contract", "the-extension-contract-only-moves-forward")
	if CurrentContract < 1 {
		t.Fatalf("CurrentContract = %d; the contract version only moves forward (>= 1)", CurrentContract)
	}
}

// The additive rungs leave the base stamp unchanged; a reader before each
// rung rejects only manifests that declare that rung's vocabulary.
func TestAdditiveContractsAreOrdered(t *testing.T) {
	spectest.Proves(t, "cli/machine-contract", "reserved-flags-and-the-extension-contract", "the-extension-contract-only-moves-forward")
	if AgentContentContract != 5 {
		t.Fatalf("AgentContentContract = %d, want 5", AgentContentContract)
	}
	if AgentContentContract != CurrentContract+1 {
		t.Fatalf("AgentContentContract = %d, want CurrentContract+1 (%d): a base-contract reader must see it as newer",
			AgentContentContract, CurrentContract+1)
	}
	// Rung 6 named the go-embed selectors the CLI expanded itself; rung 14
	// retires it, and its number stays taken.
	if ReleaseBaselineInputContract != AgentContentContract+2 ||
		ExtensionDependenciesContract != ReleaseBaselineInputContract+1 ||
		VerbVocabularyContract != ExtensionDependenciesContract+1 ||
		SourceBoundCacheContract != VerbVocabularyContract+1 ||
		CommandKindContract != SourceBoundCacheContract+1 ||
		PublishChannelsContract != CommandKindContract+1 ||
		ProvisionedToolchainContract != PublishChannelsContract+1 ||
		InputSelectorsContract != ProvisionedToolchainContract+1 ||
		DefaultPositionalsContract != InputSelectorsContract+1 ||
		ChangedFilesContract != DefaultPositionalsContract+1 ||
		HostHooksContract != ChangedFilesContract+1 ||
		StepDependencyContract != HostHooksContract+1 || ProviderContract != StepDependencyContract+1 ||
		UserScopeSkillsContract != ProviderContract+1 || BuildGraphEdgesContract != UserScopeSkillsContract+1 ||
		DependencyClosureContract != BuildGraphEdgesContract+1 ||
		CommandLayerInputsContract != DependencyClosureContract+1 ||
		ProviderMembersContract != CommandLayerInputsContract+1 ||
		PromptHostHooksContract != ProviderMembersContract+1 ||
		ToolchainProbeSelfContract != PromptHostHooksContract+1 ||
		EmptiedFileOutputContract != ToolchainProbeSelfContract+1 ||
		ContextActivationContract != EmptiedFileOutputContract+1 || RuntimeEntriesContract != ContextActivationContract+1 ||
		SelectionFreeTaskContract != RuntimeEntriesContract+1 ||
		ModuleGraphEdgesContract != SelectionFreeTaskContract+1 || ArtifactInputsContract != ModuleGraphEdgesContract+1 ||
		VerbSupervisorContract != ArtifactInputsContract+1 ||
		RuntimeToolchainSettingsContract != VerbSupervisorContract+1 ||
		ExtensionPinsContract != RuntimeToolchainSettingsContract+1 ||
		KeyedChangeHistoryContract != ExtensionPinsContract+1 || RecordedSkipContract != KeyedChangeHistoryContract+1 ||
		NestedProjectInputsContract != RecordedSkipContract+1 || DeclaredDependenciesContract != NestedProjectInputsContract+1 ||
		EnvironmentContract != DeclaredDependenciesContract+1 ||
		RootSharesContract != EnvironmentContract+2 || ToolchainSettingsWitnessContract != RootSharesContract+1 ||
		BatchPeersContract != ToolchainSettingsWitnessContract+1 || LatestContract != BatchPeersContract {
		t.Fatalf("additive contract ladder = base %d, agent %d, release baseline %d, dependencies %d, verbs %d, source-bound cache %d, command kinds %d, publish channels %d, provisioned toolchain %d, input selectors %d, default positionals %d, changed files %d, host hooks %d, step dependency %d, providers %d, user-scope skills %d, build-graph edges %d, dependency closure %d, command layer inputs %d, provider members %d, prompt host hooks %d, toolchain probe self %d, emptied file outputs %d, context activation %d, runtime entries %d, selection-free tasks %d, module-graph edges %d, artifact inputs %d, verb supervisor %d, toolchain settings %d, extension pins %d, keyed change history %d, recorded skip %d, nested project inputs %d, declared dependencies %d, environment %d, root shares %d, settings witness %d, batch peers %d, latest %d",
			CurrentContract, AgentContentContract, ReleaseBaselineInputContract,
			ExtensionDependenciesContract, VerbVocabularyContract, SourceBoundCacheContract, CommandKindContract,
			PublishChannelsContract, ProvisionedToolchainContract, InputSelectorsContract, DefaultPositionalsContract,
			ChangedFilesContract, HostHooksContract, StepDependencyContract, ProviderContract, UserScopeSkillsContract, BuildGraphEdgesContract, DependencyClosureContract, CommandLayerInputsContract, ProviderMembersContract, PromptHostHooksContract, ToolchainProbeSelfContract, EmptiedFileOutputContract, ContextActivationContract, RuntimeEntriesContract, SelectionFreeTaskContract, ModuleGraphEdgesContract, ArtifactInputsContract, VerbSupervisorContract, RuntimeToolchainSettingsContract, ExtensionPinsContract, KeyedChangeHistoryContract, RecordedSkipContract, NestedProjectInputsContract, DeclaredDependenciesContract, EnvironmentContract, RootSharesContract, ToolchainSettingsWitnessContract, BatchPeersContract, LatestContract)
	}
	// Rung 39 names two task-declaration members that one CLI release added
	// together.
	if SourceMutationParamContract != DeclaredDependenciesContract || DeclaredRewritesContract != DeclaredDependenciesContract {
		t.Fatalf("SourceMutationParamContract = %d, DeclaredRewritesContract = %d, want the rung of DeclaredDependenciesContract %d", SourceMutationParamContract, DeclaredRewritesContract, DeclaredDependenciesContract)
	}
	// Rung 7 names two meanings that one CLI release added together.
	if GitInputModeContract != ReleaseBaselineInputContract {
		t.Fatalf("GitInputModeContract = %d, want rung %d with the release baseline", GitInputModeContract, ReleaseBaselineInputContract)
	}
}
