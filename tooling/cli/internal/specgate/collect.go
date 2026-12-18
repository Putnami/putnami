package specgate

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/cli/model/workspace"
	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/evidence"
	features "go.putnami.dev/protocol/features"
	wsproto "go.putnami.dev/protocol/workspace"
)

// maxArtifactBytes bounds one artifact read. It matches the SDD engines' own
// contained-reader bound: a projection or report larger than this is a defect,
// not a scale requirement.
const maxArtifactBytes = 16 << 20

// Collect is the collection-and-join half of the spec gate: it reads the
// criteria projections and observation reports the session's jobs declared,
// joins them through the pure evaluator, and returns the verdict record —
// including each group's one Blocked decision — without touching exit status.
// Sanction stays with the engine's canonical session reducer.
//
// Everything read goes through the contained artifact path: a declared path is
// resolved under the session's own output tree, symlinks and irregular files
// are refused, sizes are bounded, and the exact bytes' SHA-256 is recorded in
// the report references. A projection or report that cannot be read safely
// becomes an error finding that fails closed under enforce; it is never
// skipped into a silently green gate.
//
// A session in which NO job declared a criteria projection returns a record
// with no group when every selected project a projection producer applies to
// ran one that succeeded: the gate ran, and no selected project states a
// requirement. It returns (nil, nil) when a producer applies to a selected
// project the session did not run it for, as in a session that runs a
// verification command without the criteria command that projects, or when a
// producer failed or never finished: the gate had nothing to evaluate, which
// is not the same fact as evaluating and finding nothing. A projection that
// was declared but could not be read still produces a record, because that is
// a finding that must fail closed.
//
// recovery is the unplanned-attester seam (recover.go). It is consulted
// LAZILY — only for a group the in-session join left unresolved — so a green
// run pays nothing for it, and it may be nil, which disables recovery.
//
// producers is consulted only when nothing was projected. It may be nil, and
// then such a session records nothing.
func Collect(ws *workspace.Workspace, planned []*jobs.ScheduledJob, results map[string]*jobs.JobResult,
	at time.Time, recovery ObservationRecovery, producers ProjectionProducers) (*features.SpecVerificationRecord, error) {
	record, _, err := CollectReads(ws, planned, results, at, recovery, producers)
	return record, err
}

// Reads is what a collection's verdicts read besides the session's results,
// the workspace and the recovery: Clock says one depends on the instant of
// the evaluation, because a group it evaluated holds a threshold check over a
// rolling window, whose observation goes stale with time. A machine worker
// replays a held gate only when it reads no clock.
type Reads struct {
	Clock bool
}

