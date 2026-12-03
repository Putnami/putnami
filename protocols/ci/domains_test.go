package ci

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
)

// issueExample is the example of the issue that introduced per-environment
// domains: prod keeps the artifact's domains, staging serves no custom domain.
const issueExample = `{
  "$schema": "https://putnami.dev/schemas/putnami-ci.json",
  "version": 3,
  "commands": ["lint", "test", "build"],
  "rules": [{"branches": "main", "publish": ["canary"]}],
  "envs": {
    "prod": {
      "channel": "latest",
      "workloads": [{ "select": ["sites/putnami.dev"] }]
    },
    "staging": {
      "channel": "canary",
      "workloads": [{ "select": ["sites/putnami.dev"], "domains": [] }]
    }
  }
}`

// A rule's domains are intent: an absent member keeps the artifact's domains,
// an empty list means no custom domain, and both survive canonicalization with
// distinct digests.
func TestWorkloadDomainsAreValidated(t *testing.T) {
	spectest.Proves(t, "ci/ci-contract", "workload-rules-own-their-domains", "workload-domains-are-validated")
	document := mustParse(t, []byte(issueExample))
	if findings := Validate(document); len(findings) != 0 {
		t.Fatalf("the issue example is refused: %v", findings)
	}
	if _, set := document.Envs["prod"].Workloads[0].DomainOverride(); set {
		t.Fatal("an absent domains member reads as an override")
	}
	staging, set := document.Envs["staging"].Workloads[0].DomainOverride()
	if !set || staging == nil || len(staging) != 0 {
		t.Fatalf("staging domains = %#v, %v; want an empty override", staging, set)
	}
	canonical, err := CanonicalBytes(document)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(canonical, []byte(`"domains":[]`)) {
		t.Fatalf("canonical form dropped the empty override: %s", canonical)
	}
	withEmpty, err := Digest(document)
	if err != nil {
		t.Fatal(err)
	}
	document.Envs["staging"].Workloads[0].Domains = nil
	without, err := Digest(document)
	if err != nil {
		t.Fatal(err)
	}
	if withEmpty == without {
		t.Fatal("an empty domains override and an absent one share a digest")
	}

	for name, domains := range map[string][]string{
		"uppercase": {"Example.com"},
		"scheme":    {"https://example.com"},
		"port":      {"example.com:443"},
		"path":      {"example.com/app"},
		"wildcard":  {"*.example.com"},
		"one label": {"localhost"},
		"empty":     {""},
		"too long":  {strings.Repeat("a", 60) + "." + strings.Repeat("b", 60) + "." + strings.Repeat("c", 60) + "." + strings.Repeat("d", 60) + "." + strings.Repeat("e", 10) + ".com"},
		"hyphen":    {"-example.com"},
		"ipv4":      {"10.0.0.1"},
		"digit tld": {"example.123"},
		"254 bytes": {domainOfLength(254)},
	} {
		t.Run(name, func(t *testing.T) {
			assertCIDiagnostic(t, Validate(domainsDocument(map[string][]string{"prod": domains})), "ci.invalid_domain")
		})
	}
	assertCIDiagnostic(t, Validate(domainsDocument(map[string][]string{"prod": {"example.com", "example.com"}})), "ci.duplicate_domain")
	tooMany := make([]string, 0, MaxDomains+1)
	for index := range MaxDomains + 1 {
		tooMany = append(tooMany, "h"+strings.Repeat("x", index)+".example.com")
	}
	assertCIDiagnostic(t, Validate(domainsDocument(map[string][]string{"prod": tooMany})), "ci.too_many_entries")
	if findings := Validate(domainsDocument(map[string][]string{"prod": {"example.com", "www.example.com", "a-b.c0.example.io", "1.example.com", domainOfLength(MaxDomainBytes)}})); diag.HasErrors(findings) {
		t.Fatalf("valid domains refused: %v", findings)
	}
}

