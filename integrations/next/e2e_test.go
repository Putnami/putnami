package next

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/tooling/stacks/stackstest"
)

const e2eCheck = "the-adoption-keeps-the-e2e-suite-at-the-root-and-moves-its-script"

func TestTheAdoptionKeepsThePlaywrightSuiteAtTheRootAndMovesItsScript(t *testing.T) {
	spectest.Proves(t, feature, "the-e2e-suite-stays-at-the-root", e2eCheck)
	root := t.TempDir()
	appPackage := `{
  "name": "chatbot",
  "packageManager": "pnpm@12.17.0",
  "scripts": {
    "dev": "next dev --turbo",
    "build": "next build",
    "start": "next start",
    "test": "export PLAYWRIGHT=True && pnpm exec playwright test",
    "report": "pnpm playwright show-report"
  },
  "dependencies": {"next": "16.2.10", "dotenv": "16.4.5"},
  "devDependencies": {"@playwright/test": "1.50.0", "typescript": "5.9.3"}
}
`
	writeFile(t, root, "package.json", appPackage)
	writeFile(t, root, "next.config.ts", "export default {};\n")
	writeFile(t, root, "pnpm-lock.yaml", "")
	writeFile(t, root, "app/page.tsx", "export default function Page() { return null; }\n")
	writeFile(t, root, "playwright.config.ts", "export default defineConfig({\n  testDir: \"./tests\",\n  webServer: { command: \"pnpm dev\" },\n});\n")
	writeFile(t, root, "tests/e2e/chat.test.ts", "import \"dotenv/config\";\nimport { test } from \"@playwright/test\";\n")

	// A dry run says what would move and writes nothing.
	before := stackstest.Snapshot(t, root)
	emit, buf := emitter()
	if status, _, err := RunAdoptRoot(&pctx.Context{WorkspaceRoot: root, Params: pctx.Params{"dryRun": json.RawMessage(`true`)}}, emit, nil); err != nil || status != "OK" ||
		!strings.Contains(buf.String(), "the end-to-end suite stays at the root, out of the app: playwright.config.ts, tests, and the scripts that run it would move to the root package.json (report, test)") {
		t.Fatalf("status %s, err %v, output %q", status, err, buf.String())
	}
	if changed := stackstest.Changed(t, root, before); len(changed) != 0 {
		t.Errorf("a dry run changed %v", changed)
	}

	lines, err := moveRootApp(root, false)
	if err != nil || len(lines) != 1 || !strings.Contains(lines[0], "moved to apps/chatbot: app, next.config.ts, package.json;") {
		t.Fatalf("%q, %v", lines, err)
	}
	for _, rel := range []string{"playwright.config.ts", "tests/e2e/chat.test.ts", "apps/chatbot/app/page.tsx"} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Errorf("%s: %v", rel, err)
		}
	}
	// The root runs the suite, with the tool it needs, and starts the app
	// the suite's web server command names.
	pkg, err := readRaw(filepath.Join(root, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	wantScripts := map[string]any{
		"test":   "export PLAYWRIGHT=True && pnpm exec playwright test",
		"report": "pnpm playwright show-report",
		"dev":    "pnpm --dir apps/chatbot run dev",
		"build":  "pnpm --dir apps/chatbot run build",
		"start":  "pnpm --dir apps/chatbot run start",
	}
	if !reflect.DeepEqual(pkg["scripts"], wantScripts) || !reflect.DeepEqual(pkg["devDependencies"], map[string]any{"@playwright/test": "1.50.0", "dotenv": "16.4.5"}) {
		t.Errorf("root package.json = %v", pkg)
	}
	// The app's package.json loses only the suite's script, so its own test
	// task runs nothing.
	data, _ := os.ReadFile(filepath.Join(root, "apps/chatbot/package.json"))
	want := strings.Replace(appPackage, ",\n    \"test\": \"export PLAYWRIGHT=True && pnpm exec playwright test\",\n    \"report\": \"pnpm playwright show-report\"", "", 1)
	if string(data) != want {
		t.Errorf("apps/chatbot/package.json = %s, want %s", data, want)
	}
	app, ok, err := ReadApp(root, "apps/chatbot")
	if err != nil || !ok || !reflect.DeepEqual(app.Scripts, []string{"build"}) {
		t.Errorf("app = %+v, %v, %v, want build alone", app, ok, err)
	}
}

func TestTheAdoptionKeepsTheCypressSuiteAtTheRoot(t *testing.T) {
	spectest.Proves(t, feature, "the-e2e-suite-stays-at-the-root", e2eCheck)
	root := t.TempDir()
	writeFile(t, root, "package.json", `{"name": "shop", "scripts": {"e2e": "cypress run", "build": "next build", "dev": "next dev"}, "dependencies": {"next": "15.3.0", "cypress": "14.0.0"}}`)
	writeFile(t, root, "next.config.js", "module.exports = {};\n")
	writeFile(t, root, "package-lock.json", "{}")
	writeFile(t, root, "cypress.config.ts", "export default {};\n")
	writeFile(t, root, "cypress/e2e/home.cy.ts", "// e2e\n")
	writeFile(t, root, "tests/unit.test.ts", "// unit\n")
	if _, err := moveRootApp(root, false); err != nil {
		t.Fatal(err)
	}
	// Only the Cypress suite stays: tests/ is the app's.
	for _, rel := range []string{"cypress.config.ts", "cypress/e2e/home.cy.ts", "apps/shop/tests/unit.test.ts"} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Errorf("%s: %v", rel, err)
		}
	}
	pkg, err := readRaw(filepath.Join(root, "package.json"))
	want := map[string]any{"e2e": "cypress run", "build": "npm run build --workspace apps/shop", "dev": "npm run dev --workspace apps/shop"}
	if err != nil || !reflect.DeepEqual(pkg["scripts"], want) || !reflect.DeepEqual(pkg["devDependencies"], map[string]any{"cypress": "14.0.0"}) {
		t.Errorf("root package.json = %v, %v", pkg, err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "apps/shop/package.json"))
	if want := `{"name": "shop", "scripts": {"build": "next build", "dev": "next dev"}, "dependencies": {"next": "15.3.0", "cypress": "14.0.0"}}`; string(data) != want {
		t.Errorf("apps/shop/package.json = %s", data)
	}
}

