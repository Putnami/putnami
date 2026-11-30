package job

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	cliproto "go.putnami.dev/protocol/cli"
	diag "go.putnami.dev/protocol/diagnostic"
)

// contextPresence is strict-parser state for optional lifecycle members whose
// Go zero values erase absent vs empty/null. Programmatically built Context
// values remain supported by combining these bits with their non-zero values.
type contextPresence struct {
	workspaceOptions         bool
	extensionRuntimePath     bool
	extensionCacheRoot       bool
	projectMetadata          bool
	projectType              bool
	projectDependencyClosure bool
	projectTags              bool
	projectGeneratedFrom     bool
	invocation               bool
	selection                bool
	workspaceProjects        bool
	userScope                bool
	invocationDir            bool
	workspaceWarnings        bool
	supervisor               bool
	supervisorSets           [3]bool
	tree                     bool
	treeTrackedFiles         bool
	treeIgnoredDirectories   bool
	treeCandidateFiles       bool
	treeCandidateDirectories bool
}

// supervisorVerbFormat is the command-name grammar a supervised verb follows.
var supervisorVerbFormat = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// v2 validation rules. Validate (strict.go) checks every document against the
// v1 requirements — those are unchanged and still apply at v2 — and then calls
// validateVersioned for the version-scoped ones below.

// Job context error codes for the version-scoped failures.
const (
	// ErrorCodeInvalidVersion marks a protocolVersion this package cannot read.
	ErrorCodeInvalidVersion = "job.invalid_version"
	// ErrorCodeUnexpectedField marks a member the document's version forbids.
	ErrorCodeUnexpectedField = "job.unexpected_field"
	// ErrorCodeInvalidValue marks a member with the right type and a disallowed
	// value.
	ErrorCodeInvalidValue = "job.invalid_value"
	// ErrorCodeInvalidKey marks an identity key that disagrees with the
	// structured identity it is derived from.
	ErrorCodeInvalidKey = "job.invalid_key"
	// ErrorCodeInvalidMetadata marks a namespaced project-metadata block whose
	// key or shape the contract does not allow.
	ErrorCodeInvalidMetadata = "job.invalid_metadata"
)

