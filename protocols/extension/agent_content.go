// Agent-content contribution: the optional `agentContent` section of an
// extension manifest.
//
// An extension may ship the instructions that belong to it — skills, worker
// profiles, references and helper scripts, projected onto every supported
// agent host — under the same resolved version as its commands and providers. The
// content is an agent-artifact tree (protocols/workspace agent-artifact
// manifest v1: `putnami.agent-artifact.json` plus the files it declares), so
// the CLI materializes it with the ownership rules it already applies to every
// agent artifact, and never with a second set.
//
// The section has two forms, and a manifest carries exactly one of them:
//
//   - AUTHORED: `source` names the extension-relative directory holding the
//     closed authoring layout (`skills/<name>/…`, `agents/<name>/…`). A local
//     extension is built from it on every run, and the package step builds
//     it into `path`.
//   - PACKAGED: `manifestSha256` binds the built tree under `path`. The
//     package step writes it, so the chain lock → extension manifest →
//     content manifest → file digests pins every byte the CLI may write to
//     the exact extension release that ships it.
//
// Declaring the section is additive vocabulary: the manifest must carry
// cliContract AgentContentContract (RequiredCLIContract), which a reader that
// predates the section refuses instead of loading the extension without its
// instructions.

package extension

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	protocolcli "go.putnami.dev/protocol/cli"
	diag "go.putnami.dev/protocol/diagnostic"
)

// AgentContentContribution is the manifest's `agentContent` section.
type AgentContentContribution struct {
	// Path is the extension-relative directory of the BUILT content tree: its
	// agent-artifact manifest and every file that manifest declares. It is
	// required in both forms, because the package step builds the authored
	// source into it.
	Path string `json:"path"`
	// Source is the extension-relative directory of the authoring layout
	// (`skills/`, `agents/`) the SDK builder turns into Path. Present only in
	// the authored form.
	Source string `json:"source,omitempty"`
	// ManifestSHA256 is the lowercase hex SHA-256 of the agent-artifact
	// manifest under Path. Present only in the packaged form; the package step
	// writes it.
	ManifestSHA256 string `json:"manifestSha256,omitempty"`
	// Supersedes names the agent-artifact identities this content replaces:
	// separately declared artifacts (registry or in-tree) whose workflows the
	// extension now ships itself. It is a statement by the extension's author:
	// a workspace that opts into this content while still declaring, or still
	// recording as installed, a superseded artifact is refused rather than
	// given two competing sets of instructions. Present in both forms; the
	// package step keeps it.
	Supersedes []string `json:"supersedes,omitempty"`
	// UserScope names the skills of the contribution that work in a
	// repository without a workspace. `putnami extensions install --user`
	// writes them, and only them, under the user's home; a workspace opt-in
	// ignores the list. It is the author's statement, present in both forms;
	// the package step keeps it and refuses a name the built content does not
	// ship as a skill.
	UserScope []string `json:"userScope,omitempty"`
}

// userScopeSkillFormat is the grammar of a skill name, as the authoring layout
// names a skill directory.
var userScopeSkillFormat = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// DeclaresUserScopeSkills reports whether the manifest's agent content names
// at least one user-scope skill, the vocabulary of
// protocolcli.UserScopeSkillsContract.
func DeclaresUserScopeSkills(m *Manifest) bool {
	return m.DeclaresAgentContent() && len(m.AgentContent.UserScope) > 0
}

// supersededNameFormat is the grammar of an agent-artifact identity a
// contribution may supersede: the registry name grammar extensions and
// artifacts share (@scope/name or name, lowercase letters, digits, hyphens).
var supersededNameFormat = regexp.MustCompile(`^(@[a-z0-9-]+/[a-z0-9-]+|[a-z0-9][a-z0-9-]*)$`)

// DeclaresAgentContent reports whether the manifest carries an agent-content
// section at all. An empty section counts: it is a declaration that says
// nothing, which validation rejects rather than treating as absent.
func (m *Manifest) DeclaresAgentContent() bool {
	return m != nil && m.AgentContent != nil
}

// Packaged reports whether the contribution is in its packaged form: a built
// tree bound by its manifest digest.
func (c AgentContentContribution) Packaged() bool {
	return c.ManifestSHA256 != ""
}

