package cachekey

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extproto "go.putnami.dev/protocol/extension"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/releaseset"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/machineprobe"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/store"
)

// TaskRuntimeIdentity resolves the ambient runtime facts a task DECLARED as
// cache-key inputs into `name=value` pairs.
//
// Only declared names are resolved, and only names the CLI knows how to answer:
// an unrecognized runtime input contributes nothing rather than an empty value,
// because a placeholder would silently claim the key covers something it does
// not. `extensionVersion` resolves to nothing on purpose — every key already
// names the extension's implementation, by its version or by the digest that
// replaces it, and answering the version here would move, at every build
// stamp, the keys that digest keeps stable. `releaseBaseline` reads git and can
// fail, so releaseBaselineIdentity resolves it beside this function.
//
// The result feeds CacheKey.RuntimeIdentity, which is hashed only when
// non-empty, so a task that declares no runtime input keeps its exact key.
func TaskRuntimeIdentity(job *jobmodel.ScheduledJob) []string {
	if job == nil || job.JobDef == nil ||
		job.JobDef.TaskCachePolicy == nil || job.JobDef.TaskCachePolicy.Key == nil {
		return nil
	}
	var identity []string
	for _, name := range job.JobDef.TaskCachePolicy.Key.Runtime {
		if name == extproto.RuntimeInputHostPlatform {
			identity = append(identity, name+"="+machineprobe.HostPlatform())
		}
	}
	return identity
}

// CacheBypass is the run's cache-REUSE policy: which planned tasks are refused
// the cache this time. It answers one question — "may this job be looked up?" —
// and it is the only thing --no-cache and --no-cache-projects contribute to
// execution.
//
// It is execution policy, not identity. Nothing here reaches a cache key, a run
// marker, or the task params a job's identity is computed from: a bypassed job
// keeps the exact key it would have had, it is simply never looked up, never
// served, and never published under it. That is the rule --max-parallel,
// --retry-failed and the resource budgets already follow.
//
// The zero value bypasses nothing. A project-scoped bypass is only correct once
// it has been RESOLVED OVER THE PLAN, which is why NewCacheBypass is the only
// way to build one — see its comment for the dependent closure and why an
// unresolved project set would be a cache-poisoning hole.
type CacheBypass struct {
	// All is --no-cache: every task of the run refuses the cache, so no key is
	// even computed and the remote cache is never consulted.
	All bool
	// jobs is the resolved closure of --no-cache-projects, by job key.
	jobs map[string]bool
}

// NewCacheBypass resolves the run's cache-reuse policy over the plan.
//
// projects is the id set --no-cache-projects named. The resolved bypass covers
// their jobs AND every planned job that transitively depends on one, and the
// closure is the correctness half of the flag, not a nicety: a bypassed job
// publishes no key, so a dependent left cacheable would compute its own key
// WITHOUT that upstream hash and could then be served an entry produced against
// different upstream content. Extending the bypass downstream keeps the rule
// the cache already relies on — a task is served only when every input its key
// summarizes is accounted for.
//
// The closure walks cache-key edges (CacheKeyDependencies, i.e. DependsOn plus
// an invocation producer's own dependencies), not write-serialization edges:
// SerializeAfter orders execution and never contributes to a key, so a job that
// merely waits for a bypassed one keeps its cache.
//
// all short-circuits everything: --no-cache already refuses every job, so the
// closure has nothing to add.
func NewCacheBypass(planned []*jobmodel.ScheduledJob, all bool, projects map[string]bool) CacheBypass {
	if all {
		return CacheBypass{All: true}
	}
	if len(projects) == 0 {
		return CacheBypass{}
	}
	// Dependents adjacency over cache-key edges, plus the seed set.
	dependents := make(map[string][]string, len(planned))
	excluded := make(map[string]bool)
	queue := make([]string, 0, len(planned))
	for _, job := range planned {
		if job == nil {
			continue
		}
		for _, dep := range CacheKeyDependencies(job) {
			dependents[dep] = append(dependents[dep], job.Key())
		}
		if job.Project != nil && projects[job.Project.ID] && !excluded[job.Key()] {
			excluded[job.Key()] = true
			queue = append(queue, job.Key())
		}
	}
	for len(queue) > 0 {
		key := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		for _, dependent := range dependents[key] {
			if excluded[dependent] {
				continue
			}
			excluded[dependent] = true
			queue = append(queue, dependent)
		}
	}
	return CacheBypass{jobs: excluded}
}

// Excludes reports whether this job is refused the cache for this run.
func (b CacheBypass) Excludes(job *jobmodel.ScheduledJob) bool {
	if b.All {
		return true
	}
	if len(b.jobs) == 0 || job == nil {
		return false
	}
	return b.jobs[job.Key()]
}

// IsCacheEnabled checks whether caching is enabled for a job in this
// invocation.
func IsCacheEnabled(job *jobmodel.ScheduledJob, bypass CacheBypass) bool {
	return !bypass.Excludes(job) && jobmodel.CanUseCache(job)
}

const GenResourceID = "gen"

// jobWritesSourceTree detects the resource that serializes source rewriters.
func jobWritesSourceTree(job *jobmodel.ScheduledJob) bool {
	if job == nil || job.JobDef == nil {
		return false
	}
	for _, ref := range job.JobDef.Writes {
		if ref.ID == extensionmodel.ResourceIDSources {
			return true
		}
	}
	return false
}

// WritesWorkspaceSources reports whether the job writes the sources resource
// at workspace scope, so it may rewrite sources outside its own project.
func WritesWorkspaceSources(job *jobmodel.ScheduledJob) bool {
	if job == nil || job.JobDef == nil {
		return false
	}
	for _, ref := range job.JobDef.Writes {
		if ref.ID == extensionmodel.ResourceIDSources && ref.EffectiveScope() == extensionmodel.ResourceScopeWorkspace {
			return true
		}
	}
	return false
}

// DeclaredSourceRewriter identifies tasks whose successful result needs the
// clean-only cache rule: a task that declares it mutates its sources, or that
// rewrites named files of its project. Check both signals of the source
// mutation so an invalid contract still fails safe before manifest validation
// reports the missing half of the pair.
func DeclaredSourceRewriter(job *jobmodel.ScheduledJob) bool {
	return jobmodel.TaskDeclarationOf(job) != nil && (RewritesSourcesAnywhere(job) || len(DeclaredRewrites(job)) > 0)
}

// RewritesSourceTree reports whether the job may rewrite files of the source
// tree: anywhere it reads (RewritesSourcesAnywhere) or the files its
// declaration names (DeclaredRewrites).
func RewritesSourceTree(job *jobmodel.ScheduledJob) bool {
	return RewritesSourcesAnywhere(job) || len(DeclaredRewrites(job)) > 0
}

// RewritesSourcesAnywhere reports whether the job may rewrite any source file
// its key reads: it declares mutatesSources or writes the sources resource. A
// job that declares only rewrites writes the files it names and no other.
func RewritesSourcesAnywhere(job *jobmodel.ScheduledJob) bool {
	return taskMutatesSources(job) || jobWritesSourceTree(job)
}

