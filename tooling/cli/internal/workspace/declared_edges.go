package workspace

import (
	"fmt"
	"sort"
	"strings"

	model "go.putnami.dev/cli/model/workspace"
	diag "go.putnami.dev/protocol/diagnostic"
	wsproto "go.putnami.dev/protocol/workspace"
)

// The declared-edge check.
//
// The reference graph is the one derived from real imports. An edge a manifest
// declares and no import backs is a PHANTOM: it propagates impact to a project
// that reads nothing of the change, it orders a schedule nothing waits for, and
// it opens an import boundary the visibility check can never enforce, because
// no import crosses it.
//
// It runs where the visibility check runs, at the end of every synchronization,
// and for the same reason: this is the first moment the graph is real. Every
// edge carries the manifest family it came from, and a provider attributes an
// import family only to an edge its own sources import — so "declared" here is
// the provider's own statement that nothing reads the target.
//
// THREE BACKINGS make an edge real, and an edge with any of them is never
// reported:
//
//   - an IMPORT: the provider attributed the edge to its own manifest family
//     after reading the project's sources, or to the graph of the build tool a
//     delegated stack runs, which performs the edge (wsproto
//     DependencySource.Backs);
//   - a CONTRACT: a generated client reads its provider's committed contract.
//     It backs the contract edge itself, not a `dependencies` entry that
//     duplicates it — see ContractBacked;
//   - a DECLARED INPUT: the dependent declares a file input that reads inside
//     the dependency (`options.<layer>.filePatterns`, `build.assets[].from`,
//     `options.generate.assets[].from`). The build hashes those bytes into the
//     dependent's key and a change to them selects it, so the edge is exactly
//     as real as an import — it is simply declared instead of imported.
//
// UNKNOWN is not DECLARED. A project for which no provider reported a
// `dependencySources` map at all has an unattributed edge set: nothing has said
// which of its edges its sources import, and reading that silence as "none of
// them" would report every edge of a whole ecosystem as a phantom. Such a
// project is skipped and named once in the diagnostics, when one of its entries
// names a workspace project: an entry naming none is never judged. An entry
// ABSENT from a map a provider did report stays `declared`, and an EMPTY map is
// a report: there the provider answered, and the answer is that nothing imports
// it.
//
// Four classes, one per file a phantom can live in:
//
//  1. A putnami.json `dependencies` entry whose target no import and no
//     contract edge reaches.
//  2. A go.mod `require` or `replace` of a workspace module no Go file of the
//     project imports.
//  3. A package.json `workspace:` dependency (or `putnami.dependencies` entry)
//     naming a workspace package no source file of the project imports.
//     devDependencies are NOT in scope: a `workspace:` devDependency is an
//     edge only when a source imports it, so the provider does not report an
//     unimported one, such as an extension request the build runs.
//  4. An orphan generatedFrom: a putnami.json `generatedFrom` whose service no
//     single provider of this workspace declares.
//
// The check reports; `putnami deps prune` repairs what it has a writer for and
// names the edit to make for the rest, and the check's advice says exactly
// that. The mode decides whether a report also refuses.

// declaredEdgeClass names the declaration a finding is about, which is the file
// that has to change for it to go away.
type declaredEdgeClass string

// The declared-edge classes.
const (
	// DeclaredEdgeProjectConfig is a putnami.json `dependencies` entry.
	DeclaredEdgeProjectConfig declaredEdgeClass = "putnami-json"
	// DeclaredEdgeOrphanClient is a putnami.json `generatedFrom` whose service no
	// single provider declares.
	DeclaredEdgeOrphanClient declaredEdgeClass = "generated-from"
	// DeclaredEdgeManifest is an edge a PROVIDER reported and attributed to no
	// import: the project's own language manifest states it and its sources do
	// not read it. Which manifest that is, and how to edit it, belongs to the
	// ecosystem rather than to the workspace model — `deps prune` resolves it
	// the way it already resolves a `deps remove` target.
	DeclaredEdgeManifest declaredEdgeClass = "manifest"
)

