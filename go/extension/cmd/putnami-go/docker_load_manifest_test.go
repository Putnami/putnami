package main

import (
	"path/filepath"
	"testing"

	"go.putnami.dev/sdk/extension/imageload/imageloadtest"
)

// package --docker-load loads the image on every run, a cache hit of the
// package-docker task included: the load is its own uncached step.
func TestPackageLoadsTheImageAsAnUncachedStep(t *testing.T) {
	imageloadtest.CheckManifest(t, filepath.Join("..", "..", "putnami.extension.json"))
}
