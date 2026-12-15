package sdd

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	protocolcli "go.putnami.dev/protocol/cli"
	diag "go.putnami.dev/protocol/diagnostic"
	featureproto "go.putnami.dev/protocol/features"
	wsproto "go.putnami.dev/protocol/workspace"
	workspace "go.putnami.dev/tooling/sdd/extension/internal/wsview"
)

// The decision gates of `validate` and `validate-workspace`.
//
// A workspace states what it has settled in decision registries: the one at
// the root for decisions every project follows, and one per project directory
// for that project's own. A registry is a decisions/ directory with one
// <id>.json file per decision, or one decisions.json file
// (featureproto.ReadScopeDecisions reads both). A project's validate proves its
// own registry, and validate-workspace the root one along with what belongs to
// no single project: each check is proved against the files its own globs name
// inside the scope directory, and a failure names the decision — its id, its
// statement, the date it was settled and the file that holds it — rather than
// emitting a lint message a reader cannot act on.
//
// Two properties of the verdict are deliberate.
//
// It runs over the CURRENT WORKTREE ONLY and reads no git history, like
// `architecture-validate` and `specs-ratchet-validate`: the evidence is the
// files as they are, so the reviewed change a registry demands is literally
// an edit to that registry in the same diff.
//
// A check's read set is whatever its own `files` globs name, and those globs
// are authored per repository, so no task-input pattern can name them. The
// tasks read the workspace through its candidate cut (worktree.go) and are
// keyed on what the decision input selectors list (decision_inputs.go): the
// registries and every file a glob matches on the disk, with the listing of
// the candidate cut beside them. An edit to a file no glob matches
// moves no key, and an ignored file is never read.
//
// Decisions are SETTLED, not ratcheted, so there is no verification-mode knob.
// `architecture` has one because a workspace adopts a graph gradually; a
// decision that a repository has written down and dated is either held or
// re-decided, and a "report" mode would be the silent re-decision this whole
// gate exists to prevent.

// excludedDecisionDirectories are never descended into when the matched-file
// set is listed. They are the same exclusions project discovery uses:
// generated output, vendored code, and every dot directory (which covers
// `.git`, `.gen` and `.putnami`). A verdict must be a function of the
// committed tree, and a generated copy of a file would make the same registry
// answer differently before and after a build.
var excludedDecisionDirectories = map[string]bool{
	"node_modules": true,
	"vendor":       true,
}

// maximumDecisionMatches bounds one check's matched set. A glob that matches
// more files than this is refused rather than read: an unbounded read set in a
// gate task is a timeout waiting for the repository that grows into it.
const maximumDecisionMatches = 4096

// DecisionsReport is the typed data of one decision judgment.
type DecisionsReport struct {
	// RegistryPresent reports whether any committed registry exists. Absence
	// is adoption, never a failure — the same rule as an absent
	// specs.baseline.json.
	RegistryPresent bool `json:"registryPresent"`
	// Registries are the workspace-relative locations of the registries read,
	// in sorted order.
	Registries []string `json:"registries,omitempty"`
	// Summary is the deterministic accounting of the run.
	Summary decisionsSummary `json:"summary"`
	// Findings are the violations, one per violating file, each anchored on
	// that file's workspace-relative path.
	Findings []decisionFinding `json:"findings,omitempty"`
	// Diagnostics carries the registries' own errors, and one warning per
	// review-only decision.
	Diagnostics []diag.Diagnostic `json:"diagnostics,omitempty"`
	// checked maps each file a project step proved to the decision file that
	// named it first, for the nested-project rule.
	checked map[string]string
}

// decisionsSummary is what a run states about the registries it read.
type decisionsSummary struct {
	// Decisions counts the committed entries across every registry.
	Decisions int `json:"decisions"`
	// Enforced counts the entries validate proved.
	Enforced int `json:"enforced"`
	// ReviewOnly counts the entries only a reviewer can hold.
	ReviewOnly int `json:"reviewOnly"`
	// FilesChecked counts the distinct files the enforced checks read.
	FilesChecked int `json:"filesChecked"`
	// Violations counts the findings.
	Violations int `json:"violations"`
}