// CollectReads is Collect, and says what the verdicts read (Reads).
func CollectReads(ws *workspace.Workspace, planned []*jobs.ScheduledJob, results map[string]*jobs.JobResult,
	at time.Time, recovery ObservationRecovery, producers ProjectionProducers) (*features.SpecVerificationRecord, Reads, error) {
	var reads Reads
	if ws == nil {
		return nil, reads, fmt.Errorf("spec gate collection requires a loaded workspace")
	}
	record := &features.SpecVerificationRecord{
		ProtocolVersion: features.SpecVerificationRecordProtocolVersion,
		GeneratedAt:     at.UTC().Format(time.RFC3339),
		Groups:          []features.SpecVerificationGroup{},
	}

	ordered := orderedJobs(planned, results)
	observations, reportsByFeature, unread, reportDiagnostics := collectObservations(ws.Root, ordered, results)
	record.Diagnostics = append(record.Diagnostics, reportDiagnostics...)
	// A group is evaluated against the observations of its own feature, and
	// every reader below them (the evaluator, the duplicate trace, the scope
	// check) ignores any other feature's. Grouping them once keeps the gate
	// proportional to the observations instead of to groups times observations.
	observationsByFeature := make(map[string][]sessionObservation)
	for _, entry := range observations {
		feature := entry.observation.Feature
		observationsByFeature[feature] = append(observationsByFeature[feature], entry)
	}
	// The candidate set is derived from the FULL plan, not from the jobs that
	// produced results: a project whose test was planned owns its own silence,
	// whether or not the task got as far as reporting.
	evidence := newEvidenceSource(ws, planned, recovery)

	// projected records whether the session carried a criteria projection at
	// all, which is the one signal that separates "the gate ran" from "the gate
	// was never asked". It is set even when the projection turned out to be
	// unreadable, because that path reports a finding of its own.
	projected := false
	seenProjects := make(map[string]bool)
	for _, job := range ordered {
		projection, found, diagnostics := readProjection(ws.Root, job, results[job.Key()])
		if !found {
			continue
		}
		projected = true
		projectID := job.Project.ID
		if seenProjects[projectID] {
			record.Diagnostics = append(record.Diagnostics, diag.Warningf(features.ErrorCodeDuplicateSpec, projectID,
				"a second criteria projection for project %s was rejected (task %s)", projectID, job.Key()))
			continue
		}
		seenProjects[projectID] = true

		mode, source, err := EffectiveMode(features.VerificationDomainSpecs, ws, ws.ProjectByID(projectID))
		if err != nil {
			return nil, reads, err
		}
		if projection == nil {
			group := features.SpecVerificationGroup{
				Project:             projectID,
				Mode:                mode,
				ModeSource:          source,
				AutomaticEvaluation: mode != features.VerificationModeOff,
				Diagnostics:         diagnostics,
			}
			group.Blocked = features.GroupBlocks(mode, nil, group.Diagnostics)
			record.Groups = append(record.Groups, group)
			continue
		}
		owned := make(map[string]bool, len(projection.Groups))
		for _, criteria := range projection.Groups {
			owned[criteria.Feature] = true
		}
		scope := &scopeOf{ws: ws, projectID: projectID, owned: owned}
		for _, criteria := range projection.Groups {
			reads.Clock = reads.Clock || (mode != features.VerificationModeOff && readsClock(criteria))
			record.Groups = append(record.Groups, evaluateGroup(projectID, criteria, mode, source,
				observationsByFeature[criteria.Feature], reportsByFeature, unread, at, evidence, owned, scope))
		}
	}
	// Nothing was projected and nothing was diagnosed. The record is empty when
	// every selected project a producer applies to ran one that succeeded,
	// because each of them then answered that its project states no
	// requirement. Otherwise there is no record, which the persistence seam
	// contracts as "the gate did not run".
	if !projected && len(record.Diagnostics) == 0 && !producersAnswered(planned, results, producers) {
		return nil, reads, nil
	}
	sortRecord(record)
	return record, reads, nil
}

// readsClock says whether a group's verdicts depend on the instant of the
// evaluation: a threshold check over a rolling window is stale once its
// observation is older than the criterion's freshness bound
// (evidence.EvaluateSpecRequirements).
func readsClock(criteria features.SpecCriteriaGroup) bool {
	for _, requirement := range criteria.Requirements {
		if v := requirement.Verification; v != nil && v.Window != nil && v.Window.Kind == features.WindowKindRolling {
			return true
		}
	}
	return false
}

