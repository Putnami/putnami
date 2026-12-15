package agentctx

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// writeFileChecksFixture writes a workspace with a root decision whose check
// reads sites/*/putnami.json, a site project, a work library whose feature
// holds an acceptance requirement its work_test.go proves, another its
// pool_test.go proves, and a budget its throughput_test.go measures, in a domain declared by a manifest of libs/, a
// directory that is no project, that imports from platform, and an other
// library no check binds.
func writeFileChecksFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(rel, content string) { writePathFile(t, root, rel, content) }
	write("putnami.workspace.json", `{"name":"fixture","includes":["sites/web","libs/work","libs/other"]}`)
	write("decisions/sites-default-to-english.json", `{
  "protocolVersion": 1,
  "id": "sites-default-to-english",
  "statement": "a site serves English by default",
  "settled": "2026-11-01",
  "settledBy": "owner",
  "check": {"kind": "json-value", "files": ["sites/*/putnami.json"], "pointer": "/i18n/defaultLocale", "rule": "equals", "value": "en", "whenMissing": "satisfied"}
}
`)
	write("sites/web/putnami.json", `{"name":"web"}`)
	write("sites/web/page.ts", "export const page = 1;\n")
	write("libs/work/putnami.json", `{"name":"work"}`)
	write("libs/work/go.mod", "module example/work\n\ngo 1.25\n")
	write("libs/work/work.go", "package work\n\nfunc Run() {}\n")
	write("libs/work/work_test.go", "package work\n\n// spectest.Proves(t, \"lib/work\", \"ordering\", \"results-keep-their-order\")\n")
	write("libs/work/pool_test.go", "package work\n\n// spectest.Proves(t, \"lib/work\", \"pooling\", \"workers-are-reused\")\n")
	write("libs/work/throughput_test.go", "package work\n\n// spectest.ObserveMeasurement(t, \"lib/work\", \"throughput-budget\", \"dispatch-sustains-the-floor\", m)\n")
	write("libs/work/putnami.features.json", `{
  "protocolVersion": 2,
  "namespace": "lib",
  "features": [
    {
      "id": "lib/work",
      "type": "feature",
      "name": "Work",
      "outcome": "Work runs in order within its budget",
      "owner": "lib",
      "target": "coded",
      "requirements": [
        {"id": "ordering", "stage": "coded", "evidenceKinds": ["attestation"], "verification": {"kind": "acceptance", "checks": ["results-keep-their-order"]}},
        {"id": "pooling", "stage": "coded", "evidenceKinds": ["attestation"], "verification": {"kind": "acceptance", "checks": ["workers-are-reused"]}},
        {"id": "throughput-budget", "stage": "coded", "evidenceKinds": ["attestation"], "verification": {"kind": "threshold", "checks": ["dispatch-sustains-the-floor"], "metric": "dispatch.throughput", "aggregation": "value", "operator": "gte", "target": 50000, "unit": "items-per-second", "window": {"kind": "invocation"}}}
      ]
    }
  ]
}
`)
	write("libs/putnami.architecture.json", `{
  "protocolVersion": 1,
  "domain": "work",
  "owner": "lib",
  "projects": ["/libs/work"],
  "exports": [],
  "imports": [{"id": "work.clock", "version": 1, "from": {"domain": "platform", "export": "platform.clock.v1"}, "as": "work.clock", "mode": "reference", "status": "active", "facts": ["now"]}]
}
`)
	write("libs/other/putnami.json", `{"name":"other"}`)
	write("libs/other/other.go", "package other\n")
	write("libs/other/other_test.go", "package other\n\n// \"results-keep-their-order\" is not a check of this project\n")
	workspace.InvalidateLoadCache(root)
	return root
}

func loadFileChecksFixture(t *testing.T) *workspacemodel.Workspace {
	t.Helper()
	ws, err := workspace.Load(writeFileChecksFixture(t))
	if err != nil {
		t.Fatalf("load fixture: %v", err)
	}
	return ws
}