// CacheTaskName is the common task identity used by cache-key and batch-key
// construction. Task-contract digests distinguish ordinary output shapes.
// Source rewriters add a narrow format suffix because their result envelope has
// extra restore semantics; changing the detector must not leave an older,
// over-conservative mutation marker permanently shadowing a later clean result.
func CacheTaskName(job *jobmodel.ScheduledJob) string {
	if job == nil || job.JobDef == nil {
		return ""
	}
	if DeclaredSourceRewriter(job) {
		return job.JobDef.Name + "@source-clean-v2"
	}
	return job.JobDef.Name
}

// ParamHasVersionVar reports whether the params map carries a non-empty
// `version-var` (or its camelCase mirror) — the signal extensions use to
// declare that their build embeds the version string into the output.
func ParamHasVersionVar(params map[string]any) bool {
	for _, key := range []string{"version-var", "versionVar"} {
		if v, ok := params[key]; ok {
			if s, ok := v.(string); ok && s != "" {
				return true
			}
		}
	}
	return false
}

// TaskIsVersionAware reports whether the job's task declares that its output
// embeds the full publish version (cache.versionAware) — e.g. an npm package,
// a Go module, a version-stamped archive, or a docker image (version tag +
// manifest + stamp layer). Such tasks must vary their cache key with the
// per-commit version suffix so repackaging at a new release id is a cache miss
// even when the upstream build content is byte-identical. This is the
// manifest-declared sibling of the param-driven `version-var` signal, which
// only covers Go binaries that inject the version via ldflags.
func TaskIsVersionAware(job *jobmodel.ScheduledJob) bool {
	return job.JobDef.TaskCachePolicy != nil && job.JobDef.TaskCachePolicy.VersionAware
}

// TaskIsSourceBound reports whether the job's task declares that its outputs
// embed the source binding of its own project (cache.sourceBound). The binding
// is NOT a key input: it is part of the entry's store key instead
// (SourceBoundEntryKey, jobs/scheduler/source_bound.go). Folding it into the key
// would move the key of every dependent on an edit, a test file for one, that
// none of them reads.
func TaskIsSourceBound(job *jobmodel.ScheduledJob) bool {
	return job != nil && job.JobDef != nil && job.JobDef.TaskCachePolicy != nil && job.JobDef.TaskCachePolicy.SourceBound
}

// sourceBoundEntryDomain namespaces the store key of a source-bound task's
// entry, so it never equals a cache key or any other derived digest.
const sourceBoundEntryDomain = "putnami/cachekey/source-bound-entry/v1"

// SourceBoundEntryKey returns the store key that a source-bound task's entry
// (cache.sourceBound) is stored, leased and looked up under: its cache key
// bound to a source binding of its project. The store takes it as an opaque
// key, so the local address (store.TaskEntryAddress), the lease, the
// descriptor's recorded key and the remote key (store.RemoteTaskEntryKey) all
// follow from it unchanged.
//
// A writer passes the binding its execution was stamped with, and a reader
// passes the project's current binding. An entry is therefore found only at
// the binding its outputs embed. The empty binding is a value: an unmanaged
// workspace uses it. The cache key itself does not change, so the key a
// dependent folds stays the same.
func SourceBoundEntryKey(key, binding string) string {
	sum := sha256.Sum256([]byte(sourceBoundEntryDomain + "\x00" + key + "\x00" + binding))
	return hex.EncodeToString(sum[:])
}

// ExecutedEntryKey returns the store key of the entry an execution of job at
// cache key key publishes. It is key itself for a task that is not
// source-bound. For a source-bound task it is key bound to the binding the
// execution was stamped with, or "" when the stamp named no usable binding:
// that execution stores no entry.
func ExecutedEntryKey(job *jobmodel.ScheduledJob, key string, result *jobmodel.JobResult) string {
	if key == "" || !TaskIsSourceBound(job) {
		return key
	}
	if result == nil || !result.SourceBindingStamped {
		return ""
	}
	return SourceBoundEntryKey(key, result.SourceBinding)
}

// KeyEmbedsVersion reports whether a job's cache key carries its line's full
// version. versionVarSet tells whether the job's resolved cache-key parameters
// set version-var. Only such a job reads a version in its context when the
// cache can serve it (versionsSeenBy).
func KeyEmbedsVersion(job *jobmodel.ScheduledJob, versionVarSet bool) bool {
	return TaskIsVersionAware(job) || (taskReadsVersionVar(job) && versionVarSet)
}

// taskReadsVersionVar reports whether the job's task consumes a `version-var`
// param input — the signal that it injects the publish version into its output
// via -X ldflags (the Go build/cross-compile tasks). It reads the task's
// derived cache-key params (DeriveTaskCacheKey lifts every `{from: "params"}`
// input name into Key.Params), so it needs no manifest change and only matches
// tasks that genuinely stamp a version — never test/lint/etc.
func taskReadsVersionVar(job *jobmodel.ScheduledJob) bool {
	if job.JobDef == nil || job.JobDef.TaskCachePolicy == nil || job.JobDef.TaskCachePolicy.Key == nil {
		return false
	}
	for _, p := range job.JobDef.TaskCachePolicy.Key.Params {
		if p == "version-var" || p == "versionVar" {
			return true
		}
	}
	return false
}

// taskCacheParams projects the full resolved task context onto parameters valid
// for the task's owning command. The task contract is the precise source:
// DeriveTaskCacheKey lifts every `inputs.<name>.from = "params"` port into
// Key.Params. Command flags are a conservative compatibility boundary for
// existing or third-party manifests whose task inputs are incomplete: they may
// over-key sibling steps of one command, but cannot leak a parent-only flag such
// as `publish --channel` into a dependency owned by `build`.
func taskCacheParams(
	ws *workspacemodel.Workspace,
	job *jobmodel.ScheduledJob,
	commandParams map[string]any,
) map[string]any {
	return TaskCacheParamsWith(ws, job, commandParams, false)
}

// TaskCacheParamsWith is the shared projection, with the selection variant
// used by a release-set selection fingerprint. That identity answers "is this
// member's packaging recipe the same one the head recorded", so it must not see
// the invocation's own flags — `--channel`, `--dry-run`, the version stamp —
// nor the release-set plan bound into the job, which is DERIVED from the
// fingerprints and would make the computation circular.
func TaskCacheParamsWith(
	ws *workspacemodel.Workspace,
	job *jobmodel.ScheduledJob,
	commandParams map[string]any,
	selection bool,
) map[string]any {
	if job == nil || job.JobDef == nil {
		return nil
	}
	paramNames := taskCacheParamNames(job)
	if len(paramNames) == 0 {
		return nil
	}

	var configDefaults map[string]any
	if ws != nil && ws.Config != nil && job.Extension != nil {
		configDefaults = ws.Config.GetCommandDefaults(jobmodel.JobCommandName(job), job.Extension.Name)
	}
	if selection {
		job, commandParams = jobWithoutReleaseSetPlan(job), nil
	}
	resolved := ResolvedJobParams(job, commandParams, configDefaults)
	keyed := make(map[string]any, len(paramNames))
	for name := range paramNames {
		value, ok := resolved[name]
		if !ok && strings.Contains(name, "-") {
			value, ok = resolved[KebabToCamel(name)]
		}
		if ok {
			keyed[name] = value
		}
	}
	if len(keyed) == 0 {
		return nil
	}
	return keyed
}

