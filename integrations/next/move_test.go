package next

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/tooling/stacks/stackstest"
)

func TestARootAppMovesUnderApps(t *testing.T) {
	spectest.Proves(t, feature, "a-root-app-moves-under-apps", "the-adoption-task-moves-a-root-app-under-apps-and-a-dry-run-lists-it")
	root := t.TempDir()
	chatbot(t, root, ".")
	writeFile(t, root, "app/page.tsx", "export default function Page() { return null; }\n")
	writeFile(t, root, "tests/e2e/chat.test.ts", "// e2e\n")
	writeFile(t, root, "pnpm-workspace.yaml", "onlyBuiltDependencies:\n  - esbuild\n")
	writeFile(t, root, "README.md", "# chatbot\n")
	writeFile(t, root, "putnami.workspace.json", `{"name": "chatbot", "extensions": ["@putnami/next"]}`)
	writeFile(t, root, ".gitignore", "node_modules\n/.next/\n")
	writeFile(t, root, "putnami.ci.json", "{}")
	writeFile(t, root, "services/api/putnami.json", "{}")
	writeFile(t, root, "packages/ui/package.json", `{"name": "ui"}`)
	writeFile(t, root, "patches/next@16.2.10.patch", "")
	writeFile(t, root, "CODEOWNERS", "* @acme\n")
	writeFile(t, root, "renovate.json5", "{}")
	writeFile(t, root, "lefthook.toml", "")

	writeFile(t, root, "next-ext/putnami.extension.json", "{}")

	// A dry run reports the move and writes nothing.
	before := stackstest.Snapshot(t, root)
	emit, buf := emitter()
	status, _, err := RunAdoptRoot(&pctx.Context{WorkspaceRoot: root, Params: pctx.Params{"dryRun": json.RawMessage(`true`)}}, emit, nil)
	if err != nil || status != "OK" || !strings.Contains(buf.String(), "would move to apps/chatbot: app, next.config.ts, package.json, tests;") {
		t.Errorf("status %s, err %v, output %q", status, err, buf.String())
	}
	if changed := stackstest.Changed(t, root, before); len(changed) != 0 {
		t.Errorf("a dry run changed %v", changed)
	}

	// The task moves the app, whose project the sync then writes.
	emit, buf = emitter()
	if status, _, err := RunAdoptRoot(&pctx.Context{WorkspaceRoot: root}, emit, nil); err != nil || status != "OK" || !strings.Contains(buf.String(), "moved to apps/chatbot") {
		t.Fatalf("status %s, err %v, output %q", status, err, buf.String())
	}
	result, err := Sync(t.Context(), root, io.Discard)
	if err != nil || !reflect.DeepEqual(result.Written, []string{"apps/chatbot/putnami.json"}) {
		t.Fatalf("sync = %+v, %v", result, err)
	}
	for _, rel := range []string{"apps/chatbot/app/page.tsx", "apps/chatbot/tests/e2e/chat.test.ts", "apps/chatbot/next.config.ts", "apps/chatbot/.gitignore", "README.md", "pnpm-lock.yaml", "putnami.workspace.json", ".gitignore", "next-ext/putnami.extension.json", "putnami.ci.json", "services/api/putnami.json", "packages/ui/package.json", "patches/next@16.2.10.patch", "CODEOWNERS", "renovate.json5", "lefthook.toml"} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Errorf("%s: %v", rel, err)
		}
	}
	pkg, err := readRaw(filepath.Join(root, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"name": "chatbot-workspace", "private": true, "packageManager": "pnpm@12.17.0"}; !reflect.DeepEqual(pkg, want) {
		t.Errorf("root package.json = %v, want %v", pkg, want)
	}
	// The app is the pnpm workspace's member; every other line is kept.
	pnpm, _ := os.ReadFile(filepath.Join(root, "pnpm-workspace.yaml"))
	if want := "packages:\n  - apps/chatbot\nonlyBuiltDependencies:\n  - esbuild\n"; string(pnpm) != want {
		t.Errorf("pnpm-workspace.yaml = %q, want %q", pnpm, want)
	}

	// A second run has nothing to move.
	if lines, err := moveRootApp(root, false); err != nil || len(lines) != 0 {
		t.Errorf("a second run = %q, %v", lines, err)
	}
}