// DeclaredEdgeFinding is one declaration no import backs.
type DeclaredEdgeFinding struct {
	// Project is the ID of the project whose file carries the declaration.
	Project string
	// ProjectName is that project's resolved name.
	ProjectName string
	// Entry is the dependency spelling the declaration carries. It is the
	// value `deps prune` removes, and it is empty for an orphan manifest.
	Entry string
	// Target is the ID of the project the declaration names, empty when the
	// declaration names nothing this workspace contains (an orphan manifest).
	Target string
	// TargetName is that project's resolved name.
	TargetName string
	// Class names the declaration, and therefore the repair.
	Class declaredEdgeClass
	// File is the workspace-relative file to edit, empty when no single file
	// can be named.
	File string
	// ContractBacked reports that a contract edge already reaches the target.
	// The declaration is then not only unbacked but HARMFUL: it re-creates the
	// full dependency edge the contract edge exists to avoid, folding the
	// provider's key into the client's instead of the contract digest alone.
	ContractBacked bool
}

// declaredEdgesMode is the severity switch, in the vocabulary the workspace's
// other graph policies use: `off` skips the check, `report` publishes findings
// as warnings without changing an exit code, `enforce` refuses the graph.
type declaredEdgesMode string

// Declared-edge modes.
const (
	// DeclaredEdgesModeOff does not evaluate the check at all.
	DeclaredEdgesModeOff declaredEdgesMode = "off"
	// DeclaredEdgesModeReport publishes findings as warnings. The run continues.
	DeclaredEdgesModeReport declaredEdgesMode = "report"
	// DeclaredEdgesModeEnforce refuses a graph that carries a phantom edge.
	DeclaredEdgesModeEnforce declaredEdgesMode = "enforce"
)

// defaultDeclaredEdgesMode is the mode of a workspace that declares none.
//
// It is `report` for one release, exactly like the visibility check it sits
// beside: a workspace has to be able to run `putnami deps prune` before the
// check refuses its graph, and the repair edits files the user owns.
const defaultDeclaredEdgesMode = DeclaredEdgesModeReport

// declaredEdgesOptionNamespace and declaredEdgesOptionKey locate the switch in
// the workspace document: `options.workspace.declaredEdges`. It is a sibling of
// `options.workspace.visibility` rather than a member of one shared block,
// because the two checks refuse for different reasons and a workspace has to be
// able to enforce one while it still repairs the other.
const (
	declaredEdgesOptionNamespace = "workspace"
	declaredEdgesOptionKey       = "declaredEdges"
)

// declaredEdgeDiagnosticCode is the stable machine-readable reason attached to
// every finding, so a consumer branches on it instead of matching prose.
const declaredEdgeDiagnosticCode = "workspace.declared_edge"

// validDeclaredEdgesModes is the closed set, in severity order.
var validDeclaredEdgesModes = []declaredEdgesMode{
	DeclaredEdgesModeOff, DeclaredEdgesModeReport, DeclaredEdgesModeEnforce,
}

// Valid reports whether m is a member of the closed set.
func (m declaredEdgesMode) Valid() bool {
	for _, known := range validDeclaredEdgesModes {
		if m == known {
			return true
		}
	}
	return false
}

// resolveDeclaredEdgesMode reads the switch from the workspace document.
//
// An unknown value is an error rather than a fallback, for the reason the
// visibility switch gives: the value decides whether a phantom edge fails the
// run, and resolving a typo to the default would answer a question nobody asked
// — in the direction that reports less.
func resolveDeclaredEdgesMode(cfg *wsproto.Config) (declaredEdgesMode, error) {
	if cfg == nil {
		return defaultDeclaredEdgesMode, nil
	}
	raw, ok := cfg.Options[declaredEdgesOptionNamespace][declaredEdgesOptionKey]
	if !ok || raw == nil {
		return defaultDeclaredEdgesMode, nil
	}
	text, ok := raw.(string)
	if !ok {
		return defaultDeclaredEdgesMode, fmt.Errorf(
			"options.%s.%s must be a string (one of %s)",
			declaredEdgesOptionNamespace, declaredEdgesOptionKey, declaredEdgesModeNames())
	}
	mode := declaredEdgesMode(text)
	if !mode.Valid() {
		return defaultDeclaredEdgesMode, fmt.Errorf(
			"unknown options.%s.%s %q (want one of %s)",
			declaredEdgesOptionNamespace, declaredEdgesOptionKey, text, declaredEdgesModeNames())
	}
	return mode, nil
}

