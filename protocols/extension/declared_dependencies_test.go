package extension

import (
	"encoding/json"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
)

// declaredDependenciesManifest is a manifest whose one task keys go.sum
// through its modules port, rewrites its sources under fix, and carries the
// given declaration.
func declaredDependenciesManifest(declares *TaskDeclaration) *Manifest {
	return &Manifest{
		Name:     "sample/declared-dependencies",
		Commands: map[string]CommandDefinition{"lint": {Run: []PipelineStep{{ID: "check", Task: "check"}}}},
		Tasks: map[string]TaskDefinition{"check": {
			Kind:    "command",
			Command: "check",
			Inputs: map[string]TaskInputPort{
				"modules":   {From: TaskInputFromProject, Files: []string{"go.mod", "go.sum"}},
				"workspace": {From: TaskInputFromWorkspace, Files: []string{"go.work", "go.work.sum"}},
				"fix":       {From: TaskInputFromParams},
				"GOFLAGS":   {From: TaskInputFromEnv},
			},
			Writes:   []ResourceRef{{ID: ResourceIDSources}},
			Declares: declares,
		}},
	}
}

func dependencyDiagnostics(diags []diag.Diagnostic, suffix string) []diag.Diagnostic {
	var found []diag.Diagnostic
	for _, d := range diags {
		if strings.Contains(d.Field, ".declares."+suffix) {
			found = append(found, d)
		}
	}
	return found
}

// Both members raise no floor: the lockfile is keyed through a port an older
// reader keys too, and an older reader treats the task as a rewriter on every
// run, as the newer one does.
func TestRequiredCLIContract_DeclaredDependenciesKeepTheStamp(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-task-declares-its-dependencies-and-writes",
		"declared-dependencies-keep-the-stamp")
	m := declaredDependenciesManifest(&TaskDeclaration{
		MutatesSources:      true,
		MutatesSourcesUnder: "fix",
		Dependencies:        []DeclaredDependency{{Ecosystem: "go", Input: "modules", Lockfile: "go.sum"}},
	})
	if diags := ValidateManifest(m); len(dependencyDiagnostics(diags, "")) > 0 {
		t.Fatalf("a valid declaration is refused: %v", diags)
	}
	without := declaredDependenciesManifest(&TaskDeclaration{MutatesSources: true})
	if got, want := RequiredCLIContract(m), RequiredCLIContract(without); got != want {
		t.Fatalf("RequiredCLIContract = %d, want %d, the stamp of the same manifest without the members", got, want)
	}
	if got := RequiredCLIContract(m); got >= protocolcli.DeclaredDependenciesContract {
		t.Fatalf("RequiredCLIContract = %d, want below %d", got, protocolcli.DeclaredDependenciesContract)
	}
}

