package specgate

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/cli/model/extension"
	"go.putnami.dev/cli/model/jobs"
	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/evidence"
	features "go.putnami.dev/protocol/features"
	"go.putnami.dev/protocol/features/spectest"
)

// attestingProof is attestingReport's observation stated as a proof fragment,
// the way a stack's test task states a JUnit or TRX case.
func attestingProof(status, provenance string) string {
	return `{"protocolVersion":1,"kind":"proof","source":{"format":"junit"},"subject":{"path":"` + provenance +
		`","symbol":"TestLedgerIssues"},"feature":"billing/invoicing","requirement":"issue","check":"issue-check","status":"` + status + `"}` + "\n"
}

// proofStep is a planned test step whose task declares the evidence fragment
// file, and no report.
func proofStep(fixture *attestedFixture, id string) *jobs.ScheduledJob {
	job := testStep(fixture.ws.ProjectByID(id), "test", false)
	job.Extension.Tasks[job.Step.Task].Declares.Outputs["evidence"] = extension.DeclaredOutput{
		Kind: extension.OutputKindFile, Root: extension.OutputRootCommandOutput, Path: evidence.FragmentFilename}
	return job
}

func TestAProofInTheSessionVerifiesItsCheck(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "spec-gate", "a-proof-a-task-states-is-an-observation")
	fixture := newAttestedFixture(t)
	writeFile(t, filepath.Join(fixture.root, "billing", "invoice_test.go"), "package billing\n")
	job := proofStep(fixture, "/billing")
	fixture.planned[1] = job
	writeFile(t, filepath.Join(fixture.root, ".putnami", "out", "billing", "~test", evidence.FragmentFilename),
		`{"protocolVersion":1,"kind":"finding","source":{"format":"x"},"subject":{"path":"invoice_test.go"},"rule":"r","severity":"info","message":"m"}`+"\n"+
			attestingProof("passed", "invoice_test.go"))
	fixture.results[job.Key()] = resultWithArtifact("success", evidence.FragmentArtifactID, evidence.FragmentFilename)

	group := soleGroup(t, fixture.collect(t, nil))
	if got := requirementState(t, group, "issue"); got != features.RequirementVerified {
		t.Fatalf("issue = %s, want verified by the proof", got)
	}
	if group.Blocked || len(group.Reports) != 1 || group.Reports[0].Path != ".putnami/out/billing/~test/"+evidence.FragmentFilename {
		t.Fatalf("group = %+v, want unblocked with the fragment file as its report", group)
	}

	// A failed case contradicts the check, as a failed observation does.
	writeFile(t, filepath.Join(fixture.root, ".putnami", "out", "billing", "~test", evidence.FragmentFilename),
		attestingProof("failed", "invoice_test.go"))
	if got := requirementState(t, soleGroup(t, fixture.collect(t, nil)), "issue"); got != features.RequirementContradicted {
		t.Fatalf("issue = %s, want contradicted by the failed proof", got)
	}

	// A fragment file the reader refuses gives no observation and fails closed.
	writeFile(t, filepath.Join(fixture.root, ".putnami", "out", "billing", "~test", evidence.FragmentFilename),
		`{"protocolVersion":1,"kind":"proof"}`+"\n")
	record := fixture.collect(t, nil)
	if !soleGroup(t, record).Blocked {
		t.Fatal("a refused fragment file did not block")
	}
	findDiagnostic(t, record.Diagnostics, features.ErrorCodeInvalidObservation)
}

func TestProofsOfOneCheckFromTwoTasksAreADuplicate(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "spec-gate", "proofs-of-one-check-from-two-tasks-block-as-a-duplicate")
	fixture := newAttestedFixture(t)
	writeFile(t, filepath.Join(fixture.root, "billing", "invoice_test.go"), "package billing\n")
	writeFile(t, filepath.Join(fixture.root, ".putnami", "out", "billing", "~test", evidence.FragmentFilename),
		attestingProof("passed", "invoice_test.go"))
	fixture.results[fixture.planned[1].Key()] = resultWithArtifact("success",
		evidence.FragmentArtifactID, evidence.FragmentFilename)
	ledger := proofStep(fixture, "/ledger")
	fixture.planned = append(fixture.planned, ledger)
	writeFile(t, filepath.Join(fixture.root, ".putnami", "out", "ledger", "~test", evidence.FragmentFilename),
		attestingProof("passed", "ledger_test.go"))
	fixture.results[ledger.Key()] = resultWithArtifact("success", evidence.FragmentArtifactID, evidence.FragmentFilename)

	group := soleGroup(t, fixture.collect(t, nil))
	if got := requirementState(t, group, "issue"); got != features.RequirementMissing || !group.Blocked {
		t.Fatalf("issue = %s, blocked = %v, want a blocking duplicate", got, group.Blocked)
	}
	if reason := group.Requirements[0].Checks[0].Reason; reason != features.ReasonDuplicateObservation {
		t.Fatalf("check reason = %q, want %q", reason, features.ReasonDuplicateObservation)
	}
}