func declaredEdgesModeNames() string {
	names := make([]string, 0, len(validDeclaredEdgesModes))
	for _, mode := range validDeclaredEdgesModes {
		names = append(names, string(mode))
	}
	sort.Strings(names)
	return fmt.Sprintf("%v", names)
}

// unattributedProjects names, in project order, every project that carries a
// dependency edge to a workspace project and for which no provider reported a
// provenance map.
//
// Its edges are not judged, and the answer is stated rather than silently
// skipped: a workspace has to be able to see that a whole ecosystem is outside
// the check rather than conclude it is clean.
func unattributedProjects(ws *model.Workspace) []string {
	if ws == nil {
		return nil
	}
	var unattributed []string
	for _, project := range ws.Projects {
		if project != nil && attributionUnavailable(ws, project) {
			unattributed = append(unattributed, project.Name)
		}
	}
	return unattributed
}

// attributionUnavailable reports that a project has an edge the check would
// judge — one whose entry resolves to a workspace project — and that no provider
// reported a provenance map for it. A non-nil empty map is a provider's answer
// that none of the project's edges is imported.
func attributionUnavailable(ws *model.Workspace, project *model.Project) bool {
	if project.DependencySources != nil {
		return false
	}
	for _, entry := range project.Dependencies {
		if dependencyTargetID(ws, entry) != "" {
			return true
		}
	}
	return false
}

// DeclaredEdgeFindings returns every declaration of the workspace's resolved
// graph that no import, contract or declared input backs, sorted by
// (project, class, entry) so two runs over one tree report the same list in the
// same order.
func DeclaredEdgeFindings(ws *model.Workspace) []DeclaredEdgeFinding {
	if ws == nil || ws.Graph == nil {
		return nil
	}
	assets := model.CollectProjectAssetPaths(ws)
	var findings []DeclaredEdgeFinding
	for _, project := range ws.Projects {
		findings = append(findings, projectDeclaredEdges(ws, project, assets)...)
	}
	sort.Slice(findings, func(i, j int) bool {
		if findings[i].Project != findings[j].Project {
			return findings[i].Project < findings[j].Project
		}
		if findings[i].Class != findings[j].Class {
			return findings[i].Class < findings[j].Class
		}
		return findings[i].Entry < findings[j].Entry
	})
	return findings
}

// projectDeclaredEdges evaluates one project's declarations.
func projectDeclaredEdges(ws *model.Workspace, project *model.Project,
	assets map[string][]string) []DeclaredEdgeFinding {
	if project == nil || attributionUnavailable(ws, project) {
		return nil
	}
	imported := backedTargets(ws, project, assets)
	authored := authoredDependencySet(project)
	contractProvider := ws.Graph.ContractProviderOf(project.ID)

	// An entry NO declaration of this project's own and NO provider answer
	// carries — the artifact reference the model materializes as an edge —
	// matches neither case below and is left alone: it names a built artifact
	// rather than an import, and no source file will ever back it.
	var findings []DeclaredEdgeFinding
	for _, entry := range project.Dependencies {
		target := ws.ProjectByID(dependencyTargetID(ws, entry))
		if target == nil || imported[target.ID] {
			continue
		}
		source, reported := project.DependencySources[entry]
		switch {
		case authored[entry]:
			findings = append(findings, DeclaredEdgeFinding{
				Project: project.ID, ProjectName: project.Name, Entry: entry,
				Target: target.ID, TargetName: target.Name,
				Class: DeclaredEdgeProjectConfig,
				File:  projectRelativePath(project, wsproto.ConfigFilename),
				// The contract edge survives the removal and keeps ordering
				// the client after its provider, which is what makes this
				// entry removable rather than load-bearing.
				ContractBacked: target.ID == contractProvider,
			})
		case reported && !source.Backs():
			findings = append(findings, DeclaredEdgeFinding{
				Project: project.ID, ProjectName: project.Name, Entry: entry,
				Target: target.ID, TargetName: target.Name,
				Class:          DeclaredEdgeManifest,
				ContractBacked: target.ID == contractProvider,
			})
		}
	}
	if orphan := orphanClientFinding(ws, project); orphan != nil {
		findings = append(findings, *orphan)
	}
	return findings
}

