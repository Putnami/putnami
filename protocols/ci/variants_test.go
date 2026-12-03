package ci

import (
	"bytes"
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
)

// variantsExample is the example of the issue that introduced pull-request
// variants: dev follows canary, reached by members only, and each pull
// request's channel is one instance beside it.
const variantsExample = `{
  "$schema": "https://putnami.dev/schemas/putnami-ci.json",
  "version": 3,
  "commands": ["lint", "test", "build"],
  "rules": [
    {"branches": "main", "publish": ["canary"]},
    {"pullRequests": true, "publish": ["pr-{number}"], "retain": "while-open"}
  ],
  "envs": {
    "dev": {
      "channel": "canary",
      "access": "members",
      "variants": {
        "pull-requests": { "channel": "pr-*", "routing": { "by": "host" } }
      },
      "workloads": [{ "select": ["sites/putnami.dev"], "domains": ["dev.putnami.dev"] }]
    },
    "prod": {
      "channel": "latest",
      "workloads": [{ "select": ["sites/putnami.dev"], "domains": ["putnami.dev"] }]
    }
  }
}`

func variantsDocument(variants map[string]Variant) Document {
	document := DefaultDocument()
	document.Envs = map[string]Environment{"dev": {Channel: "canary", Variants: variants}}
	return document
}

