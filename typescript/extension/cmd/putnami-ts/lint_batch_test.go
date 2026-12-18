package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/exec"
)

func TestRunLintBatchOneInvocationSplitsStatusesAndDiagnostics(t *testing.T) {
	mockBiomeResolution(t)
	ctx, root := makeLintBatchContext(t)

	var calls int
	var gotArgs []string
	mockAllExec(t, func(_ string, args []string, _ ...exec.Option) (*exec.Result, error) {
		calls++
		gotArgs = append([]string(nil), args...)
		return &exec.Result{
			Success:  false,
			ExitCode: 1,
			Stdout: `{
				"command":"check",
				"diagnostics":[
					{"category":"lint/a","severity":"error","message":"a failed","location":{"path":"packages/a/src/a.ts","start":{"line":2,"column":3}}},
					{"category":"lint/b","severity":"warning","message":"b warned","location":{"path":"packages/b/src/b.ts","start":{"line":4,"column":5}}}
				],
				"summary":{"errors":1,"warnings":1,"infos":0,"changed":0,"unchanged":0,"skipped":0}
			}`,
		}, nil
	})

	status, data, err := runLintBatch(ctx, lintBatchCombined)
	if err != nil {
		t.Fatalf("runLintBatch: %v", err)
	}
	if status != "OK" {
		t.Fatalf("aggregate status = %q, want protocol success", status)
	}
	if calls != 1 {
		t.Fatalf("Biome calls = %d, want one", calls)
	}
	for _, want := range []string{
		"packages/a",
		"packages/b",
		"--assist-enabled=true",
		"--enforce-assist=false",
		"--max-diagnostics=none",
	} {
		if !slices.Contains(gotArgs, want) {
			t.Fatalf("batch args %v missing %q", gotArgs, want)
		}
	}

	results, ok := data["batchResults"].([]lintBatchProjectResult)
	if !ok || len(results) != 2 {
		t.Fatalf("batchResults = %#v", data["batchResults"])
	}
	if results[0].ProjectID != "/packages/a" || results[0].Status != "FAILED" ||
		len(results[0].Diagnostics) != 1 || results[0].Diagnostics[0].File != "packages/a/src/a.ts" {
		t.Fatalf("project a result = %+v", results[0])
	}
	if results[1].ProjectID != "/packages/b" || results[1].Status != "OK" ||
		len(results[1].Diagnostics) != 1 || results[1].Summary.Warnings != 1 {
		t.Fatalf("project b result = %+v", results[1])
	}
	if root == "" {
		t.Fatal("fixture root unexpectedly empty")
	}
}

func TestRunLintCheckBatchNamesEachRewrittenFileOnItsProject(t *testing.T) {
	mockBiomeResolution(t)
	ctx, root := makeLintBatchContext(t)
	for _, file := range []string{"packages/a/src/a.ts", "packages/b/src/b.ts"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, file)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, file), []byte("let a=1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mockAllExec(t, func(_ string, _ []string, _ ...exec.Option) (*exec.Result, error) {
		if err := os.WriteFile(filepath.Join(root, "packages/b/src/b.ts"), []byte("const a = 1;\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return &exec.Result{Success: true, Stdout: `{"command":"lint","diagnostics":[],"summary":{"errors":0,"warnings":0,"infos":0}}`}, nil
	})

	_, data, err := runLintBatch(ctx, lintBatchCheck)
	if err != nil {
		t.Fatalf("runLintBatch: %v", err)
	}
	results := data["batchResults"].([]lintBatchProjectResult)
	if len(results[0].Diagnostics) != 0 {
		t.Fatalf("project a names %+v", results[0].Diagnostics)
	}
	if len(results[1].Diagnostics) != 0 || results[1].Status != "OK" {
		t.Fatalf("project b result = %+v, want no diagnostic", results[1])
	}
	// The names reach a summary every output mode prints.
	wantSummary := "lint --fix rewrote 1 file in b; review the change and commit it:\n  packages/b/src/b.ts"
	if got, _ := results[1].Data["visibleSummary"].(string); got != wantSummary {
		t.Fatalf("project b visible summary = %q, want %q", got, wantSummary)
	}
	if results[0].Data != nil {
		t.Fatalf("project a data = %v, want none", results[0].Data)
	}
}

