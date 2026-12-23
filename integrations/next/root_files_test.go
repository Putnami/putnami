package next

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// chatbotRoot writes a root app shaped like the Vercel AI chatbot: its
// Playwright config loads .env.local from the root, and its .gitignore
// anchors the build and report folders at the root.
func chatbotRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, root, "package.json", `{"name": "chatbot", "packageManager": "pnpm@12.17.0", "scripts": {"build": "next build", "test": "playwright test"}, "dependencies": {"next": "16.0.0", "dotenv": "16.4.5"}, "devDependencies": {"@playwright/test": "1.50.0"}}`)
	writeFile(t, root, "pnpm-lock.yaml", "")
	writeFile(t, root, "next.config.ts", "export default {};\n")
	writeFile(t, root, "app/page.tsx", "export default function Page() { return null; }\n")
	writeFile(t, root, "playwright.config.ts", "import { config } from \"dotenv\";\nconfig({\n  path: \".env.local\",\n});\nexport default defineConfig({ testDir: \"./tests\" });\n")
	writeFile(t, root, "tests/e2e/chat.test.ts", "import { test } from \"@playwright/test\";\n")
	writeFile(t, root, ".env.local", "AUTH_SECRET=local\n")
	writeFile(t, root, ".env.example", "AUTH_SECRET=\n")
	writeFile(t, root, ".gitignore", "/node_modules\n.next/\n/.env.local\n/test-results/\n/playwright-report/\n/tests/.runtime\n/.next/\n")
	writeFile(t, root, ".next/cache/x", "")
	writeFile(t, root, "test-results/last.json", "")
	return root
}

