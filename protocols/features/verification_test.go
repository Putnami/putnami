package features

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
)

const evaluationInstant = "2026-08-18T10:00:00Z"

func target(value float64) *float64 { return &value }

func acceptanceRequirement(checks ...string) Requirement {
	return Requirement{
		ID: "lifecycle", Stage: MaturityCoded, EvidenceKinds: []EvidenceKind{EvidenceKindAttestation},
		Verification: &VerificationCriterion{Kind: VerificationKindAcceptance, Checks: checks},
	}
}

func invocationThresholdRequirement() Requirement {
	return Requirement{
		ID: "flush-latency", Stage: MaturityCoded, EvidenceKinds: []EvidenceKind{EvidenceKindAttestation},
		Verification: &VerificationCriterion{
			Kind: VerificationKindThreshold, Checks: []string{"flush-benchmark"},
			Metric: "logger.flush.duration", Aggregation: AggregationP95, Operator: OperatorLte,
			Target: target(25), Unit: "ms", Window: &VerificationWindow{Kind: WindowKindInvocation},
		},
	}
}

func rollingThresholdRequirement() Requirement {
	return Requirement{
		ID: "delivery-slo", Stage: MaturityLiveVerified, EvidenceKinds: []EvidenceKind{EvidenceKindAttestation},
		Verification: &VerificationCriterion{
			Kind: VerificationKindThreshold, Checks: []string{"production-delivery-slo"},
			Metric: "logging.delivery.success", Aggregation: AggregationRatio, Operator: OperatorGte,
			Target: target(0.999), Unit: "ratio",
			Window:      &VerificationWindow{Kind: WindowKindRolling, Seconds: 2592000},
			Environment: "production", MaxAgeSeconds: 3600,
		},
	}
}

func verifiedManifest(requirements ...Requirement) *Manifest {
	feature := Feature{
		ID: "logging/structured-logging", Type: FeatureTypeFeature, Name: "Structured logging",
		Outcome: "Applications emit structured records", Owner: "platform", Target: MaturityCoded,
		Requirements: requirements,
	}
	return &Manifest{ProtocolVersion: ManifestProtocolVersion, Namespace: "logging", Features: []Feature{feature}}
}

func statusObservation(requirement, check string, status ObservationStatus) VerificationObservation {
	return VerificationObservation{
		Feature: "logging/structured-logging", Requirement: requirement, Check: check, Status: status,
		Provenance: ObservationProvenance{Path: "logger_test.go", Symbol: "TestLogger"},
	}
}

func measuredObservation(requirement, check string, measurement ObservationMeasurement, window ObservedWindow, environment string) VerificationObservation {
	return VerificationObservation{
		Feature: "logging/structured-logging", Requirement: requirement, Check: check,
		Measurement: &measurement, Window: &window, Environment: environment,
		Provenance: ObservationProvenance{Path: "internal/slo/delivery.go", Symbol: "ObserveDeliverySLO"},
	}
}

