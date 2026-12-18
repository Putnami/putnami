package specreport

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/evidence"
	features "go.putnami.dev/protocol/features"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/jsonl"
)

// captureEvents runs fn with os.Stdout redirected and returns the JSONL
// events it emitted. The reader drains concurrently so a chatty merge cannot
// deadlock on the pipe buffer.
func captureEvents(t *testing.T, fn func(emit *jsonl.Emitter)) []map[string]any {
	t.Helper()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	drained := make(chan []byte, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		drained <- buf.Bytes()
	}()

	original := os.Stdout
	os.Stdout = w
	fn(jsonl.New())
	os.Stdout = original
	_ = w.Close()
	raw := <-drained
	_ = r.Close()

	var events []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("unparseable event %q: %v", line, err)
		}
		events = append(events, event)
	}
	return events
}

func eventsMention(events []map[string]any, substring string) bool {
	for _, event := range events {
		if strings.Contains(fmt.Sprint(event), substring) {
			return true
		}
	}
	return false
}

func writeSpecFragment(t *testing.T, directory string, fragment spectest.Fragment) {
	t.Helper()
	encoded, err := json.Marshal(fragment)
	if err != nil {
		t.Fatal(err)
	}
	name := strings.ReplaceAll(fragment.Check+"-"+fragment.Status+"-"+filepath.Base(fragment.File), "/", "_")
	if err := os.WriteFile(filepath.Join(directory, name+".json"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
}

func specProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "logger_test.go"), []byte("package x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// TestProjectReportResolvesProvenanceAndFailsClosed pins the merge's trust
// rules: provenance becomes project-relative, a declaration outside the
// project is set aside as foreign, several observations of one check reduce
// to a single wire observation with the failure winning (the wire admits one
// observation per check, and an active contradiction must reach core), and
// an observation the wire refuses is dropped alone with a warning.
func TestProjectReportResolvesProvenanceAndFailsClosed(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "one-proof-file-per-project", "the-merge-sets-foreign-declarations-aside-and-lets-a-failure-win")
	root := specProject(t)
	inside := filepath.Join(root, "logger_test.go")
	fragments := []spectest.Fragment{
		{Feature: "go/structured-logging", Requirement: "lifecycle", Check: "flush", Status: "passed", File: inside, Symbol: "TestFlush"},
		{Feature: "go/structured-logging", Requirement: "lifecycle", Check: "flush", Status: "passed", File: inside, Symbol: "TestFlush"},
		{Feature: "go/structured-logging", Requirement: "lifecycle", Check: "flush", Status: "failed", File: inside, Symbol: "TestFlushTwin"},
		{Feature: "go/structured-logging", Requirement: "lifecycle", Check: "close", Status: "passed", File: "/somewhere/else_test.go", Symbol: "TestElse"},
		{Feature: "Not A Feature", Requirement: "lifecycle", Check: "broken", Status: "passed", File: inside, Symbol: "TestBroken"},
	}
	report, foreign, warnings := ProjectReport(fragments, root)
	if report == nil {
		t.Fatal("no report was built")
	}
	if len(report.Observations) != 1 {
		t.Fatalf("observations = %+v, want the single reduced flush observation", report.Observations)
	}
	observation := report.Observations[0]
	if observation.Check != "flush" || observation.Status != features.ObservationFailed ||
		observation.Provenance.Path != "logger_test.go" || observation.Provenance.Symbol != "TestFlushTwin" {
		t.Fatalf("observation = %+v, want the failing verdict to win the reduction", observation)
	}
	if len(foreign) != 1 || foreign[0].Check != "close" {
		t.Fatalf("foreign = %+v", foreign)
	}
	if len(warnings) != 2 {
		t.Fatalf("warnings = %v, want the conflict notice and the wire refusal", warnings)
	}
	if !strings.Contains(warnings[0], "conflicting verdicts") || !strings.Contains(warnings[1], "broken") {
		t.Fatalf("warnings = %v", warnings)
	}

	if empty, _, _ := ProjectReport(nil, root); empty != nil {
		t.Fatal("zero fragments produced a report")
	}
}

// TestProjectReportMapsMeasurementFragments pins the threshold half of the
// merge: a measurement fragment becomes a measured observation —
// aggregate, window, environment, no verdict — validated by the same strict
// wire; a fragment carrying both a verdict and a measurement keeps only its
// verdict, loudly, so a recorded failure can never be dropped by the measured
// reduction and a self-declared threshold result never reaches core as a
// measurement.
func TestProjectReportMapsMeasurementFragments(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "one-proof-file-per-project", "a-fragment-with-a-verdict-and-a-measurement-keeps-only-its-verdict")
	root := specProject(t)
	inside := filepath.Join(root, "logger_test.go")
	measurement := &spectest.FragmentMeasurement{Name: "logger.flush.duration", Aggregation: "p95", Value: 12.5, Unit: "ms"}
	window := &spectest.FragmentWindow{Start: "2026-08-18T10:00:00Z", End: "2026-08-18T10:00:01Z"}
	fragments := []spectest.Fragment{
		{Feature: "go/structured-logging", Requirement: "flush-latency", Check: "flush-benchmark",
			Measurement: measurement, Window: window, File: inside, Symbol: "BenchmarkFlush"},
		{Feature: "go/structured-logging", Requirement: "delivery-slo", Check: "self-certified",
			Status: "passed", Measurement: measurement, Window: window, File: inside, Symbol: "TestForged"},
	}
	report, foreign, warnings := ProjectReport(fragments, root)
	if len(foreign) != 0 {
		t.Fatalf("foreign = %+v", foreign)
	}
	if report == nil || len(report.Observations) != 2 {
		t.Fatalf("report = %+v, want the honest measurement and the stripped verdict", report)
	}
	observation := report.Observations[0]
	if observation.Status != "" || observation.Measurement == nil ||
		observation.Measurement.Value != 12.5 || string(observation.Measurement.Aggregation) != "p95" ||
		observation.Window == nil || observation.Window.Start != "2026-08-18T10:00:00Z" {
		t.Fatalf("observation = %+v", observation)
	}
	stripped := report.Observations[1]
	if stripped.Check != "self-certified" || stripped.Status != features.ObservationPassed ||
		stripped.Measurement != nil || stripped.Window != nil || stripped.Environment != "" {
		t.Fatalf("stripped observation = %+v, want the bare verdict with every measured field dropped", stripped)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "both a verdict and a measurement") {
		t.Fatalf("warnings = %v, want the defective-fragment notice", warnings)
	}
}

