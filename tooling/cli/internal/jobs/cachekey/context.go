package cachekey

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey/framing"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// JobContextProjectRef locates one project a context references — a member of
// the current project's dependency closure. It carries exactly what a consumer
// needs to read that project's files: its identity and both path forms.
type JobContextProjectRef struct {
	ID       string `json:"id,omitempty"`
	Name     string `json:"name"`
	Path     string `json:"path"`
	FullPath string `json:"fullPath"`
	// SourceName is the declared identity, the same member selectedProjects
	// carries. The protocol defines ONE project-reference shape so a consumer
	// reads a reference the same way wherever it appears; populating it in only
	// one of the two places would make that false in the direction that bites —
	// a consumer reading a closure member would see an empty declared identity
	// and take it for "nothing was declared" rather than "nobody said".
	SourceName string `json:"sourceName,omitempty"`
	// Version is the resolved effective version, the same member
	// selectedProjects carries, and populated here for the same one-shape
	// reason as SourceName.
	Version string `json:"version,omitempty"`
	// Dependencies are the ids of the projects this one depends on DIRECTLY,
	// from the resolved graph. The closure this reference lives in answers what
	// a project transitively reaches; this answers what it declared, which is
	// what a rule ABOUT the graph reads. Populated in every carrier for the same
	// one-shape reason as SourceName.
	Dependencies []string `json:"dependencies,omitempty"`
	// Config is the authored putnami.json, re-encoded from the loader's parsed
	// workspace-protocol value. It is populated only for the complete membership:
	// that is where a consumer answers questions about sibling projects.
	Config json.RawMessage `json:"config,omitempty"`
	// Extensions are the extension references the project resolves to: its
	// putnami.json list, else the provider's view, else its scope's. Set on
	// workspaceProjects only, as Config is.
	Extensions []string `json:"extensions,omitempty"`
	// Type is the resolved classification: the authored putnami.json type, else
	// the provider probe's, else "application". Set on workspaceProjects only,
	// as Config is, and always set there, so a workspace task tells a workload
	// from a library without reading Config, which holds only the authored half.
	Type string `json:"type,omitempty"`
	// RunsWith are the projects this one runs with: the authored putnami.json
	// list, else the provider probe's. Set on workspaceProjects only, as Config
	// is, so a task that composes a workload reads the providers a native
	// manifest declares without reading Config, which holds only the authored
	// list.
	RunsWith []string `json:"runsWith,omitempty"`
	// ModuleGraphDependencies are the ids among Dependencies that only the
	// project's module graph needs: its provider attributed every entry that
	// reaches them to module-graph. Set on workspaceProjects only, as Config
	// is, so the architecture contract leaves those edges out of the project
	// dependencies it observes.
	ModuleGraphDependencies []string `json:"moduleGraphDependencies,omitempty"`
	// BoundProvider is, for a generated client, the project the core binds it
	// to: the one other project whose committed contract declares the
	// client's service, as the graph's contract edge resolves it
	// (DependencyGraph.ContractProviderOf). Set on
	// workspaceProjects only, as Config is; empty for a project that is no
	// client and for a client no single project declares the service of.
	BoundProvider string `json:"boundProvider,omitempty"`
}

// JobContextVersion describes the computed version metadata in the context file.
type JobContextVersion struct {
	Base string `json:"base"`
	Full string `json:"full"`
	SHA  string `json:"sha"`
	// Branch is the checked-out branch. It is provenance, not a channel: which
	// channels a publication advances is the release set's business.
	Branch string `json:"branch"`
	// Tag is the line tag HEAD carries, or "" when the commit is not a release
	// of this line. It is the tag itself — "ts/v0.4.0" — never a derived name.
	Tag    string `json:"tag"`
	Suffix string `json:"suffix"`
	// Tagged reports that HEAD carries this line's tag, so Base is the tag's
	// version and Full has no suffix.
	Tagged  bool `json:"tagged,omitempty"`
	IsDirty bool `json:"isDirty"`
	// Line is the scope path of the version line this version belongs to. ""
	// is the root line.
	Line string `json:"line,omitempty"`
}

// RunVersions is one run's version per version line, keyed by the line's scope
// path ("" is the root line).
//
// A repository releases its lines separately (D26), so there is no single "the
// version of this run": a TypeScript project and a Go module built by one
// command carry the versions of their own lines.
type RunVersions map[string]*JobContextVersion