// evaluateGroup joins one spec's criteria with the session's observations, and
// — only when that join leaves something unresolved — with the observations a
// dependency's cache entry can still supply (recover.go). owned is the set of
// features the project's projection declares, which decides the projects that
// name one of them as their feature authority. scope admits the session's
// observations of the group's feature: one a project outside the owner's
// evidence scope reports grants no support and is an error of the group.
// session needs to hold only the observations of the group's feature, which
// is all Collect passes; any other feature's are read by nothing here. unread
// is what the session's reports carried that the gate could not read.
func evaluateGroup(projectID string, criteria features.SpecCriteriaGroup, mode features.VerificationMode,
	source features.VerificationModeSource, session []sessionObservation,
	reportsByFeature map[string][]features.VerificationReportRef, unread unreadEvidence, at time.Time,
	evidence *evidenceSource, owned map[string]bool, scope *scopeOf) features.SpecVerificationGroup {
	group := features.SpecVerificationGroup{
		Project:    projectID,
		Feature:    criteria.Feature,
		Spec:       criteria.Spec,
		Target:     criteria.Target,
		Mode:       mode,
		ModeSource: source,
	}
	if mode == features.VerificationModeOff {
		// Off collects and evaluates nothing automatically; the group is listed
		// so the audit surface can say so instead of showing an absence.
		group.AutomaticEvaluation = false
		return group
	}
	group.AutomaticEvaluation = true

	observations, reporters, rejected := admitObservations(projectID, criteria, session, scope)
	group.Diagnostics = append(group.Diagnostics, rejected...)
	// An in-scope project whose extension still declares the withdrawn report
	// is named on the group, where the sanction prints it.
	group.Diagnostics = append(group.Diagnostics, unread.staleIn(criteria.Spec, scope)...)

	specRequirements := make([]features.SpecRequirement, 0, len(criteria.SpecRequirements))
	for _, id := range criteria.SpecRequirements {
		specRequirements = append(specRequirements, features.SpecRequirement{ID: id})
	}
	verdicts, unexpected := evaluateVerdicts(criteria, specRequirements, observations, at)
	group.Reports = admittedReports(reportsByFeature[criteria.Feature], scope)

	// The lazy trigger. Recovery runs only for a group the ordinary in-session
	// join could not close, which is what keeps a fully green run free of any
	// extra planning, keying or hashing.
	exemption := currentHostPolicy()
	var recovered *recoveredEvidence
	if evidence != nil && unresolvedInSession(verdicts, exemption) {
		recovered = evidence.forProject(projectID, owned)
		group.Diagnostics = append(group.Diagnostics, recovered.diagnostics...)
		group.Unconsulted = unconsultedCandidates(recovered.unconsulted)
		if len(recovered.observations) > 0 {
			// One re-evaluation over the UNION, never a merge of two verdicts: a
			// restored observation must be able to contradict as well as support,
			// and only the one pure evaluator decides that.
			joined := make([]features.VerificationObservation, 0, len(observations)+len(recovered.observations))
			joined = append(joined, observations...)
			joined = append(joined, recovered.observations...)
			verdicts, unexpected = evaluateVerdicts(criteria, specRequirements, joined, at)
			reporters = reporters.with(recovered.reporters)
			group.Reports = append(group.Reports, recovered.reportsByFeature[criteria.Feature]...)
		}
	}

	// A requirement an environment measures, whose check no observation
	// reported, is left to that environment (environment.go) before the rules
	// below read what is still unobserved: no test attests it, so neither an
	// unconsulted attester nor an exhausted scope explains it. An observation
	// the gate could not read arrived all the same, so a requirement it may
	// name is not left to its environment.
	if recovered != nil {
		unread = unread.with(recovered.unread)
	}
	measured := environmentMeasured(criteria, unread, scope)
	if moved := reclassifyEnvironmentMeasured(verdicts, measured); len(moved) > 0 {
		group.Diagnostics = append(group.Diagnostics,
			environmentMeasuredDiagnostics(criteria.Feature, criteria.Spec, verdicts, moved, measured)...)
	}

	if recovered != nil {
		if moved := reclassifyUnobserved(verdicts, recovered.unconsulted); moved > 0 {
			group.Diagnostics = append(group.Diagnostics,
				unobservedDiagnostic(projectID, criteria.Feature, criteria.Spec, moved, recovered.unconsulted))
		} else if stalled := len(unobservedRequirements(verdicts)); stalled > 0 && !namesStaleExtension(group.Diagnostics) {
			// Every source answered and still nobody reported the check. The
			// verdict stays blocking — that is a requirement no test proves —
			// but the reader is told the gate looked everywhere, instead of
			// being left with a bare "check-not-observed".
			group.Diagnostics = append(group.Diagnostics, exhaustedScopeDiagnostic(
				projectID, criteria.Feature, criteria.Spec, stalled, recovered.consulted()))
		}
	}

	// Whatever recovery found, a requirement whose only unresolved checks this
	// host cannot run is set apart, not sanctioned; see host.go.
	if moved := reclassifyUnsupportedHost(verdicts, exemption); len(moved) > 0 {
		group.Diagnostics = append(group.Diagnostics,
			unsupportedHostDiagnostic(criteria.Feature, criteria.Spec, exemption.host, verdicts, moved))
	}

	group.Diagnostics = append(group.Diagnostics, missedObjectiveDiagnostics(criteria, verdicts)...)
	group.Diagnostics = append(group.Diagnostics, duplicateDiagnostics(criteria, verdicts, reporters)...)
	group.Diagnostics = append(group.Diagnostics, unexpected...)
	group.Requirements = verdicts
	group.Counts = features.CountSpecVerdicts(verdicts)
	group.Blocked = features.GroupBlocks(mode, verdicts, group.Diagnostics)
	return group
}

