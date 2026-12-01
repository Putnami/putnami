// Package compose is the supervisor of `putnami serve` and the composition
// `putnami qualify --target local` serves (ADR 0005 of @putnami/dev).
//
// A composition's members are the selected serveable projects and the
// transitive closure of their upstream: the projects each one's runsWith
// names, resolved by project name then by project id, and the provider the
// core binds each generated client among its direct dependencies to. Members
// start in waves, each once its upstream is ready. Every member binds an
// ephemeral port behind its address, a listener of the proxy package that
// stays stable across restarts, receives the addresses of its upstream and its
// own database binding through CONFIG_DATA, and is ready when its typed ready
// event arrives.
// A composition that dies without tearing itself down leaves a lease the next
// invocation reaps.
package compose

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	pdb "go.putnami.dev/protocol/database"
	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/infra"
)

// serveCommand is the command each member's serve run requests: the
// development verb @putnami/dev declares, which the member's language
// extension runs.
const serveCommand = "serve"

// DatabaseBinding is one datasource a member declares in its committed
// infra/requirements.json, and the physical database the composition gave it.
type DatabaseBinding struct {
	// Datasource is the requirement name, which is also the key of the
	// `database.databases` map the member's runtime reads.
	Datasource string
	// Schema is the requirement's first schema, or "public".
	Schema string
	// Database is the physical database name: one the composition keeps for
	// the worktree (keptDatabaseName) or one it drops at its end
	// (databaseName) on an isolating provider, the provided server's own
	// database otherwise. Empty until the databases phase ran.
	Database string

	// connection carries the credentials. Unexported so no output projection
	// can reach it; configData is its only reader.
	connection *pdb.Connection
}

// Member is one workload of a composition.
type Member struct {
	// Project is the member's workspace project.
	Project *Project
	// Selected reports that the invocation selected the member, rather than
	// the upstream closure adding it.
	Selected bool
	// Watch reports that the member's serve run watches its files. Up sets it.
	Watch bool
	// Address is http://127.0.0.1:<member port>, stable for the composition's
	// lifetime, and from one run of the worktree to the next on its primary
	// run. Empty until the proxies phase ran.
	Address string
	// BackendPort is the port the member announced in its typed ready event; 0
	// while it is starting or restarting. Read it through Composition.Status
	// once the composition is running: a live composition updates it.
	BackendPort int
	// Databases are the member's datasources, one per database requirement.
	Databases []DatabaseBinding

	// upstream are the members this one calls: the members its runsWith names,
	// in declaration order, then the providers its generated clients are bound
	// to, in dependency order.
	upstream []*Member
	// excludedUpstream are the excluded projects this one calls: they start
	// nowhere, but their address reaches this member like a provider's.
	excludedUpstream []*Member
	// clientServices are, per upstream member, the service ids of the
	// member's generated clients the core binds to it.
	clientServices map[*Member][]string
	// serviceIDs are the client-contract service ids this member declares as a
	// provider; nil when it commits no contract.
	serviceIDs []string
	// notes are non-fatal planning observations, such as a provider without a
	// committed client contract or a client bound to no provider.
	notes []string
}

// Selection is what an invocation asks a composition to serve: the projects
// it selects, the serveable projects of the workspace, and the projects it
// excludes, each by project id.
type Selection struct {
	// Serveable are the projects the CLI plans a serve step for when the
	// project is named directly. Nil applies compose's own rule
	// (checkServeable), and a selected project it refuses is an error.
	Serveable []string
	// Selected are the projects the invocation selects.
	Selected []string
	// Excluded are the projects --exclude names: never members, even upstream.
	Excluded []string
	// WholeWorkspace reports that the invocation named no selector, so every
	// member watches.
	WholeWorkspace bool
}

// Plan is a composition's members, wave by wave.
type Plan struct {
	// Target is the selected member when the selection has exactly one; nil
	// otherwise.
	Target *Member
	// Members are in start order: wave by wave, each wave by project id.
	Members []*Member
	// Waves are the members that start together: a member's wave follows the
	// waves of every member upstream of it, except the members of its own
	// cycle, which share its wave.
	Waves [][]*Member
	// Skipped are the selected projects that are not serveable, by id.
	Skipped []string
	// Excluded are the excluded projects upstream of a member, by project id:
	// each gets an address its dependants receive, and nothing starts it.
	Excluded []*Member
}