// decisionFinding is one violated decision in one file.
type decisionFinding struct {
	// Decision is the violated decision's stable id.
	Decision string `json:"decision"`
	// Registry is the workspace-relative file that holds the decision: a
	// decisions/<id>.json file or a decisions.json registry.
	Registry string `json:"registry"`
	// Path is the workspace-relative file that violates it.
	Path string `json:"path"`
	// Detail is what was found, in the file's own vocabulary.
	Detail string `json:"detail"`
	// Message is the whole sentence published as a diagnostic.
	Message string `json:"message"`
}

// decisionScopes lists the directories a registry may sit in: the workspace
// root, then every project directory, sorted and without duplicates. A
// registry anywhere else governs nothing a reader can name, so it is not read.
func decisionScopes(ws *workspace.Workspace) []string {
	seen := map[string]bool{"": true}
	scopes := []string{""}
	for _, project := range ws.Projects {
		if project == nil {
			continue
		}
		scope := wsproto.CleanWorkspacePath(project.Path)
		if seen[scope] {
			continue
		}
		seen[scope] = true
		scopes = append(scopes, scope)
	}
	sort.Strings(scopes)
	return scopes
}

// decisionFiles reads a scope's registry, in either form, through the
// worktree: the candidate cut inside a Git work tree, the disk outside one.
type decisionFiles struct{ tree *worktree }

func (f decisionFiles) ReadFile(name string) ([]byte, error) {
	return f.tree.readRegular(name)
}

func (f decisionFiles) ReadDir(dir string) ([]string, error) {
	return f.tree.regularFilesIn(dir)
}

// documentField anchors a diagnostic on the committed document it came from,
// in the "<path>#<member>" convention discovery and the protocol validators
// already share, so the CLI shows WHICH document failed.
func documentField(document, member string) string {
	if member == "" {
		return document
	}
	return document + "#" + member
}

func unusableDecisions(report DecisionsReport) (DecisionsReport, error) {
	return report, protocolcli.WithResultData(protocolcli.Classify(
		errors.New("decisions: a committed decision registry is unusable"),
		protocolcli.ErrInvalidConfig), report)
}

// sddExtensionName is this extension's manifest name: a project whose
// extensions resolve to it runs validate, which checks its decisions.
const sddExtensionName = "@putnami/sdd"