func TestRunLintFormatBatchWritesEverySelectedProject(t *testing.T) {
	mockBiomeResolution(t)
	ctx, root := makeLintBatchContext(t)
	aFile := filepath.Join(root, "packages", "a", "src", "a.ts")
	bFile := filepath.Join(root, "packages", "b", "src", "b.ts")
	for _, file := range []string{aFile, bFile} {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("before"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var calls int
	mockAllExec(t, func(_ string, args []string, _ ...exec.Option) (*exec.Result, error) {
		calls++
		if !slices.Contains(args, "--write") || !slices.Contains(args, "packages/a") || !slices.Contains(args, "packages/b") {
			t.Fatalf("format batch args = %v", args)
		}
		for _, file := range []string{aFile, bFile} {
			if err := os.WriteFile(file, []byte("after"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return &exec.Result{
			Success:  true,
			ExitCode: 0,
			Stdout:   `{"diagnostics":[],"summary":{"errors":0,"warnings":0,"infos":0,"changed":2,"unchanged":0,"skipped":0}}`,
		}, nil
	})

	status, data, err := runLintBatch(ctx, lintBatchFormat)
	if err != nil || status != "OK" {
		t.Fatalf("format batch status=%q err=%v", status, err)
	}
	if calls != 1 {
		t.Fatalf("format calls = %d, want one", calls)
	}
	results := data["batchResults"].([]lintBatchProjectResult)
	if len(results) != 2 || results[0].Status != "OK" || results[1].Status != "OK" {
		t.Fatalf("format split results = %+v", results)
	}
	for _, file := range []string{aFile, bFile} {
		if content, err := os.ReadFile(file); err != nil || string(content) != "after" {
			t.Fatalf("fix write %s = %q, %v", file, content, err)
		}
	}
}

func makeLintBatchContext(t *testing.T) (*pctx.Context, string) {
	t.Helper()
	ctx, root := makeTestCtx(t)
	for _, path := range []string{"packages/a", "packages/b"} {
		if err := os.MkdirAll(filepath.Join(root, path), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx.SelectedProjects = []pctx.ProjectRef{
		{ID: "/packages/a", Name: "a", Path: "packages/a", FullPath: filepath.Join(root, "packages/a")},
		{ID: "/packages/b", Name: "b", Path: "packages/b", FullPath: filepath.Join(root, "packages/b")},
	}
	ctx.Params = pctx.Params{
		"fix":             []byte("true"),
		"max-diagnostics": []byte("10"),
	}
	return ctx, root
}

func TestRewrittenSummaryNamesTheFirstFilesAndCountsTheRest(t *testing.T) {
	files := make([]string, rewrittenSummaryMaxFiles+7)
	for i := range files {
		files[i] = fmt.Sprintf("web/src/f%04d.ts", i)
	}
	summary := rewrittenSummary("web", files)
	lines := strings.Split(summary, "\n")
	if want := rewrittenSummaryMaxFiles + 2; len(lines) != want {
		t.Fatalf("summary has %d lines, want %d", len(lines), want)
	}
	if lines[0] != fmt.Sprintf("lint --fix rewrote %d files in web; review the change and commit it:", len(files)) {
		t.Fatalf("first line = %q", lines[0])
	}
	if last := lines[len(lines)-1]; last != "  and 7 more" {
		t.Fatalf("last line = %q, want the count of the files it does not name", last)
	}
	if rewrittenSummary("web", nil) != "" {
		t.Fatal("a lint that rewrote nothing has a summary")
	}
}
