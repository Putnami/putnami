package features

import (
	"slices"
	"testing"
	"time"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
)

func unsupportedHostObservation(requirement, check string, hosts ...string) VerificationObservation {
	observation := statusObservation(requirement, check, ObservationUnsupportedHost)
	observation.Hosts = hosts
	return observation
}

// TestAnUnsupportedHostObservationNamesItsHosts pins the pairing of the status
// with its hosts: the status always names them, no other status does, and each
// is one GOOS or GOOS/GOARCH token, named once.
func TestAnUnsupportedHostObservationNamesItsHosts(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "unsupported-host-checks", "an-unsupported-host-observation-names-its-hosts")
	valid := unsupportedHostObservation("lifecycle", "flush-visits-every-sink", "linux/amd64", "linux/arm64", "darwin")
	if findings := ValidateVerificationReport(&VerificationReport{ProtocolVersion: 1, Observations: []VerificationObservation{valid}}); diag.HasErrors(findings) {
		t.Fatalf("valid unsupported-host observation rejected: %v", findings)
	}
	tooMany := []string{"aix", "android", "darwin", "dragonfly", "freebsd", "illumos", "ios", "js", "linux", "netbsd", "openbsd", "plan9", "solaris", "wasip1", "windows", "zos", "hurd"}
	if len(tooMany) <= observationHostsMax {
		t.Fatalf("the oversized host list holds only %d hosts", len(tooMany))
	}
	for _, test := range []struct {
		name   string
		mutate func(*VerificationObservation)
		field  string
	}{
		{name: "no hosts", mutate: func(o *VerificationObservation) { o.Hosts = nil }, field: "observations[0].hosts"},
		{name: "empty hosts", mutate: func(o *VerificationObservation) { o.Hosts = []string{} }, field: "observations[0].hosts"},
		{name: "too many hosts", mutate: func(o *VerificationObservation) { o.Hosts = tooMany }, field: "observations[0].hosts"},
		{name: "not a host token", mutate: func(o *VerificationObservation) { o.Hosts = []string{"Linux"} }, field: "observations[0].hosts[0]"},
		{name: "three segments", mutate: func(o *VerificationObservation) { o.Hosts = []string{"linux/amd64/v3"} }, field: "observations[0].hosts[0]"},
		{name: "a host named twice", mutate: func(o *VerificationObservation) { o.Hosts = []string{"linux", "linux"} }, field: "observations[0].hosts[1]"},
		{name: "hosts on a skip", mutate: func(o *VerificationObservation) { o.Status = ObservationSkipped }, field: "observations[0].hosts"},
		{name: "hosts on a pass", mutate: func(o *VerificationObservation) { o.Status = ObservationPassed }, field: "observations[0].hosts"},
		{name: "hosts on a measurement", mutate: func(o *VerificationObservation) {
			o.Status = ""
			o.Measurement = &ObservationMeasurement{Name: "logger.flush.duration", Aggregation: AggregationP95, Value: 12, Unit: "ms"}
			o.Window = &ObservedWindow{Start: evaluationInstant, End: evaluationInstant}
		}, field: "observations[0].hosts"},
	} {
		t.Run(test.name, func(t *testing.T) {
			observation := valid
			observation.Hosts = slices.Clone(valid.Hosts)
			test.mutate(&observation)
			findings := ValidateVerificationReport(&VerificationReport{ProtocolVersion: 1, Observations: []VerificationObservation{observation}})
			if !slices.ContainsFunc(findings, func(finding diag.Diagnostic) bool {
				return finding.Code == ErrorCodeInvalidObservation && finding.Field == test.field
			}) {
				t.Fatalf("want %s at %s, got %v", ErrorCodeInvalidObservation, test.field, findings)
			}
		})
	}

	// A GOOS token names every architecture of that system; a GOOS/GOARCH
	// token names one.
	for _, test := range []struct {
		hosts []string
		host  string
		want  bool
	}{
		{hosts: []string{"linux"}, host: "linux/amd64", want: true},
		{hosts: []string{"linux/amd64", "linux/arm64"}, host: "linux/arm64", want: true},
		{hosts: []string{"linux/amd64", "linux/arm64"}, host: "linux/386", want: false},
		{hosts: []string{"linux"}, host: "darwin/arm64", want: false},
		{hosts: []string{"darwin/arm64"}, host: "darwin/amd64", want: false},
	} {
		if got := HostRuns(test.hosts, test.host); got != test.want {
			t.Errorf("HostRuns(%v, %q) = %v, want %v", test.hosts, test.host, got, test.want)
		}
	}

	// The canonical bytes sort the hosts without touching the caller's slice.
	unsorted := unsupportedHostObservation("lifecycle", "flush-visits-every-sink", "linux/arm64", "darwin", "linux/amd64")
	authored := slices.Clone(unsorted.Hosts)
	canonical := CanonicalVerificationReport(&VerificationReport{ProtocolVersion: 1, Observations: []VerificationObservation{unsorted}})
	if got := canonical.Observations[0].Hosts; !slices.Equal(got, []string{"darwin", "linux/amd64", "linux/arm64"}) {
		t.Errorf("hosts are not canonically ordered: %v", got)
	}
	if !slices.Equal(unsorted.Hosts, authored) {
		t.Error("canonicalization mutated the caller's hosts")
	}
}