func TestAnAppWithoutAnE2EConfigMovesItsTests(t *testing.T) {
	spectest.Proves(t, feature, "the-e2e-suite-stays-at-the-root", e2eCheck)
	root := t.TempDir()
	writeFile(t, root, "package.json", `{"name": "shop", "scripts": {"build": "next build", "test": "vitest"}, "dependencies": {"next": "15.3.0"}}`)
	writeFile(t, root, "next.config.js", "module.exports = {};\n")
	writeFile(t, root, "tests/unit.test.ts", "// unit\n")
	if _, err := moveRootApp(root, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "apps/shop/tests/unit.test.ts")); err != nil {
		t.Errorf("tests/ did not move with the app: %v", err)
	}
	pkg, _ := readRaw(filepath.Join(root, "package.json"))
	if pkg["scripts"] != nil {
		t.Errorf("root package.json = %v, want no scripts", pkg)
	}
}

func TestASuiteTheMoveCannotTellApartStopsIt(t *testing.T) {
	spectest.Proves(t, feature, "the-e2e-suite-stays-at-the-root", e2eCheck)
	const config = "playwright.config.ts"
	cases := map[string]struct {
		files map[string]string
		err   string
	}{
		"a testDir in a workspace package":               {map[string]string{config: `export default { testDir: "./packages/e2e/tests" };`, "packages/e2e/tests/a.spec.ts": "", "packages/e2e/package.json": `{"name": "e2e"}`}, "lies in packages, which stays at the root"},
		"a testDir in a shared folder with no free name": {map[string]string{config: `export default { testDir: "./tests/e2e" };`, "tests/e2e/a.spec.ts": "", "tests/unit/b.test.ts": "", "e2e/notes.md": "", "tests-e2e/notes.md": ""}, "neither e2e nor tests-e2e is free"},
		"no testDir":                         {map[string]string{config: `export default { testDir: path.join(__dirname, "e2e") };`, "e2e/a.spec.ts": ""}, "names no testDir the move can read"},
		"a script that also runs unit tests": {map[string]string{config: `export default { testDir: "e2e" };`, "e2e/a.spec.ts": "", "package.json": `{"name": "shop", "scripts": {"build": "next build", "test": "vitest run && playwright test"}, "dependencies": {"next": "15.3.0"}}`}, "beside another command (vitest run)"},
		"a helper that starts the server":    {map[string]string{config: `export default { testDir: "e2e" };`, "e2e/a.spec.ts": "", "package.json": `{"name": "shop", "scripts": {"build": "next build", "e2e": "start-server-and-test dev 3000 'playwright test'"}, "dependencies": {"next": "15.3.0"}}`}, "beside another command"},
		"a template literal testDir":         {map[string]string{config: "export default { testDir: `${__dirname}/e2e` };", "e2e/a.spec.ts": ""}, "names no testDir the move can read"},
		"a testDir that is not there":        {map[string]string{config: `export default { testDir: "./specs" };`}, "names no testDir the move can read"},
		"a run in the background":            {map[string]string{config: `export default { testDir: "e2e" };`, "e2e/a.spec.ts": "", "package.json": `{"name": "shop", "scripts": {"build": "next build", "test": "playwright test & vitest run"}, "dependencies": {"next": "15.3.0"}}`}, "beside another command (vitest run)"},
		"a hook of the suite's script":       {map[string]string{config: `export default { testDir: "e2e" };`, "e2e/a.spec.ts": "", "package.json": `{"name": "shop", "scripts": {"build": "next build", "pretest": "pnpm db:seed", "test": "playwright test"}, "dependencies": {"next": "15.3.0"}}`}, "has a pretest hook"},
	}
	for name, c := range cases {
		root := t.TempDir()
		writeFile(t, root, "package.json", `{"name": "shop", "scripts": {"build": "next build"}, "dependencies": {"next": "15.3.0"}}`)
		writeFile(t, root, "next.config.js", "module.exports = {};\n")
		for rel, content := range c.files {
			writeFile(t, root, rel, content)
		}
		before := stackstest.Snapshot(t, root)
		if _, err := moveRootApp(root, false); err == nil || !strings.Contains(err.Error(), c.err) {
			t.Errorf("%s: err = %v, want %q", name, err, c.err)
		}
		if changed := stackstest.Changed(t, root, before); len(changed) != 0 {
			t.Errorf("%s: a refused move changed %v", name, changed)
		}
	}
}