// A null domains member is not an array: it is refused at parse instead of
// reading as an absent member.
func TestNullWorkloadDomainsAreRefused(t *testing.T) {
	spectest.Proves(t, "ci/ci-contract", "workload-rules-own-their-domains", "workload-domains-are-validated")
	data := strings.Replace(issueExample, `"domains": []`, `"domains": null`, 1)
	_, findings := ParseWithDiagnostics([]byte(data))
	finding := findDiagnostic(t, findings, "ci.invalid_domain")
	if finding.Field != "envs.staging.workloads[0].domains" {
		t.Fatalf("finding field = %q", finding.Field)
	}
	if _, err := Parse([]byte(data)); err == nil {
		t.Fatal("Parse accepted domains: null")
	}
}

// Two environments that select the same workloads and set no domains both
// serve the artifact's domains. The document cannot refuse it, so a
// validating command warns, naming both environments and the selection.
func TestInheritedDomainsSharedAreWarned(t *testing.T) {
	spectest.Proves(t, "ci/ci-contract", "workload-rules-own-their-domains", "one-environment-owns-a-host")
	if findings := InheritedDomainWarnings(mustParse(t, []byte(issueExample))); len(findings) != 0 {
		t.Fatalf("the issue example warns: %v", findings)
	}
	shared := strings.Replace(issueExample, `, "domains": [] }`, ` }`, 1)
	findings := InheritedDomainWarnings(mustParse(t, []byte(shared)))
	if len(findings) != 1 || diag.HasErrors(findings) {
		t.Fatalf("findings = %#v; want one warning", findings)
	}
	warning := findings[0]
	if warning.Code != "ci.inherited_domains_shared" || warning.Field != "envs.staging.workloads[0]" {
		t.Fatalf("warning = %#v", warning)
	}
	for _, want := range []string{`"prod"`, `"staging"`, `"sites/putnami.dev"`} {
		if !strings.Contains(warning.Message, want) {
			t.Fatalf("message %q does not name %s", warning.Message, want)
		}
	}

	everything := DefaultDocument()
	everything.Envs = map[string]Environment{
		"dev":  {Channel: "canary"},
		"prod": {Channel: "latest", Workloads: []WorkloadRule{{Select: Selectors{"/sites/putnami.dev"}}}},
	}
	all := InheritedDomainWarnings(everything)
	if len(all) != 1 || all[0].Field != "envs.prod.workloads[0]" || !strings.Contains(all[0].Message, `"sites/putnami.dev"`) {
		t.Fatalf("an environment without rules shares every workload: %#v", all)
	}
	if findings := Validate(mustParse(t, []byte(shared))); len(findings) != 0 {
		t.Fatalf("Validate reports %v; the warning belongs to the validating command", findings)
	}
}

// One environment owns a host. The finding names the host and both
// environments, or both rules when the two claims come from one environment.
func TestOneEnvironmentOwnsAHost(t *testing.T) {
	spectest.Proves(t, "ci/ci-contract", "workload-rules-own-their-domains", "one-environment-owns-a-host")
	findings := Validate(domainsDocument(map[string][]string{
		"prod":    {"putnami.dev", "www.putnami.dev"},
		"staging": {"staging.putnami.dev", "putnami.dev"},
	}))
	owner := findDiagnostic(t, findings, "ci.domain_owner")
	if owner.Field != "envs.staging.workloads[0].domains[1]" {
		t.Fatalf("finding field = %q", owner.Field)
	}
	for _, want := range []string{`"putnami.dev"`, `"prod"`, `"staging"`} {
		if !strings.Contains(owner.Message, want) {
			t.Fatalf("message %q does not name %s", owner.Message, want)
		}
	}
	if count := countDiagnostics(findings, "ci.domain_owner"); count != 1 {
		t.Fatalf("domain_owner findings = %d; only putnami.dev is claimed twice", count)
	}

	sameEnvironment := DefaultDocument()
	sameEnvironment.Envs = map[string]Environment{"prod": {Workloads: []WorkloadRule{
		{Select: Selectors{"sites/a"}, Domains: &[]string{"example.com"}},
		{Select: Selectors{"sites/b"}, Domains: &[]string{"example.com"}},
	}}}
	rules := findDiagnostic(t, Validate(sameEnvironment), "ci.domain_owner")
	for _, want := range []string{`"example.com"`, "envs.prod.workloads[0]", "envs.prod.workloads[1]"} {
		if !strings.Contains(rules.Message, want) {
			t.Fatalf("message %q does not name %s", rules.Message, want)
		}
	}

	disjoint := domainsDocument(map[string][]string{"prod": {"putnami.dev"}, "staging": {"staging.putnami.dev"}, "dev": {}})
	if findings := Validate(disjoint); diag.HasErrors(findings) {
		t.Fatalf("disjoint hosts refused: %v", findings)
	}
}

