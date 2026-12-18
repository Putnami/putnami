package build

import (
	"os"
	"path/filepath"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/exec"
)

func TestTsConfigScopeListsAsTscReadsPatterns(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "test-runners", "the-type-check-leaves-out-what-the-tsconfig-excludes")
	scope := TsConfigScope{Include: []string{"src/**", "test", "*.setup.ts", "lib/**/*.ts"}, Exclude: []string{"src/**/*.gen.ts"}, Found: true}
	for rel, want := range map[string]bool{
		"src/a.ts":             true,
		"src/deep/b.tsx":       true,
		"src/deep/c.gen.ts":    false,
		"test/x.test.ts":       true,
		"vitest.setup.ts":      true,
		"lib/a/b.ts":           true,
		"lib/a/b.tsx":          false,
		"playwright.config.ts": false,
		"../../specs/base.ts":  false,
		"./src/a.ts":           true,
	} {
		if got := scope.Lists(rel); got != want {
			t.Errorf("Lists(%q) = %v, want %v", rel, got, want)
		}
	}
	if !(TsConfigScope{Found: true}).Lists("anything.ts") {
		t.Error("a scope without include does not list a project file")
	}
}

func TestReadProjectTsConfigScopeReadsTheProjectTsconfigOnly(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "test-runners", "the-type-check-leaves-out-what-the-tsconfig-excludes")
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("tsconfig.json", "{\n  // the tests too\n  \"include\": [\"src/**\", \"test/**\"],\n  \"exclude\": [\"playwright.config.ts\"],\n}\n")
	write("tsconfig.app.json", `{"exclude": ["test/**"]}`)
	scope := ReadProjectTsConfigScope(dir)
	if !scope.Found || len(scope.Include) != 2 || len(scope.Exclude) != 1 || scope.Exclude[0] != "playwright.config.ts" {
		t.Fatalf("scope = %+v, want the include and exclude of tsconfig.json", scope)
	}
	if got := ReadProjectTsConfigScope(t.TempDir()); got.Found {
		t.Fatalf("a project without tsconfig.json read %+v", got)
	}
}

// An exclude leaves out project files but never a test file, and a project
// whose only file it leaves out has nothing left to check.
func TestTsConfigScopeExcludesNoTestFile(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "test-runners", "the-type-check-leaves-out-what-the-tsconfig-excludes")
	scope := TsConfigScope{Exclude: []string{"**/*.test.ts", "test", "playwright.config.ts", "${configDir}/tools/**"}, Found: true}
	for rel, want := range map[string]bool{
		"src/a.test.ts":        false,
		"test/helpers.ts":      true,
		"test/a.spec.tsx":      false,
		"playwright.config.ts": true,
		"tools/gen.ts":         true,
		"src/a.ts":             false,
	} {
		if got := scope.Excludes(rel); got != want {
			t.Errorf("Excludes(%q) = %v, want %v", rel, got, want)
		}
	}
	jest := TsConfigScope{Exclude: []string{"**/__tests__"}, Found: true}
	if jest.Excludes("src/__tests__/a.ts") {
		t.Error("a file under __tests__ was excluded")
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "playwright.config.ts"), []byte("export {};\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := typeCheckScope(dir, TsConfigScope{Exclude: []string{"playwright.config.ts"}, Found: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.found || len(got.excluded) != 1 {
		t.Fatalf("scope = %+v, want nothing to check and the config excluded", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "tsconfig.json"), []byte(`{"exclude":["playwright.config.ts"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	withMockExec(t, func(_ string, a []string, _ ...exec.Option) (*exec.Result, error) {
		t.Errorf("a project with nothing to check ran %v", a)
		return &exec.Result{Success: false}, nil
	})
	result, err := RunTypeCheck("bun", dir, t.TempDir(), false, TypeCheckerTsc)
	if err != nil || !result.Success {
		t.Fatalf("RunTypeCheck = %+v, %v; want a pass with nothing to check", result, err)
	}
}