// jobWithoutReleaseSetPlan returns a shallow copy whose bound parameters no
// longer carry the release-set plan. The copy is deliberate: the planner's job
// must keep the plan, only this key computation must not see it.
func jobWithoutReleaseSetPlan(job *jobmodel.ScheduledJob) *jobmodel.ScheduledJob {
	if job.JobDef.BoundParams == nil {
		return job
	}
	if _, bound := job.JobDef.BoundParams[releaseset.ContextParamName]; !bound {
		return job
	}
	definition := *job.JobDef
	definition.BoundParams = maps.Clone(job.JobDef.BoundParams)
	delete(definition.BoundParams, releaseset.ContextParamName)
	scoped := *job
	scoped.JobDef = &definition
	return &scoped
}

// taskCacheParamNames returns the canonical names that are safe to project for
// one task. Contract-declared names are exact. Flags from the owning command
// provide a fail-safe while task contracts are made complete; flags from a
// parent command are deliberately absent because dependency jobs retain their
// own command identity in the plan.
func taskCacheParamNames(job *jobmodel.ScheduledJob) map[string]struct{} {
	names := make(map[string]struct{})
	if policy := job.JobDef.TaskCachePolicy; policy != nil && policy.Key != nil {
		for _, name := range policy.Key.Params {
			names[name] = struct{}{}
		}
	}
	// A literal step binding is a behavioral task input even when the port is
	// declared `from: task` (the literal replaces that producer) or comes from a
	// legacy task with no input contract. Hash it unconditionally so the cache
	// always keys on the same value BuildJobContext delivers.
	for name := range job.JobDef.BoundParams {
		names[name] = struct{}{}
	}
	// A flag with a ciDefault keys only the tasks that declare it, above: its
	// value differs between CI and local runs, so the fail-safe would split
	// every task of the command between them.
	for name, def := range job.JobDef.Flags {
		if def.CIDefault == nil {
			names[name] = struct{}{}
		}
	}
	if job.Extension != nil {
		if command := job.Extension.Jobs[jobmodel.JobCommandName(job)]; command != nil {
			for name, def := range command.Flags {
				if def.CIDefault == nil {
					names[name] = struct{}{}
				}
			}
		}
	}
	return names
}

// projectFilePatterns returns "filePatterns" declared in the project's option
// layers for this job — options.{cmd}, options.{ext}, and options.{ext}:{cmd}.
// The extension layer is matched both by the extension's canonical name
// (e.g. "@putnami/typescript") and by any reference string the project's
// own `extensions` array uses for it (e.g. "/typescript/extension") — projects
// naturally key their options by the same ref they declared, and a
// canonical-name-only match silently drops those declarations. Patterns are
// project-relative globs, like a job definition's own filePatterns.
func projectFilePatterns(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob) []string {
	proj := job.Project
	if proj == nil || proj.Config == nil || proj.Config.Options == nil {
		return nil
	}
	var patterns []string
	for _, layer := range projectOptionLayers(ws, job) {
		if opts, ok := proj.Config.Options[layer]; ok {
			patterns = append(patterns, ParamStrings(opts, "filePatterns")...)
		}
	}
	return patterns
}

// projectOptionLayers returns the option-layer keys that apply to this job:
// options.{cmd}, options.{ext}, options.{ext}:{cmd}, plus any path-based
// extension reference the project's own `extensions` array uses for this
// extension (e.g. "/typescript/extension") and its :{cmd} variant. A project
// JobConfigScope names the option layers of THIS job's extension inside a
// project config: the extension's canonical name and the workspace path
// reference a project may declare it by ("/go/extension"). The store keeps
// those layers and every key it cannot attribute to another extension, and
// drops the rest — a deploy option addressed to a different extension is not an
// input of this task, and hashing it re-runs the task for bytes it never reads.
//
// The path reference is derived from the extension's own RelPath rather than
// from the project's `extensions` array, so the scope is the same for every
// project whose config this job hashes — its own and, through a closure input,
// its dependencies'.
//
// A job with no extension yields an EMPTY scope, which keeps the whole config:
// the wider key is the safe answer when there is no task identity to scope by.
//
// A job that rewrites its sources gets a Verbatim scope: it reads every
// config it keys as text, so the key and the post-run mutation detector hash
// the raw bytes. Both read this function, so they cannot disagree.
func JobConfigScope(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob) store.ProjectConfigScope {
	unpinnedRoot := ""
	if ws != nil && jobmodel.ReadsNoExtensionPin(job) {
		// The task reads no extension pin: the build it runs reaches its key
		// through the implementation digest, so a pin move keeps its key.
		unpinnedRoot = ws.Root
	}
	if RewritesSourceTree(job) {
		return store.ProjectConfigScope{Verbatim: true, UnpinnedRoot: unpinnedRoot}
	}
	if job == nil || job.Extension == nil {
		return store.ProjectConfigScope{}
	}
	var layers []string
	if job.Extension.Name != "" {
		layers = append(layers, job.Extension.Name)
	}
	if ref := strings.Trim(filepath.ToSlash(job.Extension.RelPath), "/"); ref != "" {
		layers = append(layers, "/"+ref)
	}
	scope := store.ProjectConfigScope{ExtensionLayers: layers, UnpinnedRoot: unpinnedRoot}
	if ws != nil {
		ownership := extension.ResolveOptionOwnership(ws.Root, func() []string { return workspaceExtensionReferences(ws) })
		for _, namespace := range ownership.ForeignNamespaces(job.Extension.Name) {
			// A command this extension provides is merged into its resolved
			// parameters under that name, so the block is its input whether or
			// not another manifest named it. The ownership resolver applies the
			// same rule to every extension it could read; this repeats it for
			// THIS extension, which the job carries resolved even when the
			// workspace references it by registry name.
			if _, provided := job.Extension.Commands[namespace]; provided {
				continue
			}
			scope.ForeignNamespaces = append(scope.ForeignNamespaces, namespace)
		}
		sort.Strings(scope.ForeignNamespaces)
	}
	return scope
}

// workspaceExtensionReferences is every extension reference the workspace
// resolves, sorted and deduplicated.
//
// It reads the workspace document's own list AND each project's RESOLVED one,
// which is where a scope's contribution lands, for the reason the extension
// consumer index reads both: an extension a workspace or a scope declares once
// is not in any project's own file, and a reference this list misses is a
// manifest nobody reads — its namespaces then stay in every other extension's
// key, which costs invalidation rather than correctness but costs it on every
// task of the workspace.
//
// It is derived from the PROJECT LIST, never from the run's selection: two runs
// over one tree must answer the same thing, or a task would key differently
// depending on which projects were asked for.
func workspaceExtensionReferences(ws *workspacemodel.Workspace) []string {
	seen := make(map[string]bool)
	var references []string
	add := func(ref string) {
		if ref == "" || seen[ref] {
			return
		}
		seen[ref] = true
		references = append(references, ref)
	}
	if ws.Config != nil {
		for _, ref := range ws.Config.Extensions.Names() {
			add(ref)
		}
	}
	for _, project := range ws.Projects {
		if project == nil {
			continue
		}
		for _, ref := range project.Extensions {
			add(ref)
		}
		if project.Config == nil {
			continue
		}
		for _, ref := range project.Config.Extensions {
			add(ref)
		}
	}
	sort.Strings(references)
	return references
}