func TestAFileADecisionCheckReadsListsTheDecision(t *testing.T) {
	spectest.Proves(t, "cli/context-discovery", "touched-file-checks", "a-file-a-decision-check-reads-lists-the-decision")
	checks := contextFileChecks(loadFileChecksFixture(t), []string{"sites/web/putnami.json"})
	if len(checks.Decisions) != 1 {
		t.Fatalf("decisions = %+v, want the one decision", checks.Decisions)
	}
	decision := checks.Decisions[0]
	if decision.ID != "sites-default-to-english" || decision.Registry != "decisions" || decision.Command != "putnami validate-workspace" {
		t.Errorf("decision = %+v", decision)
	}
	if decision.Check.Pointer != "/i18n/defaultLocale" || strings.Join(decision.Files, ",") != "sites/web/putnami.json" {
		t.Errorf("decision check = %+v, files %v", decision.Check, decision.Files)
	}
	if len(checks.Requirements) != 0 || len(checks.Boundaries) != 0 {
		t.Errorf("a site config listed %+v %+v", checks.Requirements, checks.Boundaries)
	}
	text := renderFileChecksText(t, checks)
	want := "- sites-default-to-english (decisions): sites/*/putnami.json /i18n/defaultLocale equals \"en\", missing satisfied\n"
	if !strings.Contains(text, "Decisions (putnami validate-workspace):\n"+want) {
		t.Errorf("text =\n%s", text)
	}
}

func TestAFileOfAFeatureListsItsRequirementsAndBudgets(t *testing.T) {
	spectest.Proves(t, "cli/context-discovery", "touched-file-checks", "a-file-of-a-feature-lists-its-requirements-and-budgets")
	checks := contextFileChecks(loadFileChecksFixture(t), []string{"libs/work/work.go"})
	if len(checks.Requirements) != 2 {
		t.Fatalf("requirements = %+v, want the budget and the ordering", checks.Requirements)
	}
	budget, ordering := checks.Requirements[0], checks.Requirements[1]
	if budget.Requirement != "throughput-budget" || budget.Budget == nil || budget.Budget.Target != 50000 || budget.Budget.Operator != "gte" {
		t.Errorf("budget = %+v", budget)
	}
	if ordering.Requirement != "ordering" || ordering.Budget != nil || strings.Join(ordering.Checks, ",") != "results-keep-their-order" {
		t.Errorf("ordering = %+v", ordering)
	}
	if ordering.Command != "putnami test --projects /libs/work" {
		t.Errorf("command = %q", ordering.Command)
	}
	if len(checks.Decisions) != 0 || len(checks.Boundaries) != 0 {
		t.Errorf("a source file listed %+v %+v", checks.Decisions, checks.Boundaries)
	}
	text := renderFileChecksText(t, checks)
	if !strings.Contains(text, "- lib/work#throughput-budget budget dispatch.throughput gte 50000 items-per-second; checks dispatch-sustains-the-floor; putnami test --projects /libs/work\n") {
		t.Errorf("text =\n%s", text)
	}

	// The dependency declaration of the work project crosses its domain's
	// boundary: the domain and what it may import are listed.
	boundary := contextFileChecks(loadFileChecksFixture(t), []string{"libs/work/go.mod"}).Boundaries
	if len(boundary) != 1 || boundary[0].Domain != "work" || boundary[0].Manifest != "libs/putnami.architecture.json" || strings.Join(boundary[0].Imports, ",") != "platform" {
		t.Errorf("boundaries = %+v", boundary)
	}
}

