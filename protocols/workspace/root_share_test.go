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

const (
	apiShareDigest = "ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb"
	webShareDigest = "3e23e8160039594a33894f6564e1b1348bbd7a0088d42c4acb73eeaed59c009d"
)

func validRootShareRequest() RootShareRequest {
	return RootShareRequest{
		Version:   RootShareProtocolVersion,
		Extension: "@putnami/typescript",
		Files: []RootShareQuery{
			{Path: "bun.lock", Content: []byte("{\"lockfileVersion\":1}\n"), Projects: []string{"apps/api", "apps/web"}},
			{Path: "yarn.lock", Projects: []string{"."}},
		},
	}
}

func validRootShareResult() RootShareResult {
	return RootShareResult{
		Version:   RootShareProtocolVersion,
		Extension: "@putnami/typescript",
		Files: []RootShareAnswer{
			{Path: "bun.lock", Shares: []RootShare{{Project: "apps/api", Digest: apiShareDigest}, {Project: "apps/web", Digest: webShareDigest}}},
			{Path: "yarn.lock", Unattributed: "@putnami/typescript does not share out yarn.lock"},
		},
	}
}

func TestRootShareValidDocumentsPass(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-root-share-answer-digests-what-each-project-installs", "a-root-share-request-and-result-are-validated")
	request, result := validRootShareRequest(), validRootShareResult()
	if diags := ValidateRootShareRequest(&request); len(diags) != 0 {
		t.Fatalf("valid request rejected: %v", diags)
	}
	if diags := ValidateRootShareResult(&result); len(diags) != 0 {
		t.Fatalf("valid result rejected: %v", diags)
	}
	if diags := ValidateRootShareAnswer(&request, &result); len(diags) != 0 {
		t.Fatalf("valid answer rejected: %v", diags)
	}
	if diags := ValidateRootShareRequest(nil); !hasDiagnosticCode(diags, "nil-request") {
		t.Fatalf("nil request accepted: %v", diags)
	}
	if diags := ValidateRootShareResult(nil); !hasDiagnosticCode(diags, "nil-result") {
		t.Fatalf("nil result accepted: %v", diags)
	}
	// A project the extension cannot attribute says why for itself, beside
	// the shares of the others.
	result.Files[0].Shares[1] = RootShare{Project: "apps/web", Unattributed: "bun.lock lists no workspace at apps/web"}
	if diags := append(ValidateRootShareResult(&result), ValidateRootShareAnswer(&request, &result)...); len(diags) != 0 {
		t.Fatalf("a share unattributed for its project rejected: %v", diags)
	}
}

// An answer either says why it cannot share the file out, and carries no
// share, or gives sorted shares, each with either a lowercase hex SHA-256
// digest or the reason it cannot give one.
func TestRootShareResultRejectsAMalformedAnswer(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-root-share-answer-digests-what-each-project-installs", "a-root-share-request-and-result-are-validated")
	cases := map[string]struct {
		edit  func(*RootShareResult)
		code  string
		field string
	}{
		"neither shares nor a reason": {func(r *RootShareResult) { r.Files[0].Shares = nil }, "required-field", "files[0].shares"},
		"a reason and shares": {func(r *RootShareResult) { r.Files[0].Unattributed = "bun.lock does not parse" },
			"conflicting-field", "files[0]"},
		"an uppercase digest":    {func(r *RootShareResult) { r.Files[0].Shares[0].Digest = strings.ToUpper(apiShareDigest) }, "invalid-digest", "files[0].shares[0].digest"},
		"a short digest":         {func(r *RootShareResult) { r.Files[0].Shares[1].Digest = webShareDigest[:63] }, "invalid-digest", "files[0].shares[1].digest"},
		"an unsorted share":      {func(r *RootShareResult) { r.Files[0].Shares[0].Project = "libs/ui" }, "invalid-order", "files[0].shares[1]"},
		"a project shared twice": {func(r *RootShareResult) { r.Files[0].Shares[1].Project = "apps/api" }, "duplicate-value", "files[0].shares[1]"},
		"a share with a digest and a reason": {func(r *RootShareResult) { r.Files[0].Shares[0].Unattributed = "no workspace at apps/api" },
			"conflicting-field", "files[0].shares[0]"},
		"a share with neither a digest nor a reason": {func(r *RootShareResult) { r.Files[0].Shares[0].Digest = "" },
			"required-field", "files[0].shares[0].digest"},
		"a share with a blank reason": {func(r *RootShareResult) { r.Files[0].Shares[1] = RootShare{Project: "apps/web", Unattributed: " \t"} },
			"required-field", "files[0].shares[1].unattributed"},
		"a share with a long reason": {func(r *RootShareResult) {
			r.Files[0].Shares[1] = RootShare{Project: "apps/web", Unattributed: strings.Repeat("x", maxRootImpactReasonBytes+1)}
		}, "limit-exceeded", "files[0].shares[1].unattributed"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			result := validRootShareResult()
			tc.edit(&result)
			errs := diag.Errors(ValidateRootShareResult(&result))
			if len(errs) != 1 || errs[0].Code != tc.code || errs[0].Field != tc.field {
				t.Fatalf("got %v, want one %s at %q", errs, tc.code, tc.field)
			}
		})
	}
}

