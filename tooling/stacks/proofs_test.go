package stacks

import (
	"os"
	"path/filepath"
	"testing"

	readers "go.putnami.dev/evidence/readers"
	"go.putnami.dev/protocol/evidence"
)

func TestCheckNameReadsTheWordsOfACaseName(t *testing.T) {
	for name, want := range map[string]string{
		"testAPassedCaseProvesItsCheck":                       "a-passed-case-proves-its-check",
		"TestAPassedCaseProvesItsCheck":                       "a-passed-case-proves-its-check",
		"test_a_passed_case_proves_its_check":                 "a-passed-case-proves-its-check",
		"a-passed-case-proves-its-check":                      "a-passed-case-proves-its-check",
		"a passed case proves its check":                      "a-passed-case-proves-its-check",
		"aPassedCaseProvesItsCheck()":                         "a-passed-case-proves-its-check",
		"Acme.Billing.Tests.InvoiceTests.TestIssuesAnInvoice": "issues-an-invoice",
		"parseJSONFile":                                       "parse-json-file",
		"Acme.Tests.RoundsHalfUp(1.5)":                        "rounds-half-up-1-5",
		"rounds a total of 1.5 up":                            "rounds-a-total-of-1-5-up",
		"Acme.Tests.Rounds(value: 1.5)":                       "rounds-value-1-5",
		"test":                                                "test",
		"testing_is_kept":                                     "testing-is-kept",
		"":                                                    "",
		"()":                                                  "",
	} {
		if got := CheckName(name); got != want {
			t.Errorf("CheckName(%q) = %q, want %q", name, got, want)
		}
	}
}

func writeProject(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const billingFeatures = `{"$schema":"https://putnami.dev/schemas/putnami-features.json","protocolVersion":2,"namespace":"billing","features":[
 {"id":"billing/invoicing","type":"feature","name":"Invoicing","outcome":"Invoices are issued.","owner":"billing","target":"coded","requirements":[
  {"id":"issue","stage":"coded","evidenceKinds":["attestation"],"verification":{"kind":"acceptance","checks":["issues-an-invoice","voids-an-invoice"]}},
  {"id":"refund","stage":"coded","evidenceKinds":["attestation"],"verification":{"kind":"acceptance","checks":["refunds-an-invoice","voids-an-invoice"]}}]}]}`

func TestCaseProofsProveTheChecksTheirNamesAre(t *testing.T) {
	project := writeProject(t, map[string]string{"putnami.features.json": billingFeatures, "src/test/InvoiceTest.java": "class InvoiceTest {}"})
	passed := []PassedCase{
		{Format: "junit", Case: readers.TestCase{Name: "testIssuesAnInvoice", Classname: "InvoiceTest", File: "src/test/InvoiceTest.java"}},
		{Format: "junit", Case: readers.TestCase{Name: "issues_an_invoice", Classname: "OtherTest"}},
		{Format: "trx", Case: readers.TestCase{Name: "Acme.RefundTests.RefundsAnInvoice"}},
		{Format: "junit", Case: readers.TestCase{Name: "voidsAnInvoice"}},
		{Format: "junit", Case: readers.TestCase{Name: "anUnrelatedCase"}},
	}
	proofs, diags := CaseProofs(passed, project)
	if len(proofs) != 2 {
		t.Fatalf("proofs = %+v, want the issue and refund checks", proofs)
	}
	issue, refund := proofs[0], proofs[1]
	if issue.Requirement != "issue" || issue.Check != "issues-an-invoice" || issue.Subject.Path != "src/test/InvoiceTest.java" ||
		issue.Subject.Symbol != "InvoiceTest > testIssuesAnInvoice" || issue.Source.Format != "junit" {
		t.Errorf("issue proof = %+v", issue)
	}
	if refund.Requirement != "refund" || refund.Subject.Path != "putnami.features.json" || refund.Source.Format != "trx" {
		t.Errorf("refund proof = %+v: a case without a file of the project names the declaration", refund)
	}
	if len(diags) != 1 || diags[0].Code != CodeAmbiguousCheckName {
		t.Fatalf("diags = %v, want the ambiguous voids-an-invoice", diags)
	}
	if _, err := evidence.EncodeFragments(proofs); err != nil {
		t.Fatalf("the proofs do not encode: %v", err)
	}
}

func TestCaseProofsReadFeatureDocumentsAndRefuseNothingSilently(t *testing.T) {
	document := `{"$schema":"https://putnami.dev/schemas/putnami-feature.json","protocolVersion":2,"namespace":"billing","feature":
 {"id":"billing/ledger","type":"feature","name":"Ledger","outcome":"Entries balance.","owner":"billing","target":"coded","requirements":[
  {"id":"balance","stage":"coded","evidenceKinds":["attestation"],"verification":{"kind":"acceptance","checks":["entries-balance"]}}]}}`
	project := writeProject(t, map[string]string{"features/ledger.json": document, "features/broken.json": "{"})
	proofs, diags := CaseProofs([]PassedCase{{Format: "junit", Case: readers.TestCase{Name: "entriesBalance"}}}, project)
	if len(proofs) != 1 || proofs[0].Feature != "billing/ledger" || proofs[0].Subject.Path != "features/ledger.json" {
		t.Fatalf("proofs = %+v", proofs)
	}
	if len(diags) != 1 || diags[0].Field != "features/broken.json" {
		t.Fatalf("diags = %v, want the unreadable declaration named", diags)
	}
	if proofs, diags := CaseProofs([]PassedCase{{Format: "junit", Case: readers.TestCase{Name: "entriesBalance"}}}, t.TempDir()); proofs != nil || diags != nil {
		t.Fatalf("a project without declarations: %v %v", proofs, diags)
	}
}