// evaluateVerdicts is the one projection of the pure evaluator onto the record's
// verdict rows. It is a function rather than inline code because the group may
// be evaluated twice — once on the session's own observations, once on those
// plus what the cache recovered — and both passes must project identically.
func evaluateVerdicts(criteria features.SpecCriteriaGroup, specRequirements []features.SpecRequirement,
	observations []features.VerificationObservation, at time.Time) ([]features.SpecRequirementVerdict, []diag.Diagnostic) {
	evaluations := evidence.EvaluateSpecRequirements(criteria.Feature, specRequirements,
		criteria.Requirements, observations, at)
	verdicts := make([]features.SpecRequirementVerdict, 0, len(evaluations))
	var unexpected []diag.Diagnostic
	for _, evaluation := range evaluations {
		verdict := features.SpecRequirementVerdict{Requirement: evaluation.Requirement, State: evaluation.State}
		if evaluation.Evaluation != nil {
			for _, check := range evaluation.Evaluation.Checks {
				checkVerdict := features.SpecCheckVerdict{
					Check:       check.Check,
					State:       check.State,
					Reason:      check.Reason,
					Measurement: check.Measurement,
					Hosts:       check.Hosts,
				}
				if check.Provenance != nil {
					checkVerdict.Path, checkVerdict.Symbol = check.Provenance.Path, check.Provenance.Symbol
				}
				verdict.Checks = append(verdict.Checks, checkVerdict)
			}
			for _, undeclared := range evaluation.Evaluation.Unexpected {
				unexpected = append(unexpected, diag.Warningf(features.ErrorCodeInvalidObservation,
					criteria.Feature,
					"observation for undeclared check %q on requirement %q grants no support",
					undeclared.Check, evaluation.Requirement))
			}
		}
		verdicts = append(verdicts, verdict)
	}
	return verdicts, unexpected
}

// checkReporters names, per observed check, the projects whose reports carry
// it, in the order the reports were read. An observation states no project, so
// the collector records the one it read each from: that is the only place a
// duplicated check can be traced back to the proofs to remove.
type checkReporters map[string][]string

func checkKey(feature, requirement, check string) string {
	return feature + "\x00" + requirement + "\x00" + check
}

func (reporters checkReporters) add(observation features.VerificationObservation, project string) {
	key := checkKey(observation.Feature, observation.Requirement, observation.Check)
	reporters[key] = append(reporters[key], project)
}

// with returns the union of two indexes without changing either: the session's
// index is shared by every group, and only the group that joined recovered
// observations may see their reporters.
func (reporters checkReporters) with(other checkReporters) checkReporters {
	if len(other) == 0 {
		return reporters
	}
	union := make(checkReporters, len(reporters)+len(other))
	for key, projects := range reporters {
		union[key] = append([]string(nil), projects...)
	}
	for key, projects := range other {
		union[key] = append(union[key], projects...)
	}
	return union
}

// duplicateDiagnostics is the diagnosis of a check two reports carry. The pure
// evaluator refuses to prefer one report and leaves the requirement missing
// with reason duplicate-observation; alone, that reads as a proof nobody wrote.
// The finding names the feature, the requirement, the check and the reporting
// projects, so the author knows which proof to remove.
//
// It is a warning, not an error, for the reason exhaustedScopeDiagnostic gives:
// the requirement's own state already blocks the group under enforce, and an
// error here would block it a second time and change what report mode does.
func duplicateDiagnostics(criteria features.SpecCriteriaGroup, verdicts []features.SpecRequirementVerdict,
	reporters checkReporters) []diag.Diagnostic {
	var diagnostics []diag.Diagnostic
	for _, verdict := range verdicts {
		for _, check := range verdict.Checks {
			if check.Reason != features.ReasonDuplicateObservation {
				continue
			}
			projects := reporters[checkKey(criteria.Feature, verdict.Requirement, check.Check)]
			diagnostics = append(diagnostics, diag.Warningf(features.ErrorCodeDuplicateObservation, criteria.Spec,
				"check %q of requirement %q of feature %q is reported %d times, by %s: "+
					"a check has one proof, so keep one spectest.Proves call for it and remove the others",
				check.Check, verdict.Requirement, criteria.Feature, len(projects), reportingProjects(projects)))
		}
	}
	return diagnostics
}

// reportingProjects renders the reporters of one check: each project once, in
// sorted order, and a project that reported it twice says so, because two
// report tasks of one project are then the duplicate.
func reportingProjects(projects []string) string {
	if len(projects) == 0 {
		return "reports this run could not attribute to a project"
	}
	times := make(map[string]int, len(projects))
	for _, project := range projects {
		times[project]++
	}
	names := make([]string, 0, len(times))
	for project := range times {
		names = append(names, project)
	}
	sort.Strings(names)
	for i, project := range names {
		if times[project] > 1 {
			names[i] = fmt.Sprintf("%s (%d reports)", project, times[project])
		}
	}
	return joinBounded(names)
}

// sessionObservation is one observation a report of this session carries, with
// the project whose report task carried it: an observation states no project.
type sessionObservation struct {
	observation features.VerificationObservation
	project     *workspace.Project
}