// BuildWorkspaceDecisionsResult is the decision step of validate-workspace.
//
// It reads every registry, the root one and each project's, because three
// properties belong to no single project: every registry is usable, ids are
// unique across them, and every ADR a registry links resolves. It refuses a
// project registry whose project does not run @putnami/sdd, since no task
// would ever prove it. It proves the root registry's checks only: each
// project's own are proved by that project's validate
// (BuildProjectDecisionsResult), so a run that selects no project judges no
// project's files.
//
// The order is the contract. Every registry validates itself first, then ids
// are proved unique across registries, and the run fails closed on any error:
// a registry that cannot be read whole is not a registry with fewer
// decisions, it is a policy nobody can state, and reporting the entries that
// happened to parse would claim a gate that is not there. Only then are the
// checks proved against the worktree.
func BuildWorkspaceDecisionsResult(ws *workspace.Workspace) (DecisionsReport, error) {
	var report DecisionsReport
	tree, err := openWorktreeFrom(ws.Tree, ws.Root)
	if err != nil {
		return report, fmt.Errorf("decisions: %w", err)
	}
	var registries []featureproto.ScopeDecisions
	for _, scope := range decisionScopes(ws) {
		scoped, findings := featureproto.ReadScopeDecisions(decisionFiles{tree: tree}, scope)
		report.Diagnostics = append(report.Diagnostics, findings...)
		if !scoped.Present {
			continue
		}
		report.RegistryPresent = true
		report.Registries = append(report.Registries, scoped.Location)
		registries = append(registries, scoped)
	}
	sort.Strings(report.Registries)
	if diag.HasErrors(report.Diagnostics) {
		sortDiagnostics(report.Diagnostics)
		return unusableDecisions(report)
	}

	report.Diagnostics = append(report.Diagnostics, uniqueDecisionIDs(registries)...)

	// An `adr` link is justification, and a link that resolves to nothing is
	// justification nobody can read. It is a filesystem fact, so it is checked
	// here rather than in the protocol validator, relative to the scope.
	for _, scoped := range registries {
		for _, sourced := range scoped.Decisions {
			if sourced.Decision.ADR == "" {
				continue
			}
			link := path.Join(scoped.Scope, sourced.Decision.ADR)
			if !tree.isRegular(link) {
				report.Diagnostics = append(report.Diagnostics, diag.Errorf(featureproto.ErrorCodeInvalidDecisionRegistry,
					documentField(sourced.Source, decisionMember(sourced, "adr")),
					"decision %s links %s, which is not a file in this worktree", sourced.Decision.ID, link))
			}
		}
	}

	// A project registry is proved by its project's validate, a step of
	// @putnami/sdd. In a project that does not run that extension no task
	// would ever read it, which is the silent gap this refusal closes.
	names := extensionNames{root: ws.Root, cache: map[string]string{}}
	for _, scoped := range registries {
		if scoped.Scope == "" {
			continue
		}
		project := projectAtPath(ws, scoped.Scope)
		if project == nil {
			continue
		}
		if !slices.Contains(names.resolveRefs(project.Extensions), sddExtensionName) {
			report.Diagnostics = append(report.Diagnostics, diag.Errorf(featureproto.ErrorCodeInvalidDecisionRegistry, scoped.Location,
				"%s holds decisions of project %s, which does not run %s, so no validate ever checks them; add %s to the project's extensions",
				scoped.Location, project.ID, sddExtensionName, sddExtensionName))
			continue
		}
		if disabled := validateDisabled(ws, project); disabled != "" {
			report.Diagnostics = append(report.Diagnostics, diag.Errorf(featureproto.ErrorCodeInvalidDecisionRegistry, scoped.Location,
				"%s holds decisions of project %s, whose validate %s disables, so no validate ever checks them; enable validate for the project or move its decisions to the root registry",
				scoped.Location, project.ID, disabled))
		}
	}
	if diag.HasErrors(report.Diagnostics) {
		sortDiagnostics(report.Diagnostics)
		return unusableDecisions(report)
	}

	for _, scoped := range registries {
		if scoped.Scope != "" {
			continue
		}
		proveDecisions(&report, ws.Root, tree, scoped)
	}
	return finishDecisions(report)
}

// BuildProjectDecisionsResult is the decision step of a project's validate:
// the project's own registry, proved against the files its checks name inside
// the project directory. The root registry belongs to validate-workspace, so a
// project at the workspace root proves nothing here.
func BuildProjectDecisionsResult(ws *workspace.Workspace, projectID string) (DecisionsReport, error) {
	var report DecisionsReport
	project := ws.ProjectByID(projectID)
	if project == nil {
		return report, protocolcli.Classify(fmt.Errorf("decisions: the workspace has no project %q", projectID), protocolcli.ErrInvalidConfig)
	}
	scope := wsproto.CleanWorkspacePath(project.Path)
	if scope == "" {
		return report, nil
	}
	tree, err := openProjectWorktree(ws.Tree, ws.Root, scope)
	if err != nil {
		return report, fmt.Errorf("decisions: %w", err)
	}
	scoped, findings := featureproto.ReadScopeDecisions(decisionFiles{tree: tree}, scope)
	report.Diagnostics = append(report.Diagnostics, findings...)
	if !scoped.Present {
		sortDiagnostics(report.Diagnostics)
		if diag.HasErrors(report.Diagnostics) {
			return unusableDecisions(report)
		}
		return report, nil
	}
	report.RegistryPresent = true
	report.Registries = []string{scoped.Location}
	report.checked = map[string]string{}
	report.Diagnostics = append(report.Diagnostics, uniqueDecisionIDs([]featureproto.ScopeDecisions{scoped})...)
	if diag.HasErrors(report.Diagnostics) {
		sortDiagnostics(report.Diagnostics)
		return unusableDecisions(report)
	}
	proveDecisions(&report, ws.Root, tree, scoped)
	report.Diagnostics = append(report.Diagnostics, nestedProjectFiles(ws, project, report.checked)...)
	report.checked = nil
	return finishDecisions(report)
}