func TestARootAppKeepsItsRootFieldsAtTheRoot(t *testing.T) {
	spectest.Proves(t, feature, "a-root-app-moves-under-apps", "the-adoption-task-moves-a-root-app-under-apps-and-a-dry-run-lists-it")
	root := t.TempDir()
	writeFile(t, root, "package.json", `{"name": "@acme/Shop Front", "scripts": {"build": "next build && next-sitemap"}, "dependencies": {"next": "15.3.0"}, "overrides": {"react": "19.0.1"}, "engines": {"node": ">=20"}}`)
	writeFile(t, root, "next.config.js", "module.exports = {};\n")
	if _, err := moveRootApp(root, false); err != nil {
		t.Fatal(err)
	}
	pkg, err := readRaw(filepath.Join(root, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	// npm lists the app in workspaces; the root takes its overrides and
	// engines.
	if want := map[string]any{"name": "shop-front-workspace", "private": true, "workspaces": []any{"apps/shop-front"}, "overrides": map[string]any{"react": "19.0.1"}, "engines": map[string]any{"node": ">=20"}}; !reflect.DeepEqual(pkg, want) {
		t.Errorf("root package.json = %v, want %v", pkg, want)
	}
	// The app's package.json moves as it was, byte for byte.
	if data, _ := os.ReadFile(filepath.Join(root, "apps/shop-front/package.json")); !strings.Contains(string(data), `"next build && next-sitemap"`) {
		t.Errorf("the app's package.json was rewritten: %s", data)
	}
}

func TestTheMoveListsTheAppWhereItsManagerReadsMembers(t *testing.T) {
	spectest.Proves(t, feature, "a-root-app-moves-under-apps", "the-adoption-task-moves-a-root-app-under-apps-and-a-dry-run-lists-it")
	cases := map[string]struct {
		files map[string]string
		file  string
		want  string
	}{
		"pnpm after a document marker":  {map[string]string{"pnpm-lock.yaml": "", "pnpm-workspace.yaml": "# settings\n---\nonlyBuiltDependencies:\n  - esbuild\n"}, "pnpm-workspace.yaml", "# settings\n---\npackages:\n  - apps/shop\nonlyBuiltDependencies:\n  - esbuild\n"},
		"pnpm after a commented marker": {map[string]string{"pnpm-lock.yaml": "", "pnpm-workspace.yaml": "--- # settings\nonlyBuiltDependencies:\n  - esbuild\n"}, "pnpm-workspace.yaml", "--- # settings\npackages:\n  - apps/shop\nonlyBuiltDependencies:\n  - esbuild\n"},
		"pnpm without the file":         {map[string]string{"pnpm-lock.yaml": ""}, "pnpm-workspace.yaml", "packages:\n  - apps/shop\n"},
		"yarn gives the app a version":  {map[string]string{"yarn.lock": ""}, "apps/shop/package.json", "{\n  \"version\": \"0.0.0\",\"name\": \"shop\", \"scripts\": {\"build\": \"next build\"}, \"dependencies\": {\"next\": \"15.3.0\"}}"},
	}
	for name, c := range cases {
		root := t.TempDir()
		writeFile(t, root, "package.json", `{"name": "shop", "scripts": {"build": "next build"}, "dependencies": {"next": "15.3.0"}}`)
		writeFile(t, root, "next.config.js", "module.exports = {};\n")
		for rel, content := range c.files {
			writeFile(t, root, rel, content)
		}
		if _, err := moveRootApp(root, false); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, _ := os.ReadFile(filepath.Join(root, c.file)); string(got) != c.want {
			t.Errorf("%s: %s = %q, want %q", name, c.file, got, c.want)
		}
	}
}

func TestARootAppThatCannotMoveIsLeftAsItIs(t *testing.T) {
	spectest.Proves(t, feature, "a-root-app-moves-under-apps", "the-adoption-task-moves-a-root-app-under-apps-and-a-dry-run-lists-it")
	cases := map[string]struct {
		files map[string]string
		err   string
	}{
		"apps/<name> exists":         {map[string]string{"package.json": `{"name": "shop", "scripts": {"build": "next build"}, "dependencies": {"next": "15.3.0"}}`, "apps/shop/keep.txt": ""}, "apps/shop, which exists"},
		"a workspace root":           {map[string]string{"package.json": `{"name": "shop", "workspaces": ["packages/*"], "scripts": {"build": "next build"}, "dependencies": {"next": "15.3.0"}}`, "packages/ui/package.json": `{"name": "ui"}`}, "also the root of a npm workspace"},
		"a quoted pnpm packages key": {map[string]string{"package.json": `{"name": "shop", "scripts": {"build": "next build"}, "dependencies": {"next": "15.3.0"}}`, "pnpm-workspace.yaml": "\"packages\":\n  - libs/*\n"}, "names packages"},
		"a directive":                {map[string]string{"package.json": `{"name": "shop", "scripts": {"build": "next build"}, "dependencies": {"next": "15.3.0"}}`, "pnpm-lock.yaml": "", "pnpm-workspace.yaml": "%YAML 1.2\n---\nonlyBuiltDependencies: [esbuild]\n"}, "does not edit"},
		"a flow mapping":             {map[string]string{"package.json": `{"name": "shop", "scripts": {"build": "next build"}, "dependencies": {"next": "15.3.0"}}`, "pnpm-lock.yaml": "", "pnpm-workspace.yaml": "{onlyBuiltDependencies: [esbuild]}\n"}, "does not edit"},
		"a tagged document":          {map[string]string{"package.json": `{"name": "shop", "scripts": {"build": "next build"}, "dependencies": {"next": "15.3.0"}}`, "pnpm-lock.yaml": "", "pnpm-workspace.yaml": "--- !!map\nonlyBuiltDependencies: [esbuild]\n"}, "does not edit"},
		"a BOM before packages":      {map[string]string{"package.json": `{"name": "shop", "scripts": {"build": "next build"}, "dependencies": {"next": "15.3.0"}}`, "pnpm-lock.yaml": "", "pnpm-workspace.yaml": "\ufeff\"packages\": []\n"}, "names packages"},
		"no script":                  {map[string]string{"package.json": `{"name": "shop", "scripts": {"dev": "next dev"}, "dependencies": {"next": "15.3.0"}}`}, ""},
	}
	for name, c := range cases {
		root := t.TempDir()
		writeFile(t, root, "next.config.js", "module.exports = {};\n")
		for rel, content := range c.files {
			writeFile(t, root, rel, content)
		}
		before := stackstest.Snapshot(t, root)
		emit, buf := emitter()
		status, _, err := RunAdoptRoot(&pctx.Context{WorkspaceRoot: root}, emit, nil)
		if c.err == "" {
			if err != nil || status != "OK" {
				t.Errorf("%s: status %s, err %v", name, status, err)
			}
		} else if err == nil || status != "FAILED" || !strings.Contains(buf.String(), c.err) {
			t.Errorf("%s: status %s, err %v, output %q", name, status, err, buf.String())
		}
		if changed := stackstest.Changed(t, root, before); len(changed) != 0 {
			t.Errorf("%s: changed %v", name, changed)
		}
	}
}
