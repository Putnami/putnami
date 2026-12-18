package build

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

// batchFixture is a go.work workspace of a library and two applications whose
// entrypoints share one package name, cmd/server.
func batchFixture(t *testing.T) *pctx.Context {
	t.Helper()
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.work", "go 1.22\n\nuse (\n\t./lib\n\t./alpha\n\t./beta\n)\n")
	write("lib/go.mod", "module example.com/lib\n\ngo 1.22\n")
	write("lib/lib.go", "package lib\n")
	for _, app := range []string{"alpha", "beta"} {
		write(app+"/go.mod", "module example.com/"+app+"\n\ngo 1.22\n")
		write(app+"/cmd/server/main.go", "package main\n\nfunc main() {}\n")
	}
	ctx := &pctx.Context{WorkspaceRoot: root, Params: pctx.Params{}}
	for _, project := range []struct{ name, kind string }{{"lib", "library"}, {"alpha", "application"}, {"beta", "application"}} {
		ref := pctx.ProjectRef{
			ID:         "/" + project.name,
			Name:       project.name,
			Path:       project.name,
			FullPath:   filepath.Join(root, project.name),
			OutputPath: filepath.Join(root, project.name, ".putnami", "out", "build"),
		}
		ctx.SelectedProjects = append(ctx.SelectedProjects, ref)
		member := ref
		member.Type = project.kind
		ctx.WorkspaceProjects = append(ctx.WorkspaceProjects, member)
	}
	ctx.Project = pctx.Project{Name: "lib", Path: "lib", FullPath: filepath.Join(root, "lib"), Type: "library"}
	ctx.OutputPath = ctx.SelectedProjects[0].OutputPath
	return ctx
}