// TestReduceMeasuredObservations pins the criterion-blind reduction: one
// measurement per check survives — the freshest observed window first, then
// provenance order — with a warning when the aggregates diverge (the merge
// cannot know which value the authored target would judge worse) and none
// when they agree.
func TestReduceMeasuredObservations(t *testing.T) {
	root := specProject(t)
	inside := filepath.Join(root, "logger_test.go")
	fragment := func(symbol string, value float64) spectest.Fragment {
		return spectest.Fragment{
			Feature: "go/structured-logging", Requirement: "flush-latency", Check: "flush-benchmark",
			Measurement: &spectest.FragmentMeasurement{Name: "logger.flush.duration", Aggregation: "p95", Value: value, Unit: "ms"},
			Window:      &spectest.FragmentWindow{Start: "2026-08-18T10:00:00Z", End: "2026-08-18T10:00:01Z"},
			File:        inside, Symbol: symbol,
		}
	}

	report, _, warnings := ProjectReport([]spectest.Fragment{fragment("BenchmarkB", 20), fragment("BenchmarkA", 10)}, root)
	if report == nil || len(report.Observations) != 1 || report.Observations[0].Provenance.Symbol != "BenchmarkA" ||
		report.Observations[0].Measurement.Value != 10 {
		t.Fatalf("report = %+v, want the first provenance in order", report)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "diverging aggregates") {
		t.Fatalf("warnings = %v, want the divergence notice", warnings)
	}

	report, _, warnings = ProjectReport([]spectest.Fragment{fragment("BenchmarkB", 10), fragment("BenchmarkA", 10)}, root)
	if report == nil || len(report.Observations) != 1 || len(warnings) != 0 {
		t.Fatalf("agreeing measurements drew report %+v warnings %v", report, warnings)
	}

	// Between agreeing measurements the freshest observed window wins even
	// against provenance order: keeping the older window where a fresher
	// observation exists could only fail rolling freshness spuriously.
	stale := fragment("BenchmarkA", 10)
	stale.Window = &spectest.FragmentWindow{Start: "2026-08-18T09:00:00Z", End: "2026-08-18T09:00:01Z"}
	report, _, warnings = ProjectReport([]spectest.Fragment{stale, fragment("BenchmarkB", 10)}, root)
	if report == nil || len(report.Observations) != 1 ||
		report.Observations[0].Provenance.Symbol != "BenchmarkB" ||
		report.Observations[0].Window.End != "2026-08-18T10:00:01Z" {
		t.Fatalf("report = %+v, want the freshest window to survive", report)
	}
	if len(warnings) != 0 {
		t.Fatalf("agreeing values over different windows drew warnings %v", warnings)
	}

	// A group mixing a verdict and a measurement is a producer defect: the
	// verdict side wins (a failure must reach core) and the mix is surfaced.
	mixed := []spectest.Fragment{
		fragment("BenchmarkA", 10),
		{Feature: "go/structured-logging", Requirement: "flush-latency", Check: "flush-benchmark",
			Status: "failed", File: inside, Symbol: "TestFlush"},
	}
	report, _, warnings = ProjectReport(mixed, root)
	if report == nil || len(report.Observations) != 1 || report.Observations[0].Status != features.ObservationFailed {
		t.Fatalf("report = %+v, want the failed verdict to win the mixed group", report)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "mixes acceptance verdicts and measurements") {
		t.Fatalf("warnings = %v", warnings)
	}

	// When the verdict side of a mixed group also disagrees with itself, the
	// mix must not swallow the conflict: one warning names both defects.
	conflicted := []spectest.Fragment{
		fragment("BenchmarkA", 10),
		{Feature: "go/structured-logging", Requirement: "flush-latency", Check: "flush-benchmark",
			Status: "failed", File: inside, Symbol: "TestFlush"},
		{Feature: "go/structured-logging", Requirement: "flush-latency", Check: "flush-benchmark",
			Status: "passed", File: inside, Symbol: "TestFlushTwin"},
	}
	report, _, warnings = ProjectReport(conflicted, root)
	if report == nil || len(report.Observations) != 1 || report.Observations[0].Status != features.ObservationFailed {
		t.Fatalf("report = %+v, want the failure to win the conflicted mixed group", report)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "has conflicting verdicts") ||
		!strings.Contains(warnings[0], "mixes acceptance verdicts and measurements") {
		t.Fatalf("warnings = %v, want the combined mix-and-conflict notice", warnings)
	}
}

