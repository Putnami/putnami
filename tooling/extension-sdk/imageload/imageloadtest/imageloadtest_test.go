package imageloadtest

import (
	"os"
	"path/filepath"
	"testing"
)

// recorder keeps the failures a check reports, instead of failing the test.
type recorder struct {
	testing.TB
	errors []string
}

func (r *recorder) Helper() {}

func (r *recorder) Errorf(format string, args ...any) {
	r.errors = append(r.errors, format)
}

func (r *recorder) Fatalf(format string, args ...any) {
	r.errors = append(r.errors, format)
	panic(r)
}

func check(t *testing.T, doc string) (errs []string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "putnami.extension.json")
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil { //nolint:gosec // a test file
		t.Fatal(err)
	}
	r := &recorder{TB: t}
	defer func() {
		if v := recover(); v != nil && v != r {
			panic(v)
		}
		errs = r.errors
	}()
	CheckManifest(r, path)
	return r.errors
}

const flags = `"flags": {"docker-load": {"type": "boolean"}}`

func TestCheckManifestAcceptsAnUncachedLoadStep(t *testing.T) {
	doc := `{"tasks": {"package-docker": {"args": ["package-docker"]}, "package-docker-load": {"args": ["package-docker-load"], "cache": false}},
	"commands": {"package": {` + flags + `, "run": [
		{"id": "docker", "task": "package-docker", "if": "params.docker"},
		{"id": "load", "task": "package-docker-load", "dependsOn": ["docker"], "if": "params.docker"}]}}}`
	if errs := check(t, doc); len(errs) != 0 {
		t.Errorf("errors: %v", errs)
	}
}

func TestCheckManifestRefusesALoadACacheHitSkips(t *testing.T) {
	cases := map[string]string{
		// The defect: the load runs inside the cached package-docker task.
		"no load step": `{"tasks": {"package-docker": {"args": ["package-docker"]}},
			"commands": {"package": {` + flags + `, "run": [{"id": "docker", "task": "package-docker"}]}}}`,
		"a cached load": `{"tasks": {"package-docker-load": {"args": ["package-docker-load"]}},
			"commands": {"package": {` + flags + `, "run": [{"id": "docker", "task": "package-docker"},
			{"id": "load", "task": "package-docker-load", "dependsOn": ["docker"]}]}}}`,
		"a load before the image": `{"tasks": {"package-docker-load": {"args": ["package-docker-load"], "cache": false}},
			"commands": {"package": {` + flags + `, "run": [{"id": "docker", "task": "package-docker"}, {"id": "image", "task": "package-docker"},
			{"id": "load", "task": "package-docker-load", "dependsOn": ["docker"]}]}}}`,
		// The defect a gated load brings: without --docker-load, the planner
		// drops the image step that only feeds the excluded load.
		"a load --docker-load gates": `{"tasks": {"package-docker-load": {"args": ["package-docker-load"], "cache": false}},
			"commands": {"package": {` + flags + `, "run": [{"id": "docker", "task": "package-docker", "if": "params.docker"},
			{"id": "load", "task": "package-docker-load", "dependsOn": ["docker"], "if": "params.docker && params.docker-load"}]}}}`,
		"a load without an image": `{"tasks": {"package-docker-load": {"args": ["package-docker-load"], "cache": false}},
			"commands": {"package": {` + flags + `, "run": [{"id": "docker", "task": "package-docker", "if": "params.docker"},
			{"id": "load", "task": "package-docker-load", "dependsOn": ["docker"]}]}}}`,
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			if errs := check(t, doc); len(errs) == 0 {
				t.Error("accepted")
			}
		})
	}
}