func TestAnEnvFileTheSuiteReadsStaysAndTheAppGetsACopy(t *testing.T) {
	spectest.Proves(t, feature, "env-files-the-suite-reads-stay", "an-env-file-the-suite-reads-stays-and-the-app-gets-a-copy")
	root := chatbotRoot(t)
	lines, err := moveRootApp(root, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{".env.local", "apps/chatbot/.env.local"} {
		if data, err := os.ReadFile(filepath.Join(root, rel)); err != nil || string(data) != "AUTH_SECRET=local\n" {
			t.Errorf("%s = %q, %v", rel, data, err)
		}
	}
	// A file the suite does not name moves with the app, and is named.
	if _, err := os.Stat(filepath.Join(root, "apps/chatbot/.env.example")); err != nil {
		t.Errorf(".env.example did not move: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".env.example")); !os.IsNotExist(err) {
		t.Errorf(".env.example stayed: %v", err)
	}
	for _, clause := range []string{"the .env files the suite reads stay at the root, and the app got a copy: .env.local", "point it at their place in apps/chatbot: .env.example"} {
		if !strings.Contains(lines[0], clause) {
			t.Errorf("report lacks %q: %q", clause, lines[0])
		}
	}
}

func TestTheAppIgnoresWhatTheRootAnchored(t *testing.T) {
	spectest.Proves(t, feature, "anchored-ignore-patterns-follow-the-app", "the-app-ignores-what-the-root-anchored")
	root := chatbotRoot(t)
	if _, err := moveRootApp(root, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "apps/chatbot/.gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	// The folders that moved, and the .env copy and node_modules of the
	// app, are ignored where they are now; the unanchored patterns reach
	// any depth from the root.
	want := anchoredIgnoreHeader + "\n/node_modules\n/.env.local\n/test-results/\n/playwright-report/\n/tests/.runtime\n/.next/\n"
	if string(data) != want {
		t.Errorf("apps/chatbot/.gitignore = %q, want %q", data, want)
	}
	if root, _ := os.ReadFile(filepath.Join(root, ".gitignore")); !strings.Contains(string(root), "/test-results/") {
		t.Errorf("the root .gitignore lost its patterns: %q", root)
	}
}

func TestTheReportNamesTheFilesThatNameAMovedPath(t *testing.T) {
	spectest.Proves(t, feature, "files-naming-a-moved-path-are-listed", "the-report-names-the-files-that-name-a-moved-path")
	root := t.TempDir()
	// Umami: a root app of a pnpm workspace whose scripts write into the
	// packages that stay, and a CI workflow that names the app's sources.
	writeFile(t, root, "package.json", `{"name": "umami", "packageManager": "pnpm@12.3.4", "scripts": {"build": "next build", "build:packages": "pnpm --filter \"./packages/**\" -r build"}, "dependencies": {"next": "16.0.0"}}`)
	writeFile(t, root, "pnpm-lock.yaml", "")
	writeFile(t, root, "pnpm-workspace.yaml", "packages:\n  - packages/*\n")
	writeFile(t, root, "packages/api-client/package.json", `{"name": "@umami/api-client"}`)
	writeFile(t, root, "next.config.ts", "export default {};\n")
	writeFile(t, root, "src/app/page.tsx", "export default function Page() { return null; }\n")
	writeFile(t, root, "public/favicon.ico", "")
	writeFile(t, root, "scripts/generate-api-client.ts", "const out = 'packages/api-client/src/generated.ts';\n")
	writeFile(t, root, "Dockerfile", "COPY packages/api-client/package.json ./packages/api-client/\n")
	writeFile(t, root, "scripts/build-geo.js", "const dir = './geo';\n")
	writeFile(t, root, ".github/workflows/ci.yml", "on:\n  push:\n    paths: ['src/**']\njobs: {}\n")
	writeFile(t, root, ".github/workflows/release.yml", "jobs: {}\n")
	lines, err := moveRootApp(root, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, clause := range []string{
		"these files stay at the root and name a folder the app takes, which now starts in apps/umami: .github/workflows/ci.yml;",
		"the paths these files of the app name into a workspace package that stays at the root would be rewritten: apps/umami/package.json, apps/umami/scripts/generate-api-client.ts;",
		"these files of the app still name a folder of a workspace package, which apps/umami reaches as ../../: edit by hand: apps/umami/Dockerfile",
	} {
		if !strings.Contains(lines[0], clause) {
			t.Errorf("report lacks %q: %q", clause, lines[0])
		}
	}
	if strings.Contains(lines[0], "release.yml") || strings.Contains(lines[0], "build-geo.js") {
		t.Errorf("report names a file that names no moved path: %q", lines[0])
	}
}

func TestTheAppReachesThePackagesThatStay(t *testing.T) {
	spectest.Proves(t, feature, "app-paths-into-the-packages-are-rewritten", "the-app-reaches-the-packages-that-stay")
	root := t.TempDir()
	writeFile(t, root, "package.json", `{
  "name": "umami",
  "scripts": {
    "build": "next build",
    "build:packages": "pnpm --filter \"./packages/**\" -r build",
    "clean": "rm -rf packages/api-client/dist .next",
    "test:e2e": "playwright test --output packages/report"
  },
  "pnpm": {"patchedDependencies": {"left-pad": "packages/patches/left-pad.patch"}},
  "dependencies": {"next": "16.0.0", "@umami/api-client": "workspace:*"},
  "devDependencies": {"@playwright/test": "1.50.0"}
}
`)
	writeFile(t, root, "pnpm-lock.yaml", "")
	writeFile(t, root, "pnpm-workspace.yaml", "packages:\n  - packages/*\n")
	writeFile(t, root, "packages/api-client/package.json", `{"name": "@umami/api-client"}`)
	writeFile(t, root, "packages/api-client/src/generated/types.ts", "export {};\n")
	writeFile(t, root, "next.config.ts", "export default {};\n")
	// a suite in a folder the app takes, whose imports reach the app and a package
	writeFile(t, root, "playwright.config.ts", "export default { testDir: './tests/e2e' };\n")
	writeFile(t, root, "tests/unit/a.test.ts", "export {};\n")
	writeFile(t, root, "tests/e2e/app.spec.ts", "import '../../packages/api-client/src/generated/types';\nimport '../../src/lib/own';\n")
	writeFile(t, root, "tsconfig.json", "{\n  // the client\n  \"include\": [\"src\", \"./packages/api-client/src\"]\n}\n")
	writeFile(t, root, "src/app/page.tsx", "import type { T } from '../../packages/api-client/src/generated/types';\nexport const label = 'packages/list';\nexport default function Page() { return null; }\n")
	writeFile(t, root, "scripts/packages.js", "export {};\n")
	writeFile(t, root, "scripts/generate.ts", `// Writes packages/api-client.
import types from '../packages/api-client/src/generated/types';
import own from '../src/lib/own';
const root = process.cwd();
const out = path.join(root, 'packages', 'api-client', 'src');
const other = path.join(root, 'packages', 'unknown');
const file = 'packages/api-client/src/a.ts';
`)
	lines, err := moveRootApp(root, false)
	if err != nil {
		t.Fatal(err)
	}
	for rel, wants := range map[string][]string{
		"apps/umami/package.json":     {`pnpm --filter \"../../packages/**\" -r build`, `rm -rf ../../packages/api-client/dist .next`},
		"apps/umami/tsconfig.json":    {`["src", "../../packages/api-client/src"]`, "// the client"},
		"apps/umami/src/app/page.tsx": {"'../../../../packages/api-client/src/generated/types'", "label = 'packages/list'"},
		"apps/umami/scripts/generate.ts": {
			"// Writes packages/api-client.",
			"from '../../../packages/api-client/src/generated/types'",
			"from '../src/lib/own'",
			"path.join(root, '..', '..', 'packages', 'api-client', 'src')",
			"path.join(root, 'packages', 'unknown')",
			"file = '../../packages/api-client/src/a.ts'",
		},
		// the suite's script runs at the root, where its path holds
		"package.json":    {`playwright test --output packages/report`, `"packages/patches/left-pad.patch"`},
		"e2e/app.spec.ts": {"'../packages/api-client/src/generated/types'", "'../apps/umami/src/lib/own'"},
	} {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(data), want) {
				t.Errorf("%s lacks %q:\n%s", rel, want, data)
			}
		}
	}
	if want := "were rewritten: apps/umami/package.json, apps/umami/scripts/generate.ts, apps/umami/src/app/page.tsx, apps/umami/tsconfig.json"; !strings.Contains(lines[0], want) {
		t.Errorf("report lacks %q: %q", want, lines[0])
	}
	if strings.Contains(lines[0], "still name") {
		t.Errorf("report lists a rewritten file: %q", lines[0])
	}
}

func TestTheRootKeepsTheModuleTypeOfTheSuite(t *testing.T) {
	spectest.Proves(t, feature, "a-root-app-moves-under-apps", "the-root-keeps-the-module-type-of-the-suite")
	root := chatbotRoot(t)
	// Umami: the suite's config reads import.meta, which an ES module holds
	writeFile(t, root, "package.json", `{"name": "chatbot", "type": "module", "packageManager": "pnpm@12.17.0", "scripts": {"build": "next build"}, "dependencies": {"next": "16.0.0"}, "devDependencies": {"@playwright/test": "1.50.0"}}`)
	if _, err := moveRootApp(root, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"type": "module"`) {
		t.Errorf("the root package.json lost the module type:\n%s", data)
	}
}