// Member returns the plan's member for a project id.
func (p *Plan) Member(projectID string) (*Member, bool) {
	for _, member := range p.Members {
		if member.Project.ID == projectID {
			return member, true
		}
	}
	return nil, false
}

// ProjectIDs lists the members' project ids in start order.
func (p *Plan) ProjectIDs() []string {
	ids := make([]string, 0, len(p.Members))
	for _, member := range p.Members {
		ids = append(ids, member.Project.ID)
	}
	return ids
}

// SelectedIDs lists the selected members' project ids in start order.
func (p *Plan) SelectedIDs() []string {
	ids := []string{}
	for _, member := range p.Members {
		if member.Selected {
			ids = append(ids, member.Project.ID)
		}
	}
	return ids
}

// PlanFor resolves the composition of one target, as `putnami qualify
// --target local` composes it: PlanSystem of a selection of target alone,
// under compose's own serveable rule. A target that rule refuses is an error.
func PlanFor(ws *Workspace, target *Project) (*Plan, error) {
	if ws == nil || target == nil {
		return nil, newError(CodeUnknownMember, "", PhasePlan, "no workspace or target project")
	}
	return PlanSystem(ws, Selection{Selected: []string{target.ID}})
}

// PlanSystem resolves the members of a selection (ADR 0005 §3 and §4): the
// selected serveable projects and the transitive closure of their upstream
// within the serveable set, minus the excluded projects. A member's upstream
// is the projects its runsWith names and the provider the core binds each
// generated client among its direct dependencies to, module-graph
// dependencies aside. The closure goes through members only: a library a
// member imports adds nothing.
//
// A selected project that is not serveable is skipped (Plan.Skipped); a
// selection with no serveable project is CodeNothingToServe. A runsWith name
// that resolves to no project is CodeUnknownMember. An upstream project that
// is not serveable, a client bound to no provider and an excluded upstream
// project are notes of the member that names them. Members that form a cycle
// start in one wave.
func PlanSystem(ws *Workspace, sel Selection) (*Plan, error) {
	if ws == nil {
		return nil, newError(CodeUnknownMember, "", PhasePlan, "no workspace")
	}
	serveable := func(project *Project) bool { return checkServeable(ws, project) == nil }
	if sel.Serveable != nil {
		set := make(map[string]bool, len(sel.Serveable))
		for _, id := range sel.Serveable {
			set[id] = true
		}
		serveable = func(project *Project) bool { return set[project.ID] }
	}
	excluded := make(map[string]bool, len(sel.Excluded))
	for _, id := range sel.Excluded {
		excluded[id] = true
	}

	plan := &Plan{Skipped: []string{}}
	byID := make(map[string]*Member)
	var queue []*Member
	add := func(project *Project) *Member {
		if member, ok := byID[project.ID]; ok {
			return member
		}
		member := &Member{Project: project, clientServices: map[*Member][]string{}}
		byID[project.ID] = member
		queue = append(queue, member)
		return member
	}
	var seeds []*Member
	for _, id := range sortedUnique(sel.Selected) {
		project := ws.ProjectByID(id)
		if project == nil || excluded[id] {
			continue
		}
		if sel.Serveable == nil {
			if err := checkServeable(ws, project); err != nil {
				return nil, err
			}
		}
		if !serveable(project) {
			plan.Skipped = append(plan.Skipped, id)
			continue
		}
		member := add(project)
		member.Selected = true
		seeds = append(seeds, member)
	}
	if len(seeds) == 0 {
		message := "the selection names no serveable project"
		if len(plan.Skipped) > 0 {
			message += "; not serveable: " + strings.Join(plan.Skipped, ", ")
		}
		return nil, newError(CodeNothingToServe, "", PhasePlan, message)
	}

	// The closure walks through excluded projects, whose upstream still
	// serves the members that need it, and drops them afterwards.
	for len(queue) > 0 {
		member := queue[0]
		queue = queue[1:]
		link := func(project *Project, service string) {
			if project.ID == member.Project.ID {
				return
			}
			provider := add(project)
			if !slices.Contains(member.upstream, provider) {
				member.upstream = append(member.upstream, provider)
			}
			if service != "" && !slices.Contains(member.clientServices[provider], service) {
				member.clientServices[provider] = append(member.clientServices[provider], service)
			}
		}
		for _, name := range member.Project.RunsWith {
			dependency := resolveRunsWith(ws, name)
			if dependency == nil {
				return nil, newError(CodeUnknownMember, member.Project.ID, PhasePlan,
					fmt.Sprintf("runsWith %q names no project of this workspace (looked up by name, then by id)", name))
			}
			if !serveable(dependency) {
				member.notes = append(member.notes, fmt.Sprintf("runsWith %s is not serveable; it is not started", dependency.ID))
				continue
			}
			link(dependency, "")
		}
		for _, id := range member.Project.Dependencies {
			if slices.Contains(member.Project.ModuleGraphDependencies, id) {
				continue
			}
			client := ws.ProjectByID(id)
			service := client.generatedService()
			if service == "" {
				continue
			}
			provider := ws.ProjectByID(client.BoundProvider)
			switch {
			case client.BoundProvider == "" || provider == nil:
				member.notes = append(member.notes, fmt.Sprintf("client %s of service %s is bound to no provider of this workspace; its service may be external", client.ID, service))
			case !serveable(provider):
				member.notes = append(member.notes, fmt.Sprintf("provider %s of client %s is not serveable; it is not started", provider.ID, client.ID))
			default:
				link(provider, service)
			}
		}
	}

	var members []*Member
	excludedUpstream := map[*Member]bool{}
	for _, member := range byID {
		if excluded[member.Project.ID] {
			continue
		}
		kept := member.upstream[:0:0]
		for _, provider := range member.upstream {
			if excluded[provider.Project.ID] {
				member.notes = append(member.notes, fmt.Sprintf("upstream %s is excluded; it is not started, and its address is %s's to serve", provider.Project.ID, provider.Project.ID))
				member.excludedUpstream = append(member.excludedUpstream, provider)
				excludedUpstream[provider] = true
				continue
			}
			kept = append(kept, provider)
		}
		member.upstream = kept
		databases, err := databaseRequirements(ws.Root, member.Project)
		if err != nil {
			return nil, err
		}
		member.Databases = databases
		members = append(members, member)
	}
	sort.Slice(members, func(i, j int) bool { return members[i].Project.ID < members[j].Project.ID })

	plan.Waves = waves(members)
	for _, wave := range plan.Waves {
		plan.Members = append(plan.Members, wave...)
	}
	if len(seeds) == 1 {
		plan.Target = seeds[0]
	}

	for provider := range excludedUpstream {
		plan.Excluded = append(plan.Excluded, provider)
	}
	sort.Slice(plan.Excluded, func(i, j int) bool { return plan.Excluded[i].Project.ID < plan.Excluded[j].Project.ID })

	for _, member := range plan.Members {
		for _, provider := range slices.Concat(member.upstream, member.excludedUpstream) {
			if provider.serviceIDs != nil || slices.Contains(provider.notes, noContractNote) {
				continue
			}
			ids, err := providerServiceIDs(ws.Root, provider.Project)
			if err != nil {
				return nil, err
			}
			if len(ids) == 0 {
				provider.notes = append(provider.notes, noContractNote)
				continue
			}
			provider.serviceIDs = ids
		}
	}
	return plan, nil
}