// RequiredCLIContract returns the lowest CLI contract whose vocabulary covers
// the manifest: RecordedSkipContract for a task that declares
// cache.recordsSkips, RuntimeToolchainSettingsContract for a runtime toolchain that
// declares settings, KeyedChangeHistoryContract for a cached task that declares
// the changeHistory runtime input, VerbSupervisorContract for a verb that names its supervisor,
// ArtifactInputsContract for a task input port that declares
// fold or a task output port that declares artifactExcludes,
// SelectionFreeTaskContract for a task that declares selection none,
// RuntimeEntriesContract for runtime entries, compiled inputs or a task that
// names a runtime entry, ContextActivationContract for a step activation that
// declares projectTypes or anyOf, EmptiedFileOutputContract for a file
// output that declares emptied, PromptHostHooksContract for a host hook at UserPromptSubmit or
// one that declares async, ProviderMembersContract for a provider operation
// that declares members, DependencyClosureContract for a command that depends on a
// command across its project's dependency closure, BuildGraphEdgesContract for
// a workspace adapter that declares buildGraphEdges, ModuleGraphEdgesContract for
// one that declares moduleGraphEdges, UserScopeSkillsContract for agent content that names
// user-scope skills, ProviderContract for a providers section, StepDependencyContract
// for a command that depends on one step of another command,
// HostHooksContract for a hostHooks member, ChangedFilesContract
// for a step that gates on or binds the run's changed files,
// DefaultPositionalsContract for a command group whose default subcommand
// declares positionals, ProvisionedToolchainContract for a runtime toolchain
// that declares a provisioned candidate, PublishChannelsContract for a task
// that declares the publish channels it serves, CommandKindContract for
// command or verb traits that declare a kind, a workload, rewritesSources or
// consumesReleaseSet, or a task's batchable policy that declares a kind or a
// phase, SourceBoundCacheContract for a task that declares cache.sourceBound,
// VerbVocabularyContract for a verb vocabulary, ExtensionDependenciesContract
// for extensionDependencies that name a registry extension,
// ReleaseBaselineInputContract for a task that declares the releaseBaseline
// runtime input, GitInputModeContract (the same rung) for a task that declares
// a `git:` file pattern, InputSelectorsContract for runtime.inputSelectors or a
// task file pattern that names an input selector, AgentContentContract for an
// agent-content contribution, CurrentContract otherwise. The highest rung
// wins.
//
// It is the stamp a packager writes on a put archive. A manifest stamped below
// it uses vocabulary its stamp does not cover; a manifest stamped at or above
// it (up to LatestContract) loads. LoadManifest enforces RequiredLoadContract,
// and the CLI adds the dependency rung for the manifests whose dependencies it
// follows (CheckDependencyContract).
func RequiredCLIContract(m *Manifest) int {
	required := RequiredLoadContract(m)
	if NamesRegistryDependency(m) {
		required = max(required, protocolcli.ExtensionDependenciesContract)
	}
	return required
}