// nestedProjectFiles refuses a project decision whose glob reaches a file a
// project nested in its directory owns. Change impact hands a changed file to
// the project that owns it, so an edit to that file would select the nested
// project alone and never this step: the decision would go unchecked. Such a
// decision belongs in the nested project's registry or the root one.
//
// It reads the membership, which the step's key holds through its `git:`
// membership port: the CLI keys the workspace membership of a task that keys on
// the candidate cut, so an `includes` edit that nests a project moves the key.
func nestedProjectFiles(ws *workspace.Workspace, project *workspace.Project, checked map[string]string) []diag.Diagnostic {
	own := wsproto.CleanWorkspacePath(project.Path)
	var diagnostics []diag.Diagnostic
	for _, relative := range slices.Sorted(maps.Keys(checked)) {
		owner := own
		for _, other := range ws.Projects {
			if other == nil {
				continue
			}
			dir := wsproto.CleanWorkspacePath(other.Path)
			if len(dir) > len(owner) && strings.HasPrefix(relative, dir+"/") {
				owner = dir
			}
		}
		if owner == own {
			continue
		}
		source := checked[relative]
		diagnostics = append(diagnostics, diag.Errorf(featureproto.ErrorCodeInvalidDecisionRegistry, source,
			"%s names %s, which project %s nested in %s owns: a project's decisions judge only its own files, so move the decision to %s's registry or to the root one",
			source, relative, projectAtPath(ws, owner).ID, project.ID, owner))
	}
	return diagnostics
}

// validateDisabled names the configuration that disables the project's
// validate, or returns "": the project's own disable.jobs or the workspace's.
func validateDisabled(ws *workspace.Workspace, project *workspace.Project) string {
	disables := func(jobs []string) bool {
		return slices.Contains(jobs, "validate") || slices.Contains(jobs, sddExtensionName+":validate")
	}
	if project.Config != nil && project.Config.Disable != nil && disables(project.Config.Disable.Jobs) {
		return "its putnami.json"
	}
	// The job context carries no workspace configuration, so the step reads
	// the file, which its membership input, `git:putnami.workspace.json`,
	// keys without the extension pins: the step reads its disable list and
	// no pin.
	var config struct {
		Disable *struct {
			Jobs []string `json:"jobs"`
		} `json:"disable"`
	}
	if data, err := readOptionalBoundedRegularFile(filepath.Join(ws.Root, "putnami.workspace.json")); err == nil &&
		json.Unmarshal(data, &config) == nil && config.Disable != nil && disables(config.Disable.Jobs) {
		return "putnami.workspace.json"
	}
	return ""
}

// uniqueDecisionIDs refuses two decisions answering to one id across the
// given registries. An id is what a failure message and a pull request cite,
// so two decisions answering to the same id make the citation ambiguous. An
// id that differs from another only in case is refused too: it names a
// decision file that collides with the other one on a case-insensitive file
// system. The first decision in scope order keeps the id; every later one is
// named.
func uniqueDecisionIDs(registries []featureproto.ScopeDecisions) []diag.Diagnostic {
	var diagnostics []diag.Diagnostic
	owner := make(map[string]featureproto.SourcedDecision)
	for _, scoped := range registries {
		for _, sourced := range scoped.Decisions {
			id := sourced.Decision.ID
			if first, taken := owner[strings.ToLower(id)]; taken {
				field := documentField(sourced.Source, decisionMember(sourced, "id"))
				if first.Decision.ID == id {
					diagnostics = append(diagnostics, diag.Errorf(featureproto.ErrorCodeInvalidDecisionRegistry, field,
						"decision id %s is already settled in %s; ids are unique across every registry of a workspace", id, first.Source))
				} else {
					diagnostics = append(diagnostics, diag.Errorf(featureproto.ErrorCodeInvalidDecisionRegistry, field,
						"decision id %s differs only in case from %s, settled in %s; ids are unique, ignoring case, across every registry of a workspace",
						id, first.Decision.ID, first.Source))
				}
				continue
			}
			owner[strings.ToLower(id)] = sourced
		}
	}
	return diagnostics
}