// projectOptionLayers returns the option-layer keys that apply to this job:
// options.{cmd}, options.{ext}, options.{ext}:{cmd}, plus any path-based
// extension reference the project's own `extensions` array uses for this
// extension (e.g. "/typescript/extension") and its :{cmd} variant. A project
// keys its options by the same ref it declared, so matching only the canonical
// extension name silently drops those declarations. projectFilePatterns and
// projectEnvInputs read the SAME layers, so file and env cache-key inputs are
// declared uniformly; keeping the layer list in one place stops the two readers
// from drifting. Callers guard proj/Config/Options non-nil before calling.
//
// A step that declares commandLayerInputs false gets the extension layers
// alone: no {cmd} layer and no {ext}:{cmd} form. The task index attributes a
// command layer by the same rule (workspace.taskIndex.layerTasks).
func projectOptionLayers(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob) []string {
	cmdName := jobmodel.JobCommandName(job)
	command := !job.JobDef.NoCommandLayerInputs
	var layers []string
	if command {
		layers = append(layers, cmdName)
	}
	layers = append(layers, job.Extension.Name)
	if command {
		layers = append(layers, job.Extension.Name+":"+cmdName)
	}
	for _, ref := range job.Project.Config.Extensions {
		if ref == job.Extension.Name || !strings.HasPrefix(ref, "/") {
			continue
		}
		if filepath.Join(ws.Root, ref) == job.Extension.Path {
			layers = append(layers, ref)
			if command {
				layers = append(layers, ref+":"+cmdName)
			}
		}
	}
	return layers
}

// projectEnvInputs returns the environment-variable NAMES a project declares as
// cache-key inputs in its option layers for this job, under the `envInputs`
// key — the env-var sibling of filePatterns, read from the same layers of the
// workspace and of the project. An
// env-gated task (e.g. a suite that runs against a live target only when
// PUTNAMI_E2E_TARGET is set and skips-with-reason otherwise) declares the
// selecting vars here so a run WITH the env set keys differently from a run
// without it; without the declaration nothing folds those vars into the key and
// the env-set run serves the env-less run's cached skip and never executes.
//
// Two declaration forms are accepted:
//   - a literal name (no glob metacharacter) is returned as-is even when unset,
//     so a declared-but-unset var still folds "NAME=" into the key and a later
//     env-set run keys differently; and
//   - a glob (e.g. "PUTNAMI_E2E_*") is expanded against the CURRENT process
//     environment, contributing every currently-set var NAME it matches.
//
// The result is sorted and deduplicated: hashEnvVars re-sorts the names but does
// not deduplicate, so declaring the same var twice — once literally and once via
// a glob that also matches it — must collapse here, or the duplicate would
// destabilize the key relative to declaring it once.
func projectEnvInputs(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob) []string {
	decls := optionLayerStrings(ws, job, "envInputs")
	if len(decls) == 0 {
		return nil
	}

	seen := make(map[string]bool, len(decls))
	var names []string
	add := func(name string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		names = append(names, name)
	}
	for _, decl := range decls {
		if isEnvGlob(decl) {
			for _, name := range matchEnvNames(decl) {
				add(name)
			}
			continue
		}
		add(decl)
	}
	sort.Strings(names)
	return names
}

// isEnvGlob reports whether an envInputs declaration is a glob pattern rather
// than a literal environment-variable name — i.e. it carries a path.Match
// metacharacter. Env-var names are flat (no path separators), so path.Match's
// single-segment semantics apply to names directly.
func isEnvGlob(decl string) bool {
	return strings.ContainsAny(decl, "*?[")
}

// matchEnvNames expands a glob against the CURRENT process environment,
// returning the names of every currently-set variable whose name matches. A
// malformed pattern matches nothing (path.Match's error is treated as no-match),
// mirroring how the file-glob machinery ignores match errors.
func matchEnvNames(pattern string) []string {
	var names []string
	for _, kv := range os.Environ() {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if matched, err := path.Match(pattern, name); err == nil && matched {
			names = append(names, name)
		}
	}
	return names
}

// GenerateAssetFiles returns the absolute paths of any cross-project "generate"
// assets declared in the job's project config, so they contribute to the cache
// key. The deeply-typed config map walk is isolated here, using early returns,
// to keep ComputeJobCacheHash flat and readable.
func GenerateAssetFiles(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob) []string {
	if job.Project.Config == nil {
		return nil
	}
	genOpts, ok := job.Project.Config.Options["generate"]
	if !ok {
		return nil
	}
	assetsRaw, ok := genOpts["assets"]
	if !ok {
		return nil
	}
	assets, ok := assetsRaw.([]any)
	if !ok {
		return nil
	}

	var files []string
	for _, entry := range assets {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		from, ok := m["from"].(string)
		if !ok || from == "" {
			continue
		}
		if strings.HasPrefix(from, "/") {
			files = append(files, filepath.Join(ws.Root, from[1:]))
		} else {
			files = append(files, filepath.Join(ws.Root, job.Project.Path, from))
		}
	}
	return files
}

// KeyFilePatterns returns the project-relative and workspace-relative pattern
// sets that select this job's file-content cache-key inputs.
//
// The cache key and the source-rewriter mutation detector must read the SAME
// declaration: a pattern source folded into one and not the other would let a
// fixer rewrite a keyed file the detector never looks at, and publish that
// pre-fix key as a reusable clean verdict. Both callers therefore go through
// this function rather than assembling the list themselves.
//
// Sources, in order: the task's declared cache key files (falling back to the
// job's own filePatterns), the command's raw `filePatterns` flag, and the
// project's option layers — commandParams carries only CLI flags, so a
// project-level declaration (e.g. options."/typescript/extension".filePatterns)
// must be read from those layers directly or an edit to it silently hits a
// stale entry.
func KeyFilePatterns(
	ws *workspacemodel.Workspace,
	job *jobmodel.ScheduledJob,
	commandParams map[string]any,
) (files, workspaceFiles []string) {
	if job.JobDef.TaskCachePolicy != nil && job.JobDef.TaskCachePolicy.Key != nil {
		// Copied, not aliased: the appends below must never reach into the
		// manifest-owned backing array through spare capacity.
		files = append(files, job.JobDef.TaskCachePolicy.Key.Files...)
		workspaceFiles = append(workspaceFiles, job.JobDef.TaskCachePolicy.Key.WorkspaceFiles...)
	}
	// A declared `closure` input covers the SEED project too — the closure is the
	// project plus what it depends on — so its patterns are project-relative key
	// patterns as well. Stating that here is not redundancy for its own sake: the
	// file-hash helper treats an EMPTY pattern set as "hash the whole project
	// tree", so a task whose only file input is a closure port would otherwise key
	// on every source file it never reads.
	files = append(files, closureKeyPatterns(job)...)
	if len(files) == 0 {
		files = append(files, job.JobDef.FilePatterns...)
	}
	files = append(files, ParamStrings(commandParams, "filePatterns")...)
	files = append(files, projectFilePatterns(ws, job)...)
	return workspacemodel.StopAtNestedRoots(ws, job.Project, files, job.ReadsNestedProjects()), workspaceFiles
}

