package next

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/tooling/stacks"
	"go.putnami.dev/tooling/stacks/stackstest"
)

const feature = "migration/next-adoption"

func stack(t *testing.T) stacks.Stack {
	t.Helper()
	s, err := Stack()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	stackstest.WriteFile(t, root, rel, content)
}

func readFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "chatbot", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// chatbot writes the chatbot fixture at dir under root, with its pnpm
// lockfile at the root.
func chatbot(t *testing.T, root, dir string) {
	t.Helper()
	writeFile(t, root, filepath.Join(dir, "package.json"), readFixture(t, "package.json"))
	writeFile(t, root, filepath.Join(dir, "next.config.ts"), readFixture(t, "next.config.ts"))
	writeFile(t, root, "pnpm-lock.yaml", "lockfileVersion: '9.0'\n")
}

func probe(t *testing.T, root string, paths ...string) wsproto.ProbeResult {
	t.Helper()
	s := stack(t)
	result, err := s.Probe(root, wsproto.ProbeRequest{Version: wsproto.ProbeProtocolVersion, Extension: s.Extension, Paths: paths})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func readProject(t *testing.T, root, dir string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, dir, wsproto.ConfigFilename))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestANextAppBecomesAnApplicationProject(t *testing.T) {
	spectest.Proves(t, feature, "apps-become-projects", "a-next-app-becomes-an-application-project")
	root := t.TempDir()
	chatbot(t, root, "apps/chatbot")
	writeFile(t, root, "apps/web/package.json", `{"name": "web", "scripts": {"build": "next build"}, "devDependencies": {"next": "^15.3.0"}}`)
	writeFile(t, root, "apps/web/next.config.mjs", "export default {};\n")
	// A package with a config but no next dependency, and one with next but
	// no config, are no apps.
	writeFile(t, root, "tools/fake/package.json", `{"name": "fake", "scripts": {"build": "tsc"}}`)
	writeFile(t, root, "tools/fake/next.config.js", "module.exports = {};\n")
	writeFile(t, root, "tools/lib/package.json", `{"name": "lib", "scripts": {"build": "tsc"}, "dependencies": {"next": "16.2.10"}}`)

	chatbot(t, root, "tools/testdata/chatbot")
	// An app with none of the scripts runs nothing: it is no project.
	writeFile(t, root, "apps/docs/package.json", `{"name": "docs", "scripts": {"dev": "next dev"}, "dependencies": {"next": "16.2.10"}}`)
	writeFile(t, root, "apps/docs/next.config.mjs", "export default {};\n")
	result := probe(t, root, "apps/chatbot", "apps/docs", "apps/web", "tools/fake", "tools/lib", "tools/testdata/chatbot")
	got := map[string]wsproto.ProbeProject{}
	for _, p := range result.Projects {
		got[p.Path] = p
	}
	if len(got) != 2 {
		t.Fatalf("projects = %+v, want the two apps", result.Projects)
	}
	app := got["apps/chatbot"]
	if app.SourceName != "chatbot" || !reflect.DeepEqual(app.Extensions, []string{ExtensionName}) || app.Type != "application" {
		t.Errorf("chatbot = %+v", app)
	}
	var meta stacks.Metadata
	if err := json.Unmarshal(app.Metadata, &meta); err != nil || !reflect.DeepEqual(slices.Sorted(slices.Values(meta.Tasks)), []string{"build", "test"}) {
		t.Errorf("chatbot metadata = %+v, %v: want the build and test scripts it has", meta, err)
	}
	// The sync writes no project for the app without scripts either.
	if result, err := Sync(t.Context(), root, io.Discard); err != nil || !reflect.DeepEqual(result.Written, []string{"apps/chatbot/putnami.json", "apps/web/putnami.json"}) {
		t.Errorf("sync = %+v, %v", result, err)
	}

	// A broken package.json beside a Next.js config is reported, and the
	// sync fails rather than reading it as an app that went away.
	writeFile(t, root, "apps/web/package.json", `{"name": `)
	if result := probe(t, root, "apps/web"); len(result.Projects) != 0 || len(result.Diagnostics) == 0 || result.Diagnostics[0].Code != CodeManifestInvalid {
		t.Errorf("probe of a broken manifest = %+v", result)
	}
	if _, err := Sync(t.Context(), root, io.Discard); err == nil || !strings.Contains(err.Error(), "apps/web/package.json") {
		t.Errorf("sync of a broken manifest: err = %v", err)
	}
	if web := got["apps/web"]; web.SourceName != "web" {
		t.Errorf("apps/web = %+v", web)
	}
}