// scopeOf is one spec-owning project's evidence scope (evidenceScope), computed
// on first use: a session whose observations of the owner's features all come
// from the owner itself never walks the graph.
type scopeOf struct {
	ws        *workspace.Workspace
	projectID string
	owned     map[string]bool
	computed  bool
	projects  map[string]bool
}

// admits reports whether an observation reported by project may attest a
// feature the owner declares. A workspace without a dependency graph admits
// every reporter, because no scope can be derived.
func (scope *scopeOf) admits(project string) bool {
	if scope == nil || project == scope.projectID {
		return true
	}
	if !scope.computed {
		scope.projects = evidenceScope(scope.ws, scope.projectID, scope.owned)
		scope.computed = true
	}
	return scope.projects == nil || scope.projects[project]
}

// admitObservations returns the session's observations that may join one
// group's evaluation, the index of the projects that reported each, and an
// error finding per observation of the group's feature that a project outside
// the owner's evidence scope reported. Such an observation grants no support.
func admitObservations(projectID string, criteria features.SpecCriteriaGroup, session []sessionObservation,
	scope *scopeOf) ([]features.VerificationObservation, checkReporters, []diag.Diagnostic) {
	observations := make([]features.VerificationObservation, 0, len(session))
	reporters := make(checkReporters)
	var rejected []diag.Diagnostic
	for _, entry := range session {
		observation := entry.observation
		if observation.Feature == criteria.Feature && !scope.admits(entry.project.ID) {
			rejected = append(rejected, outOfScopeDiagnostic(projectID, criteria, entry))
			continue
		}
		observations = append(observations, observation)
		reporters.add(observation, entry.project.ID)
	}
	return observations, reporters, rejected
}

// admittedReports returns the report references of the projects in the owner's
// evidence scope: the group references a report whose observations of its
// feature it may join, and every observation of a rejected project's report is
// rejected.
func admittedReports(reports []features.VerificationReportRef, scope *scopeOf) []features.VerificationReportRef {
	admitted := make([]features.VerificationReportRef, 0, len(reports))
	for _, report := range reports {
		if scope.admits(report.Project) {
			admitted = append(admitted, report)
		}
	}
	if len(admitted) == 0 {
		return nil
	}
	return admitted
}

// outOfScopeDiagnostic names a proof the owner's evidence scope does not
// reach: the check, the reporting project and its proof file, the owner, and
// the three ways to bring the proof into scope.
func outOfScopeDiagnostic(projectID string, criteria features.SpecCriteriaGroup, entry sessionObservation) diag.Diagnostic {
	observation := entry.observation
	proof := path.Join(entry.project.Path, observation.Provenance.Path)
	return diag.Errorf(features.ErrorCodeInvalidObservation, criteria.Spec,
		"check %q of requirement %q of feature %q is proven by %s in %s, which is outside the evidence scope "+
			"of %s, the project that owns the feature: the spec gate reads that proof only on a run that "+
			"selects both projects, so it grants no support. Move the spectest.Proves call into %s, a project "+
			"it depends on or a direct dependent; add a dependency edge between %s and %s; or declare "+
			"featureAuthority.owner %q in the putnami.json of %s",
		observation.Check, observation.Requirement, observation.Feature, entry.project.ID, proof,
		projectID, projectID, projectID, entry.project.ID, observation.Feature, entry.project.ID)
}