// A variant channel is a portable name or a non-empty prefix with one
// trailing wildcard; every other wildcard is refused, and so are two variants
// of one environment that can match one channel.
func TestVariantChannelPatternsAreValidated(t *testing.T) {
	spectest.Proves(t, "ci/ci-contract", "variants-route-pull-request-channels", "variant-channel-patterns-are-validated")
	document := mustParse(t, []byte(variantsExample))
	if findings := Validate(document); len(findings) != 0 {
		t.Fatalf("the issue example is refused: %v", findings)
	}
	canonical, err := CanonicalBytes(document)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"channel":"pr-*"`, `"access":"members"`, `"routing":{"by":"host"}`} {
		if !bytes.Contains(canonical, []byte(want)) {
			t.Fatalf("canonical form lost %s: %s", want, canonical)
		}
	}

	for _, channel := range []string{"pr-", "preview", "pr-*", "p*", strings.Repeat("a", 63) + "*"} {
		if findings := Validate(variantsDocument(map[string]Variant{"v": {Channel: channel}})); diag.HasErrors(findings) {
			t.Fatalf("valid variant channel %q refused: %v", channel, findings)
		}
	}
	for _, channel := range []string{"*", "*-pr", "pr-*-x", "pr-**", "pr*-*", "Pr-*", "-pr*", "pr-{number}*", "pr-{number}", strings.Repeat("a", 64) + "*"} {
		t.Run(channel, func(t *testing.T) {
			finding := findDiagnostic(t, Validate(variantsDocument(map[string]Variant{"v": {Channel: channel}})), "ci.invalid_channel")
			if finding.Field != "envs.dev.variants.v.channel" {
				t.Fatalf("finding field = %q", finding.Field)
			}
		})
	}
	assertCIDiagnostic(t, Validate(variantsDocument(map[string]Variant{"v": {}})), "ci.required")

	for name, pair := range map[string][2]string{
		"same name":        {"preview", "preview"},
		"name in pattern":  {"pr-7", "pr-*"},
		"same pattern":     {"pr-*", "pr-*"},
		"nested patterns":  {"pr-*", "pr-feature-*"},
		"shorter prefix":   {"p*", "pr-*"},
		"pattern and name": {"pr-*", "pr-x"},
	} {
		t.Run(name, func(t *testing.T) {
			findings := Validate(variantsDocument(map[string]Variant{"a": {Channel: pair[0]}, "b": {Channel: pair[1]}}))
			finding := findDiagnostic(t, findings, "ci.variant_overlap")
			if finding.Field != "envs.dev.variants.b.channel" || !strings.Contains(finding.Message, `"a"`) {
				t.Fatalf("finding = %#v", finding)
			}
		})
	}
	for name, pair := range map[string][2]string{
		"disjoint patterns": {"pr-*", "preview-*"},
		"name and pattern":  {"pr", "pr-*"},
		"two names":         {"pr-1", "pr-2"},
	} {
		t.Run(name, func(t *testing.T) {
			findings := Validate(variantsDocument(map[string]Variant{"a": {Channel: pair[0]}, "b": {Channel: pair[1]}}))
			if diag.HasErrors(findings) {
				t.Fatalf("disjoint variants refused: %v", findings)
			}
		})
	}
	// The same pattern in two environments is two instances, one in each.
	twoEnvs := DefaultDocument()
	twoEnvs.Envs = map[string]Environment{
		"dev":  {Variants: map[string]Variant{"pr": {Channel: "pr-*"}}},
		"demo": {Variants: map[string]Variant{"pr": {Channel: "pr-*"}}},
	}
	if findings := Validate(twoEnvs); diag.HasErrors(findings) {
		t.Fatalf("one pattern in two environments refused: %v", findings)
	}

	pattern := Variant{Channel: "pr-*"}
	for channel, want := range map[string]bool{"pr-7": true, "pr-feature": true, "pr-": false, "pr": false, "canary": false} {
		if got := pattern.Matches(channel); got != want {
			t.Fatalf("pr-* matches %q = %v, want %v", channel, got, want)
		}
	}
	if (Variant{Channel: "preview"}).Matches("preview-1") || !(Variant{Channel: "preview"}).Matches("preview") {
		t.Fatal("a named variant matches only its channel")
	}
}

// An environment's access is public, the default, or members.
func TestEnvironmentAccessIsValidated(t *testing.T) {
	spectest.Proves(t, "ci/ci-contract", "environments-declare-who-reaches-them", "environment-access-is-validated")
	for _, access := range []string{"", AccessPublic, AccessMembers} {
		document := DefaultDocument()
		document.Envs = map[string]Environment{"dev": {Channel: "canary", Access: access}}
		if findings := Validate(document); diag.HasErrors(findings) {
			t.Fatalf("access %q refused: %v", access, findings)
		}
		want := access
		if want == "" {
			want = AccessPublic
		}
		if got := document.Envs["dev"].EffectiveAccess(); got != want {
			t.Fatalf("EffectiveAccess(%q) = %q, want %q", access, got, want)
		}
	}
	for _, access := range []string{"private", "Members", "internal", " public"} {
		document := DefaultDocument()
		document.Envs = map[string]Environment{"dev": {Channel: "canary", Access: access}}
		finding := findDiagnostic(t, Validate(document), "ci.invalid_access")
		if finding.Field != "envs.dev.access" {
			t.Fatalf("finding field = %q", finding.Field)
		}
	}
	if _, err := Parse([]byte(strings.Replace(variantsExample, `"access": "members"`, `"access": true`, 1))); err == nil {
		t.Fatal("a non-string access parsed")
	}
}

// A variant instance never claims the environment's domains: Explain reports
// domains only for environments that follow the channel, and a second
// environment's variant on the same host as a rule raises no owner conflict.
func TestVariantInstancesClaimNoDomains(t *testing.T) {
	spectest.Proves(t, "ci/ci-contract", "variants-route-pull-request-channels", "variant-instances-claim-no-domains")
	document := mustParse(t, []byte(variantsExample))
	report, err := Explain(document, ExplainInput{Event: EventPullRequest, Branch: "feature", PullRequestNumber: 42})
	if err != nil {
		t.Fatal(err)
	}
	if report.Environments != nil || report.Domains != nil {
		t.Fatalf("a pull-request channel claims environments %v and domains %v", report.Environments, report.Domains)
	}
	if len(report.Variants["pr-42"]) != 1 {
		t.Fatalf("variants = %#v", report.Variants)
	}

	// prod declares the same pattern beside its own domains: each environment
	// owns its hosts, and no variant adds a claim.
	prod := document.Envs["prod"]
	prod.Variants = map[string]Variant{"pull-requests": {Channel: "pr-*"}}
	document.Envs["prod"] = prod
	for _, finding := range Validate(document) {
		if finding.Code == "ci.domain_owner" {
			t.Fatalf("a variant claims a domain: %v", finding)
		}
	}
	if warnings := InheritedDomainWarnings(document); len(warnings) != 0 {
		t.Fatalf("variants change the inherited domains warning: %v", warnings)
	}
}

// Explain lists, for each channel a rule advances, the variant instances it
// makes, and nothing for a channel no variant follows.
func TestExplainListsVariantInstances(t *testing.T) {
	spectest.Proves(t, "ci/ci-contract", "variants-route-pull-request-channels", "explain-lists-variant-instances")
	document := mustParse(t, []byte(variantsExample))
	document.Envs["demo"] = Environment{Variants: map[string]Variant{"previews": {Channel: "pr-*"}}}

	report, err := Explain(document, ExplainInput{Event: EventPullRequest, Branch: "feature", PullRequestNumber: 7})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]VariantInstance{"pr-7": {
		{Environment: "demo", Variant: "previews", Channel: "pr-*", Instance: "pr-7", Access: AccessPublic},
		{Environment: "dev", Variant: "pull-requests", Channel: "pr-*", Instance: "pr-7", Access: AccessMembers},
	}}
	if !reflect.DeepEqual(report.Variants, want) {
		t.Fatalf("variants = %#v, want %#v", report.Variants, want)
	}

	push, err := Explain(document, ExplainInput{Event: EventPush, Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if push.Variants != nil {
		t.Fatalf("canary makes variant instances: %#v", push.Variants)
	}
	if !reflect.DeepEqual(push.Environments, map[string][]string{"canary": {"dev"}}) {
		t.Fatalf("environments = %#v", push.Environments)
	}

	named := DefaultDocument()
	named.Rules = []Rule{{Branches: Globs{"main"}, Publish: Publish{Channels: []string{"preview"}}}}
	named.Envs = map[string]Environment{"dev": {Channel: "canary", Variants: map[string]Variant{"preview": {Channel: "preview"}}}}
	fixed, err := Explain(named, ExplainInput{Event: EventPush, Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if got := fixed.Variants["preview"]; len(got) != 1 || got[0].Instance != "preview" || got[0].Access != AccessPublic {
		t.Fatalf("a named variant's instance = %#v", got)
	}
}

// A variant never matches the main channel or a workload rule's channel of
// its environment: that channel would be followed twice.
func TestVariantsOverlapNoChannelOfTheirEnvironment(t *testing.T) {
	spectest.Proves(t, "ci/ci-contract", "variants-route-pull-request-channels", "variant-channel-patterns-are-validated")
	finding := findDiagnostic(t, Validate(variantsDocument(map[string]Variant{"c": {Channel: "c*"}})), "ci.variant_overlap")
	if finding.Field != "envs.dev.variants.c.channel" || !strings.Contains(finding.Message, `"canary"`) {
		t.Fatalf("finding = %#v", finding)
	}
	assertCIDiagnostic(t, Validate(variantsDocument(map[string]Variant{"same": {Channel: "canary"}})), "ci.variant_overlap")
	document := variantsDocument(map[string]Variant{"pr": {Channel: "pr-*"}})
	environment := document.Envs["dev"]
	environment.Workloads = []WorkloadRule{{Select: Selectors{"tag:api"}, Channel: "pr-main"}}
	document.Envs["dev"] = environment
	finding = findDiagnostic(t, Validate(document), "ci.variant_overlap")
	if !strings.Contains(finding.Message, "workloads[0]") {
		t.Fatalf("finding = %#v", finding)
	}
}

// An explicit public access and an absent one are one intent: one canonical
// form, one digest; members stays.
func TestPublicAccessIsCanonicallyAbsent(t *testing.T) {
	spectest.Proves(t, "ci/ci-contract", "environments-declare-who-reaches-them", "environment-access-is-validated")
	digests := map[string]string{}
	for _, access := range []string{"", AccessPublic, AccessMembers} {
		document := DefaultDocument()
		document.Envs = map[string]Environment{"dev": {Channel: "canary", Access: access}}
		digest, err := Digest(document)
		if err != nil {
			t.Fatal(err)
		}
		digests[access] = digest
	}
	if digests[""] != digests[AccessPublic] || digests[AccessMembers] == digests[""] {
		t.Fatalf("digests = %v", digests)
	}
}

// Without a pull-request number, Explain matches patterns against some pull
// request's channel and names the instance by the authored channel.
func TestExplainMatchesUnrenderedPullRequestChannels(t *testing.T) {
	spectest.Proves(t, "ci/ci-contract", "variants-route-pull-request-channels", "explain-lists-variant-instances")
	document := mustParse(t, []byte(variantsExample))
	report, err := Explain(document, ExplainInput{Event: EventPullRequest, Branch: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	instances := report.Variants["pr-"+PullRequestNumberPlaceholder]
	if len(instances) != 1 || instances[0].Instance != "pr-"+PullRequestNumberPlaceholder || instances[0].Environment != "dev" {
		t.Fatalf("variants = %#v", report.Variants)
	}
}

// Without a number, a pattern reaches a templated channel when some pull
// request makes a channel it matches, and a named variant never does.
func TestVariantReachesTemplatedChannels(t *testing.T) {
	spectest.Proves(t, "ci/ci-contract", "variants-route-pull-request-channels", "explain-lists-variant-instances")
	for pattern, want := range map[string]bool{
		"pr-*": true, "p*": true, "pr-1*": true, "pr-12*": true, "pr-1-*": true, "pr-1-x*": false, "pr-1-y*": false,
		"pr-0*": false, "pr-x*": false, "pr-1-x-y*": false, "q*": false, "pr-1": false,
	} {
		if got := variantReaches(Variant{Channel: pattern}, "pr-{number}-x"); got != want {
			t.Fatalf("%q reaches pr-{number}-x = %v, want %v", pattern, got, want)
		}
	}
	// Pull request 1 publishes pr-12-x, which pr-12-* matches; pr-02-*
	// needs a leading zero and pr-123-x* a longer suffix.
	for pattern, want := range map[string]bool{"pr-12-*": true, "pr-1*": true, "pr-02-*": false, "pr-12-x*": false, "pr-13-*": false} {
		if got := variantReaches(Variant{Channel: pattern}, "pr-{number}2-x"); got != want {
			t.Fatalf("%q reaches pr-{number}2-x = %v, want %v", pattern, got, want)
		}
	}
	if !variantReaches(Variant{Channel: "pr-*"}, "pr-7") || variantReaches(Variant{Channel: "pr-*"}, "canary") {
		t.Fatal("a rendered channel matches as Variant.Matches does")
	}
}

// The schema's variant channel pattern and access enum say what Validate says.
func TestSchemaMirrorsVariantsAndAccess(t *testing.T) {
	spectest.Proves(t, "ci/ci-contract", "variants-route-pull-request-channels", "variant-channel-patterns-are-validated")
	var schema struct {
		Defs struct {
			Environment struct {
				Properties struct {
					Access   struct{ Enum []string } `json:"access"`
					Variants struct {
						AdditionalProperties struct {
							Properties struct {
								Channel struct{ Pattern string } `json:"channel"`
							} `json:"properties"`
						} `json:"additionalProperties"`
					} `json:"variants"`
				} `json:"properties"`
			} `json:"environment"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(Schema(), &schema); err != nil {
		t.Fatal(err)
	}
	if got := schema.Defs.Environment.Properties.Access.Enum; !slices.Equal(got, []string{AccessPublic, AccessMembers}) {
		t.Fatalf("access enum = %v", got)
	}
	pattern := regexp.MustCompile(schema.Defs.Environment.Properties.Variants.AdditionalProperties.Properties.Channel.Pattern)
	for _, channel := range []string{"pr-", "preview", "pr-*", "p*", strings.Repeat("a", 63) + "*", "*", "*-pr", "pr-*-x", "pr-**", "pr*-*", "Pr-*", "-pr*", "pr-{number}*", "pr-{number}", strings.Repeat("a", 64) + "*", strings.Repeat("a", 64), strings.Repeat("a", 65)} {
		if got, want := pattern.MatchString(channel), validVariantChannel(channel); got != want {
			t.Fatalf("schema matches %q = %v, Validate accepts it = %v", channel, got, want)
		}
	}
}