// validateVersioned applies the rules that depend on the document's version.
//
// The shape of these rules is what keeps v2 additive: a v1 document (no
// protocolVersion member) is checked exactly as before and cannot carry a v2
// member, while a v2 document must carry the identity that makes it v2. There
// is no in-between state where a reader has to guess which contract it holds.
func validateVersioned(ctx *Context) []diag.Diagnostic {
	var diags []diag.Diagnostic

	switch ctx.ContextVersion() {
	case ProtocolVersion:
		// A v1 document that carries v2 members is ambiguous: a v1 consumer
		// would ignore them and a v2 consumer would trust them, so the two
		// would disagree about the same bytes.
		if ctx.presence.workspaceOptions || ctx.Workspace.Options != nil {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "workspace.options",
				"workspace.options requires protocolVersion %d", ProtocolVersion2))
		}
		if ctx.Identity != nil {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "identity",
				"identity requires protocolVersion %d", ProtocolVersion2))
		}
		if ctx.Staging != nil {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "staging",
				"staging requires protocolVersion %d", ProtocolVersion2))
		}
		if ctx.presence.extensionRuntimePath || ctx.Extension.RuntimePath != "" {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "extension.runtimePath",
				"extension.runtimePath requires protocolVersion %d", ProtocolVersion2))
		}
		if ctx.presence.extensionCacheRoot || ctx.Extension.CacheRoot != "" {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "extension.cacheRoot",
				"extension.cacheRoot requires protocolVersion %d", ProtocolVersion2))
		}
		if ctx.presence.projectMetadata || ctx.Project.Metadata != nil {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "project.metadata",
				"project.metadata requires protocolVersion %d", ProtocolVersion2))
		}
		if ctx.presence.projectType || ctx.Project.Type != "" {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "project.type",
				"project.type requires protocolVersion %d", ProtocolVersion2))
		}
		if ctx.presence.projectDependencyClosure || ctx.Project.DependencyClosure != nil {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "project.dependencyClosure",
				"project.dependencyClosure requires protocolVersion %d", ProtocolVersion2))
		}
		// An empty list is a resolved answer, so a v1 document may not carry
		// it either.
		if ctx.presence.projectTags || ctx.Project.Tags != nil {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "project.tags",
				"project.tags requires protocolVersion %d", ProtocolVersion2))
		}
		if ctx.presence.projectGeneratedFrom || ctx.Project.GeneratedFrom != nil {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "project.generatedFrom",
				"project.generatedFrom requires protocolVersion %d", ProtocolVersion2))
		}
		if ctx.presence.invocation || ctx.Invocation != nil {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "invocation",
				"invocation requires protocolVersion %d", ProtocolVersion2))
		}
		if ctx.presence.selection || ctx.Selection != nil {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "selection",
				"selection requires protocolVersion %d", ProtocolVersion2))
		}
		if ctx.presence.workspaceProjects || ctx.WorkspaceProjects != nil {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "workspaceProjects",
				"workspaceProjects requires protocolVersion %d", ProtocolVersion2))
		}
		if ctx.presence.userScope || ctx.UserScope != nil {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "userScope",
				"userScope requires protocolVersion %d", ProtocolVersion2))
		}
		if ctx.presence.invocationDir || ctx.InvocationDir != "" {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "invocationDir",
				"invocationDir requires protocolVersion %d", ProtocolVersion2))
		}
		if ctx.presence.workspaceWarnings || ctx.WorkspaceWarnings != nil {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "workspaceWarnings",
				"workspaceWarnings requires protocolVersion %d", ProtocolVersion2))
		}
		if ctx.presence.supervisor || ctx.Supervisor != nil {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "supervisor",
				"supervisor requires protocolVersion %d", ProtocolVersion2))
		}
		if ctx.presence.tree || ctx.Tree != nil {
			diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField, "tree",
				"tree requires protocolVersion %d", ProtocolVersion2))
		}
		// The v2-only members of ProjectRef are v2-only for the same reason as
		// every member above, and the cost of getting it wrong is concrete: a
		// v1 consumer ignores `sourceName` and renames the manifest anyway,
		// while a v2 consumer reads it and declines — the two disagree about the
		// same bytes, and the disagreement is a workspace-wide rename that
		// orphans every sibling reference to the old name. `version` splits the
		// same way: a v1 consumer resolves a package reference by name alone
		// where a v2 consumer resolves it by name AND version, so the two answer
		// a package-scoped selector differently. Only
		// project.dependencyClosure carries the other ProjectRef, and that
		// member is already v2-only, so this loop is the whole surface.
		// `dependencies` splits the same way once more, and with the widest
		// consequence of the three: a v1 consumer sees no edges and reports no
		// undeclared dependency, while a v2 consumer sees them and fails the run.
		// `config` can carry a reviewed featureAuthority answer; ignoring it makes
		// a v1 consumer report a completeness gap a v2 consumer suppresses.
		// `type` splits a workload from a library: a v1 consumer reads every
		// reference as unclassified and acts on a library a v2 consumer skips.
		// `runsWith` splits a composition: a v1 consumer composes a workload
		// alone that a v2 consumer composes with its providers.
		for i, project := range ctx.SelectedProjects {
			for _, member := range []struct {
				name  string
				value string
			}{
				{"sourceName", project.SourceName},
				{"version", project.Version},
				{"type", project.Type},
			} {
				if member.value == "" {
					continue
				}
				diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField,
					fmt.Sprintf("selectedProjects[%d].%s", i, member.name),
					"selectedProjects[].%s requires protocolVersion %d", member.name, ProtocolVersion2))
			}
			if project.Dependencies != nil {
				diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField,
					fmt.Sprintf("selectedProjects[%d].dependencies", i),
					"selectedProjects[].dependencies requires protocolVersion %d", ProtocolVersion2))
			}
			if project.Config != nil {
				diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField,
					fmt.Sprintf("selectedProjects[%d].config", i),
					"selectedProjects[].config requires protocolVersion %d", ProtocolVersion2))
			}
			if project.Extensions != nil {
				diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField,
					fmt.Sprintf("selectedProjects[%d].extensions", i),
					"selectedProjects[].extensions requires protocolVersion %d", ProtocolVersion2))
			}
			if project.RunsWith != nil {
				diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField,
					fmt.Sprintf("selectedProjects[%d].runsWith", i),
					"selectedProjects[].runsWith requires protocolVersion %d", ProtocolVersion2))
			}
			if project.ModuleGraphDependencies != nil {
				diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField,
					fmt.Sprintf("selectedProjects[%d].moduleGraphDependencies", i),
					"selectedProjects[].moduleGraphDependencies requires protocolVersion %d", ProtocolVersion2))
			}
			if project.BoundProvider != "" {
				diags = append(diags, diag.Errorf(ErrorCodeUnexpectedField,
					fmt.Sprintf("selectedProjects[%d].boundProvider", i),
					"selectedProjects[].boundProvider requires protocolVersion %d", ProtocolVersion2))
			}
		}
	case ProtocolVersion2:
		diags = append(diags, validateWorkspaceOptions(
			ctx.Workspace.Options, ctx.presence.workspaceOptions)...)
		diags = append(diags, validateIdentity(ctx.Identity)...)
		if ctx.Staging != nil {
			diags = append(diags, validateStaging(ctx.Staging)...)
		}
		diags = append(diags, validateExtensionPaths(
			&ctx.Extension,
			ctx.presence.extensionRuntimePath,
			ctx.presence.extensionCacheRoot,
		)...)
		diags = append(diags, validateProjectMetadata(ctx.Project.Metadata, ctx.presence.projectMetadata)...)
		diags = append(diags, validateDependencyClosure(
			ctx.Project.DependencyClosure, ctx.presence.projectDependencyClosure)...)
		diags = append(diags, validateProjectTags(ctx.Project.Tags, ctx.presence.projectTags)...)
		diags = append(diags, validateGeneratedFrom(ctx.Project.GeneratedFrom, ctx.presence.projectGeneratedFrom)...)
		diags = append(diags, validateInvocation(ctx.Invocation, ctx.presence.invocation)...)
		diags = append(diags, validateUserScope(ctx.UserScope, ctx.presence.userScope)...)
		diags = append(diags, validateInvocationDir(ctx.InvocationDir, ctx.presence.invocationDir)...)
		diags = append(diags, validateWorkspaceWarnings(ctx.WorkspaceWarnings, ctx.presence.workspaceWarnings)...)
		diags = append(diags, validateSelection(ctx.Selection, ctx.presence.selection)...)
		diags = append(diags, validateSupervisor(ctx.Supervisor, ctx.presence.supervisor, ctx.presence.supervisorSets)...)
		diags = append(diags, validateTree(ctx.Tree, ctx.presence.tree, treeListings{
			tracked:              ctx.presence.treeTrackedFiles,
			ignored:              ctx.presence.treeIgnoredDirectories,
			candidates:           ctx.presence.treeCandidateFiles,
			candidateDirectories: ctx.presence.treeCandidateDirectories,
		})...)
		for i, project := range ctx.SelectedProjects {
			diags = append(diags, validateProjectRefConfig(
				fmt.Sprintf("selectedProjects[%d]", i), project.Config)...)
		}
		diags = append(diags, validateWorkspaceProjects(
			ctx.WorkspaceProjects, ctx.presence.workspaceProjects)...)
	default:
		diags = append(diags, diag.Errorf(ErrorCodeInvalidVersion, "protocolVersion",
			"unknown job context protocol version %d; this package reads %d and %d",
			ctx.ProtocolVersion, ProtocolVersion, ProtocolVersion2))
	}

	return diags
}