// TestProjectReportCanonicalizesFilesystemAliases pins the physical
// containment rule (ported with the logic from go/extension): a symlinked
// project root still owns its real files — macOS
// exposes temp directories through both /var and /private/var — while a
// symlink inside the project that escapes outside it fails closed as
// foreign.
func TestProjectReportCanonicalizesFilesystemAliases(t *testing.T) {
	realRoot := t.TempDir()
	inside := filepath.Join(realRoot, "inside_test.go")
	if err := os.WriteFile(inside, []byte("package x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	aliasRoot := filepath.Join(t.TempDir(), "project")
	if err := os.Symlink(realRoot, aliasRoot); err != nil {
		t.Skipf("filesystem symlinks are unavailable: %v", err)
	}

	outsideRoot := t.TempDir()
	outside := filepath.Join(outsideRoot, "outside_test.go")
	if err := os.WriteFile(outside, []byte("package outside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	escape := filepath.Join(realRoot, "escape_test.go")
	if err := os.Symlink(outside, escape); err != nil {
		t.Skipf("file symlinks are unavailable: %v", err)
	}

	fragments := []spectest.Fragment{
		{Feature: "go/structured-logging", Requirement: "lifecycle", Check: "alias", Status: "passed", File: inside, Symbol: "TestAlias"},
		{Feature: "go/structured-logging", Requirement: "lifecycle", Check: "escape", Status: "passed", File: escape, Symbol: "TestEscape"},
	}
	report, foreign, warnings := ProjectReport(fragments, aliasRoot)
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v", warnings)
	}
	if report == nil || len(report.Observations) != 1 || report.Observations[0].Provenance.Path != "inside_test.go" {
		t.Fatalf("report = %+v, want the physically contained declaration", report)
	}
	if len(foreign) != 1 || foreign[0].Check != "escape" {
		t.Fatalf("foreign = %+v, want the symlink escape rejected", foreign)
	}

	// OwnedBy applies the identical rule for batch attribution.
	if !OwnedBy(fragments[0], aliasRoot) {
		t.Error("an alias-rooted owned fragment was reported foreign")
	}
	if OwnedBy(fragments[1], aliasRoot) {
		t.Error("a symlink escape was claimed")
	}
}

// TestProjectReportReducesAgreeingObservationsSilently pins the common
// legitimate shape — several tests proving one check with the same verdict:
// one observation survives, its provenance is the first in (path, symbol)
// order, no warning is drawn, and a skip never erases a real pass.
func TestProjectReportReducesAgreeingObservationsSilently(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "one-proof-file-per-project", "agreeing-observations-reduce-silently-and-a-skip-never-erases-a-pass")
	root := specProject(t)
	inside := filepath.Join(root, "logger_test.go")
	fragments := []spectest.Fragment{
		{Feature: "go/structured-logging", Requirement: "lifecycle", Check: "flush", Status: "passed", File: inside, Symbol: "TestFlushB"},
		{Feature: "go/structured-logging", Requirement: "lifecycle", Check: "flush", Status: "passed", File: inside, Symbol: "TestFlushA"},
		{Feature: "go/structured-logging", Requirement: "lifecycle", Check: "flush", Status: "skipped", File: inside, Symbol: "TestFlushSkipped"},
	}
	report, _, warnings := ProjectReport(fragments, root)
	if report == nil || len(report.Observations) != 1 {
		t.Fatalf("report = %+v", report)
	}
	observation := report.Observations[0]
	if observation.Status != features.ObservationPassed || observation.Provenance.Symbol != "TestFlushA" {
		t.Fatalf("observation = %+v, want the pass with the first provenance in order", observation)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v, want none for agreeing observations", warnings)
	}
}

// TestProjectReportKeepsAnUnsupportedHostCheckMissing pins the producer side
// of a check only other hosts run: the stand-in's hosts reach the report, any
// other observation of the same check beats it, and the evaluator keeps the
// check missing with its own reason.
func TestProjectReportKeepsAnUnsupportedHostCheckMissing(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "unsupported-host-checks", "an-unsupported-host-check-is-missing-and-any-other-observation-beats-it")
	root := specProject(t)
	inside := filepath.Join(root, "logger_test.go")
	elsewhere := spectest.Fragment{
		Feature: "go/job-control", Requirement: "terminal", Check: "reads-get-eio", Status: "unsupported-host",
		Hosts: []string{"linux/amd64", "linux/arm64"}, File: inside, Symbol: "TestReadsGetEIO",
	}
	report, _, warnings := ProjectReport([]spectest.Fragment{elsewhere}, root)
	if report == nil || len(report.Observations) != 1 || len(warnings) != 0 {
		t.Fatalf("report = %+v, warnings = %v", report, warnings)
	}
	observation := report.Observations[0]
	if observation.Status != features.ObservationUnsupportedHost || len(observation.Hosts) != 2 {
		t.Fatalf("observation = %+v, want unsupported-host with its two hosts", observation)
	}
	requirement := features.Requirement{
		ID: "terminal", Stage: features.MaturityCoded, EvidenceKinds: []features.EvidenceKind{features.EvidenceKindAttestation},
		Verification: &features.VerificationCriterion{Kind: features.VerificationKindAcceptance, Checks: []string{"reads-get-eio"}},
	}
	evaluation := evidence.EvaluateRequirement("go/job-control", requirement, report.Observations, time.Time{})
	if evaluation.State != features.RequirementMissing || evaluation.Checks[0].Reason != features.ReasonCheckUnsupportedHost {
		t.Fatalf("evaluation = %+v, want the check missing as unsupported-host", evaluation)
	}

	// A measured miss of the same check is never erased by the stand-in.
	measured := elsewhere
	measured.Status, measured.Hosts, measured.Symbol = "", nil, "BenchmarkReadsGetEIO"
	measured.Measurement = &spectest.FragmentMeasurement{Name: "read.duration", Aggregation: "p95", Value: 500, Unit: "ms"}
	measured.Window = &spectest.FragmentWindow{Start: "2026-12-03T10:00:00Z", End: "2026-12-03T10:00:01Z"}
	report, _, warnings = ProjectReport([]spectest.Fragment{elsewhere, measured}, root)
	if report == nil || len(report.Observations) != 1 || len(warnings) != 0 {
		t.Fatalf("measured: report = %+v, warnings = %v", report, warnings)
	}
	if got := report.Observations[0]; got.Measurement == nil || got.Status != "" {
		t.Fatalf("measured: observation = %+v, want the measurement to beat the unsupported host", got)
	}

	for _, status := range []string{"skipped", "passed", "failed"} {
		other := elsewhere
		other.Status, other.Hosts, other.Symbol = status, nil, "TestReadsGetEIOHere"
		report, _, _ := ProjectReport([]spectest.Fragment{elsewhere, other}, root)
		if report == nil || len(report.Observations) != 1 {
			t.Fatalf("%s: report = %+v", status, report)
		}
		if got := report.Observations[0]; string(got.Status) != status || got.Hosts != nil {
			t.Fatalf("%s: observation = %+v, want the %s to beat the unsupported host", status, got, status)
		}
	}
}

func TestMergeSoloWritesTheReservedArtifact(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "one-proof-file-per-project", "the-merge-writes-strictly-readable-proofs-or-an-empty-file")
	root := specProject(t)
	fragmentsDir := t.TempDir()
	outDir := t.TempDir()
	writeSpecFragment(t, fragmentsDir, spectest.Fragment{
		Feature: "go/structured-logging", Requirement: "lifecycle", Check: "flush-visits-every-sink",
		Status: "passed", File: filepath.Join(root, "logger_test.go"), Symbol: "TestFlush",
	})
	writeSpecFragment(t, fragmentsDir, spectest.Fragment{
		Feature: "go/structured-logging", Requirement: "lifecycle", Check: "outside",
		Status: "passed", File: "/elsewhere/other_test.go", Symbol: "TestOther",
	})
	if err := os.WriteFile(filepath.Join(fragmentsDir, "junk.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}

	events := captureEvents(t, func(emit *jsonl.Emitter) {
		MergeSolo(emit, fragmentsDir, root, outDir)
	})

	proofs := readProofs(t, filepath.Join(outDir, ProofsFilename))
	if len(proofs) != 1 || proofs[0].Check != "flush-visits-every-sink" || proofs[0].Provenance.Path != "logger_test.go" {
		t.Fatalf("proofs = %+v", proofs)
	}
	if !eventsMention(events, evidence.FragmentArtifactID) {
		t.Fatalf("no artifact event on the wire: %v", events)
	}
	if !eventsMention(events, "outside the reporting project") || !eventsMention(events, "junk.json") {
		t.Fatalf("dropped inputs were not surfaced: %v", events)
	}
}

func TestObservingTestsKeepsEveryObservingTestOfTheProject(t *testing.T) {
	root := specProject(t)
	nested := filepath.Join(root, "internal", "x")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "x_test.go"), []byte("package x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fragmentsDir := t.TempDir()
	// Two tests observe one check, so the report keeps one of them; a test
	// that observes two checks is listed once; a declaration outside the
	// project is not listed.
	for _, fragment := range []spectest.Fragment{
		{Check: "flush", Status: "passed", File: filepath.Join(root, "logger_test.go"), Symbol: "TestFlush"},
		{Check: "flush", Status: "passed", File: filepath.Join(nested, "x_test.go"), Symbol: "TestNested"},
		{Check: "close", Status: "passed", File: filepath.Join(root, "logger_test.go"), Symbol: "TestFlush"},
		{Check: "outside", Status: "passed", File: "/elsewhere/other_test.go", Symbol: "TestOther"},
	} {
		fragment.Feature, fragment.Requirement = "go/structured-logging", "lifecycle"
		writeSpecFragment(t, fragmentsDir, fragment)
	}

	var observing []features.ObservationProvenance
	captureEvents(t, func(emit *jsonl.Emitter) {
		observing = MergeSoloObserving(emit, fragmentsDir, root, t.TempDir())
	})
	want := []features.ObservationProvenance{
		{Path: "internal/x/x_test.go", Symbol: "TestNested"},
		{Path: "logger_test.go", Symbol: "TestFlush"},
	}
	if fmt.Sprint(observing) != fmt.Sprint(want) {
		t.Fatalf("observing = %+v, want %+v", observing, want)
	}
	if got := ObservingTests(nil, root); got != nil {
		t.Errorf("no fragment: observing = %+v, want none", got)
	}
}

func TestMergeSoloWritesAnEmptyFileWithoutObservations(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "one-proof-file-per-project", "the-merge-writes-strictly-readable-proofs-or-an-empty-file")
	outDir := t.TempDir()
	events := captureEvents(t, func(emit *jsonl.Emitter) {
		MergeSolo(emit, t.TempDir(), specProject(t), outDir)
	})
	if proofs := readProofs(t, filepath.Join(outDir, ProofsFilename)); len(proofs) != 0 {
		t.Fatalf("an observation-free run stated proofs: %+v", proofs)
	}
	if !eventsMention(events, evidence.FragmentArtifactID) {
		t.Fatalf("the empty file was not announced: %v", events)
	}
}

func TestEmitNoProofsReplacesAnEarlierRunsProofsWithAnEmptyFile(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "one-proof-file-per-project", "the-merge-writes-strictly-readable-proofs-or-an-empty-file")
	outDir := t.TempDir()
	earlier := filepath.Join(outDir, ProofsFilename)
	if err := os.WriteFile(earlier, []byte(`{"protocolVersion":1,"kind":"proof"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	events := captureEvents(t, func(emit *jsonl.Emitter) {
		EmitNoProofs(emit, outDir)
	})
	if proofs := readProofs(t, earlier); len(proofs) != 0 {
		t.Fatalf("proofs = %+v, want none", proofs)
	}
	if !eventsMention(events, evidence.FragmentArtifactID) {
		t.Fatalf("the empty file was not announced: %v", events)
	}
}

func TestEmitProofsThatCannotRemoveTheEarlierFileFails(t *testing.T) {
	outDir := t.TempDir()
	// A non-empty directory at the file's name cannot be removed.
	blocked := filepath.Join(outDir, ProofsFilename)
	if err := os.MkdirAll(filepath.Join(blocked, "child"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := EmitProofs(nil, nil, outDir); err == nil {
		t.Fatal("EmitProofs wrote over a directory")
	}
}

func TestEmitProofsThatCannotWriteLeavesNoFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes in a read-only directory")
	}
	outDir := t.TempDir()
	if err := os.Chmod(outDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(outDir, 0o755) })
	if _, err := EmitProofs(nil, nil, outDir); err == nil {
		t.Fatal("EmitProofs wrote in a read-only directory")
	}
	if _, err := os.Stat(filepath.Join(outDir, ProofsFilename)); !os.IsNotExist(err) {
		t.Fatalf("a failed write left a proofs file: %v", err)
	}
}

func TestEmitProofsWritesEmptyForNilAndAnnouncesWrites(t *testing.T) {
	empty := t.TempDir()
	if path, err := EmitProofs(nil, nil, empty); err != nil || path != filepath.Join(empty, ProofsFilename) {
		t.Fatalf("EmitProofs(nil report) = (%q, %v)", path, err)
	}
	if proofs := readProofs(t, filepath.Join(empty, ProofsFilename)); len(proofs) != 0 {
		t.Fatalf("a nil report stated proofs: %+v", proofs)
	}

	outDir := t.TempDir()
	report := &features.VerificationReport{
		ProtocolVersion: features.VerificationReportProtocolVersion,
		Observations: []features.VerificationObservation{{
			Feature: "go/alpha", Requirement: "holds", Check: "alpha-check",
			Status:     features.ObservationPassed,
			Provenance: features.ObservationProvenance{Path: "alpha_test.go", Symbol: "TestAlpha"},
		}},
	}
	// A nil emitter must write without announcing: the batch adapters return
	// artifacts through their wire struct instead of the event stream.
	path, err := EmitProofs(nil, report, outDir)
	if err != nil || path != filepath.Join(outDir, ProofsFilename) {
		t.Fatalf("EmitProofs = (%q, %v)", path, err)
	}
	if proofs := readProofs(t, path); len(proofs) != 1 || !reflect.DeepEqual(proofs[0], report.Observations[0]) {
		t.Fatalf("proofs = %+v, want %+v", proofs, report.Observations)
	}
}

// readProofs reads the observations of the proofs in an evidence fragment
// file through ReadProofs.
func readProofs(t *testing.T, path string) []features.VerificationObservation {
	t.Helper()
	observations, err := ReadProofs(path)
	if err != nil {
		t.Fatalf("the proofs file does not read: %v", err)
	}
	return observations
}

func TestReadProofsRefusesAFindingAndAMalformedFile(t *testing.T) {
	dir := t.TempDir()
	finding, err := evidence.EncodeFragments([]evidence.Fragment{{
		ProtocolVersion: evidence.FragmentProtocolVersion, Kind: evidence.FragmentKindFinding, Source: evidence.FragmentSource{Format: "golangci-lint"},
		Subject: evidence.FragmentSubject{Path: "x.go"}, Rule: "unused", Severity: "error", Message: "unused",
	}})
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"finding.jsonl": finding, "malformed.jsonl": []byte("{\n")} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if observations, err := ReadProofs(path); err == nil {
			t.Errorf("%s: ReadProofs = %+v, want an error", name, observations)
		}
	}
	if _, err := ReadProofs(filepath.Join(dir, "absent.jsonl")); err == nil {
		t.Error("an absent file read")
	}
}

func TestOwnedBy(t *testing.T) {
	workspace := t.TempDir()
	root := filepath.Join(workspace, "alpha")
	owned := filepath.Join(root, "x_test.go")
	stranger := filepath.Join(workspace, "gamma", "x_test.go")
	for _, path := range []string{owned, stranger} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if !OwnedBy(spectest.Fragment{File: owned}, root) {
		t.Error("an owned fragment was reported foreign")
	}
	if OwnedBy(spectest.Fragment{File: stranger}, root) {
		t.Error("a foreign fragment was claimed")
	}
	if OwnedBy(spectest.Fragment{File: workspace}, root) {
		t.Error("the parent directory was claimed")
	}
	// A declaration that does not physically exist cannot be canonicalized and
	// is never owned: attribution refuses to guess.
	if OwnedBy(spectest.Fragment{File: filepath.Join(root, "ghost_test.go")}, root) {
		t.Error("a nonexistent declaration was claimed")
	}
}

func TestProofsStateEachObservationOfTheReport(t *testing.T) {
	report := &features.VerificationReport{ProtocolVersion: features.VerificationReportProtocolVersion,
		Observations: []features.VerificationObservation{
			{Feature: "billing/invoicing", Requirement: "issue", Check: "issue-check", Status: features.ObservationPassed,
				Provenance: features.ObservationProvenance{Path: "invoice_test.go", Symbol: "TestIssue"}},
			{Feature: "billing/invoicing", Requirement: "issue", Check: "void-check", Status: features.ObservationFailed,
				Provenance: features.ObservationProvenance{Path: "void_test.go", Symbol: "TestVoid"}},
		}}
	source := evidence.FragmentSource{Format: proofFormat, Tool: "go test"}
	proofs := Proofs(report, source)
	data, err := evidence.EncodeFragments(proofs)
	if err != nil {
		t.Fatalf("the proofs do not encode: %v", err)
	}
	read, diags := evidence.ParseFragments(data)
	if diags != nil || len(read) != 2 {
		t.Fatalf("read = %+v, %v", read, diags)
	}
	for index, proof := range read {
		if proof.Kind != evidence.FragmentKindProof || proof.Source != source ||
			!reflect.DeepEqual(proof.Observation(), report.Observations[index]) {
			t.Fatalf("proofs[%d] = %+v, want observation %+v", index, proof, report.Observations[index])
		}
	}
	if Proofs(nil, source) != nil {
		t.Fatal("a nil report states proofs")
	}
}