// Explain lists, per environment a published channel reaches, the rules that
// replace the artifact's domains there.
func TestExplainListsWorkloadDomains(t *testing.T) {
	spectest.Proves(t, "ci/ci-contract", "workload-rules-own-their-domains", "explain-lists-workload-domains")
	document := mustParse(t, readFixture(t, "valid", "workspace.json"))
	push, err := Explain(document, ExplainInput{Event: EventPush, Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]WorkloadDomains{
		"prod":    {{Rule: 2, Select: Selectors{"tag:web"}, Domains: []string{"example.com", "www.example.com"}}},
		"staging": {{Rule: 0, Select: Selectors{"tag:web"}, Domains: []string{}}},
	}
	if !reflect.DeepEqual(push.Domains, want) {
		t.Fatalf("domains = %#v; want %#v", push.Domains, want)
	}
	release, err := Explain(document, ExplainInput{Event: EventPush, Branch: "release/2"})
	if err != nil {
		t.Fatal(err)
	}
	if release.Domains != nil {
		t.Fatalf("release push domains = %#v; no environment follows rc", release.Domains)
	}
	example, err := Explain(mustParse(t, []byte(issueExample)), ExplainInput{Event: EventPush, Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(example.Domains, map[string][]WorkloadDomains{
		"staging": {{Rule: 0, Select: Selectors{"sites/putnami.dev"}, Domains: []string{}}},
	}) {
		t.Fatalf("issue example domains = %#v", example.Domains)
	}
}

// domainsDocument declares one environment per entry, each with one rule that
// sets the given domains.
func domainsDocument(domains map[string][]string) Document {
	document := DefaultDocument()
	document.Envs = map[string]Environment{}
	for name, hosts := range domains {
		hosts := append([]string{}, hosts...)
		document.Envs[name] = Environment{Channel: "canary", Workloads: []WorkloadRule{
			{Select: Selectors{"sites/putnami.dev"}, Domains: &hosts},
		}}
	}
	return document
}

func findDiagnostic(t *testing.T, findings []diag.Diagnostic, code string) diag.Diagnostic {
	t.Helper()
	for _, finding := range findings {
		if finding.Code == code {
			return finding
		}
	}
	t.Fatalf("missing diagnostic %q in %#v", code, findings)
	return diag.Diagnostic{}
}

func countDiagnostics(findings []diag.Diagnostic, code string) int {
	count := 0
	for _, finding := range findings {
		if finding.Code == code {
			count++
		}
	}
	return count
}

// domainOfLength returns a valid host name of exactly length bytes.
func domainOfLength(length int) string {
	labels := []string{}
	remaining := length - len(".com")
	for remaining > 0 {
		size := min(63, remaining)
		if remaining-size == 1 {
			size--
		}
		labels = append(labels, strings.Repeat("a", size))
		remaining -= size + 1
	}
	return strings.Join(labels, ".") + ".com"
}