// orphanClientFinding reports a putnami.json `generatedFrom` whose service no
// single provider of this workspace declares.
//
// `generatedFrom` binds the client to a contract; with no provider answering
// to its service identity, the contract edge does not exist, the client's key
// folds the fixed unresolved marker, and its generation has no source. The
// repair is a choice between the client and the provider's contract, so this
// finding names the file and stops there.
func orphanClientFinding(ws *model.Workspace, project *model.Project) *DeclaredEdgeFinding {
	if project.GeneratedClient == nil || ws.Graph.ContractProviderOf(project.ID) != "" {
		return nil
	}
	return &DeclaredEdgeFinding{
		Project: project.ID, ProjectName: project.Name,
		Entry: project.GeneratedClient.ServiceID,
		Class: DeclaredEdgeOrphanClient,
		File:  projectRelativePath(project, wsproto.ConfigFilename),
	}
}

// backedTargets collects the project IDs this project really reads: through a
// REAL import, or through a file input it declares inside them.
//
// One backing is enough. The target is read, whatever else also declares it.
func backedTargets(ws *model.Workspace, project *model.Project, assets map[string][]string) map[string]bool {
	backed := make(map[string]bool, len(project.Dependencies))
	for entry, source := range project.DependencySources {
		if !source.Backs() {
			continue
		}
		if target := dependencyTargetID(ws, entry); target != "" {
			backed[target] = true
		}
	}
	for target := range inputReadTargets(ws, project, assets) {
		backed[target] = true
	}
	return backed
}

// inputReadTargets collects the project IDs this project reads through a file
// input it declares inside them (DeclaredInputRoots and its asset roots).
func inputReadTargets(ws *model.Workspace, project *model.Project, assets map[string][]string) map[string]bool {
	declared := model.DeclaredInputRoots(project)
	roots := make([]string, 0, len(declared)+len(assets[project.ID]))
	roots = append(roots, declared...)
	roots = append(roots, assets[project.ID]...)
	read := map[string]bool{}
	if len(roots) == 0 {
		return read
	}
	for _, target := range ws.Projects {
		if target == nil || target.ID == project.ID {
			continue
		}
		for _, root := range roots {
			if model.InputRootReadsProject(root, target.Path) {
				read[target.ID] = true
				break
			}
		}
	}
	return read
}

// authoredDependencySet is the putnami.json `dependencies` list, in the exact
// spellings the file carries — the values `deps prune` removes from it.
func authoredDependencySet(project *model.Project) map[string]bool {
	if project.Config == nil {
		return nil
	}
	authored := make(map[string]bool, len(project.Config.Dependencies))
	for _, entry := range project.Config.Dependencies {
		authored[entry] = true
	}
	return authored
}

// dependencyTargetID resolves one dependency spelling — an ID or a name — to a
// project ID, or "" for an entry this workspace does not contain.
func dependencyTargetID(ws *model.Workspace, entry string) string {
	if strings.HasPrefix(entry, "/") {
		if project := ws.ProjectByID(entry); project != nil {
			return project.ID
		}
		return ""
	}
	if project := ws.ProjectByName(entry); project != nil {
		return project.ID
	}
	return ""
}

