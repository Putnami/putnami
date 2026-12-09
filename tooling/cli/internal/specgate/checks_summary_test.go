package specgate

import (
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"go.putnami.dev/cli/model/extension"
	"go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/protocol/evidence"
	features "go.putnami.dev/protocol/features"
	"go.putnami.dev/protocol/features/spectest"
)

// checkJob is a task of project under command, such as validate~specs.
func checkJob(project, command, name string) *jobs.ScheduledJob {
	return &jobs.ScheduledJob{
		Project: &workspace.Project{ID: project, Name: project, Path: strings.TrimPrefix(project, "/")},
		JobDef:  &extension.JobDefinition{Name: name, CommandName: command},
	}
}

// summaryRun is a run of three checks that passed and a build that is no
// check.
func summaryRun() SummaryInput {
	planned := []*jobs.ScheduledJob{
		checkJob("/billing", "validate", "validate~specs"),
		checkJob("/ledger", "validate", "validate~specs"),
		checkJob(".", "validate-workspace", "validate-workspace~architecture"),
		checkJob("/billing", "build", "build~go"),
	}
	results := map[string]*jobs.JobResult{}
	for _, job := range planned {
		results[job.Key()] = &jobs.JobResult{Status: "success"}
	}
	return SummaryInput{Planned: planned, Results: results, Checks: []string{"validate", "validate-workspace"}}
}

func warningsOf(rule string, perProject map[string]int) []Finding {
	var findings []Finding
	for project, count := range perProject {
		for i := 0; i < count; i++ {
			findings = append(findings, Finding{Project: project, Path: strings.TrimPrefix(project, "/") + "/putnami.features.json",
				Fragment: evidence.Fragment{Kind: evidence.FragmentKindFinding, Rule: rule, Severity: evidence.FindingWarning}})
		}
	}
	return findings
}

func specGroup(project string, counts features.SpecVerificationCounts) features.SpecVerificationGroup {
	return features.SpecVerificationGroup{Project: project, AutomaticEvaluation: true, Counts: counts}
}

// assertSummary checks the bounds every summary keeps: at most ten lines, no
// diagnostic code as text, and lines that contain each of want.
func assertSummary(t *testing.T, lines []string, want ...string) string {
	t.Helper()
	text := strings.Join(lines, "\n")
	if len(lines) == 0 || len(lines) > MaxSummaryLines {
		t.Fatalf("summary has %d lines, want 1 to %d:\n%s", len(lines), MaxSummaryLines, text)
	}
	if strings.Contains(text, "features.") || strings.Contains(text, "~") || strings.Contains(text, ":validate") {
		t.Fatalf("summary speaks in codes:\n%s", text)
	}
	for _, part := range want {
		if !strings.Contains(text, part) {
			t.Fatalf("summary lacks %q:\n%s", part, text)
		}
	}
	return text
}

func TestSummaryOfAPassingChange(t *testing.T) {
	spectest.Proves(t, "cli/diagnostics-results", "a-run-summarizes-its-checks", "the-text-output-summarizes-the-checks-of-a-run")
	in := summaryRun()
	in.Spec = &features.SpecVerificationRecord{Groups: []features.SpecVerificationGroup{
		specGroup("/billing", features.SpecVerificationCounts{SpecRequirements: 4, Verified: 4}),
		// A group the gate does not evaluate automatically counts nothing.
		{Project: "/ledger", Counts: features.SpecVerificationCounts{SpecRequirements: 9}},
	}}
	lines := SummaryLines(in)
	text := assertSummary(t, lines,
		"Checks of this change",
		"Passed: 3 checks; 4 of 4 spec requirements proved by a test. Nothing is missing and nothing needs a person. Next: nothing, for these checks.")
	if len(lines) != 2 || strings.Contains(text, "Detail") {
		t.Fatalf("a passing change says it in two lines, with its next step and no pointer to a detail:\n%s", text)
	}
}

func TestSummaryOfAChangeWithMissingEvidence(t *testing.T) {
	spectest.Proves(t, "cli/diagnostics-results", "a-run-summarizes-its-checks", "the-text-output-summarizes-the-checks-of-a-run")
	in := summaryRun()
	in.Warnings = append(warningsOf(features.WarningCodeMissingEvidence, map[string]int{"/billing": 400, "/ledger": 10, "/audit": 3}),
		warningsOf("docs-links", map[string]int{"": 2})...)
	in.Spec = &features.SpecVerificationRecord{Groups: []features.SpecVerificationGroup{
		specGroup("/billing", features.SpecVerificationCounts{SpecRequirements: 5, Verified: 2, Unobserved: 3}),
	}}
	assertSummary(t, SummaryLines(in),
		"Passed: 3 checks; 2 of 5 spec requirements proved by a test.",
		"Missing: 413 feature requirements without evidence, in /billing, /ledger and 1 more project. Next: prove each with a test or a source, or remove it.",
		"Missing: 3 spec requirements without a passing test in this run, in /billing. Next: run the tests that prove them, or add them.",
		"Also: 2 other warnings, in workspace.",
		"Detail: run the same command again with --verbose.")
}

