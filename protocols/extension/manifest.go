package extension

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	protocolcli "go.putnami.dev/protocol/cli"
	diag "go.putnami.dev/protocol/diagnostic"
)

// DeclaresContractSurface reports whether the manifest exposes anything the
// CLI ↔ extension contract governs: a command, a command group, a provider,
// an agent-content contribution, or a verb vocabulary.
//
// It is the loader's half of the package-time stamper's rule
// (gateAndStampManifestContract's manifestDeclaresContractSurface): a hook-only
// manifest — a framework package shipping a preBuild hook with `"commands": {}`
// — declares no flags, no exit-code surface, no providers and no agent content, so
// the packager deliberately leaves it UNSTAMPED. The stamper works on the raw
// JSON (it must gate a malformed surface such as `"providers": []` that never
// parses); here the manifest has already parsed, so the parsed shape is the
// same question asked of a document that survived decoding.
//
// Agent content and a verb vocabulary are surfaces even though they run
// nothing: each is exactly the part of a manifest an older reader would drop
// without a word, so an unstamped manifest that declares one must not load as
// if it were hook-only.
//
// Host hooks need no term of their own: a valid hostHooks member names a
// subcommand of the manifest's own command groups, which already count.
func DeclaresContractSurface(m *Manifest) bool {
	if m == nil {
		return false
	}
	return len(m.Commands) > 0 || len(m.CommandGroups) > 0 || DeclaresProviders(m) || m.DeclaresAgentContent() ||
		m.DeclaresVerbs()
}

// LoadManifest reads and parses a putnami.extension.json file, negotiating the
// manifest's declared cliContract against the contracts this CLI implements.
// See NegotiateManifest for the ladder.
func LoadManifest(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read extension manifest %s: %w", path, err)
	}
	return NegotiateManifest(path, data)
}