// collectObservations reads every observation report the session's report
// producers emitted (jobs.ProducesProofs): the jobs of its
// verification commands that can write the report. Observations survive only
// with trusted provenance: the declaration they name must be a regular,
// contained file of the REPORTING task's own project, so a report can never
// claim another project's source as its proof. What it could not read, a
// declared report it refused and an observation it dropped, is returned as
// unread evidence.
func collectObservations(wsRoot string, ordered []*jobs.ScheduledJob, results map[string]*jobs.JobResult) (
	[]sessionObservation, map[string][]features.VerificationReportRef, unreadEvidence, []diag.Diagnostic) {
	var observations []sessionObservation
	var diagnostics []diag.Diagnostic
	var unread unreadEvidence
	reportsByFeature := make(map[string][]features.VerificationReportRef)
	readPaths := make(map[string]bool)

	for _, job := range ordered {
		if jobs.DeclaresWithdrawnReport(job) {
			stale := WithdrawnReportDiagnostic(job, job.Key())
			diagnostics = append(diagnostics, stale)
			unread.refuse(job.Project.ID)
			unread.stale(job.Project.ID, stale.Message)
			continue
		}
		if !jobs.ProducesProofs(job) {
			continue
		}
		result := results[job.Key()]
		for _, artifact := range jobs.TaskArtifactsOf(result) {
			if !observationArtifact(artifact.ID) {
				continue
			}
			resolved, findings := resolveArtifact(wsRoot, job, artifact.Path)
			diagnostics = append(diagnostics, findings...)
			if resolved == "" {
				unread.refuse(job.Project.ID)
				continue
			}
			if readPaths[resolved] {
				continue
			}
			readPaths[resolved] = true
			data, digest, findings := readContained(wsRoot, resolved)
			diagnostics = append(diagnostics, findings...)
			if data == nil {
				unread.refuse(job.Project.ID)
				continue
			}
			observed, parseFindings := readObservations(data)
			if diag.HasErrors(parseFindings) {
				diagnostics = append(diagnostics, diag.Errorf(features.ErrorCodeInvalidObservation, artifactField(wsRoot, resolved),
					"observations from task %s failed their strict reader", job.Key()))
				unread.refuse(job.Project.ID)
				continue
			}
			reference := features.VerificationReportRef{
				Task:    job.Key(),
				Project: job.Project.ID,
				Path:    artifactField(wsRoot, resolved),
				Digest:  digest,
			}
			seenFeature := make(map[string]bool)
			for _, observation := range observed {
				if !provenanceIsContained(wsRoot, job.Project.Path, observation.Provenance.Path) {
					diagnostics = append(diagnostics, diag.Warningf(features.ErrorCodeInvalidPath, reference.Path,
						"observation (%s, %s, %s) names provenance %q that is not a regular file of project %s; dropped",
						observation.Feature, observation.Requirement, observation.Check,
						observation.Provenance.Path, job.Project.ID))
					unread.drop(observation)
					continue
				}
				observations = append(observations, sessionObservation{observation: observation, project: job.Project})
				if !seenFeature[observation.Feature] {
					seenFeature[observation.Feature] = true
					reportsByFeature[observation.Feature] = append(reportsByFeature[observation.Feature], reference)
				}
			}
		}
	}
	return observations, reportsByFeature, unread, diagnostics
}

// readProjection finds and reads one job's declared criteria projection.
// found is false when the job declares none; a declared projection that cannot
// be read returns found=true with a nil projection and error findings, so the
// caller fails closed instead of treating the project as gate-free.
func readProjection(wsRoot string, job *jobs.ScheduledJob, result *jobs.JobResult) (
	*features.SpecCriteriaProjection, bool, []diag.Diagnostic) {
	var diagnostics []diag.Diagnostic
	for _, artifact := range jobs.TaskArtifactsOf(result) {
		if artifact.ID != features.SpecCriteriaProjectionArtifactID {
			continue
		}
		resolved, findings := resolveArtifact(wsRoot, job, artifact.Path)
		diagnostics = append(diagnostics, findings...)
		if resolved == "" {
			return nil, true, diagnostics
		}
		data, _, findings := readContained(wsRoot, resolved)
		diagnostics = append(diagnostics, findings...)
		if data == nil {
			return nil, true, diagnostics
		}
		projection, parseFindings := features.ParseAndValidateSpecCriteriaProjection(data)
		if projection == nil || diag.HasErrors(parseFindings) {
			diagnostics = append(diagnostics, diag.Errorf(features.ErrorCodeInvalidVerification, artifactField(wsRoot, resolved),
				"criteria projection from task %s failed its strict reader", job.Key()))
			return nil, true, diagnostics
		}
		return projection, true, diagnostics
	}
	return nil, false, diagnostics
}