// VersionInfoForProject returns the version of the line a project belongs to.
//
// A project whose line has no entry — a synthetic project in a test fixture, a
// line whose git state could not be read — falls back to the root line when the
// workspace declares one, and otherwise answers nil: a job then carries no
// version member, which is exactly what a run without git already did.
func VersionInfoForProject(versions RunVersions, project *workspacemodel.Project) *JobContextVersion {
	if len(versions) == 0 {
		return nil
	}
	line := ""
	if project != nil {
		line = project.Line
	}
	if info, ok := versions[line]; ok {
		return info
	}
	return versions[""]
}

// Primary is the version a whole-run report is filed under: the root line's
// when the workspace declares one, else the first line in sorted order.
//
// A run spans several lines and there is no single version for it, so this is
// deliberately a REPORTING answer only — the revision and branch a session
// report records, which every line shares because they come from one tree.
// Nothing that stamps an artifact or keys a cache may read it.
func (v RunVersions) Primary() *JobContextVersion {
	if info, ok := v[""]; ok {
		return info
	}
	lines := make([]string, 0, len(v))
	for line := range v {
		lines = append(lines, line)
	}
	sort.Strings(lines)
	if len(lines) == 0 {
		return nil
	}
	return v[lines[0]]
}

// LineBaseVersion is the base version of a project's line, or "" when no
// version was computed for it. It is the value the wire's project references
// and the workspace block carry: a package reference is a pair, and the version
// half of the pair is the line's, never a field an author declared.
func LineBaseVersion(versions RunVersions, project *workspacemodel.Project) string {
	if info := VersionInfoForProject(versions, project); info != nil {
		return info.Base
	}
	return ""
}

// ResolvedJobParams returns the exact resolved parameter bag delivered to a
// task. Keeping this projection shared by the job context and cache-key builder
// prevents the cache from hashing a different value than the subprocess reads.
func ResolvedJobParams(
	job *jobmodel.ScheduledJob,
	commandParams map[string]any,
	configDefaults map[string]any,
) map[string]any {
	params := MergeParamLayers(
		configDefaults,
		job.JobDef,
		job.JobDef.Defaults,
		job.Project,
		job.Extension.Name,
		jobmodel.JobCommandName(job),
		nil,
		commandParams,
	)

	ApplyBoundParams(params, job.JobDef.BoundParams)
	return params
}

// readsRegistries reports whether job's task reads a registry entry through
// a registries input port.
func readsRegistries(job *jobmodel.ScheduledJob) bool {
	policy := job.JobDef.TaskCachePolicy
	return policy != nil && policy.Key != nil && len(policy.Key.Registries) > 0
}

// unkeyedCIDefaultFlags returns the flags of job's command that declare a
// ciDefault and that its key does not read.
func unkeyedCIDefaultFlags(job *jobmodel.ScheduledJob) []string {
	keyed := map[string]bool{}
	if policy := job.JobDef.TaskCachePolicy; policy != nil && policy.Key != nil {
		for _, name := range policy.Key.Params {
			keyed[name] = true
		}
	}
	for name := range job.JobDef.BoundParams {
		keyed[name] = true
	}
	var names []string
	add := func(name string, def extensionmodel.FlagDefinition) {
		if def.CIDefault != nil && !keyed[name] {
			names = append(names, name)
		}
	}
	for name, def := range job.JobDef.Flags {
		add(name, def)
	}
	if job.Extension != nil {
		if command := job.Extension.Jobs[jobmodel.JobCommandName(job)]; command != nil {
			for name, def := range command.Flags {
				add(name, def)
			}
		}
	}
	sort.Strings(names)
	return names
}

// deliveredParamsIdentity returns the key material of the parameters a
// closed task of an extension without a catalog receives and does not
// declare: the project's effective registry entry of each ecosystem and the
// value of each flag with a ciDefault its key does not read. It is "" for any
// other task, and for one that receives neither, which keeps its key.
func deliveredParamsIdentity(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob, commandParams extensionmodel.ParamMap) string {
	if !toolchain.ClosesTaskEnvironment(job) || job.Extension.Environment != nil {
		return ""
	}
	h := sha256.New()
	framing.HashField(h, "format", []byte("delivered1"))
	folded := false
	if job.Project != nil {
		ecosystems := make([]string, 0, len(job.Project.Registries))
		for ecosystem := range job.Project.Registries {
			ecosystems = append(ecosystems, ecosystem)
		}
		sort.Strings(ecosystems)
		for _, ecosystem := range ecosystems {
			framing.HashField(h, "registries", []byte(ecosystem+"="+registryEntry(job, ecosystem)))
			folded = true
		}
	}
	if flags := unkeyedCIDefaultFlags(job); len(flags) > 0 {
		resolved := ResolvedJobParams(job, commandParams, JobConfigDefaults(ws, job))
		for _, name := range flags {
			value, ok := resolved[name]
			if !ok {
				value, ok = resolved[KebabToCamel(name)]
			}
			if !ok {
				continue
			}
			encoded, _ := json.Marshal(value)
			framing.HashField(h, "ci-default", []byte(name+"="+string(encoded)))
			folded = true
		}
	}
	if !folded {
		return ""
	}
	return "delivered=" + hex.EncodeToString(h.Sum(nil))
}