// ValidateUnkeyedInputSelectors keeps the input selectors a task names
// fail-closed for a task without a cache identity: it expands them as the key
// would (JobInputExpander), and returns the error that would fail the key.
// Keyed tasks validate the same declarations through ComputeHashUsing; this
// path runs only when key computation is skipped.
func ValidateUnkeyedInputSelectors(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob, params map[string]any, resolver store.InputResolver) error {
	files, _ := KeyFilePatterns(ws, job, params)
	if slices.ContainsFunc(files, extproto.NamesInputSelector) {
		expander := JobInputExpander(ws, job, params, resolver)
		_, err := store.NewCacheManager(nil).HashFiles(filepath.Join(ws.Root, job.Project.Path), files, expander, JobConfigScope(ws, job))
		if errors.Is(err, store.ErrInputSelector) {
			return fmt.Errorf("validate unkeyed project inputs: %w", err)
		}
	}
	if job.InvocationProducer != nil {
		if err := ValidateUnkeyedInputSelectors(ws, job.InvocationProducer, params, resolver); err != nil {
			return fmt.Errorf("invocation producer for %s: %w", job.Key(), err)
		}
	}
	return nil
}

// hostOSClass maps the OS class store.BuildCacheKey records for this host to
// the one ComputeJobCacheHashWith keys with. It is the identity; tests replace
// it to key a job the way another host would.
var hostOSClass = func(osClass string) string { return osClass }

// WorkspaceSourceState is the source state ComputeJobCacheHashWith keys with,
// and the one the scheduler's version stamp marks: store.SourceStateUnmanaged
// where Git does not manage the workspace root, and empty inside a repository.
// Both read the run's cache manager, so they share one answer. Tests replace it
// to key a job the way a root in the other state would.
var WorkspaceSourceState = func(cache *store.CacheManager, workspaceRoot string) string {
	return cache.SourceState(workspaceRoot)
}

// ComputeJobCacheHash derives a job's cache key from its inputs. The upstream
// hashes mixed into the key are the dependencies' cache keys (read from
// hashes), not their output bytes — so the key is fully input-derived and
// computable before the job runs, given its dependencies' keys are known. An
// edge that declares an artifact input folds the digest of the artifact its
// producer published instead (artifact_inputs.go).
func ComputeJobCacheHash(
	ws *workspacemodel.Workspace,
	job *jobmodel.ScheduledJob,
	commandParams map[string]any,
	versions RunVersions,
	cache *store.CacheManager,
	hashes map[string]string,
) (string, error) {
	return ComputeJobCacheHashWith(ws, job, commandParams, versions, cache, hashes, false)
}

// ComputeJobCacheHashWith is the one derivation behind two identities of the
// same task (D13).
//
// With selection false it is the EXECUTION key: every declared input, the
// project version and the embedded version included, so a build across commits
// never serves bytes that embed the previous commit's version.
//
// With selection true it is the SELECTION key: the same computation with both
// version arguments emptied, the invocation's own parameters withheld, and no
// OS class. A
// release-set member records sha256 of it, and a later publication republishes
// the member exactly when that value moved — so a packager upgrade or an
// upstream change republishes, while re-running the same tree at a new version
// stamp does not.
func ComputeJobCacheHashWith(
	ws *workspacemodel.Workspace,
	job *jobmodel.ScheduledJob,
	commandParams map[string]any,
	versions RunVersions,
	cache *store.CacheManager,
	hashes map[string]string,
	selection bool,
) (string, error) {
	keysComputed.Add(1)
	return computeJobKey(ws, job, commandParams, versions, cache, hashes, selection, false)
}

// ComputeJobContextKey is the context of job's execution key: the same
// derivation as ComputeJobCacheHash, with the contents of the files its key
// reads (its patterns, its closure, its generate assets) folded as the names
// that select them, so it reads none of them. Two runs whose job has the same
// context and reads the same files have the same key. It is "" for a job that
// consumes an invocation-scoped resource, whose key folds its producer's
// files.
func ComputeJobContextKey(
	ws *workspacemodel.Workspace,
	job *jobmodel.ScheduledJob,
	commandParams extensionmodel.ParamMap,
	versions RunVersions,
	cache *store.CacheManager,
	hashes map[string]string,
) (string, error) {
	if job == nil || job.InvocationProducer != nil {
		return "", nil
	}
	return computeJobKey(ws, job, commandParams, versions, cache, hashes, false, true)
}

