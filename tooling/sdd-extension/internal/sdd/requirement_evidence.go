package sdd

import (
	"fmt"
	"path"
	"sort"
	"strings"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/evidence"
	featureproto "go.putnami.dev/protocol/features"
	wsproto "go.putnami.dev/protocol/workspace"
	featureengine "go.putnami.dev/tooling/sdd/extension/internal/features"
	workspace "go.putnami.dev/tooling/sdd/extension/internal/wsview"
)

// The requirement-evidence gate of features-validate.
//
// A requirement is proved when the feature engine finds active supporting
// evidence for it, or when a project's committed specs.baseline.json lists
// it: the baseline states that the spec gate enforces the requirement's
// checks, and specs-ratchet-validate fails a baseline that differs from the
// floor the specs derive. The spec gate judges a check where tests run: a gate
// that runs the tests of every project able to attest it fails a check no
// test reports, while a narrowed run whose attesters it could not consult
// warns `unobserved`, and `validate` alone runs no spec gate. A threshold
// measured over a rolling window is the exception: an environment measures it,
// not a run, so the baseline does not prove it.
//
// A workspace adopts the gate by declaring options.sdd.requirementEvidence in
// putnami.workspace.json. Then a requirement that is not proved and has no
// active contradiction fails unless the debt list,
// options.sdd.requirementEvidence.debt, names it as "<feature>#<requirement>";
// a contradicted requirement fails whatever the list says. The list is exact:
// an entry whose requirement is proved, or that names no requirement the step
// assesses, fails until it is removed. feature-coverage-ratchet-validate fails
// an entry the list at the merge base lacks, so the list only shrinks.
//
// Without the option the missing, stale and contradicted findings stay
// warnings, and the baseline still proves the requirements it lists.

// RequirementEvidenceOption is the key of options.sdd that adopts the gate.
const RequirementEvidenceOption = "requirementEvidence"

// requirementEvidenceDebtMember is the one member of
// options.sdd.requirementEvidence.
const requirementEvidenceDebtMember = "debt"

// Requirement-evidence diagnostic codes.
const (
	// ErrorCodeStaleEvidenceDebt reports a debt entry whose requirement is
	// proved.
	ErrorCodeStaleEvidenceDebt = "sdd.stale_evidence_debt"
	// ErrorCodeUnknownEvidenceDebt reports a debt entry that names no assessed
	// requirement.
	ErrorCodeUnknownEvidenceDebt = "sdd.unknown_evidence_debt"
	// ErrorCodeInvalidRequirementEvidence reports an
	// options.sdd.requirementEvidence block this step cannot read.
	ErrorCodeInvalidRequirementEvidence = "sdd.invalid_requirement_evidence"
)

// evidenceAssessmentRules are the feature engine's findings about a
// requirement's evidence.
var evidenceAssessmentRules = map[string]bool{
	featureproto.WarningCodeMissingEvidence:      true,
	featureproto.WarningCodeStaleEvidence:        true,
	featureproto.WarningCodeContradictedEvidence: true,
}