// DeliveredJobParams is the parameter bag BuildJobContext hands a task as
// ctx.Params. The batch key and the plan-time batch cap check read it through
// this one function, so neither can resolve a parameter differently from what
// the task receives.
func DeliveredJobParams(
	job *jobmodel.ScheduledJob,
	commandParams extensionmodel.ParamMap,
	configDefaults extensionmodel.ParamMap,
) extensionmodel.ParamMap {
	params := ResolvedJobParams(job, commandParams, configDefaults)
	// The project's effective registry endpoints, one raw entry per ecosystem,
	// travel to the task that publishes: an extension reads its own ecosystem's
	// entry and generates the native registry file from it, so no endpoint is
	// hard-coded in an extension or hand-written into a dotfile.
	//
	// Deliberately set AFTER ResolvedJobParams and never through BoundParams:
	// ResolvedJobParams is the exact projection the cache-key builder hashes, so
	// routing the endpoints through it would make a mirror change every task's
	// key and evict a store that holds the same bytes.
	withholds := toolchain.ClosesTaskEnvironment(job) && job.Extension.Environment != nil
	if len(job.Project.Registries) > 0 && (!withholds || readsRegistries(job) || toolchain.TaskReachesNetwork(job)) {
		params["registries"] = job.Project.Registries
	}
	// A closed task of an extension that declares a catalog, which can
	// declare a registries port, receives the registries only when it reads
	// them or reaches the network, and no parameter whose value follows the
	// CI variable (a flag with a ciDefault) unless its key reads it, as it
	// receives no CI variable. A task of an extension without a catalog
	// receives both.
	if withholds {
		for _, name := range unkeyedCIDefaultFlags(job) {
			delete(params, name)
			delete(params, KebabToCamel(name))
		}
	}
	return params
}

// JobConfigDefaults returns the workspace option layers that apply to a job's
// command and extension: options["*"], options[command], options[extension]
// and options[extension:command], merged in that order. A workspace without a
// config contributes nothing.
func JobConfigDefaults(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob) extensionmodel.ParamMap {
	if ws == nil || ws.Config == nil || job.Extension == nil {
		return nil
	}
	return ws.Config.GetCommandDefaults(jobmodel.JobCommandName(job), job.Extension.Name)
}

// ApplyBoundParams is the single precedence rule for planned task-local
// parameters. The planner uses it when a prerequisite command becomes the
// owner of another prerequisite, and BuildJobContext uses it at dispatch, so a
// synthetic value cannot activate a different plan than the task receives.
func ApplyBoundParams(params extensionmodel.ParamMap, bound extensionmodel.ParamMap) {
	// A literal step binding is an explicit task input, not another command
	// default. Apply it after every shared layer so a CLI/project value cannot
	// override the same exact spelling and so the value remains local to this
	// job. Alias projection happens exactly once for this layer: an authored
	// camelCase key wins over a derived alias in the same layer, while this
	// higher-precedence layer still overrides command and project defaults.
	ApplyProjectedParamLayer(params, bound)
}

// ProjectParamAliases is the one pure parameter projection shared by planning,
// invocation compatibility, and dispatch. It preserves every exact spelling,
// then adds deterministic kebab-to-camel aliases. An exact camelCase spelling
// always wins; when several legacy spellings collapse to the same alias, the
// lexicographically first source wins. Sources name the exact input spelling
// used for collision diagnostics.
func ProjectParamAliases(params extensionmodel.ParamMap) (extensionmodel.ParamMap, map[string]string) {
	projected := make(extensionmodel.ParamMap, len(params))
	sources := make(map[string]string, len(params))
	names := make([]string, 0, len(params))
	for name := range params {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		projected[name] = params[name]
		sources[name] = name
	}
	for _, name := range names {
		if !strings.Contains(name, "-") {
			continue
		}
		alias := canonicalParamName(name)
		if _, exact := params[alias]; exact {
			continue
		}
		if _, applied := projected[alias]; applied {
			continue
		}
		projected[alias] = params[name]
		sources[alias] = name
	}
	return projected, sources
}