// resolveArtifact turns a declared artifact path into an absolute location
// inside the session's own output tree. Event paths are output-relative for a
// solo task and workspace-relative in a batch member's normalized form; both
// are accepted, and anything resolving outside .putnami/out is refused.
func resolveArtifact(wsRoot string, job *jobs.ScheduledJob, artifactPath string) (string, []diag.Diagnostic) {
	if artifactPath == "" || strings.Contains(artifactPath, "\\") || filepath.IsAbs(artifactPath) {
		return "", []diag.Diagnostic{diag.Errorf(features.ErrorCodeInvalidPath, job.Key(),
			"artifact path %q is not a relative slash path", artifactPath)}
	}
	outputRoot := filepath.Join(wsRoot, ".putnami", "out")
	candidates := []string{
		filepath.Join(wsproto.CommandOutputDir(wsRoot, job.Project.Path, job.CommandName()), filepath.FromSlash(artifactPath)),
	}
	if strings.HasPrefix(artifactPath, ".putnami/out/") {
		candidates = append(candidates, filepath.Join(wsRoot, filepath.FromSlash(artifactPath)))
	}
	for _, candidate := range candidates {
		cleaned := filepath.Clean(candidate)
		if !pathWithin(outputRoot, cleaned) {
			return "", []diag.Diagnostic{diag.Errorf(features.ErrorCodePathEscape, job.Key(),
				"artifact path %q escapes the session output tree", artifactPath)}
		}
		// Any existing entry resolves; readContained owns the regular-file and
		// symlink discipline so a planted link is refused loudly, not skipped
		// into a quieter "not found".
		if _, err := os.Lstat(cleaned); err == nil {
			return cleaned, nil
		}
	}
	return "", []diag.Diagnostic{diag.Errorf(features.ErrorCodeInvalidPath, job.Key(),
		"declared artifact %q was not found under the session output tree", artifactPath)}
}

// readContained reads one resolved artifact with the bounded, symlink-refusing
// discipline and records the exact content digest of the bytes evaluated.
func readContained(wsRoot, path string) ([]byte, string, []diag.Diagnostic) {
	field := artifactField(wsRoot, path)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, "", []diag.Diagnostic{diag.Errorf(features.ErrorCodeInvalidPath, field, "artifact is unreadable")}
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, "", []diag.Diagnostic{diag.Errorf(features.ErrorCodeSymlinkEscape, field, "artifact is a symlink, which is never followed")}
	}
	if !info.Mode().IsRegular() {
		return nil, "", []diag.Diagnostic{diag.Errorf(features.ErrorCodeInvalidPath, field, "artifact is not a regular file")}
	}
	if info.Size() > maxArtifactBytes {
		return nil, "", []diag.Diagnostic{diag.Errorf(features.ErrorCodeSensitiveContent, field, "artifact exceeds the bounded read size")}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", []diag.Diagnostic{diag.Errorf(features.ErrorCodeInvalidPath, field, "artifact is unreadable")}
	}
	sum := sha256.Sum256(data)
	return data, "sha256:" + hex.EncodeToString(sum[:]), nil
}

// provenanceIsContained reports whether a project-relative provenance path is
// a regular, non-symlink file inside the reporting project's root. The lexical
// half is already guaranteed by the report's strict reader; this is the
// filesystem half a wire contract cannot see.
func provenanceIsContained(wsRoot, projectPath, provenance string) bool {
	if provenance == "" {
		return false
	}
	projectRoot := filepath.Join(wsRoot, filepath.FromSlash(projectPath))
	resolved := filepath.Clean(filepath.Join(projectRoot, filepath.FromSlash(provenance)))
	if !pathWithin(projectRoot, resolved) {
		return false
	}
	info, err := os.Lstat(resolved)
	return err == nil && info.Mode().IsRegular()
}

