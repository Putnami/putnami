package docslinks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

// captureStdout runs fn with os.Stdout redirected to a file and returns what
// was written: the emitter binds to os.Stdout at emit time.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdout.jsonl")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = file
	defer func() {
		os.Stdout = original
		_ = file.Close()
	}()
	fn()
	_ = file.Sync()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func jobContext(root, project string, params pctx.Params) *pctx.Context {
	return &pctx.Context{
		WorkspaceRoot: root,
		Project:       pctx.Project{Name: project, Path: project, FullPath: filepath.Join(root, project)},
		Params:        params,
	}
}

func runJob(t *testing.T, ctx *pctx.Context) (string, map[string]any, string, error) {
	t.Helper()
	var status string
	var data map[string]any
	var err error
	out := captureStdout(t, func() {
		status, data, err = Job()(ctx, jsonl.NewForVersion(1), nil)
	})
	return status, data, out, err
}

func TestJobFailsOnABrokenLink(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "lib/README.md", "# Lib\n\nSee [the guide](doc/guide.md) and [usage](#usage).\n")

	status, data, out, err := runJob(t, jobContext(root, "lib", nil))
	if err != nil {
		t.Fatal(err)
	}
	if status != "FAILED" {
		t.Fatalf("status = %q, want FAILED", status)
	}
	summary, _ := data["lintSummary"].(map[string]any)
	if summary["errors"] != 2 {
		t.Fatalf("lintSummary = %v, want 2 errors", data["lintSummary"])
	}
	for _, want := range []string{`"lib/README.md"`, `"docs-links"`, "lint-errors", "2 broken documentation links in 1 file"} {
		if !strings.Contains(out, want) {
			t.Errorf("event stream lacks %s:\n%s", want, out)
		}
	}
}

func TestJobPassesAProjectWithoutBrokenLinks(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "lib/README.md", "# Lib\n\nSee [the guide](doc/guide.md#set-up).\n")
	writeFile(t, root, "lib/doc/guide.md", "# Guide\n\n## Set up\n")

	status, _, out, err := runJob(t, jobContext(root, "lib", nil))
	if err != nil || status != "OK" {
		t.Fatalf("status = %q, err = %v:\n%s", status, err, out)
	}
	if strings.Contains(out, "lint-errors") {
		t.Errorf("a clean run reports lint errors:\n%s", out)
	}
}

func TestJobSkipsWhenTurnedOff(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "lib/README.md", "[gone](gone.md)\n")

	status, _, _, err := runJob(t, jobContext(root, "lib", pctx.Params{Param: json.RawMessage("false")}))
	if err != nil || status != "SKIP" {
		t.Fatalf("status = %q, err = %v, want SKIP", status, err)
	}
}

func TestJobFailsWhenTheProjectCannotBeRead(t *testing.T) {
	status, _, _, err := runJob(t, jobContext(t.TempDir(), "absent", nil))
	if err == nil || status != "FAILED" {
		t.Fatalf("status = %q, err = %v, want FAILED with an error", status, err)
	}
}

// TestInputsKeyTheCandidateCutTheCheckReads pins the declaration a lint-docs
// task copies: its workspace port is the `git:**` input that holds the
// candidate cut the check reads, its runtime port hands Job that cut from its
// context, and its parameter port is the one Job reads.
func TestInputsKeyTheCandidateCutTheCheckReads(t *testing.T) {
	inputs := Inputs()
	repository := inputs["repository"]
	if repository.From != "workspace" || len(repository.Files) != 1 || repository.Files[0] != "git:**" {
		t.Errorf("repository port = %+v, want the workspace input git:**", repository)
	}
	if port, ok := inputs[Param]; !ok || port.From != "params" {
		t.Errorf("port %q = %+v, want the parameter Job reads", Param, port)
	}
	readme := inputs["readme"]
	if readme.From != "project" || len(readme.Files) != 1 || readme.Files[0] != "README.md" {
		t.Errorf("readme port = %+v, want the project input README.md", readme)
	}
	if port, ok := inputs["workspaceCandidateFiles"]; !ok || port.From != "runtime" {
		t.Errorf("workspaceCandidateFiles port = %+v, want the runtime input that hands Job the cut", port)
	}
	if len(inputs) != 4 {
		t.Errorf("Inputs() = %v, want the ports repository, readme, workspaceCandidateFiles and %s", inputs, Param)
	}
}

// The lint-docs task declares extensionPins none (ExtensionPins): moving the
// extension pins of the workspace root's putnami.workspace.json and
// putnami.lock.json leaves its answer as it was, a link to either file and a
// broken link beside them included.
func TestJobAnswersTheSameAcrossAPinMove(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "lib/README.md", "# Lib\n\nSee [the workspace](../putnami.workspace.json), [the lock](../putnami.lock.json) and [gone](gone.md).\n")
	answer := func(version string) string {
		t.Helper()
		writeFile(t, root, "putnami.workspace.json", `{"name":"w","extensions":{"@putnami/go":"`+version+`"}}`)
		writeFile(t, root, "putnami.lock.json", `{"version":5,"extensions":{"@putnami/go":{"version":"`+version+`","integrity":"sha256-`+version+`"}}}`)
		status, data, out, err := runJob(t, jobContext(root, "lib", nil))
		var events []string
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			var event map[string]any
			if json.Unmarshal([]byte(line), &event) == nil {
				delete(event, "time")
				encoded, _ := json.Marshal(event)
				events = append(events, string(encoded))
			}
		}
		encoded, _ := json.Marshal(data)
		return status + " " + string(encoded) + " " + strings.Join(events, "\n") + " " + func() string {
			if err != nil {
				return err.Error()
			}
			return ""
		}()
	}
	before := answer("0.6.3-20261208183955-f51578bc2")
	if !strings.Contains(before, "FAILED") {
		t.Fatalf("the fixture's broken link did not fail: %s", before)
	}
	if after := answer("0.7.0-20261211120000-0123456789a"); after != before {
		t.Errorf("a pin move changed the answer, so the check reads a pin its key does not hold:\nbefore: %s\nafter:  %s", before, after)
	}
}
