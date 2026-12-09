package agentsession

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

const editChecksRequirement = "edit-checks"

// editPayload edits the Bash fixture into an edit of file by tool.
func editPayload(tool, member, file string) func(map[string]any) {
	return func(payload map[string]any) {
		payload["tool_name"] = tool
		payload["tool_input"] = map[string]any{member: file}
	}
}

// fakeFileChecks answers the checks of each file from table and records the
// files asked.
func fakeFileChecks(asked *[]string, table map[string]fileChecksData) func(context.Context, string, string) (fileChecksData, error) {
	return func(_ context.Context, _ string, file string) (fileChecksData, error) {
		*asked = append(*asked, file)
		return table[file], nil
	}
}

func TestAnEditAddsTheChecksOfTheFileOnce(t *testing.T) {
	spectest.Proves(t, sessionFeature, editChecksRequirement, "an-edit-adds-the-checks-of-the-file-once")
	h := newHarness(t)
	var asked []string
	decision := fileCheck{Key: "decision:decisions#sites-default-to-english", Line: "decision sites-default-to-english (decisions): sites/*/putnami.json /x equals \"en\", missing satisfied; putnami validate-workspace"}
	budget := fileCheck{Key: "requirement:go/work#budget", Line: "go/work#budget budget dispatch.throughput gte 50000; checks floor; putnami test --projects /go/work"}
	h.env.FileChecks = fakeFileChecks(&asked, map[string]fileChecksData{
		"sites/web/putnami.json": {Decisions: []fileCheck{decision}},
		"sites/app/putnami.json": {Decisions: []fileCheck{decision}},
		"go/work/work.go":        {Requirements: []fileCheck{budget}, Omitted: map[string]int{"requirements": 2}},
	})
	output := h.hook("claude-code", "post-tool-use-bash", claudeSession, editPayload("Edit", "file_path", filepath.Join(h.root, "sites/web/putnami.json")))
	if output == nil || output.HookSpecificOutput == nil || output.HookSpecificOutput.HookEventName != hookEventPostToolUse {
		t.Fatalf("output = %+v, want the checks as context", output)
	}
	want := "Checks that apply to sites/web/putnami.json (putnami context pack --files sites/web/putnami.json):\n- " + decision.Line
	if got := output.HookSpecificOutput.AdditionalContext; got != want {
		t.Errorf("context =\n%s\nwant\n%s", got, want)
	}
	// Another file the same decision binds gives it no second time.
	if output := h.hook("claude-code", "post-tool-use-bash", claudeSession, editPayload("Write", "file_path", "sites/app/putnami.json")); output != nil {
		t.Errorf("the decision was given twice: %+v", output.HookSpecificOutput)
	}
	output = h.hook("claude-code", "post-tool-use-bash", claudeSession, editPayload("MultiEdit", "file_path", filepath.Join(h.root, "go/work/work.go")))
	if output == nil || !strings.Contains(output.HookSpecificOutput.AdditionalContext, "- "+budget.Line+"\n- and 2 more: run putnami context pack --files go/work/work.go") {
		t.Errorf("output = %+v", output)
	}
	if strings.Join(asked, ",") != "sites/web/putnami.json,sites/app/putnami.json,go/work/work.go" {
		t.Errorf("asked = %v", asked)
	}
	// A plan tool still records the plan and asks no check.
	asked = nil
	if output := h.hook("claude-code", "post-tool-use-todo-write", claudeSession, nil); output != nil || len(asked) != 0 {
		t.Errorf("a plan tool gave %+v and asked %v", output, asked)
	}
}

func TestAnEditNoCheckBindsAddsNothing(t *testing.T) {
	spectest.Proves(t, sessionFeature, editChecksRequirement, "an-edit-no-check-binds-adds-nothing")
	h := newHarness(t)
	var asked []string
	h.env.FileChecks = fakeFileChecks(&asked, map[string]fileChecksData{})
	if output := h.hook("claude-code", "post-tool-use-bash", claudeSession, editPayload("Edit", "file_path", "README.md")); output != nil {
		t.Errorf("an unbound file gave %+v", output.HookSpecificOutput)
	}
	// A file outside the workspace asks nothing.
	if output := h.hook("claude-code", "post-tool-use-bash", claudeSession, editPayload("NotebookEdit", "notebook_path", "/elsewhere/n.ipynb")); output != nil {
		t.Errorf("an outside file gave %+v", output.HookSpecificOutput)
	}
	if strings.Join(asked, ",") != "README.md" {
		t.Errorf("asked = %v", asked)
	}
	// A CLI that fails adds nothing, and the hook still exits 0.
	h.env.FileChecks = func(context.Context, string, string) (fileChecksData, error) {
		return fileChecksData{}, errors.New("exit status 1")
	}
	if output := h.hook("claude-code", "post-tool-use-bash", claudeSession, editPayload("Edit", "file_path", "go/work/work.go")); output != nil {
		t.Errorf("a failing CLI gave %+v", output.HookSpecificOutput)
	}
	// Bash is no edit tool.
	asked = nil
	h.env.FileChecks = fakeFileChecks(&asked, nil)
	if output := h.hook("claude-code", "post-tool-use-bash", claudeSession, nil); output != nil || len(asked) != 0 {
		t.Errorf("Bash gave %+v and asked %v", output, asked)
	}
}

// The workspace CLI is the putnamiw of the root, asked for the JSON pack of
// the one file.
func TestWorkspaceFileChecksRunsTheWrapper(t *testing.T) {
	spectest.Proves(t, sessionFeature, editChecksRequirement, "an-edit-adds-the-checks-of-the-file-once")
	if runtime.GOOS == "windows" {
		t.Skip("the wrapper is a shell script")
	}
	root := t.TempDir()
	script := "#!/bin/sh\n[ \"$*\" = \"context pack --files a/b.go --output=json\" ] || exit 3\n" +
		`echo '{"ok":true,"data":{"decisions":[{"key":"decision:decisions#d","line":"decision d"}],"requirements":[],"boundaries":[]}}'` + "\n"
	if err := os.WriteFile(filepath.Join(root, "putnamiw"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := workspaceFileChecks(context.Background(), root, "a/b.go")
	if err != nil || len(data.Decisions) != 1 || data.Decisions[0].Key != "decision:decisions#d" {
		t.Fatalf("data = %+v, err %v", data, err)
	}
	if _, err := workspaceFileChecks(context.Background(), root, "other.go"); err == nil {
		t.Error("a failing CLI answered")
	}
	if err := os.WriteFile(filepath.Join(root, "putnamiw"), []byte("#!/bin/sh\necho not-json\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := workspaceFileChecks(context.Background(), root, "a/b.go"); err == nil {
		t.Error("an answer that is no JSON passed")
	}
}
