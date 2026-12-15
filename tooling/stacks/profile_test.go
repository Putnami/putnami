package stacks

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const sampleProfile = `{
  "id": "rust",
  "markers": ["Cargo.toml"],
  "toolchain": {
    "command": ["rustc", "--version"],
    "pattern": "^rustc (?<version>\\S+)",
    "files": [{"path": "rust-toolchain.toml", "key": "toolchain.channel"}, {"path": "rust-toolchain"}]
  },
  "inputs": {
    "sources": ["src/**"],
    "manifests": ["Cargo.toml", "{root}/Cargo.toml"],
    "lockfiles": ["{root}/Cargo.lock"]
  },
  "tasks": {
    "lint": {"steps": [["cargo", "clippy", "--package", "{component}"]], "inputs": ["sources", "manifests"]},
    "test": {
      "steps": [["cargo", "test", "--package", "{component}"]],
      "inputs": ["sources", "manifests", "lockfiles"],
      "reports": {"junit": ["{root}/target/junit.xml"], "coverage": [{"format": "lcov", "paths": ["{output}/lcov.info"]}]}
    }
  }
}`

func mustProfile(t *testing.T) Profile {
	t.Helper()
	p, err := Decode([]byte(sampleProfile))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	return p
}

func TestDecodeReadsAValidProfile(t *testing.T) {
	p := mustProfile(t)
	if p.ID != "rust" || len(p.Tasks) != 2 || p.Tasks[TaskTest].Reports.Coverage[0].Format != "lcov" {
		t.Fatalf("unexpected profile: %+v", p)
	}
}

func TestDecodeRefusesWhatTheSchemaDoesNotName(t *testing.T) {
	cases := map[string]string{
		"unknown member":     strings.Replace(sampleProfile, `"id": "rust",`, `"id": "rust", "color": 1,`, 1),
		"trailing data":      sampleProfile + `{}`,
		"bad id":             strings.Replace(sampleProfile, `"id": "rust"`, `"id": "Rust"`, 1),
		"no version group":   strings.Replace(sampleProfile, `(?<version>\\S+)`, `(\\S+)`, 1),
		"unknown task":       strings.Replace(sampleProfile, `"lint": {`, `"fmt": {`, 1),
		"unknown input set":  strings.Replace(sampleProfile, `"inputs": ["sources", "manifests"]}`, `"inputs": ["docs"]}`, 1),
		"bad placeholder":    strings.Replace(sampleProfile, `"{component}"]], "inputs": ["sources", "manifests"]`, `"{crate}"]], "inputs": ["sources", "manifests"]`, 1),
		"escaping pattern":   strings.Replace(sampleProfile, `"src/**"`, `"../src/**"`, 1),
		"recursive report":   strings.Replace(sampleProfile, `"{root}/target/junit.xml"`, `"{root}/**/junit.xml"`, 1),
		"wildcard report":    strings.Replace(sampleProfile, `"{root}/target/junit.xml"`, `"{root}/*/junit.xml"`, 1),
		"negated root":       strings.Replace(sampleProfile, `"src/**"`, `"src/**", "!{root}/../target/**"`, 1),
		"negated escape":     strings.Replace(sampleProfile, `"src/**"`, `"src/**", "!../gen/**"`, 1),
		"coverage format":    strings.Replace(sampleProfile, `"lcov"`, `"gcov"`, 1),
		"bad check":          strings.Replace(sampleProfile, `"command": ["rustc"`, `"check": "ignore", "command": ["rustc"`, 1),
		"bad provisioned":    strings.Replace(sampleProfile, `"command": ["rustc"`, `"provisioned": "not a name", "command": ["rustc"`, 1),
		"no probe":           strings.Replace(sampleProfile, `"steps": [["cargo", "test", "--package", "{component}"]],`, `"withoutCoverage": {"probe": [], "steps": [["cargo"]]}, "steps": [["cargo", "test", "--package", "{component}"]],`, 1),
		"no fallback steps":  strings.Replace(sampleProfile, `"steps": [["cargo", "test", "--package", "{component}"]],`, `"withoutCoverage": {"probe": ["false"], "steps": []}, "steps": [["cargo", "test", "--package", "{component}"]],`, 1),
		"bad fallback":       strings.Replace(sampleProfile, `"steps": [["cargo", "test", "--package", "{component}"]],`, `"withoutCoverage": {"probe": ["false"], "steps": [["cargo", "{crate}"]]}, "steps": [["cargo", "test", "--package", "{component}"]],`, 1),
		"bad trx report":     strings.Replace(sampleProfile, `"junit": [`, `"trx": ["{root}/**/x.trx"], "junit": [`, 1),
		"bad fallback cmd":   strings.Replace(sampleProfile, `"command": ["rustc"`, `"fallback": [""], "command": ["rustc"`, 1),
		"escaping path":      strings.Replace(sampleProfile, `"command": ["rustc"`, `"path": ["../bin"], "command": ["rustc"`, 1),
		"absolute path":      strings.Replace(sampleProfile, `"command": ["rustc"`, `"path": ["/usr/bin"], "command": ["rustc"`, 1),
		"unclean path":       strings.Replace(sampleProfile, `"command": ["rustc"`, `"path": ["node_modules/.bin/"], "command": ["rustc"`, 1),
		"backslash path":     strings.Replace(sampleProfile, `"command": ["rustc"`, `"path": ["node_modules\\.bin"], "command": ["rustc"`, 1),
		"root path":          strings.Replace(sampleProfile, `"command": ["rustc"`, `"path": ["."], "command": ["rustc"`, 1),
		"further check path": strings.Replace(sampleProfile, `"command": ["rustc"`, `"also": [{"path": ["bin"], "command": ["cargo"], "pattern": "(?<version>.*)"}], "command": ["rustc"`, 1),
	}
	for name, doc := range cases {
		if _, err := Decode([]byte(doc)); err == nil {
			t.Errorf("%s: Decode accepted %s", name, doc)
		}
	}
}