func TestManifestVersionDispatchRefusesTheForwardField(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "strict-versioned-documents", "a-version-1-manifest-refuses-the-verification-field")
	criterion := `"verification":{"kind":"acceptance","checks":["lifecycle-flush"]}`
	requirement := `{"id":"lifecycle","stage":"coded","evidenceKinds":["attestation"],` + criterion + `}`
	feature := `{"id":"logging/structured-logging","type":"feature","name":"L","outcome":"L","owner":"p","target":"coded","requirements":[` + requirement + `]}`

	current := `{"protocolVersion":2,"namespace":"logging","features":[` + feature + `]}`
	manifest, findings := ParseAndValidateManifest([]byte(current))
	if manifest == nil || diag.HasErrors(findings) {
		t.Fatalf("current manifest rejected the closed criterion: %#v %v", manifest, findings)
	}
	if manifest.Features[0].Requirements[0].Verification == nil {
		t.Fatal("criterion was dropped instead of parsed")
	}

	legacy := `{"protocolVersion":1,"namespace":"logging","features":[` + feature + `]}`
	parsed, legacyFindings := ParseManifest([]byte(legacy))
	if parsed != nil || !hasCode(legacyFindings, ErrorCodeUnknownField) {
		t.Fatalf("legacy manifest accepted the forward field: %#v %v", parsed, legacyFindings)
	}

	// A caller that skips the strict decoder and builds the struct directly is
	// refused by validation for the same reason.
	direct := verifiedManifest(acceptanceRequirement("lifecycle-flush"))
	direct.ProtocolVersion = MinimumManifestProtocolVersion
	if findings := ValidateManifest(direct); !hasCode(findings, ErrorCodeUnknownField) {
		t.Fatalf("legacy struct accepted the forward field: %v", findings)
	}

	// A legacy manifest that declares no criterion stays readable unchanged.
	legacyValid := `{"protocolVersion":1,"namespace":"logging","features":[{"id":"logging/structured-logging","type":"feature","name":"L","outcome":"L","owner":"p","target":"modeled"}]}`
	if parsed, findings := ParseAndValidateManifest([]byte(legacyValid)); parsed == nil || diag.HasErrors(findings) {
		t.Fatalf("legacy manifest without a criterion rejected: %#v %v", parsed, findings)
	}
}

func TestEveryCommittedManifestIsOnTheCriteriaWire(t *testing.T) {
	// Every committed manifest is version 2 and validates. Version 1 stays
	// readable (the dispatch tests above cover it), but no committed manifest
	// uses it, so a new or edited manifest on version 1 fails here. The test
	// names no path: adding a project with a features manifest edits nothing
	// under protocols/features.
	//
	// The walk skips gitignored roots. A developer worktree legitimately holds
	// whole checkouts under .context (agent scratch) and .putnami (materialized
	// artifacts); those manifests are not this repository's committed state, and
	// reading them makes the check fail on facts the branch does not own. Same
	// skip set the language extensions' project discovery uses.
	skipped := map[string]bool{
		".cache": true, ".context": true, ".gen": true, ".git": true, ".putnami": true,
		"compiled": true, "dist": true, "node_modules": true, "vendor": true,
	}
	root := filepath.Join("..", "..")
	checked := 0
	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if skipped[entry.Name()] {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Name() != ManifestFilename {
			return nil
		}
		//nolint:gosec // the walk only reaches this repository's committed manifests
		data, readErr := os.ReadFile(name)
		if readErr != nil {
			return readErr
		}
		relative, relErr := filepath.Rel(root, name)
		if relErr != nil {
			return relErr
		}
		manifest, findings := ParseAndValidateManifest(data)
		switch {
		case manifest == nil || diag.HasErrors(findings):
			t.Errorf("committed manifest %s no longer validates: %v", relative, findings)
		case manifest.ProtocolVersion != ManifestCriteriaProtocolVersion:
			t.Errorf("committed manifest %s is version %d, want %d", relative, manifest.ProtocolVersion, ManifestCriteriaProtocolVersion)
		}
		checked++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no committed manifest was reached; the check is vacuous")
	}
}

