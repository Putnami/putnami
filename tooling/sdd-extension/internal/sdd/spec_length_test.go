package sdd

import (
	"path/filepath"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	featureproto "go.putnami.dev/protocol/features"
)

// longSpecDocument returns a spec of the feature whose prose holds words words,
// a multiple of 50, as outcomes of 50 words each.
func longSpecDocument(feature string, words int) string {
	outcome := `"` + strings.TrimSpace(strings.Repeat("word ", 50)) + `"`
	outcomes := strings.TrimSuffix(strings.Repeat(outcome+",", words/50), ",")
	return `{
  "protocolVersion": 1,
  "feature": "` + feature + `",
  "outcomes": [` + outcomes + `],
  "requirements": []
}`
}

func specLengthReport(t *testing.T, root string) SpecValidationReport {
	t.Helper()
	ws := specWorkspace(t)
	writeFixtureFile(t, filepath.Join(ws.Root, "app", "specs", "invoice.json"), longSpecDocument("billing/invoice-export", 600))
	if root != "" {
		writeFixtureFile(t, filepath.Join(ws.Root, featureproto.SpecLengthAllowanceFilename), root)
	}
	report, err := BuildSpecValidationResult(ws, Selection{})
	if err != nil {
		if data, ok := protocolcli.ResultData(err).(SpecValidationReport); ok {
			return data
		}
		t.Fatalf("specs validate: %v", err)
	}
	return report
}

func TestSpecsValidateBoundsSpecLengthThroughTheAllowance(t *testing.T) {
	unlisted := specLengthReport(t, "")
	finding, found := findDiagnostic(unlisted.Diagnostics, featureproto.ErrorCodeSpecTooLong)
	if unlisted.Valid || !found || finding.Field != "app/specs/invoice.json" {
		t.Fatalf("an unlisted 600-word spec was not refused: %+v", unlisted.Diagnostics)
	}

	listed := specLengthReport(t, `{"protocolVersion":1,"specs":{"app/specs/invoice.json":600}}`)
	if !listed.Valid {
		t.Fatalf("a spec within its allowance was refused: %+v", listed.Diagnostics)
	}

	invalid := specLengthReport(t, `{"protocolVersion":1,"specs":{"app/specs/invoice.json":400}}`)
	finding, found = findDiagnostic(invalid.Diagnostics, featureproto.ErrorCodeSpecTooLong)
	if invalid.Valid || !found || !strings.HasPrefix(finding.Field, featureproto.SpecLengthAllowanceFilename+"#") {
		t.Fatalf("an invalid allowance was not named: %+v", invalid.Diagnostics)
	}
}