// waves groups members, sorted by project id, into start waves: the strongly
// connected components of the upstream graph (Tarjan), each in the wave after
// the latest wave of the components upstream of it. Each wave is sorted by
// project id.
func waves(members []*Member) [][]*Member {
	index := make(map[*Member]int, len(members))
	low := make(map[*Member]int, len(members))
	onStack := make(map[*Member]bool, len(members))
	component := make(map[*Member]int, len(members))
	var stack []*Member
	var components [][]*Member
	next := 0
	var connect func(member *Member)
	connect = func(member *Member) {
		index[member], low[member] = next, next
		next++
		stack = append(stack, member)
		onStack[member] = true
		for _, provider := range member.upstream {
			if _, seen := index[provider]; !seen {
				connect(provider)
				low[member] = min(low[member], low[provider])
			} else if onStack[provider] {
				low[member] = min(low[member], index[provider])
			}
		}
		if low[member] != index[member] {
			return
		}
		var scc []*Member
		for {
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			onStack[top] = false
			component[top] = len(components)
			scc = append(scc, top)
			if top == member {
				break
			}
		}
		components = append(components, scc)
	}
	for _, member := range members {
		if _, seen := index[member]; !seen {
			connect(member)
		}
	}
	// Tarjan completes a component only after every component it reaches,
	// so components are already in upstream-first order.
	level := make([]int, len(components))
	depth := 0
	for c, scc := range components {
		for _, member := range scc {
			for _, provider := range member.upstream {
				if p := component[provider]; p != c {
					level[c] = max(level[c], level[p]+1)
				}
			}
		}
		depth = max(depth, level[c]+1)
	}
	result := make([][]*Member, depth)
	for c, scc := range components {
		result[level[c]] = append(result[level[c]], scc...)
	}
	for _, wave := range result {
		sort.Slice(wave, func(i, j int) bool { return wave[i].Project.ID < wave[j].Project.ID })
	}
	return result
}

