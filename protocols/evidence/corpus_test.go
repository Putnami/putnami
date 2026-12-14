package evidence

import (
	"reflect"
	"slices"
	"testing"

	features "go.putnami.dev/protocol/features"
	"go.putnami.dev/protocol/features/spectest"
)

// normalized gives empty members one form, so a case that expects none and a
// replay that found none compare equal.
func normalized(outcome Outcome) Outcome {
	if outcome.Sanctions == nil {
		outcome.Sanctions = map[string][]string{}
	}
	if outcome.Warnings == nil {
		outcome.Warnings = []string{}
	}
	if outcome.Gaps == nil {
		outcome.Gaps = []string{}
	}
	return outcome
}

func TestCorpus_EveryCaseReplays(t *testing.T) {
	spectest.Proves(t, reductionFeature, "one-corpus-of-cases", "every-case-replays-to-its-outcome")
	cases, err := Corpus()
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("the corpus holds no case")
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			if c.Description == "" {
				t.Error("the case says nothing of what it pins")
			}
			got, err := Replay(c)
			if err != nil {
				t.Fatal(err)
			}
			if want := normalized(c.Expect); !reflect.DeepEqual(normalized(got), want) {
				t.Fatalf("replay = %+v, want %+v", normalized(got), want)
			}
		})
	}
}

func TestCorpus_CoversEveryOutcome(t *testing.T) {
	spectest.Proves(t, reductionFeature, "one-corpus-of-cases", "the-corpus-covers-every-state-sanction-and-gap")
	cases, err := Corpus()
	if err != nil {
		t.Fatal(err)
	}
	states := map[features.RequirementVerificationState]bool{}
	var sanctioned, refused, unowned, warned, gapped, duplicated, junit bool
	for _, c := range cases {
		for _, byProject := range c.Expect.States {
			for _, state := range byProject {
				states[state] = true
			}
		}
		for project, reasons := range c.Expect.Sanctions {
			sanctioned = true
			unowned = unowned || project == ""
			refused = refused || slices.ContainsFunc(reasons, func(r string) bool { return len(r) > 8 && r[:8] == "refused:" })
		}
		warned = warned || len(c.Expect.Warnings) > 0
		gapped = gapped || len(c.Expect.Gaps) > 0
		formats := map[string]map[string]bool{}
		for _, task := range c.Tasks {
			fragments, _ := ParseFragments(joinLines(task.Fragments))
			for _, fragment := range fragments {
				if fragment.Kind != FragmentKindProof {
					continue
				}
				key := fragment.Requirement + "#" + fragment.Check
				if formats[key] == nil {
					formats[key] = map[string]bool{}
				}
				formats[key][fragment.Source.Format] = true
				junit = junit || fragment.Source.Format == "junit"
			}
		}
		for _, sources := range formats {
			duplicated = duplicated || (sources["junit"] && sources["putnami-spectest"])
		}
	}
	for _, state := range []features.RequirementVerificationState{features.RequirementVerified, features.RequirementMissing, features.RequirementContradicted} {
		if !states[state] {
			t.Errorf("no case reduces to %s", state)
		}
	}
	for name, covered := range map[string]bool{"a sanction": sanctioned, "a refused file": refused, "a finding no project owns": unowned,
		"a warning": warned, "a gap": gapped, "a JUnit and a spectest proof of one check": duplicated, "a JUnit proof": junit} {
		if !covered {
			t.Errorf("no case holds %s", name)
		}
	}
}

func TestCorpus_EveryRequirementNotVerifiedIsAGap(t *testing.T) {
	spectest.Proves(t, reductionFeature, "unproven-requirements-are-gaps", "every-requirement-not-verified-is-a-gap")
	got := UnprovenRequirements(map[string]features.RequirementVerificationState{
		"billing/invoicing#issue":   features.RequirementVerified,
		"billing/invoicing#refund":  features.RequirementMissing,
		"billing/invoicing#void":    features.RequirementContradicted,
		"billing/invoicing#latency": features.RequirementStale,
		"billing/ledger#balance":    features.RequirementUnobserved,
		"billing/ledger#host":       features.RequirementUnsupportedHost,
		"billing/ledger#prose":      features.RequirementUnexecutable,
	})
	want := []string{"billing/invoicing#latency", "billing/invoicing#refund", "billing/invoicing#void",
		"billing/ledger#balance", "billing/ledger#host", "billing/ledger#prose"}
	if !slices.Equal(got, want) {
		t.Fatalf("gaps = %v, want %v", got, want)
	}
	if UnprovenRequirements(nil) != nil {
		t.Fatal("no state is a gap")
	}
}

func TestFindingVerdict_FailsTheCountedProjects(t *testing.T) {
	spectest.Proves(t, reductionFeature, "findings-fail-the-selected-projects", "an-error-finding-fails-its-counted-project-and-a-refused-file-fails-any")
	finding := func(project, rule, severity string) LocatedFinding {
		return LocatedFinding{Project: project, Path: "a.go", Task: project + ":lint",
			Fragment: Fragment{ProtocolVersion: 1, Kind: FragmentKindFinding, Rule: rule, Severity: severity, Message: "m"}}
	}
	findings := []LocatedFinding{finding("/billing", "errcheck", FindingError), finding("/ledger", "errcheck", FindingError),
		finding("/billing", "unused", FindingWarning), finding("/billing", "style", FindingInfo), finding("", "features", FindingError)}
	refusals := []RefusedFile{{Project: "/ledger", Task: "/ledger:test"}}

	failing, warnings := FindingVerdict(findings, refusals, Selection{Scoped: true, Projects: []string{"/billing"}})
	if len(failing) != 3 || len(failing["/billing"].Errors) != 1 || len(failing[""].Errors) != 1 ||
		len(failing["/ledger"].Errors) != 0 || len(failing["/ledger"].Refused) != 1 {
		t.Fatalf("failing = %+v", failing)
	}
	if len(warnings) != 1 || warnings[0].Fragment.Rule != "unused" {
		t.Fatalf("warnings = %+v", warnings)
	}
	if failing, _ := FindingVerdict(findings, nil, Selection{}); len(failing["/ledger"].Errors) != 1 {
		t.Fatalf("an unscoped run counts every project: %+v", failing)
	}
}
