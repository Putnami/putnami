package specgate

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"testing"
	"time"

	"go.putnami.dev/protocol/evidence"
	features "go.putnami.dev/protocol/features"
	"go.putnami.dev/protocol/features/spectest"
	protocoljob "go.putnami.dev/protocol/job"
)

// TestTheSpecGateReplaysTheReductionCorpus replays every case of the shared
// corpus through the spec gate's own adapters: the verdict rows it records
// for each criteria group, and the evidence verdict it sanctions projects
// with. Delivery replays the same corpus, so the two cannot disagree.
func TestTheSpecGateReplaysTheReductionCorpus(t *testing.T) {
	spectest.Proves(t, "evidence/proof-reduction", "one-corpus-of-cases", "the-cli-spec-gate-replays-every-case")
	cases, err := evidence.Corpus()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			at, err := time.Parse(time.RFC3339, c.At)
			if err != nil {
				t.Fatal(err)
			}
			var observations []features.VerificationObservation
			var findings []Finding
			var refusals []Refusal
			for _, task := range c.Tasks {
				var file []byte
				for _, line := range task.Fragments {
					file = append(append(file, compact(t, line)...), '\n')
				}
				fragments, diags := evidence.ParseFragments(file)
				if diags != nil {
					refusals = append(refusals, Refusal{Project: task.Project, Task: task.Task, Diagnostics: diags})
					continue
				}
				observed, _ := readObservations(true, file)
				observations = append(observations, observed...)
				for _, fragment := range fragments {
					if fragment.Kind == evidence.FragmentKindFinding {
						findings = append(findings, Finding{Project: task.Project, Path: fragment.Subject.Path, Task: task.Task, Fragment: fragment})
					}
				}
			}
			for _, criteria := range c.Criteria {
				group := features.SpecCriteriaGroup{Feature: criteria.Feature, Requirements: criteria.Requirements}
				var spec []features.SpecRequirement
				for _, requirement := range criteria.Requirements {
					spec = append(spec, features.SpecRequirement{ID: requirement.ID})
				}
				verdicts, _ := evaluateVerdicts(group, spec, observations, at)
				for _, verdict := range verdicts {
					key := criteria.Feature + "#" + verdict.Requirement
					if want := c.Expect.States[criteria.Project][key]; verdict.State != want {
						t.Errorf("%s: state = %s, want %s", key, verdict.State, want)
					}
				}
			}
			selection := &protocoljob.Selection{Scoped: c.Selection.Scoped, ProjectIDs: c.Selection.Projects}
			sanctions, warnings := EvidenceVerdict(findings, refusals, selection)
			got := slices.Sorted(maps.Keys(sanctions))
			want := slices.Sorted(maps.Keys(c.Expect.Sanctions))
			if !slices.Equal(got, want) {
				t.Errorf("sanctioned projects = %v, want %v", got, want)
			}
			var warned []string
			for _, warning := range warnings {
				warned = append(warned, warning.Project+" "+warning.Fragment.Rule)
			}
			sort.Strings(warned)
			expected := slices.Clone(c.Expect.Warnings)
			sort.Strings(expected)
			if !slices.Equal(warned, expected) {
				t.Errorf("warnings = %v, want %v", warned, expected)
			}
		})
	}
}

func compact(t *testing.T, raw []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		t.Fatalf("a corpus line is not JSON: %v", err)
	}
	return out.Bytes()
}