// sortedUnique returns ids sorted and without duplicates.
func sortedUnique(ids []string) []string {
	out := slices.Clone(ids)
	sort.Strings(out)
	return slices.Compact(out)
}

// resolveRunsWith resolves a runsWith entry by project name, then by id.
func resolveRunsWith(ws *Workspace, name string) *Project {
	if project := ws.ProjectByName(name); project != nil {
		return project
	}
	return ws.ProjectByID(name)
}

// checkServeable rejects the members compose can never start.
func checkServeable(ws *Workspace, project *Project) error {
	switch project.Type {
	case "library", "image":
		return newError(CodeNotServeable, project.ID, PhasePlan,
			fmt.Sprintf("a %s project has no workload to serve", project.Type))
	}
	if project.Config != nil && project.Config.Disable != nil && disablesServe(project.Config.Disable.Jobs) {
		return newError(CodeServeDisabled, project.ID, PhasePlan,
			"the project's putnami.json disables a command whose traits declare the serve workload")
	}
	if ws.Config != nil && ws.Config.Disable != nil && disablesServe(ws.Config.Disable.Jobs) {
		return newError(CodeServeDisabled, project.ID, PhasePlan,
			"the workspace configuration disables a command whose traits declare the serve workload")
	}
	return nil
}

// disablesServe reports whether a disable.jobs list turns off the serve
// command, either for every extension or for one ("@putnami/go:serve").
func disablesServe(disabled []string) bool {
	for _, entry := range disabled {
		if entry == serveCommand || strings.HasSuffix(entry, ":"+serveCommand) {
			return true
		}
	}
	return false
}

// databaseRequirements reads the member's committed, generator-owned
// infra/requirements.json. A project without one declares no database.
func databaseRequirements(workspaceRoot string, project *Project) ([]DatabaseBinding, error) {
	path := infra.ProjectRequirementsPath(filepath.Join(workspaceRoot, project.Path))
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	manifest, diags := infra.LoadGeneratedPerProjectManifest(path)
	if diag.HasErrors(diags) || manifest == nil {
		return nil, newError(CodeInvalidRequirement, project.ID, PhasePlan,
			"infra/requirements.json is invalid: "+firstErrorMessage(diags))
	}
	bindings := make([]DatabaseBinding, 0, len(manifest.Databases))
	for _, database := range manifest.Databases {
		if database.Engine != infra.EnginePostgres {
			return nil, newError(CodeInvalidRequirement, project.ID, PhasePlan,
				fmt.Sprintf("datasource %q needs engine %q; compose provisions postgres only", database.Name, database.Engine))
		}
		schema := "public"
		if len(database.Schemas) > 0 && database.Schemas[0] != "" {
			schema = database.Schemas[0]
		}
		bindings = append(bindings, DatabaseBinding{Datasource: database.Name, Schema: schema})
	}
	return bindings, nil
}

func firstErrorMessage(diags []diag.Diagnostic) string {
	for _, d := range diags {
		if d.Severity == diag.Error {
			return d.String()
		}
	}
	return "unreadable manifest"
}
