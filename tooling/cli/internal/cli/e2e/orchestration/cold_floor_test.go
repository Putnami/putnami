package orchestration

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// coldFloorProjects are the Go projects of the cold floor workspace, in the
// order each depends on the one before: two libraries and an application,
// one module each, joined by go.work, as a repository lays them out.
var coldFloorProjects = []string{"fa", "fb", "fc"}

// coldFloorFiles is the cold floor workspace. Each project turns coverage
// off, as the cold run of a large workspace measures orchestration with it.
func coldFloorFiles() map[string]string {
	files := map[string]string{
		".gitignore": ".putnami\n.gen\ndist\n",
		"putnami.workspace.json": `{"name": "floor", "extensions": ["/.ext/go", "/.ext/dev"], "includes": ["pkgs/*"],` +
			` "registries": ` + registries + `}` + "\n",
	}
	work := "go 1.26\n\nuse (\n"
	for i, name := range coldFloorProjects {
		dir := "pkgs/" + name + "/"
		work += "\t./pkgs/" + name + "\n"
		kind, pkg := "library", name
		if i == len(coldFloorProjects)-1 {
			kind, pkg = "application", "main"
		}
		deps, mod, imports, calls := "", "module floor/"+name+"\n\ngo 1.26\n", "", ""
		if i > 0 {
			dep := coldFloorProjects[i-1]
			deps = `"/pkgs/` + dep + `"`
			var closure []string
			closure = append(closure, coldFloorProjects[:i]...)
			mod += "\nrequire (\n"
			for _, c := range closure {
				mod += "\tfloor/" + c + " v0.0.0\n"
			}
			mod += ")\n\nreplace (\n"
			for _, c := range closure {
				mod += "\tfloor/" + c + " => ../" + c + "\n"
			}
			mod += ")\n"
			imports = "import \"floor/" + dep + "\"\n\n"
			calls = " + " + dep + ".Value()"
		}
		files[dir+"putnami.json"] = `{"name": "` + name + `", "type": "` + kind + `", "extensions": ["@putnami/go"],` +
			` "dependencies": [` + deps + `], "options": {"test": {"coverage": false, "coverage-threshold": 0}}}` + "\n"
		files[dir+"go.mod"] = mod
		body := "package " + pkg + "\n\n" + imports +
			fmt.Sprintf("// Value is %d plus the value of the package it imports.\nfunc Value() int { return %d%s }\n", i+1, i+1, calls)
		if pkg == "main" {
			body += "\nfunc main() { println(Value()) }\n"
		}
		files[dir+"value.go"] = body
		files[dir+"value_test.go"] = "package " + pkg + "\n\nimport \"testing\"\n\nfunc TestValue(t *testing.T) {\n" +
			fmt.Sprintf("\tif Value() < %d {\n\t\tt.Fatal(Value())\n\t}\n}\n", i+1)
	}
	files["go.work"] = work + ")\n"
	return files
}

// coldFloorGoCalls is the floor of the go processes a cold `build,test` of n Go
// projects starts, by subcommand, each with its reason:
//
//   - env: 2 + n, call by call. First, once per run, the Go toolchain's
//     settings command of the engine, go env GOOS GOARCH CGO_ENABLED: a cold
//     run finds no settings record to hold its answer. Second, once per run
//     that ran the settings command and prepared putnami-go, putnami-go's
//     settings witness: one go env -json of the settings variables, GOROOT,
//     GOENV, GOFIPS140, GOFLAGS, GOHOSTOS, GOHOSTARCH, GOVERSION and CC gives
//     the answer it names, the files that answer read and the default C
//     compiler cgo looks up, so the next run holds the answer and starts no
//     go env. Then, once per project, the test identity's toolchain and
//     platform: go env -json GOVERSION GOOS GOARCH, in the test environment.
//   - mod: go mod tidy, once per project: tidy brings go.mod and go.sum in
//     step with the sources in a local run.
//   - build: go build, once per batch: the projects ready together share
//     one, in one Go workspace (doc/adr/a-batched-artifact-task-keys-each-project-alone.md).
//   - list: the test identity's two listings, once per project that has a Go
//     dependency, which the chain gives every project but the first: go list
//     -m of the modules its go.mod requires, and go list -export -deps of its
//     dependencies' packages, which names them by content. The identity lists
//     no package of the project itself.
//   - test: go test, once per batch: the projects ready together share one.
//
// No job asks a go command its release: the extension reads it from the
// binary or its Go root. No test batch lists packages without coverage.
func coldFloorGoCalls(n, buildBatches, testBatches int) map[string]int {
	return map[string]int{"env": 2 + n, "mod": n, "build": buildBatches, "list": 2 * (n - 1), "test": testBatches}
}

