package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/cli"
)

func TestRunAnswersTheRuntimeHandshake(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"__putnami", "runtime-info"}, strings.NewReader(""), &stdout, &stderr, nil); code != 0 || !strings.Contains(stdout.String(), "@putnami/dotnet") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
}

func TestRunHandsTheTasksToTheJobDispatcher(t *testing.T) {
	var got []string
	code := run([]string{"test"}, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{}, func(jobs map[string]cli.JobFunc) {
		for name := range jobs {
			got = append(got, name)
		}
	})
	slices.Sort(got)
	want := []string{"build", "deps-upgrade", "lint", "package-docker", "package-docker-load", "publish-docker", "run", "serve", "test", "workspace-fetch", "workspace-install"}
	if code != 0 || !slices.Equal(got, want) {
		t.Fatalf("exit %d, jobs %v, want %v", code, got, want)
	}
}

func TestRunReportsAFailedControlCallOnStderr(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"__putnami", "workspace-probe"}, strings.NewReader("not json"), &stdout, &stderr, nil)
	if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "workspace-probe") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
}

func TestLintRunsNoDocumentationLinkCheck(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "putnami.extension.json"))
	if err != nil {
		t.Fatal(err)
	}
	manifest, _ := proto.ParseManifest(data)
	if manifest == nil {
		t.Fatal("the manifest does not parse")
	}
	if _, ok := manifest.Tasks["lint-docs"]; ok {
		t.Error("the manifest declares a lint-docs task: the workspace's link check is @putnami/sdd's docs-links-validate")
	}
	if _, ok := manifest.Commands["lint"].Flags["docs-links"]; ok {
		t.Error("lint declares a docs-links flag")
	}
	for _, step := range manifest.Commands["lint"].Run {
		if step.Task == "lint-docs" {
			t.Errorf("the lint pipeline runs %+v", step)
		}
	}
}

func TestPublishTakesTheDockerRegistryFlag(t *testing.T) {
	spectest.Proves(t, "dotnet/stack-extension", "publishes-an-application-image", "publish-pushes-the-application-image")
	data, err := os.ReadFile(filepath.Join("..", "..", "putnami.extension.json"))
	if err != nil {
		t.Fatal(err)
	}
	manifest, _ := proto.ParseManifest(data)
	if manifest == nil {
		t.Fatal("the manifest does not parse")
	}
	// The CLI hands a declared flag to the shared publisher as a parameter.
	if flag, ok := manifest.Commands["publish"].Flags["docker-registry"]; !ok || flag.Type != "string" {
		t.Errorf("the publish command declares no docker-registry flag: %+v", manifest.Commands["publish"].Flags)
	}
}