// TestAnUnsupportedHostCheckStaysMissing pins the evaluator side: the check
// did not run, so it is missing whatever host evaluates it, with its own reason
// and the hosts that can run it.
func TestAnUnsupportedHostCheckStaysMissing(t *testing.T) {
	requirement := acceptanceRequirement("close-visits-every-sink", "flush-visits-every-sink")
	evaluation := EvaluateRequirement("logging/structured-logging", requirement, []VerificationObservation{
		statusObservation("lifecycle", "close-visits-every-sink", ObservationPassed),
		unsupportedHostObservation("lifecycle", "flush-visits-every-sink", "linux"),
	}, time.Time{})
	if evaluation.State != RequirementMissing {
		t.Fatalf("state = %s, want missing", evaluation.State)
	}
	check := evaluation.Checks[1]
	if check.State != CheckMissing || check.Reason != ReasonCheckUnsupportedHost || !slices.Equal(check.Hosts, []string{"linux"}) {
		t.Fatalf("check = %+v, want missing with %s and hosts [linux]", check, ReasonCheckUnsupportedHost)
	}
	if _, supports := check.EvidenceOutcome(); supports {
		t.Error("an unsupported-host check granted evidence")
	}
}

// TestARequirementOnlyOtherHostsRunIsCountedApart pins the blocking boundary:
// the requirement is set apart only where none of its unresolved checks could
// run, it is counted apart and never blocks, and the record's strict reader
// keeps the state and the hosts.
func TestARequirementOnlyOtherHostsRunIsCountedApart(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "unsupported-host-checks", "a-requirement-only-other-hosts-run-is-counted-apart-and-never-blocks")
	elsewhere := SpecCheckVerdict{Check: "job-ignores-sigttou", State: CheckMissing, Reason: ReasonCheckUnsupportedHost, Hosts: []string{"linux/amd64", "linux/arm64"}}
	passed := SpecCheckVerdict{Check: "job-keeps-dispositions", State: CheckSatisfied, Reason: ReasonCheckPassed}
	notObserved := SpecCheckVerdict{Check: "job-reads-eio", State: CheckMissing, Reason: ReasonCheckNotObserved}
	skipped := SpecCheckVerdict{Check: "job-reads-eio", State: CheckMissing, Reason: ReasonCheckSkipped}
	missing := func(checks ...SpecCheckVerdict) SpecRequirementVerdict {
		return SpecRequirementVerdict{Requirement: "terminal", State: RequirementMissing, Checks: checks}
	}
	for _, test := range []struct {
		name    string
		verdict SpecRequirementVerdict
		host    string
		want    bool
	}{
		{name: "only other hosts run it", verdict: missing(passed, elsewhere), host: "darwin/arm64", want: true},
		{name: "this host is one of them", verdict: missing(passed, elsewhere), host: "linux/amd64", want: false},
		{name: "this system on another architecture", verdict: missing(elsewhere), host: "linux/386", want: true},
		{name: "a check nobody reported", verdict: missing(elsewhere, notObserved), host: "darwin/arm64", want: false},
		{name: "a skipped check", verdict: missing(elsewhere, skipped), host: "darwin/arm64", want: false},
		{name: "no hosts named", verdict: missing(SpecCheckVerdict{Check: "x", State: CheckMissing, Reason: ReasonCheckUnsupportedHost}), host: "darwin/arm64", want: false},
		{name: "nothing missing", verdict: SpecRequirementVerdict{State: RequirementVerified, Checks: []SpecCheckVerdict{passed}}, host: "darwin/arm64", want: false},
		{name: "a contradiction", verdict: SpecRequirementVerdict{State: RequirementContradicted, Checks: []SpecCheckVerdict{elsewhere}}, host: "darwin/arm64", want: false},
	} {
		if got := UnsupportedOnHost(test.verdict, test.host); got != test.want {
			t.Errorf("%s: UnsupportedOnHost = %v, want %v", test.name, got, test.want)
		}
	}

	set := missing(passed, elsewhere)
	set.State = RequirementUnsupportedHost
	group := []SpecRequirementVerdict{{State: RequirementVerified}, set}
	if GroupBlocks(VerificationModeEnforce, group, nil) {
		t.Error("enforce sanctioned a requirement only other hosts can run")
	}
	if counts := CountSpecVerdicts(group); counts.Verified != 1 || counts.UnsupportedHost != 1 || counts.Executable != 2 {
		t.Errorf("counts = %+v, want one verified and one unsupported-host, both executable", counts)
	}
	if !GroupBlocks(VerificationModeEnforce, group, []diag.Diagnostic{diag.Errorf(ErrorCodeInvalidVerification, "x", "unreadable")}) {
		t.Error("an unreadable input stopped blocking because a requirement was set apart")
	}

	record := &SpecVerificationRecord{
		ProtocolVersion: SpecVerificationRecordProtocolVersion,
		GeneratedAt:     "2026-12-03T12:00:00Z",
		Groups: []SpecVerificationGroup{{
			Project: "/cli", Feature: "cli/job-planning-execution", Mode: VerificationModeEnforce,
			Requirements: group, Counts: CountSpecVerdicts(group),
		}},
	}
	if findings := ValidateSpecVerificationRecord(record); diag.HasErrors(findings) {
		t.Fatalf("the strict reader refused a record carrying the unsupported-host state: %+v", findings)
	}
	data, err := MarshalSpecVerificationRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	parsed, findings := ParseSpecVerificationRecord(data)
	if parsed == nil || diag.HasErrors(findings) {
		t.Fatalf("round trip failed: %+v", findings)
	}
	got := parsed.Groups[0].Requirements[1]
	index := slices.IndexFunc(got.Checks, func(check SpecCheckVerdict) bool { return check.Check == elsewhere.Check })
	if got.State != RequirementUnsupportedHost || index < 0 || !slices.Equal(got.Checks[index].Hosts, elsewhere.Hosts) {
		t.Errorf("the state or its hosts did not survive the wire: %+v", got)
	}
}