// ApplyProjectedParamLayer applies one precedence layer after deriving its
// aliases. A higher-precedence kebab spelling therefore overrides a lower
// camelCase default, while an exact camel spelling within the same layer still
// wins over that layer's derived alias.
func ApplyProjectedParamLayer(destination, layer extensionmodel.ParamMap) {
	projected, _ := ProjectParamAliases(layer)
	for name, value := range projected {
		destination[name] = value
	}
}

// WorkspaceProjectsContext resolves the COMPLETE workspace membership into the
// context document's project references, in canonical project-id order.
//
// It is deliberately not a second view of the selection. The selection is what
// the run acts on; this is what the workspace contains, and a task whose subject
// is the workspace needs the second. The order is sorted by id — not
// ws.Projects order — because a membership answer must be the same bytes for the
// same workspace whichever run produced it, which is also what the contract
// validates.
func WorkspaceProjectsContext(ws *workspacemodel.Workspace, versions RunVersions) []JobContextProjectRef {
	return NewWorkspaceMembership(ws).Context(versions)
}

// WorkspaceMembership is the workspace membership of a job context, resolved
// once: every member's references, configuration encoding included, less the
// line version, which depends on the job (a cacheable job sees the tree
// version). A run builds one and stamps each job's versions on it, so the
// configuration of every project is encoded once per run rather than once per
// job context.
//
// It is a snapshot: a project changed after NewWorkspaceMembership is not seen.
// A run does not change its workspace's projects once it is planned.
type WorkspaceMembership struct {
	projects []*workspacemodel.Project
	refs     []JobContextProjectRef
}

// NewWorkspaceMembership resolves the membership of ws, in canonical
// project-id order. A nil workspace has no member.
func NewWorkspaceMembership(ws *workspacemodel.Workspace) *WorkspaceMembership {
	if ws == nil {
		return &WorkspaceMembership{}
	}
	members := make([]*workspacemodel.Project, 0, len(ws.Projects))
	for _, project := range ws.Projects {
		if project != nil {
			members = append(members, project)
		}
	}
	sort.Slice(members, func(i, j int) bool { return members[i].ID < members[j].ID })
	refs := make([]JobContextProjectRef, 0, len(members))
	moduleGraph := workspace.ModuleGraphDependencies(ws)
	for _, project := range members {
		refs = append(refs, JobContextProjectRef{
			ID:         project.ID,
			Name:       project.Name,
			SourceName: project.SourceName,
			Path:       project.Path,
			FullPath:   filepath.Join(ws.Root, project.Path),
			Config:     encodedProjectConfig(project),
			Extensions: slices.Clone(project.Extensions),
			Type:       workspaceMemberType(project),
			RunsWith:   slices.Clone(project.RunsWith),
			// The resolved DIRECT edges. Publishing them here is what makes the
			// member a graph rather than a listing: a consumer reading an entry
			// with no edge list inside this member knows the project declares
			// none, because a producer that publishes the membership has already
			// resolved the graph.
			Dependencies: DirectDependencyIDs(ws, project),
			// The direct edges no source of the project reads. They stay
			// in Dependencies above.
			ModuleGraphDependencies: moduleGraphDependencyIDs(ws, project, moduleGraph[project.ID]),
			// The provider the contract edge binds a generated client to,
			// never the client itself, so a supervisor reads it rather than
			// resolving a service itself.
			BoundProvider: ws.Graph.ContractProviderOf(project.ID),
		})
	}
	return &WorkspaceMembership{projects: members, refs: refs}
}

// Context returns the membership with each member's line version from
// versions, or nil when the workspace has no member. The returned slice is the
// caller's own; its members share the snapshot's slices and encoded
// configurations, which no caller writes.
func (m *WorkspaceMembership) Context(versions RunVersions) []JobContextProjectRef {
	if m == nil || len(m.refs) == 0 {
		return nil
	}
	out := slices.Clone(m.refs)
	for i := range out {
		out[i].Version = LineBaseVersion(versions, m.projects[i])
	}
	return out
}

// defaultProjectType is the classification of a project that neither its
// putnami.json nor its provider classified.
const defaultProjectType = "application"

// workspaceMemberType returns the classification a workspaceProjects entry
// carries: the resolved type, else the workspace default. The member is never
// empty, so a consumer reads an entry without it as one from a producer that
// predates the member.
func workspaceMemberType(project *workspacemodel.Project) string {
	if project.Type == "" {
		return defaultProjectType
	}
	return project.Type
}