func pathWithin(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// artifactField renders one absolute artifact location as the
// workspace-relative slash path diagnostics and report references use.
func artifactField(wsRoot, path string) string {
	relative, err := filepath.Rel(wsRoot, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(relative)
}

// ProjectionProducers is the engine-owned seam that names the selected
// projects a criteria-projection producer applies to. The planner decides it,
// and this package does not import the planner.
type ProjectionProducers interface {
	// ApplicableProjects returns the IDs of the session's selected projects
	// for which a plan of the criteria commands that declare the projection
	// holds a criteria-projection producer, whether or not the session planned
	// them.
	ApplicableProjects() (map[string]bool, error)
}

// producersAnswered reports whether every planned criteria-projection producer
// succeeded and every selected project a producer applies to ran one. A
// producer that succeeded without emitting a projection states that its
// project has no requirement; a failed, canceled, skipped or missing result
// states nothing, and neither does a producer the session did not plan.
func producersAnswered(planned []*jobs.ScheduledJob, results map[string]*jobs.JobResult,
	producers ProjectionProducers) bool {
	if producers == nil {
		return false
	}
	answered := make(map[string]bool)
	for _, job := range planned {
		if job == nil || job.Project == nil || !jobs.ProducesSpecCriteriaProjection(job) {
			continue
		}
		result := results[job.Key()]
		if result == nil || result.Status != string(jobs.TaskStatusSuccess) {
			return false
		}
		answered[job.Project.ID] = true
	}
	applicable, err := producers.ApplicableProjects()
	if err != nil {
		return false
	}
	for projectID := range applicable {
		if !answered[projectID] {
			return false
		}
	}
	return true
}

// orderedJobs returns the session's jobs with results, sorted by key, so two
// runs over the same session decide in the same order.
func orderedJobs(planned []*jobs.ScheduledJob, results map[string]*jobs.JobResult) []*jobs.ScheduledJob {
	ordered := make([]*jobs.ScheduledJob, 0, len(planned))
	for _, job := range planned {
		if job == nil || job.Project == nil || results[job.Key()] == nil {
			continue
		}
		ordered = append(ordered, job)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Key() < ordered[j].Key() })
	return ordered
}

func sortRecord(record *features.SpecVerificationRecord) {
	canonical := features.CanonicalSpecVerificationRecord(record)
	*record = *canonical
}

// missedObjectiveDiagnostics names each threshold check whose measured value
// misses its authored target, with the value and the target: the verdict row
// echoes the measurement alone, and a reader of a failed gate needs both.
func missedObjectiveDiagnostics(criteria features.SpecCriteriaGroup, verdicts []features.SpecRequirementVerdict) []diag.Diagnostic {
	criterionOf := make(map[string]*features.VerificationCriterion, len(criteria.Requirements))
	for i := range criteria.Requirements {
		criterionOf[criteria.Requirements[i].ID] = criteria.Requirements[i].Verification
	}
	var diagnostics []diag.Diagnostic
	for _, verdict := range verdicts {
		criterion := criterionOf[verdict.Requirement]
		if criterion == nil || criterion.Kind != features.VerificationKindThreshold || criterion.Target == nil {
			continue
		}
		for _, check := range verdict.Checks {
			if check.Reason != features.ReasonObjectiveMissed || check.Measurement == nil {
				continue
			}
			diagnostics = append(diagnostics, diag.Warningf(features.WarningCodeObjectiveMissed, criteria.Spec,
				"requirement %q of feature %q: check %q measured %s %s %s, which misses its budget of %s %s %s",
				verdict.Requirement, criteria.Feature, check.Check, check.Measurement.Name,
				readableValue(check.Measurement.Value, *criterion.Target), check.Measurement.Unit,
				operatorWords[criterion.Operator], readableValue(*criterion.Target, check.Measurement.Value), criterion.Unit))
		}
	}
	return diagnostics
}

// readableValue prints a measured or authored value with six significant
// digits at most, in plain notation: an average per task reads 135.783, not
// 135.78333333333333. When the value and the budget it is compared with read
// the same that way, it prints the value whole, so a missed budget never reads
// as met.
func readableValue(value, against float64) string {
	short := func(v float64) string {
		rounded, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'g', 6, 64), 64)
		return strconv.FormatFloat(rounded, 'f', -1, 64)
	}
	if value != against && short(value) == short(against) {
		return strconv.FormatFloat(value, 'f', -1, 64)
	}
	return short(value)
}

// operatorWords says a threshold operator as a budget reads.
var operatorWords = map[features.VerificationOperator]string{
	features.OperatorLte: "at most",
	features.OperatorGte: "at least",
	features.OperatorEq:  "exactly",
}

// WithdrawnReportDiagnostic is the error that names the extension of job, a
// verification task that declares only the withdrawn report file, and says to
// upgrade it: its project's evidence is refused, never read as silent.
func WithdrawnReportDiagnostic(job *jobs.ScheduledJob, field string) diag.Diagnostic {
	return diag.Errorf(features.ErrorCodeInvalidObservation, field,
		"%s declares the withdrawn verification report %s; upgrade it to a version that writes proofs in %s",
		extensionName(job), jobs.WithdrawnReportFilename, jobs.ProofFragmentFilename)
}

// isWithdrawnReportDiagnostic reports whether finding is a
// WithdrawnReportDiagnostic.
func isWithdrawnReportDiagnostic(finding diag.Diagnostic) bool {
	return finding.Severity == diag.Error && strings.Contains(finding.Message, "declares the withdrawn verification report")
}

// extensionName names the extension that provides job, or the job when none
// does.
func extensionName(job *jobs.ScheduledJob) string {
	if job.Extension != nil && job.Extension.Name != "" {
		return "the extension " + job.Extension.Name
	}
	return "the task " + job.Key()
}

// namesStaleExtension reports whether findings name an extension that still
// declares the withdrawn report: the gap is then that extension's, and the
// advice to add a spectest.Proves call would mislead.
func namesStaleExtension(findings []diag.Diagnostic) bool {
	for _, finding := range findings {
		if isWithdrawnReportDiagnostic(finding) {
			return true
		}
	}
	return false
}
