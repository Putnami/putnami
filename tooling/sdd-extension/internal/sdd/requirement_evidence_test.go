package sdd

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.putnami.dev/protocol/evidence"
	featureproto "go.putnami.dev/protocol/features"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	pctx "go.putnami.dev/sdk/extension/context"
	workspace "go.putnami.dev/tooling/sdd/extension/internal/wsview"
)

const requirementEvidenceRequirement = "requirements-carry-evidence"

// requirementEvidenceWorkspace is a Git work tree of one project, billing, whose feature
// billing/invoicing declares four requirements no evidence record proves:
// "issue" and "refund" carry an acceptance check, "budget" is a threshold
// measured over a rolling window, and "export" has no check. billing's
// specs.baseline.json lists baselined. The workspace config declares
// options.sdd.requirementEvidence with debt when debt is not nil.
func requirementEvidenceWorkspace(t *testing.T, baselined, debt []string) *workspace.Workspace {
	t.Helper()
	root := candidateWorkspace(t)
	acceptance := func(id string) featureproto.Requirement {
		return featureproto.Requirement{ID: id, Stage: featureproto.MaturityCoded, EvidenceKinds: []featureproto.EvidenceKind{featureproto.EvidenceKindAttestation},
			Verification: &featureproto.VerificationCriterion{Kind: featureproto.VerificationKindAcceptance, Checks: []string{id + "-check"}}}
	}
	target := 0.999
	feature := featureproto.Feature{
		ID: "billing/invoicing", Type: featureproto.FeatureTypeFeature, Name: "Invoicing", Outcome: "Invoices are issued", Owner: "team", Target: featureproto.MaturityCoded,
		Requirements: []featureproto.Requirement{
			acceptance("issue"),
			acceptance("refund"),
			{ID: "budget", Stage: featureproto.MaturityLiveVerified, EvidenceKinds: []featureproto.EvidenceKind{featureproto.EvidenceKindAttestation},
				Verification: &featureproto.VerificationCriterion{
					Kind: featureproto.VerificationKindThreshold, Checks: []string{"production-delivery-slo"},
					Metric: "billing.delivery.success", Aggregation: featureproto.AggregationRatio, Operator: featureproto.OperatorGte,
					Target: &target, Unit: "ratio", Window: &featureproto.VerificationWindow{Kind: featureproto.WindowKindRolling, Seconds: 2592000},
					Environment: "production", MaxAgeSeconds: 3600,
				}},
			{ID: "export", Stage: featureproto.MaturityCoded, EvidenceKinds: []featureproto.EvidenceKind{featureproto.EvidenceKindAttestation}},
		},
	}
	data, err := featureproto.MarshalManifest(&featureproto.Manifest{ProtocolVersion: featureproto.ManifestProtocolVersion, Namespace: "billing", Features: []featureproto.Feature{feature}})
	if err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, filepath.Join(root, "billing", featureproto.ManifestFilename), string(data))
	if baselined != nil {
		baseline, err := featureproto.MarshalProjectSpecsBaseline(&featureproto.ProjectSpecsBaseline{ProtocolVersion: featureproto.SpecsBaselineProtocolVersion, ExecutableRequirements: baselined})
		if err != nil {
			t.Fatal(err)
		}
		writeFixtureFile(t, filepath.Join(root, "billing", featureproto.SpecsBaselineFilename), string(baseline))
	}
	config := &wsproto.Config{Name: "evidence"}
	if debt != nil {
		entries := make([]any, 0, len(debt))
		for _, entry := range debt {
			entries = append(entries, entry)
		}
		config.Options = map[string]map[string]any{"sdd": {RequirementEvidenceOption: map[string]any{"debt": entries}}}
	}
	return workspace.NewWorkspace(root, config, []*workspace.Project{{ID: "/billing", Name: "@acme/billing", Path: "billing", Extensions: []string{"@putnami/sdd"}}})
}

// requirementEvidenceFindings runs the workspace feature validation and renders each
// evidence finding as "<severity> <rule> <symbol>".
func requirementEvidenceFindings(t *testing.T, ws *workspace.Workspace) []string {
	t.Helper()
	_, fragments, err := BuildFeatureFindingsResult(ws, findingsReferences, 2)
	if err != nil {
		t.Fatalf("BuildFeatureFindingsResult: %v", err)
	}
	var findings []string
	for _, fragment := range fragments {
		if evidenceAssessmentRules[fragment.Rule] || strings.HasPrefix(fragment.Rule, "sdd.") {
			findings = append(findings, fragment.Severity+" "+fragment.Rule+" "+fragment.Subject.Symbol)
		}
	}
	return findings
}