// requirementEvidenceDebt reads options.sdd.requirementEvidence from block,
// the options.sdd object of the workspace config. adopted is false when the
// option is absent; a malformed option returns findings and is not adopted.
func requirementEvidenceDebt(block map[string]any) ([]string, bool, []diag.Diagnostic) {
	value, found := block[RequirementEvidenceOption]
	if !found {
		return nil, false, nil
	}
	field := wsproto.WorkspaceConfigFilename + "#options.sdd." + RequirementEvidenceOption
	object, ok := value.(map[string]any)
	if !ok {
		return nil, false, []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidRequirementEvidence, field,
			"must be an object whose one member is %s", requirementEvidenceDebtMember)}
	}
	members := make([]string, 0, len(object))
	for member := range object {
		members = append(members, member)
	}
	sort.Strings(members)
	for _, member := range members {
		if member != requirementEvidenceDebtMember {
			return nil, false, []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidRequirementEvidence, field,
				"has the unknown member %q; its one member is %s", member, requirementEvidenceDebtMember)}
		}
	}
	field += "." + requirementEvidenceDebtMember
	raw, found := object[requirementEvidenceDebtMember]
	if !found {
		return nil, false, []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidRequirementEvidence, field,
			"is required: list the requirements no evidence proves yet, or [] when every requirement is proved")}
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, false, []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidRequirementEvidence, field,
			"must be an array of requirements such as \"billing/invoicing#export-format\"")}
	}
	debt := make([]string, 0, len(list))
	seen := make(map[string]bool, len(list))
	var findings []diag.Diagnostic
	for i, entry := range list {
		entryField := fmt.Sprintf("%s[%d]", field, i)
		identity, ok := entry.(string)
		feature, requirement, cut := strings.Cut(identity, "#")
		switch {
		case !ok || !cut || feature == "" || requirement == "" || strings.TrimSpace(identity) != identity:
			findings = append(findings, diag.Errorf(ErrorCodeInvalidRequirementEvidence, entryField,
				"is %s; an entry is a requirement such as \"billing/invoicing#export-format\"", describeDebtEntry(entry)))
		case seen[identity]:
			findings = append(findings, diag.Errorf(ErrorCodeInvalidRequirementEvidence, entryField,
				"lists %s twice", identity))
		default:
			seen[identity] = true
			debt = append(debt, identity)
		}
	}
	if len(findings) > 0 {
		return nil, false, findings
	}
	return debt, true, nil
}

// assessedRequirement is one requirement an evaluation assesses, located at
// its declaration.
type assessedRequirement struct {
	identity string
	subject  evidence.FragmentSubject
	// checked reports that the requirement's own check proves it: a baseline
	// lists it and it is no rolling-window threshold.
	checked bool
}

// requirementEvidenceIndex locates every requirement the evaluated projects
// declare, by the place the feature engine names in its findings.
type requirementEvidenceIndex struct {
	bySubject  map[string]*assessedRequirement
	byIdentity map[string]*assessedRequirement
}

// newRequirementEvidenceIndex indexes the requirements the authored manifests
// at the roots of projects declare, and marks those a committed
// specs.baseline.json of any workspace project lists.
func newRequirementEvidenceIndex(view *workspace.Workspace, reader featureengine.Reader, projects []*workspace.Project) requirementEvidenceIndex {
	index := requirementEvidenceIndex{bySubject: map[string]*assessedRequirement{}, byIdentity: map[string]*assessedRequirement{}}
	evaluated := make(map[string]bool, len(projects))
	for _, project := range projects {
		evaluated[slashRoot(project.Path)] = true
	}
	baselined := baselinedRequirements(view, reader)
	for _, source := range featureengine.DiscoverAuthoredManifestsWith(view, reader).Manifests {
		if source.Manifest == nil || !evaluated[manifestRoot(source)] {
			continue
		}
		for featureIndex, feature := range source.Manifest.Features {
			featureField := source.Field(fmt.Sprintf("features[%d]", featureIndex))
			for position, requirement := range feature.Requirements {
				identity := featureproto.SpecsBaselineRequirementIdentity(feature.ID, requirement.ID)
				if _, seen := index.byIdentity[identity]; seen {
					continue
				}
				assessed := &assessedRequirement{
					identity: identity,
					subject:  evidence.FragmentSubject{Path: source.Path, Symbol: fmt.Sprintf("%s.requirements[%d]", featureField, position)},
					checked:  baselined[identity] && !rollingThreshold(requirement.Verification),
				}
				index.byIdentity[identity] = assessed
				index.bySubject[subjectKey(assessed.subject)] = assessed
			}
		}
	}
	return index
}