// validateWorkspaceOptions keeps extension-owned values raw while pinning the
// envelope every consumer relies on. A present options member is a non-null
// object whose named blocks are non-null objects. Names are sorted before
// diagnostics so invalid producer bytes have a deterministic report.
func validateWorkspaceOptions(options map[string]json.RawMessage, present bool) []diag.Diagnostic {
	present = present || options != nil
	if !present {
		return nil
	}
	if options == nil {
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, "workspace.options",
			"workspace.options must be omitted or contain a non-null object keyed by extension name")}
	}
	names := make([]string, 0, len(options))
	for name := range options {
		names = append(names, name)
	}
	sort.Strings(names)
	var diags []diag.Diagnostic
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "workspace.options",
				"workspace option keys are extension names and cannot be empty"))
			continue
		}
		var block map[string]json.RawMessage
		if err := json.Unmarshal(options[name], &block); err != nil || block == nil {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "workspace.options."+name,
				"workspace option block %q must be a non-null JSON object", name))
		}
	}
	return diags
}

// validateIdentity checks the typed task identity a v2 document must carry.
func validateIdentity(identity *TaskIdentity) []diag.Diagnostic {
	if identity == nil {
		return []diag.Diagnostic{diag.Errorf(ErrorCodeMissingField, "identity",
			"identity is required at protocolVersion %d", ProtocolVersion2)}
	}

	var diags []diag.Diagnostic
	require := func(field, value string) {
		if value == "" {
			diags = append(diags, diag.Errorf(
				ErrorCodeMissingField, field, "%s is required", field,
			))
		}
	}

	require("identity.project.id", identity.Project.ID)
	require("identity.project.name", identity.Project.Name)
	require("identity.task.name", identity.Task.Name)
	require("identity.task.command", identity.Task.Command)
	require("identity.task.kind", identity.Task.Kind)
	require("identity.provider.extension", identity.Provider.Extension)

	switch identity.Scope {
	case "":
		diags = append(diags, diag.Errorf(ErrorCodeMissingField, "identity.scope",
			"identity.scope is required"))
	case TaskScopeProject, TaskScopeWorkspace:
	default:
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "identity.scope",
			"invalid task scope %q; must be %q or %q",
			identity.Scope, TaskScopeProject, TaskScopeWorkspace))
	}

	// The key is a DERIVED view of the structured identity (protocols/cli).
	// A key that disagrees with its own fields is a contract violation, not an
	// alternative spelling: two consumers would join on two different values.
	switch {
	case identity.Key == "":
		diags = append(diags, diag.Errorf(ErrorCodeMissingField, "identity.key",
			"identity.key is required"))
	case identity.Key != identity.DerivedKey():
		diags = append(diags, diag.Errorf(ErrorCodeInvalidKey, "identity.key",
			"identity.key %q disagrees with the structured identity (%q)",
			identity.Key, identity.DerivedKey()))
	}

	return diags
}

// validateExtensionPaths checks the two v2 extension-owned directories.
//
// Both are OPTIONAL within v2 — an extension that declares no runtime section
// has no runtime path, and a producer that has not wired the cache root yet emits
// neither — but a member that IS present must be a usable absolute path. A
// relative one would resolve against whatever working directory the subprocess
// happened to inherit, which is the class of bug an absolute contract exists to
// remove.
func validateExtensionPaths(extension *Extension, runtimePathPresent, cacheRootPresent bool) []diag.Diagnostic {
	var diags []diag.Diagnostic
	for _, member := range []struct {
		field   string
		value   string
		present bool
	}{
		{"extension.runtimePath", extension.RuntimePath, runtimePathPresent || extension.RuntimePath != ""},
		{"extension.cacheRoot", extension.CacheRoot, cacheRootPresent || extension.CacheRoot != ""},
	} {
		if !member.present {
			continue
		}
		if strings.TrimSpace(member.value) == "" {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, member.field,
				"%s must be omitted or contain a non-empty absolute path", member.field))
			continue
		}
		if !isAbsolutePath(member.value) {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, member.field,
				"%s must be an absolute path, got %q", member.field, member.value))
		}
	}
	return diags
}

