package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
)

// The default output shows no warning of a passing task, so the step also
// publishes the review-only warnings as a summary every output shows: a
// workspace that runs the CLI alone reads the ways out. A registry whose every
// decision carries a check publishes no such summary.
func TestDecisionsValidateShowsReviewOnlyDecisionsInEveryOutput(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "settled-decisions-are-enforced", "a-review-only-decision-warns-with-its-ways-out")
	root := t.TempDir()
	writeFixture(t, filepath.Join(root, "app", "putnami.json"), `{"name":"app"}`)
	writeFixture(t, filepath.Join(root, "decisions.json"), `{"protocolVersion":1,"decisions":[
		{"id":"D-001","statement":"serverless workloads scale to zero","settled":"2026-09-03","settledBy":"owner",
		 "check":{"kind":"json-value","files":["**/infra/requirements.json"],"pointer":"/scaling/minInstances","rule":"equals","value":0}},
		{"id":"D-002","statement":"every pull request names what it deletes","settled":"2026-09-03","settledBy":"owner","reviewOnly":true}]}`)
	ctx := workspaceJobContext(root, []pctx.ProjectRef{{
		ID: "/app", Name: "app", Path: "app", FullPath: filepath.Join(root, "app"), Config: json.RawMessage(`{"name":"app"}`),
	}})

	outcome := runJob(t, runDecisionsValidate, ctx)
	if outcome.err != nil || outcome.status != "OK" {
		t.Fatalf("status = %q err = %v, want a review-only decision to pass", outcome.status, outcome.err)
	}
	visible := alwaysVisibleSummaries(t, outcome.stream)
	if len(visible) != 1 {
		t.Fatalf("always-visible summaries = %q, want one", visible)
	}
	for _, want := range []string{
		"decisions.json#D-002.reviewOnly: warning: decision D-002",
		"is review-only: no check holds it",
		"a json-value check in decisions.json",
		"delete it",
	} {
		if !strings.Contains(visible[0], want) {
			t.Errorf("visible summary %q does not say %q", visible[0], want)
		}
	}

	writeFixture(t, filepath.Join(root, "decisions.json"), `{"protocolVersion":1,"decisions":[
		{"id":"D-001","statement":"serverless workloads scale to zero","settled":"2026-09-03","settledBy":"owner",
		 "check":{"kind":"json-value","files":["**/infra/requirements.json"],"pointer":"/scaling/minInstances","rule":"equals","value":0}}]}`)
	checked := runJob(t, runDecisionsValidate, ctx)
	if checked.err != nil || len(alwaysVisibleSummaries(t, checked.stream)) != 0 || len(checked.diagnostics()) != 0 {
		t.Fatalf("a checked registry published %q and %+v (%v), want nothing", alwaysVisibleSummaries(t, checked.stream), checked.diagnostics(), checked.err)
	}
}

func alwaysVisibleSummaries(t *testing.T, stream string) []string {
	t.Helper()
	var found []string
	for _, line := range strings.Split(strings.TrimSpace(stream), "\n") {
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			continue
		}
		if event["type"] == "summary" && event["visibility"] == "always" {
			message, _ := event["message"].(string)
			found = append(found, message)
		}
	}
	return found
}
