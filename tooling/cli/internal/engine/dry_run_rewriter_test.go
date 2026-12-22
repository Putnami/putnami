package engine

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// A source rewriter rewrites the sources of its own project: an edit that
// makes one project's fix miss leaves the source-bound task of a project it
// does not reach a hit, though both keys read the same workspace file, and
// the source-bound task of its own project waits for it.
func TestDryRun_SourceRewriterReachesItsOwnProject(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "preview-no-effects",
		"dry-run-misses-are-the-executions")
	t.Setenv("PUTNAMI_STORE_DIR", filepath.Join(t.TempDir(), "store"))
	requireSh(t)
	root := rootWithoutRepository(t)
	tools := t.TempDir()
	runs := filepath.Join(tools, "runs")
	script := filepath.Join(tools, "task.sh")
	write := func(path, data string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(script, "#!/bin/sh\necho \"$(basename \"$PWD\") $2\" >> \"$1\"\n[ \"$2\" = gen ] && cp seed.txt gen.txt\nexit 0\n", 0o755)
	enabled := true
	inputs := func(file string) map[string]extensionproto.TaskInputPort {
		return map[string]extensionproto.TaskInputPort{
			"sources":   {From: "project", Files: []string{file}},
			"workspace": {From: "workspace", Files: []string{"package.json"}},
		}
	}
	manifest, err := json.Marshal(extensionproto.Manifest{
		Name: "@test/cached", Version: "1.0.0", CLIContract: 10,
		Commands: map[string]extensionproto.CommandDefinition{
			"build": {Run: []extensionproto.PipelineStep{{ID: "fix", Task: "fix"}, {ID: "gen", Task: "gen"}}},
		},
		Tasks: map[string]extensionproto.TaskDefinition{
			"fix": {
				Kind: "command", Command: script, Args: []string{runs, "fix"}, Cwd: "{projectRoot}",
				Inputs:   inputs("src.txt"),
				Writes:   []extensionproto.ResourceRef{{ID: extensionproto.ResourceIDSources}, {ID: extensionproto.ResourceIDSourceFixes}},
				Cache:    &extensionproto.TaskCachePolicy{Enabled: &enabled, NoOutput: true},
				Declares: &extensionproto.TaskDeclaration{MutatesSources: true},
			},
			"gen": {
				Kind: "command", Command: script, Args: []string{runs, "gen"}, Cwd: "{projectRoot}",
				Inputs: inputs("seed.txt"),
				Cache:  &extensionproto.TaskCachePolicy{Enabled: &enabled, SourceBound: true},
				Declares: &extensionproto.TaskDeclaration{Outputs: map[string]extensionproto.DeclaredOutput{
					"out": {Kind: extensionproto.OutputKindFile, Root: extensionproto.OutputRootProject, Path: "gen.txt"},
				}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(root, "putnami.workspace.json"), `{"name":"rewriter","includes":["a","b","extension"]}`, 0o644)
	write(filepath.Join(root, "package.json"), `{"name":"rewriter"}`, 0o644)
	for _, project := range []string{"a", "b"} {
		write(filepath.Join(root, project, "putnami.json"), `{"name":"`+project+`","extensions":["/extension"]}`, 0o644)
		write(filepath.Join(root, project, "seed.txt"), project+" seed\n", 0o644)
		write(filepath.Join(root, project, "src.txt"), project+" source\n", 0o644)
	}
	write(filepath.Join(root, "extension", "putnami.json"), `{"name":"@test/cached"}`, 0o644)
	write(filepath.Join(root, "extension", "putnami.extension.json"), string(manifest), 0o644)
	workspace.InvalidateLoadCache(root)

	executions(t, root, runs)
	write(filepath.Join(root, "b", "src.txt"), "b source, edited\n", 0o644)
	states := dryRun(t, root)
	want := map[string]string{
		"a build~fix": cacheHit,
		"a build~gen": cacheHit,
		"b build~fix": cacheMiss,
		"b build~gen": "UNKNOWN: depends on b build~fix",
	}
	if !maps.Equal(states, want) {
		t.Fatalf("dry run = %v, want %v", states, want)
	}
	if ran := executions(t, root, runs); !slices.Equal(ran, []string{"b build~fix"}) {
		t.Fatalf("the build executed %v, want only b build~fix", ran)
	}
}