func TestSummaryOfAChangeThatNeedsAPerson(t *testing.T) {
	spectest.Proves(t, "cli/diagnostics-results", "a-run-summarizes-its-checks", "the-text-output-summarizes-the-checks-of-a-run")
	in := summaryRun()
	in.Warnings = warningsOf(features.WarningCodeMissingHumanAuthority, map[string]int{"/ledger": 1})
	in.Spec = &features.SpecVerificationRecord{Groups: []features.SpecVerificationGroup{
		specGroup("/billing", features.SpecVerificationCounts{SpecRequirements: 3, Verified: 2, Contradicted: 1}),
	}}
	text := assertSummary(t, SummaryLines(in),
		"Needs a person: 2 requirements a test contradicts, or waiting for an approval, in /billing and /ledger. Next: ask the owner whether the spec or the code is right.",
		"Detail: run the same command again with --verbose.")
	if strings.Contains(text, "Missing:") {
		t.Fatalf("a contradicted requirement is not missing proof:\n%s", text)
	}
}

func TestSummaryOfAFailedCheckNamesItAndStaysShort(t *testing.T) {
	spectest.Proves(t, "cli/diagnostics-results", "a-run-summarizes-its-checks", "the-text-output-summarizes-the-checks-of-a-run")
	in := summaryRun()
	for i := 0; i < 6; i++ {
		job := checkJob(fmt.Sprintf("/p%d", i), "validate", "validate~specs")
		in.Planned = append(in.Planned, job)
		in.Results[job.Key()] = &jobs.JobResult{Status: "failed"}
	}
	in.Results["/billing:"+SpecVerdictTask] = &jobs.JobResult{Status: "failed"}
	in.Results["/ledger:"+EvidenceVerdictTask] = &jobs.JobResult{Status: "failed"}
	in.Results["/ledger:"+"unrelated~task"] = &jobs.JobResult{Status: "failed"}
	in.Warnings = append(append(warningsOf(features.WarningCodeMissingEvidence, map[string]int{"/a": 1, "/b": 1, "/c": 1}),
		warningsOf(features.WarningCodeContradictedEvidence, map[string]int{"/a": 1})...),
		warningsOf(features.WarningCodeSpecScenarioMismatch, map[string]int{"/b": 1})...)
	in.Spec = &features.SpecVerificationRecord{Groups: []features.SpecVerificationGroup{
		specGroup("/billing", features.SpecVerificationCounts{SpecRequirements: 3, Verified: 1, Missing: 1, Contradicted: 1}),
	}}
	lines := SummaryLines(in)
	assertSummary(t, lines,
		"Failed: 8 checks (",
		" and 5 more). Next: fix what each failure above says, then run again.",
		"specs of /p0",
		"Missing: 3 feature requirements", "Missing: 1 spec requirement without", "Needs a person: 2 requirements", "Also: 1 other warning, in /b.")
	sanctioned := summaryRun()
	sanctioned.Results["/billing:"+SpecVerdictTask] = &jobs.JobResult{Status: "failed"}
	sanctioned.Results["/ledger:"+EvidenceVerdictTask] = &jobs.JobResult{Status: "failed"}
	assertSummary(t, SummaryLines(sanctioned), "Failed: 2 checks (the specs of /billing, the evidence of /ledger).")
	in.Detailed = true
	if detailed := SummaryLines(in); len(detailed) != len(lines)-1 || strings.Contains(strings.Join(detailed, "\n"), "Detail:") {
		t.Fatalf("a run that prints the detail does not point to it:\n%s", strings.Join(detailed, "\n"))
	}
}

func TestSummaryOfARunWithoutChecksIsEmpty(t *testing.T) {
	in := SummaryInput{
		Planned: []*jobs.ScheduledJob{checkJob("/billing", "build", "build~go")},
		Results: map[string]*jobs.JobResult{},
		Checks:  []string{"validate"},
		Spec:    &features.SpecVerificationRecord{},
	}
	if lines := SummaryLines(in); lines != nil {
		t.Fatalf("lines = %q, want none for a run with no check", lines)
	}
}