// A dependency names a file input of the task that lists the lockfile
// literally, so the key holds the lockfile; every other shape is refused.
func TestValidateManifest_ADependencyNamesTheInputThatKeysItsLockfile(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-task-declares-its-dependencies-and-writes",
		"a-dependency-whose-lockfile-no-input-keys-is-refused")
	cases := map[string][]DeclaredDependency{
		"unknown input":       {{Ecosystem: "go", Input: "missing", Lockfile: "go.sum"}},
		"params input":        {{Ecosystem: "go", Input: "fix", Lockfile: "go.sum"}},
		"env input":           {{Ecosystem: "go", Input: "GOFLAGS", Lockfile: "go.sum"}},
		"lockfile not listed": {{Ecosystem: "npm", Input: "modules", Lockfile: "bun.lock"}},
		"other port's file":   {{Ecosystem: "go", Input: "workspace", Lockfile: "go.sum"}},
		"pattern lockfile":    {{Ecosystem: "go", Input: "modules", Lockfile: "*.sum"}},
		"unclean lockfile":    {{Ecosystem: "go", Input: "modules", Lockfile: "./go.sum"}},
		"selector lockfile":   {{Ecosystem: "go", Input: "modules", Lockfile: "git:go.sum"}},
		"bad ecosystem":       {{Ecosystem: "Go Modules", Input: "modules", Lockfile: "go.sum"}},
		"duplicate":           {{Ecosystem: "go", Input: "modules", Lockfile: "go.sum"}, {Ecosystem: "go", Input: "modules", Lockfile: "go.sum"}},
		"empty list":          {},
	}
	for name, dependencies := range cases {
		m := declaredDependenciesManifest(&TaskDeclaration{MutatesSources: true, Dependencies: dependencies})
		found := dependencyDiagnostics(ValidateManifest(m), "dependencies")
		if len(found) == 0 {
			t.Errorf("%s: accepted, want an invalid-dependency diagnostic", name)
			continue
		}
		for _, d := range found {
			if d.Code != "invalid-dependency" {
				t.Errorf("%s: diagnostic code %q, want invalid-dependency: %v", name, d.Code, d)
			}
		}
	}

	// An exclusion drops the lockfile from the key whatever its position or
	// form, so a port that excludes it does not key it.
	for _, files := range [][]string{
		{"go.mod", "go.sum", "!go.sum"},
		{"!go.sum", "go.mod", "go.sum"},
		{"go.mod", "go.sum", "!*.sum"},
		{"**/*", "!**/*.sum", "go.sum"},
	} {
		excluded := declaredDependenciesManifest(&TaskDeclaration{MutatesSources: true,
			Dependencies: []DeclaredDependency{{Ecosystem: "go", Input: "modules", Lockfile: "go.sum"}}})
		excluded.Tasks["check"].Inputs["modules"] = TaskInputPort{From: TaskInputFromProject, Files: files}
		if found := dependencyDiagnostics(ValidateManifest(excluded), "dependencies"); len(found) == 0 {
			t.Errorf("a lockfile the port %v excludes is accepted", files)
		}
	}

	closure := declaredDependenciesManifest(&TaskDeclaration{MutatesSources: true,
		Dependencies: []DeclaredDependency{{Ecosystem: "go", Input: "closure", Lockfile: "go.sum"}}})
	closure.Tasks["check"].Inputs["closure"] = TaskInputPort{From: TaskInputFromClosure, Files: []string{"**/*.go", "go.sum"}}
	if found := dependencyDiagnostics(ValidateManifest(closure), "dependencies"); len(found) > 0 {
		t.Errorf("a closure port that lists the lockfile is refused: %v", found)
	}
}

// A parameter-gated mutation qualifies a declared mutation and names a
// parameter input, so the parameter is in the task's key.
func TestValidateManifest_AMutationUnderAParameterNamesAParameterInput(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-task-declares-its-dependencies-and-writes",
		"a-mutation-under-a-parameter-names-a-parameter-input")
	valid := declaredDependenciesManifest(&TaskDeclaration{MutatesSources: true, MutatesSourcesUnder: "fix"})
	if found := dependencyDiagnostics(ValidateManifest(valid), "mutatesSourcesUnder"); len(found) > 0 {
		t.Fatalf("a mutation under a parameter input is refused: %v", found)
	}
	for name, declares := range map[string]*TaskDeclaration{
		"without mutatesSources": {MutatesSourcesUnder: "fix"},
		"unknown parameter":      {MutatesSources: true, MutatesSourcesUnder: "write"},
		"env input":              {MutatesSources: true, MutatesSourcesUnder: "GOFLAGS"},
		"file input":             {MutatesSources: true, MutatesSourcesUnder: "modules"},
	} {
		m := declaredDependenciesManifest(declares)
		if name == "without mutatesSources" {
			task := m.Tasks["check"]
			task.Writes = nil
			m.Tasks["check"] = task
		}
		if found := dependencyDiagnostics(ValidateManifest(m), "mutatesSourcesUnder"); len(found) == 0 {
			t.Errorf("%s: accepted, want a diagnostic on mutatesSourcesUnder", name)
		}
	}
}

// The task contract digest holds both members, so a task that declares one is
// keyed once anew, and normalization makes the digest independent of the
// order the dependencies are written in.
func TestTaskContractDigest_HoldsTheDeclaredDependencies(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-task-declares-its-dependencies-and-writes",
		"the-contract-digest-holds-the-declared-dependencies")
	base := declaredDependenciesManifest(&TaskDeclaration{MutatesSources: true}).Tasks["check"]
	gated := declaredDependenciesManifest(&TaskDeclaration{MutatesSources: true, MutatesSourcesUnder: "fix"}).Tasks["check"]
	one := []DeclaredDependency{{Ecosystem: "go", Input: "modules", Lockfile: "go.sum"}, {Ecosystem: "go", Input: "workspace", Lockfile: "go.work.sum"}}
	reversed := []DeclaredDependency{one[1], one[0]}
	declared := declaredDependenciesManifest(&TaskDeclaration{MutatesSources: true, Dependencies: one}).Tasks["check"]
	reordered := declaredDependenciesManifest(&TaskDeclaration{MutatesSources: true, Dependencies: reversed}).Tasks["check"]

	if TaskContractDigest(base) == TaskContractDigest(gated) {
		t.Error("mutatesSourcesUnder does not move the contract digest")
	}
	if TaskContractDigest(base) == TaskContractDigest(declared) {
		t.Error("dependencies do not move the contract digest")
	}
	if TaskContractDigest(declared) != TaskContractDigest(reordered) {
		t.Error("the contract digest depends on the order the dependencies are written in")
	}
}

