package distribution

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
)

// representativeFrameworks is what an image member built on the Go and the
// TypeScript framework records.
func representativeFrameworks() map[string]string {
	return map[string]string{"go.putnami.dev/app": "v0.3.0", "@putnami/web": "0.3.0"}
}

// TestFrameworksAreOptionalAndPartOfIdentity pins what a stored set and a
// control plane both depend on: a set without frameworks derives EXACTLY the
// ref it derived before the field existed, a set with them is a different
// immutable set whose map lands last with sorted keys, and the map survives
// normalization and the strict reader without aliasing the caller's map.
func TestFrameworksAreOptionalAndPartOfIdentity(t *testing.T) {
	spectest.Proves(t, "distribution/release-set-contract", "a-member-may-record-its-frameworks", "the-frameworks-are-optional-and-part-of-identity")
	legacy := representativeSet()
	legacyCanonical, diagnostics := CanonicalReleaseSetBytes(legacy)
	if diag.HasErrors(diagnostics) {
		t.Fatalf("a set carrying no frameworks was rejected: %v", diagnostics)
	}
	golden, goldenRef := EmbeddedGolden()
	if bytes.Contains(legacyCanonical, []byte(`"frameworks"`)) || !bytes.Equal(legacyCanonical, golden) || !refsEqual(mustRef(t, legacy), goldenRef) {
		t.Fatalf("a set with no frameworks drifted from its stored bytes: %s", legacyCanonical)
	}

	withFrameworks := representativeSet()
	frameworks := representativeFrameworks()
	withFrameworks.Members[3].Frameworks = frameworks
	withFrameworks.Members[3].SourceTree = representativeTree
	canonical, diagnostics := CanonicalReleaseSetBytes(withFrameworks)
	if diag.HasErrors(diagnostics) {
		t.Fatalf("a member with frameworks was rejected: %v", diagnostics)
	}
	if !bytes.Contains(canonical, []byte(`"sourceTree":"`+representativeTree+`","frameworks":{"@putnami/web":"0.3.0","go.putnami.dev/app":"v0.3.0"}}`)) {
		t.Fatalf("canonical frameworks order drifted: %s", canonical)
	}
	if ref := mustRef(t, withFrameworks); refsEqual(ref, goldenRef) {
		t.Fatalf("a set with frameworks derives the legacy ref %#v", ref)
	}
	normalized := NormalizeReleaseSet(withFrameworks)
	frameworks["go.putnami.dev/app"] = "v9.9.9"
	for _, member := range normalized.Members {
		if member.Coordinate == "putnami/sites/putnami.dev" && member.Frameworks["go.putnami.dev/app"] != "v0.3.0" {
			t.Fatalf("normalization aliases the caller's frameworks: %#v", member.Frameworks)
		}
	}
	frameworks["go.putnami.dev/app"] = "v0.3.0"

	parsed, ref, parseDiagnostics := ParseCanonicalReleaseSet(canonical)
	if parsed == nil || diag.HasErrors(parseDiagnostics) || ref != mustRef(t, withFrameworks) {
		t.Fatalf("canonical bytes with frameworks = %#v %v", ref, parseDiagnostics)
	}
	for _, member := range parsed.Members {
		if member.Coordinate == "putnami/sites/putnami.dev" && len(member.Frameworks) != 2 {
			t.Fatalf("round trip dropped the frameworks: %#v", member)
		}
	}

	// The fixture carries an attributed Go image and an unattributed
	// TypeScript image; its ref is pinned so another implementation reproduces
	// the same bytes.
	fixture, diagnostics := ParseAndValidateReleaseSet(mustFixture(t, "fixtures/valid/frameworks.json"))
	if fixture == nil || diag.HasErrors(diagnostics) {
		t.Fatalf("frameworks fixture rejected: %v", diagnostics)
	}
	if fixture.Members[0].Frameworks["go.putnami.dev/database"] != "v0.6.0" || fixture.Members[1].Frameworks["@putnami/database"] != "0.6.0" {
		t.Fatalf("frameworks fixture members = %#v", fixture.Members)
	}
	const fixtureRef = "rs_f6d56541cd204182af3dd2d4e3780cdb94053e8fb78e36a52f0360738079a2e9"
	if got := mustRef(t, fixture); got.ID != fixtureRef {
		t.Fatalf("frameworks fixture ref = %s, want %s", got.ID, fixtureRef)
	}

	// An explicitly empty map is the same statement as an omitted one.
	empty := []byte(strings.Replace(string(mustFixture(t, "fixtures/valid/frameworks.json")), `"frameworks": {
        "@putnami/application": "0.6.0",
        "@putnami/database": "0.6.0"
      }`, `"frameworks": {}`, 1))
	emptyParsed, diagnostics := ParseAndValidateReleaseSet(empty)
	if emptyParsed == nil || diag.HasErrors(diagnostics) {
		t.Fatalf("an explicitly empty frameworks map was rejected: %v", diagnostics)
	}
	emptyCanonical, diagnostics := CanonicalReleaseSetBytes(emptyParsed)
	if diag.HasErrors(diagnostics) || bytes.Count(emptyCanonical, []byte(`"frameworks"`)) != 1 {
		t.Fatalf("an explicitly empty frameworks map reached the canonical bytes: %s %v", emptyCanonical, diagnostics)
	}
}

