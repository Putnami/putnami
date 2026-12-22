package e2e

import (
	"os"
	"path/filepath"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// On Windows a package manager writes playwright.exe or playwright.cmd, and
// the extensionless file is a shell script Windows cannot start: the lookup
// takes the shims of the machine, nearest node_modules first.
func TestFindPlaywrightTakesTheShimsOfTheMachine(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-end-to-end-suite", "a-suite-outside-the-project-resolves-playwright", "a-hoisted-playwright-resolves-through-node-path")
	root := t.TempDir()
	project := filepath.Join(root, "apps", "web")
	for _, name := range []string{
		"node_modules/@playwright/test/package.json",
		"node_modules/.bin/playwright",
		"node_modules/.bin/playwright.cmd",
		"apps/web/package.json",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{}"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	modules := filepath.Join(root, "node_modules")
	windows, err := findPlaywright(project, root, []string{"playwright.exe", "playwright.cmd"})
	if err != nil || windows.Bin != filepath.Join(modules, ".bin", "playwright.cmd") || windows.NodeModules != modules {
		t.Fatalf("windows shims: %+v, %v", windows, err)
	}
	unix, err := findPlaywright(project, root, []string{"playwright"})
	if err != nil || unix.Bin != filepath.Join(modules, ".bin", "playwright") {
		t.Fatalf("unix shim: %+v, %v", unix, err)
	}
	if _, err := findPlaywright(project, root, []string{"playwright.exe"}); err == nil {
		t.Fatal("a missing shim resolved")
	}
}