// computeJobKey is the derivation of ComputeJobCacheHashWith, and of the
// context ComputeJobContextKey returns when contextOnly is set.
func computeJobKey(
	ws *workspacemodel.Workspace,
	job *jobmodel.ScheduledJob,
	commandParams extensionmodel.ParamMap,
	versions RunVersions,
	cache *store.CacheManager,
	hashes map[string]string,
	selection, contextOnly bool,
) (string, error) {
	cacheParams := TaskCacheParamsWith(ws, job, commandParams, selection)

	// Build cache key policy from task cache config
	var policy store.CacheKeyPolicy
	if job.JobDef.TaskCachePolicy != nil && job.JobDef.TaskCachePolicy.Key != nil {
		policy.Env = job.JobDef.TaskCachePolicy.Key.Env
	}
	policy.Files, policy.WorkspaceFiles = KeyFilePatterns(ws, job, commandParams)

	// Merge project-declared envInputs into the env-var key inputs, mirroring
	// filePatterns. An env-gated task — one whose skip path is selected by env
	// vars the key otherwise ignores — declares those vars so a run with the env
	// set keys differently from an env-less run, closing the "0 succeeded, N
	// cached" hole where the env-set run silently serves the env-less run's
	// cached skip. projectEnvInputs already sorts+dedupes; policy.Env flows into
	// the key via hashEnvVars.
	if extra := projectEnvInputs(ws, job); len(extra) > 0 {
		policy.Env = append(policy.Env, extra...)
	}
	// An env input reads the value the task's process receives.
	// The run computes them once for the tasks that share their inputs
	// (RunJobEnvironment); the identity is folded below.
	env, environment, environmentErr := RunJobEnvironment(cache, ws, job)
	if len(policy.Env) > 0 {
		policy.EnvValues = env
	}

	// A project config is addressed to several extensions at once, so the key
	// reads only the layers this job's extension owns (see ProjectConfigScope).
	policy.ConfigScope = JobConfigScope(ws, job)

	// The store expands the input selectors the key patterns name through the
	// extensions that list them (JobInputExpander).
	policy.InputExpander = JobInputExpander(ws, job, commandParams, cache.InputResolver())

	// A root file the job's extension shares out keys the job's project's
	// share of it (JobRootShareScope).
	policy.RootShares = JobRootShareScope(ws, job, cache.RootShareResolver())

	// Resolve cross-project generate assets as extra files for cache key
	policy.ExtraFiles = append(policy.ExtraFiles, GenerateAssetFiles(ws, job)...)

	// Ambient runtime facts the task declared (host platform). The toolchain
	// field differs between platforms for a task that uses a runtime toolchain,
	// and the implementation digest for an installed extension that ships
	// platform executables; a task with neither shares its key between a
	// developer and CI on another platform. Neither is a declaration, so a task
	// whose output depends on the machine declares the host platform here.
	policy.RuntimeIdentity = TaskRuntimeIdentity(job)
	baseline, err := releaseBaselineIdentity(ws, job, cache)
	if err != nil {
		return "", fmt.Errorf("cache key for %s: %w", job.Key(), err)
	}
	if baseline != "" {
		policy.RuntimeIdentity = append(policy.RuntimeIdentity, baseline)
	}
	// The change history a cached task reads, from the run's one read; the
	// job context carries the same history.
	history, err := changeHistoryIdentity(ws, job, cache)
	if err != nil {
		return "", fmt.Errorf("cache key for %s: %w", job.Key(), err)
	}
	if history != "" {
		policy.RuntimeIdentity = append(policy.RuntimeIdentity, history)
	}
	// The tree facts the task declared, from the run's one read; the job
	// context carries the same values.
	facts, err := treeFactIdentity(ws, job, cache, nil)
	if err != nil {
		return "", fmt.Errorf("cache key for %s: %w", job.Key(), err)
	}
	policy.RuntimeIdentity = append(policy.RuntimeIdentity, facts...)

	// The settings, registry entries, machine values and capabilities the
	// task's environment catalog and option layers name.
	if environmentErr != nil {
		return "", fmt.Errorf("cache key for %s: %w", job.Key(), environmentErr)
	}
	if environment != "" {
		policy.RuntimeIdentity = append(policy.RuntimeIdentity, environment)
	}
	if delivered := deliveredParamsIdentity(ws, job, commandParams); delivered != "" {
		policy.RuntimeIdentity = append(policy.RuntimeIdentity, delivered)
	}

	// Collect upstream hashes for dependencies. An edge to a producer whose
	// artifact the job binds (an artifact input) folds the artifact's digest
	// instead of the producer's key (artifact_inputs.go).
	var upstreamHashes []string
	artifactProducers := job.ArtifactProducerKeys()
	for _, depKey := range job.DependsOn {
		if artifactProducers[depKey] {
			continue
		}
		if h, ok := hashes[depKey]; ok {
			upstreamHashes = append(upstreamHashes, h)
		}
	}
	upstreamHashes = append(upstreamHashes, artifactInputFolds(job, hashes)...)

	// A consumer of an invocation-scoped resource folds in the PRODUCING
	// ACTION's digest.
	//
	// It cannot come through the loop above. A producer is uncacheable by
	// contract — a task with an invocation-scoped output must set cache:false —
	// so it never publishes a key, and without this the consumer's identity
	// would be blind to the setup it ran against: two different provisioning
	// actions would serve each other's cached verdicts. The digest is derived
	// from the producer's own declared inputs, so the secret's CONTENT is never
	// an input to any cache key; that is the whole point of using the action
	// rather than the artifact.
	//
	// It also REPLACES a deleted mechanism: the test-infra planner used to
	// hash the synthesized DATABASE_TEST_BINDINGS itself and exported that
	// digest into a per-project environment variable so hashEnvVars would pick
	// it up. That made a consumer's identity depend on the credential's bytes —
	// a re-provisioned server on a new ephemeral port produced a different key
	// for identical inputs — and it needed a process-global side effect
	// sequenced before every key computation to work at all.
	producerDigest, err := invocationProducerDigest(ws, job, commandParams, versions, cache, hashes, selection)
	if err != nil {
		return "", fmt.Errorf("invocation producer for %s: %w", job.Key(), err)
	}
	if producerDigest != "" {
		upstreamHashes = append(upstreamHashes, producerDigest)
	}

	// A task that declares a `closure` input reads its DEPENDENCIES' committed
	// files, so those bytes are part of its identity.
	//
	// It cannot travel through policy.Files, which is resolved against this
	// project's root alone, nor through the dependency hashes above: a
	// dependency contributes an upstream hash only when a job of that project is
	// in the plan and cacheable, and a closure input is about COMMITTED files,
	// not about another task's output. Without the fold, `test-env-up` — whose
	// runtime walks the closure's infra/requirements.json — kept one key while
	// the environment it provisions changed, and the consumer that folds its
	// action digest served a stored verdict against a different world.
	var digest string
	if contextOnly {
		digest = closureInputsContext(ws, job)
	} else {
		digest, err = closureInputsDigest(ws, job, cache, policy.InputExpander)
	}
	if err != nil {
		return "", err
	}
	if digest != "" {
		upstreamHashes = append(upstreamHashes, digest)
	}

	// A task that keys on the Git candidate cut judges the workspace, and it
	// reads the membership from its context: which projects there are, their
	// names, paths, configs, extensions, types, runsWith lists and edges. User
	// config or an ignored scope manifest can change that membership without
	// changing one candidate file, so the cut alone would replay a verdict
	// about another set of projects.
	//
	// A task that reads no extension pin and reads the graph its context
	// carries declares a git: input for it: the edges and types other
	// extensions' builds report can move with a pin, which its key no longer
	// holds as bytes.
	//
	// The membership is the run's workspace, which no task of the run writes,
	// so the run derives its digest once.
	if KeysOnCandidateCut(job) {
		digest, err := cache.Digest("workspace-membership\x00"+ws.Root, func() (string, error) {
			return workspaceMembershipDigest(ws)
		})
		if err != nil {
			return "", err
		}
		upstreamHashes = append(upstreamHashes, digest)
	}

	projRoot := filepath.Join(ws.Root, job.Project.Path)

	// When the job embeds a version string into its output, the cache key must
	// vary with the commit suffix — otherwise successive builds across commits
	// hit the same cache and serve stale bytes that embed the previous commit's
	// version. Two signals declare this: a task-level `cache.versionAware` policy
	// (version-stamped package artifacts: npm packages, Go modules, archives), or
	// a version-stamping build task whose resolved, declared parameter inputs
	// carry version-var. Resolving that task projection covers CLI flags,
	// workspace defaults and project options under every parent command without
	// leaking the signal into tasks that do not read it.
	//
	// Writing the project `gen` resource is deliberately NOT one of them.
	// Generation output is derived from declared content, and the seeded
	// .gen/version.json is re-materialized at the current identity after every hit
	// (task_capture.go).
	embeddedVersion := embeddedVersionOf(job, cacheParams, versions)

	extensionImplementationDigest, err := ExtensionImplementationDigest(ws, job, cache)
	if err != nil {
		return "", fmt.Errorf("hash extension implementation: %w", err)
	}

	// The line's base version is not a key input: it comes from the
	// tags and commit messages a checkout holds, which differ between lanes
	// that build one tree. A task whose output embeds it declares it above.
	if selection {
		// A selection fingerprint that moved with the version would republish
		// every member on every publication, which is exactly what it exists
		// to avoid.
		embeddedVersion = ""
	}

	cacheKey := store.BuildCacheKey(
		job.Extension.Name,
		job.Extension.Version,
		extensionImplementationDigest,
		toolchain.CacheToolchainVersion(job),
		CacheTaskName(job),
		jobContractDigest(job),
		job.Project.Name,
		ws.MetadataDigestFor(job.Project),
		embeddedVersion,
		keyedSelectedProjectIDs(job),
		cacheParams,
		projRoot,
		ws.Root,
		policy,
		upstreamHashes,
	)
	cacheKey.OSClass = hostOSClass(cacheKey.OSClass)
	// A task whose directory outputs the scheduler empties before it executes
	// keys apart from an engine that emptied nothing, whose entry for the same
	// inputs can hold an earlier run's files. A selection key carries
	// the marker too: what a publication recorded under the other kind of entry
	// is not known to be what this engine builds.
	cacheKey.EmptiedOutputs = EmptiedOutputIDs(job)
	if selection {
		// The OS class keeps Windows cache entries apart from POSIX ones.
		// A selection key is compared with the one a publication
		// recorded on whatever host ran it, so it carries no OS class.
		cacheKey.OSClass = ""
	} else {
		// The source state keeps an output built with no source binding apart
		// from one built inside a repository. A selection key belongs to a
		// publication, which a root without a repository never reaches.
		cacheKey.SourceState = WorkspaceSourceState(cache, ws.Root)
	}
	cacheKey.ContextOnly = contextOnly

	hash, err := cacheKey.ComputeHashUsing(cache)
	if err != nil {
		return "", err
	}

	return hash, nil
}