// TestAColdGoRunStartsTheFloorOfGoProcesses holds the go processes of a cold
// `build,test --all` on a workspace of three Go projects, two libraries and an
// application in a chain, at the floor coldFloorGoCalls states: every task
// executed, with empty Go build and module caches. Each go process starts
// more: the compiler's, the assembler's and the linker's version probes, and
// the packages it compiles. An extra go call fails the test.
func TestAColdGoRunStartsTheFloorOfGoProcesses(t *testing.T) {
	repotest.Require(t)
	clitest.RequireShell(t)
	if runtime.GOOS != "linux" {
		t.Skip("the fake go command reads the process tree from /proc")
	}
	tc := goWitnessCase(t)
	tc.name, tc.files, tc.provisioned = "go-floor", coldFloorFiles(), nil
	tc.command = []string{"build,test", "--all"}
	t.Setenv("GOENV", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPACKAGESDRIVER", "off")
	root := prepareExtensionCase(t, t.TempDir(), tc)
	logPath := filepath.Join(t.TempDir(), "go-calls.jsonl")
	fakeRoot := writeFakeGoRoot(t, goRoot(t), logPath, false)
	t.Setenv("GOROOT", fakeRoot)
	t.Setenv("PATH", filepath.Join(fakeRoot, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))

	// The first run builds the extension runtimes and records the
	// workspace's Go, as on a machine that ran before.
	if code, out := clitest.RunGateArgs(t, root, tc.command...); code != 0 {
		t.Fatalf("putnami %v exit %d:\n%s", tc.command, code, out)
	}
	clitest.ForgetTaskHistory(t, root)
	clitest.SettleWorkTree(t, root)
	// The counted run is cold: it finds no settings record of the fake go,
	// as the first run after the go command changed. So it runs the settings
	// command and asks putnami-go, whose runtime it prepares, what the answer
	// read; the record the first run may leave would hold the answer instead.
	forgetSettingsRecords(t, root, fakeRoot)
	goCache := t.TempDir()
	chmodCleanup(t, goCache)
	t.Setenv("PUTNAMI_GO_CACHE_DIR", goCache)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if err := os.WriteFile(logPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := clitest.RunGateArgs(t, root, append(tc.command, "--no-cache")...); code != 0 {
		t.Fatalf("putnami %v --no-cache exit %d:\n%s", tc.command, code, out)
	}

	records := readGoCalls(t, logPath)
	got := map[string][]string{}
	for _, record := range records {
		if record.Detached {
			t.Errorf("go %s descends from no run", strings.Join(record.Args, " "))
			continue
		}
		subcommand := "(none)"
		if len(record.Args) > 0 {
			subcommand = record.Args[0]
		}
		got[subcommand] = append(got[subcommand], strings.Join(record.Args, " "))
	}
	batches := map[string]int{}
	for _, subcommand := range []string{"build", "test"} {
		batches[subcommand] = len(got[subcommand])
		if batches[subcommand] < 1 || batches[subcommand] > len(coldFloorProjects) {
			t.Errorf("go %s ran %d times for %d projects", subcommand, batches[subcommand], len(coldFloorProjects))
		}
	}
	want := coldFloorGoCalls(len(coldFloorProjects), batches["build"], batches["test"])
	var problems []string
	for subcommand, calls := range got {
		if len(calls) > want[subcommand] {
			problems = append(problems, fmt.Sprintf("go %s ran %d times, the floor is %d:\n  go %s",
				subcommand, len(calls), want[subcommand], strings.Join(calls, "\n  go ")))
		}
	}
	for subcommand, n := range want {
		if len(got[subcommand]) < n {
			problems = append(problems, fmt.Sprintf("go %s ran %d times, below the floor of %d: lower the floor",
				subcommand, len(got[subcommand]), n))
		}
	}
	t.Logf("a cold run started %d go processes", len(records))
	if len(problems) > 0 {
		sort.Strings(problems)
		t.Fatal(strings.Join(problems, "\n"))
	}
}