// The canonical manifest orders requirements by stage, then id.
const (
	exportField = "features[0].requirements[0]"
	issueField  = "features[0].requirements[1]"
	refundField = "features[0].requirements[2]"
	budgetField = "features[0].requirements[3]"
)

func TestABaselinedRequirementIsProvedByItsCheck(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", requirementEvidenceRequirement, "a-baseline-requirement-is-proved-by-its-check")
	ws := requirementEvidenceWorkspace(t, []string{"billing/invoicing#issue", "billing/invoicing#refund"}, nil)
	want := []string{
		"warning features.missing_evidence " + budgetField,
		"warning features.missing_evidence " + exportField,
	}
	if got := requirementEvidenceFindings(t, ws); !reflect.DeepEqual(sortedStrings(got), sortedStrings(want)) {
		t.Fatalf("findings = %v, want %v: the baseline proves issue and refund", got, want)
	}
}

func TestARollingThresholdIsNotProvedByTheBaseline(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", requirementEvidenceRequirement, "a-rolling-threshold-is-not-proved-by-the-baseline")
	ws := requirementEvidenceWorkspace(t, []string{"billing/invoicing#budget"}, nil)
	got := strings.Join(requirementEvidenceFindings(t, ws), ",")
	if !strings.Contains(got, "missing_evidence "+issueField) || !strings.Contains(got, "missing_evidence "+budgetField) {
		t.Fatalf("findings = %v, want budget still without evidence although the baseline lists it", got)
	}
}

func TestAnAbsentOptionKeepsWarnings(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", requirementEvidenceRequirement, "an-absent-option-keeps-warnings")
	for _, finding := range requirementEvidenceFindings(t, requirementEvidenceWorkspace(t, nil, nil)) {
		if !strings.HasPrefix(finding, "warning features.missing_evidence ") {
			t.Fatalf("finding %q, want only missing-evidence warnings without options.sdd.requirementEvidence", finding)
		}
	}
}

func TestAnUnlistedRequirementWithoutEvidenceFails(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", requirementEvidenceRequirement, "an-unlisted-requirement-without-evidence-fails")
	ws := requirementEvidenceWorkspace(t, []string{"billing/invoicing#issue", "billing/invoicing#refund"}, []string{"billing/invoicing#budget"})
	want := []string{
		"warning features.missing_evidence " + budgetField,
		"error features.missing_evidence " + exportField,
	}
	if got := requirementEvidenceFindings(t, ws); !reflect.DeepEqual(sortedStrings(got), sortedStrings(want)) {
		t.Fatalf("findings = %v, want %v", got, want)
	}
	_, fragments, _ := BuildFeatureFindingsResult(ws, findingsReferences, 1)
	for _, fragment := range fragments {
		if fragment.Subject.Symbol == exportField && !strings.Contains(fragment.Message, "billing/invoicing#export") {
			t.Errorf("message = %q, want it to name the requirement the list does not hold", fragment.Message)
		}
	}
}

func TestAListedRequirementWithoutEvidenceWarns(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", requirementEvidenceRequirement, "a-listed-requirement-without-evidence-warns")
	ws := requirementEvidenceWorkspace(t, []string{"billing/invoicing#issue", "billing/invoicing#refund"}, []string{"billing/invoicing#budget", "billing/invoicing#export"})
	want := []string{
		"warning features.missing_evidence " + budgetField,
		"warning features.missing_evidence " + exportField,
	}
	if got := requirementEvidenceFindings(t, ws); !reflect.DeepEqual(sortedStrings(got), sortedStrings(want)) {
		t.Fatalf("findings = %v, want %v", got, want)
	}
}

func TestAProvedOrUndeclaredDebtEntryFails(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", requirementEvidenceRequirement, "a-proved-or-undeclared-debt-entry-fails")
	ws := requirementEvidenceWorkspace(t, []string{"billing/invoicing#issue", "billing/invoicing#refund"},
		[]string{"billing/invoicing#budget", "billing/invoicing#export", "billing/invoicing#issue", "billing/invoicing#gone"})
	want := []string{
		"warning features.missing_evidence " + budgetField,
		"warning features.missing_evidence " + exportField,
		"error sdd.stale_evidence_debt " + issueField,
		"error sdd.unknown_evidence_debt options.sdd.requirementEvidence.debt[3]",
	}
	got := requirementEvidenceFindings(t, ws)
	if !reflect.DeepEqual(sortedStrings(got), sortedStrings(want)) {
		t.Fatalf("findings = %v, want %v", got, want)
	}
	_, fragments, _ := BuildFeatureFindingsResult(ws, findingsReferences, 1)
	for _, fragment := range fragments {
		if fragment.Rule == ErrorCodeUnknownEvidenceDebt && fragment.Subject.Path != wsproto.WorkspaceConfigFilename {
			t.Errorf("an unknown entry is stated at %s, want %s", fragment.Subject.Path, wsproto.WorkspaceConfigFilename)
		}
		if fragment.Rule == ErrorCodeStaleEvidenceDebt && fragment.Subject.Path != "billing/"+featureproto.ManifestFilename {
			t.Errorf("a proved entry is stated at %s, want the declaration", fragment.Subject.Path)
		}
	}
}