// validateProjectMetadata checks the namespaced provider metadata map.
//
// The namespace is the whole point: a key names the ONE extension that owns the
// block, so an empty or blank key would make the block ownerless and readable
// by anybody. Each block must be a JSON object, because a namespace whose value
// is a scalar cannot carry a provider's fields and would force every consumer
// to type-switch before it can decode its own data.
//
// Diagnostics come out in sorted key order, so two runs over one document are
// byte-identical.
func validateProjectMetadata(metadata map[string]json.RawMessage, present bool) []diag.Diagnostic {
	present = present || metadata != nil
	if !present {
		return nil
	}
	if metadata == nil {
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidMetadata, "project.metadata",
			"project.metadata must be omitted or contain a non-null object keyed by extension name")}
	}
	names := make([]string, 0, len(metadata))
	for name := range metadata {
		names = append(names, name)
	}
	sort.Strings(names)

	var diags []diag.Diagnostic
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidMetadata, "project.metadata",
				"project metadata keys are extension names; an empty key leaves the block unowned"))
			continue
		}
		var block map[string]json.RawMessage
		if err := json.Unmarshal(metadata[name], &block); err != nil || block == nil {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidMetadata, "project.metadata."+name,
				"project metadata for %q must be a JSON object", name))
		}
	}
	return diags
}

// validateDependencyClosure checks the resolved in-workspace dependency
// closure.
//
// Every entry must locate a project the same way a selected project does —
// name, workspace-relative path, absolute path — because a consumer resolves a
// closure member's files by joining them, and a member missing one of the three
// is a reference to nowhere. A PRESENT-but-null member is rejected for the same
// reason as an empty one elsewhere: the producer either resolved the closure or
// it did not, and null is neither answer.
//
// Diagnostics are emitted in closure order, which the producer states as
// canonical project-id order, so two runs over one document agree byte for byte.
func validateDependencyClosure(closure []ProjectRef, present bool) []diag.Diagnostic {
	present = present || closure != nil
	if !present {
		return nil
	}
	if closure == nil {
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, "project.dependencyClosure",
			"project.dependencyClosure must be omitted or contain a non-null array of project references")}
	}
	var diags []diag.Diagnostic
	for i, project := range closure {
		prefix := fmt.Sprintf("project.dependencyClosure[%d]", i)
		for _, member := range []struct {
			field string
			value string
		}{
			{prefix + ".name", project.Name},
			{prefix + ".path", project.Path},
			{prefix + ".fullPath", project.FullPath},
		} {
			if member.value == "" {
				diags = append(diags, diag.Errorf(ErrorCodeMissingField, member.field,
					"%s is required", member.field))
			}
		}
		diags = append(diags, validateProjectRefConfig(prefix, project.Config)...)
	}
	return diags
}

// validateProjectTags checks the project's resolved tags.
//
// The list is a set in one spelling, the form the orchestrator's task cache key
// holds: every tag is non-empty and carries no surrounding white space, and the
// list is sorted in byte order and free of duplicates. Order and repetition are
// not facts about a project. The white-space rule makes the duplicate rule
// checkable: " go" and "go" are one tag in two spellings.
//
// A PRESENT-but-null member is rejected for the same reason as everywhere else:
// the producer either resolved the tags or it did not, and null is neither
// answer. An empty array IS an answer — a project that resolves to no tags.
func validateProjectTags(tags []string, present bool) []diag.Diagnostic {
	present = present || tags != nil
	if !present {
		return nil
	}
	if tags == nil {
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, "project.tags",
			"project.tags must be omitted or contain a non-null array of tags; "+
				"a project with no tags is an empty array")}
	}
	var diags []diag.Diagnostic
	for i, tag := range tags {
		if tag == "" || strings.TrimSpace(tag) != tag {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, fmt.Sprintf("project.tags[%d]", i),
				"project.tags[%d] must be a non-empty tag with no surrounding white space, got %q", i, tag))
		}
	}
	for i := 1; i < len(tags); i++ {
		if tags[i-1] >= tags[i] {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "project.tags",
				"project.tags must be sorted and free of duplicates; %q precedes %q",
				tags[i-1], tags[i]))
			break
		}
	}
	return diags
}