// encodedProjectConfig re-encodes the authored putnami.json the loader parsed.
//
// A config that will not re-encode is omitted rather than failing every job in
// the workspace: the raw member is an optional refinement, while the loader's
// strict diagnostics remain the authority for invalid authored configuration.
func encodedProjectConfig(project *workspacemodel.Project) json.RawMessage {
	if project == nil || project.Config == nil {
		return nil
	}
	encoded, err := json.Marshal(project.Config)
	if err != nil {
		return nil
	}
	return encoded
}

// DirectDependencyIDs returns a project's resolved direct in-workspace
// dependency ids, sorted.
//
// The graph is core's answer, not a re-read of the manifest: name→id
// translation, scope-include edges and provider-probed edges are all decided
// during resolution, and a consumer that walked putnami.json itself would build
// a different graph. Sorted because two runs over one workspace must produce
// byte-identical documents; the graph's own slice order is insertion order.
func DirectDependencyIDs(ws *workspacemodel.Workspace, project *workspacemodel.Project) []string {
	if ws == nil || project == nil || ws.Graph == nil {
		return nil
	}
	deps := ws.Graph.DependenciesOf(project.ID)
	if len(deps) == 0 {
		return nil
	}
	ids := append([]string(nil), deps...)
	sort.Strings(ids)
	return ids
}

// moduleGraphDependencyIDs keeps, of the project's module-graph dependencies,
// those its resolved direct edges carry, so the member is a subset of
// Dependencies as the job contract requires.
func moduleGraphDependencyIDs(ws *workspacemodel.Workspace, project *workspacemodel.Project, candidates []string) []string {
	if len(candidates) == 0 {
		return nil
	}
	direct := DirectDependencyIDs(ws, project)
	return slices.DeleteFunc(slices.Clone(candidates), func(id string) bool { return !slices.Contains(direct, id) })
}

// ProjectDependencyClosure returns the project's in-workspace dependency
// closure — itself plus every project reachable through its dependency edges —
// in the graph's canonical project-id order.
//
// It is core's SINGLE definition of "the closure", and three surfaces read it:
// the job context's project.dependencyClosure (what a task actually walks at
// runtime), the plan-time `closureFiles` activation gate, and the `closure`
// cache-key input. A gate, a key and a task that each computed their own answer
// is exactly how a step gets dropped for a project whose need is transitive, or
// gets a stored verdict keyed on a smaller set of inputs than it read.
func ProjectDependencyClosure(ws *workspacemodel.Workspace, project *workspacemodel.Project) []*workspacemodel.Project {
	if ws == nil || project == nil {
		return nil
	}
	ids := []string{project.ID}
	if ws.Graph != nil {
		ids = ws.Graph.TransitiveDependenciesOf(ids)
	}
	members := make([]*workspacemodel.Project, 0, len(ids))
	for _, id := range ids {
		if member := ws.ProjectByID(id); member != nil {
			members = append(members, member)
		}
	}
	return members
}

// ProjectClosureRoots returns the absolute directory of every member of the
// project's dependency closure, in the closure's canonical order.
func ProjectClosureRoots(ws *workspacemodel.Workspace, project *workspacemodel.Project) []string {
	members := ProjectDependencyClosure(ws, project)
	roots := make([]string, 0, len(members))
	for _, member := range members {
		roots = append(roots, filepath.Join(ws.Root, member.Path))
	}
	return roots
}

func JobExtensionRoot(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob) string {
	if job == nil || job.Extension == nil {
		return ""
	}
	if ws == nil || ws.Root == "" || job.Extension.RelPath == "" {
		return job.Extension.Path
	}
	relPath := strings.TrimLeft(job.Extension.RelPath, `/\`)
	relPath = filepath.FromSlash(strings.ReplaceAll(relPath, `\`, `/`))
	relPath = filepath.Clean(relPath)
	if relPath == "." || relPath == ".." || strings.HasPrefix(relPath, ".."+string(filepath.Separator)) {
		return job.Extension.Path
	}
	return filepath.Join(ws.Root, relPath)
}

// KebabToCamel converts a kebab-case string to camelCase.
// e.g., "config-path" → "configPath", "put-registry-url" → "putRegistryUrl"
func KebabToCamel(s string) string {
	parts := strings.Split(s, "-")
	for i := 1; i < len(parts); i++ {
		if len(parts[i]) > 0 {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
	}
	return strings.Join(parts, "")
}

// canonicalParamName is the shared spelling rule for task-local parameters.
// The runtime exposes kebab-case inputs through their camelCase alias, so any
// planner compatibility or collision check must use this exact projection too.
func canonicalParamName(name string) string {
	if !strings.Contains(name, "-") {
		return name
	}
	return KebabToCamel(name)
}