// baselinedRequirements is the union of the requirements every project's
// committed specs.baseline.json lists. A baseline this step cannot read
// proves nothing; specs-ratchet-validate reports it.
func baselinedRequirements(view *workspace.Workspace, reader featureengine.Reader) map[string]bool {
	listed := map[string]bool{}
	for _, project := range view.Projects {
		if project == nil {
			continue
		}
		data, err := reader.ReadFile(project.Path, featureproto.SpecsBaselineFilename)
		if err != nil {
			continue
		}
		baseline, _ := featureproto.ParseAndValidateProjectSpecsBaseline(data)
		if baseline == nil {
			continue
		}
		for _, identity := range baseline.ExecutableRequirements {
			listed[identity] = true
		}
	}
	return listed
}

// rollingThreshold reports whether criterion is a threshold measured over a
// rolling window, which an environment measures rather than a run.
func rollingThreshold(criterion *featureproto.VerificationCriterion) bool {
	return criterion != nil && criterion.Kind == featureproto.VerificationKindThreshold &&
		criterion.Window != nil && criterion.Window.Kind == featureproto.WindowKindRolling
}

// manifestRoot is the workspace-relative root that declares source: the
// directory of putnami.features.json, or the parent of features/.
func manifestRoot(source featureproto.ManifestSource) string {
	dir := path.Dir(source.Path)
	if source.Document {
		dir = path.Dir(dir)
	}
	return slashRoot(dir)
}

// slashRoot is a workspace-relative root in slash form, "." for the root.
func slashRoot(root string) string {
	cleaned := path.Clean(strings.ReplaceAll(root, "\\", "/"))
	if cleaned == "" || cleaned == "/" {
		return "."
	}
	return cleaned
}

func subjectKey(subject evidence.FragmentSubject) string {
	return subject.Path + "#" + subject.Symbol
}

// judgeRequirementEvidence applies the requirement-evidence gate to the
// fragments of the workspace feature validation and returns the fragments to
// state. A finding of a requirement its check proves is dropped; under an
// adopted debt list, a finding the list does not allow becomes an error, and
// each entry the findings do not use is stated as an error.
//
// whole says the fragments cover every project the gate validates; a narrower
// evaluation cannot tell an undeclared entry from one another project
// declares, so it states no unknown-entry finding.
func judgeRequirementEvidence(fragments []evidence.Fragment, index requirementEvidenceIndex, debt []string, adopted, whole bool) []evidence.Fragment {
	listed := make(map[string]bool, len(debt))
	for _, identity := range debt {
		listed[identity] = true
	}
	used := map[string]bool{}
	// A declaration file with a structural error was not assessed: its
	// requirements have no evidence finding to use an entry, so an entry
	// there is not judged until the file is fixed.
	unassessed := map[string]bool{}
	for _, fragment := range fragments {
		if fragment.Severity == evidence.FindingError && !evidenceAssessmentRules[fragment.Rule] {
			unassessed[fragment.Subject.Path] = true
		}
	}
	judged := make([]evidence.Fragment, 0, len(fragments))
	for _, fragment := range fragments {
		if !evidenceAssessmentRules[fragment.Rule] {
			judged = append(judged, fragment)
			continue
		}
		requirement := index.bySubject[subjectKey(fragment.Subject)]
		contradicted := fragment.Rule == featureproto.WarningCodeContradictedEvidence
		if requirement != nil && requirement.checked && !contradicted {
			continue
		}
		if !adopted {
			judged = append(judged, fragment)
			continue
		}
		switch {
		case requirement == nil:
			// The engine named a place no declaration holds: fail closed rather
			// than let a debt list it cannot match pass the finding.
			fragment.Severity = evidence.FindingError
		case contradicted:
			used[requirement.identity] = true
			fragment.Severity = evidence.FindingError
			fragment.Message += "; active contradictory evidence fails whatever options.sdd.requirementEvidence.debt lists"
		case listed[requirement.identity]:
			used[requirement.identity] = true
		default:
			fragment.Severity = evidence.FindingError
			fragment.Message += fmt.Sprintf("; options.sdd.requirementEvidence.debt does not list %s: prove it with a check a project's %s lists or a threshold measurement, or remove it",
				requirement.identity, featureproto.SpecsBaselineFilename)
		}
		judged = append(judged, fragment)
	}
	if !adopted {
		return judged
	}
	for i, identity := range debt {
		if used[identity] {
			continue
		}
		if requirement := index.byIdentity[identity]; requirement != nil {
			if unassessed[requirement.subject.Path] {
				continue
			}
			judged = append(judged, requirementEvidenceFinding(ErrorCodeStaleEvidenceDebt, requirement.subject,
				fmt.Sprintf("requirement %q is proved; remove its entry from options.sdd.requirementEvidence.debt", identity)))
			continue
		}
		if !whole {
			continue
		}
		judged = append(judged, requirementEvidenceFinding(ErrorCodeUnknownEvidenceDebt,
			evidence.FragmentSubject{Path: wsproto.WorkspaceConfigFilename, Symbol: fmt.Sprintf("options.sdd.%s.%s[%d]", RequirementEvidenceOption, requirementEvidenceDebtMember, i)},
			fmt.Sprintf("%s names no requirement a validated project declares; remove the entry", identity)))
	}
	sort.SliceStable(judged, func(i, j int) bool { return lessFinding(judged[i], judged[j]) })
	return judged
}

