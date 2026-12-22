// Package e2e runs a project's Playwright suite against the project served
// on a free port: the test-e2e task of `putnami test --e2e`.
package e2e

import (
	"os"
	"path/filepath"
	"strings"

	"go.putnami.dev/typescript/extension/internal/errs"
	"go.putnami.dev/typescript/extension/internal/toolchain"
)

// ConfigNames are the Playwright config files that make a project's suite
// runnable through test-e2e, in the order Playwright itself looks for them.
var ConfigNames = []string{
	"playwright.config.ts",
	"playwright.config.js",
	"playwright.config.mts",
	"playwright.config.mjs",
	"playwright.config.cts",
	"playwright.config.cjs",
}

// ConfigFile is the Playwright config at the project's root, or "" when the
// project has none.
func ConfigFile(projectPath string) string {
	for _, name := range ConfigNames {
		if info, err := os.Stat(filepath.Join(projectPath, name)); err == nil && !info.IsDir() {
			return name
		}
	}
	return ""
}

// Playwright is the Playwright command-line program the project installs.
type Playwright struct {
	// Bin is the node_modules/.bin/playwright program to run.
	Bin string
	// NodeModules is the node_modules directory @playwright/test resolves
	// from. A suite outside the project, which Node resolves from its own
	// folder, finds it through NODE_PATH.
	NodeModules string
}

// FindPlaywright looks for @playwright/test in the node_modules of the
// project, then of each directory above it up to the workspace root, where a
// workspace install hoists it.
// The program is the shim the package manager wrote for this machine
// (toolchain.NodeBinShims): playwright.exe or playwright.cmd on Windows.
func FindPlaywright(projectPath, workspaceRoot string) (Playwright, error) {
	return findPlaywright(projectPath, workspaceRoot, toolchain.NodeBinShims("playwright"))
}

func findPlaywright(projectPath, workspaceRoot string, shims []string) (Playwright, error) {
	dir := filepath.Clean(projectPath)
	root := filepath.Clean(workspaceRoot)
	for {
		modules := filepath.Join(dir, "node_modules")
		if _, err := os.Stat(filepath.Join(modules, "@playwright", "test", "package.json")); err == nil {
			for _, shim := range shims {
				bin := filepath.Join(modules, ".bin", shim)
				if _, err := os.Stat(bin); err == nil {
					return Playwright{Bin: bin, NodeModules: modules}, nil
				}
			}
		}
		if dir == root || !strings.HasPrefix(dir, root+string(filepath.Separator)) {
			break
		}
		dir = filepath.Dir(dir)
	}
	return Playwright{}, errs.New(errs.CodeDependencyNotInstalled,
		"the project's Playwright config needs @playwright/test, and neither the project nor the workspace installs it; "+
			"run `putnami deps add @playwright/test --dev --projects <project>`")
}

// Args are the arguments of `playwright test`: results under outDir, never
// in the project a watching serve reads.
func Args(config, outDir string) []string {
	return []string{"test", "--config", config, "--output", filepath.Join(outDir, "test-results")}
}

// Env is base with what the suite reads: BASE_URL, the served project's
// address, which the config hands to `use.baseURL`; NODE_PATH, which
// resolves @playwright/test for a suite outside the project; and the HTML
// report under outDir, never opened.
func Env(base []string, baseURL string, playwright Playwright, outDir string) []string {
	nodePath := playwright.NodeModules
	env := make([]string, 0, len(base)+4)
	for _, entry := range base {
		name, value, _ := strings.Cut(entry, "=")
		switch name {
		case "BASE_URL", "PLAYWRIGHT_HTML_REPORT", "PLAYWRIGHT_HTML_OPEN":
			continue
		case "NODE_PATH":
			if value != "" {
				nodePath += string(os.PathListSeparator) + value
			}
			continue
		}
		env = append(env, entry)
	}
	return append(env,
		"BASE_URL="+baseURL,
		"NODE_PATH="+nodePath,
		"PLAYWRIGHT_HTML_REPORT="+filepath.Join(outDir, "playwright-report"),
		"PLAYWRIGHT_HTML_OPEN=never",
	)
}