// proveDecisions proves one registry's checks against the candidate files
// their globs name inside its scope directory.
func proveDecisions(report *DecisionsReport, root string, tree *worktree, scoped featureproto.ScopeDecisions) {
	report.Summary.Decisions += len(scoped.Decisions)
	checked := make(map[string]bool)
	for _, sourced := range scoped.Decisions {
		decision := sourced.Decision
		if decision.IsReviewOnly() {
			report.Summary.ReviewOnly++
			report.Diagnostics = append(report.Diagnostics, reviewOnlyWarning(sourced))
			continue
		}
		report.Summary.Enforced++
		matched, matchFindings := matchDecisionFiles(root, tree, scoped.Scope, sourced)
		report.Diagnostics = append(report.Diagnostics, matchFindings...)
		for _, relative := range matched {
			checked[relative] = true
			if report.checked != nil {
				if _, seen := report.checked[relative]; !seen {
					report.checked[relative] = sourced.Source
				}
			}
			data, err := tree.readRegular(relative)
			if err != nil {
				// Unreadable is fail-closed for the same reason unparseable
				// is: a decision must not be defeated by making its evidence
				// unavailable.
				report.Findings = append(report.Findings, newDecisionFinding(sourced.Source, decision, relative,
					fmt.Sprintf("the file could not be read: %v", err)))
				continue
			}
			outcome := featureproto.EvaluateDecisionCheck(decision.Check, data)
			if outcome.Violated {
				report.Findings = append(report.Findings, newDecisionFinding(sourced.Source, decision, relative, outcome.Detail))
			}
		}
	}
	report.Summary.FilesChecked += len(checked)
}

// finishDecisions orders the report and turns it into the verdict.
func finishDecisions(report DecisionsReport) (DecisionsReport, error) {
	report.Summary.Violations = len(report.Findings)
	sortDiagnostics(report.Diagnostics)
	sort.Slice(report.Findings, func(i, j int) bool {
		if report.Findings[i].Decision != report.Findings[j].Decision {
			return report.Findings[i].Decision < report.Findings[j].Decision
		}
		return report.Findings[i].Path < report.Findings[j].Path
	})

	if diag.HasErrors(report.Diagnostics) {
		return unusableDecisions(report)
	}
	if len(report.Findings) > 0 {
		violated := make([]string, 0, len(report.Findings))
		for _, finding := range report.Findings {
			violated = append(violated, finding.Decision)
		}
		return report, protocolcli.WithResultData(protocolcli.Classify(
			fmt.Errorf("decisions: %d violation(s) of settled decisions (%s)",
				len(report.Findings), strings.Join(dedupeSorted(violated), ", ")),
			protocolcli.ErrInvalidConfig), report)
	}
	return report, nil
}

// projectAtPath is the project whose directory is scope.
func projectAtPath(ws *workspace.Workspace, scope string) *workspace.Project {
	for _, project := range ws.Projects {
		if project != nil && wsproto.CleanWorkspacePath(project.Path) == scope {
			return project
		}
	}
	return nil
}

// resolveRefs returns the manifest names of extension references: a path
// reference is named by the `name` of the putnami.extension.json it points
// at; any other reference is its own name.
func (n extensionNames) resolveRefs(refs []string) []string {
	names := make([]string, 0, len(refs))
	for _, ref := range refs {
		name, ok := n.cache[ref]
		if !ok {
			name = ref
			if strings.HasPrefix(ref, "/") {
				var manifest struct {
					Name string `json:"name"`
				}
				data, err := readOptionalBoundedRegularFile(filepath.Join(n.root, filepath.FromSlash(strings.Trim(ref, "/")), decisionSelectorExtensionManifest))
				if err == nil && json.Unmarshal(data, &manifest) == nil && manifest.Name != "" {
					name = manifest.Name
				}
			}
			n.cache[ref] = name
		}
		names = append(names, name)
	}
	return names
}

// errorCodeReviewOnlyDecision is the warning a decision no check holds draws.
const errorCodeReviewOnlyDecision = "sdd.review_only_decision"

