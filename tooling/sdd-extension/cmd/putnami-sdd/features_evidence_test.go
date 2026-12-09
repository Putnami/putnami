package main

import (
	"encoding/json"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
)

// features validate reads options.sdd.requirementEvidence from the job
// context, as the CLI writes it, so it judges the debt list as the gate does.
func TestFeaturesValidateReadsTheEvidenceDebtFromTheContext(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "requirements-carry-evidence", "a-proved-or-undeclared-debt-entry-fails")
	root, projects := featureWorkspace(t)
	ctx := wireContext(root, projects, wholeWorkspace(), nil)
	ctx.Workspace.Options = map[string]json.RawMessage{"sdd": json.RawMessage(`{"requirementEvidence":{"debt":["billing/no-such-feature#gone"]}}`)}

	out, _, code := runSubcommand(t, ctx, "features", "validate")
	if code == protocolcli.ExitSuccess || !strings.Contains(out, "sdd.unknown_evidence_debt") {
		t.Fatalf("features validate exited %d without the unknown entry:\n%s", code, out)
	}
}
