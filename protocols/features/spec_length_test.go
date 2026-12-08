package features

import (
	"bytes"
	"strings"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
)

// wordySpec returns a spec of the feature whose prose holds exactly words
// words: one outcome of three words and one requirement of the rest.
func wordySpec(words int) *Spec {
	spec := basicSpec("billing/invoicing")
	spec.Outcomes = []string{"Invoices are exported"}
	spec.NonGoals = nil
	spec.Requirements = []SpecRequirement{{ID: "export-format", Text: SpecText{strings.TrimSpace(strings.Repeat("word ", words-3))}}}
	return spec
}

func TestSpecWordsCountsProseOnly(t *testing.T) {
	spec := basicSpec("billing/invoicing")
	spec.Outcomes = []string{"An  export\tstates its format"}
	spec.NonGoals = []string{"Guessing"}
	spec.Requirements = []SpecRequirement{{ID: "a-very-long-identifier-that-is-not-prose", Text: SpecText{"One sentence.", "Two more words."}}}
	spec.Decisions = []string{"doc/adr/0001-workspace-decision.md"}
	if got := SpecWords(spec); got != 11 {
		t.Fatalf("SpecWords = %d, want 11", got)
	}
	if got := SpecWords(nil); got != 0 {
		t.Fatalf("SpecWords(nil) = %d, want 0", got)
	}
}

func TestSpecLengthLimitRefusesAnUnlistedLongSpec(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "specs-read-in-two-minutes", "a-spec-over-500-words-is-refused")
	atLimit := SpecSource{Path: "billing/specs/at-limit.json", Spec: wordySpec(SpecWordLimit)}
	over := SpecSource{Path: "billing/specs/over.json", Spec: wordySpec(SpecWordLimit + 1)}
	external := SpecSource{Path: "billing/openspec/spec.md", Spec: wordySpec(5000), External: true}

	findings := ValidateSpecLengths([]SpecSource{atLimit, over, external}, nil)
	if len(findings) != 1 || findings[0].Code != ErrorCodeSpecTooLong || findings[0].Field != over.Path {
		t.Fatalf("want one spec_too_long finding on %s, got %v", over.Path, findings)
	}
	if !strings.Contains(findings[0].Message, "501 words") {
		t.Fatalf("finding does not state the count: %q", findings[0].Message)
	}
}

func TestSpecLengthAllowanceCapsAListedSpec(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "specs-read-in-two-minutes", "an-allowance-entry-caps-a-listed-spec")
	allowance := &SpecLengthAllowance{ProtocolVersion: 1, Specs: map[string]int{"billing/specs/long.json": 700}}

	at := SpecSource{Path: "billing/specs/long.json", Spec: wordySpec(700)}
	if findings := ValidateSpecLengths([]SpecSource{at}, allowance); len(findings) != 0 {
		t.Fatalf("a listed spec at its ceiling was refused: %v", findings)
	}
	shortened := SpecSource{Path: "billing/specs/long.json", Spec: wordySpec(650)}
	findings := ValidateSpecLengths([]SpecSource{shortened}, allowance)
	if len(findings) != 1 || !strings.Contains(findings[0].Message, "lower the entry to 650") {
		t.Fatalf("a shortened spec did not ask to lower its ceiling: %v", findings)
	}
	grown := SpecSource{Path: "billing/specs/long.json", Spec: wordySpec(701)}
	findings = ValidateSpecLengths([]SpecSource{grown}, allowance)
	if len(findings) != 1 || findings[0].Code != ErrorCodeSpecTooLong || !strings.Contains(findings[0].Message, "cannot grow") {
		t.Fatalf("a listed spec over its ceiling was not refused: %v", findings)
	}
}

func TestSpecLengthAllowanceRefusesStaleEntries(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "specs-read-in-two-minutes", "a-stale-allowance-entry-is-refused")
	allowance := &SpecLengthAllowance{ProtocolVersion: 1, Specs: map[string]int{
		"billing/specs/rewritten.json": 900,
		"billing/specs/removed.json":   900,
	}}
	rewritten := SpecSource{Path: "billing/specs/rewritten.json", Spec: wordySpec(SpecWordLimit)}
	findings := ValidateSpecLengths([]SpecSource{rewritten}, allowance)
	if len(findings) != 2 {
		t.Fatalf("want two stale-entry findings, got %v", findings)
	}
	if findings[0].Field != "billing/specs/removed.json" || !strings.Contains(findings[0].Message, "no native spec") {
		t.Fatalf("a missing spec's entry was not refused: %v", findings[0])
	}
	if findings[1].Field != "billing/specs/rewritten.json" || !strings.Contains(findings[1].Message, "remove its entry") {
		t.Fatalf("a fitting spec's entry was not refused: %v", findings[1])
	}
}

func TestSpecLengthAllowanceWireIsStrict(t *testing.T) {
	data, err := MarshalSpecLengthAllowance(&SpecLengthAllowance{ProtocolVersion: 1, Specs: map[string]int{
		"z/specs/b.json": 600,
		"a/specs/a.json": 501,
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"$schema\": \"" + SpecLengthAllowanceSchemaURL + "\",\n  \"protocolVersion\": 1,\n  \"specs\": {\n    \"a/specs/a.json\": 501,\n    \"z/specs/b.json\": 600\n  }\n}\n"
	if string(data) != want {
		t.Fatalf("canonical bytes:\n%s\nwant:\n%s", data, want)
	}
	parsed, findings := ParseSpecLengthAllowance(data)
	if parsed == nil || diag.HasErrors(findings) {
		t.Fatalf("canonical allowance refused: %v", findings)
	}
	again, _ := MarshalSpecLengthAllowance(parsed)
	if !bytes.Equal(again, data) {
		t.Fatalf("round trip changed bytes")
	}

	for name, doc := range map[string]string{
		"unknown field":      `{"protocolVersion":1,"specs":{},"extra":true}`,
		"inexact version":    `{"protocolVersion":1.0,"specs":{}}`,
		"null specs":         `{"protocolVersion":1,"specs":null}`,
		"missing specs":      `{"protocolVersion":1}`,
		"ceiling too low":    `{"protocolVersion":1,"specs":{"a/specs/a.json":500}}`,
		"non-canonical path": `{"protocolVersion":1,"specs":{"a/docs/a.json":900}}`,
	} {
		if parsed, _ := ParseSpecLengthAllowance([]byte(doc)); parsed != nil {
			t.Errorf("%s: allowance accepted", name)
		}
	}
}