// RequiredLoadContract is RequiredCLIContract without the dependency rung: the
// floor LoadManifest enforces whatever the manifest's origin, and the stamp an
// npm package carries. The dependency rung binds only a manifest loaded from
// the artifact store or a declared path (CheckDependencyContract).
func RequiredLoadContract(m *Manifest) int {
	required := protocolcli.CurrentContract
	if m.DeclaresAgentContent() {
		required = protocolcli.AgentContentContract
	}
	if m == nil {
		return required
	}
	for _, task := range m.Tasks {
		if declaresReleaseBaseline(task) {
			required = max(required, protocolcli.ReleaseBaselineInputContract)
		}
		if declaresGitInput(task) {
			required = max(required, protocolcli.GitInputModeContract)
		}
		if declaresSourceBound(task) {
			required = max(required, protocolcli.SourceBoundCacheContract)
		}
		if declaresPublishChannels(task) {
			required = max(required, protocolcli.PublishChannelsContract)
		}
		if task.ReadsNoSelection() {
			required = max(required, protocolcli.SelectionFreeTaskContract)
		}
	}
	// A vocabulary's default traits change plans wherever the manifest loads
	// from, so its rung is part of the load floor.
	if m.DeclaresVerbs() {
		required = max(required, protocolcli.VerbVocabularyContract)
	}
	if DeclaresCommandKinds(m) {
		required = max(required, protocolcli.CommandKindContract)
	}
	// A provisioned candidate resolves only in a reader that provisions the
	// pinned archive, whatever origin the manifest loads from.
	if DeclaresProvisionedToolchain(m) {
		required = max(required, protocolcli.ProvisionedToolchainContract)
	}
	// A selector expands only in a reader that asks the extension for it,
	// whatever origin the manifest loads from.
	if declaresInputSelectors(m) {
		required = max(required, protocolcli.InputSelectorsContract)
	}
	// A word reaches a positional default only in a reader that routes it
	// there, whatever origin the manifest loads from.
	if DeclaresDefaultPositionals(m) {
		required = max(required, protocolcli.DefaultPositionalsContract)
	}
	// A change gate and a context binding hold only in a reader that plans
	// and keys the step on the run's changed files, whatever origin the
	// manifest loads from.
	if DeclaresChangedFiles(m) {
		required = max(required, protocolcli.ChangedFilesContract)
	}
	// A host hook reaches the agent host only through a reader that writes
	// it, whatever origin the manifest loads from.
	if DeclaresHostHooks(m) {
		required = max(required, protocolcli.HostHooksContract)
	}
	// A dependency on one step plans its command only in a reader that reads
	// the step form, whatever origin the manifest loads from.
	if DeclaresStepDependency(m) {
		required = max(required, protocolcli.StepDependencyContract)
	}
	// A dependency across the dependency closure plans its command only in a
	// reader that reads the closure form, whatever origin the manifest loads
	// from.
	if DeclaresDependencyClosure(m) {
		required = max(required, protocolcli.DependencyClosureContract)
	}
	// A user-scope skill reaches the user's home only through a reader that
	// writes it, whatever origin the manifest loads from.
	if DeclaresUserScopeSkills(m) {
		required = max(required, protocolcli.UserScopeSkillsContract)
	}
	// A build-graph source passes the probe validation only of a reader that
	// knows it, whatever origin the manifest loads from.
	if DeclaresBuildGraphEdges(m) {
		required = max(required, protocolcli.BuildGraphEdgesContract)
	}
	// A module-graph source passes the probe validation only of a reader that
	// knows it, whatever origin the manifest loads from.
	if DeclaresModuleGraphEdges(m) {
		required = max(required, protocolcli.ModuleGraphEdgesContract)
	}
	// A provider is reached only through a reader that calls its operations,
	// whatever origin the manifest loads from.
	if DeclaresProviders(m) {
		required = max(required, protocolcli.ProviderContract)
	}
	// A step's command-layer opt-out parses and keys only in a reader that
	// knows the field, whatever origin the manifest loads from.
	if DeclaresCommandLayerInputs(m) {
		required = max(required, protocolcli.CommandLayerInputsContract)
	}
	// A provider operation's members reach a caller only through a reader
	// that accepts them in the operation's answers, whatever origin the
	// manifest loads from.
	if DeclaresProviderMembers(m) {
		required = max(required, protocolcli.ProviderMembersContract)
	}
	// A hook at the prompt, or one that runs in the background, reaches the
	// agent host only through a reader that accepts the event and writes the
	// hook in the background, whatever origin the manifest loads from.
	if DeclaresPromptHostHooks(m) {
		required = max(required, protocolcli.PromptHostHooksContract)
	}
	// A file output is emptied only by a reader that removes it, whatever
	// origin the manifest loads from.
	if DeclaresEmptiedFileOutput(m) {
		required = max(required, protocolcli.EmptiedFileOutputContract)
	}
	// A task runs its runtime entry only through a reader that expands
	// {extensionRuntime} to it, whatever origin the manifest loads from.
	if DeclaresRuntimeEntries(m) {
		required = max(required, protocolcli.RuntimeEntriesContract)
	}
	// A gate on the project's sources, its type or alternatives plans the
	// step only in a reader that evaluates it, whatever origin the manifest
	// loads from.
	if DeclaresContextActivation(m) {
		required = max(required, protocolcli.ContextActivationContract)
	}
	// A port that folds an artifact keys its consumer on the artifact, and a
	// `^step` binding of it plans its edges, only in a reader that reads them,
	// whatever origin the manifest loads from.
	if DeclaresArtifactInputs(m) {
		required = max(required, protocolcli.ArtifactInputsContract)
	}
	// A verb's supervisor takes the verb's invocation only in a reader that
	// hands it over, whatever origin the manifest loads from.
	if DeclaresVerbSupervisor(m) {
		required = max(required, protocolcli.VerbSupervisorContract)
	}
	// A toolchain's settings key its tasks only in a reader that runs them,
	// whatever origin the manifest loads from.
	if DeclaresRuntimeToolchainSettings(m) {
		required = max(required, protocolcli.RuntimeToolchainSettingsContract)
	}
	// A cached task keys the change history it reads only in a reader that
	// folds it, whatever origin the manifest loads from.
	if DeclaresKeyedChangeHistory(m) {
		required = max(required, protocolcli.KeyedChangeHistoryContract)
	}
	// A task that records its skips marks the ones its key does not explain,
	// and only a reader that leaves them unrecorded keeps its recorded skips
	// explained by its key, whatever origin the manifest loads from.
	if DeclaresRecordedSkips(m) {
		required = max(required, protocolcli.RecordedSkipContract)
	}
	// A catalogue closes and keys its tasks' environment, and a setting or
	// registries port keys a configured value, only in a reader that knows
	// them; an older reader would hand the tools the inherited environment
	// and key without the settings, whatever origin the manifest loads from.
	if DeclaresEnvironment(m) {
		required = max(required, protocolcli.EnvironmentContract)
	}
	return required
}