// features validate reports what the workspace step states.
func TestFeaturesValidateJudgesEvidenceAsTheGateDoes(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", requirementEvidenceRequirement, "an-unlisted-requirement-without-evidence-fails")
	ws := requirementEvidenceWorkspace(t, []string{"billing/invoicing#issue", "billing/invoicing#refund"}, []string{"billing/invoicing#budget"})
	report, err := BuildFeatureTaskValidationResult(ws, Selection{Mode: pctx.SelectionModeProjects, Scoped: true, ProjectIDs: []string{"/billing"}})
	if err == nil {
		t.Fatal("features validate passed a requirement the debt list does not name")
	}
	var got []string
	for _, finding := range report.Diagnostics {
		if evidenceAssessmentRules[finding.Code] {
			got = append(got, string(finding.Severity)+" "+finding.Code+" "+finding.Field)
		}
	}
	want := []string{
		"error features.missing_evidence billing/putnami.features.json#" + exportField,
		"warning features.missing_evidence billing/putnami.features.json#" + budgetField,
	}
	if !reflect.DeepEqual(sortedStrings(got), sortedStrings(want)) {
		t.Fatalf("diagnostics = %v, want %v", got, want)
	}
}

func TestAMalformedDebtListFailsTheTask(t *testing.T) {
	ws := requirementEvidenceWorkspace(t, nil, []string{"billing/invoicing"})
	if _, _, err := BuildFeatureFindingsResult(ws, findingsReferences, 1); err == nil || !strings.Contains(err.Error(), "requirementEvidence") {
		t.Fatalf("err = %v, want the task to fail on an entry that names no requirement", err)
	}
}

// A contradiction is judged before the debt list and the baseline: active
// contradictory evidence fails whatever either says.
func TestAContradictedRequirementAlwaysFails(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", requirementEvidenceRequirement, "a-contradicted-requirement-always-fails")
	subject := evidence.FragmentSubject{Path: "billing/putnami.features.json", Symbol: issueField}
	index := requirementEvidenceIndex{
		bySubject:  map[string]*assessedRequirement{},
		byIdentity: map[string]*assessedRequirement{},
	}
	proved := &assessedRequirement{identity: "billing/invoicing#issue", subject: subject, checked: true}
	index.bySubject[subjectKey(subject)] = proved
	index.byIdentity[proved.identity] = proved
	contradicted := evidence.Fragment{
		ProtocolVersion: evidence.FragmentProtocolVersion, Kind: evidence.FragmentKindFinding,
		Source: evidence.FragmentSource{Format: FeatureFindingsFormat}, Subject: subject,
		Rule: featureproto.WarningCodeContradictedEvidence, Severity: evidence.FindingWarning, Message: `requirement "issue" has active contradictory evidence`,
	}
	judged := judgeRequirementEvidence([]evidence.Fragment{contradicted}, index, []string{"billing/invoicing#issue"}, true, true)
	if len(judged) != 1 || judged[0].Severity != evidence.FindingError || judged[0].Rule != featureproto.WarningCodeContradictedEvidence {
		t.Fatalf("judged = %+v, want one contradicted error although the baseline and the list hold the requirement", judged)
	}
	if kept := judgeRequirementEvidence([]evidence.Fragment{contradicted}, index, nil, false, true); len(kept) != 1 || kept[0].Severity != evidence.FindingWarning {
		t.Fatalf("judged = %+v, want the warning kept without options.sdd.requirementEvidence", kept)
	}
}

func sortedStrings(values []string) []string {
	sorted := append([]string(nil), values...)
	for i := range sorted {
		for j := i + 1; j < len(sorted); j++ {
			if sorted[j] < sorted[i] {
				sorted[i], sorted[j] = sorted[j], sorted[i]
			}
		}
	}
	return sorted
}