// validateGeneratedFrom checks the project's resolved generation binding.
//
// A present member names a service and a known language: a task cannot
// generate a client for neither. A Go option on a TypeScript client is refused,
// as putnami.json refuses it, because a consumer would read it as a setting
// that changes the output. The contract path, when the orchestrator resolved
// one, is a clean workspace-relative slash path: a consumer joins it to the
// workspace root, so an absolute path or an escape would read a file outside
// the workspace. A PRESENT-but-null member is neither a client nor not one.
func validateGeneratedFrom(from *GeneratedFrom, present bool) []diag.Diagnostic {
	present = present || from != nil
	if !present {
		return nil
	}
	const field = "project.generatedFrom"
	if from == nil {
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, field,
			"%s must be omitted or contain a non-null object", field)}
	}
	var diags []diag.Diagnostic
	if strings.TrimSpace(from.Service) == "" {
		diags = append(diags, diag.Errorf(ErrorCodeMissingField, field+".service",
			"%s.service is required", field))
	}
	switch from.Language {
	case GeneratedLanguageGo:
		for i, operation := range from.OmitOperations {
			if strings.TrimSpace(operation) == "" {
				diags = append(diags, diag.Errorf(ErrorCodeInvalidValue,
					fmt.Sprintf("%s.omitOperations[%d]", field, i),
					"%s.omitOperations[%d] is blank; name an operation id", field, i))
			}
		}
	case GeneratedLanguageTypeScript:
		for _, option := range []struct {
			name string
			set  bool
		}{
			{"clientName", from.ClientName != ""},
			{"omitOperations", from.OmitOperations != nil},
			{"packageName", from.PackageName != ""},
		} {
			if option.set {
				diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, field+"."+option.name,
					"%s.%s is a Go option; a %s client carries none", field, option.name, GeneratedLanguageTypeScript))
			}
		}
	default:
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, field+".language",
			"%s.language is %q; want %q or %q", field, from.Language, GeneratedLanguageGo, GeneratedLanguageTypeScript))
	}
	if contract := from.ContractPath; contract != "" {
		if strings.Contains(contract, "\\") || path.IsAbs(contract) || path.Clean(contract) != contract ||
			contract == "." || contract == ".." || strings.HasPrefix(contract, "../") {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, field+".contractPath",
				"%s.contractPath must be a clean workspace-relative slash path, got %q", field, contract))
		}
	}
	switch digest := from.ContractSHA256; {
	case (digest == "") != (from.ContractPath == ""):
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, field+".contractSha256",
			"%s.contractSha256 is present exactly when contractPath is", field))
	case digest != "" && !isLowerHexSHA256(digest):
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, field+".contractSha256",
			"%s.contractSha256 must be 64 lowercase hex digits, got %q", field, digest))
	}
	return diags
}

// validateWorkspaceProjects checks the complete resolved workspace membership.
//
// Every entry must locate a project the way every other project reference in
// this contract does — name, workspace-relative path, absolute path — because a
// consumer opens a member's files by joining them.
//
// Two rules are stricter than the dependency closure's, and both come from what
// the member is FOR. An id is required: this listing exists so a consumer can
// decide whether an id named somewhere else (an architecture manifest, a design
// graph) is a real member, and an entry with no id cannot answer that question
// for itself. And the listing must be in sorted, duplicate-free id order,
// because a membership answer must be the same bytes for the same workspace no
// matter which run produced it — the identical rule selection.projects carries.
//
// A PRESENT-but-null member is rejected for the same reason as everywhere else:
// the producer either resolved the workspace or it did not, and null is neither
// answer. An empty array IS an answer — a workspace with no members.
func validateWorkspaceProjects(projects []ProjectRef, present bool) []diag.Diagnostic {
	present = present || projects != nil
	if !present {
		return nil
	}
	if projects == nil {
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, "workspaceProjects",
			"workspaceProjects must be omitted or contain a non-null array of project references")}
	}
	var diags []diag.Diagnostic
	for i, project := range projects {
		prefix := fmt.Sprintf("workspaceProjects[%d]", i)
		for _, member := range []struct {
			field string
			value string
		}{
			{prefix + ".id", project.ID},
			{prefix + ".name", project.Name},
			{prefix + ".path", project.Path},
			{prefix + ".fullPath", project.FullPath},
		} {
			if strings.TrimSpace(member.value) == "" {
				diags = append(diags, diag.Errorf(ErrorCodeMissingField, member.field,
					"%s is required", member.field))
			}
		}
		diags = append(diags, validateProjectRefConfig(prefix, project.Config)...)
		diags = append(diags, validateModuleGraphDependencies(prefix, project)...)
		diags = append(diags, validateBoundProvider(prefix, project, projects)...)
	}
	for i := 1; i < len(projects); i++ {
		if projects[i-1].ID >= projects[i].ID {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "workspaceProjects",
				"workspaceProjects must be sorted by id and free of duplicates; %q precedes %q",
				projects[i-1].ID, projects[i].ID))
			break
		}
	}
	return diags
}

// validateBoundProvider checks that a reference's bound provider is another
// member of the workspace: the orchestrator binds a client to a project it
// loaded, and never to the client itself.
func validateBoundProvider(prefix string, project ProjectRef, members []ProjectRef) []diag.Diagnostic {
	if project.BoundProvider == "" {
		return nil
	}
	field := prefix + ".boundProvider"
	if project.BoundProvider == project.ID {
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, field,
			"%s names the project itself", field)}
	}
	if !slices.ContainsFunc(members, func(member ProjectRef) bool { return member.ID == project.BoundProvider }) {
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, field,
			"%s names %q, which is no member of workspaceProjects", field, project.BoundProvider)}
	}
	return nil
}