func TestResolveReplacesValuesWholeAndMergesObjects(t *testing.T) {
	p := mustProfile(t)
	got, err := p.Resolve(json.RawMessage(`{
	  "tasks": {"test": {"steps": [["cargo", "nextest", "run", "--package", "{component}"]]}},
	  "inputs": {"sources": ["src/**", "fixtures/**"]},
	  "toolchain": {"check": "warn"}
	}`))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if want := [][]string{{"cargo", "nextest", "run", "--package", "{component}"}}; !reflect.DeepEqual(got.Tasks[TaskTest].Steps, want) {
		t.Errorf("steps = %v, want %v", got.Tasks[TaskTest].Steps, want)
	}
	if got.Tasks[TaskTest].Reports == nil || len(got.Tasks[TaskTest].Reports.JUnit) != 1 {
		t.Errorf("the reports a test override does not name are kept: %+v", got.Tasks[TaskTest].Reports)
	}
	if want := []string{"src/**", "fixtures/**"}; !reflect.DeepEqual(got.Inputs["sources"], want) {
		t.Errorf("sources = %v, want %v", got.Inputs["sources"], want)
	}
	if got.Toolchain.Check != CheckWarn || got.Toolchain.Command[0] != "rustc" {
		t.Errorf("toolchain = %+v", got.Toolchain)
	}
	if !reflect.DeepEqual(got.Tasks[TaskLint], p.Tasks[TaskLint]) {
		t.Errorf("lint changed: %+v", got.Tasks[TaskLint])
	}
	if p.Inputs["sources"][0] != "src/**" || len(p.Inputs["sources"]) != 1 {
		t.Errorf("Resolve changed the shipped profile: %v", p.Inputs["sources"])
	}
}

func TestResolveRefusesAnInvalidOverride(t *testing.T) {
	p := mustProfile(t)
	for _, over := range []string{
		`{"id": "go"}`,
		`{"markers": ["go.mod"]}`,
		`{"tasks": {"test": {"stepz": []}}}`,
		`{"tasks": {"test": {"inputs": ["docs"]}}}`,
		`[1]`,
	} {
		if _, err := p.Resolve(json.RawMessage(over)); err == nil {
			t.Errorf("Resolve accepted %s", over)
		}
	}
	for _, empty := range []string{``, `null`, ` `} {
		got, err := p.Resolve(json.RawMessage(empty))
		if err != nil || !reflect.DeepEqual(got, p) {
			t.Errorf("Resolve(%q) = %v, %v", empty, got, err)
		}
	}
}