// printed runs the printer of a run of one passing validate task with the
// output flags of printer, warnings from the evidence verdict and the gate's
// record, and returns what it printed.
func printed(t *testing.T, printer SummaryPrinter, warnings []Finding, record *features.SpecVerificationRecord) string {
	t.Helper()
	job := checkJob("/billing", "validate", "validate~specs")
	var out strings.Builder
	printer.Planned, printer.Checks, printer.Out = []*jobs.ScheduledJob{job}, []string{"validate"}, &out
	printer.Spec = func() *features.SpecVerificationRecord { return record }
	evidenceRan := false
	printer.After(func(map[string]*jobs.JobResult) {
		evidenceRan = true
		printer.Observe(warnings)
	})(map[string]*jobs.JobResult{job.Key(): {Status: "success"}})
	if !evidenceRan {
		t.Fatal("the summary did not run the evidence verdict first")
	}
	// The summary waits for the renderer: After prints nothing, Print does,
	// once.
	if out.Len() != 0 {
		t.Fatalf("the summary printed inside the session, where a live terminal erases it:\n%s", out.String())
	}
	printer.Print()
	printed := out.String()
	printer.Print()
	if out.String() != printed {
		t.Fatal("Print wrote the summary twice")
	}
	return printed
}

func missingEvidence(count int) []Finding {
	return warningsOf(features.WarningCodeMissingEvidence, map[string]int{"/billing": count})
}

func TestATextRunSummarizesItsChecksAndKeepsTheDetailBehindVerbose(t *testing.T) {
	spectest.Proves(t, "cli/diagnostics-results", "a-run-summarizes-its-checks", "the-text-output-summarizes-the-checks-of-a-run")
	t.Setenv("K_SERVICE", "")

	text := printed(t, SummaryPrinter{}, missingEvidence(35), nil)
	want := "\n  Checks of this change\n" +
		"    Passed: 1 check.\n" +
		"    Missing: 35 feature requirements without evidence, in /billing. Next: prove each with a test or a source, or remove it.\n" +
		"    Detail: run the same command again with --verbose.\n\n"
	if text != want {
		t.Fatalf("summary =\n%s\nwant\n%s", text, want)
	}
	if ChecksDetail("", false) != io.Discard || ChecksDetail("text", false) != io.Discard {
		t.Fatal("a text run prints the detail lines; want them behind --verbose")
	}
	if ChecksDetail("", true) != os.Stderr {
		t.Fatal("--verbose must print the detail lines")
	}
	if verbose := printed(t, SummaryPrinter{Verbose: true}, missingEvidence(35), nil); !strings.Contains(verbose, "Missing: 35") || strings.Contains(verbose, "Detail:") {
		t.Fatalf("verbose summary =\n%s", verbose)
	}
	passing := &features.SpecVerificationRecord{Groups: []features.SpecVerificationGroup{
		specGroup("/billing", features.SpecVerificationCounts{SpecRequirements: 2, Verified: 2})}}
	if quiet := printed(t, SummaryPrinter{Quiet: true}, nil, passing); quiet != "" {
		t.Fatalf("quiet passing run printed\n%s", quiet)
	}
	if quiet := printed(t, SummaryPrinter{Quiet: true}, missingEvidence(1), nil); !strings.Contains(quiet, "Missing: 1 feature requirement without") {
		t.Fatalf("quiet run hid what is missing:\n%s", quiet)
	}
}

func TestAMachineRunKeepsItsCheckOutput(t *testing.T) {
	spectest.Proves(t, "cli/diagnostics-results", "a-run-summarizes-its-checks", "the-text-output-summarizes-the-checks-of-a-run")
	t.Setenv("K_SERVICE", "")
	for _, output := range []string{"json", "jsonl", "cloud-logging"} {
		if ChecksDetail(output, false) != os.Stderr {
			t.Fatalf("--output=%s: the detail lines moved", output)
		}
		if got := printed(t, SummaryPrinter{Output: output}, missingEvidence(3), nil); got != "" {
			t.Fatalf("--output=%s printed a summary:\n%s", output, got)
		}
	}
	t.Setenv("K_SERVICE", "service")
	if ChecksDetail("", false) != os.Stderr || printed(t, SummaryPrinter{}, missingEvidence(3), nil) != "" {
		t.Fatal("a hosted service's cloud-logging output changed")
	}
}

func TestSummaryOfACutShortRunIsNeverClean(t *testing.T) {
	spectest.Proves(t, "cli/diagnostics-results", "a-run-summarizes-its-checks", "the-text-output-summarizes-the-checks-of-a-run")
	in := summaryRun()
	canceled := checkJob("/ledger", "validate-workspace", "validate-workspace~feature-coverage")
	in.Planned = append(in.Planned, canceled)
	in.Results[canceled.Key()] = &jobs.JobResult{Status: "canceled"}
	text := assertSummary(t, SummaryLines(in), "Not run: 1 check, stopped by a failure. Next: fix it, then run again.")
	if strings.Contains(text, "Nothing is missing") {
		t.Fatalf("a canceled check was called clean:\n%s", text)
	}
	// A failed build drops the spec gate: the run is not judged clean either.
	failed := summaryRun()
	failed.Results[failed.Planned[3].Key()] = &jobs.JobResult{Status: "failed"}
	text = assertSummary(t, SummaryLines(failed), "Not judged: the run failed, so its proof is not counted.")
	if strings.Contains(text, "Nothing is missing") {
		t.Fatalf("a failed run was called clean:\n%s", text)
	}
}