// DeclaresRecordedSkips reports whether the manifest uses the vocabulary of
// protocolcli.RecordedSkipContract: a task that declares cache.recordsSkips. A
// deterministic task that reaches the network without it keeps its stamp, so a
// manifest published before the contract still loads.
func DeclaresRecordedSkips(m *Manifest) bool {
	if m == nil {
		return false
	}
	for _, task := range m.Tasks {
		if task.Cache != nil && task.Cache.RecordsSkips {
			return true
		}
	}
	return false
}

// DeclaresRuntimeEntries reports whether the manifest uses the vocabulary of
// protocolcli.RuntimeEntriesContract: runtime entries, compiled inputs, or a
// task that names a runtime entry.
func DeclaresRuntimeEntries(m *Manifest) bool {
	if m == nil {
		return false
	}
	if m.Runtime != nil && (len(m.Runtime.Entries) > 0 || len(m.Runtime.CompiledInputs) > 0) {
		return true
	}
	for _, task := range m.Tasks {
		if task.RuntimeEntry != "" {
			return true
		}
	}
	return false
}

// DeclaresContextActivation reports whether a step activation of the manifest
// declares projectTypes or anyOf: the vocabulary of
// protocolcli.ContextActivationContract.
func DeclaresContextActivation(m *Manifest) bool {
	if m == nil {
		return false
	}
	for _, command := range m.Commands {
		for _, step := range command.Run {
			if step.Activation != nil && (len(step.Activation.ProjectTypes) > 0 || len(step.Activation.AnyOf) > 0) {
				return true
			}
		}
	}
	return false
}

// DeclaresEmptiedFileOutput reports whether a task of the manifest declares a
// file output emptied: the vocabulary of protocolcli.EmptiedFileOutputContract.
func DeclaresEmptiedFileOutput(m *Manifest) bool {
	if m == nil {
		return false
	}
	for _, task := range m.Tasks {
		if task.Declares == nil {
			continue
		}
		for _, output := range task.Declares.Outputs {
			if output.Emptied && output.Kind == OutputKindFile {
				return true
			}
		}
	}
	return false
}

// DeclaresCommandLayerInputs reports whether a pipeline step of the manifest
// declares commandLayerInputs, true or false: the vocabulary of
// protocolcli.CommandLayerInputsContract.
func DeclaresCommandLayerInputs(m *Manifest) bool {
	if m == nil {
		return false
	}
	for _, command := range m.Commands {
		for _, step := range command.Run {
			if step.CommandLayerInputs != nil {
				return true
			}
		}
	}
	return false
}