func TestTheSuiteMovesOnlyTheScriptsThatRunItAndNamesWhatLeaves(t *testing.T) {
	spectest.Proves(t, feature, "the-e2e-suite-stays-at-the-root", e2eCheck)
	root := t.TempDir()
	app := `{
  "name": "shop",
  "scripts": {
    "build": "next build",
    "clean": "rm -rf playwright-report",
    "postinstall": "prisma generate",
    "e2e": "CI=1 yarn playwright test"
  },
  "dependencies": {"next": "15.3.0"},
  "devDependencies": {"@playwright/test": "1.50.0"}
}
`
	writeFile(t, root, "package.json", app)
	writeFile(t, root, "next.config.js", "module.exports = {};\n")
	writeFile(t, root, "yarn.lock", "")
	writeFile(t, root, "playwright.config.ts", "export default { testDir: \"./e2e\", globalSetup: \"./lib/setup.ts\" };\n")
	writeFile(t, root, "e2e/a.spec.ts", "")
	writeFile(t, root, "lib/setup.ts", "")
	writeFile(t, root, ".env.local", "")
	lines, err := moveRootApp(root, false)
	if err != nil || len(lines) != 1 {
		t.Fatalf("%q, %v", lines, err)
	}
	if !strings.HasSuffix(lines[0], "files the suite may read leave with the app, so keep at the root what the suite needs or point it at their place in apps/shop: .env.local") {
		t.Errorf("the report names no file that left: %q", lines[0])
	}
	// The setup file the config names left with the app: the config names
	// its new place.
	if config, _ := os.ReadFile(filepath.Join(root, "playwright.config.ts")); string(config) != "export default { testDir: \"./e2e\", globalSetup: \"./apps/shop/lib/setup.ts\" };\n" {
		t.Errorf("playwright.config.ts = %s", config)
	}
	// The suite's script moves; a script that only names the report folder
	// is the app's, and the root runs it there; a lifecycle script stays.
	pkg, err := readRaw(filepath.Join(root, "package.json"))
	want := map[string]any{
		"build": "yarn --cwd apps/shop run build",
		"clean": "yarn --cwd apps/shop run clean",
		"e2e":   "CI=1 yarn playwright test",
	}
	if err != nil || !reflect.DeepEqual(pkg["scripts"], want) {
		t.Errorf("root scripts = %v, %v, want %v", pkg["scripts"], err, want)
	}
	// Under Yarn the app gains a version; the lifecycle script stays.
	data, _ := os.ReadFile(filepath.Join(root, "apps/shop/package.json"))
	if !strings.HasPrefix(string(data), "{\n  \"version\": \"0.0.0\",") || !strings.Contains(string(data), "prisma generate") || strings.Contains(string(data), "playwright test") {
		t.Errorf("apps/shop/package.json = %s", data)
	}
}