// A manifest that declares the members round-trips through the strict parser.
func TestParseManifest_ReadsTheDeclaredDependencies(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-task-declares-its-dependencies-and-writes",
		"declared-dependencies-keep-the-stamp")
	m := declaredDependenciesManifest(&TaskDeclaration{
		MutatesSources:      true,
		MutatesSourcesUnder: "fix",
		Dependencies:        []DeclaredDependency{{Ecosystem: "go", Input: "modules", Lockfile: "go.sum"}},
	})
	m.Version = "1.0.0"
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	parsed, diags := ParseManifest(data)
	for _, d := range diags {
		if d.Severity == diag.Error && strings.Contains(d.Field, "declares") {
			t.Fatalf("ParseManifest refused the declaration: %v", d)
		}
	}
	if parsed == nil {
		t.Fatalf("ParseManifest returned no manifest: %v", diags)
	}
	got := parsed.Tasks["check"].Declares
	if got == nil || got.MutatesSourcesUnder != "fix" || len(got.Dependencies) != 1 || got.Dependencies[0].Lockfile != "go.sum" {
		t.Fatalf("parsed declaration = %+v", got)
	}
}

// A task names the files of its project it rewrites in place: literal paths a
// project input keys, the narrow form of mutatesSources, which it excludes.
func TestValidateManifest_ARewriteNamesAKeyedProjectFile(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-task-declares-its-dependencies-and-writes",
		"a-rewrite-names-a-keyed-project-file")
	rewriting := func(rewrites []string, mutates bool) *Manifest {
		m := declaredDependenciesManifest(&TaskDeclaration{MutatesSources: mutates, Rewrites: rewrites})
		if !mutates {
			task := m.Tasks["check"]
			task.Writes = nil
			m.Tasks["check"] = task
		}
		return m
	}
	if found := dependencyDiagnostics(ValidateManifest(rewriting([]string{"go.mod", "go.sum"}, false)), "rewrites"); len(found) > 0 {
		t.Fatalf("rewrites of keyed project files are refused: %v", found)
	}
	for name, rewrites := range map[string][]string{
		"empty":          {},
		"unkeyed file":   {"go.work"},
		"workspace file": {"go.work.sum"},
		"pattern":        {"*.mod"},
		"selector":       {"git:go.mod"},
		"unclean":        {"./go.mod"},
		"duplicate":      {"go.mod", "go.mod"},
	} {
		if found := dependencyDiagnostics(ValidateManifest(rewriting(rewrites, false)), "rewrites"); len(found) == 0 {
			t.Errorf("%s: accepted, want an invalid-rewrite diagnostic", name)
		}
	}
	if found := dependencyDiagnostics(ValidateManifest(rewriting([]string{"go.mod"}, true)), "rewrites"); len(found) == 0 {
		t.Error("rewrites beside mutatesSources is accepted")
	}
	if got, want := RequiredCLIContract(rewriting([]string{"go.mod"}, false)), RequiredCLIContract(rewriting(nil, false)); got != want {
		t.Errorf("RequiredCLIContract = %d with rewrites, want %d: the member raises no floor", got, want)
	}
	a := rewriting([]string{"go.mod", "go.sum"}, false).Tasks["check"]
	b := rewriting([]string{"go.sum", "go.mod"}, false).Tasks["check"]
	none := rewriting(nil, false).Tasks["check"]
	if TaskContractDigest(a) != TaskContractDigest(b) {
		t.Error("the contract digest depends on the order the rewrites are written in")
	}
	if TaskContractDigest(a) == TaskContractDigest(none) {
		t.Error("rewrites do not move the contract digest")
	}
}