// reviewOnlyWarning is the one warning a review-only decision draws.
//
// A decision binds through its check: one only a reviewer holds is re-decided
// the day nobody reads it. The CLI is what every workspace runs, with or
// without the contributor skills, so the warning itself names every way out
// and where each kind of check runs. It never changes the verdict; a later
// minor refuses the mark.
func reviewOnlyWarning(sourced featureproto.SourcedDecision) diag.Diagnostic {
	decision := sourced.Decision
	return diag.Warningf(errorCodeReviewOnlyDecision,
		documentField(sourced.Source, decisionMember(sourced, "reviewOnly")),
		"decision %s %q is review-only: no check holds it, so nothing stops a change that breaks it. "+
			"Give it a check, or delete it: "+
			"a value declared in a JSON file takes a json-value check in %s, which validate proves; "+
			"a boundary between projects takes an architecture declaration in putnami.architecture.json, which validate proves; "+
			"a behavior takes a spec requirement a test proves, which the project's tests prove; "+
			"a measured objective takes a threshold requirement, which a benchmark run or an environment's telemetry proves; "+
			"a choice none of these can hold is not a decision to keep, so delete it. "+
			"A later minor refuses a review-only decision.",
		decision.ID, decision.Statement, sourced.Source)
}

// ReviewOnlyNotice is what the default output of a run shows about the
// review-only decisions: one line per decision, its file and its warning, or
// "" when every decision carries a check. A warning of a passing task shows
// only in verbose and machine output, and a workspace that adopts the CLI
// alone must still read the ways out, so the task publishes this text as a
// summary every output shows.
func ReviewOnlyNotice(report DecisionsReport) string {
	var lines []string
	for _, diagnostic := range report.Diagnostics {
		if diagnostic.Code != errorCodeReviewOnlyDecision {
			continue
		}
		lines = append(lines, "  "+diagnostic.Field+": warning: "+diagnostic.Message)
	}
	return strings.Join(lines, "\n")
}

// decisionMember names member of one decision inside the file that holds it:
// "<id>.<member>" in a decisions.json registry, "<member>" in a decision file
// of a decisions/ directory, which holds that one decision.
func decisionMember(sourced featureproto.SourcedDecision, member string) string {
	if path.Base(path.Dir(sourced.Source)) == featureproto.DecisionsDirname {
		return member
	}
	return sourced.Decision.ID + "." + member
}

func newDecisionFinding(registry string, decision featureproto.Decision, path, detail string) decisionFinding {
	return decisionFinding{
		Decision: decision.ID,
		Registry: registry,
		Path:     path,
		Detail:   detail,
		Message:  decision.ViolationMessage(registry, path, detail),
	}
}

// matchDecisionFiles selects the candidate files one decision's globs name
// inside its scope directory, as sorted workspace-relative paths with no
// duplicate, so two runs over the same tree read the same files in the same
// order and report the same findings in the same sequence. It starts from the
// disk listing the decision selectors key (decisionCheckFiles) and keeps the
// regular files of the worktree: the candidate cut inside a Git work tree, the
// disk outside one.
//
// Zero matches is SATISFIED and produces nothing: a scope with no such file
// cannot violate the decision, and turning "nothing to check" into a failure
// would make the shared format unusable outside the repository that authored
// the glob.
//
// Directory symlinks are not followed and file symlinks are left out: a
// symlink's target may sit outside the worktree, and a verdict about a settled
// decision must be a function of the committed bytes rather than of what a
// developer's machine happens to link.
func matchDecisionFiles(root string, tree *worktree, scope string, sourced featureproto.SourcedDecision) ([]string, []diag.Diagnostic) {
	decision := sourced.Decision
	listed := decisionCheckFiles(root, scope, decision.Check.Files)
	matched := make([]string, 0, len(listed))
	for _, relative := range listed {
		if tree.isRegular(relative) {
			matched = append(matched, relative)
		}
	}
	if len(matched) > maximumDecisionMatches {
		return nil, []diag.Diagnostic{diag.Errorf(featureproto.ErrorCodeInvalidDecisionRegistry,
			documentField(sourced.Source, decisionMember(sourced, "check.files")),
			"decision %s matches %d files, beyond the bounded limit of %d; narrow its globs",
			decision.ID, len(matched), maximumDecisionMatches)}
	}
	return matched, nil
}
