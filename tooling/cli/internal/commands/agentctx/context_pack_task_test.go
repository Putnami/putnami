package agentctx

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// taskFixturePage stands for a learning page: a heading and a body.
const taskFixturePage = "# Build a web app\n\nThe page an agent reads first.\n"

// writeTaskFixture writes a workspace whose web project depends on
// @putnami/web, which ships the task page web-app under node_modules, and on
// @putnami/application, which ships an AI.md and no task, with two installed
// skills; a lib project depends on no @putnami package.
func writeTaskFixture(t *testing.T, page string) string {
	t.Helper()
	root := t.TempDir()
	write := func(rel, content string) { writePathFile(t, root, rel, content) }
	write("putnami.workspace.json", `{"name":"fixture","includes":["apps/web","libs/lib"]}`)
	write("apps/web/putnami.json", `{"name":"web"}`)
	write("apps/web/package.json", `{"name":"web","dependencies":{"@putnami/application":"*","@putnami/web":"*"}}`)
	write("libs/lib/putnami.json", `{"name":"lib"}`)
	write("libs/lib/package.json", `{"name":"lib"}`)
	write("apps/web/node_modules/@putnami/web/AI.md", "web reference")
	write("apps/web/node_modules/@putnami/web/doc/build-a-web-app.md", page)
	write("apps/web/node_modules/@putnami/web/doc/routing.md", "not a task")
	write("apps/web/node_modules/@putnami/application/AI.md", "application reference")
	write(".agents/skills/putnami-add-page/SKILL.md", "---\nname: putnami-add-page\ndescription: Add a page\n---\n\n# Add a page\n")
	write(".agents/skills/putnami-add-table/SKILL.md", "---\nname: putnami-add-table\ndescription: \"Add a table\"\n---\n")
	workspace.InvalidateLoadCache(root)
	return root
}

// packTask runs `context pack` with args and returns what it printed and its
// error.
func packTask(root string, args []string, output string) (string, error) {
	return iox.CaptureStdout(func() error {
		return ContextPackCommandWith(root, args, output, fixtureVersion, ContextPackSelection{})
	})
}

func TestTaskPackPrintsThePageThenItsReferences(t *testing.T) {
	spectest.Proves(t, "cli/context-discovery", "task-pack", "task-pack-prints-the-page-then-its-references")
	root := writeTaskFixture(t, taskFixturePage)
	out, err := packTask(root, []string{"--task", "web-app", "--project", "web"}, "")
	if err != nil {
		t.Fatalf("context pack --task web-app: %v", err)
	}
	if !strings.HasPrefix(out, taskFixturePage) {
		t.Fatalf("the task pack does not start with the page:\n%s", out)
	}
	footer := strings.TrimPrefix(out, taskFixturePage)
	for _, want := range []string{
		"References of web (paths from the workspace root):",
		"- @putnami/application: apps/web/node_modules/@putnami/application/AI.md",
		"- @putnami/web: apps/web/node_modules/@putnami/web/AI.md",
		"guides under apps/web/node_modules/@putnami/web/doc/",
		"- Skills: .agents/skills/<name>/SKILL.md for putnami-add-page, putnami-add-table",
	} {
		if !strings.Contains(footer, want) {
			t.Errorf("the footer does not name %q:\n%s", want, footer)
		}
	}
	if strings.Contains(footer, "application/doc/") {
		t.Errorf("the footer names a doc/ directory the package does not ship:\n%s", footer)
	}
	if _, err := os.Stat(filepath.Join(root, ".putnami")); err == nil {
		t.Error("the task pack wrote under .putnami")
	}
}