// validateSupervisor checks the sets of a supervisor launch: a verb named
// like a command, and three non-null sets of non-blank project ids, each
// sorted and free of duplicates, with no selected project excluded. A
// present-but-null member, or set, is neither answer and is rejected.
func validateSupervisor(supervisor *Supervisor, present bool, setsPresent [3]bool) []diag.Diagnostic {
	present = present || supervisor != nil
	if !present {
		return nil
	}
	if supervisor == nil {
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, "supervisor",
			"supervisor must be omitted or contain a non-null object")}
	}
	var diags []diag.Diagnostic
	if !supervisorVerbFormat.MatchString(supervisor.Verb) {
		diags = append(diags, diag.Errorf(ErrorCodeMissingField, "supervisor.verb",
			"supervisor.verb is required: a command name of lowercase letters, digits and hyphens"))
	}
	for i, set := range []struct {
		name string
		ids  []string
	}{
		{"serveable", supervisor.Serveable},
		{"selected", supervisor.Selected},
		{"excluded", supervisor.Excluded},
	} {
		field := "supervisor." + set.name
		if set.ids == nil {
			if setsPresent[i] {
				diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, field,
					"%s must be an array of project ids, not null", field))
			} else {
				diags = append(diags, diag.Errorf(ErrorCodeMissingField, field, "%s is required", field))
			}
			continue
		}
		for j, id := range set.ids {
			if strings.TrimSpace(id) == "" || id != strings.TrimSpace(id) {
				diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, fmt.Sprintf("%s[%d]", field, j),
					"%s[%d] must be a project id", field, j))
				continue
			}
			if j > 0 && set.ids[j-1] >= id {
				diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, field,
					"%s must be sorted and free of duplicates; %q precedes %q", field, set.ids[j-1], id))
				break
			}
		}
	}
	for _, id := range supervisor.Excluded {
		if slices.Contains(supervisor.Selected, id) {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "supervisor.excluded",
				"supervisor.excluded names %q, which supervisor.selected also names", id))
			break
		}
	}
	return diags
}

// validateModuleGraphDependencies checks that a reference names its
// module-graph edges as a sorted, duplicate-free subset of its own
// dependencies: the member qualifies edges the reference already carries and
// never adds one.
func validateModuleGraphDependencies(prefix string, project ProjectRef) []diag.Diagnostic {
	field := prefix + ".moduleGraphDependencies"
	for i, id := range project.ModuleGraphDependencies {
		if i > 0 && project.ModuleGraphDependencies[i-1] >= id {
			return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, field,
				"%s must be sorted and free of duplicates; %q precedes %q",
				field, project.ModuleGraphDependencies[i-1], id)}
		}
		if !slices.Contains(project.Dependencies, id) {
			return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, field,
				"%s names %q, which is not one of the project's dependencies", field, id)}
		}
	}
	return nil
}

// validateProjectRefConfig keeps the raw workspace-protocol document raw while
// still enforcing the one wire invariant this contract owns: when present it
// is a non-null JSON object. The workspace protocol remains responsible for the
// object's member shapes and semantics.
func validateProjectRefConfig(prefix string, raw json.RawMessage) []diag.Diagnostic {
	if raw == nil {
		return nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, prefix+".config",
			"%s.config must be omitted or contain a non-null project-config object", prefix)}
	}
	return nil
}

// validateInvocation checks the restricted, non-secret path-delivery channel
// used by an invocation-scoped output lifecycle.
func validateInvocation(invocation *Invocation, present bool) []diag.Diagnostic {
	present = present || invocation != nil
	if !present {
		return nil
	}
	if invocation == nil {
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, "invocation",
			"invocation must be omitted or contain a non-null object")}
	}
	var diags []diag.Diagnostic
	if strings.TrimSpace(invocation.ID) == "" {
		diags = append(diags, diag.Errorf(ErrorCodeMissingField, "invocation.id",
			"invocation.id is required"))
	}
	switch {
	case strings.TrimSpace(invocation.ArtifactRoot) == "":
		diags = append(diags, diag.Errorf(ErrorCodeMissingField, "invocation.artifactRoot",
			"invocation.artifactRoot is required"))
	case !isAbsolutePath(invocation.ArtifactRoot):
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "invocation.artifactRoot",
			"invocation.artifactRoot must be an absolute path, got %q", invocation.ArtifactRoot))
	}
	return diags
}

// validateUserScope checks the member that marks a job run outside any
// workspace. A present member is a non-null object whose callerDir is an
// absolute path: a consumer starts from it, and a relative path would resolve
// against a directory the consumer cannot name.
func validateUserScope(scope *UserScope, present bool) []diag.Diagnostic {
	present = present || scope != nil
	if !present {
		return nil
	}
	if scope == nil {
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, "userScope",
			"userScope must be omitted or contain a non-null object")}
	}
	switch {
	case strings.TrimSpace(scope.CallerDir) == "":
		return []diag.Diagnostic{diag.Errorf(ErrorCodeMissingField, "userScope.callerDir",
			"userScope.callerDir is required")}
	case !isAbsolutePath(scope.CallerDir):
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, "userScope.callerDir",
			"userScope.callerDir must be an absolute path, got %q", scope.CallerDir)}
	}
	return nil
}

// validateInvocationDir checks the member that names where an interactive
// command was typed. A present member is an absolute path: a relative one would
// resolve against a directory the consumer cannot name, and an empty or null
// one is not an absent one.
func validateInvocationDir(dir string, present bool) []diag.Diagnostic {
	present = present || dir != ""
	if !present {
		return nil
	}
	switch {
	case strings.TrimSpace(dir) == "":
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, "invocationDir",
			"invocationDir must be omitted or an absolute path, got an empty value")}
	case !isAbsolutePath(dir):
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, "invocationDir",
			"invocationDir must be an absolute path, got %q", dir)}
	}
	return nil
}