// NegotiateManifest parses manifest bytes read from path and negotiates the
// declared cliContract against protocol/cli.CurrentContract (the base) and
// protocol/cli.LatestContract (the highest this CLI reads).
//
// The ladder has two outcomes, and "adapt" is not one of them:
//
//   - contract HIGHER than LatestContract → hard error: a future contract is
//     never half-interpreted; the remedy is a newer putnami.
//   - contract from RequiredLoadContract up to LatestContract → enforce
//     strictly: the packager stamped compliance, so a reserved global-flag
//     shadow is a hard error, and so is, from ChangedFilesContract, an input
//     binding source the planner does not resolve, and, from
//     StepDependencyContract, a command dependency that is not command,
//     command~step, !command or ^command.
//   - contract absent (0) or below RequiredLoadContract → hard error naming
//     the fix. The stamp is what proves an extension speaks the contracts its
//     manifest relies on — the four that move together at 3 (task contract
//     v3, job context v2, runtime event protocol v2, lock format v2), the
//     session prerequisites of 4, and, for a manifest that declares agent
//     content, a verb vocabulary, command kinds, publish channels, a
//     provisioned toolchain candidate, input selectors, a group default that
//     takes positionals, a step that reads the run's changed files, host
//     hooks, a dependency on one step of another command or providers, the
//     additive contract 5, 9, 11, 12, 13, 14, 15, 16, 17, 18 or 19.
//     Loading a manifest stamped below that would run a task whose outputs
//     the scheduler cannot capture from a declaration, or accept agent
//     content a reader of its stamp never had to represent.
//
// A manifest that declares no contract surface at all is outside the ladder
// (DeclaresContractSurface): the packager never stamps one, so requiring a
// stamp from it would reject every hook-only framework package.
//
// The dependency rung (ExtensionDependenciesContract) is not negotiated here:
// it binds only a manifest whose dependencies the CLI follows, and that
// depends on where the manifest loaded from (CheckDependencyContract).
//
// The error return covers unparseable manifests and every contract mismatch;
// nothing recoverable is left, which is why there is no diagnostic return.
func NegotiateManifest(path string, data []byte) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse extension manifest %s: %w", path, err)
	}
	if err := refuseRemovedMembers(data); err != nil {
		return nil, fmt.Errorf("extension manifest %s: %w", path, err)
	}
	required := RequiredLoadContract(&m)
	switch {
	case m.CLIContract > protocolcli.LatestContract:
		return nil, fmt.Errorf("extension manifest %s requires a newer putnami (contract %d > %d)",
			path, m.CLIContract, protocolcli.LatestContract)
	case m.CLIContract >= required:
		// The selector rules run after the floor: a manifest stamped below
		// InputSelectorsContract that names a selector is refused for its
		// stamp, with the remedy that moves it.
		if diags := validateInputSelectors(&m); diag.HasErrors(diags) {
			return nil, fmt.Errorf("extension manifest %s: %s", path, formatDiagnostics(diags))
		}
		if diags := ValidateNoReservedFlagShadows(&m); diag.HasErrors(diags) {
			return nil, fmt.Errorf("extension manifest %s has reserved global flag shadows: %s", path, formatDiagnostics(diags))
		}
		// From ChangedFilesContract, every input binding names a source the
		// planner resolves.
		if m.CLIContract >= protocolcli.ChangedFilesContract {
			if diags := validateManifestBindingSources(&m); diag.HasErrors(diags) {
				return nil, fmt.Errorf("extension manifest %s: %s", path, formatDiagnostics(diags))
			}
		}
		// From StepDependencyContract, every command dependency is one the
		// planner reads.
		if m.CLIContract >= protocolcli.StepDependencyContract {
			if diags := validateManifestCommandDependencies(&m); diag.HasErrors(diags) {
				return nil, fmt.Errorf("extension manifest %s: %s", path, formatDiagnostics(diags))
			}
		}
		// From ArtifactInputsContract, every artifact input binds an output
		// the engine digests.
		if m.CLIContract >= protocolcli.ArtifactInputsContract {
			if diags := ValidateArtifactInputs(&m); diag.HasErrors(diags) {
				return nil, fmt.Errorf("extension manifest %s: %s", path, formatDiagnostics(diags))
			}
		}
		return &m, nil
	case !DeclaresContractSurface(&m):
		// Hook-only: nothing the contract governs, and nothing the packager
		// stamps. Loading it is not a tolerated downgrade — the contract simply
		// has no claim on this document.
		if diags := validateInputSelectors(&m); diag.HasErrors(diags) {
			return nil, fmt.Errorf("extension manifest %s: %s", path, formatDiagnostics(diags))
		}
		return &m, nil
	default:
		reason := ""
		switch {
		case required == protocolcli.EnvironmentContract:
			reason = " for its environment catalog or a setting or registries input"
		case required == protocolcli.KeyedChangeHistoryContract:
			reason = " for a cached task that reads the change history"
		case required == protocolcli.RecordedSkipContract:
			reason = " for a task that declares cache.recordsSkips"
		case required == protocolcli.RuntimeToolchainSettingsContract:
			reason = " for a runtime toolchain that declares its settings"
		case required == protocolcli.VerbSupervisorContract:
			reason = " for a verb that names its supervisor"
		case required == protocolcli.ArtifactInputsContract:
			reason = " for its artifact inputs"
		case required == protocolcli.ModuleGraphEdgesContract:
			reason = " for its module-graph edges"
		case required == protocolcli.SelectionFreeTaskContract:
			reason = " for a task that reads no run selection"
		case required == protocolcli.RuntimeEntriesContract:
			reason = " for its runtime entries"
		case required == protocolcli.ContextActivationContract:
			reason = " for a step activation on the project's type or on alternatives"
		case required == protocolcli.EmptiedFileOutputContract:
			reason = " for an emptied file output"
		case required == protocolcli.PromptHostHooksContract:
			reason = " for a host hook at the prompt or in the background"
		case required == protocolcli.ProviderMembersContract:
			reason = " for the members of its provider operations"
		case required == protocolcli.CommandLayerInputsContract:
			reason = " for a step that reads no command option layer"
		case required == protocolcli.DependencyClosureContract:
			reason = " for a dependency on a command across the dependency closure"
		case required == protocolcli.BuildGraphEdgesContract:
			reason = " for its build-graph edges"
		case required == protocolcli.UserScopeSkillsContract:
			reason = " for its user-scope skills"
		case required == protocolcli.ProviderContract:
			reason = " for its providers"
		case required == protocolcli.StepDependencyContract:
			reason = " for a dependency on one step of another command"
		case required == protocolcli.HostHooksContract:
			reason = " for its host hooks"
		case required == protocolcli.ChangedFilesContract:
			reason = " for a step that reads the run's changed files"
		case required == protocolcli.DefaultPositionalsContract:
			reason = " for a default subcommand that takes positionals"
		case required == protocolcli.InputSelectorsContract:
			reason = " for its input selectors"
		case required == protocolcli.ProvisionedToolchainContract:
			reason = " for its provisioned toolchain candidate"
		case required == protocolcli.PublishChannelsContract:
			reason = " for its publish channels"
		case required == protocolcli.CommandKindContract:
			reason = " for its command kinds"
		case required == protocolcli.SourceBoundCacheContract:
			reason = " for its source-bound cache policy"
		case required == protocolcli.VerbVocabularyContract && m.DeclaresVerbs():
			reason = " for its verb vocabulary"
		case m.DeclaresAgentContent():
			reason = " for its agent-content contribution"
		}
		return nil, fmt.Errorf(
			"extension manifest %s declares CLI contract %d but this putnami requires %d%s: "+
				"re-package the extension with putnami %d (or run `putnami extensions update` to pull a build that has been)",
			path, m.CLIContract, required, reason, required)
	}
}