// The content travels base64-encoded, an empty file omits it, and an
// unattributed answer omits its shares.
func TestRootShareWireForm(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-root-share-answer-digests-what-each-project-installs", "a-root-share-request-and-result-are-validated")
	data, err := json.Marshal(validRootShareRequest())
	if err != nil {
		t.Fatal(err)
	}
	want := `{"version":1,"extension":"@putnami/typescript","files":[` +
		`{"path":"bun.lock","content":"eyJsb2NrZmlsZVZlcnNpb24iOjF9Cg==","projects":["apps/api","apps/web"]},` +
		`{"path":"yarn.lock","projects":["."]}]}`
	if string(data) != want {
		t.Fatalf("request wire form:\n got %s\nwant %s", data, want)
	}
	data, err = json.Marshal(validRootShareResult())
	if err != nil {
		t.Fatal(err)
	}
	want = `{"version":1,"extension":"@putnami/typescript","files":[` +
		`{"path":"bun.lock","shares":[{"project":"apps/api","digest":"` + apiShareDigest + `"},{"project":"apps/web","digest":"` + webShareDigest + `"}]},` +
		`{"path":"yarn.lock","unattributed":"@putnami/typescript does not share out yarn.lock"}]}`
	if string(data) != want {
		t.Fatalf("result wire form:\n got %s\nwant %s", data, want)
	}
	data, err = json.Marshal(RootShare{Project: "apps/web", Unattributed: "no workspace at apps/web"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"project":"apps/web","unattributed":"no workspace at apps/web"}`; string(data) != want {
		t.Fatalf("unattributed share wire form:\n got %s\nwant %s", data, want)
	}
}

func TestRootShareAnswerMatchesItsRequest(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-root-share-answer-digests-what-each-project-installs", "a-root-share-answer-matches-its-request")
	request := validRootShareRequest()
	cases := map[string]struct {
		edit  func(*RootShareResult)
		field string
	}{
		"misrouted":      {func(r *RootShareResult) { r.Extension = "@putnami/go" }, "extension"},
		"missing answer": {func(r *RootShareResult) { r.Files = r.Files[:1] }, "files"},
		"other file":     {func(r *RootShareResult) { r.Files[0].Path = "package.json" }, "files[0].path"},
		"unasked project": {func(r *RootShareResult) {
			r.Files[0].Shares = append(r.Files[0].Shares, RootShare{Project: "libs/ui", Digest: apiShareDigest})
		}, "files[0].shares[2].project"},
		"missing project": {func(r *RootShareResult) { r.Files[0].Shares = r.Files[0].Shares[:1] }, "files[0].shares"},
		"an unattributed share for an unasked project": {func(r *RootShareResult) {
			r.Files[0].Shares = append(r.Files[0].Shares, RootShare{Project: "libs/ui", Unattributed: "no workspace at libs/ui"})
		}, "files[0].shares[2].project"},
		"shares for an unattributed file's projects": {func(r *RootShareResult) {
			r.Files[1] = RootShareAnswer{Path: "yarn.lock", Shares: []RootShare{{Project: "apps/web", Digest: webShareDigest}}}
		}, "files[1].shares[0].project"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			result := validRootShareResult()
			tc.edit(&result)
			diags := ValidateRootShareAnswer(&request, &result)
			found := false
			for _, d := range diags {
				found = found || d.Field == tc.field
			}
			if !found {
				t.Fatalf("answer accepted or reported elsewhere, want a diagnostic at %s: %v", tc.field, diags)
			}
		})
	}
	unattributed := validRootShareResult()
	unattributed.Files[0] = RootShareAnswer{Path: "bun.lock", Unattributed: "bun.lock does not parse"}
	if diags := ValidateRootShareAnswer(&request, &unattributed); len(diags) != 0 {
		t.Fatalf("an unattributed answer must give no share, yet it was rejected: %v", diags)
	}
	if diags := ValidateRootShareAnswer(nil, nil); !hasDiagnosticCode(diags, "nil-request") {
		t.Fatalf("nil request accepted: %v", diags)
	}
	if diags := ValidateRootShareAnswer(&request, nil); !hasDiagnosticCode(diags, "nil-result") {
		t.Fatalf("nil result accepted: %v", diags)
	}
}

func TestConformance_RootShareRequestFixtures(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-fixture-corpus-holds-every-shape", "every-fixture-gets-its-verdict")
	runShapeConformance(t, "root-share-request", func(b []byte) []diag.Diagnostic {
		_, d := ParseAndValidateRootShareRequest(b)
		return d
	})
}

func TestConformance_RootShareResultFixtures(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-fixture-corpus-holds-every-shape", "every-fixture-gets-its-verdict")
	runShapeConformance(t, "root-share-result", func(b []byte) []diag.Diagnostic {
		_, d := ParseAndValidateRootShareResult(b)
		return d
	})
}

// Each valid result fixture answers the valid request fixture of the same
// name.
func TestConformance_RootShareResultFixturesAnswerTheirRequest(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-fixture-corpus-holds-every-shape", "each-valid-result-fixture-answers-its-request")
	files, err := filepath.Glob("fixtures/root-share-result/valid/*.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no valid root-share result fixture")
	}
	for _, path := range files {
		t.Run(filepath.Base(path), func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("fixtures/root-share-request/valid", filepath.Base(path)))
			if err != nil {
				t.Fatalf("no request fixture of the same name: %v", err)
			}
			request, diags := ParseAndValidateRootShareRequest(data)
			if diag.HasErrors(diags) {
				t.Fatalf("request fixture rejected: %v", diags)
			}
			if data, err = os.ReadFile(path); err != nil {
				t.Fatal(err)
			}
			result, diags := ParseAndValidateRootShareResult(data)
			if diag.HasErrors(diags) {
				t.Fatalf("result fixture rejected: %v", diags)
			}
			if diags := ValidateRootShareAnswer(request, result); len(diags) != 0 {
				t.Fatalf("%s does not answer its request: %v", path, diags)
			}
		})
	}
}

// Each invalid fixture breaks one rule, which the code it reports names.
func TestRootShareInvalidFixturesFailForOneReason(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-fixture-corpus-holds-every-shape", "every-guarded-reject-branch-has-a-fixture")
	request := func(b []byte) []diag.Diagnostic { _, d := ParseAndValidateRootShareRequest(b); return d }
	result := func(b []byte) []diag.Diagnostic { _, d := ParseAndValidateRootShareResult(b); return d }
	cases := []struct {
		fixture string
		parse   func([]byte) []diag.Diagnostic
		code    string
		field   string
	}{
		{"root-share-request/invalid/unknown-field.json", request, "parse-error", ""},
		{"root-share-request/invalid/trailing-document.json", request, "parse-error", ""},
		{"root-share-request/invalid/content-not-base64.json", request, "parse-error", ""},
		{"root-share-request/invalid/bad-version.json", request, "invalid-root-share-version", "version"},
		{"root-share-request/invalid/missing-extension.json", request, "required-field", "extension"},
		{"root-share-request/invalid/no-files.json", request, "required-field", "files"},
		{"root-share-request/invalid/missing-path.json", request, "required-field", "files[0].path"},
		{"root-share-request/invalid/nested-path.json", request, "invalid-path", "files[0].path"},
		{"root-share-request/invalid/duplicate-file.json", request, "duplicate-value", "files[1].path"},
		{"root-share-request/invalid/unsorted-files.json", request, "invalid-order", "files[1].path"},
		{"root-share-request/invalid/no-projects.json", request, "required-field", "files[0].projects"},
		{"root-share-request/invalid/escaping-project.json", request, "invalid-path", "files[0].projects[0]"},
		{"root-share-request/invalid/unsorted-projects.json", request, "invalid-order", "files[0].projects[1]"},
		{"root-share-result/invalid/unknown-field.json", result, "parse-error", ""},
		{"root-share-result/invalid/bad-version.json", result, "invalid-root-share-version", "version"},
		{"root-share-result/invalid/missing-extension.json", result, "required-field", "extension"},
		{"root-share-result/invalid/no-files.json", result, "required-field", "files"},
		{"root-share-result/invalid/nested-path.json", result, "invalid-path", "files[0].path"},
		{"root-share-result/invalid/unattributed-with-shares.json", result, "conflicting-field", "files[0]"},
		{"root-share-result/invalid/blank-reason.json", result, "required-field", "files[0].unattributed"},
		{"root-share-result/invalid/long-reason.json", result, "limit-exceeded", "files[0].unattributed"},
		{"root-share-result/invalid/no-shares.json", result, "required-field", "files[0].shares"},
		{"root-share-result/invalid/duplicate-project.json", result, "duplicate-value", "files[0].shares[1]"},
		{"root-share-result/invalid/unsorted-projects.json", result, "invalid-order", "files[0].shares[1]"},
		{"root-share-result/invalid/unclean-project.json", result, "invalid-path", "files[0].shares[0]"},
		{"root-share-result/invalid/uppercase-digest.json", result, "invalid-digest", "files[0].shares[0].digest"},
		{"root-share-result/invalid/prefixed-digest.json", result, "invalid-digest", "files[0].shares[0].digest"},
		{"root-share-result/invalid/share-without-digest.json", result, "required-field", "files[0].shares[0].digest"},
		{"root-share-result/invalid/share-unattributed-with-digest.json", result, "conflicting-field", "files[0].shares[0]"},
		{"root-share-result/invalid/share-blank-reason.json", result, "required-field", "files[0].shares[0].unattributed"},
		{"root-share-result/invalid/share-long-reason.json", result, "limit-exceeded", "files[0].shares[0].unattributed"},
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
	for _, shape := range []string{"root-share-request", "root-share-result"} {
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

func TestDrift_RootShare(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "the-schemas-and-the-go-types-agree", "every-schema-matches-its-go-type")
	assertFieldParity(t, "RootShareResult",
		jsonSchemaProperties(t, "schemas/root-share.json"),
		goTypeJSONFields(t, RootShareResult{}))
	assertFieldParity(t, "RootShareRequest",
		jsonSchemaDefinitionProperties(t, "schemas/root-share.json", "rootShareRequest"),
		goTypeJSONFields(t, RootShareRequest{}))
	assertFieldParity(t, "RootShareQuery",
		jsonSchemaDefinitionProperties(t, "schemas/root-share.json", "rootShareQuery"),
		goTypeJSONFields(t, RootShareQuery{}))
	assertFieldParity(t, "RootShareAnswer",
		jsonSchemaDefinitionProperties(t, "schemas/root-share.json", "rootShareAnswer"),
		goTypeJSONFields(t, RootShareAnswer{}))
	assertFieldParity(t, "RootShare",
		jsonSchemaDefinitionProperties(t, "schemas/root-share.json", "rootShare"),
		goTypeJSONFields(t, RootShare{}))
}

// schemas/root-share.json states the path and digest grammars and the reason
// bound the validator applies.
func TestRootShareSchemaAgreesWithTheValidator(t *testing.T) {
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
			} `json:"rootShareAnswer"`
			Share struct {
				Properties struct {
					Digest       struct{ Pattern string } `json:"digest"`
					Unattributed struct {
						MaxLength int `json:"maxLength"`
					} `json:"unattributed"`
				} `json:"properties"`
			} `json:"rootShare"`
		} `json:"definitions"`
	}
	data, err := os.ReadFile("schemas/root-share.json")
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
	if got := schema.Definitions.Share.Properties.Unattributed.MaxLength; got != maxRootImpactReasonBytes {
		t.Errorf("schema caps a share's reason at %d bytes, the validator at %d", got, maxRootImpactReasonBytes)
	}
	if got := schema.Definitions.Share.Properties.Digest.Pattern; got != sha256HexPattern.String() {
		t.Errorf("schema digest = %q, the validator applies %q", got, sha256HexPattern)
	}
}

func TestIsRootShareInvocationMatchesOnlyTheReservedCall(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-reserved-call-exchanges-one-bounded-document", "only-the-reserved-call-is-claimed")
	if !IsRootShareInvocation(RootShareControlArgs()) {
		t.Fatalf("RootShareControlArgs() = %q, which IsRootShareInvocation rejects", RootShareControlArgs())
	}
	for _, args := range [][]string{
		{RootShareControlCommand}, {ProbeControlVerb}, ProbeControlArgs(), InputResolveControlArgs(),
		ToolchainResolveControlArgs(), RootImpactControlArgs(), {ProbeControlVerb, RootShareControlCommand, "--json"}, nil,
	} {
		if IsRootShareInvocation(args) {
			t.Errorf("IsRootShareInvocation(%q) = true", args)
		}
	}
	for _, other := range []func([]string) bool{IsProbeInvocation, IsInputResolveInvocation, IsToolchainResolveInvocation, IsRootImpactInvocation} {
		if other(RootShareControlArgs()) {
			t.Fatal("another control call claims the root-share call")
		}
	}
	args := RootShareControlArgs()
	args[0] = "mutated"
	if !IsRootShareInvocation(RootShareControlArgs()) {
		t.Fatal("RootShareControlArgs() returned a shared slice a caller could poison")
	}
}

func TestServeRootShareRoundTrip(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-reserved-call-exchanges-one-bounded-document", "one-bounded-document-each-way")
	var request bytes.Buffer
	if err := EncodeRootShareRequest(&request, validRootShareRequest()); err != nil {
		t.Fatal(err)
	}
	var seen RootShareRequest
	var stdout bytes.Buffer
	handled, err := ServeRootShare(RootShareControlArgs(), &request, &stdout, func(r RootShareRequest) (RootShareResult, error) {
		seen = r
		r.Files[0].Projects[0] = "edited"
		answer := validRootShareResult()
		answer.Version, answer.Extension = 0, ""
		return answer, nil
	})
	if !handled || err != nil {
		t.Fatalf("ServeRootShare = (%v, %v), want (true, nil)", handled, err)
	}
	if string(seen.Files[0].Content) != "{\"lockfileVersion\":1}\n" {
		t.Fatalf("the content did not survive the exchange: %q", seen.Files[0].Content)
	}
	result, diags := ParseAndValidateRootShareResult(stdout.Bytes())
	if len(diags) != 0 {
		t.Fatalf("the core rejects the served answer: %v", diags)
	}
	if want := validRootShareResult(); !reflect.DeepEqual(*result, want) {
		t.Fatalf("answer did not survive the exchange:\n got %+v\nwant %+v", *result, want)
	}
}

func TestServeRootShareWritesNothingItCannotAnswer(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-reserved-call-exchanges-one-bounded-document", "nothing-is-written-on-failure")
	encoded := func() *bytes.Buffer {
		var request bytes.Buffer
		if err := EncodeRootShareRequest(&request, validRootShareRequest()); err != nil {
			t.Fatal(err)
		}
		return &request
	}
	for name, answer := range map[string]RootShareFunc{
		"no answer function": nil,
		"an error":           func(RootShareRequest) (RootShareResult, error) { return RootShareResult{}, errors.New("boom") },
		"a missing share": func(RootShareRequest) (RootShareResult, error) {
			result := validRootShareResult()
			result.Files[0].Shares = result.Files[0].Shares[:1]
			return result, nil
		},
		"a malformed digest": func(RootShareRequest) (RootShareResult, error) {
			result := validRootShareResult()
			result.Files[0].Shares[0].Digest = "sha256:" + apiShareDigest
			return result, nil
		},
	} {
		var stdout bytes.Buffer
		handled, err := ServeRootShare(RootShareControlArgs(), encoded(), &stdout, answer)
		if !handled || err == nil || stdout.Len() != 0 {
			t.Errorf("%s: ServeRootShare = (%v, %v) and wrote %q, want a handled error and nothing written", name, handled, err, stdout.String())
		}
	}
	var stdout bytes.Buffer
	if handled, err := ServeRootShare([]string{"build"}, strings.NewReader(""), &stdout, nil); handled || err != nil || stdout.Len() != 0 {
		t.Fatalf("ServeRootShare claimed another call: (%v, %v) %q", handled, err, stdout.String())
	}
	if handled, err := ServeRootShare(RootShareControlArgs(), strings.NewReader(`{"version":2,"extension":"x","files":[]}`), &stdout,
		func(RootShareRequest) (RootShareResult, error) {
			t.Fatal("answered an invalid request")
			return RootShareResult{}, nil
		}); !handled || err == nil {
		t.Fatalf("ServeRootShare answered an invalid request: (%v, %v)", handled, err)
	}
	if handled, err := ServeRootShare(RootShareControlArgs(), strings.NewReader(""), &stdout, func(RootShareRequest) (RootShareResult, error) {
		t.Fatal("answered an empty document")
		return RootShareResult{}, nil
	}); !handled || err == nil {
		t.Fatalf("ServeRootShare answered an empty document: (%v, %v)", handled, err)
	}
	if err := EncodeRootShareRequest(&bytes.Buffer{}, RootShareRequest{Extension: "x"}); err == nil {
		t.Fatal("EncodeRootShareRequest wrote a request the contract rejects")
	}
	big := validRootShareRequest()
	big.Files[0].Content = bytes.Repeat([]byte("x"), MaxProbeDocumentBytes)
	if err := EncodeRootShareRequest(&bytes.Buffer{}, big); err == nil || !strings.Contains(err.Error(), "caps it at") {
		t.Fatalf("EncodeRootShareRequest wrote an oversized request: %v", err)
	}
}