// stubBatch replaces the batch's two seams and returns the `go build` argument
// lists and the members run alone.
func stubBatch(t *testing.T, fail bool) (*[][]string, *[]string) {
	t.Helper()
	var builds [][]string
	var alone []string
	var mu sync.Mutex
	savedBuild, savedAlone := runGoBuild, runMemberAlone
	t.Cleanup(func() { runGoBuild, runMemberAlone = savedBuild, savedAlone })
	runGoBuild = func(_ string, args []string, _ string, _ []string) ([]byte, error) {
		builds = append(builds, args)
		if fail {
			return []byte("# example.com/lib\nlib/lib.go:1:1: broken"), errors.New("exit status 1")
		}
		if i := slices.Index(args, "-o"); i >= 0 {
			if err := os.WriteFile(filepath.Join(args[i+1], "server"+binaryExt()), []byte("binary"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return nil, nil
	}
	runMemberAlone = func(member *batchMember, _ []string) batchResult {
		mu.Lock()
		defer mu.Unlock()
		alone = append(alone, member.ref.ID)
		return batchResult{ProjectID: member.ref.ID, Status: "OK"}
	}
	return &builds, &alone
}

func binaryExt() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

func batchResults(t *testing.T, data map[string]any) map[string]batchResult {
	t.Helper()
	raw, err := json.Marshal(data["batchResults"])
	if err != nil {
		t.Fatal(err)
	}
	var results []batchResult
	if err := json.Unmarshal(raw, &results); err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]batchResult, len(results))
	for _, result := range results {
		byID[result.ProjectID] = result
	}
	return byID
}

// One go.work serves the library in one `go build` without -o, the first
// server in a second, and the second server, of the same binary name, in a
// third. Each binary reaches its own member's output directory.
func TestABatchedCompileBuildsAGoWorkInOneGoBuildPerBinaryName(t *testing.T) {
	ctx := batchFixture(t)
	builds, alone := stubBatch(t, false)

	status, data, err := Run(ctx, jsonl.New(), []string{"--phase", "compile"})
	if err != nil || status != "OK" {
		t.Fatalf("Run = %s, %v", status, err)
	}
	if len(*alone) != 0 {
		t.Errorf("members run alone: %v, want none", *alone)
	}
	if len(*builds) != 3 {
		t.Fatalf("go build ran %d times, want 3: %v", len(*builds), *builds)
	}
	for i, want := range []string{"./lib/...", "./alpha/cmd/server", "./beta/cmd/server"} {
		got := strings.Join((*builds)[i], " ")
		if !strings.HasSuffix(got, " "+want) || strings.Count(got, "./") != 1 {
			t.Errorf("go build %d = %q, want %s alone", i, got, want)
		}
		if hasOutput := slices.Contains((*builds)[i], "-o"); hasOutput != (i > 0) {
			t.Errorf("go build %d = %q: -o only for a build of applications", i, got)
		}
	}

	results := batchResults(t, data)
	if got := results["/lib"]; got.Status != "OK" || got.Data["compileChecked"] != true {
		t.Errorf("library result = %+v, want a passed compile check", got)
	}
	for _, app := range []string{"alpha", "beta"} {
		got := results["/"+app]
		binary := filepath.Join(ctx.WorkspaceRoot, app, ".putnami", "out", "build", "bin", "server"+binaryExt())
		if got.Status != "OK" || len(got.Artifacts) != 1 || got.Artifacts[0].Path != binary {
			t.Errorf("%s result = %+v, want its own binary %s", app, got, binary)
		}
		if _, err := os.Stat(binary); err != nil {
			t.Errorf("%s binary: %v", app, err)
		}
	}
}

// A failed group runs each member alone, so no member's verdict depends on a
// neighbor.
func TestAFailedBatchedCompileRunsEachMemberAlone(t *testing.T) {
	ctx := batchFixture(t)
	_, alone := stubBatch(t, true)

	if status, _, err := Run(ctx, jsonl.New(), []string{"--phase", "compile"}); err != nil || status != "OK" {
		t.Fatalf("Run = %s, %v", status, err)
	}
	slices.Sort(*alone)
	if want := []string{"/alpha", "/beta", "/lib"}; !slices.Equal(*alone, want) {
		t.Errorf("members run alone = %v, want %v", *alone, want)
	}
}

// A parameter outside the common shape runs every member alone, and a set
// version-var fails every member: the batch carries one version.
func TestABatchedCompileOutsideTheCommonShapeRunsEachMemberAlone(t *testing.T) {
	ctx := batchFixture(t)
	builds, alone := stubBatch(t, false)
	ctx.Params = pctx.Params{"target": json.RawMessage(`"linux/amd64"`)}
	if _, _, err := Run(ctx, jsonl.New(), []string{"--phase", "compile"}); err != nil {
		t.Fatal(err)
	}
	if len(*builds) != 0 || len(*alone) != 3 {
		t.Errorf("target set: %d go build, %d alone; want 0 and 3", len(*builds), len(*alone))
	}

	*alone = nil
	ctx.Params = pctx.Params{"version-var": json.RawMessage(`"main.version"`)}
	ctx.Workspace.Version = "1.2.3"
	_, data, err := Run(ctx, jsonl.New(), []string{"--phase", "compile"})
	if err != nil {
		t.Fatal(err)
	}
	for id, result := range batchResults(t, data) {
		if result.Status != "FAILED" {
			t.Errorf("%s with version-var = %s, want FAILED", id, result.Status)
		}
	}
	if len(*alone) != 0 {
		t.Errorf("version-var ran %v alone, want none", *alone)
	}
}

func TestGoBinaryNameSkipsAMajorVersionSuffix(t *testing.T) {
	for importPath, want := range map[string]string{
		"example.com/app/cmd/server": "server",
		"example.com/app/v2":         "app",
		"example.com/app":            "app",
		"v2":                         "v2",
		"example.com/tool/v1":        "v1",
		"example.com/tool/v0":        "v0",
		"example.com/tool/v02":       "v02",
	} {
		if got := goBinaryName(importPath); got != want {
			t.Errorf("goBinaryName(%q) = %q, want %q", importPath, got, want)
		}
	}
}

// A member run alone reads back the events its solo run writes.
func TestCaptureSoloReadsTheEventsOfTheSoloRun(t *testing.T) {
	result := captureSolo("/app", func(emit *jsonl.Emitter) (string, map[string]any, error) {
		emit.DiagnosticWithCode("error", "undefined: x", "app/main.go", 3, 2, "")
		emit.Artifact("app", "app", "binary", "/out/app")
		emit.Metric("binary-size", 42, "bytes")
		return "FAILED", map[string]any{"binaryPaths": []string{}}, nil
	})
	if result.Status != "FAILED" || result.Summary.Errors != 1 {
		t.Fatalf("result = %+v, want FAILED with one error", result)
	}
	if d := result.Diagnostics[0]; d.File != "app/main.go" || d.Line != 3 || d.Column != 2 || d.Description != "undefined: x" {
		t.Errorf("diagnostic = %+v", d)
	}
	if len(result.Artifacts) != 1 || result.Artifacts[0].Path != "/out/app" {
		t.Errorf("artifacts = %+v", result.Artifacts)
	}
	if len(result.Metrics) != 1 || result.Metrics[0].Value != 42 {
		t.Errorf("metrics = %+v", result.Metrics)
	}
}

// A library's own main package never lands in an application's output: the
// real go command builds the libraries without -o. The library holds a main
// package named server, as the application's entrypoint is.
func TestABatchedCompileKeepsALibraryMainOutOfAnApplicationOutput(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go command")
	}
	ctx := batchFixture(t)
	ctx.SelectedProjects = ctx.SelectedProjects[:2]
	root := ctx.WorkspaceRoot
	for rel, content := range map[string]string{
		"lib/examples/server/main.go": "package main\n\nfunc main() { println(\"library\") }\n",
		"alpha/cmd/server/main.go":    "package main\n\nfunc main() { println(\"alpha\") }\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	savedAlone := runMemberAlone
	t.Cleanup(func() { runMemberAlone = savedAlone })
	runMemberAlone = func(member *batchMember, _ []string) batchResult {
		t.Errorf("%s ran alone, want the batch", member.ref.ID)
		return batchResult{ProjectID: member.ref.ID, Status: "OK"}
	}
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOWORK", "")

	if status, _, err := Run(ctx, jsonl.New(), []string{"--phase", "compile"}); err != nil || status != "OK" {
		t.Fatalf("Run = %s, %v", status, err)
	}
	binary := filepath.Join(root, "alpha", ".putnami", "out", "build", "bin", "server"+binaryExt())
	out, err := exec.Command(binary).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", binary, err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "alpha" {
		t.Errorf("alpha's binary prints %q, want alpha", got)
	}
}

// The members a batch runs alone run a few at a time, each with its own
// events.
func TestMembersRunAloneRunConcurrentlyWithTheirOwnEvents(t *testing.T) {
	members := []*batchMember{{ref: pctx.ProjectRef{ID: "/a"}}, {ref: pctx.ProjectRef{ID: "/b"}}, {ref: pctx.ProjectRef{ID: "/c"}}}
	saved := runMemberAlone
	t.Cleanup(func() { runMemberAlone = saved })
	runMemberAlone = func(member *batchMember, _ []string) batchResult {
		return captureSolo(member.ref.ID, func(emit *jsonl.Emitter) (string, map[string]any, error) {
			emit.Diagnostic("error", "broken "+member.ref.ID, "", 0)
			return "FAILED", nil, nil
		})
	}
	results := make([]batchResult, len(members))
	runAlone(members, nil, results, func(i int) int { return i })
	for i, member := range members {
		got := results[i]
		if got.ProjectID != member.ref.ID || len(got.Diagnostics) != 1 || got.Diagnostics[0].Description != "broken "+member.ref.ID {
			t.Errorf("result %d = %+v, want %s's own diagnostic", i, got, member.ref.ID)
		}
	}
}