// TestCommittedFeatureDocumentsValidate reads every committed features/
// directory of a workspace or project root: each document validates on the
// criteria wire, and no root also holds putnami.features.json.
func TestCommittedFeatureDocumentsValidate(t *testing.T) {
	skipped := map[string]bool{
		".cache": true, ".context": true, ".gen": true, ".git": true, ".putnami": true,
		"compiled": true, "dist": true, "node_modules": true, "vendor": true,
		"fixtures": true, "testdata": true,
	}
	root := filepath.Join("..", "..")
	checked := 0
	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		if skipped[entry.Name()] {
			return fs.SkipDir
		}
		if entry.Name() != FeatureDirectory || isWorkspaceOrProjectRoot(name) || !isWorkspaceOrProjectRoot(filepath.Dir(name)) {
			return nil
		}
		if _, statErr := os.Stat(filepath.Join(filepath.Dir(name), ManifestFilename)); statErr == nil {
			t.Errorf("%s holds both %s and %s/", filepath.Dir(name), ManifestFilename, FeatureDirectory)
		}
		documents, globErr := filepath.Glob(filepath.Join(name, "*.json"))
		if globErr != nil {
			return globErr
		}
		for _, path := range documents {
			//nolint:gosec // the walk only reaches this repository's committed documents
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			document, findings := ParseAndValidateFeatureDocument(data)
			switch {
			case document == nil || diag.HasErrors(findings):
				t.Errorf("committed feature document %s does not validate: %v", path, findings)
			case document.ProtocolVersion != ManifestCriteriaProtocolVersion:
				t.Errorf("committed feature document %s is version %d, want %d", path, document.ProtocolVersion, ManifestCriteriaProtocolVersion)
			}
			checked++
		}
		return fs.SkipDir
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no committed feature document was reached; the check is vacuous")
	}
}

// isWorkspaceOrProjectRoot reports whether a directory holds putnami.json or
// putnami.workspace.json.
func isWorkspaceOrProjectRoot(directory string) bool {
	for _, name := range []string{"putnami.json", "putnami.workspace.json"} {
		if _, err := os.Stat(filepath.Join(directory, name)); err == nil {
			return true
		}
	}
	return false
}

func TestVerificationCriterionShapeIsClosed(t *testing.T) {
	for _, test := range []struct {
		name    string
		mutate  func(*Requirement)
		wantErr bool
	}{
		{name: "acceptance", mutate: func(Requirement *Requirement) {}},
		{name: "unknown kind", mutate: func(r *Requirement) { r.Verification.Kind = "smoke" }, wantErr: true},
		{name: "no checks", mutate: func(r *Requirement) { r.Verification.Checks = nil }, wantErr: true},
		{name: "duplicate check", mutate: func(r *Requirement) {
			r.Verification.Checks = []string{"flush-visits-every-sink", "flush-visits-every-sink"}
		}, wantErr: true},
		{name: "non-canonical check", mutate: func(r *Requirement) { r.Verification.Checks = []string{"Flush Visits"} }, wantErr: true},
		{name: "unbounded check", mutate: func(r *Requirement) {
			r.Verification.Checks = []string{strings.Repeat("a", checkIDMaxLength+1)}
		}, wantErr: true},
		{name: "acceptance with metric", mutate: func(r *Requirement) { r.Verification.Metric = "logger.flush.duration" }, wantErr: true},
		{name: "acceptance with target", mutate: func(r *Requirement) { r.Verification.Target = target(0) }, wantErr: true},
		{name: "acceptance with window", mutate: func(r *Requirement) {
			r.Verification.Window = &VerificationWindow{Kind: WindowKindInvocation}
		}, wantErr: true},
		{name: "acceptance with environment", mutate: func(r *Requirement) { r.Verification.Environment = "production" }, wantErr: true},
		{name: "without attestation", mutate: func(r *Requirement) {
			r.EvidenceKinds = []EvidenceKind{EvidenceKindCapability}
		}, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			requirement := acceptanceRequirement("flush-visits-every-sink")
			test.mutate(&requirement)
			findings := ValidateManifest(verifiedManifest(requirement))
			if got := hasCode(findings, ErrorCodeInvalidVerification); got != test.wantErr {
				t.Fatalf("invalid verification = %v, want %v; findings: %v", got, test.wantErr, findings)
			}
		})
	}
}