func TestTaskPatternsSplitProjectAndRootPatterns(t *testing.T) {
	p := mustProfile(t)
	project, root := p.TaskPatterns(TaskLint)
	if want := []string{"src/**", "Cargo.toml", "rust-toolchain.toml", "rust-toolchain"}; !reflect.DeepEqual(project, want) {
		t.Errorf("project = %v, want %v", project, want)
	}
	if want := []string{"Cargo.toml", "rust-toolchain.toml", "rust-toolchain"}; !reflect.DeepEqual(root, want) {
		t.Errorf("root = %v, want %v", root, want)
	}
	if _, root := p.TaskPatterns(TaskTest); !slices.Contains(root, "Cargo.lock") {
		t.Errorf("test reads the lockfile: %v", root)
	}
	if want := []string{"rust-toolchain.toml", "rust-toolchain"}; true {
		project, root := p.TaskPatterns(TaskBuild)
		if !reflect.DeepEqual(project, want) || !reflect.DeepEqual(root, want) {
			t.Errorf("an undeclared task reads the version files alone: %v %v", project, root)
		}
	}
	if project, root := p.TaskPatterns("fmt"); project != nil || root != nil {
		t.Errorf("no task reads nothing: %v %v", project, root)
	}
	if want := []string{"Cargo.lock", "Cargo.toml", "rust-toolchain", "rust-toolchain.toml"}; !reflect.DeepEqual(p.RootPatterns(), want) {
		t.Errorf("RootPatterns = %v", p.RootPatterns())
	}
}

func TestMatchPattern(t *testing.T) {
	for _, c := range []struct {
		pattern, name string
		want          bool
	}{
		{"src/**", "src/lib.rs", true},
		{"src/**", "src/a/b/c.rs", true},
		{"src/**", "tests/a.rs", false},
		{"**/*.xml", "target/nextest/ci/junit.xml", true},
		{"target/*.xml", "target/a/junit.xml", false},
		{"Cargo.toml", "Cargo.toml", true},
	} {
		if got := MatchPattern(c.pattern, c.name); got != c.want {
			t.Errorf("MatchPattern(%q, %q) = %v", c.pattern, c.name, got)
		}
	}
}

func TestAnOverrideOfTheStepsDropsTheCoverageFallback(t *testing.T) {
	p := mustProfile(t)
	task := p.Tasks[TaskTest]
	task.WithoutCoverage = &coverageFallback{Probe: []string{"false"}, Steps: [][]string{{"cargo", "test"}}}
	p.Tasks[TaskTest] = task

	resolved, err := p.Resolve(json.RawMessage(`{"tasks": {"test": {"steps": [["cargo", "nextest", "run"]]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Tasks[TaskTest].WithoutCoverage != nil {
		t.Errorf("replaced steps drop the fallback: %+v", resolved.Tasks[TaskTest].WithoutCoverage)
	}

	resolved, err = p.Resolve(json.RawMessage(`{"tasks": {"test": {"inputs": ["sources"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Tasks[TaskTest].WithoutCoverage == nil {
		t.Error("an override that keeps the steps keeps the fallback")
	}
}

func TestDecodeReadsTheTaskDirAndTheDelegation(t *testing.T) {
	delegated := strings.Replace(sampleProfile, `"id": "rust",`, `"id": "rust", "delegated": true,`, 1)
	delegated = strings.Replace(delegated, `"inputs": ["sources", "manifests"]}`, `"inputs": ["sources", "manifests"], "dir": "root"}`, 1)
	p, err := Decode([]byte(delegated))
	if err != nil {
		t.Fatal(err)
	}
	if !p.Delegated || p.Tasks[TaskLint].Dir != DirRoot || p.Tasks[TaskTest].Dir != "" {
		t.Errorf("delegated = %v, lint dir = %q, test dir = %q", p.Delegated, p.Tasks[TaskLint].Dir, p.Tasks[TaskTest].Dir)
	}
	if _, err := Decode([]byte(strings.Replace(delegated, `"dir": "root"`, `"dir": "elsewhere"`, 1))); err == nil || !strings.Contains(err.Error(), "dir:") {
		t.Errorf("an unknown dir is refused: %v", err)
	}
	if _, err := p.Resolve(json.RawMessage(`{"delegated": false}`)); err == nil || !strings.Contains(err.Error(), "delegated") {
		t.Errorf("an override cannot change the delegation: %v", err)
	}
	r, err := p.Resolve(json.RawMessage(`{"tasks": {"test": {"dir": "root"}}}`))
	if err != nil || r.Tasks[TaskTest].Dir != DirRoot {
		t.Errorf("an override sets a task's dir: %v %+v", err, r.Tasks[TaskTest])
	}
}