func TestAScriptThatOnlyRunsTheSuiteMovesWhateverItsArguments(t *testing.T) {
	spectest.Proves(t, feature, "the-e2e-suite-stays-at-the-root", e2eCheck)
	for _, command := range []string{
		`playwright test --grep "@fast|@slow"`,
		`npx playwright test --grep-invert '@slow|@flaky'`,
		`playwright test 2>&1`,
		`CI=1 pnpm playwright test &> out.log`,
	} {
		if step := otherStep(command); step != "" {
			t.Errorf("%s: %q reads as another command", command, step)
		}
	}
	for command, want := range map[string]string{
		"playwright test | tee out.log":        "tee out.log",
		"pnpm db:seed && playwright test":      "pnpm db:seed",
		"playwright test; rm -rf test-results": "rm -rf test-results",
	} {
		if step := otherStep(command); step != want {
			t.Errorf("%s: other step %q, want %q", command, step, want)
		}
	}
	// A hook that only runs the suite's tools moves with its script.
	root := t.TempDir()
	writeFile(t, root, "package.json", `{"name": "shop", "scripts": {"build": "next build", "test": "playwright test", "posttest": "playwright show-report"}, "dependencies": {"next": "15.3.0"}}`)
	writeFile(t, root, "next.config.js", "module.exports = {};\n")
	writeFile(t, root, "playwright.config.ts", `export default { testDir: "e2e" };`)
	writeFile(t, root, "e2e/a.spec.ts", "")
	if _, err := moveRootApp(root, false); err != nil {
		t.Fatal(err)
	}
	pkg, _ := readRaw(filepath.Join(root, "package.json"))
	want := map[string]any{"build": "npm run build --workspace apps/shop", "test": "playwright test", "posttest": "playwright show-report"}
	if !reflect.DeepEqual(pkg["scripts"], want) {
		t.Errorf("root scripts = %v, want %v", pkg["scripts"], want)
	}
}