func formatDiagnostics(diags []diag.Diagnostic) string {
	errors := diag.Errors(diags)
	parts := make([]string, 0, len(errors))
	for _, d := range errors {
		if d.Field != "" {
			parts = append(parts, fmt.Sprintf("%s: %s", d.Field, d.Message))
			continue
		}
		parts = append(parts, d.Message)
	}
	return strings.Join(parts, "; ")
}

// ExpandTemplateVars replaces template variables in a string.
//
// Supported variables:
//   - {workspaceRoot}  → workspace root path
//   - {projectRoot}    → project root path
//   - {extensionRoot}  → extension root path
//   - {outputRoot}     → output path (.putnami/out/<project>/~<command>/<step>)
//   - {cacheRoot}      → per-workspace mutable scratch path (.putnami/cache)
//
// The lifecycle primitives declare three context-specific tokens against the
// same syntax: {extensionRuntime}, {runtimeOutput}, and
// {invocationArtifactRoot} (runtime.go). The orchestrator supplies each only in
// the contexts that own it. They are deliberately absent from
// BuildTemplateVars: a generic task has neither a prepare destination nor an
// invocation-artifact relation.
func ExpandTemplateVars(s string, vars map[string]string) string {
	for k, v := range vars {
		s = strings.ReplaceAll(s, "{"+k+"}", v)
	}
	return s
}

// BuildTemplateVars builds the standard template variable map.
func BuildTemplateVars(workspaceRoot, projectRoot, extensionRoot, outputRoot string) map[string]string {
	return map[string]string{
		"workspaceRoot": workspaceRoot,
		"projectRoot":   projectRoot,
		"extensionRoot": extensionRoot,
		"outputRoot":    outputRoot,
		// cacheRoot is per-workspace mutable scratch, NOT the (now machine-global)
		// content-addressed store; see ResolveScratchRoot in the CLI store package.
		"cacheRoot": filepath.Join(workspaceRoot, ".putnami", "cache"),
	}
}

// removedMembers is the part of a manifest that names members the contract
// removed, so a manifest that still declares one is refused with its
// successor rather than silently loaded without it or refused as unknown.
type removedMembers struct {
	Workspace *struct {
		RootImpact json.RawMessage `json:"rootImpact"`
	} `json:"workspace"`
}

// refuseRemovedMembers refuses a manifest that declares a member the contract
// removed: workspace.rootImpact, which contract 41 named, gave way to the
// share digests of workspace.rootShares, which --impacted reads too. A
// manifest that does not decode is left to the caller's own parse.
func refuseRemovedMembers(data []byte) error {
	var removed removedMembers
	if json.Unmarshal(data, &removed) != nil || removed.Workspace == nil || removed.Workspace.RootImpact == nil {
		return nil
	}
	return errors.New("workspace.rootImpact was removed: list the root file in workspace.rootShares and answer the root-share call; " +
		"--impacted selects a project when its share of the file moved")
}