// validateWorkspaceWarnings checks the warnings of an interactive launch's
// workspace load. A present member is a non-empty array, because a load that
// warned of nothing omits it, and each warning carries the non-empty code and
// message the result envelope's workspaceWarnings requires.
func validateWorkspaceWarnings(warnings []cliproto.WorkspaceWarning, present bool) []diag.Diagnostic {
	if !present && warnings == nil {
		return nil
	}
	if len(warnings) == 0 {
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, "workspaceWarnings",
			"workspaceWarnings must be omitted or a non-empty array")}
	}
	var diags []diag.Diagnostic
	for i, warning := range warnings {
		if strings.TrimSpace(warning.Code) == "" {
			diags = append(diags, diag.Errorf(ErrorCodeMissingField,
				fmt.Sprintf("workspaceWarnings[%d].code", i), "workspaceWarnings[].code is required"))
		}
		if strings.TrimSpace(warning.Message) == "" {
			diags = append(diags, diag.Errorf(ErrorCodeMissingField,
				fmt.Sprintf("workspaceWarnings[%d].message", i), "workspaceWarnings[].message is required"))
		}
	}
	return diags
}

// validateSelection checks the resolved project selection.
//
// The rules are the ones a consumer ACTS on, not decoration. A task reads
// `scoped` to decide whether its verdict may be reported for the whole
// workspace, and `emptyImpact` to tell "nothing changed" from "nothing
// matched"; a producer whose members disagree with each other would license a
// wrong conclusion in exactly the case the member exists to prevent. Sortedness
// is enforced for the reason every collection in this contract is sorted: the
// same flags over the same tree must produce the same bytes.
//
// Baseline and BaselineSource carry no rule beyond being meaningful only at
// SelectionModeImpacted. They are evidence about a resolution, not a claim
// about scope, and a producer that records the ref it measured against on
// another mode misleads nobody.
func validateSelection(selection *Selection, present bool) []diag.Diagnostic {
	present = present || selection != nil
	if !present {
		return nil
	}
	if selection == nil {
		return []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidValue, "selection",
			"selection must be omitted or contain a non-null object")}
	}

	var diags []diag.Diagnostic
	knownMode := false
	switch {
	case strings.TrimSpace(selection.Mode) == "":
		diags = append(diags, diag.Errorf(ErrorCodeMissingField, "selection.mode",
			"selection.mode is required"))
	default:
		for _, mode := range SelectionModes {
			if selection.Mode == mode {
				knownMode = true
				break
			}
		}
		if !knownMode {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "selection.mode",
				"invalid selection mode %q; must be one of %s",
				selection.Mode, strings.Join(SelectionModes, ", ")))
		}
	}

	// `scoped` is derivable from `mode` and must agree with it. Both travel
	// because the CLI's own resolved type carries both, and a consumer reads
	// whichever it needs; a document where they disagree tells two consumers two
	// different things about one run.
	if knownMode && selection.Scoped == (selection.Mode == SelectionModeAll) {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "selection.scoped",
			"selection.scoped is %t at mode %q; a narrowed run is scoped and %q is not",
			selection.Scoped, selection.Mode, SelectionModeAll))
	}

	if selection.ProjectIDs == nil {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "selection.projects",
			"selection.projects must be a non-null array of project ids; "+
				"an empty selection is an empty array"))
	}
	for i, id := range selection.ProjectIDs {
		if strings.TrimSpace(id) == "" {
			diags = append(diags, diag.Errorf(ErrorCodeMissingField,
				fmt.Sprintf("selection.projects[%d]", i), "selection.projects[%d] is required", i))
		}
	}
	for i := 1; i < len(selection.ProjectIDs); i++ {
		if selection.ProjectIDs[i-1] >= selection.ProjectIDs[i] {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "selection.projects",
				"selection.projects must be sorted and free of duplicates; %q precedes %q",
				selection.ProjectIDs[i-1], selection.ProjectIDs[i]))
			break
		}
	}

	// The release-set half is reported beside the whole selection, never
	// instead of it: a consumer subtracts one from the other to learn what the
	// session verified, and an id outside `projects` would make that
	// subtraction describe a project the run never planned.
	selected := make(map[string]struct{}, len(selection.ProjectIDs))
	for _, id := range selection.ProjectIDs {
		selected[id] = struct{}{}
	}
	for i, id := range selection.ReleaseSetProjects {
		if i > 0 && selection.ReleaseSetProjects[i-1] >= id {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "selection.releaseSetProjects",
				"selection.releaseSetProjects must be sorted and free of duplicates; %q precedes %q",
				selection.ReleaseSetProjects[i-1], id))
			break
		}
	}
	for _, id := range selection.ReleaseSetProjects {
		if _, planned := selected[id]; !planned {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "selection.releaseSetProjects",
				"selection.releaseSetProjects names %q, which selection.projects does not select; "+
					"the release-set half is always a subset of what the run plans", id))
			break
		}
	}

	diags = append(diags, validateSelectionReuse(selection)...)

	if selection.EmptyImpact {
		if selection.Mode != SelectionModeImpacted {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "selection.emptyImpact",
				"selection.emptyImpact is the %q no-op and cannot be reported at mode %q",
				SelectionModeImpacted, selection.Mode))
		}
		if len(selection.ProjectIDs) > 0 {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "selection.emptyImpact",
				"selection.emptyImpact is set beside %d selected projects; "+
					"the no-op selects nothing", len(selection.ProjectIDs)))
		}
	}

	return diags
}