func TestThresholdCriterionRequiresACompleteObjective(t *testing.T) {
	for _, test := range []struct {
		name    string
		mutate  func(*Requirement)
		wantErr bool
	}{
		{name: "invocation objective", mutate: func(*Requirement) {}},
		{name: "zero target", mutate: func(r *Requirement) { r.Verification.Target = target(0) }},
		{name: "negative target", mutate: func(r *Requirement) { r.Verification.Target = target(-3.5) }},
		{name: "absent target", mutate: func(r *Requirement) { r.Verification.Target = nil }, wantErr: true},
		{name: "NaN target", mutate: func(r *Requirement) { r.Verification.Target = target(math.NaN()) }, wantErr: true},
		{name: "positive infinite target", mutate: func(r *Requirement) {
			r.Verification.Target = target(math.Inf(1))
		}, wantErr: true},
		{name: "negative infinite target", mutate: func(r *Requirement) {
			r.Verification.Target = target(math.Inf(-1))
		}, wantErr: true},
		{name: "two checks", mutate: func(r *Requirement) {
			r.Verification.Checks = []string{"flush-benchmark", "flush-load-test"}
		}, wantErr: true},
		{name: "unknown aggregation", mutate: func(r *Requirement) { r.Verification.Aggregation = "p999" }, wantErr: true},
		{name: "strict operator", mutate: func(r *Requirement) { r.Verification.Operator = "lt" }, wantErr: true},
		{name: "no metric", mutate: func(r *Requirement) { r.Verification.Metric = "" }, wantErr: true},
		{name: "unbounded metric", mutate: func(r *Requirement) {
			r.Verification.Metric = strings.Repeat("a", semanticCodeMaxLength+1)
		}, wantErr: true},
		{name: "no unit", mutate: func(r *Requirement) { r.Verification.Unit = "" }, wantErr: true},
		{name: "no window", mutate: func(r *Requirement) { r.Verification.Window = nil }, wantErr: true},
		{name: "unknown window kind", mutate: func(r *Requirement) { r.Verification.Window.Kind = "daily" }, wantErr: true},
		{name: "invocation window with duration", mutate: func(r *Requirement) { r.Verification.Window.Seconds = 60 }, wantErr: true},
		{name: "invocation window with freshness", mutate: func(r *Requirement) { r.Verification.MaxAgeSeconds = 60 }, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			requirement := invocationThresholdRequirement()
			test.mutate(&requirement)
			findings := ValidateManifest(verifiedManifest(requirement))
			if got := hasCode(findings, ErrorCodeInvalidVerification); got != test.wantErr {
				t.Fatalf("invalid verification = %v, want %v; findings: %v", got, test.wantErr, findings)
			}
		})
	}
}