func TestTaskPackStaysUnderItsBoundAndKeepsThePage(t *testing.T) {
	spectest.Proves(t, "cli/context-discovery", "task-pack", "task-pack-stays-under-its-bound-and-keeps-the-page")
	// A page that leaves no room for the whole footer: the footer is cut and
	// says so, the page stays whole.
	page := "# Long\n\n" + strings.Repeat("x", TaskPackMaxBytes-300) + "\n"
	root := writeTaskFixture(t, page)
	out, err := packTask(root, []string{"--task", "web-app", "--project", "web"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > TaskPackMaxBytes {
		t.Errorf("the task pack prints %d bytes, want at most %d", len(out), TaskPackMaxBytes)
	}
	if !strings.HasPrefix(out, page) {
		t.Fatal("the task pack cut the page")
	}
	if !strings.Contains(out, "more references: putnami context pack --project web") {
		t.Errorf("the cut footer does not say what it left out:\n%s", strings.TrimPrefix(out, page))
	}

	// A page over the bound alone is printed whole, never dropped.
	page = strings.Repeat("y", TaskPackMaxBytes+10) + "\n"
	root = writeTaskFixture(t, page)
	var warnings bytes.Buffer
	original := taskPackWarnings
	taskPackWarnings = &warnings
	t.Cleanup(func() { taskPackWarnings = original })
	out, err = packTask(root, []string{"--task", "web-app", "--project", "web"}, "")
	if !strings.HasPrefix(warnings.String(), "warning: apps/web/node_modules/@putnami/web/doc/build-a-web-app.md is ") {
		t.Errorf("a page over the bound warns %q, want a warning that names it", warnings.String())
	}
	if err != nil {
		t.Fatal(err)
	}
	if out != page {
		t.Errorf("a page over the bound prints %d bytes, want the page alone (%d bytes)", len(out), len(page))
	}
	report := ContextTaskPackOf(t, root, "web-app")
	if len(report.Warnings) != 1 || !strings.Contains(report.Warnings[0], "build-a-web-app.md is") || !strings.Contains(report.Warnings[0], "without its references") {
		t.Errorf("warnings = %q, want one that names the page over the bound", report.Warnings)
	}
}

// ContextTaskPackOf returns the task pack of task for the web project of the
// fixture at root.
func ContextTaskPackOf(t *testing.T, root, task string) taskPackReport {
	t.Helper()
	ws, err := workspace.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	report, err := contextTaskPack(ws, []string{"--project", "web"}, task)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func TestAnUnknownTaskListsTheTasksTheProjectShips(t *testing.T) {
	spectest.Proves(t, "cli/context-discovery", "task-pack", "an-unknown-task-lists-the-tasks-the-project-ships")
	root := writeTaskFixture(t, taskFixturePage)
	if _, err := packTask(root, []string{"--task", "--project", "web"}, ""); err == nil || !errors.Is(err, protocolcli.ErrUsage) || !strings.Contains(err.Error(), "--task needs a task name") {
		t.Errorf("--task without a name: err = %v, want a usage error", err)
	}
	for _, args := range [][]string{
		{"--task", "nope", "--project", "web"},
		{"--task", "nope"},
	} {
		_, err := packTask(root, args, "")
		if err == nil || !errors.Is(err, protocolcli.ErrNotFound) {
			t.Fatalf("context pack %v: err = %v, want a not-found error", args, err)
		}
		if !strings.Contains(err.Error(), "web-app") {
			t.Errorf("context pack %v: %q does not list the task web-app", args, err)
		}
	}
	_, err := packTask(root, []string{"--task", "web-app", "--project", "lib"}, "")
	if err == nil || !strings.Contains(err.Error(), "lib depends on no @putnami package") {
		t.Errorf("a project without @putnami packages: err = %v, want it to say so", err)
	}

	// Packages not installed: the error names the install.
	writePathFile(t, root, "putnami.workspace.json", `{"name":"fixture","includes":["apps/web","libs/lib","apps/bare","apps/old"]}`)
	writePathFile(t, root, "apps/bare/putnami.json", `{"name":"bare"}`)
	writePathFile(t, root, "apps/bare/package.json", `{"name":"bare","dependencies":{"@putnami/missing":"*"}}`)
	writePathFile(t, root, "apps/old/putnami.json", `{"name":"old"}`)
	writePathFile(t, root, "apps/old/package.json", `{"name":"old","dependencies":{"@putnami/web":"*"}}`)
	writePathFile(t, root, "apps/old/node_modules/@putnami/web/package.json", `{"name":"@putnami/web","version":"0.1.0"}`)
	writePathFile(t, root, "apps/old/node_modules/@putnami/web/AI.md", "old")
	workspace.InvalidateLoadCache(root)
	_, err = packTask(root, []string{"--task", "web-app", "--project", "bare"}, "")
	if err == nil || !strings.Contains(err.Error(), "are not installed") || protocolcli.SuggestedNext(err) != "putnami install" {
		t.Errorf("packages not installed: err = %v (next %q), want the install", err, protocolcli.SuggestedNext(err))
	}
	// An installed version without the page: the error names it and the upgrade.
	_, err = packTask(root, []string{"--task", "web-app", "--project", "old"}, "")
	if err == nil || !strings.Contains(err.Error(), "@putnami/web 0.1.0") || protocolcli.SuggestedNext(err) != "putnami upgrade" {
		t.Errorf("installed without the page: err = %v (next %q), want the version and the upgrade", err, protocolcli.SuggestedNext(err))
	}
}

func TestTaskPackSelectsTheOneProjectThatShipsTheTask(t *testing.T) {
	spectest.Proves(t, "cli/context-discovery", "task-pack", "task-pack-selects-the-one-project-that-ships-the-task")
	root := writeTaskFixture(t, taskFixturePage)
	out, err := packTask(root, []string{"--task", "web-app"}, "")
	if err != nil || !strings.HasPrefix(out, taskFixturePage) {
		t.Fatalf("context pack --task web-app without --project: %v\n%s", err, out)
	}

	writePathFile(t, root, "putnami.workspace.json", `{"name":"fixture","includes":["apps/web","apps/admin","libs/lib"]}`)
	writePathFile(t, root, "apps/admin/putnami.json", `{"name":"admin"}`)
	writePathFile(t, root, "apps/admin/package.json", `{"name":"admin","dependencies":{"@putnami/web":"*"}}`)
	writePathFile(t, root, "node_modules/@putnami/web/doc/build-a-web-app.md", taskFixturePage)
	workspace.InvalidateLoadCache(root)
	_, err = packTask(root, []string{"--task", "web-app"}, "")
	if err == nil || !errors.Is(err, protocolcli.ErrUsage) || !strings.Contains(err.Error(), "admin") || !strings.Contains(err.Error(), "--project") {
		t.Errorf("two projects ship the task: err = %v, want a usage error that names them and --project", err)
	}
}

func TestTaskPackJSONCarriesTheTaskTheSourcesAndTheContent(t *testing.T) {
	spectest.Proves(t, "cli/context-discovery", "task-pack", "task-pack-json-carries-the-task-the-sources-and-the-content")
	root := writeTaskFixture(t, taskFixturePage)
	text, err := packTask(root, []string{"--task", "web-app", "--project", "web"}, "")
	if err != nil {
		t.Fatal(err)
	}
	out, err := packTask(root, []string{"--task", "web-app", "--project", "web"}, "json")
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Command string         `json:"command"`
		Status  string         `json:"status"`
		Data    taskPackReport `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &envelope); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	if envelope.Command != "context pack" || envelope.Status != "success" {
		t.Fatalf("envelope = %s / %s", envelope.Command, envelope.Status)
	}
	want := taskPackReport{
		Task:    "web-app",
		Project: "/apps/web",
		Sources: []taskPackSource{{Path: "apps/web/node_modules/@putnami/web/doc/build-a-web-app.md", Bytes: len(taskFixturePage)}},
		Content: text,
	}
	got := envelope.Data
	if got.Task != want.Task || got.Project != want.Project || len(got.Sources) != 1 || got.Sources[0] != want.Sources[0] || got.Content != want.Content {
		t.Errorf("data = %+v, want %+v", got, want)
	}

	// Without --task the documents keep their contract.
	ids := printedPackIDs(t, printContextPack(t, root, nil, "json"))
	if strings.Join(ids, ",") != "/apps/web,/libs/lib" {
		t.Errorf("context pack without --task packs %v", ids)
	}
}
