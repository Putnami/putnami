package main

import (
	"slices"
	"testing"
)

// The build-generate hook bundles, for a library, the migrations of the
// dependency modules its modules require: a dependency's source or manifest
// edit must move the library's key, or the cache serves a stale bundle.
func TestBuildGenerateKeysOnTheDependencyClosureSources(t *testing.T) {
	manifest := readTscManifest(t)
	task, ok := manifest.Tasks["build-generate"]
	if !ok {
		t.Fatal("the manifest declares no build-generate task")
	}
	input, ok := task.Inputs["dependencyModules"]
	if !ok {
		t.Fatal("build-generate declares no dependencyModules input")
	}
	if input.From != "closure" {
		t.Fatalf("dependencyModules reads from %q, want closure", input.From)
	}
	for _, pattern := range []string{"src/**/*.ts", "src/**/*.tsx", "**/*.sql", "package.json"} {
		if !slices.Contains(input.Files, pattern) {
			t.Errorf("dependencyModules does not read %s", pattern)
		}
	}
}
