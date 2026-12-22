package next

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// umamiRoot writes a root app shaped like Umami: two Playwright suites side
// by side in tests/, the browser suite named by playwright.config.ts and the
// API suite by playwright.api.config.ts, which a root script runs with -c.
func umamiRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, root, "package.json", `{"name": "umami", "packageManager": "pnpm@12.3.4", "scripts": {"build": "next build", "test": "vitest run", "test:e2e": "playwright test", "test:api:run": "playwright test -c playwright.api.config.ts"}, "dependencies": {"next": "16.0.0", "uuid": "11.0.0"}, "devDependencies": {"@playwright/test": "1.50.0"}}`)
	writeFile(t, root, "pnpm-lock.yaml", "")
	writeFile(t, root, "next.config.ts", "export default {};\n")
	writeFile(t, root, "src/lib/crypto.ts", "export const uuid = () => '';\n")
	writeFile(t, root, "playwright.config.ts", "export default defineConfig({\n  testDir: './tests/e2e',\n});\n")
	writeFile(t, root, "playwright.api.config.ts", "import { BASE_URL } from './tests/api/paths';\nexport default defineConfig({\n  testDir: './tests/api',\n  globalSetup: './tests/api/global-setup.ts',\n});\n")
	writeFile(t, root, "tests/api/paths.ts", "export const BASE_URL = '';\n")
	writeFile(t, root, "tests/api/global-setup.ts", "export default async () => {};\n")
	writeFile(t, root, "tests/api/auth.spec.ts", "import { test } from '@playwright/test';\nimport { BASE_URL } from './paths';\n")
	writeFile(t, root, "tests/e2e/oracle.spec.ts", "import { test } from '@playwright/test';\nimport { uuid } from '../../src/lib/crypto';\n")
	return root
}

func TestEveryEndToEndConfigStaysAtTheRootWithItsSuite(t *testing.T) {
	spectest.Proves(t, feature, "the-e2e-suite-stays-at-the-root", "every-end-to-end-config-stays-at-the-root-with-its-suite")
	root := umamiRoot(t)
	lines, err := moveRootApp(root, false)
	if err != nil || len(lines) != 1 {
		t.Fatalf("%q, %v", lines, err)
	}
	if !strings.Contains(lines[0], "the end-to-end suite stays at the root, out of the app: playwright.api.config.ts, playwright.config.ts, tests") {
		t.Errorf("report = %q", lines[0])
	}
	for _, rel := range []string{"playwright.config.ts", "playwright.api.config.ts", "tests/api/auth.spec.ts", "tests/e2e/oracle.spec.ts", "apps/umami/src/lib/crypto.ts"} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Errorf("%s: %v", rel, err)
		}
	}
	// The script that names the second config moves with it, and the config
	// is where the script looks for it.
	pkg, err := readRaw(filepath.Join(root, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	scripts, _ := pkg["scripts"].(map[string]any)
	if scripts["test:api:run"] != "playwright test -c playwright.api.config.ts" || scripts["test"] != "pnpm --dir apps/umami run test" {
		t.Errorf("root scripts = %v", scripts)
	}
}

func TestASuiteImportIntoTheAppNamesItsNewPlace(t *testing.T) {
	spectest.Proves(t, feature, "suite-imports-follow-the-app", "a-suite-import-into-the-app-names-its-new-place")
	root := umamiRoot(t)
	lines, err := moveRootApp(root, false)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "tests/e2e/oracle.spec.ts"))
	if want := "import { test } from '@playwright/test';\nimport { uuid } from '../../apps/umami/src/lib/crypto';\n"; string(data) != want {
		t.Errorf("tests/e2e/oracle.spec.ts = %q, want %q", data, want)
	}
	// An import within the suite keeps its path.
	data, _ = os.ReadFile(filepath.Join(root, "tests/api/auth.spec.ts"))
	if !strings.Contains(string(data), "from './paths'") {
		t.Errorf("tests/api/auth.spec.ts = %q", data)
	}
	if !strings.Contains(lines[0], "the paths these suite files name into what moves were rewritten: tests/e2e/oracle.spec.ts") {
		t.Errorf("report = %q", lines[0])
	}
}

func TestASuiteInASharedFolderMovesToItsOwnFolder(t *testing.T) {
	spectest.Proves(t, feature, "a-suite-leaves-a-shared-folder", "a-suite-in-a-shared-folder-moves-to-its-own-folder")
	root := t.TempDir()
	writeFile(t, root, "package.json", `{"name": "umami", "scripts": {"build": "next build", "test": "vitest run", "test:e2e": "playwright test"}, "dependencies": {"next": "16.0.0"}, "devDependencies": {"@playwright/test": "1.50.0"}}`)
	writeFile(t, root, "next.config.ts", "export default {};\n")
	writeFile(t, root, "src/lib/crypto.ts", "export const uuid = () => '';\n")
	writeFile(t, root, "playwright.config.ts", "export default defineConfig({\n  testDir: 'tests/e2e',\n  globalSetup: './tests/e2e/setup.ts',\n});\n")
	writeFile(t, root, "tests/e2e/setup.ts", "export default async () => {};\n")
	writeFile(t, root, "tests/e2e/oracle.spec.ts", "import { uuid } from '../../src/lib/crypto';\nimport { seed } from '../unit/seed';\nimport setup from './setup';\n")
	// The unit tests are the app's: they move with it.
	writeFile(t, root, "tests/unit/seed.ts", "export const seed = 1;\n")

	// A dry run names the folder the suite would leave for.
	lines, err := moveRootApp(root, true)
	if err != nil || !strings.Contains(lines[0], "the end-to-end suite stays at the root, out of the app: e2e, playwright.config.ts, e2e from tests/e2e, which the app takes") {
		t.Fatalf("%q, %v", lines, err)
	}
	if _, err := os.Stat(filepath.Join(root, "e2e")); !os.IsNotExist(err) {
		t.Fatalf("a dry run moved the suite: %v", err)
	}
	if _, err := moveRootApp(root, false); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]string{
		"playwright.config.ts":          "export default defineConfig({\n  testDir: './e2e',\n  globalSetup: './e2e/setup.ts',\n});\n",
		"e2e/oracle.spec.ts":            "import { uuid } from '../apps/umami/src/lib/crypto';\nimport { seed } from '../apps/umami/tests/unit/seed';\nimport setup from './setup';\n",
		"apps/umami/tests/unit/seed.ts": "export const seed = 1;\n",
	} {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil || string(data) != want {
			t.Errorf("%s = %q, %v, want %q", rel, data, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "apps/umami/tests/e2e")); !os.IsNotExist(err) {
		t.Errorf("the suite moved with the app: %v", err)
	}
}