// TestEachFrameworkDefectGetsItsCode pins the bounds a consumer relies on: an
// empty or control-character name or version is invalid, an oversized one or
// too many entries exceed the bounds, and a null version is a null field.
func TestEachFrameworkDefectGetsItsCode(t *testing.T) {
	spectest.Proves(t, "distribution/release-set-contract", "a-member-may-record-its-frameworks", "each-framework-defect-gets-its-code")
	const field = "members[4].frameworks"
	tooMany := make(map[string]string, MaxFrameworksPerMember+1)
	for index := range MaxFrameworksPerMember + 1 {
		tooMany[fmt.Sprintf("@putnami/package-%03d", index)] = "0.3.0"
	}
	for _, test := range []struct {
		name       string
		frameworks map[string]string
		code       string
		field      string
	}{
		{"an empty name", map[string]string{"": "v0.3.0"}, ErrorCodeInvalidFramework, field},
		{"a control character in a name", map[string]string{"go.putnami.dev/\napp": "v0.3.0"}, ErrorCodeInvalidFramework, field},
		{"an oversized name", map[string]string{strings.Repeat("a", MaxFrameworkNameBytes+1): "v0.3.0"}, ErrorCodeBoundsExceeded, field},
		{"an empty version", map[string]string{"go.putnami.dev/app": ""}, ErrorCodeInvalidFramework, field + ".go.putnami.dev/app"},
		{"a control character in a version", map[string]string{"go.putnami.dev/app": "v0.3.0\t"}, ErrorCodeInvalidFramework, field + ".go.putnami.dev/app"},
		{"an oversized version", map[string]string{"go.putnami.dev/app": strings.Repeat("1", MaxVersionBytes+1)}, ErrorCodeBoundsExceeded, field + ".go.putnami.dev/app"},
		{"too many entries", tooMany, ErrorCodeBoundsExceeded, field},
	} {
		t.Run(test.name, func(t *testing.T) {
			set := representativeSet()
			set.Members[3].Frameworks = test.frameworks
			diagnostics := ValidateReleaseSet(NormalizeReleaseSet(set))
			if !findDiagnostic(diagnostics, test.code, test.field) {
				t.Fatalf("diagnostics = %v, want %s at %s", diagnostics, test.code, test.field)
			}
		})
	}

	atBound := representativeSet()
	atBound.Members[3].Frameworks = tooMany
	delete(atBound.Members[3].Frameworks, "@putnami/package-000")
	if diagnostics := ValidateReleaseSet(NormalizeReleaseSet(atBound)); diag.HasErrors(diagnostics) {
		t.Fatalf("%d frameworks were refused: %v", MaxFrameworksPerMember, diagnostics)
	}

	null := strings.Replace(string(mustFixture(t, "fixtures/valid/frameworks.json")), `"go.putnami.dev/database": "v0.6.0"`, `"go.putnami.dev/database": null`, 1)
	if _, diagnostics := ParseAndValidateReleaseSet([]byte(null)); !findDiagnostic(diagnostics, ErrorCodeNullField, "") {
		t.Fatalf("a null framework version = %v, want %s", diagnostics, ErrorCodeNullField)
	}
	if _, diagnostics := ParseAndValidateReleaseSet(mustFixture(t, "fixtures/invalid/bad-framework.json")); !findDiagnostic(diagnostics, ErrorCodeInvalidFramework, "members[0].frameworks.go.putnami.dev/database") {
		t.Fatalf("bad-framework fixture = %v", diagnostics)
	}
}