// requirementEvidenceFinding is an error finding of the gate at subject.
func requirementEvidenceFinding(rule string, subject evidence.FragmentSubject, message string) evidence.Fragment {
	return evidence.Fragment{
		ProtocolVersion: evidence.FragmentProtocolVersion,
		Kind:            evidence.FragmentKindFinding,
		Source:          evidence.FragmentSource{Format: FeatureFindingsFormat},
		Subject:         subject,
		Rule:            rule,
		Severity:        evidence.FindingError,
		Message:         message,
	}
}

// judgeEvaluationEvidence applies the requirement-evidence gate to the
// diagnostics of one evaluation of selection, so features validate reports
// what the workspace features step states, under sddOptions, the options.sdd
// block of the workspace config; other diagnostics pass unchanged.
func judgeEvaluationEvidence(ws *workspace.Workspace, sddOptions map[string]any, reader featureengine.Reader, selection Selection, diagnostics []diag.Diagnostic) []diag.Diagnostic {
	debt, adopted, invalid := requirementEvidenceDebt(sddOptions)
	if len(invalid) > 0 {
		return append(diagnostics, invalid...)
	}
	var projects []*workspace.Project
	selected := make(map[string]bool, len(selection.ProjectIDs))
	for _, id := range selection.ProjectIDs {
		selected[id] = true
	}
	for _, project := range ws.Projects {
		if project != nil && (!selection.Scoped || selected[project.ID]) {
			projects = append(projects, project)
		}
	}
	var kept []diag.Diagnostic
	var fragments []evidence.Fragment
	for _, finding := range diagnostics {
		if !evidenceAssessmentRules[finding.Code] {
			kept = append(kept, finding)
			continue
		}
		path, symbol, _ := strings.Cut(finding.Field, "#")
		fragments = append(fragments, evidence.Fragment{
			Subject:  evidence.FragmentSubject{Path: path, Symbol: symbol},
			Rule:     finding.Code,
			Severity: findingSeverity(finding.Severity),
			Message:  finding.Message,
		})
	}
	if len(fragments) == 0 && !adopted {
		return diagnostics
	}
	for _, fragment := range judgeRequirementEvidence(fragments, newRequirementEvidenceIndex(ws, reader, projects), debt, adopted, !selection.Scoped) {
		field := fragment.Subject.Path
		if fragment.Subject.Symbol != "" {
			field += "#" + fragment.Subject.Symbol
		}
		severity := diag.Warning
		if fragment.Severity == evidence.FindingError {
			severity = diag.Error
		}
		kept = append(kept, diag.Diagnostic{Severity: severity, Code: fragment.Rule, Message: fragment.Message, Field: field})
	}
	return kept
}

// findingSeverity is the fragment severity of a diagnostic severity.
func findingSeverity(severity diag.Severity) string {
	switch severity {
	case diag.Error:
		return evidence.FindingError
	case diag.Warning:
		return evidence.FindingWarning
	}
	return evidence.FindingInfo
}