// validateSelectionReuse checks the reuse block: every member names what a
// reader needs to find the artifact again, and the list is sorted and free of
// duplicates by (ecosystem, coordinate), the member identity, so the same plan
// produces the same bytes. An empty list is refused, because the block exists
// only when something was reused.
func validateSelectionReuse(selection *Selection) []diag.Diagnostic {
	reuse := selection.Reuse
	if reuse == nil {
		return nil
	}
	var diags []diag.Diagnostic
	if strings.TrimSpace(reuse.Channel) == "" {
		diags = append(diags, diag.Errorf(ErrorCodeMissingField, "selection.reuse.channel",
			"selection.reuse.channel is required"))
	}
	if strings.TrimSpace(reuse.Head) == "" {
		diags = append(diags, diag.Errorf(ErrorCodeMissingField, "selection.reuse.head",
			"selection.reuse.head is required"))
	}
	switch {
	case reuse.SourceRevision == "":
		diags = append(diags, diag.Errorf(ErrorCodeMissingField, "selection.reuse.sourceRevision",
			"selection.reuse.sourceRevision is required"))
	case !isReleaseSourceRevision(reuse.SourceRevision):
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "selection.reuse.sourceRevision",
			"selection.reuse.sourceRevision %q is not a full 40-hex lowercase commit revision", reuse.SourceRevision))
	}
	if len(reuse.Members) == 0 {
		diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "selection.reuse.members",
			"selection.reuse.members must name at least one member; a session that reused nothing reports no reuse block"))
	}
	for i, member := range reuse.Members {
		for _, field := range []struct{ name, value string }{
			{"ecosystem", member.Ecosystem}, {"coordinate", member.Coordinate}, {"version", member.Version},
		} {
			if strings.TrimSpace(field.value) == "" {
				diags = append(diags, diag.Errorf(ErrorCodeMissingField,
					fmt.Sprintf("selection.reuse.members[%d].%s", i, field.name),
					"selection.reuse.members[%d].%s is required", i, field.name))
			}
		}
		if i == 0 {
			continue
		}
		previous := reuse.Members[i-1]
		if previous.Ecosystem > member.Ecosystem ||
			(previous.Ecosystem == member.Ecosystem && previous.Coordinate >= member.Coordinate) {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, "selection.reuse.members",
				"selection.reuse.members must be sorted by ecosystem then coordinate and free of duplicates; %s/%s precedes %s/%s",
				previous.Ecosystem, previous.Coordinate, member.Ecosystem, member.Coordinate))
			break
		}
	}
	return diags
}

// isReleaseSourceRevision reports whether value is a full commit revision as a
// release-set member records one: 40 lowercase hex characters
// (protocols/distribution sourceRevision).
func isReleaseSourceRevision(value string) bool {
	if len(value) != 40 {
		return false
	}
	for i := 0; i < len(value); i++ {
		if b := value[i]; (b < '0' || b > '9') && (b < 'a' || b > 'f') {
			return false
		}
	}
	return true
}

// validateStaging checks the task-owned staging tree.
func validateStaging(staging *Staging) []diag.Diagnostic {
	var diags []diag.Diagnostic

	requireAbs := func(field, value string) bool {
		if value == "" {
			diags = append(diags, diag.Errorf(ErrorCodeMissingField, field,
				"%s is required", field))
			return false
		}
		if !isAbsolutePath(value) {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, field,
				"%s must be an absolute path, got %q", field, value))
			return false
		}
		return true
	}

	rootOK := requireAbs("staging.root", staging.Root)

	type stagingRoot struct {
		field string
		value string
	}
	roots := []stagingRoot{
		{"staging.project", staging.Project},
		{"staging.workspace", staging.Workspace},
		{"staging.commandOutput", staging.CommandOutput},
	}

	valid := make([]stagingRoot, 0, len(roots))
	for _, root := range roots {
		if !requireAbs(root.field, root.value) {
			continue
		}
		// Task-owned means exactly this: everything the task stages is inside
		// the one directory the orchestrator can capture or discard whole.
		if rootOK && !pathUnder(staging.Root, root.value) {
			diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, root.field,
				"%s (%q) must be inside staging.root (%q)",
				root.field, root.value, staging.Root))
			continue
		}
		valid = append(valid, root)
	}

	// The task contract's "one owner per output" rule holds across roots only
	// because two roots are two different directories. Staging that resolved
	// two roots to the same tree would let two declared outputs collide without
	// either declaration being wrong.
	for i := 0; i < len(valid); i++ {
		for j := i + 1; j < len(valid); j++ {
			if pathsOverlap(valid[i].value, valid[j].value) {
				diags = append(diags, diag.Errorf(ErrorCodeInvalidValue, valid[j].field,
					"%s (%q) overlaps %s (%q); staging roots must be distinct trees",
					valid[j].field, valid[j].value, valid[i].field, valid[i].value))
			}
		}
	}

	return diags
}

// isLowerHexSHA256 reports whether value is a sha256 digest in lowercase hex.
func isLowerHexSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}