// KeysOnCandidateCut reports whether the job's task declares a key input on
// the Git candidate cut (a `git:` pattern), from the project, the
// workspace or the dependency closure.
func KeysOnCandidateCut(job *jobmodel.ScheduledJob) bool {
	if job == nil || job.JobDef == nil ||
		job.JobDef.TaskCachePolicy == nil || job.JobDef.TaskCachePolicy.Key == nil {
		return false
	}
	key := job.JobDef.TaskCachePolicy.Key
	isGitPattern := func(pattern string) bool {
		_, ok := wsproto.GitFilePattern(pattern)
		return ok
	}
	return slices.ContainsFunc(key.Files, isGitPattern) ||
		slices.ContainsFunc(key.WorkspaceFiles, isGitPattern) ||
		slices.ContainsFunc(key.ClosureFiles, isGitPattern)
}

// embeddedVersionOf is the version job's key embeds under cacheParams, its
// resolved cache parameters, or "" for a job whose output embeds none.
func embeddedVersionOf(job *jobmodel.ScheduledJob, cacheParams extensionmodel.ParamMap, versions RunVersions) string {
	if len(versions) == 0 || !KeyEmbedsVersion(job, ParamHasVersionVar(cacheParams)) {
		return ""
	}
	if projVersion := VersionInfoForProject(versions, job.Project); projVersion != nil {
		return projVersion.Full
	}
	return ""
}

// EmbeddedVersion is the version job's execution key embeds, or "" for a job
// whose output embeds none: what ComputeJobCacheHash folds of versions.
func EmbeddedVersion(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob, commandParams extensionmodel.ParamMap, versions RunVersions) string {
	if job == nil || job.Project == nil || job.JobDef == nil {
		return ""
	}
	return embeddedVersionOf(job, TaskCacheParamsWith(ws, job, commandParams, false), versions)
}

// WorkspaceMembershipDigest is the digest of the workspace membership the key
// of a task that keys on the Git candidate cut folds (KeysOnCandidateCut).
func WorkspaceMembershipDigest(ws *workspacemodel.Workspace) (string, error) {
	return workspaceMembershipDigest(ws)
}

// workspaceMembershipDigest hashes the membership a job context carries
// (WorkspaceProjectsContext), less what differs between two checkouts of one
// tree: the line's base version and the absolute path.
func workspaceMembershipDigest(ws *workspacemodel.Workspace) (string, error) {
	members := WorkspaceProjectsContext(ws, nil)
	for i := range members {
		members[i].Version = ""
		members[i].FullPath = ""
	}
	encoded, err := json.Marshal(members)
	if err != nil {
		return "", fmt.Errorf("encode the workspace membership: %w", err)
	}
	sum := sha256.Sum256(encoded)
	return "workspaceMembership:" + hex.EncodeToString(sum[:]), nil
}

// closureKeyPatterns returns the project-relative globs this job's task
// declared as `closure` inputs — the ones hashed across the whole dependency
// closure rather than against this project alone.
func closureKeyPatterns(job *jobmodel.ScheduledJob) []string {
	if job == nil || job.JobDef == nil ||
		job.JobDef.TaskCachePolicy == nil || job.JobDef.TaskCachePolicy.Key == nil {
		return nil
	}
	return job.JobDef.TaskCachePolicy.Key.ClosureFiles
}