func TestAnExtensionThatWritesTheWithdrawnReportIsNamed(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "spec-gate", "an-extension-that-writes-the-withdrawn-report-is-named")
	fixture := newAttestedFixture(t)
	stale := testStep(fixture.ws.ProjectByID("/billing"), "test", false)
	stale.Extension.Name = "@acme/old-go"
	stale.Extension.Tasks[stale.Step.Task].Declares.Outputs["featureVerification"] = extension.DeclaredOutput{
		Kind: extension.OutputKindFile, Root: extension.OutputRootCommandOutput,
		Path: jobs.WithdrawnReportFilename, OptionalEmpty: true}
	fixture.planned[1] = stale
	fixture.results[stale.Key()] = resultWithArtifact("success", "putnami-feature-verification", jobs.WithdrawnReportFilename)

	record := fixture.collect(t, nil)
	group := soleGroup(t, record)
	if !group.Blocked {
		t.Fatalf("group = %+v, want blocked", group)
	}
	// The group carries the error, because the sanction and specs verify print
	// group diagnostics only.
	named := false
	for _, diagnostic := range group.Diagnostics {
		if diagnostic.Severity == diag.Error && strings.Contains(diagnostic.Message, "@acme/old-go") &&
			strings.Contains(diagnostic.Message, "upgrade it") {
			named = true
		}
		if strings.Contains(diagnostic.Message, "spectest.Proves") {
			t.Errorf("the group advises a new test, yet the gap is the stale extension's: %s", diagnostic.Message)
		}
	}
	if !named {
		t.Fatalf("group diagnostics = %+v, want an error that names @acme/old-go and says to upgrade it", group.Diagnostics)
	}
	sanctioned := false
	for _, sanction := range Sanctions(record) {
		sanctioned = sanctioned || strings.Contains(sanction.Message, "@acme/old-go")
	}
	if !sanctioned {
		t.Errorf("sanctions = %+v, want one that names @acme/old-go", Sanctions(record))
	}
}

func TestARestoredFragmentFileGivesItsProofs(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "spec-gate", "a-restored-fragment-file-gives-its-proofs")
	fixture := newAttestedFixture(t)
	path := filepath.Join(fixture.root, ".putnami", "cache", "blobs", "ab", "entry", "files", "evidence")
	writeFile(t, path, attestingProof("passed", "ledger_test.go"))
	recovered := RecoveredReport{Project: "/ledger", Task: "/ledger:test~test", Path: path,
		Field: ".putnami/cache/blobs/ab/entry/files/evidence"}
	group := soleGroup(t, fixture.collect(t, &stubRecovery{answer: Recovery{Reports: []RecoveredReport{recovered}}}))
	if got := requirementState(t, group, "issue"); got != features.RequirementVerified {
		t.Fatalf("issue = %s, want verified by the restored proof", got)
	}
	if len(group.Reports) != 1 || !group.Reports[0].Restored {
		t.Fatalf("reports = %+v, want the restored fragment file", group.Reports)
	}
}

// proofFile states the observations of a report-shaped fixture as the proofs
// file a test job writes, so a fixture keeps its observations readable.
func proofFile(t *testing.T, report string) string {
	t.Helper()
	var parsed struct {
		Observations []features.VerificationObservation `json:"observations"`
	}
	if err := json.Unmarshal([]byte(report), &parsed); err != nil {
		t.Fatalf("fixture %q is not report-shaped: %v", report, err)
	}
	var lines strings.Builder
	for _, observation := range parsed.Observations {
		line, err := json.Marshal(evidence.ProofOf(evidence.FragmentSource{Format: "putnami-spectest"}, observation))
		if err != nil {
			t.Fatal(err)
		}
		lines.Write(line)
		lines.WriteByte('\n')
	}
	return lines.String()
}
