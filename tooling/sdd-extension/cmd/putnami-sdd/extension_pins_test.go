package main

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	runtimeproto "go.putnami.dev/protocol/runtime"
	pctx "go.putnami.dev/sdk/extension/context"
)

// TestAStepThatReadsNoPinAnswersTheSameAcrossAPinMove runs every job whose
// manifest task declares extensionPins none on one workspace twice, before
// and after a move of the extension pins of its putnami.workspace.json and
// putnami.lock.json, and asserts the same outcome: status, error, data and
// published diagnostics and summaries. The key of such a task holds neither
// pin, so a job that read one would replay a stale verdict.
func TestAStepThatReadsNoPinAnswersTheSameAcrossAPinMove(t *testing.T) {
	root := validationFixture(t, validInvoicingSpec)
	writeFixture(t, filepath.Join(root, "README.md"), "# Gate\n\nSee [billing](billing/putnami.json).\n")
	pins := func(version string) {
		writeFixture(t, filepath.Join(root, "putnami.workspace.json"),
			`{"name":"gate","includes":["billing","platform"],"extensions":{"@putnami/sdd":"`+version+`","@putnami/cloud":"`+version+`"}}`)
		writeFixture(t, filepath.Join(root, "putnami.lock.json"),
			`{"version":5,"extensions":{"@putnami/sdd":{"version":"`+version+`","integrity":"sha256-`+version+`"},"@putnami/cloud":{"version":"`+version+`","integrity":"sha256-`+version+`"}},"templates":{}}`)
	}
	pins("0.6.3-20261208183955-f51578bc2")
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.email=test@example.com", "-c", "user.name=test", "commit", "-qm", "fixture"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	members := []pctx.ProjectRef{
		{ID: "/billing", Name: "@acme/billing", Path: "billing", FullPath: filepath.Join(root, "billing"), Type: "library",
			Config: json.RawMessage(`{"name":"@acme/billing","type":"library"}`)},
		{ID: "/platform", Name: "@acme/platform", Path: "platform", FullPath: filepath.Join(root, "platform"), Type: "library",
			Config: json.RawMessage(`{"name":"@acme/platform","type":"library"}`)},
	}

	var jobs []string
	for _, task := range committedManifest(t).Tasks {
		if task.ReadsNoExtensionPin() && len(task.Args) == 1 {
			jobs = append(jobs, task.Args[0])
		}
	}
	sort.Strings(jobs)
	if len(jobs) == 0 {
		t.Fatal("no job declares extensionPins none")
	}
	handlers := commandHandlers()
	outcome := func(job string) string {
		t.Helper()
		ctx := workspaceJobContext(root, members)
		if job == "specs-validate" || job == "project-decisions-validate" {
			// A per-project step runs for its own project.
			ctx = projectJobContext(root, members...)
		}
		got := runJob(t, handlers[job], ctx)
		var b strings.Builder
		fmt.Fprintf(&b, "status=%s err=%v\n", got.status, got.err)
		data, _ := json.Marshal(got.data)
		fmt.Fprintf(&b, "data=%s\n", data)
		for _, event := range got.events {
			if event.Type == runtimeproto.EventDiagnostic || event.Type == runtimeproto.EventSummary {
				event.Time = ""
				line, _ := json.Marshal(event)
				fmt.Fprintf(&b, "%s\n", line)
			}
		}
		return b.String()
	}
	before := map[string]string{}
	for _, job := range jobs {
		before[job] = outcome(job)
	}
	for _, job := range jobs {
		t.Logf("%s: %s", job, strings.SplitN(before[job], "\n", 2)[0])
	}
	pins("0.7.0-20261211120000-0123456789a")
	for _, job := range jobs {
		if after := outcome(job); after != before[job] {
			t.Errorf("%s answers otherwise after a pin move, so it reads a pin its key does not hold:\nbefore:\n%s\nafter:\n%s", job, before[job], after)
		}
	}
}