func TestRollingObjectiveRequiresLiveVerifiedAuthority(t *testing.T) {
	manifest := verifiedManifest(rollingThresholdRequirement())
	manifest.Features[0].Target = MaturityLiveVerified
	manifest.Features[0].Requirements = append(manifest.Features[0].Requirements,
		Requirement{ID: "implementation", Stage: MaturityCoded, EvidenceKinds: []EvidenceKind{EvidenceKindCapability}},
		Requirement{ID: "integration", Stage: MaturityWired, EvidenceKinds: []EvidenceKind{EvidenceKindArtifact}},
		Requirement{ID: "enabled", Stage: MaturityDefaultOn, EvidenceKinds: []EvidenceKind{EvidenceKindCapability}},
	)
	if findings := ValidateManifest(manifest); diag.HasErrors(findings) {
		t.Fatalf("valid rolling objective rejected: %v", findings)
	}

	for _, test := range []struct {
		name   string
		mutate func(*Manifest)
	}{
		{name: "no environment", mutate: func(m *Manifest) { rollingCriterion(t, m).Environment = "" }},
		{name: "no freshness bound", mutate: func(m *Manifest) { rollingCriterion(t, m).MaxAgeSeconds = 0 }},
		{name: "negative freshness bound", mutate: func(m *Manifest) { rollingCriterion(t, m).MaxAgeSeconds = -1 }},
		{name: "zero duration", mutate: func(m *Manifest) { rollingCriterion(t, m).Window.Seconds = 0 }},
		{name: "negative duration", mutate: func(m *Manifest) { rollingCriterion(t, m).Window.Seconds = -1 }},
		{name: "unbounded duration", mutate: func(m *Manifest) {
			rollingCriterion(t, m).Window.Seconds = rollingWindowMaxSeconds + 1
		}},
		{name: "below live-verified", mutate: func(m *Manifest) {
			for i := range m.Features[0].Requirements {
				if m.Features[0].Requirements[i].ID == "delivery-slo" {
					m.Features[0].Requirements[i].Stage = MaturityCoded
				}
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			mutated := CanonicalManifest(manifest)
			test.mutate(mutated)
			if findings := ValidateManifest(mutated); !hasCode(findings, ErrorCodeInvalidVerification) {
				t.Fatalf("invalid rolling objective accepted: %v", findings)
			}
		})
	}
}

func rollingCriterion(t *testing.T, manifest *Manifest) *VerificationCriterion {
	t.Helper()
	for i := range manifest.Features[0].Requirements {
		if manifest.Features[0].Requirements[i].ID == "delivery-slo" {
			return manifest.Features[0].Requirements[i].Verification
		}
	}
	t.Fatal("rolling requirement is missing")
	return nil
}

func TestVerificationReportShapeIsClosedAndBounded(t *testing.T) {
	valid := VerificationObservation{
		Feature: "logging/structured-logging", Requirement: "lifecycle", Check: "flush-visits-every-sink",
		Status: ObservationPassed, Provenance: ObservationProvenance{Path: "logger_test.go"},
	}
	if findings := ValidateVerificationReport(&VerificationReport{ProtocolVersion: 1, Observations: []VerificationObservation{valid}}); diag.HasErrors(findings) {
		t.Fatalf("valid acceptance observation rejected: %v", findings)
	}

	for _, test := range []struct {
		name   string
		mutate func(*VerificationObservation)
		want   string
	}{
		{name: "no verdict", mutate: func(o *VerificationObservation) { o.Status = "" }, want: ErrorCodeInvalidObservation},
		{name: "unknown status", mutate: func(o *VerificationObservation) { o.Status = "flaky" }, want: ErrorCodeInvalidObservation},
		{name: "status with window", mutate: func(o *VerificationObservation) {
			o.Window = &ObservedWindow{Start: evaluationInstant, End: evaluationInstant}
		}, want: ErrorCodeInvalidObservation},
		{name: "status with environment", mutate: func(o *VerificationObservation) { o.Environment = "production" }, want: ErrorCodeInvalidObservation},
		{name: "both verdicts", mutate: func(o *VerificationObservation) {
			o.Measurement = &ObservationMeasurement{Name: "logger.flush.duration", Aggregation: AggregationP95, Value: 12, Unit: "ms"}
			o.Window = &ObservedWindow{Start: evaluationInstant, End: evaluationInstant}
		}, want: ErrorCodeInvalidObservation},
		{name: "non-canonical feature", mutate: func(o *VerificationObservation) { o.Feature = "Logging" }, want: ErrorCodeUnknownFeature},
		{name: "non-canonical requirement", mutate: func(o *VerificationObservation) { o.Requirement = "Life Cycle" }, want: ErrorCodeUnknownRequirement},
		{name: "non-canonical check", mutate: func(o *VerificationObservation) { o.Check = "Flush Visits" }, want: ErrorCodeInvalidObservation},
		{name: "escaping provenance", mutate: func(o *VerificationObservation) { o.Provenance.Path = "../secrets/logger_test.go" }, want: ErrorCodePathEscape},
		{name: "absolute provenance", mutate: func(o *VerificationObservation) { o.Provenance.Path = "/Users/alice/logger_test.go" }, want: ErrorCodeInvalidPath},
	} {
		t.Run(test.name, func(t *testing.T) {
			observation := valid
			test.mutate(&observation)
			findings := ValidateVerificationReport(&VerificationReport{ProtocolVersion: 1, Observations: []VerificationObservation{observation}})
			if !hasCode(findings, test.want) {
				t.Fatalf("invalid observation accepted: %v", findings)
			}
			if joined := strings.Join(signatures(findings), "\n"); strings.Contains(joined, "/Users/alice") || strings.Contains(joined, "secrets") {
				t.Fatalf("diagnostics leaked a raw path: %s", joined)
			}
		})
	}

	duplicate := []VerificationObservation{valid, valid}
	if findings := ValidateVerificationReport(&VerificationReport{ProtocolVersion: 1, Observations: duplicate}); !hasCode(findings, ErrorCodeDuplicateObservation) {
		t.Fatalf("duplicate observation accepted: %v", findings)
	}

	oversized := make([]VerificationObservation, VerificationReportMaxObservations+1)
	for i := range oversized {
		oversized[i] = valid
		oversized[i].Check = "check-" + strings.Repeat("a", i%16+1)
	}
	if findings := ValidateVerificationReport(&VerificationReport{ProtocolVersion: 1, Observations: oversized}); !hasCode(findings, ErrorCodeInvalidObservation) {
		t.Fatal("unbounded report accepted")
	}
}

func TestMeasuredObservationBoundaries(t *testing.T) {
	measurement := ObservationMeasurement{Name: "logging.delivery.success", Aggregation: AggregationRatio, Value: 0.9994, Unit: "ratio"}
	window := ObservedWindow{Start: "2026-07-19T10:00:00Z", End: evaluationInstant}
	valid := measuredObservation("delivery-slo", "production-delivery-slo", measurement, window, "production")
	if findings := ValidateVerificationReport(&VerificationReport{ProtocolVersion: 1, Observations: []VerificationObservation{valid}}); diag.HasErrors(findings) {
		t.Fatalf("valid measured observation rejected: %v", findings)
	}

	for _, test := range []struct {
		name   string
		mutate func(*VerificationObservation)
	}{
		{name: "no window", mutate: func(o *VerificationObservation) { o.Window = nil }},
		{name: "unparsable window", mutate: func(o *VerificationObservation) { o.Window.Start = "2026-07-19" }},
		{name: "inverted window", mutate: func(o *VerificationObservation) {
			o.Window.Start, o.Window.End = o.Window.End, o.Window.Start
		}},
		{name: "unknown aggregation", mutate: func(o *VerificationObservation) { o.Measurement.Aggregation = "p999" }},
		{name: "non-finite value", mutate: func(o *VerificationObservation) { o.Measurement.Value = math.Inf(1) }},
		{name: "NaN value", mutate: func(o *VerificationObservation) { o.Measurement.Value = math.NaN() }},
		{name: "non-semantic metric", mutate: func(o *VerificationObservation) { o.Measurement.Name = "Delivery Success" }},
		{name: "non-semantic unit", mutate: func(o *VerificationObservation) { o.Measurement.Unit = "Ratio" }},
		{name: "non-semantic environment", mutate: func(o *VerificationObservation) { o.Environment = "tenant Customer-42" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			observation := valid
			copiedMeasurement, copiedWindow := measurement, window
			observation.Measurement, observation.Window = &copiedMeasurement, &copiedWindow
			test.mutate(&observation)
			findings := ValidateVerificationReport(&VerificationReport{ProtocolVersion: 1, Observations: []VerificationObservation{observation}})
			if !hasCode(findings, ErrorCodeInvalidObservation) {
				t.Fatalf("invalid measured observation accepted: %v", findings)
			}
			if strings.Contains(strings.Join(signatures(findings), "\n"), "Customer-42") {
				t.Fatal("diagnostics leaked tenant data")
			}
		})
	}
}

func TestVerificationCanonicalizationIsDeterministicAndNonMutating(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "canonical-bytes-across-languages", "go-reproduces-the-verification-report-golden")
	data, err := os.ReadFile(filepath.Join("fixtures", "equivalence", "go-typescript-verification.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	report, findings := ParseAndValidateVerificationReport(data)
	if report == nil || diag.HasErrors(findings) {
		t.Fatalf("golden: %v", findings)
	}
	slices.Reverse(report.Observations)
	before := append([]VerificationObservation(nil), report.Observations...)
	first, err := MarshalVerificationReport(report)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, data) {
		t.Fatalf("canonical bytes differ\n%s", first)
	}
	if !reflect.DeepEqual(before, report.Observations) {
		t.Fatal("canonicalization mutated caller observation order")
	}
	for range 100 {
		got, err := MarshalVerificationReport(report)
		if err != nil || !bytes.Equal(got, first) {
			t.Fatalf("unstable serialization: %v", err)
		}
	}

	// A criterion's expected checks are an unordered set, so canonicalization
	// sorts them without touching the caller's authored slice.
	manifest := verifiedManifest(acceptanceRequirement("flush-visits-every-sink", "close-visits-every-sink"))
	authored := append([]string(nil), manifest.Features[0].Requirements[0].Verification.Checks...)
	canonical := CanonicalManifest(manifest)
	if got := canonical.Features[0].Requirements[0].Verification.Checks; !slices.Equal(got, []string{"close-visits-every-sink", "flush-visits-every-sink"}) {
		t.Fatalf("checks are not canonically ordered: %v", got)
	}
	if !slices.Equal(manifest.Features[0].Requirements[0].Verification.Checks, authored) {
		t.Fatal("canonicalization mutated the caller-owned criterion")
	}
	canonical.Features[0].Requirements[0].Verification.Target = target(1)
	if manifest.Features[0].Requirements[0].Verification.Target != nil {
		t.Fatal("canonicalization shared the caller-owned criterion pointer")
	}
}

func TestVerificationReportFieldSetMatchesThePublishedSchema(t *testing.T) {
	wantReport := []string{"$schema", "protocolVersion", "observations"}
	if got := jsonFieldNames(t, VerificationReport{}); !slices.Equal(got, wantReport) {
		t.Fatalf("report field set drifted: %v", got)
	}
	wantObservation := []string{"feature", "requirement", "check", "status", "measurement", "window", "environment", "hosts", "provenance"}
	if got := jsonFieldNames(t, VerificationObservation{}); !slices.Equal(got, wantObservation) {
		t.Fatalf("observation field set drifted: %v", got)
	}
	// The payload deliberately cannot name its own authority or objective.
	for _, forbidden := range []string{"issuer", "project", "source", "binding", "target", "verdict", "outcome", "stage"} {
		if slices.Contains(wantObservation, forbidden) {
			t.Fatalf("an observation must not carry %q", forbidden)
		}
	}
	if got := jsonFieldNames(t, ObservationMeasurement{}); !slices.Equal(got, []string{"name", "aggregation", "value", "unit"}) {
		t.Fatalf("measurement field set drifted: %v", got)
	}
	if got := jsonFieldNames(t, ObservationProvenance{}); !slices.Equal(got, []string{"path", "symbol"}) {
		t.Fatalf("observation provenance field set drifted: %v", got)
	}
	if got := jsonFieldNames(t, VerificationCriterion{}); !slices.Equal(got, []string{
		"kind", "checks", "metric", "aggregation", "operator", "target", "unit", "window", "environment", "maxAgeSeconds",
	}) {
		t.Fatalf("criterion field set drifted: %v", got)
	}

	assertSchemaProperties(t, filepath.Join("schemas", "putnami-feature-verification.json"), VerificationReportSchemaURL, wantReport)
	assertDefProperties(t, filepath.Join("schemas", "putnami-feature-verification.json"), "observation", wantObservation)
	assertDefProperties(t, filepath.Join("schemas", "putnami-features.json"), "verification", jsonFieldNames(t, VerificationCriterion{}))
}

func assertSchemaProperties(t *testing.T, filename, wantID string, want []string) {
	t.Helper()
	//nolint:gosec // the test supplies its own committed schema path
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		ID         string                     `json:"$id"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	if schema.ID != wantID {
		t.Fatalf("schema $id %q does not match the published URL", schema.ID)
	}
	assertSameNames(t, schema.Properties, want)
}

func assertDefProperties(t *testing.T, filename, definition string, want []string) {
	t.Helper()
	//nolint:gosec // the test supplies its own committed schema path
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Defs map[string]struct {
			Properties map[string]json.RawMessage `json:"properties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	def, found := schema.Defs[definition]
	if !found {
		t.Fatalf("schema %s has no %q definition", filename, definition)
	}
	assertSameNames(t, def.Properties, want)
}

func assertSameNames(t *testing.T, properties map[string]json.RawMessage, want []string) {
	t.Helper()
	published := make([]string, 0, len(properties))
	for name := range properties {
		published = append(published, name)
	}
	slices.Sort(published)
	expected := append([]string(nil), want...)
	slices.Sort(expected)
	if !slices.Equal(published, expected) {
		t.Fatalf("schema properties diverged from the Go wire type: %v, want %v", published, expected)
	}
}

func TestCheckStatesMapOntoTheDurableEvidenceVocabulary(t *testing.T) {
	for _, test := range []struct {
		state       CheckState
		wantOutcome EvidenceOutcome
		wantGranted bool
	}{
		{state: CheckSatisfied, wantOutcome: EvidenceOutcomeSupports, wantGranted: true},
		{state: CheckViolated, wantOutcome: EvidenceOutcomeContradicts, wantGranted: true},
		{state: CheckMissing},
		{state: CheckStale},
		{state: CheckUnclassified},
	} {
		outcome, granted := CheckEvaluation{State: test.state}.EvidenceOutcome()
		if granted != test.wantGranted || outcome != test.wantOutcome {
			t.Errorf("%q = (%q, %v)", test.state, outcome, granted)
		}
	}

	// An adapter records an automated claim, never a human product promise.
	acceptance := VerificationCriterion{Kind: VerificationKindAcceptance}
	threshold := VerificationCriterion{Kind: VerificationKindThreshold}
	if acceptance.AttestationClaim() != AttestationClaimAcceptance || threshold.AttestationClaim() != AttestationClaimObjectiveMet {
		t.Fatal("automated attestation claims drifted")
	}
	for _, claim := range []AttestationClaim{AttestationClaimAcceptance, AttestationClaimObjectiveMet} {
		if productPromiseClaims[claim] {
			t.Fatalf("automated claim %q requires human authority", claim)
		}
		record := basicEvidence()
		record.Subject = EvidenceSubject{Kind: EvidenceKindAttestation, Attestation: &AttestationSubject{Claim: claim}}
		if findings := ValidateEvidenceDocument(&EvidenceDocument{ProtocolVersion: EvidenceProtocolVersion, Evidence: []EvidenceRecord{record}}); diag.HasErrors(findings) {
			t.Fatalf("automated attestation %q rejected: %v", claim, findings)
		}
	}
}

func TestVerificationDiagnosticCodesAreReserved(t *testing.T) {
	for _, code := range []string{ErrorCodeInvalidVerification, ErrorCodeInvalidObservation, ErrorCodeDuplicateObservation} {
		if !ValidDiagnosticCodes[code] {
			t.Errorf("diagnostic code %q is not in the reserved automation vocabulary", code)
		}
		if !strings.HasPrefix(code, "features.") {
			t.Errorf("diagnostic code %q leaves the features vocabulary", code)
		}
	}
}