// declaredEdgeDiagnostics renders one diagnostic per finding, at the severity
// the mode asks for. `off` produces nothing — the check is not evaluated,
// rather than evaluated and muted.
func declaredEdgeDiagnostics(ws *model.Workspace, mode declaredEdgesMode) []diag.Diagnostic {
	if ws == nil || mode == DeclaredEdgesModeOff {
		return nil
	}
	findings := DeclaredEdgeFindings(ws)
	unattributed := unattributedProjects(ws)
	if len(findings) == 0 && len(unattributed) == 0 {
		return nil
	}
	diagnostics := make([]diag.Diagnostic, 0, len(findings)+len(unattributed))
	for _, project := range unattributed {
		// Always information, whatever the mode: a check that could not run
		// is not a violation, refusing a graph over it would fail every
		// workspace whose provider has not learned to attribute yet, and a
		// warning on every command names nothing the workspace can change.
		// --verbose prints it.
		diagnostics = append(diagnostics, diag.Diagnostic{
			Severity: diag.Info,
			Code:     declaredEdgeDiagnosticCode,
			Field:    project,
			Message:  fmt.Sprintf("declared-edge attribution unavailable for %s: provider reports no dependencySources", project),
		})
	}
	for _, finding := range findings {
		message := DeclaredEdgeMessage(finding)
		location := finding.File
		if location == "" {
			location = finding.Project
		}
		switch {
		case mode == DeclaredEdgesModeEnforce:
			diagnostics = append(diagnostics, diag.Errorf(declaredEdgeDiagnosticCode, location, "%s", message))
		case finding.Class == DeclaredEdgeOrphanClient:
			// An orphan client clears with no import: no provider exists to
			// generate it, so it keeps a warning of its own.
			diagnostics = append(diagnostics, diag.Warningf(declaredEdgeDiagnosticCode, location, "%s", message))
		default:
			// Report mode warns once for every finding together, below: an
			// edge `putnami deps add` declared before the code that imports
			// it would otherwise print one warning per edge on every command.
			// Each finding's own repair stays as information, which --verbose
			// prints.
			diagnostics = append(diagnostics, diag.Diagnostic{
				Severity: diag.Info, Code: declaredEdgeDiagnosticCode, Field: location, Message: message,
			})
		}
	}
	var edges []DeclaredEdgeFinding
	for _, finding := range findings {
		if finding.Class != DeclaredEdgeOrphanClient {
			edges = append(edges, finding)
		}
	}
	if mode == DeclaredEdgesModeReport && len(edges) > 0 {
		diagnostics = append(diagnostics, declaredEdgesSummary(edges))
	}
	return diagnostics
}

// declaredEdgesSummaryEdges bounds how many edges the report-mode warning
// names; --verbose names every one.
const declaredEdgesSummaryEdges = 5

// declaredEdgesSummary is the one warning report mode gives for all its
// edge findings, every class but the orphan client: the edges it names, and what clears the warning. An edge declared
// ahead of the code that imports it clears by itself once a source imports
// it, so the warning says that before it names the repair.
func declaredEdgesSummary(findings []DeclaredEdgeFinding) diag.Diagnostic {
	names := make([]string, 0, declaredEdgesSummaryEdges+1)
	for i, finding := range findings {
		if i == declaredEdgesSummaryEdges {
			names = append(names, fmt.Sprintf("and %d more", len(findings)-i))
			break
		}
		names = append(names, finding.ProjectName+" → "+finding.TargetName)
	}
	location := wsproto.WorkspaceConfigFilename
	if len(findings) == 1 && findings[0].File != "" {
		location = findings[0].File
	}
	return diag.Warningf(declaredEdgeDiagnosticCode, location,
		"%d declared dependency edge(s) no import backs yet: %s. The warning clears once a source of the project imports "+
			"the dependency; an edge nothing will import goes with `putnami deps prune`, and --verbose names the repair of each",
		len(findings), strings.Join(names, ", "))
}