// closureInputsDigest hashes the job's declared closure patterns in every member
// of the project's dependency closure, or returns "" when the task declares no
// closure input.
//
// Each member contributes its workspace-relative PATH and its content digest, so
// the value is independent of where the workspace is checked out, as ExtraFiles,
// the other cross-project key mechanism, is for a path under the workspace root.
// That matters here because this digest reaches a CONSUMER's key through the
// producing action, and a key that varied with the checkout directory would make
// every remote entry unshareable between a developer and CI.
//
// A member with no matching file contributes its empty digest rather than being
// skipped, so ADDING a manifest to a dependency moves the key exactly as
// editing one does. The per-member digests come from the CacheManager's memo, so
// one closure walk costs one stat per (member, pattern set) per CLI invocation.
// expander expands the input selectors the closure patterns name.
func closureInputsDigest(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob, cache *store.CacheManager, expander store.InputExpander) (string, error) {
	patterns := closureKeyPatterns(job)
	if len(patterns) == 0 || ws == nil || cache == nil || job == nil || job.Project == nil {
		return "", nil
	}
	members := ProjectDependencyClosure(ws, job.Project)
	if len(members) == 0 {
		return "", nil
	}
	// The closure is already in canonical project-id order, but sort the parts
	// anyway: the digest must not depend on the graph walk's ordering.
	parts := make([]string, 0, len(members))
	for _, member := range members {
		// Each member stops at its own nested roots, as the seed does in
		// KeyFilePatterns: a nested project that is a member of the closure
		// contributes its own digest.
		memberPatterns := workspacemodel.StopAtNestedRoots(ws, member, patterns, job.ReadsNestedProjects())
		digest, err := cache.HashFiles(filepath.Join(ws.Root, member.Path), memberPatterns, expander, JobConfigScope(ws, job))
		if err != nil {
			return "", fmt.Errorf("closure inputs for %s: %w", member.ID, err)
		}
		parts = append(parts, member.Path+"\x00"+digest)
	}
	sort.Strings(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x01")))
	return "closureFiles:" + hex.EncodeToString(sum[:]), nil
}

// closureInputsContext is what closureInputsDigest folds, but the contents of
// the files it reads: the closure's patterns and the directories of its
// members.
func closureInputsContext(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob) string {
	patterns := closureKeyPatterns(job)
	if len(patterns) == 0 || ws == nil || job == nil || job.Project == nil {
		return ""
	}
	members := ProjectDependencyClosure(ws, job.Project)
	if len(members) == 0 {
		return ""
	}
	parts := make([]string, 0, len(members)+len(patterns))
	for _, member := range members {
		parts = append(parts, member.Path)
	}
	sort.Strings(parts)
	parts = append(parts, patterns...)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x01")))
	return "closureContext:" + hex.EncodeToString(sum[:])
}

// invocationProducerDigest returns the action digest of the producer whose
// invocation-scoped resource this job consumes, or "" when the job consumes
// none.
//
// The recursion terminates because a consumer is transitively DOWNSTREAM of its
// producer in an acyclic plan, so following producer links strictly ascends the
// graph.
func invocationProducerDigest(
	ws *workspacemodel.Workspace,
	job *jobmodel.ScheduledJob,
	commandParams map[string]any,
	versions RunVersions,
	cache *store.CacheManager,
	hashes map[string]string,
	selection bool,
) (string, error) {
	if job == nil || job.InvocationProducer == nil {
		return "", nil
	}
	digest, err := ComputeJobCacheHashWith(ws, job.InvocationProducer, commandParams, versions, cache, hashes, selection)
	if err != nil {
		return "", err
	}
	return digest, nil
}

// CacheKeyDependencies names every plan key whose cache hash contributes to
// this job's key, directly or through the producing action of an
// invocation-scoped resource it consumes.
//
// The execution path copies only the entries it needs out of the shared hash
// map, so it has to ask for the producer's dependencies too — otherwise a
// consumer's key would be computed from a smaller upstream set at execution
// time than PrecomputeKeys used, and the two would name different addresses for
// the same work.
func CacheKeyDependencies(job *jobmodel.ScheduledJob) []string {
	if job == nil || job.InvocationProducer == nil {
		return job.DependsOn
	}
	keys := append([]string(nil), job.DependsOn...)
	for producer := job.InvocationProducer; producer != nil; producer = producer.InvocationProducer {
		keys = append(keys, producer.DependsOn...)
	}
	return keys
}

// jobContractDigest is the task-contract digest stamped on the job's manifest
// task at discovery (extensionmodel.Resolve / pipeline expansion). Empty for jobs
// with no manifest task; the key treats that as a stable value.
func jobContractDigest(job *jobmodel.ScheduledJob) string {
	if job == nil || job.JobDef == nil {
		return ""
	}
	return job.JobDef.ContractDigest
}

// keyedSelectedProjectIDs is what job's key holds of the run's selection: the
// ids of the projects the plan handed a workspace-once job, or none for a job
// whose task declares it reads no selection, whose context then carries none
// either (jobmodel.ReadsNoSelection).
func keyedSelectedProjectIDs(job *jobmodel.ScheduledJob) []string {
	if jobmodel.ReadsNoSelection(job) {
		return nil
	}
	return SelectedProjectIDs(job.SelectedProjects)
}

func SelectedProjectIDs(projects []*workspacemodel.Project) []string {
	if len(projects) == 0 {
		return nil
	}
	ids := make([]string, 0, len(projects))
	seen := make(map[string]bool, len(projects))
	for _, project := range projects {
		if project == nil {
			continue
		}
		id := project.ID
		if id == "" {
			id = project.Name
		}
		if id == "" {
			id = project.Path
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil
	}
	sort.Strings(ids)
	return ids
}

// ResultEmittedMeta reports whether the job subprocess emitted a "meta" event.
// The extension SDK emits meta only once the job binary starts its own logic,
// so its presence rules out a wrapper bail-out (e.g. an unavailable Go
// toolchain, or an empty project) that emits a bare SKIP before the job runs.
func ResultEmittedMeta(result *jobmodel.JobResult) bool {
	if result.EmittedMeta {
		return true
	}
	for i := range result.Events {
		if result.Events[i].Type == jobmodel.EventTypeMeta {
			return true
		}
	}
	return false
}

// ResultIsHostUnsupported reports whether the task marked its result as
// describing the host rather than its inputs: the error code
// host-unsupported, on a failure or a skip.
func ResultIsHostUnsupported(result *jobmodel.JobResult) bool {
	return result != nil && result.Error != nil && result.Error.Code == extproto.HostUnsupportedFailureCode
}

// ResultNamesUnavailableService reports whether the task's result carries a
// diagnostic with the code service-unavailable: the result depends on a
// service's state, which the key does not read, so no entry stores it.
func ResultNamesUnavailableService(result *jobmodel.JobResult) bool {
	if result == nil {
		return false
	}
	diagnostics, _, _, _ := jobmodel.RecordsFromEvents(result.Events)
	for _, diagnostic := range diagnostics {
		if diagnostic.Code == extproto.UnavailableServiceDiagnosticCode {
			return true
		}
	}
	return false
}

// TaskIsDeterministic reports whether the job's task declares that its result is
// fully determined by its cache key (cache.deterministic). Tasks whose outcome
// depends on host or runtime state outside the key leave this false. Tasks
// whose skip path depends on env vars must declare those vars as env inputs so
// the key captures them.
func TaskIsDeterministic(job *jobmodel.ScheduledJob) bool {
	return job.JobDef.TaskCachePolicy != nil && job.JobDef.TaskCachePolicy.Deterministic
}

// IsCacheableResult reports whether a freshly executed job result should be
// written to the cache. Successful results always are.
//
// A "skipped" result is cached only when BOTH hold:
//   - the task is declared deterministic, so the skip is a function of the
//     cache-key inputs (e.g. "this library has no main package to describe")
//     and not of runtime state the key does not capture; and
//   - the job actually ran before skipping (a meta event was emitted), ruling
//     out wrapper bail-outs that skip before the job starts (e.g. an
//     unavailable Go toolchain), which depend on host state.
//
// Both guards are required: the first excludes in-job skips that depend on
// state outside the cache key; the second excludes env-dependent pre-job skips.
// Caching either would let one environment poison a later run that should do
// real work.
//
// A deterministic task's skip that carries the host-unsupported error code is
// never cached either: the task says the skip describes the host, such as a
// network failure, and not its inputs (protocolcli.RecordedSkipContract).
func IsCacheableResult(job *jobmodel.ScheduledJob, result *jobmodel.JobResult) bool {
	switch result.Status {
	case "success":
		return true
	case "skipped":
		return TaskIsDeterministic(job) && ResultEmittedMeta(result) && !ResultIsHostUnsupported(result)
	default:
		return false
	}
}
