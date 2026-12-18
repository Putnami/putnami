package lint

import (
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/exec"
	"go.putnami.dev/typescript/extension/internal/parse"
)

// fixingBiome replaces the biome run with one that rewrites the file at
// rewrite, relative to workspace, and reports a clean run.
func fixingBiome(t *testing.T, workspace, rewrite string) {
	t.Helper()
	restore := SetExecRunForTesting(func(_ string, _ []string, _ ...exec.Option) (*exec.Result, error) {
		writeFixtureFile(t, workspace, rewrite, "export const a = 1;\n")
		return &exec.Result{Success: true, Stdout: emptyBiomeJSON}, nil
	})
	t.Cleanup(restore)
}

func TestFixingPasses_AFixingLintNamesEachFileItRewrote(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "lint", "a-fixing-lint-names-each-file-it-rewrote")
	workspace := t.TempDir()
	config := filepath.Join(workspace, "biome.json")
	writeFixtureFile(t, workspace, "biome.json", "{}\n")
	writeFixtureFile(t, workspace, "apps/web/putnami.json", "{}\n")
	writeFixtureFile(t, workspace, "apps/web/src/a.ts", "export const a=1\n")
	writeFixtureFile(t, workspace, "apps/web/src/b.ts", "export const b = 1;\n")
	writeFixtureFile(t, workspace, "apps/api/putnami.json", "{}\n")
	writeFixtureFile(t, workspace, "apps/api/src/c.ts", "export const c = 1;\n")
	projects := []string{filepath.Join(workspace, "apps/web"), filepath.Join(workspace, "apps/api")}

	passes := map[string]func() (parse.BiomeReport, error){
		"format": func() (parse.BiomeReport, error) {
			report, _, err := FormatProjects("biome", projects, workspace, config, true)
			return report, err
		},
		"lint": func() (parse.BiomeReport, error) {
			report, _, err := CheckProjects("biome", projects, workspace, config, true, false, 0, "")
			return report, err
		},
	}
	for name, pass := range passes {
		writeFixtureFile(t, workspace, "apps/web/src/a.ts", "export const a=1\n")
		fixingBiome(t, workspace, "apps/web/src/a.ts")
		report, err := pass()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		// The files the pass left alone are not named.
		if want := []string{"apps/web/src/a.ts"}; !reflect.DeepEqual(report.Rewritten, want) {
			t.Fatalf("%s: rewritten = %v, want %v", name, report.Rewritten, want)
		}
	}

	// A lint that only checks names no file.
	writeFixtureFile(t, workspace, "apps/web/src/a.ts", "export const a=1\n")
	fixingBiome(t, workspace, "apps/web/src/a.ts")
	report, _, err := CheckProjects("biome", projects, workspace, config, false, false, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Rewritten) != 0 {
		t.Fatalf("a check-only lint names %v", report.Rewritten)
	}
}

func TestFixingPasses_ASingleMemberBatchNamesFilesFromTheWorkspace(t *testing.T) {
	workspace := t.TempDir()
	// The extension default lies outside the workspace: Biome runs from the
	// project, and the names are still relative to the workspace.
	config := filepath.Join(t.TempDir(), "biome.json")
	writeFixtureFile(t, workspace, "apps/web/putnami.json", "{}\n")
	writeFixtureFile(t, workspace, "apps/web/src/a.ts", "export const a=1\n")
	fixingBiome(t, workspace, "apps/web/src/a.ts")
	report, _, err := FormatProjects("biome", []string{filepath.Join(workspace, "apps/web")}, workspace, config, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"apps/web/src/a.ts"}; !reflect.DeepEqual(report.Rewritten, want) {
		t.Fatalf("rewritten = %v, want %v", report.Rewritten, want)
	}
}

func TestStatTargets_SkipsTheUnwatchedDirectories(t *testing.T) {
	workspace := t.TempDir()
	writeFixtureFile(t, workspace, "src/a.ts", "a\n")
	writeFixtureFile(t, workspace, "dist/index.js", "x\n")
	writeFixtureFile(t, workspace, "node_modules/dep/index.js", "x\n")
	writeFixtureFile(t, workspace, "src/node_modules/dep/index.js", "x\n")
	states := statTargets(workspace, []string{"src", "dist", "node_modules"})
	got := make([]string, 0, len(states))
	for file := range states {
		got = append(got, file)
	}
	sort.Strings(got)
	if want := []string{"dist/index.js", "src/a.ts"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("watched files = %v, want %v", got, want)
	}
}
