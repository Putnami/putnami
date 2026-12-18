package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
)

func validRootImpactRequest() RootImpactRequest {
	return RootImpactRequest{
		Version:   RootImpactProtocolVersion,
		Extension: "@putnami/typescript",
		Files: []RootImpactQuery{
			{Path: "bun.lock", Base: []byte("{\"lockfileVersion\":1}\n"), Projects: []string{"apps/web", "libs/ui"}},
			{Path: "package.json", BaseAbsent: true, Projects: []string{"."}},
		},
	}
}

func validRootImpactResult() RootImpactResult {
	return RootImpactResult{
		Version:   RootImpactProtocolVersion,
		Extension: "@putnami/typescript",
		Files: []RootImpactAnswer{
			{Path: "bun.lock", Projects: []string{"apps/web"}},
			{Path: "package.json", Unattributed: "package.json does not parse"},
		},
	}
}

func TestRootImpactValidDocumentsPass(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-root-impact-answer-names-the-projects-a-change-reaches", "a-root-impact-request-and-result-are-validated")
	request, result := validRootImpactRequest(), validRootImpactResult()
	if diags := ValidateRootImpactRequest(&request); len(diags) != 0 {
		t.Fatalf("valid request rejected: %v", diags)
	}
	if diags := ValidateRootImpactResult(&result); len(diags) != 0 {
		t.Fatalf("valid result rejected: %v", diags)
	}
	if diags := ValidateRootImpactAnswer(&request, &result); len(diags) != 0 {
		t.Fatalf("valid answer rejected: %v", diags)
	}
	if diags := ValidateRootImpactRequest(nil); !hasDiagnosticCode(diags, "nil-request") {
		t.Fatalf("nil request accepted: %v", diags)
	}
	if diags := ValidateRootImpactResult(nil); !hasDiagnosticCode(diags, "nil-result") {
		t.Fatalf("nil result accepted: %v", diags)
	}
}