func TestAnUnrelatedFileListsNoCheck(t *testing.T) {
	spectest.Proves(t, "cli/context-discovery", "touched-file-checks", "an-unrelated-file-lists-no-check")
	root := writeFileChecksFixture(t)
	// A document of the work package is served by no test, unlike its source.
	write := func(rel, content string) { writePathFile(t, root, rel, content) }
	write("libs/work/README.md", "# Work\n")
	for _, file := range []string{"libs/other/other.go", "sites/web/page.ts", "README.md", "../outside.go", "libs/work/README.md"} {
		ws, err := workspace.Load(root)
		if err != nil {
			t.Fatal(err)
		}
		if checks := contextFileChecks(ws, []string{file}); !checks.Empty() {
			t.Errorf("%s listed %+v", file, checks)
		}
	}
	out, err := packTask(root, []string{"--files", "libs/other/other.go"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if out != "No decision, requirement, budget or architecture boundary applies to 1 file.\n" {
		t.Errorf("out = %q", out)
	}
	out, err = packTask(root, []string{"--files=sites/web/putnami.json,libs/work/work.go"}, "json")
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Data FileChecks `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &envelope); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if len(envelope.Data.Decisions) != 1 || len(envelope.Data.Requirements) != 2 || len(envelope.Data.Files) != 2 {
		t.Errorf("json data = %+v", envelope.Data)
	}
	for _, args := range [][]string{{"--files"}, {"--files", "a.go", "--task", "web-app"}, {"--files", "a.go", "--project", "/libs/work"}} {
		if _, err := packTask(root, args, ""); err == nil {
			t.Errorf("%v passed", args)
		}
	}
}

func TestTouchedFileChecksStayBounded(t *testing.T) {
	spectest.Proves(t, "cli/context-discovery", "touched-file-checks", "touched-file-checks-stay-bounded")
	root := t.TempDir()
	write := func(rel, content string) { writePathFile(t, root, rel, content) }
	write("putnami.workspace.json", `{"name":"fixture","includes":["libs/big"]}`)
	write("libs/big/putnami.json", `{"name":"big"}`)
	write("libs/big/big.go", "package big\n")
	var requirements, proofs []string
	for i := range 40 {
		requirements = append(requirements, fmt.Sprintf(`{"id": "r%02d", "stage": "coded", "evidenceKinds": ["attestation"], "verification": {"kind": "acceptance", "checks": ["c%02d-a", "c%02d-b", "c%02d-c", "c%02d-d", "c%02d-e"]}}`, i, i, i, i, i, i))
		proofs = append(proofs, fmt.Sprintf("// \"c%02d-a\" \"c%02d-b\" \"c%02d-c\" \"c%02d-d\" \"c%02d-e\"", i, i, i, i, i))
	}
	write("libs/big/putnami.features.json", `{"protocolVersion": 2, "namespace": "lib", "features": [{"id": "lib/big", "type": "feature", "name": "Big", "outcome": "Big", "owner": "lib", "target": "coded", "requirements": [`+strings.Join(requirements, ",")+`]}]}`)
	write("libs/big/big_test.go", "package big\n\n"+strings.Join(proofs, "\n")+"\n")
	for i := range 20 {
		write(fmt.Sprintf("decisions/d%02d.json", i), fmt.Sprintf(`{"protocolVersion": 1, "id": "d%02d", "statement": "s", "settled": "2026-11-01", "settledBy": "owner", "check": {"kind": "json-value", "files": ["libs/big/*.go"], "pointer": "/x", "rule": "equals", "value": "y"}}`, i))
	}
	workspace.InvalidateLoadCache(root)
	ws, err := workspace.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	checks := contextFileChecks(ws, []string{"libs/big/big.go"})
	if len(checks.Requirements) != fileChecksMaxRequirements || checks.Omitted["requirements"] != 30 {
		t.Errorf("requirements = %d, omitted %v", len(checks.Requirements), checks.Omitted)
	}
	if len(checks.Decisions) != fileChecksMaxDecisions || checks.Omitted["decisions"] != 12 {
		t.Errorf("decisions = %d, omitted %v", len(checks.Decisions), checks.Omitted)
	}
	text := renderFileChecksText(t, checks)
	if len(text) > 4096 {
		t.Errorf("text is %d bytes, want at most 4096:\n%s", len(text), text)
	}
	for _, want := range []string{"- and 30 more\n", "- and 12 more\n", "checks c00-a, c00-b, c00-c and 2 more;"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
}

func renderFileChecksText(t *testing.T, checks FileChecks) string {
	t.Helper()
	var b strings.Builder
	if err := renderFileChecks(&b, checks); err != nil {
		t.Fatal(err)
	}
	return b.String()
}