// DeclaresProvisionedToolchain reports whether a runtime toolchain of the
// manifest declares a candidate from RuntimeToolchainCandidateProvisioned, the
// vocabulary of protocolcli.ProvisionedToolchainContract.
func DeclaresProvisionedToolchain(m *Manifest) bool {
	if m == nil || m.Runtime == nil {
		return false
	}
	for _, toolchain := range m.Runtime.Toolchains {
		for _, candidate := range toolchain.Candidates {
			if candidate.From == RuntimeToolchainCandidateProvisioned {
				return true
			}
		}
	}
	return false
}

// DeclaresCommandKinds reports whether the manifest uses the vocabulary of
// protocolcli.CommandKindContract: command or verb traits that declare a
// kind, a workload, rewritesSources or consumesReleaseSet, or a task's
// batchable policy that declares a kind or a phase.
func DeclaresCommandKinds(m *Manifest) bool {
	if m == nil {
		return false
	}
	for _, command := range m.Commands {
		if command.Traits.DeclaresCommandKind() {
			return true
		}
	}
	for _, verb := range m.Verbs {
		if verb.Traits.DeclaresCommandKind() {
			return true
		}
	}
	for _, task := range m.Tasks {
		if task.Batchable.DeclaresCommandKind() {
			return true
		}
	}
	return false
}

// declaresPublishChannels reports whether a task's v3 declaration lists the
// publish channels it serves, which a publishing run reads to decide whether a
// project's declared channel has a publish step.
func declaresPublishChannels(task TaskDefinition) bool {
	return task.Declares != nil && len(task.Declares.PublishChannels) > 0
}

// declaresSourceBound reports whether a task declares the source-bound cache
// policy, whose entries the CLI stores and looks up at a key derived from the
// cache key and the project's source binding, so an entry serves only at the
// binding it was stored at.
func declaresSourceBound(task TaskDefinition) bool {
	return task.Cache != nil && task.Cache.SourceBound
}

// declaresGitInput reports whether a task selects files with a `git:` pattern
// in an input port or its cache key's files. An exclusion ("!git:…") selects
// nothing, so it does not count.
func declaresGitInput(task TaskDefinition) bool {
	isGitPattern := func(file string) bool { return strings.HasPrefix(file, "git:") }
	for _, input := range task.Inputs {
		if slices.ContainsFunc(input.Files, isGitPattern) {
			return true
		}
	}
	if task.Cache == nil || task.Cache.Key == nil {
		return false
	}
	key := task.Cache.Key
	return slices.ContainsFunc(key.Files, isGitPattern) || slices.ContainsFunc(key.WorkspaceFiles, isGitPattern) ||
		slices.ContainsFunc(key.ClosureFiles, isGitPattern)
}

// declaresReleaseBaseline reports whether a task keys on the releaseBaseline
// runtime input, through an input port or its cache key's runtime names.
func declaresReleaseBaseline(task TaskDefinition) bool {
	for name, input := range task.Inputs {
		if input.From == TaskInputFromRuntime && name == RuntimeInputReleaseBaseline {
			return true
		}
	}
	return task.Cache != nil && task.Cache.Key != nil && slices.Contains(task.Cache.Key.Runtime, RuntimeInputReleaseBaseline)
}