// The base bytes travel base64-encoded, an absent base as baseAbsent, and an
// answer that reaches no project omits its projects.
func TestRootImpactWireForm(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-root-impact-answer-names-the-projects-a-change-reaches", "a-root-impact-request-and-result-are-validated")
	data, err := json.Marshal(validRootImpactRequest())
	if err != nil {
		t.Fatal(err)
	}
	want := `{"version":1,"extension":"@putnami/typescript","files":[` +
		`{"path":"bun.lock","base":"eyJsb2NrZmlsZVZlcnNpb24iOjF9Cg==","projects":["apps/web","libs/ui"]},` +
		`{"path":"package.json","baseAbsent":true,"projects":["."]}]}`
	if string(data) != want {
		t.Fatalf("request wire form:\n got %s\nwant %s", data, want)
	}
	data, err = json.Marshal(RootImpactResult{Version: 1, Extension: "x", Files: []RootImpactAnswer{{Path: "bun.lock"}}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"version":1,"extension":"x","files":[{"path":"bun.lock"}]}`; string(data) != want {
		t.Fatalf("result wire form:\n got %s\nwant %s", data, want)
	}
}

func TestRootImpactAnswerMatchesItsRequest(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-root-impact-answer-names-the-projects-a-change-reaches", "a-root-impact-answer-matches-its-request")
	request := validRootImpactRequest()
	cases := map[string]struct {
		edit  func(*RootImpactResult)
		field string
	}{
		"misrouted":       {func(r *RootImpactResult) { r.Extension = "@putnami/go" }, "extension"},
		"missing answer":  {func(r *RootImpactResult) { r.Files = r.Files[:1] }, "files"},
		"other file":      {func(r *RootImpactResult) { r.Files[0].Path = "yarn.lock" }, "files[0].path"},
		"unasked project": {func(r *RootImpactResult) { r.Files[0].Projects = []string{"apps/api"} }, "files[0].projects[0]"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			result := validRootImpactResult()
			tc.edit(&result)
			diags := ValidateRootImpactAnswer(&request, &result)
			found := false
			for _, d := range diags {
				found = found || d.Field == tc.field
			}
			if !found {
				t.Fatalf("answer accepted or reported elsewhere, want a diagnostic at %s: %v", tc.field, diags)
			}
		})
	}
	if diags := ValidateRootImpactAnswer(nil, nil); !hasDiagnosticCode(diags, "nil-request") {
		t.Fatalf("nil request accepted: %v", diags)
	}
	if diags := ValidateRootImpactAnswer(&request, nil); !hasDiagnosticCode(diags, "nil-result") {
		t.Fatalf("nil result accepted: %v", diags)
	}
}

func TestConformance_RootImpactRequestFixtures(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-fixture-corpus-holds-every-shape", "every-fixture-gets-its-verdict")
	runShapeConformance(t, "root-impact-request", func(b []byte) []diag.Diagnostic {
		_, d := ParseAndValidateRootImpactRequest(b)
		return d
	})
}

func TestConformance_RootImpactResultFixtures(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-fixture-corpus-holds-every-shape", "every-fixture-gets-its-verdict")
	runShapeConformance(t, "root-impact-result", func(b []byte) []diag.Diagnostic {
		_, d := ParseAndValidateRootImpactResult(b)
		return d
	})
}

// Each valid result fixture answers the valid request fixture of the same
// name.
func TestConformance_RootImpactResultFixturesAnswerTheirRequest(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-fixture-corpus-holds-every-shape", "each-valid-result-fixture-answers-its-request")
	files, err := filepath.Glob("fixtures/root-impact-result/valid/*.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no valid root-impact result fixture")
	}
	for _, path := range files {
		t.Run(filepath.Base(path), func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("fixtures/root-impact-request/valid", filepath.Base(path)))
			if err != nil {
				t.Fatalf("no request fixture of the same name: %v", err)
			}
			request, diags := ParseAndValidateRootImpactRequest(data)
			if diag.HasErrors(diags) {
				t.Fatalf("request fixture rejected: %v", diags)
			}
			if data, err = os.ReadFile(path); err != nil {
				t.Fatal(err)
			}
			result, diags := ParseAndValidateRootImpactResult(data)
			if diag.HasErrors(diags) {
				t.Fatalf("result fixture rejected: %v", diags)
			}
			if diags := ValidateRootImpactAnswer(request, result); len(diags) != 0 {
				t.Fatalf("%s does not answer its request: %v", path, diags)
			}
		})
	}
}

// Each invalid fixture breaks one rule, which the code it reports names.
func TestRootImpactInvalidFixturesFailForOneReason(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-fixture-corpus-holds-every-shape", "every-guarded-reject-branch-has-a-fixture")
	request := func(b []byte) []diag.Diagnostic { _, d := ParseAndValidateRootImpactRequest(b); return d }
	result := func(b []byte) []diag.Diagnostic { _, d := ParseAndValidateRootImpactResult(b); return d }
	cases := []struct {
		fixture string
		parse   func([]byte) []diag.Diagnostic
		code    string
		field   string
	}{
		{"root-impact-request/invalid/unknown-field.json", request, "parse-error", ""},
		{"root-impact-request/invalid/trailing-document.json", request, "parse-error", ""},
		{"root-impact-request/invalid/bad-version.json", request, "invalid-root-impact-version", "version"},
		{"root-impact-request/invalid/missing-extension.json", request, "required-field", "extension"},
		{"root-impact-request/invalid/no-files.json", request, "required-field", "files"},
		{"root-impact-request/invalid/missing-path.json", request, "required-field", "files[0].path"},
		{"root-impact-request/invalid/nested-path.json", request, "invalid-path", "files[0].path"},
		{"root-impact-request/invalid/duplicate-file.json", request, "duplicate-value", "files[1].path"},
		{"root-impact-request/invalid/unsorted-files.json", request, "invalid-order", "files[1].path"},
		{"root-impact-request/invalid/base-and-absent.json", request, "conflicting-field", "files[0].base"},
		{"root-impact-request/invalid/no-projects.json", request, "required-field", "files[0].projects"},
		{"root-impact-request/invalid/escaping-project.json", request, "invalid-path", "files[0].projects[0]"},
		{"root-impact-request/invalid/unsorted-projects.json", request, "invalid-order", "files[0].projects[1]"},
		{"root-impact-result/invalid/unknown-field.json", result, "parse-error", ""},
		{"root-impact-result/invalid/bad-version.json", result, "invalid-root-impact-version", "version"},
		{"root-impact-result/invalid/missing-extension.json", result, "required-field", "extension"},
		{"root-impact-result/invalid/no-files.json", result, "required-field", "files"},
		{"root-impact-result/invalid/nested-path.json", result, "invalid-path", "files[0].path"},
		{"root-impact-result/invalid/unattributed-with-projects.json", result, "conflicting-field", "files[0]"},
		{"root-impact-result/invalid/blank-reason.json", result, "required-field", "files[0].unattributed"},
		{"root-impact-result/invalid/long-reason.json", result, "limit-exceeded", "files[0].unattributed"},
		{"root-impact-result/invalid/duplicate-project.json", result, "duplicate-value", "files[0].projects[1]"},
		{"root-impact-result/invalid/unclean-project.json", result, "invalid-path", "files[0].projects[0]"},
	}
	covered := map[string]bool{}
	for _, tc := range cases {
		covered[tc.fixture] = true
		data, err := os.ReadFile(filepath.Join("fixtures", tc.fixture))
		if err != nil {
			t.Fatal(err)
		}
		errs := diag.Errors(tc.parse(data))
		if len(errs) != 1 || errs[0].Code != tc.code || errs[0].Field != tc.field {
			t.Errorf("%s: got %v, want one %s at %q", tc.fixture, errs, tc.code, tc.field)
		}
	}
	for _, shape := range []string{"root-impact-request", "root-impact-result"} {
		files, err := filepath.Glob(filepath.Join("fixtures", shape, "invalid", "*.json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if rel := strings.TrimPrefix(filepath.ToSlash(file), "fixtures/"); !covered[rel] {
				t.Errorf("invalid fixture %s names no reject branch", rel)
			}
		}
	}
}

func TestDrift_RootImpact(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "the-schemas-and-the-go-types-agree", "every-schema-matches-its-go-type")
	assertFieldParity(t, "RootImpactResult",
		jsonSchemaProperties(t, "schemas/root-impact.json"),
		goTypeJSONFields(t, RootImpactResult{}))
	assertFieldParity(t, "RootImpactRequest",
		jsonSchemaDefinitionProperties(t, "schemas/root-impact.json", "rootImpactRequest"),
		goTypeJSONFields(t, RootImpactRequest{}))
	assertFieldParity(t, "RootImpactQuery",
		jsonSchemaDefinitionProperties(t, "schemas/root-impact.json", "rootImpactQuery"),
		goTypeJSONFields(t, RootImpactQuery{}))
	assertFieldParity(t, "RootImpactAnswer",
		jsonSchemaDefinitionProperties(t, "schemas/root-impact.json", "rootImpactAnswer"),
		goTypeJSONFields(t, RootImpactAnswer{}))
}

// schemas/root-impact.json states the path grammars and the reason bound the
// validator applies.
func TestRootImpactSchemaAgreesWithTheValidator(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "the-schemas-and-the-go-types-agree", "schema-rules-agree-with-the-validator")
	var schema struct {
		Definitions struct {
			Path     struct{ Pattern string } `json:"path"`
			RootFile struct{ Pattern string } `json:"rootFile"`
			Answer   struct {
				Properties struct {
					Unattributed struct {
						MaxLength int `json:"maxLength"`
					} `json:"unattributed"`
				} `json:"properties"`
			} `json:"rootImpactAnswer"`
		} `json:"definitions"`
	}
	data, err := os.ReadFile("schemas/root-impact.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	if got := schema.Definitions.Path.Pattern; got != inputPathPattern {
		t.Errorf("schema path = %q, the validator applies %q", got, inputPathPattern)
	}
	if got, want := schema.Definitions.RootFile.Pattern, "^"+inputPathSegment+"$"; got != want {
		t.Errorf("schema root file = %q, the validator applies %q", got, want)
	}
	if got := schema.Definitions.Answer.Properties.Unattributed.MaxLength; got != maxRootImpactReasonBytes {
		t.Errorf("schema caps a reason at %d bytes, the validator at %d", got, maxRootImpactReasonBytes)
	}
}

func TestIsRootImpactInvocationMatchesOnlyTheReservedCall(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-reserved-call-exchanges-one-bounded-document", "only-the-reserved-call-is-claimed")
	if !IsRootImpactInvocation(RootImpactControlArgs()) {
		t.Fatalf("RootImpactControlArgs() = %q, which IsRootImpactInvocation rejects", RootImpactControlArgs())
	}
	for _, args := range [][]string{
		{RootImpactControlCommand}, {ProbeControlVerb}, ProbeControlArgs(), InputResolveControlArgs(),
		ToolchainResolveControlArgs(), {ProbeControlVerb, RootImpactControlCommand, "--json"}, nil,
	} {
		if IsRootImpactInvocation(args) {
			t.Errorf("IsRootImpactInvocation(%q) = true", args)
		}
	}
	for _, other := range []func([]string) bool{IsProbeInvocation, IsInputResolveInvocation, IsToolchainResolveInvocation} {
		if other(RootImpactControlArgs()) {
			t.Fatal("another control call claims the root-impact call")
		}
	}
	args := RootImpactControlArgs()
	args[0] = "mutated"
	if !IsRootImpactInvocation(RootImpactControlArgs()) {
		t.Fatal("RootImpactControlArgs() returned a shared slice a caller could poison")
	}
}

func TestServeRootImpactRoundTrip(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-reserved-call-exchanges-one-bounded-document", "one-bounded-document-each-way")
	var request bytes.Buffer
	if err := EncodeRootImpactRequest(&request, validRootImpactRequest()); err != nil {
		t.Fatal(err)
	}
	var seen RootImpactRequest
	var stdout bytes.Buffer
	handled, err := ServeRootImpact(RootImpactControlArgs(), &request, &stdout, func(r RootImpactRequest) (RootImpactResult, error) {
		seen = r
		r.Files[0].Projects[0] = "edited"
		answer := validRootImpactResult()
		answer.Version, answer.Extension = 0, ""
		return answer, nil
	})
	if !handled || err != nil {
		t.Fatalf("ServeRootImpact = (%v, %v), want (true, nil)", handled, err)
	}
	if seen.Files[0].Base == nil || string(seen.Files[0].Base) != "{\"lockfileVersion\":1}\n" {
		t.Fatalf("the base bytes did not survive the exchange: %q", seen.Files[0].Base)
	}
	result, diags := ParseAndValidateRootImpactResult(stdout.Bytes())
	if len(diags) != 0 {
		t.Fatalf("the core rejects the served answer: %v", diags)
	}
	if want := validRootImpactResult(); !reflect.DeepEqual(*result, want) {
		t.Fatalf("answer did not survive the exchange:\n got %+v\nwant %+v", *result, want)
	}
}

func TestServeRootImpactWritesNothingItCannotAnswer(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-reserved-call-exchanges-one-bounded-document", "nothing-is-written-on-failure")
	encoded := func() *bytes.Buffer {
		var request bytes.Buffer
		if err := EncodeRootImpactRequest(&request, validRootImpactRequest()); err != nil {
			t.Fatal(err)
		}
		return &request
	}
	for name, answer := range map[string]RootImpactFunc{
		"no answer function": nil,
		"an error":           func(RootImpactRequest) (RootImpactResult, error) { return RootImpactResult{}, errors.New("boom") },
		"an unasked project": func(RootImpactRequest) (RootImpactResult, error) {
			result := validRootImpactResult()
			result.Files[0].Projects = []string{"apps/api"}
			return result, nil
		},
	} {
		var stdout bytes.Buffer
		handled, err := ServeRootImpact(RootImpactControlArgs(), encoded(), &stdout, answer)
		if !handled || err == nil || stdout.Len() != 0 {
			t.Errorf("%s: ServeRootImpact = (%v, %v) and wrote %q, want a handled error and nothing written", name, handled, err, stdout.String())
		}
	}
	var stdout bytes.Buffer
	if handled, err := ServeRootImpact([]string{"build"}, strings.NewReader(""), &stdout, nil); handled || err != nil || stdout.Len() != 0 {
		t.Fatalf("ServeRootImpact claimed another call: (%v, %v) %q", handled, err, stdout.String())
	}
	if handled, err := ServeRootImpact(RootImpactControlArgs(), strings.NewReader(`{"version":2,"extension":"x","files":[]}`), &stdout,
		func(RootImpactRequest) (RootImpactResult, error) {
			t.Fatal("answered an invalid request")
			return RootImpactResult{}, nil
		}); !handled || err == nil {
		t.Fatalf("ServeRootImpact answered an invalid request: (%v, %v)", handled, err)
	}
	if err := EncodeRootImpactRequest(&bytes.Buffer{}, RootImpactRequest{Extension: "x"}); err == nil {
		t.Fatal("EncodeRootImpactRequest wrote a request the contract rejects")
	}
}