// DeclaredEdgeMessage states one finding in the terms of the file that carries
// it, and names the repair.
func DeclaredEdgeMessage(finding DeclaredEdgeFinding) string {
	if finding.Class == DeclaredEdgeOrphanClient {
		return fmt.Sprintf(
			"%s is generated from service %q, and no single project of this workspace declares that service: "+
				"the contract edge does not exist and nothing can generate the client — remove generatedFrom from %s "+
				"(or the client project), or restore the provider's contract",
			finding.ProjectName, finding.Entry, finding.File)
	}
	suffix := "run `putnami deps prune` to remove it"
	if finding.Class == DeclaredEdgeManifest {
		// deps prune rewrites only the manifests it has a writer for and names
		// the edit to make by hand in any other, so the advice promises no more.
		suffix = "remove it from that manifest; `putnami deps prune` does so where it can edit the manifest, " +
			"and names the edit to make where it cannot"
	}
	if finding.ContractBacked {
		suffix = "the contract edge to the same provider survives its removal and keeps ordering this project after " +
			"it; " + suffix
	}
	if finding.Class == DeclaredEdgeManifest {
		return fmt.Sprintf(
			"%s declares a dependency on %s in its own language manifest that no import and no declared file input "+
				"of its own backs — the edge propagates impact and ordering nothing reads: %s",
			finding.ProjectName, finding.TargetName, suffix)
	}
	return fmt.Sprintf(
		"%s declares a dependency on %s in %s that no import and no declared file input of its own backs — the edge "+
			"propagates impact and ordering nothing reads: %s, or declare what it reads from %s as a file input",
		finding.ProjectName, finding.TargetName, finding.File, suffix, finding.TargetName)
}

// declaredEdgesRefusal is the enforced verdict: the graph carries edges the
// build does not perform, stated on the typed channel graph-dependent commands
// already fail on.
func declaredEdgesRefusal(findings []diag.Diagnostic) *wsproto.ProbeFailure {
	failure := wsproto.NewProbeFailure(wsproto.ProbeFailureDeclaredEdge, "",
		"%d declared dependency edge(s) no import backs (options.%s.%s is %q); "+
			"run `putnami deps prune`, which removes the ones it can edit and names the edit to make for the rest",
		len(findings), declaredEdgesOptionNamespace, declaredEdgesOptionKey, DeclaredEdgesModeEnforce)
	failure.Diagnostics = append(failure.Diagnostics, findings...)
	return failure
}

// ModuleGraphDependencies returns, per project ID, the sorted ids of the
// project's direct dependencies that only its module graph needs: an entry
// that reaches the target is attributed to module-graph (a Go `// indirect`
// require or a replace alone that no source imports), and nothing else states
// or reads it. A project with none is absent from the map.
//
// One other backing is enough to keep a target out: an entry its putnami.json
// authors, even one a provider's module-graph entry merged into; an import or
// an entry no provider attributed; a contract edge; or a file input the
// project declares inside the target. Each states a dependency the module
// graph does not explain. The edge itself stays in the graph; this answers
// which edges a rule about what the code reads leaves out.
func ModuleGraphDependencies(ws *model.Workspace) map[string][]string {
	if ws == nil {
		return nil
	}
	var assets map[string][]string
	out := map[string][]string{}
	for _, project := range ws.Projects {
		if project == nil || len(project.DependencySources) == 0 {
			continue
		}
		moduleGraph := map[string]bool{}
		other := map[string]bool{}
		authored := authoredDependencySet(project)
		for _, entry := range project.Dependencies {
			target := dependencyTargetID(ws, entry)
			if target == "" || target == project.ID {
				continue
			}
			if project.DependencySources[entry] == wsproto.DependencySourceModuleGraph && !authored[entry] {
				moduleGraph[target] = true
			} else {
				other[target] = true
			}
		}
		if len(moduleGraph) == 0 {
			continue
		}
		if ws.Graph != nil {
			if provider := ws.Graph.ContractProviderOf(project.ID); provider != "" {
				other[provider] = true
			}
		}
		if assets == nil {
			assets = model.CollectProjectAssetPaths(ws)
		}
		for target := range inputReadTargets(ws, project, assets) {
			other[target] = true
		}
		var ids []string
		for target := range moduleGraph {
			if !other[target] {
				ids = append(ids, target)
			}
		}
		if len(ids) > 0 {
			sort.Strings(ids)
			out[project.ID] = ids
		}
	}
	return out
}