func TestAProjectMovedToAnotherExtensionIsLeftAlone(t *testing.T) {
	spectest.Proves(t, feature, "moved-projects-are-left-alone", "a-directory-that-names-other-extensions-is-not-adopted")
	root := t.TempDir()
	chatbot(t, root, "apps/chatbot")
	writeFile(t, root, "apps/chatbot/putnami.json", `{"extensions": ["@putnami/typescript"]}`)
	if result := probe(t, root, "apps/chatbot"); len(result.Projects) != 0 {
		t.Errorf("projects = %+v, want none", result.Projects)
	}
	if result, err := Sync(t.Context(), root, io.Discard); err != nil || len(result.Written) != 0 {
		t.Errorf("sync = %+v, %v, want nothing written", result, err)
	}
}

func TestATaskRunsTheAppScriptWithItsPackageManager(t *testing.T) {
	spectest.Proves(t, feature, "tasks-run-the-app-scripts", "a-task-runs-the-app-script-with-its-package-manager")
	root := t.TempDir()
	chatbot(t, root, ".")
	var ran [][]string
	swapExec(t, func(dir, program string, args []string, stdout, _ io.Writer) error {
		ran = append(ran, append([]string{dir, program}, args...))
		_, _ = io.WriteString(stdout, "built\n")
		return nil
	})
	var out bytes.Buffer
	if err := runScript(root, "build", &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if want := [][]string{{root, "pnpm", "run", "build"}}; !reflect.DeepEqual(ran, want) || out.String() != "built\n" {
		t.Errorf("ran %v, output %q, want %v", ran, out.String(), want)
	}

	// A failing script fails the task with the command.
	swapExec(t, func(string, string, []string, io.Writer, io.Writer) error { return errors.New("exit status 1") })
	if err := runScript(root, "build", io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "pnpm run build") {
		t.Errorf("err = %v, want the failed pnpm run build", err)
	}

	// Each step of the profile runs the runtime command.
	for name, task := range stack(t).Profile.Tasks {
		if want := [][]string{{"{runtime}", RunScriptCommand, name}}; !reflect.DeepEqual(task.Steps, want) {
			t.Errorf("task %s steps = %v, want %v", name, task.Steps, want)
		}
	}
	if err := RunScript(nil, io.Discard, io.Discard); err == nil {
		t.Error("run-script without a script name passes")
	}
}

func TestAMissingScriptPassesWithNothingRun(t *testing.T) {
	spectest.Proves(t, feature, "a-missing-script-passes", "a-task-without-its-script-runs-nothing")
	root := t.TempDir()
	chatbot(t, root, ".")
	swapExec(t, func(string, string, []string, io.Writer, io.Writer) error {
		t.Error("a script the app lacks ran")
		return nil
	})
	var out bytes.Buffer
	if err := runScript(root, "lint", &out, io.Discard); err != nil || !strings.Contains(out.String(), "no lint script") {
		t.Errorf("err %v, output %q", err, out.String())
	}
}

func TestThePackageManagerComesFromTheAppFiles(t *testing.T) {
	spectest.Proves(t, feature, "package-manager-detected", "the-package-manager-comes-from-packagemanager-then-the-lockfile")
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"packageManager field", map[string]string{"app/package.json": `{"packageManager": "yarn@4.1.0"}`, "pnpm-lock.yaml": ""}, ManagerYarn},
		{"lockfile of the app", map[string]string{"app/package.json": `{}`, "app/bun.lock": ""}, ManagerBun},
		{"lockfile of the root", map[string]string{"app/package.json": `{}`, "pnpm-lock.yaml": ""}, ManagerPNPM},
		{"nothing", map[string]string{"app/package.json": `{}`}, ManagerNPM},
		{"above the workspace", map[string]string{"app/package.json": `{}`, "app/putnami.workspace.json": `{}`, "yarn.lock": ""}, ManagerNPM},
		{"packageManager above a lockfile", map[string]string{"app/package.json": `{}`, "app/package-lock.json": "", "package.json": `{"packageManager": "pnpm@10.0.0"}`}, ManagerPNPM},
	}
	for _, c := range cases {
		root := t.TempDir()
		for rel, content := range c.files {
			writeFile(t, root, rel, content)
		}
		if got := PackageManager(filepath.Join(root, "app")); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

func TestTheSyncWritesEachAppProject(t *testing.T) {
	spectest.Proves(t, feature, "sync-writes-the-app-project", "the-sync-writes-each-app-putnami-json")
	root := t.TempDir()
	chatbot(t, root, "apps/chatbot")
	writeFile(t, root, "node_modules/next/package.json", `{"name": "next"}`)
	writeFile(t, root, "node_modules/demo/next.config.js", "")
	// A fixture under testdata is no app.
	chatbot(t, root, "tools/testdata/chatbot")

	result, err := Sync(t.Context(), root, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result.Written, []string{"apps/chatbot/putnami.json"}) {
		t.Fatalf("written = %v", result.Written)
	}
	got := readProject(t, root, "apps/chatbot")
	want := map[string]any{
		"$schema":    stacks.ProjectSchema,
		"extensions": []any{ExtensionName},
		"tags":       []any{Tag},
		"disable":    map[string]any{"jobs": []any{"lint"}},
		"options":    map[string]any{ExtensionName: map[string]any{"filePatterns": []any{"../../pnpm-lock.yaml"}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("putnami.json = %v, want %v", got, want)
	}

	// A dry run that would add the lint job prints the diff and writes nothing.
	writeFile(t, root, "apps/chatbot/package.json", `{"name": "chatbot", "scripts": {"build": "next build", "lint": "biome check", "test": "playwright test"}, "dependencies": {"next": "16.2.10"}}`)
	before := stackstest.Snapshot(t, root)
	emit, buf := emitter()
	status, _, err := RunSync(&pctx.Context{WorkspaceRoot: root, Params: pctx.Params{"dryRun": json.RawMessage(`true`)}}, emit, nil)
	if err != nil || status != "OK" || !strings.Contains(buf.String(), "apps/chatbot/putnami.json would change") || !strings.Contains(buf.String(), `-    "jobs": ["lint"]`) {
		t.Errorf("status %s, err %v, output %s", status, err, buf.String())
	}
	if changed := stackstest.Changed(t, root, before); len(changed) != 0 {
		t.Errorf("a dry run changed %v", changed)
	}
}

func TestTheLastAppThatGoesIsRetracted(t *testing.T) {
	spectest.Proves(t, feature, "validate-fails-on-a-stale-project", "a-stale-app-project-fails-validate")
	root := t.TempDir()
	chatbot(t, root, "apps/chatbot")
	if _, err := Sync(t.Context(), root, io.Discard); err != nil {
		t.Fatal(err)
	}
	// The app moved to Putnami: its Next.js config is gone.
	if err := os.Remove(filepath.Join(root, "apps/chatbot/next.config.ts")); err != nil {
		t.Fatal(err)
	}
	emit, buf := emitter()
	if status, _, err := RunCheck(&pctx.Context{WorkspaceRoot: root}, emit, nil); err == nil || status != "FAILED" || !strings.Contains(buf.String(), "apps/chatbot/putnami.json no longer matches") {
		t.Errorf("validate: status %s, err %v, output %s", status, err, buf.String())
	}
	result, err := Sync(t.Context(), root, io.Discard)
	if err != nil || !reflect.DeepEqual(result.Retracted, []string{"apps/chatbot/putnami.json"}) {
		t.Fatalf("sync = %+v, %v", result, err)
	}
	if got := readProject(t, root, "apps/chatbot"); !reflect.DeepEqual(got, map[string]any{"$schema": stacks.ProjectSchema}) {
		t.Errorf("putnami.json = %v, want the extension, its tag, jobs and file patterns gone", got)
	}
}

func TestAStaleAppProjectFailsValidate(t *testing.T) {
	spectest.Proves(t, feature, "validate-fails-on-a-stale-project", "a-stale-app-project-fails-validate")
	root := t.TempDir()
	chatbot(t, root, "apps/chatbot")
	if _, err := Sync(t.Context(), root, io.Discard); err != nil {
		t.Fatal(err)
	}
	emit, _ := emitter()
	if status, _, err := RunCheck(&pctx.Context{WorkspaceRoot: root}, emit, nil); err != nil || status != "OK" {
		t.Fatalf("a current project: status %s, err %v", status, err)
	}
	writeFile(t, root, "apps/chatbot/package.json", `{"name": "chatbot", "scripts": {"build": "next build", "lint": "next lint"}, "dependencies": {"next": "16.2.10"}}`)
	emit, buf := emitter()
	status, _, err := RunCheck(&pctx.Context{WorkspaceRoot: root}, emit, nil)
	if err == nil || err.Error() != CodeSyncStale || status != "FAILED" || !strings.Contains(buf.String(), "apps/chatbot/putnami.json no longer matches") {
		t.Errorf("status %s, err %v, output %s", status, err, buf.String())
	}
}

func TestTheManifestConformsToTheStackCore(t *testing.T) {
	spectest.Proves(t, feature, "manifest-follows-the-profile", "the-manifest-conforms-to-the-stack-core")
	s := stack(t)
	if !s.Profile.Delegated {
		t.Fatal("the Next.js profile is delegated")
	}
	stackstest.CheckManifest(t, "putnami.extension.json", s)
	if markers := s.Profile.Markers; !reflect.DeepEqual(markers, ConfigFiles) {
		t.Errorf("markers = %v, want %v", markers, ConfigFiles)
	}
	if !slices.Equal(graphSync.Jobs, Tasks) {
		t.Errorf("the sync owns %v, want %v", graphSync.Jobs, Tasks)
	}
}

func swapExec(t *testing.T, fn func(dir, program string, args []string, stdout, stderr io.Writer) error) {
	t.Helper()
	previous := execCommand
	execCommand = fn
	t.Cleanup(func() { execCommand = previous })
}

// emitter is an emitter whose log and diagnostic messages go to the buffer.
func emitter() (*jsonl.Emitter, *strings.Builder) {
	var buf strings.Builder
	emit := jsonl.New()
	emit.Observe(func(message string) { buf.WriteString(message + "\n") })
	return emit, &buf
}

// The next plan and next migrate tasks run the engine's launcher, which the
// archive carries under tools/ and which is executable.
func TestTheEngineTasksRunTheShippedLauncher(t *testing.T) {
	data, err := os.ReadFile("putnami.extension.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Tasks map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	for task, verb := range map[string]string{"next-plan-exec": "plan", "next-migrate-exec": "migrate"} {
		got := m.Tasks[task]
		if got.Command != "{extensionRoot}/tools/bin/next" || !reflect.DeepEqual(got.Args, []string{verb}) {
			t.Errorf("task %s runs %s %v", task, got.Command, got.Args)
		}
	}
	info, err := os.Stat("tools/bin/next")
	if err != nil || info.Mode()&0o111 == 0 {
		t.Errorf("tools/bin/next: %v, mode %v: want an executable launcher", err, info)
	}
}

// The launcher runs the Bun the workspace pins in the packageManager of its
// root package.json, then the one on PATH, then the newest Putnami installed,
// by version.
func TestTheLauncherRunsTheWorkspaceBun(t *testing.T) {
	launcher, err := filepath.Abs("tools/bin/next")
	if err != nil {
		t.Fatal(err)
	}
	// PATH holds only the tools the launcher calls, and a bun when asked
	tools := t.TempDir()
	for _, name := range []string{"bash", "sed", "ls", "sort", "tail", "head", "dirname"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("the launcher needs %s: %v", name, err)
		}
		if err := os.Symlink(path, filepath.Join(tools, name)); err != nil {
			t.Fatal(err)
		}
	}
	fakeBun := func(path, name, version string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo " + version + "; else echo " + name + "; fi\n"
		if err := os.WriteFile(path, []byte(script), 0o755); err != nil { //nolint:gosec // an executable test double
			t.Fatal(err)
		}
	}
	home := t.TempDir()
	for _, version := range []string{"1.4.5", "1.9.0", "1.10.0"} {
		fakeBun(filepath.Join(home, "toolchains", "bun", "bun-"+version, "bun-linux-x64", "bun"), version, version)
	}
	onPath := t.TempDir()
	fakeBun(filepath.Join(onPath, "bun"), "path", "1.4.4")
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "package.json"), []byte(`{"packageManager": "bun@1.4.5"}`), 0o644); err != nil { //nolint:gosec // a test fixture
		t.Fatal(err)
	}
	run := func(path string) string {
		t.Helper()
		cmd := exec.Command(launcher, "plan")
		cmd.Dir = workspace
		cmd.Env = []string{"HOME=" + home, "PUTNAMI_HOME=" + home, "PATH=" + path}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("launcher: %v\n%s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	withBun := onPath + string(os.PathListSeparator) + tools
	if got := run(withBun); got != "1.4.5" {
		t.Errorf("with the pinned Bun installed, the launcher ran %q, want the pinned 1.4.5", got)
	}
	if err := os.RemoveAll(filepath.Join(home, "toolchains", "bun", "bun-1.4.5")); err != nil {
		t.Fatal(err)
	}
	if got := run(withBun); got != "path" {
		t.Errorf("without the pinned Bun, the launcher ran %q, want the Bun on PATH", got)
	}
	if got := run(tools); got != "1.10.0" {
		t.Errorf("without a Bun on PATH, the launcher ran %q, want the newest installed, 1.10.0", got)
	}
}