// ValidateAgentContent checks the agent-content section. It is inert for a
// manifest that declares none, so every manifest written before the section
// existed keeps its exact verdict.
//
// Every path is extension-relative and canonical: the CLI resolves Path and
// Source against the extension root, reads them as they are written, and
// refuses one that escapes the root or names the root itself.
func ValidateAgentContent(m *Manifest) []diag.Diagnostic {
	if !m.DeclaresAgentContent() {
		return nil
	}
	content := m.AgentContent
	const field = "agentContent"
	var diags []diag.Diagnostic

	pathOK := false
	if strings.TrimSpace(content.Path) == "" {
		diags = append(diags, diag.Errorf("required-field", field+".path",
			"agent content path is required: it names the directory that holds the built content"))
	} else if clean, err := NormalizeRelativePath(content.Path); err != nil {
		diags = append(diags, diag.Errorf("invalid-agent-content-path", field+".path",
			"invalid agent content path %q: %v", content.Path, err))
	} else if clean != content.Path {
		diags = append(diags, diag.Errorf("invalid-agent-content-path", field+".path",
			"agent content path %q must be written in canonical form %q", content.Path, clean))
	} else {
		pathOK = true
	}

	sourceOK := false
	if content.Source != "" {
		if clean, err := NormalizeRelativePath(content.Source); err != nil {
			diags = append(diags, diag.Errorf("invalid-agent-content-path", field+".source",
				"invalid agent content source %q: %v", content.Source, err))
		} else if clean != content.Source {
			diags = append(diags, diag.Errorf("invalid-agent-content-path", field+".source",
				"agent content source %q must be written in canonical form %q", content.Source, clean))
		} else {
			sourceOK = true
		}
	}
	if pathOK && sourceOK && pathsOverlap(content.Path, content.Source) {
		diags = append(diags, diag.Errorf("agent-content-overlap", field+".source",
			"agent content source %q and path %q overlap: the build writes path, so it must not contain or sit inside its own source",
			content.Source, content.Path))
	}

	if content.ManifestSHA256 != "" && !isLowerSHA256Hex(content.ManifestSHA256) {
		diags = append(diags, diag.Errorf("invalid-agent-content-digest", field+".manifestSha256",
			"agent content manifestSha256 %q must be 64 lowercase hex characters", content.ManifestSHA256))
	}
	diags = append(diags, validateSupersedes(m.Name, content.Supersedes)...)
	diags = append(diags, validateUserScope(content.UserScope)...)

	switch {
	case content.Source == "" && content.ManifestSHA256 == "":
		diags = append(diags, diag.Errorf("empty-agent-content", field,
			"an agent-content contribution names its authored source (source) or its built, digest-bound tree (manifestSha256); this one names neither"))
	case content.Source != "" && content.ManifestSHA256 != "":
		diags = append(diags, diag.Errorf("ambiguous-agent-content", field,
			"an agent-content contribution is either authored (source) or packaged (manifestSha256), never both: the package step replaces the source with the digest of what it built"))
	}
	return diags
}

// validateSupersedes checks the superseded identities: each one is a registry
// name, none repeats, and none is the extension itself — the extension's own
// name is already its content's identity, so superseding it would make one
// ownership record both the source and the target of a migration.
func validateSupersedes(extensionName string, names []string) []diag.Diagnostic {
	var diags []diag.Diagnostic
	seen := make(map[string]int, len(names))
	for index, name := range names {
		entry := "agentContent.supersedes." + strconv.Itoa(index)
		switch {
		case !supersededNameFormat.MatchString(name):
			diags = append(diags, diag.Errorf("invalid-agent-content-supersedes", entry,
				"superseded agent artifact %q must be a registry name (@scope/name or name: lowercase letters, digits and hyphens)", name))
		case name == strings.TrimSpace(extensionName):
			diags = append(diags, diag.Errorf("invalid-agent-content-supersedes", entry,
				"agent content cannot supersede its own extension %q: that name already identifies this content", name))
		}
		if first, dup := seen[name]; dup {
			diags = append(diags, diag.Errorf("invalid-agent-content-supersedes", entry,
				"superseded agent artifact %q repeats agentContent.supersedes.%d", name, first))
			continue
		}
		seen[name] = index
	}
	return diags
}

// validateUserScope checks the user-scope skill names: each one is a skill
// name and none repeats. Whether the content ships each skill is checked by the
// package step, which sees the files.
func validateUserScope(names []string) []diag.Diagnostic {
	var diags []diag.Diagnostic
	seen := make(map[string]int, len(names))
	for index, name := range names {
		entry := "agentContent.userScope." + strconv.Itoa(index)
		if !userScopeSkillFormat.MatchString(name) {
			diags = append(diags, diag.Errorf("invalid-agent-content-user-scope", entry,
				"user-scope skill %q must be a skill name: lowercase letters, digits and hyphens", name))
		}
		if first, dup := seen[name]; dup {
			diags = append(diags, diag.Errorf("invalid-agent-content-user-scope", entry,
				"user-scope skill %q repeats agentContent.userScope.%d", name, first))
			continue
		}
		seen[name] = index
	}
	return diags
}

// pathsOverlap reports whether two canonical relative paths are equal or one
// contains the other.
func pathsOverlap(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// isLowerSHA256Hex reports whether value is a bare 64-character lowercase hex
// digest, the shape lockfile digests and agent-artifact manifests use.
func isLowerSHA256Hex(value string) bool {
	if len(value) != 64 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
