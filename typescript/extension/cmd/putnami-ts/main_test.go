package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	stdexec "os/exec"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/protocol/infra"
	registry "go.putnami.dev/protocol/registry"
	wsproto "go.putnami.dev/protocol/workspace"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/exec"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/sdk/extension/specreport"
	"go.putnami.dev/typescript/extension/internal/build"
	"go.putnami.dev/typescript/extension/internal/hooks"
	"go.putnami.dev/typescript/extension/internal/lint"
	"go.putnami.dev/typescript/extension/internal/parse"
	"go.putnami.dev/typescript/extension/internal/testjob"
	"go.putnami.dev/typescript/extension/internal/toolchain"
)

// mockBunResolution sets up a mock for bun resolution that returns a fake path
// for every job.
func mockBunResolution(t *testing.T) {
	t.Helper()
	orig := resolveBunBin
	t.Cleanup(func() { resolveBunBin = orig })
	resolveBunBin = func() (string, error) { return "/mock/bun", nil }
}

// mockBiomeResolution sets up mocks for biome resolution.
func mockBiomeResolution(t *testing.T) {
	t.Helper()
	origBin := resolveBiomeBinFn
	origConfig := resolveBiomeConfigFn
	t.Cleanup(func() {
		resolveBiomeBinFn = origBin
		resolveBiomeConfigFn = origConfig
	})
	resolveBiomeBinFn = func(_, _ string) (string, error) { return "/mock/biome", nil }
	resolveBiomeConfigFn = func(_, _, _ string) string { return "/mock/biome.json" }
}

// mockAllExec mocks exec in all internal packages with a success result.
// The compile's bun --version probe answers Bun 1.4.0, a release that compiles
// without bytecode, so fn sees only the commands a test asserts on.
func mockAllExec(t *testing.T, fn func(string, []string, ...exec.Option) (*exec.Result, error)) {
	t.Helper()
	t.Cleanup(build.SetExecRunForTesting(func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		if slices.Equal(args, []string{"--version"}) {
			return &exec.Result{Success: true, Stdout: "1.4.0\n"}, nil
		}
		return fn(name, args, opts...)
	}))
	t.Cleanup(testjob.SetExecRunForTesting(fn))
	t.Cleanup(hooks.SetExecRunForTesting(fn))
	t.Cleanup(lint.SetExecRunForTesting(fn))
	origWs := wsExecRunFunc
	t.Cleanup(func() { wsExecRunFunc = origWs })
	wsExecRunFunc = fn
}

func successExec(_ string, _ []string, _ ...exec.Option) (*exec.Result, error) {
	return &exec.Result{Success: true, ExitCode: 0}, nil
}

func writeExtensionConfigDefaults(t *testing.T, extensionRoot string) {
	t.Helper()
	configDir := filepath.Join(extensionRoot, "config")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "biome.json"), []byte("{\"root\":false}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "tsconfig.json"), []byte("{\n  \"compilerOptions\": {\n    \"strict\": true\n  }\n}\n"), 0644); err != nil {
		t.Fatal(err)
	}
}

func makeTestCtx(t *testing.T) (*pctx.Context, string) {
	t.Helper()
	return makeTestCtxAt(t, t.TempDir())
}

// makeTestCtxAt is makeTestCtx for a caller-chosen workspace root, so a test can
// run the same project under two different parent directories.
func makeTestCtxAt(t *testing.T, dir string) (*pctx.Context, string) {
	t.Helper()
	outputDir := filepath.Join(dir, "output")
	os.MkdirAll(outputDir, 0755)
	os.MkdirAll(filepath.Join(dir, "project"), 0755)
	os.WriteFile(filepath.Join(dir, "project", "package.json"), []byte(`{"name":"@test/pkg"}`), 0644)

	ctx := &pctx.Context{
		WorkspaceRoot: dir,
		OutputPath:    outputDir,
		Project: pctx.Project{
			Name: "@test/pkg",
			Path: "project",
		},
		Extension: pctx.Extension{
			Name: "@putnami/typescript",
			Root: dir,
		},
		Params: pctx.Params{},
	}
	return ctx, dir
}

// ---- plural ----

func TestPlural_One(t *testing.T) {
	if got := plural(1); got != "" {
		t.Errorf("plural(1) = %q, want empty", got)
	}
}

func TestCapabilityDiagnosticPattern(t *testing.T) {
	output := "capability manifest validation failed:\n" +
		"[capabilities.missing_required_provider] requiredCapabilities[0].requires[2]: project \"orders\" required capability sql declared by src/sql.ts needs readiness"
	event := captureCapabilityDiagnostic(t, output)
	if event["type"] != "diagnostic" || event["code"] != "capabilities.missing_required_provider" {
		t.Fatalf("event = %#v, want coded diagnostic", event)
	}
	message, _ := event["message"].(string)
	for _, context := range []string{"requiredCapabilities[0].requires[2]", `project "orders"`, "src/sql.ts"} {
		if !strings.Contains(message, context) {
			t.Errorf("message = %q, want context %q", message, context)
		}
	}
}

func TestHTTPRouteDiagnosticPattern(t *testing.T) {
	output := "HTTP route inventory validation failed:\n" +
		"[http_routes.unsupported_pattern] routes[3].path: catch-all patterns must be expanded"
	event := captureCapabilityDiagnostic(t, output)
	if event["type"] != "diagnostic" || event["code"] != "http_routes.unsupported_pattern" {
		t.Fatalf("event = %#v, want coded HTTP route diagnostic", event)
	}
	if message, _ := event["message"].(string); !strings.Contains(message, "routes[3].path") {
		t.Fatalf("message = %q, want field context", message)
	}
}

func captureCapabilityDiagnostic(t *testing.T, output string) map[string]any {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = w
	emitCapabilityDiagnostics(jsonl.New(), output)
	_ = w.Close()
	os.Stdout = original
	defer r.Close()
	var event map[string]any
	if err := json.NewDecoder(r).Decode(&event); err != nil {
		t.Fatalf("decode JSONL diagnostic: %v", err)
	}
	return event
}

func TestPlural_Zero(t *testing.T) {
	if got := plural(0); got != "s" {
		t.Errorf("plural(0) = %q, want 's'", got)
	}
}

func TestPlural_Many(t *testing.T) {
	if got := plural(5); got != "s" {
		t.Errorf("plural(5) = %q, want 's'", got)
	}
}

// ---- join ----

func TestJoin_Empty(t *testing.T) {
	if got := join(nil, ", "); got != "" {
		t.Errorf("join(nil) = %q, want empty", got)
	}
}

func TestJoin_Single(t *testing.T) {
	if got := join([]string{"hello"}, ", "); got != "hello" {
		t.Errorf("join([hello]) = %q, want 'hello'", got)
	}
}

func TestJoin_Multiple(t *testing.T) {
	if got := join([]string{"a", "b", "c"}, ", "); got != "a, b, c" {
		t.Errorf("join([a,b,c]) = %q, want 'a, b, c'", got)
	}
}

func TestJoin_DifferentSep(t *testing.T) {
	if got := join([]string{"x", "y"}, " | "); got != "x | y" {
		t.Errorf("join with pipe = %q, want 'x | y'", got)
	}
}

// ---- loadGenerateResult ----

func TestLoadGenerateResult_MissingFile(t *testing.T) {
	dir := t.TempDir()
	result := loadGenerateResult(dir)
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.Exports == nil {
		t.Error("expected non-nil exports map")
	}
	if result.Assets == nil {
		t.Error("expected non-nil assets map")
	}
}

func TestLoadGenerateResult_ValidFile(t *testing.T) {
	dir := t.TempDir()
	genDir := filepath.Join(dir, ".gen")
	os.MkdirAll(genDir, 0755)

	// The manifest stores project-relative paths so it survives being restored
	// into another checkout; loadGenerateResult hands callers absolute ones back.
	genResult := build.GenerateResult{
		Hash: "abc123",
		Exports: map[string]string{
			"version-info": ".gen/version.json",
		},
		Assets: map[string]string{
			"style.css": ".gen/public/style.css",
		},
	}
	data, _ := json.MarshalIndent(genResult, "", "  ")
	os.WriteFile(filepath.Join(genDir, "generate-result.json"), data, 0644)

	// The content hash stays out of the file (build.GenerateResult).
	if strings.Contains(string(data), "abc123") {
		t.Errorf("generate-result.json carries the content hash: %s", data)
	}
	result := loadGenerateResult(dir)
	if want := filepath.Join(dir, ".gen", "version.json"); result.Exports["version-info"] != want {
		t.Errorf("exports[version-info] = %q, want %q", result.Exports["version-info"], want)
	}
	if want := filepath.Join(dir, ".gen", "public", "style.css"); result.Assets["style.css"] != want {
		t.Errorf("assets[style.css] = %q, want %q", result.Assets["style.css"], want)
	}
}

// TestLoadGenerateResult_LegacyAbsolutePaths keeps a manifest written before
// the project-relative rule — or restored from a cache entry an older extension published — usable:
// an absolute value resolves to itself instead of being joined onto the project
// root into nonsense.
func TestLoadGenerateResult_LegacyAbsolutePaths(t *testing.T) {
	dir := t.TempDir()
	genDir := filepath.Join(dir, ".gen")
	os.MkdirAll(genDir, 0755)

	legacy := filepath.Join(dir, ".gen", "src", "serve.bundled.ts")
	data, _ := json.MarshalIndent(build.GenerateResult{
		Exports: map[string]string{"bundled-serve": legacy},
	}, "", "  ")
	os.WriteFile(filepath.Join(genDir, "generate-result.json"), data, 0644)

	if got := loadGenerateResult(dir).Exports["bundled-serve"]; got != legacy {
		t.Errorf("bundled-serve = %q, want %q", got, legacy)
	}
}

func TestLoadGenerateResult_InvalidJSON(t *testing.T) {
	dir := t.TempDir()
	genDir := filepath.Join(dir, ".gen")
	os.MkdirAll(genDir, 0755)
	os.WriteFile(filepath.Join(genDir, "generate-result.json"), []byte("not json"), 0644)

	result := loadGenerateResult(dir)
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.Exports == nil {
		t.Error("expected non-nil exports map for invalid JSON fallback")
	}
}

// TestBuildGenerate_ManifestIsCheckoutRelocatable pins the determinism
// the project-relative invariant on the TypeScript side, where the Go runner's twin
// pins it too (the two manifests share one shape). The scheduler captures .gen
// as this step's cache output and stores the wire payload in the same entry, so
// generating the same project under two different parent directories must
// produce the same bytes in both — otherwise a restored manifest names a
// directory from someone else's checkout.
func TestBuildGenerate_ManifestIsCheckoutRelocatable(t *testing.T) {
	mockBunResolution(t)
	mockAllExec(t, successExec)

	base := t.TempDir()
	run := func(root string) ([]byte, map[string]any) {
		t.Helper()
		ctx, dir := makeTestCtxAt(t, root)
		if err := os.MkdirAll(filepath.Join(dir, "project", "src"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "project", "src", "index.ts"),
			[]byte("export const x = 1;"), 0o644); err != nil {
			t.Fatal(err)
		}
		status, data, err := runBuildGenerate(ctx, jsonl.New(), nil)
		if err != nil || status != "OK" {
			t.Fatalf("runBuildGenerate(%s) = (%q, %v)", root, status, err)
		}
		manifest, err := os.ReadFile(filepath.Join(dir, "project", ".gen", "generate-result.json"))
		if err != nil {
			t.Fatalf("reading manifest: %v", err)
		}
		return manifest, data
	}

	first, firstData := run(filepath.Join(base, "checkout-a"))
	second, secondData := run(filepath.Join(base, "deeper", "nested", "checkout-b"))

	if string(first) != string(second) {
		t.Fatalf("manifest depends on the checkout location:\n--- a ---\n%s\n--- b ---\n%s", first, second)
	}
	if strings.Contains(string(first), base) {
		t.Fatalf("manifest embeds an absolute checkout path:\n%s", first)
	}

	// The payload is cached alongside the tree, so it carries the same values.
	if !reflect.DeepEqual(firstData["exports"], secondData["exports"]) {
		t.Fatalf("result data exports differ between checkouts: %v != %v",
			firstData["exports"], secondData["exports"])
	}
	exports, ok := firstData["exports"].(map[string]string)
	if !ok {
		t.Fatalf("result data exports = %T, want map[string]string", firstData["exports"])
	}
	if exports["version-info"] != ".gen/version.json" {
		t.Errorf("exports[version-info] = %q, want .gen/version.json", exports["version-info"])
	}

	// And the in-process view is unchanged: readers still get absolute paths.
	projectPath := filepath.Join(base, "checkout-a", "project")
	loaded := loadGenerateResult(projectPath)
	if want := filepath.Join(projectPath, ".gen", "version.json"); loaded.Exports["version-info"] != want {
		t.Errorf("loaded exports[version-info] = %q, want %q", loaded.Exports["version-info"], want)
	}
}

// ---- resolveCompileEntrypoint ----

// metadataContext builds a job context carrying THIS extension's namespaced
// probe metadata block.
//
// Since an earlier migration the npm-shaped `main`/`bin`/`exports` members
// are gone from job context v2: core no longer parses package.json, so it no
// longer carries fields only one language can mean anything by. The same facts
// arrive under `project.metadata["@putnami/typescript"]`, written by this
// extension's own workspace probe.
func metadataContext(block string) *pctx.Context {
	return &pctx.Context{Project: pctx.Project{
		Metadata: map[string]json.RawMessage{tsExtensionName: json.RawMessage(block)},
	}}
}

func TestResolveCompileEntrypoint_BundledServe(t *testing.T) {
	ctx := &pctx.Context{Project: pctx.Project{}}
	genResult := &build.GenerateResult{
		Exports: map[string]string{
			"bundled-serve": "/path/to/serve.bundled.ts",
		},
	}
	got := resolveCompileEntrypoint(ctx, genResult)
	if got != "/path/to/serve.bundled.ts" {
		t.Errorf("expected bundled-serve export, got %q", got)
	}
}

func TestResolveCompileEntrypoint_ServeExport(t *testing.T) {
	ctx := metadataContext(`{"exports":{"./serve":"./dist/serve.js"}}`)
	got := resolveCompileEntrypoint(ctx, nil)
	if got != "./dist/serve.js" {
		t.Errorf("expected ./dist/serve.js, got %q", got)
	}
}

func TestResolveCompileEntrypoint_BinString(t *testing.T) {
	ctx := metadataContext(`{"bin":"./bin/cli.js"}`)
	got := resolveCompileEntrypoint(ctx, nil)
	if got != "./bin/cli.js" {
		t.Errorf("expected ./bin/cli.js, got %q", got)
	}
}

func TestResolveCompileEntrypoint_Main(t *testing.T) {
	ctx := metadataContext(`{"main":"src/main.ts"}`)
	got := resolveCompileEntrypoint(ctx, nil)
	if got != "src/main.ts" {
		t.Errorf("expected src/main.ts, got %q", got)
	}
}

func TestResolveCompileEntrypoint_Empty(t *testing.T) {
	ctx := &pctx.Context{Project: pctx.Project{}}
	got := resolveCompileEntrypoint(ctx, nil)
	if got != "" {
		t.Errorf("expected empty, got %q", got)
	}
}

func TestResolveCompileEntrypoint_NilGenResult(t *testing.T) {
	ctx := metadataContext(`{"exports":{"./serve":"./src/serve.ts"}}`)
	got := resolveCompileEntrypoint(ctx, nil)
	if got != "./src/serve.ts" {
		t.Errorf("expected ./src/serve.ts, got %q", got)
	}
}

func TestResolveCompileEntrypoint_GenResultNoExport(t *testing.T) {
	ctx := metadataContext(`{"main":"src/main.ts"}`)
	genResult := &build.GenerateResult{
		Exports: map[string]string{
			"version-info": "/path/to/version.json",
		},
	}
	got := resolveCompileEntrypoint(ctx, genResult)
	if got != "src/main.ts" {
		t.Errorf("expected src/main.ts as fallback, got %q", got)
	}
}

func TestResolveCompileEntrypoint_Priority(t *testing.T) {
	// bundled-serve > ./serve export > bin > main
	ctx := metadataContext(`{"exports":{"./serve":"./dist/serve.js"},"bin":"./bin/cli.js","main":"src/main.ts"}`)
	genResult := &build.GenerateResult{
		Exports: map[string]string{
			"bundled-serve": "/gen/serve.bundled.ts",
		},
	}
	got := resolveCompileEntrypoint(ctx, genResult)
	if got != "/gen/serve.bundled.ts" {
		t.Errorf("expected bundled-serve to win, got %q", got)
	}
}

// ---- emitBiomeDiagnostics ----

func TestEmitBiomeDiagnostics_Empty(_ *testing.T) {
	emit := jsonl.New()
	report := parse.BiomeReport{}
	// Should not panic
	emitBiomeDiagnostics(emit, report, 10)
}

func TestEmitBiomeDiagnostics_WithDiagnostics(_ *testing.T) {
	emit := jsonl.New()
	report := parse.BiomeReport{
		Diagnostics: []parse.BiomeDiagnostic{
			{Severity: "error", Description: "test error", File: "src/main.ts", Line: 10, Column: 5, Category: "lint/test"},
		},
		Summary: parse.BiomeSummary{
			Errors:   1,
			Warnings: 2,
			Infos:    3,
		},
	}
	// Should not panic
	emitBiomeDiagnostics(emit, report, 10)
}

func TestEmitBiomeDiagnostics_OnlyWarnings(_ *testing.T) {
	emit := jsonl.New()
	report := parse.BiomeReport{
		Summary: parse.BiomeSummary{
			Warnings: 5,
		},
	}
	emitBiomeDiagnostics(emit, report, 10)
}

func TestEmitBiomeDiagnostics_OnlyInfos(_ *testing.T) {
	emit := jsonl.New()
	report := parse.BiomeReport{
		Summary: parse.BiomeSummary{
			Infos: 3,
		},
	}
	emitBiomeDiagnostics(emit, report, 10)
}

// ---- emitCoverageSynthesis ----

func TestEmitCoverageSynthesis_EmptyFiles(_ *testing.T) {
	emit := jsonl.New()
	summary := &parse.CoverageSummary{}
	emitCoverageSynthesis(emit, summary, nil)
}

func TestEmitCoverageSynthesis_AllFullCoverage(_ *testing.T) {
	emit := jsonl.New()
	summary := &parse.CoverageSummary{
		LineCoverage:     100,
		FunctionCoverage: 100,
		CoveredLines:     50,
		TotalLines:       50,
		CoveredFunctions: 10,
		TotalFunctions:   10,
	}
	files := []parse.FileCoverage{
		{Path: "src/a.ts", Coverage: 100, CoveredLines: 10, TotalLines: 10},
		{Path: "src/b.ts", Coverage: 100, CoveredLines: 20, TotalLines: 20},
	}
	emitCoverageSynthesis(emit, summary, files)
}

func TestEmitCoverageSynthesis_MixedCoverage(_ *testing.T) {
	emit := jsonl.New()
	summary := &parse.CoverageSummary{
		LineCoverage:     75,
		FunctionCoverage: 80,
		CoveredLines:     75,
		TotalLines:       100,
		CoveredFunctions: 8,
		TotalFunctions:   10,
	}
	files := []parse.FileCoverage{
		{Path: "src/a.ts", Coverage: 50, CoveredLines: 5, TotalLines: 10},
		{Path: "src/b.ts", Coverage: 100, CoveredLines: 20, TotalLines: 20},
		{Path: "src/c.ts", Coverage: 80, CoveredLines: 16, TotalLines: 20},
	}
	emitCoverageSynthesis(emit, summary, files)
}

func TestEmitCoverageSynthesis_ManyFilesBelow100(_ *testing.T) {
	emit := jsonl.New()
	summary := &parse.CoverageSummary{
		LineCoverage:     50,
		FunctionCoverage: 50,
		CoveredLines:     50,
		TotalLines:       100,
		CoveredFunctions: 5,
		TotalFunctions:   10,
	}
	// Create 25 files below 100% — should truncate to 20
	var files []parse.FileCoverage
	for i := 0; i < 25; i++ {
		files = append(files, parse.FileCoverage{
			Path:         filepath.Join("src", "file"+string(rune('a'+i))+".ts"),
			Coverage:     float64(i * 4),
			CoveredLines: i * 4,
			TotalLines:   100,
		})
	}
	emitCoverageSynthesis(emit, summary, files)
}

func TestEmitCoverageSynthesis_WithFullCoverageCount(_ *testing.T) {
	emit := jsonl.New()
	summary := &parse.CoverageSummary{
		LineCoverage:     90,
		FunctionCoverage: 90,
		CoveredLines:     90,
		TotalLines:       100,
		CoveredFunctions: 9,
		TotalFunctions:   10,
	}
	files := []parse.FileCoverage{
		{Path: "src/a.ts", Coverage: 50, CoveredLines: 5, TotalLines: 10},
		{Path: "src/b.ts", Coverage: 100, CoveredLines: 20, TotalLines: 20},
		{Path: "src/c.ts", Coverage: 100, CoveredLines: 30, TotalLines: 30},
		{Path: "src/d.ts", Coverage: 100, CoveredLines: 40, TotalLines: 40},
	}
	emitCoverageSynthesis(emit, summary, files)
}

// ---- ensureWorkspaceDevDeps ----

func TestEnsureWorkspaceDevDeps_AddsMissingDeps(t *testing.T) {
	wsDir := t.TempDir()
	extDir := t.TempDir()

	manifest := `{"workspaceDevDependencies":{"typescript":"^5.0.0","@types/bun":"latest"}}`
	os.WriteFile(filepath.Join(extDir, "putnami.extension.json"), []byte(manifest), 0644)

	os.WriteFile(filepath.Join(wsDir, "package.json"), []byte(`{"private":true,"devDependencies":{"typescript":"^5.0.0"}}`), 0644)

	ctx := &pctx.Context{
		WorkspaceRoot: wsDir,
		Extension:     pctx.Extension{Root: extDir},
	}
	emit := jsonl.New()

	err := ensureWorkspaceDevDeps(ctx, emit)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, _ := os.ReadFile(filepath.Join(wsDir, "package.json"))
	var pkg map[string]json.RawMessage
	json.Unmarshal(data, &pkg)

	var devDeps map[string]string
	json.Unmarshal(pkg["devDependencies"], &devDeps)

	if devDeps["typescript"] != "^5.0.0" {
		t.Errorf("typescript = %q, want ^5.0.0 (not overridden)", devDeps["typescript"])
	}
	if devDeps["@types/bun"] != "latest" {
		t.Errorf("@types/bun = %q, want latest (added)", devDeps["@types/bun"])
	}
}

// Adding the extension's devDependencies keeps the order of the root
// manifest's top-level keys and of its existing devDependencies, and puts each
// added entry where it sorts among sorted ones: an adopted repository's
// package.json changes by the added entries alone, and a check that the
// entries are sorted, such as sherif, still passes.
func TestEnsureWorkspaceDevDeps_KeepsTheManifestKeyOrder(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install", "the-root-manifest-top-level-key-order-is-preserved")
	wsDir := t.TempDir()
	extDir := t.TempDir()
	os.WriteFile(filepath.Join(extDir, "putnami.extension.json"), []byte(`{"workspaceDevDependencies":{"typescript":"^6.0.2","@types/bun":"^1.4.0","@biomejs/biome":"2.5.15"}}`), 0644)
	original := "{\n  \"name\": \"shop\",\n  \"private\": true,\n  \"packageManager\": \"pnpm@10.26.1\",\n  \"scripts\": {\n    \"test\": \"turbo run test\"\n  },\n  \"devDependencies\": {\n    \"turbo\": \"^2.5.0\",\n    \"typescript\": \"^5.6.0\"\n  }\n}\n"
	os.WriteFile(filepath.Join(wsDir, "package.json"), []byte(original), 0644)
	ctx := &pctx.Context{WorkspaceRoot: wsDir, Extension: pctx.Extension{Root: extDir}}
	if err := ensureWorkspaceDevDeps(ctx, jsonl.New()); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(wsDir, "package.json"))
	want := "{\n  \"name\": \"shop\",\n  \"private\": true,\n  \"packageManager\": \"pnpm@10.26.1\",\n  \"scripts\": {\n    \"test\": \"turbo run test\"\n  },\n  \"devDependencies\": {\n    \"@biomejs/biome\": \"2.5.15\",\n    \"@types/bun\": \"^1.4.0\",\n    \"turbo\": \"^2.5.0\",\n    \"typescript\": \"^5.6.0\"\n  }\n}\n"
	if string(got) != want {
		t.Fatalf("package.json =\n%s\nwant\n%s", got, want)
	}
}

func TestEnsureWorkspaceDevDeps_AllPresent(t *testing.T) {
	wsDir := t.TempDir()
	extDir := t.TempDir()

	manifest := `{"workspaceDevDependencies":{"typescript":"^5.0.0"}}`
	os.WriteFile(filepath.Join(extDir, "putnami.extension.json"), []byte(manifest), 0644)

	os.WriteFile(filepath.Join(wsDir, "package.json"), []byte(`{"devDependencies":{"typescript":"^5.0.0"}}`), 0644)

	ctx := &pctx.Context{
		WorkspaceRoot: wsDir,
		Extension:     pctx.Extension{Root: extDir},
	}
	emit := jsonl.New()

	err := ensureWorkspaceDevDeps(ctx, emit)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestEnsureWorkspaceDevDeps_NoWorkspaceDevDeps(t *testing.T) {
	wsDir := t.TempDir()
	extDir := t.TempDir()

	os.WriteFile(filepath.Join(extDir, "putnami.extension.json"), []byte(`{}`), 0644)
	os.WriteFile(filepath.Join(wsDir, "package.json"), []byte(`{}`), 0644)

	ctx := &pctx.Context{
		WorkspaceRoot: wsDir,
		Extension:     pctx.Extension{Root: extDir},
	}
	emit := jsonl.New()

	err := ensureWorkspaceDevDeps(ctx, emit)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// The workspace install creates the root package.json before this step runs
// (ensureRootManifest), so a missing file here is an error and creates nothing.
func TestEnsureWorkspaceDevDeps_NoPackageJSON(t *testing.T) {
	wsDir := t.TempDir()
	extDir := t.TempDir()

	manifest := `{"workspaceDevDependencies":{"bun-types":"latest"}}`
	os.WriteFile(filepath.Join(extDir, "putnami.extension.json"), []byte(manifest), 0644)

	ctx := &pctx.Context{
		WorkspaceRoot: wsDir,
		Extension:     pctx.Extension{Root: extDir},
	}
	emit := jsonl.New()

	if err := ensureWorkspaceDevDeps(ctx, emit); err == nil {
		t.Error("expected error for a missing package.json")
	}
	if _, err := os.Stat(filepath.Join(wsDir, "package.json")); !os.IsNotExist(err) {
		t.Errorf("package.json was created (stat error %v)", err)
	}
}

func TestEnsureWorkspaceDevDeps_MissingManifest(t *testing.T) {
	wsDir := t.TempDir()
	extDir := t.TempDir()

	ctx := &pctx.Context{
		WorkspaceRoot: wsDir,
		Extension:     pctx.Extension{Root: extDir},
	}
	emit := jsonl.New()

	err := ensureWorkspaceDevDeps(ctx, emit)
	if err == nil {
		t.Error("expected error for missing manifest")
	}
}

func TestEnsureWorkspaceDevDeps_InvalidManifestJSON(t *testing.T) {
	wsDir := t.TempDir()
	extDir := t.TempDir()

	os.WriteFile(filepath.Join(extDir, "putnami.extension.json"), []byte("not json"), 0644)

	ctx := &pctx.Context{
		WorkspaceRoot: wsDir,
		Extension:     pctx.Extension{Root: extDir},
	}
	emit := jsonl.New()

	err := ensureWorkspaceDevDeps(ctx, emit)
	if err == nil {
		t.Error("expected error for invalid manifest JSON")
	}
}

// A fresh workspace gets exactly the Biome release the shipped rules' $schema
// names.
func TestEnsureWorkspaceDevDeps_AddsTheBiomeTheRulesTarget(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install", "the-added-biome-is-the-release-the-rules-target")
	t.Parallel()
	extensionRoot := extensionProjectRoot(t)
	rules, err := os.ReadFile(filepath.Join(extensionRoot, "config", "biome.json"))
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Schema string `json:"$schema"`
	}
	if err := json.Unmarshal(rules, &config); err != nil {
		t.Fatal(err)
	}
	const schemaPrefix, schemaSuffix = "https://biomejs.dev/schemas/", "/schema.json"
	if !strings.HasPrefix(config.Schema, schemaPrefix) || !strings.HasSuffix(config.Schema, schemaSuffix) {
		t.Fatalf("shipped rules $schema = %q, want %s<release>%s", config.Schema, schemaPrefix, schemaSuffix)
	}
	target := strings.TrimSuffix(strings.TrimPrefix(config.Schema, schemaPrefix), schemaSuffix)
	if !isPlainReleaseVersion(target) {
		t.Fatalf("shipped rules target Biome %q, want a plain release", target)
	}

	wsDir := t.TempDir()
	ctx := &pctx.Context{WorkspaceRoot: wsDir, Extension: pctx.Extension{Root: extensionRoot}}
	if err := ensureRootManifest(ctx, jsonl.New(), bunManager); err != nil {
		t.Fatal(err)
	}
	if err := ensureWorkspaceDevDeps(ctx, jsonl.New()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(wsDir, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pkg struct {
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		t.Fatal(err)
	}
	if got := pkg.DevDependencies["@biomejs/biome"]; got != target {
		t.Fatalf("added @biomejs/biome = %q, want %q, the release the shipped rules target", got, target)
	}
}

// ---- ensureWorkspaceTsConfig ----

func TestEnsureWorkspaceTsConfig_HoldsTheShippedCompilerOptions(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install",
		"the-root-tsconfig-holds-the-shipped-compiler-options")
	wsDir := t.TempDir()
	extDir := extensionProjectRoot(t)
	ctx := &pctx.Context{WorkspaceRoot: wsDir, Extension: pctx.Extension{Root: extDir}}

	if err := ensureWorkspaceTsConfig(ctx, jsonl.New()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := readTsConfig(t, filepath.Join(wsDir, "tsconfig.json"))
	shipped := readTsConfig(t, filepath.Join(extDir, "config", "tsconfig.json"))
	if _, ok := got["extends"]; ok {
		t.Errorf("the root tsconfig.json extends %v: a fresh clone holds no .putnami to read it from", got["extends"])
	}
	for _, key := range []string{"include", "exclude"} {
		if _, ok := got[key]; ok {
			t.Errorf("the root tsconfig.json holds %q, a path relative to the shipped file", key)
		}
	}
	options, _ := got["compilerOptions"].(map[string]any)
	want, _ := shipped["compilerOptions"].(map[string]any)
	delete(want, "rootDir")
	if _, ok := options["rootDir"]; ok {
		t.Error("the root tsconfig.json holds rootDir, a path relative to the shipped file")
	}
	if !reflect.DeepEqual(options, want) {
		t.Errorf("root compilerOptions = %v, want the shipped ones without rootDir: %v", options, want)
	}
}

func TestEnsureWorkspaceTsConfig_RewritesAnExtendsUnderPutnami(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install",
		"a-root-tsconfig-that-only-extends-the-putnami-directory-is-rewritten")
	extDir := extensionProjectRoot(t)
	for name, c := range map[string]struct {
		content string
		rewrite bool
	}{
		"the earlier install's":            {content: "{\n  \"extends\": \"./.putnami/bin/extensions/putnami-typescript/config/tsconfig.json\"\n}\n", rewrite: true},
		"without the leading dot":          {content: `{"extends": ".putnami/bin/extensions/putnami-typescript/config/tsconfig.json"}`, rewrite: true},
		"with options of its own":          {content: `{"extends": "./.putnami/bin/extensions/putnami-typescript/config/tsconfig.json", "compilerOptions": {"strict": false}}`},
		"extending a package":              {content: `{"extends": "@acme/tsconfig/base.json"}`},
		"extending a path out of .putnami": {content: `{"extends": "./.putnami/../config/tsconfig.json"}`},
		"not JSON":                         {content: `{"extends": ".putnami/x.json",}`},
	} {
		t.Run(name, func(t *testing.T) {
			wsDir := t.TempDir()
			path := filepath.Join(wsDir, "tsconfig.json")
			if err := os.WriteFile(path, []byte(c.content), 0o644); err != nil {
				t.Fatal(err)
			}
			ctx := &pctx.Context{WorkspaceRoot: wsDir, Extension: pctx.Extension{Root: extDir}}
			if err := ensureWorkspaceTsConfig(ctx, jsonl.New()); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if rewritten := string(data) != c.content; rewritten != c.rewrite {
				t.Fatalf("rewritten = %v, want %v; the file now holds:\n%s", rewritten, c.rewrite, data)
			}
			if c.rewrite && strings.Contains(string(data), ".putnami") {
				t.Errorf("the rewritten tsconfig.json still names .putnami:\n%s", data)
			}
		})
	}
}

// The root tsconfig.json keeps the shipped file's layout, which Biome
// formats, so the workspace's own Biome check passes it unchanged.
func TestWorkspaceTsConfig_KeepsTheShippedLayout(t *testing.T) {
	shipped := []byte("{\n  \"compileOnSave\": false,\n  \"compilerOptions\": {\n    \"rootDir\": \".\",\n    \"strict\": true,\n    \"lib\": [\"ESNext\", \"DOM\"]\n  },\n  \"include\": [\"**/*.ts\"],\n  \"exclude\": [\"node_modules\"]\n}\n")
	got, err := workspaceTsConfig(shipped)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"compileOnSave\": false,\n  \"compilerOptions\": {\n    \"strict\": true,\n    \"lib\": [\"ESNext\", \"DOM\"]\n  }\n}\n"
	if string(got) != want {
		t.Errorf("workspaceTsConfig =\n%s\nwant\n%s", got, want)
	}
}

func readTsConfig(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var config map[string]any
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return config
}

func TestEnsureWorkspaceTsConfig_SkipsIfExists(t *testing.T) {
	wsDir := t.TempDir()
	extDir := t.TempDir()

	// Pre-existing tsconfig
	os.WriteFile(filepath.Join(wsDir, "tsconfig.json"), []byte(`{"custom":true}`), 0644)

	// Extension config
	configDir := filepath.Join(extDir, "config")
	os.MkdirAll(configDir, 0755)
	os.WriteFile(filepath.Join(configDir, "tsconfig.json"), []byte(`{"compilerOptions":{"strict":true}}`), 0644)

	ctx := &pctx.Context{
		WorkspaceRoot: wsDir,
		Extension:     pctx.Extension{Root: extDir},
	}
	emit := jsonl.New()

	if err := ensureWorkspaceTsConfig(ctx, emit); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, _ := os.ReadFile(filepath.Join(wsDir, "tsconfig.json"))
	if string(data) != `{"custom":true}` {
		t.Error("existing tsconfig.json should not be overwritten")
	}
}

// ---- ensureWorkspaceBiomeConfig ----

func TestEnsureWorkspaceBiomeConfig_ProjectsShippedRulesAsWorkspaceRoot(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install", "a-missing-workspace-biome-config-materializes-extension-rules-as-a-root-config")
	wsDir := t.TempDir()
	extDir := extensionProjectRoot(t)
	shipped, err := os.ReadFile(filepath.Join(extDir, "config", "biome.json"))
	if err != nil {
		t.Fatalf("read shipped biome config: %v", err)
	}
	ctx := &pctx.Context{WorkspaceRoot: wsDir, Extension: pctx.Extension{Root: extDir}}

	if err := ensureWorkspaceBiomeConfig(ctx, jsonl.New()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(wsDir, "biome.json"))
	if err != nil {
		t.Fatal("biome.json should have been created")
	}
	var shippedConfig, workspaceConfig map[string]any
	if err := json.Unmarshal(shipped, &shippedConfig); err != nil {
		t.Fatalf("parse shipped biome config: %v", err)
	}
	if err := json.Unmarshal(got, &workspaceConfig); err != nil {
		t.Fatalf("parse workspace biome config: %v", err)
	}
	if workspaceConfig["root"] != true {
		t.Fatalf("workspace biome root = %#v, want true", workspaceConfig["root"])
	}
	delete(shippedConfig, "root")
	delete(workspaceConfig, "root")
	if !reflect.DeepEqual(workspaceConfig, shippedConfig) {
		t.Fatalf("workspace biome rules differ from shipped rules\nworkspace: %#v\nshipped: %#v", workspaceConfig, shippedConfig)
	}
}

// The materialized file differs from the shipped one by its root member
// alone: the shipped rules are in Biome's own layout, so the workspace's own
// Biome check passes the file a fresh init writes.
func TestEnsureWorkspaceBiomeConfig_KeepsTheShippedLayout(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install", "the-materialized-workspace-biome-config-keeps-the-shipped-layout")
	wsDir := t.TempDir()
	extDir := extensionProjectRoot(t)
	shipped, err := os.ReadFile(filepath.Join(extDir, "config", "biome.json"))
	if err != nil {
		t.Fatalf("read shipped biome config: %v", err)
	}
	ctx := &pctx.Context{WorkspaceRoot: wsDir, Extension: pctx.Extension{Root: extDir}}

	if err := ensureWorkspaceBiomeConfig(ctx, jsonl.New()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(wsDir, "biome.json"))
	if err != nil {
		t.Fatal("biome.json should have been created")
	}
	if bytes.Count(shipped, []byte(`"root": false,`)) != 1 {
		t.Fatalf("shipped biome config should declare \"root\": false once:\n%s", shipped)
	}
	want := bytes.Replace(shipped, []byte(`"root": false,`), []byte(`"root": true,`), 1)
	if !bytes.Equal(got, want) {
		t.Fatalf("workspace biome config changes more than root\ngot:\n%s\nwant:\n%s", got, want)
	}
}

// A short array the shipped rules write on one line stays on one line, and
// the members keep the shipped order, whatever their alphabetical order.
func TestWorkspaceBiomeConfig_KeepsShortArraysAndMemberOrder(t *testing.T) {
	shipped := []byte("{\n  \"root\": false,\n  \"$schema\": \"s\",\n  \"files\": {\n    \"includes\": [\"**\", \"!dist\"]\n  }\n}\n")
	got, err := workspaceBiomeConfig(shipped)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"root\": true,\n  \"$schema\": \"s\",\n  \"files\": {\n    \"includes\": [\"**\", \"!dist\"]\n  }\n}\n"
	if string(got) != want {
		t.Fatalf("workspaceBiomeConfig =\n%s\nwant:\n%s", got, want)
	}
}

func extensionProjectRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "putnami.extension.json")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("cannot find TypeScript extension root")
		}
		dir = parent
	}
}

func TestWorkspaceBiomeDefault_FreshWorkspacePutnamiLifecycle(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install", "a-fresh-workspace-install-is-idempotent-and-lint-uses-the-root-config")
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install", "the-materialized-workspace-biome-config-keeps-the-shipped-layout")
	spectest.Proves(t, "typescript/typescript-project-toolchain", "lint", "a-default-lint-writes-only-safe-fixes")
	spectest.Proves(t, "typescript/typescript-project-toolchain", "lint", "unsafe-fixes-apply-only-when-asked")
	spectest.Proves(t, "typescript/typescript-project-toolchain", "lint", "a-read-only-lint-failure-names-the-command-that-applies-the-fixes")
	putnami := spawningPutnami(t)
	extensionRoot := extensionProjectRoot(t)
	workspaceRoot := t.TempDir()
	assertNoAncestorBiomeConfig(t, workspaceRoot)

	workspaceManifest, err := json.Marshal(map[string]any{
		"name":       "fresh-biome-default",
		"extensions": []string{extensionRoot},
		"includes":   []string{"app"},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeFreshWorkspaceFile(t, workspaceRoot, "putnami.workspace.json", append(workspaceManifest, '\n'))
	writeFreshWorkspaceFile(t, workspaceRoot, "package.json", []byte("{\"name\":\"fresh-biome-default\",\"private\":true,\"workspaces\":[\"app\"],\"packageManager\":\"bun@1.5.0\"}\n"))
	writeFreshWorkspaceFile(t, workspaceRoot, ".gitignore", []byte("app/ignored.ts\n"))
	if err := os.Mkdir(filepath.Join(workspaceRoot, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	projectManifest, err := json.Marshal(map[string]any{
		"name":       "@fixture/biome-default",
		"extensions": []string{"@putnami/typescript"},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeFreshWorkspaceFile(t, workspaceRoot, "app/putnami.json", append(projectManifest, '\n'))
	writeFreshWorkspaceFile(t, workspaceRoot, "app/package.json", []byte("{\"name\":\"@fixture/biome-default\",\"private\":true}\n"))
	writeFreshWorkspaceFile(t, workspaceRoot, "app/src/index.ts", []byte("export const answer = 42;\n"))
	ignored := []byte("console.log('ignored by the workspace VCS rules');\n")
	writeFreshWorkspaceFile(t, workspaceRoot, "app/ignored.ts", ignored)

	installOutput := runPutnamiInWorkspace(t, putnami, workspaceRoot, "deps", "install")
	installed, err := os.ReadFile(filepath.Join(workspaceRoot, "biome.json"))
	if err != nil {
		t.Fatalf("read installed workspace biome config: %v; putnami deps install: %q", err, installOutput)
	}
	var config map[string]json.RawMessage
	if err := json.Unmarshal(installed, &config); err != nil {
		t.Fatalf("parse installed workspace biome config: %v", err)
	}
	if string(config["root"]) != "true" {
		t.Fatalf("installed workspace biome root = %s, want true", config["root"])
	}

	runPutnamiInWorkspace(t, putnami, workspaceRoot, "deps", "install")
	reinstalled, err := os.ReadFile(filepath.Join(workspaceRoot, "biome.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(reinstalled, installed) {
		t.Fatal("second putnami deps install changed the materialized workspace biome config")
	}

	// The workspace's own Biome check passes the file install writes: the
	// check of the Biome the install added finds nothing to report.
	biome, err := toolchain.ResolveBiome(workspaceRoot, workspaceRoot)
	if err != nil {
		t.Fatalf("resolve the installed biome: %v", err)
	}
	name, args, err := toolchain.Command(biome, []string{"check", "biome.json"})
	if err != nil {
		t.Fatal(err)
	}
	check := stdexec.Command(name, args...) //nolint:gosec // the Biome the fixture workspace installed
	check.Dir = workspaceRoot
	if output, err := check.CombinedOutput(); err != nil {
		t.Fatalf("biome check rejects the materialized workspace biome.json: %v\n%s", err, output)
	}

	runPutnamiInWorkspace(t, putnami, workspaceRoot, "lint", "--projects", "@fixture/biome-default", "--no-cache")
	ignoredAfter, err := os.ReadFile(filepath.Join(workspaceRoot, "app", "ignored.ts"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ignoredAfter, ignored) {
		t.Fatalf("Putnami lint rewrote a .gitignore-excluded file: %q", ignoredAfter)
	}

	// With CI set, lint writes nothing: it fails on what the default lint
	// fixes, and names the command that applies the fixes.
	assertion := "const match = /a(b)/.exec('ab');\nlet  decoded = decodeURIComponent(match![1]);\nexport { decoded };\n"
	writeFreshWorkspaceFile(t, workspaceRoot, "app/src/decode.ts", []byte(assertion))
	output, err := tryPutnamiInWorkspaceWithCI(t, putnami, workspaceRoot, true, "lint", "--projects", "@fixture/biome-default", "--no-cache")
	if err == nil {
		t.Fatalf("lint with CI set passed on a file it would fix:\n%s", output)
	}
	if decoded := readFreshWorkspaceFile(t, workspaceRoot, "app/src/decode.ts"); decoded != assertion {
		t.Fatalf("lint with CI set rewrote a source: %q", decoded)
	}
	if !strings.Contains(output, "putnami lint --fix --projects @fixture/biome-default") {
		t.Fatalf("lint with CI set failed without naming `putnami lint --fix --projects @fixture/biome-default`:\n%s", output)
	}

	// The default lint writes the formatter's fixes, the import and export
	// order, which sets a block of exports apart, and the linter's safe fixes, and
	// leaves a non-null assertion as it is: Biome's unsafe fix turns it into an
	// optional chain, whose type no longer fits decodeURIComponent.
	runPutnamiInWorkspace(t, putnami, workspaceRoot, "lint", "--projects", "@fixture/biome-default", "--no-cache")
	decoded := readFreshWorkspaceFile(t, workspaceRoot, "app/src/decode.ts")
	if want := "const match = /a(b)/.exec('ab');\nconst decoded = decodeURIComponent(match![1]);\n\nexport { decoded };\n"; decoded != want {
		t.Fatalf("default lint wrote %q, want the formatting, the export block set apart and the safe fixes alone, %q", decoded, want)
	}

	// Removing a console call changes what the code does: the default lint
	// reports it and leaves the file, and --unsafe-fixes removes it.
	rejected := "console.log('must be rejected by the shipped rules');\n"
	writeFreshWorkspaceFile(t, workspaceRoot, "app/src/index.ts", []byte(rejected))
	if output, err := tryPutnamiInWorkspace(t, putnami, workspaceRoot, "lint", "--projects", "@fixture/biome-default", "--no-cache"); err == nil {
		t.Fatalf("Putnami lint did not apply the shipped noConsole rule:\n%s", output)
	}
	if linted := readFreshWorkspaceFile(t, workspaceRoot, "app/src/index.ts"); linted != rejected {
		t.Fatalf("default lint applied an unsafe fix: %q", linted)
	}
	runPutnamiInWorkspace(t, putnami, workspaceRoot, "lint", "--projects", "@fixture/biome-default", "--no-cache", "--unsafe-fixes")
	if linted := readFreshWorkspaceFile(t, workspaceRoot, "app/src/index.ts"); strings.Contains(linted, "console") {
		t.Fatalf("lint --unsafe-fixes did not remove the console call: %q", linted)
	}
	if decoded := readFreshWorkspaceFile(t, workspaceRoot, "app/src/decode.ts"); !strings.Contains(decoded, "match?.[1]") {
		t.Fatalf("lint --unsafe-fixes did not apply the non-null assertion fix: %q", decoded)
	}
}

// One `putnami lint,test,build` run over a project rendered from the library
// template, whose test asserts a capture with `x!`, passes and leaves a tree
// on which `putnami test` alone passes: the lint keeps the assertion (its
// unsafe fix would turn it into an optional chain that no longer type-checks)
// and still applies the formatting and the safe fixes. The order of the lint
// before the readers is pinned by the manifest and planner tests.
func TestLintTestBuildLeavesTheTreeItChecked(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "lint", "a-default-lint-writes-only-safe-fixes")
	putnami := spawningPutnami(t)
	extensionRoot := extensionProjectRoot(t)
	workspaceRoot := t.TempDir()
	assertNoAncestorBiomeConfig(t, workspaceRoot)

	workspaceManifest, err := json.Marshal(map[string]any{
		"name":       "lint-test-build",
		"extensions": []string{extensionRoot},
		"includes":   []string{"libs/demo"},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeFreshWorkspaceFile(t, workspaceRoot, "putnami.workspace.json", append(workspaceManifest, '\n'))
	writeFreshWorkspaceFile(t, workspaceRoot, "package.json", []byte("{\"name\":\"lint-test-build\",\"private\":true,\"workspaces\":[\"libs/*\"],\"packageManager\":\"bun@1.5.0\"}\n"))
	writeFreshWorkspaceFile(t, workspaceRoot, ".gitignore", []byte(".gen/\n.putnami/\nnode_modules/\n"))
	if err := os.Mkdir(filepath.Join(workspaceRoot, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	renderLibraryTemplate(t, filepath.Join(extensionRoot, "..", "templates", "typescript-library"), workspaceRoot, "libs/demo", "@fixture/demo")
	const decodeTest = "import { expect, test } from 'bun:test';\n\n" +
		"test('decodes the captured segment', () => {\n" +
		"  const match = /\\/users\\/([^/]+)/.exec('/users/a%20b');\n" +
		"  let  decoded = decodeURIComponent(match![1]);\n" +
		"  expect(decoded).toBe('a b');\n" +
		"});\n"
	writeFreshWorkspaceFile(t, workspaceRoot, "libs/demo/test/decode.test.ts", []byte(decodeTest))

	runPutnamiInWorkspace(t, putnami, workspaceRoot, "deps", "install")
	runPutnamiInWorkspace(t, putnami, workspaceRoot, "lint,test,build", "--projects", "@fixture/demo", "--no-cache")
	left := readFreshWorkspaceFile(t, workspaceRoot, "libs/demo/test/decode.test.ts")
	if !strings.Contains(left, "const decoded = decodeURIComponent(match![1]);") {
		t.Fatalf("lint,test,build left %q, want the non-null assertion kept and the safe fixes applied", left)
	}
	runPutnamiInWorkspace(t, putnami, workspaceRoot, "test", "--projects", "@fixture/demo", "--no-cache")
}

// renderLibraryTemplate renders the TypeScript library template into the
// workspace at projectPath, as a project creation does.
func renderLibraryTemplate(t *testing.T, templateRoot, workspaceRoot, projectPath, projectName string) {
	t.Helper()
	depth := strings.Count(projectPath, "/") + 1
	relative := strings.TrimSuffix(strings.Repeat("../", depth), "/")
	err := filepath.WalkDir(templateRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		rel, err := filepath.Rel(templateRoot, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		switch {
		case strings.HasSuffix(name, ".template"):
			name = strings.TrimSuffix(name, ".template")
		case name == "putnami.json" || name == "putnami.template.json" || strings.HasPrefix(name, "specs") || name == "putnami.features.json":
			return nil
		}
		content, err := os.ReadFile(path) //nolint:gosec // a file of the repository's own template
		if err != nil {
			return err
		}
		rendered := strings.NewReplacer("<%= projectName %>", projectName, "<%= workspaceRelativePath %>", relative).Replace(string(content))
		writeFreshWorkspaceFile(t, workspaceRoot, filepath.Join(projectPath, filepath.FromSlash(name)), []byte(rendered))
		return nil
	})
	if err != nil {
		t.Fatalf("render the library template: %v", err)
	}
}

func readFreshWorkspaceFile(t *testing.T, workspaceRoot, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(workspaceRoot, filepath.FromSlash(path)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The Biome release workspace install adds is the exact release the $schema of
// the shipped rules names, so the Biome a fresh workspace installs accepts the
// biome.json the same install materializes. Both files are declared test
// inputs, so an edit to either reruns this check.
func TestWorkspaceBiomeDefault_InstallsTheBiomeReleaseTheShippedRulesName(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install", "the-installed-biome-is-the-release-the-shipped-rules-name")
	extensionRoot := extensionProjectRoot(t)

	manifestData, err := os.ReadFile(filepath.Join(extensionRoot, "putnami.extension.json"))
	if err != nil {
		t.Fatalf("read extension manifest: %v", err)
	}
	var manifest struct {
		WorkspaceDevDependencies map[string]string `json:"workspaceDevDependencies"`
	}
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		t.Fatalf("parse extension manifest: %v", err)
	}
	release := manifest.WorkspaceDevDependencies["@biomejs/biome"]
	if !isExactRelease(release) {
		t.Fatalf("workspaceDevDependencies[@biomejs/biome] = %q, want the exact MAJOR.MINOR.PATCH release that config/biome.json names", release)
	}

	configData, err := os.ReadFile(filepath.Join(extensionRoot, "config", "biome.json"))
	if err != nil {
		t.Fatalf("read shipped biome config: %v", err)
	}
	var config struct {
		Schema string `json:"$schema"`
	}
	if err := json.Unmarshal(configData, &config); err != nil {
		t.Fatalf("parse shipped biome config: %v", err)
	}
	if want := "https://biomejs.dev/schemas/" + release + "/schema.json"; config.Schema != want {
		t.Fatalf("config/biome.json $schema = %q, want %q, the Biome release workspace install adds", config.Schema, want)
	}

	declared := declaredTestInputs(t, extensionRoot)
	for _, read := range []string{"putnami.extension.json", "config/biome.json"} {
		if !wsproto.SelectsPath(read, declared) {
			t.Errorf("%s is read by this project's tests but is not a declared test input (options.test.filePatterns in typescript/extension/putnami.json)", read)
		}
	}
}

// The shipped rules format every specs.baseline.json with expand "always",
// the layout `putnami specs baseline --update` writes, so lint --fix never
// rewrites a baseline the specs ratchet compares byte for byte.
func TestWorkspaceBiomeDefault_KeepsASpecsBaselineExpanded(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install", "the-shipped-rules-keep-a-specs-baseline-expanded")
	data, err := os.ReadFile(filepath.Join(extensionProjectRoot(t), "config", "biome.json"))
	if err != nil {
		t.Fatalf("read shipped biome config: %v", err)
	}
	var config struct {
		Overrides []struct {
			Includes []string `json:"includes"`
			JSON     struct {
				Formatter struct {
					Expand string `json:"expand"`
				} `json:"formatter"`
			} `json:"json"`
		} `json:"overrides"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatalf("parse shipped biome config: %v", err)
	}
	for _, override := range config.Overrides {
		if slices.Contains(override.Includes, "**/specs.baseline.json") {
			if override.JSON.Formatter.Expand != "always" {
				t.Fatalf("**/specs.baseline.json formats with expand %q, want always", override.JSON.Formatter.Expand)
			}
			return
		}
	}
	t.Fatal("no override of config/biome.json includes **/specs.baseline.json")
}

// isExactRelease reports whether version is MAJOR.MINOR.PATCH with decimal
// parts and no range operator, prerelease or build suffix.
func isExactRelease(version string) bool {
	parts := strings.Split(version, ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if _, err := strconv.ParseUint(part, 10, 64); err != nil {
			return false
		}
	}
	return true
}

// declaredTestInputs returns the test filePatterns the project at projectRoot
// declares in its putnami.json.
func declaredTestInputs(t *testing.T, projectRoot string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(projectRoot, "putnami.json"))
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Options struct {
			Test struct {
				FilePatterns []string `json:"filePatterns"`
			} `json:"test"`
		} `json:"options"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatalf("parse %s/putnami.json: %v", projectRoot, err)
	}
	return config.Options.Test.FilePatterns
}

func assertNoAncestorBiomeConfig(t *testing.T, path string) {
	t.Helper()
	for dir := path; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, "biome.json")); err == nil {
			t.Fatalf("fresh workspace has an ancestor biome.json at %s", dir)
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if parent := filepath.Dir(dir); parent == dir {
			return
		}
	}
}

func writeFreshWorkspaceFile(t *testing.T, root, relative string, content []byte) {
	t.Helper()
	path := filepath.Join(root, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0644); err != nil {
		t.Fatal(err)
	}
}

// spawningPutnami returns the Putnami executable that launched this suite, the
// only one a repository test may run.
//
// NOT ./putnamiw. The wrapper is the repository's bootstrap: it resolves the
// engine for the CHECKOUT IT LIVES IN, regardless of the working directory it is
// called from, and it writes this workspace's shared state — the engine link, the
// provenance marker, and possibly a compile — while a run is in flight.
//
// The engine link is no longer part of the launcher's proof, so re-pointing it
// mid-run no longer refuses the running CLI's children: the session's
// content-keyed pin replaced that pointer. What remains is still a hijack
// of shared state: a wrapper call from inside a run can spend a cold build on the
// critical path, and it leaves the checkout pointing at an engine this run never
// selected, which the next person reads as the engine that gated it.
//
// The spawning executable has neither problem: it is already the admitted engine,
// and running it writes nothing to this workspace.
func spawningPutnami(t *testing.T) string {
	t.Helper()
	executable := strings.TrimSpace(os.Getenv(registry.CLIExecutableEnv))
	if executable == "" || !filepath.IsAbs(executable) {
		t.Skipf("%s is unset: this lifecycle needs the Putnami that launched the suite", registry.CLIExecutableEnv)
	}
	return executable
}

func runPutnamiInWorkspace(t *testing.T, putnami, workspaceRoot string, args ...string) string {
	t.Helper()
	output, err := tryPutnamiInWorkspace(t, putnami, workspaceRoot, args...)
	if err != nil {
		t.Fatalf("putnami %s failed: %v\n%s", strings.Join(args, " "), err, output)
	}
	return output
}

// tryPutnamiInWorkspace runs putnami in the workspace and returns its output
// and its error, for a run that may fail. The run is outside CI, whatever the
// suite's environment says, so it exercises the local defaults.
func tryPutnamiInWorkspace(t *testing.T, putnami, workspaceRoot string, args ...string) (string, error) {
	t.Helper()
	return tryPutnamiInWorkspaceWithCI(t, putnami, workspaceRoot, false, args...)
}

// tryPutnamiInWorkspaceWithCI is tryPutnamiInWorkspace with the CI variable
// set to true when ci holds, and unset otherwise.
func tryPutnamiInWorkspaceWithCI(t *testing.T, putnami, workspaceRoot string, ci bool, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	command := stdexec.CommandContext(ctx, putnami, args...) //nolint:gosec // the exact spawning Putnami the CLI advertises
	command.Dir = workspaceRoot
	command.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool { return strings.HasPrefix(entry, "CI=") })
	if ci {
		command.Env = append(command.Env, "CI=true")
	}
	output, err := command.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("putnami %s timed out: %v\n%s", strings.Join(args, " "), ctx.Err(), output)
	}
	return string(output), err
}

func TestEnsureWorkspaceBiomeConfig_PreservesExistingConfig(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install", "an-existing-workspace-biome-config-is-preserved")
	wsDir := t.TempDir()
	extDir := t.TempDir()
	configDir := filepath.Join(extDir, "config")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "biome.json"), []byte(`{"formatter":{"lineWidth":120}}`), 0644); err != nil {
		t.Fatal(err)
	}
	existing := []byte("{\"formatter\":{\"lineWidth\":88}}\n")
	if err := os.WriteFile(filepath.Join(wsDir, "biome.json"), existing, 0644); err != nil {
		t.Fatal(err)
	}
	ctx := &pctx.Context{WorkspaceRoot: wsDir, Extension: pctx.Extension{Root: extDir}}

	if err := ensureWorkspaceBiomeConfig(ctx, jsonl.New()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(wsDir, "biome.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, existing) {
		t.Fatalf("existing workspace biome config changed: %q", got)
	}
}

func TestEnsureWorkspaceBiomeConfig_AWorkspaceBiomeJSONCGetsNoSecondConfig(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install", "a-workspace-biome-jsonc-gets-no-second-config")
	wsDir := t.TempDir()
	extDir := t.TempDir()
	configDir := filepath.Join(extDir, "config")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "biome.json"), []byte(`{"formatter":{"lineWidth":120}}`), 0644); err != nil {
		t.Fatal(err)
	}
	existing := []byte("{\n  // the migrated project's own rules\n  \"formatter\": { \"lineWidth\": 88 }\n}\n")
	if err := os.WriteFile(filepath.Join(wsDir, "biome.jsonc"), existing, 0644); err != nil {
		t.Fatal(err)
	}
	ctx := &pctx.Context{WorkspaceRoot: wsDir, Extension: pctx.Extension{Root: extDir}}

	if err := ensureWorkspaceBiomeConfig(ctx, jsonl.New()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wsDir, "biome.json")); !os.IsNotExist(err) {
		t.Fatalf("install wrote a biome.json beside the workspace biome.jsonc, stat error = %v", err)
	}
	got, err := os.ReadFile(filepath.Join(wsDir, "biome.jsonc"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, existing) {
		t.Fatalf("existing workspace biome.jsonc changed: %q", got)
	}

	// A biome.json an earlier install wrote beside the biome.jsonc still hides
	// it: the install names it and leaves both files.
	written := []byte("{\"root\":true}\n")
	if err := os.WriteFile(filepath.Join(wsDir, "biome.json"), written, 0644); err != nil {
		t.Fatal(err)
	}
	emit := jsonl.New()
	var messages []string
	emit.Observe(func(message string) { messages = append(messages, message) })
	if err := ensureWorkspaceBiomeConfig(ctx, emit); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(messages) != 1 || !strings.Contains(messages[0], "ignore biome.jsonc") {
		t.Fatalf("install messages = %q, want the one warning that biome.json hides biome.jsonc", messages)
	}
	if got, err := os.ReadFile(filepath.Join(wsDir, "biome.json")); err != nil || !bytes.Equal(got, written) {
		t.Fatalf("biome.json = %q, %v; want it left as it was", got, err)
	}
}

func TestEnsureWorkspaceBiomeConfig_FailsWhenExtensionDefaultIsUnavailable(t *testing.T) {
	wsDir := t.TempDir()
	ctx := &pctx.Context{WorkspaceRoot: wsDir, Extension: pctx.Extension{Root: t.TempDir()}}

	err := ensureWorkspaceBiomeConfig(ctx, jsonl.New())
	if err == nil || !strings.Contains(err.Error(), "read extension biome.json") {
		t.Fatalf("error = %v, want safe missing-default diagnostic", err)
	}
	if _, statErr := os.Stat(filepath.Join(wsDir, "biome.json")); !os.IsNotExist(statErr) {
		t.Fatalf("workspace biome.json should not be created, stat error = %v", statErr)
	}
}

// ---- ensureWorkspaceNpmrc ----

// npmrcContext is a workspace-install context carrying the registries entry the
// scope lines are rendered from.
func npmrcContext(t *testing.T, wsDir string, scopes map[string]string) *pctx.Context {
	t.Helper()
	entry, err := json.Marshal(map[string]any{"npm": map[string]any{"scopes": scopes}})
	if err != nil {
		t.Fatal(err)
	}
	return &pctx.Context{WorkspaceRoot: wsDir, Params: pctx.Params{"registries": entry}}
}

func TestEnsureWorkspaceNpmrc_CreatesFile(t *testing.T) {
	wsDir := t.TempDir()

	ctx := npmrcContext(t, wsDir, map[string]string{"@putnami": "https://npm.putnami.dev"})
	if err := ensureWorkspaceNpmrc(ctx, jsonl.New()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(wsDir, ".npmrc"))
	if err != nil {
		t.Fatal(".npmrc should have been created")
	}
	if string(data) != "@putnami:registry=https://npm.putnami.dev\n" {
		t.Errorf(".npmrc should map the declared scope, got: %s", data)
	}
}

func TestEnsureWorkspaceNpmrc_WritesOneLinePerDeclaredScope(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "npm-publication", "npmrc-lines-come-from-registries")

	wsDir := t.TempDir()
	ctx := npmrcContext(t, wsDir, map[string]string{
		"@putnami": "https://npm.putnami.dev",
		"@acme":    "https://npm.acme.test",
	})
	if err := ensureWorkspaceNpmrc(ctx, jsonl.New()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, _ := os.ReadFile(filepath.Join(wsDir, ".npmrc"))
	want := "@acme:registry=https://npm.acme.test\n@putnami:registry=https://npm.putnami.dev\n"
	if string(data) != want {
		t.Errorf(".npmrc = %q, want %q", data, want)
	}
}

func TestEnsureWorkspaceNpmrc_WritesNothingWithoutADeclaration(t *testing.T) {
	wsDir := t.TempDir()

	ctx := &pctx.Context{WorkspaceRoot: wsDir, Params: pctx.Params{}}
	if err := ensureWorkspaceNpmrc(ctx, jsonl.New()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wsDir, ".npmrc")); !os.IsNotExist(err) {
		t.Error("a workspace that declares no npm scopes must get no generated .npmrc")
	}
}

func TestEnsureWorkspaceNpmrc_PreservesUnrelatedLines(t *testing.T) {
	wsDir := t.TempDir()
	original := "registry=https://registry.example.com/\n//registry.example.com/:_authToken=abc\n"
	os.WriteFile(filepath.Join(wsDir, ".npmrc"), []byte(original), 0644)

	ctx := npmrcContext(t, wsDir, map[string]string{"@putnami": "https://npm.putnami.dev"})
	if err := ensureWorkspaceNpmrc(ctx, jsonl.New()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, _ := os.ReadFile(filepath.Join(wsDir, ".npmrc"))
	content := string(data)
	if !strings.Contains(content, original) {
		t.Errorf("original .npmrc content lost, got: %s", content)
	}
	if !strings.Contains(content, "@putnami:registry=https://npm.putnami.dev") {
		t.Errorf(".npmrc should append the declared scope, got: %s", content)
	}
}

func TestEnsureWorkspaceNpmrc_PreservesLongUnrelatedLines(t *testing.T) {
	wsDir := t.TempDir()
	// bufio.Scanner's default 64 KiB token limit used to stop the rewrite here
	// without reporting its error, silently deleting this line and everything
	// after it from the user's .npmrc.
	longLine := "#" + strings.Repeat("x", 70*1024)
	original := longLine + "\nalways-auth=false\n"
	if err := os.WriteFile(filepath.Join(wsDir, ".npmrc"), []byte(original), 0644); err != nil {
		t.Fatal(err)
	}

	ctx := npmrcContext(t, wsDir, map[string]string{"@putnami": "https://npm.putnami.dev"})
	if err := ensureWorkspaceNpmrc(ctx, jsonl.New()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(wsDir, ".npmrc"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), original) {
		t.Fatal("rewriting the managed scope removed long or following user-owned lines")
	}
}

// The declaration is the source of truth: a stale generated line pointing at
// the previous registry is replaced in place, not left to send installs
// somewhere the workspace no longer names.
func TestEnsureWorkspaceNpmrc_ReplacesAStaleScopeLine(t *testing.T) {
	wsDir := t.TempDir()
	os.WriteFile(filepath.Join(wsDir, ".npmrc"), []byte("@putnami:registry=https://mirror.example.com\n//mirror.example.com/:_authToken=abc\n"), 0644)

	ctx := npmrcContext(t, wsDir, map[string]string{"@putnami": "https://npm.putnami.dev"})
	if err := ensureWorkspaceNpmrc(ctx, jsonl.New()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, _ := os.ReadFile(filepath.Join(wsDir, ".npmrc"))
	want := "@putnami:registry=https://npm.putnami.dev\n//mirror.example.com/:_authToken=abc\n"
	if string(data) != want {
		t.Errorf(".npmrc = %q, want %q", data, want)
	}
}

func TestEnsureWorkspaceNpmrc_LeavesAMatchingFileAlone(t *testing.T) {
	wsDir := t.TempDir()
	original := "@putnami:registry=https://npm.putnami.dev\n"
	path := filepath.Join(wsDir, ".npmrc")
	os.WriteFile(path, []byte(original), 0644)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	ctx := npmrcContext(t, wsDir, map[string]string{"@putnami": "https://npm.putnami.dev"})
	if err := ensureWorkspaceNpmrc(ctx, jsonl.New()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, _ := os.ReadFile(path)
	if string(data) != original {
		t.Errorf(".npmrc = %q, want it untouched", data)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Error("an already-correct .npmrc was rewritten")
	}
}

// ---- runTest ----

func TestRunTest_NoTestFiles(t *testing.T) {
	mockBunResolution(t)
	mockAllExec(t, successExec)

	ctx, _ := makeTestCtx(t)
	emit := jsonl.New()

	status, _, err := runTest(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK for project with no test files, got %q", status)
	}
	// The task declares the proof file required, so even a project with no
	// test file writes it, empty.
	data, err := os.ReadFile(filepath.Join(ctx.OutputPath, specreport.ProofsFilename))
	if err != nil || len(data) != 0 {
		t.Errorf("proof file = %q (err %v), want an empty file", data, err)
	}
}

func TestRunTest_WithTestFiles(t *testing.T) {
	mockBunResolution(t)

	ctx, dir := makeTestCtx(t)
	projectPath := filepath.Join(dir, "project")

	// Create test files
	os.MkdirAll(filepath.Join(projectPath, "test"), 0755)
	os.WriteFile(filepath.Join(projectPath, "test", "foo.test.ts"), []byte(""), 0644)

	// Mock exec to return success and create JUnit output
	mockAllExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		// Write JUnit file in output path
		junitXML := `<?xml version="1.0" encoding="UTF-8"?>
<testsuites tests="1" failures="0">
  <testsuite name="test" tests="1" failures="0">
    <testcase name="passes" classname="test"/>
  </testsuite>
</testsuites>`
		os.MkdirAll(ctx.OutputPath, 0755)
		os.WriteFile(filepath.Join(ctx.OutputPath, "results.junit.xml"), []byte(junitXML), 0644)
		return &exec.Result{Success: true, ExitCode: 0, Stdout: "all tests passed"}, nil
	})

	emit := jsonl.New()
	status, _, err := runTest(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK, got %q", status)
	}
}

func TestRunTest_FailedTests(t *testing.T) {
	mockBunResolution(t)

	ctx, dir := makeTestCtx(t)
	projectPath := filepath.Join(dir, "project")

	os.MkdirAll(filepath.Join(projectPath, "test"), 0755)
	os.WriteFile(filepath.Join(projectPath, "test", "foo.test.ts"), []byte(""), 0644)

	mockAllExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		junitXML := `<?xml version="1.0" encoding="UTF-8"?>
<testsuites tests="2" failures="1">
  <testsuite name="test" tests="2" failures="1">
    <testcase name="passes" classname="test"/>
    <testcase name="fails" classname="test">
      <failure message="assertion failed" type="AssertionError"/>
    </testcase>
  </testsuite>
</testsuites>`
		os.MkdirAll(ctx.OutputPath, 0755)
		os.WriteFile(filepath.Join(ctx.OutputPath, "results.junit.xml"), []byte(junitXML), 0644)
		return &exec.Result{Success: false, ExitCode: 1, Stdout: "", Stderr: "test failed"}, nil
	})

	emit := jsonl.New()
	status, _, err := runTest(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "FAILED" {
		t.Errorf("expected FAILED, got %q", status)
	}
}

func TestRunTest_WithCoverage(t *testing.T) {
	mockBunResolution(t)

	ctx, dir := makeTestCtx(t)
	ctx.Params = pctx.Params{"enforce-coverage": json.RawMessage(`true`)}
	projectPath := filepath.Join(dir, "project")

	os.MkdirAll(filepath.Join(projectPath, "test"), 0755)
	os.WriteFile(filepath.Join(projectPath, "test", "foo.test.ts"), []byte(""), 0644)
	os.MkdirAll(filepath.Join(projectPath, "src"), 0755)
	os.WriteFile(filepath.Join(projectPath, "src", "index.ts"), []byte("line1\nline2\n"), 0644)

	mockAllExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		junitXML := `<?xml version="1.0" encoding="UTF-8"?>
<testsuites tests="1" failures="0">
  <testsuite name="test" tests="1" failures="0">
    <testcase name="passes" classname="test"/>
  </testsuite>
</testsuites>`
		os.MkdirAll(ctx.OutputPath, 0755)
		os.WriteFile(filepath.Join(ctx.OutputPath, "results.junit.xml"), []byte(junitXML), 0644)
		os.WriteFile(filepath.Join(ctx.OutputPath, "lcov.info"), []byte("SF:src/index.ts\nDA:1,1\nDA:2,0\nend_of_record\n"), 0644)
		return &exec.Result{Success: true, ExitCode: 0}, nil
	})

	emit := jsonl.New()
	status, _, err := runTest(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK, got %q", status)
	}
}

// lcov50pct is an LCOV report whose LF/LH records report 1 of 2 instrumented
// lines hit → 50% line coverage.
const lcov50pct = "SF:src/index.ts\nLF:2\nLH:1\nend_of_record\n"

// lcovNoInstrumentedLines is an LCOV report that names a source file but
// contains no LF/LH records, so the parser produces TotalLines 0. This is the
// "no usable coverage data" case that must not pass a threshold.
const lcovNoInstrumentedLines = "SF:src/index.ts\nend_of_record\n"

// setupCoverageRun creates a project with one test file and a source file, then
// mocks exec so the test run "succeeds" and writes lcovContent to lcov.info.
// An empty lcovContent writes no lcov.info at all, exercising the missing-file
// path.
func setupCoverageRun(t *testing.T, params pctx.Params, lcovContent string) *pctx.Context {
	t.Helper()
	mockBunResolution(t)

	ctx, dir := makeTestCtx(t)
	ctx.Params = params
	projectPath := filepath.Join(dir, "project")

	os.MkdirAll(filepath.Join(projectPath, "test"), 0755)
	os.WriteFile(filepath.Join(projectPath, "test", "foo.test.ts"), []byte(""), 0644)
	// The LCOV parser reconciles coverage against source files on disk, so the
	// referenced file must exist for its records to count.
	os.MkdirAll(filepath.Join(projectPath, "src"), 0755)
	os.WriteFile(filepath.Join(projectPath, "src", "index.ts"), []byte("line1\nline2\n"), 0644)

	mockAllExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		junitXML := `<?xml version="1.0" encoding="UTF-8"?>
<testsuites tests="1" failures="0">
  <testsuite name="test" tests="1" failures="0">
    <testcase name="passes" classname="test"/>
  </testsuite>
</testsuites>`
		os.MkdirAll(ctx.OutputPath, 0755)
		os.WriteFile(filepath.Join(ctx.OutputPath, "results.junit.xml"), []byte(junitXML), 0644)
		if lcovContent != "" {
			os.WriteFile(filepath.Join(ctx.OutputPath, "lcov.info"), []byte(lcovContent), 0644)
		}
		return &exec.Result{Success: true, ExitCode: 0}, nil
	})

	return ctx
}

func TestRunTest_CoverageThresholdNotMet(t *testing.T) {
	// Validation cadence: --enforce-coverage collects the profile and the gate
	// fires. 50% line coverage cannot meet a 90% threshold → FAILED, even though
	// the test passes.
	ctx := setupCoverageRun(t, pctx.Params{
		"enforce-coverage":   json.RawMessage(`true`),
		"coverage-threshold": json.RawMessage(`90`),
	}, lcov50pct)

	status, _, err := runTest(ctx, jsonl.New(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "FAILED" {
		t.Errorf("expected FAILED (coverage below threshold), got %q", status)
	}
}

func TestRunTest_CoverageThresholdMet(t *testing.T) {
	// Validation cadence: --enforce-coverage on. 50% line coverage clears a 40%
	// threshold → OK.
	ctx := setupCoverageRun(t, pctx.Params{
		"enforce-coverage":   json.RawMessage(`true`),
		"coverage-threshold": json.RawMessage(`40`),
	}, lcov50pct)

	status, _, err := runTest(ctx, jsonl.New(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK (coverage above threshold), got %q", status)
	}
}

// TestRunTest_DefaultEnforcesCoverage pins the TS default, mirroring the Go
// path: a plain `putnami test` at 50% against a 90% threshold FAILS, with no
// flag passed. Under the old opt-in cadence this passed.
func TestRunTest_DefaultEnforcesCoverage(t *testing.T) {
	ctx := setupCoverageRun(t, pctx.Params{"coverage-threshold": json.RawMessage(`90`)}, lcov50pct)

	status, data, err := runTest(ctx, jsonl.New(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "FAILED" {
		t.Errorf("expected FAILED (the gate is on by default), got %q", status)
	}
	if _, ok := data["coverageSummary"]; !ok {
		t.Error("data has no coverageSummary; the default run must measure")
	}
}

// TestRunTest_NoEnforceStillMeasuresButNeverFails pins the TS escape hatch:
// --no-enforce-coverage keeps the measurement and the reported summary, but the
// threshold cannot fail the run.
func TestRunTest_NoEnforceStillMeasuresButNeverFails(t *testing.T) {
	ctx := setupCoverageRun(t, pctx.Params{
		"enforce-coverage":   json.RawMessage(`false`),
		"coverage-threshold": json.RawMessage(`90`),
	}, lcov50pct)

	status, data, err := runTest(ctx, jsonl.New(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK (--no-enforce-coverage cannot fail), got %q", status)
	}
	if _, ok := data["coverageSummary"]; !ok {
		t.Error("data has no coverageSummary; the escape hatch must still measure")
	}
}

// TestRunTest_CoverageOptOutSkipsInstrumentation pins the TS opt-out: with
// coverage:false nothing is measured and the inherited threshold is inert, even
// though the gate now defaults on.
func TestRunTest_CoverageOptOutSkipsInstrumentation(t *testing.T) {
	ctx := setupCoverageRun(t, pctx.Params{
		"coverage":           json.RawMessage(`false`),
		"coverage-threshold": json.RawMessage(`90`),
	}, lcov50pct)

	status, data, err := runTest(ctx, jsonl.New(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK (opt-out zeroes the threshold), got %q", status)
	}
	if _, ok := data["coverageSummary"]; ok {
		t.Errorf("data has coverageSummary %v, want none (coverage not collected)", data["coverageSummary"])
	}
}

func TestRunTest_CoverageThresholdNoData(t *testing.T) {
	// A threshold is set and --enforce-coverage is on but no coverage file is
	// produced → FAILED rather than silently passing.
	ctx := setupCoverageRun(t, pctx.Params{
		"enforce-coverage":   json.RawMessage(`true`),
		"coverage-threshold": json.RawMessage(`80`),
	}, "")

	status, _, err := runTest(ctx, jsonl.New(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "FAILED" {
		t.Errorf("expected FAILED (no coverage data), got %q", status)
	}
}

func TestRunTest_CoverageThresholdEmptyLCOV(t *testing.T) {
	// An lcov.info that exists but has no instrumented lines parses to
	// LineCoverage 100 over TotalLines 0. It must be treated as "no coverage
	// data" and fail the threshold, not pass as a spurious 100%.
	ctx := setupCoverageRun(t, pctx.Params{
		"enforce-coverage":   json.RawMessage(`true`),
		"coverage-threshold": json.RawMessage(`80`),
	}, lcovNoInstrumentedLines)

	status, _, err := runTest(ctx, jsonl.New(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "FAILED" {
		t.Errorf("expected FAILED (empty LCOV has no usable coverage data), got %q", status)
	}
}

// TestRunTest_CoverageOptOutSurvivesEnforce is the TS twin of the Go
// TestRun_CoverageThresholdSkippedWhenCoverageDisabled and the review
// regression: --enforce-coverage is a global cadence switch that must NOT override
// a project's coverage:false opt-out. A vocabulary-only project that opts out with
// an inherited threshold must pass under validation rather than failing with "no
// coverage data was produced".
func TestRunTest_CoverageOptOutSurvivesEnforce(t *testing.T) {
	ctx := setupCoverageRun(t, pctx.Params{
		"enforce-coverage":   json.RawMessage(`true`),
		"coverage-threshold": json.RawMessage(`80`),
		"coverage":           json.RawMessage(`false`),
	}, lcovNoInstrumentedLines)

	status, data, err := runTest(ctx, jsonl.New(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK (coverage:false opt-out survives --enforce-coverage), got %q", status)
	}
	if _, ok := data["coverageSummary"]; ok {
		t.Errorf("data has coverageSummary %v, want none (opted out)", data["coverageSummary"])
	}
}

func TestCapitalize(t *testing.T) {
	cases := map[string]string{
		"":                "",
		"coverage 5% low": "Coverage 5% low",
		"Already":         "Already",
		"123":             "123",
	}
	for in, want := range cases {
		if got := capitalize(in); got != want {
			t.Errorf("capitalize(%q) = %q, want %q", in, got, want)
		}
	}
}

// ---- runLint ----

func TestRunLint_Success(t *testing.T) {
	mockBiomeResolution(t)

	mockAllExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		return &exec.Result{Success: true, ExitCode: 0, Stdout: `{"diagnostics":[]}`}, nil
	})

	ctx, _ := makeTestCtx(t)
	emit := jsonl.New()

	status, _, err := runLint(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK, got %q", status)
	}
}

func TestRunLint_FormatFails(t *testing.T) {
	mockBiomeResolution(t)

	callCount := 0
	mockAllExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		callCount++
		if callCount == 1 {
			// Format fails
			return &exec.Result{Success: false, ExitCode: 1, Stdout: `{"diagnostics":[{"severity":"error","description":"bad format","file":"src/a.ts","line":1,"column":1,"category":"format"}]}`}, nil
		}
		return &exec.Result{Success: true, ExitCode: 0, Stdout: `{"diagnostics":[]}`}, nil
	})

	ctx, _ := makeTestCtx(t)
	emit := jsonl.New()

	status, _, err := runLint(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "FAILED" {
		t.Errorf("expected FAILED when format fails, got %q", status)
	}
}

func TestRunLintFormat_Success(t *testing.T) {
	mockBiomeResolution(t)

	mockAllExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		return &exec.Result{Success: true, ExitCode: 0, Stdout: `{"diagnostics":[]}`}, nil
	})

	ctx, _ := makeTestCtx(t)
	emit := jsonl.New()

	status, _, err := runLintFormat(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK, got %q", status)
	}
}

func TestRunLintCheck_Success(t *testing.T) {
	mockBiomeResolution(t)

	mockAllExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		return &exec.Result{Success: true, ExitCode: 0, Stdout: `{"diagnostics":[]}`}, nil
	})

	ctx, _ := makeTestCtx(t)
	emit := jsonl.New()

	status, _, err := runLintCheck(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK, got %q", status)
	}
}

// ---- runWorkspaceInstall ----

func TestRunWorkspaceInstall_Success(t *testing.T) {
	mockBunResolution(t)

	ctx, dir := makeTestCtx(t)
	// Create extension manifest
	os.WriteFile(filepath.Join(dir, "putnami.extension.json"), []byte(`{}`), 0644)
	os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"private":true}`), 0644)
	writeExtensionConfigDefaults(t, dir)

	mockAllExec(t, successExec)

	emit := jsonl.New()
	status, _, err := runWorkspaceInstall(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK, got %q", status)
	}
}

func TestRunWorkspaceInstall_ExecFails(t *testing.T) {
	mockBunResolution(t)

	ctx, dir := makeTestCtx(t)
	os.WriteFile(filepath.Join(dir, "putnami.extension.json"), []byte(`{}`), 0644)
	os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"private":true}`), 0644)
	writeExtensionConfigDefaults(t, dir)

	mockAllExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		return &exec.Result{Success: false, ExitCode: 1, Stderr: "install failed"}, nil
	})

	emit := jsonl.New()
	status, _, err := runWorkspaceInstall(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "FAILED" {
		t.Errorf("expected FAILED, got %q", status)
	}
}

// ---- runPackageNpm ----

func TestRunPackageNpm_Success(t *testing.T) {
	ctx, dir := makeTestCtx(t)
	projectPath := filepath.Join(dir, "project")

	// Create build output in the workspace .putnami/out location
	buildDir := filepath.Join(dir, ".putnami", "out", "project", "~build", "lib")
	os.MkdirAll(buildDir, 0755)
	os.WriteFile(filepath.Join(buildDir, "index.js"), []byte("exports.x = 1;"), 0644)

	// Create package.json with exports
	pkgJSON := `{"name":"@test/pkg","version":"1.0.0","exports":{"./index":"./src/index.ts"}}`
	os.WriteFile(filepath.Join(projectPath, "package.json"), []byte(pkgJSON), 0644)

	ctx.Version = &pctx.Version{SHA: "abc123", Branch: "main"}

	emit := jsonl.New()
	status, data, err := runPackageNpm(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK, got %q", status)
	}
	if data["version"] == nil {
		t.Error("expected version in data")
	}
}

func TestRunPackageNpm_NoBuildOutput(t *testing.T) {
	ctx, dir := makeTestCtx(t)
	projectPath := filepath.Join(dir, "project")

	pkgJSON := `{"name":"@test/pkg","version":"1.0.0"}`
	os.WriteFile(filepath.Join(projectPath, "package.json"), []byte(pkgJSON), 0644)

	ctx.Version = &pctx.Version{SHA: "abc123", Branch: "main"}

	emit := jsonl.New()
	status, _, err := runPackageNpm(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "SKIP" {
		t.Errorf("expected SKIP for no build output, got %q", status)
	}
}

// ---- runPackageDocker ----

func TestRunPackageDocker_DryRun(t *testing.T) {
	ctx, dir := makeTestCtx(t)
	projectPath := filepath.Join(dir, "project")

	// Create compile output in the workspace .putnami/out location
	compileDir := filepath.Join(dir, ".putnami", "out", "project", "~build", "compile")
	os.MkdirAll(compileDir, 0755)
	os.WriteFile(filepath.Join(compileDir, "serve-linux-x64"), []byte("binary"), 0755)

	os.WriteFile(filepath.Join(projectPath, "package.json"), []byte(`{"name":"@test/pkg","version":"1.0.0"}`), 0644)

	ctx.Version = &pctx.Version{SHA: "abc123", Branch: "main"}
	ctx.Params = pctx.Params{"dry-run": json.RawMessage(`true`), "port": json.RawMessage(`3000`)}

	emit := jsonl.New()
	status, _, err := runPackageDocker(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK, got %q", status)
	}
}

// ---- runBuildGenerate ----

func TestRunBuildGenerate_Success(t *testing.T) {
	mockBunResolution(t)
	mockAllExec(t, successExec)

	ctx, dir := makeTestCtx(t)
	projectPath := filepath.Join(dir, "project")

	// Create src for content hash
	os.MkdirAll(filepath.Join(projectPath, "src"), 0755)
	os.WriteFile(filepath.Join(projectPath, "src", "index.ts"), []byte("export const x = 1;"), 0644)

	emit := jsonl.New()
	status, data, err := runBuildGenerate(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK, got %q", status)
	}
	if data["hash"] == nil {
		t.Error("expected hash in data")
	}
}

// ---- doGenerate ----

func TestCapabilityManifestForBundledServe_FailsClosedForServerLoaderWithoutManifest(t *testing.T) {
	path, generate, err := capabilityManifestForBundledServe(
		map[string]string{"api-loader": "/project/.gen/src/api.gen.ts"},
		map[string]string{},
	)
	if err == nil || !strings.Contains(err.Error(), "require schema/capabilities.json") {
		t.Fatalf("expected missing manifest error, got path=%q generate=%v err=%v", path, generate, err)
	}
}

func TestCapabilityManifestForBundledServe_ManifestIsAuthoritativeWithoutExportMap(t *testing.T) {
	want := "/project/.gen/schema/capabilities.json"
	path, generate, err := capabilityManifestForBundledServe(
		map[string]string{},
		map[string]string{"schema/capabilities.json": want},
	)
	if err != nil || !generate || path != want {
		t.Fatalf("path=%q generate=%v err=%v, want manifest-driven generation", path, generate, err)
	}
}

func TestCapabilityManifestForBundledServe_IgnoresClientAndNonCodeLoaders(t *testing.T) {
	path, generate, err := capabilityManifestForBundledServe(
		map[string]string{
			"react-client-loader": "/project/.gen/src/react-client.ts",
			"config-loader":       "/project/.gen/conf/.env.test.yaml",
		},
		map[string]string{},
	)
	if err != nil || generate || path != "" {
		t.Fatalf("path=%q generate=%v err=%v, want no bundled activation", path, generate, err)
	}
}

func TestDoGenerate_Success(t *testing.T) {
	mockBunResolution(t)
	mockAllExec(t, successExec)

	ctx, dir := makeTestCtx(t)
	projectPath := filepath.Join(dir, "project")

	os.MkdirAll(filepath.Join(projectPath, "src"), 0755)
	os.WriteFile(filepath.Join(projectPath, "src", "index.ts"), []byte("const x = 1;"), 0644)

	emit := jsonl.New()
	result, err := doGenerate(ctx, emit, projectPath, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.Hash == "" {
		t.Error("expected non-empty hash")
	}
	if result.Mode != "build" {
		t.Errorf("expected mode 'build', got %q", result.Mode)
	}
}

func TestDoGenerate_WithMode(t *testing.T) {
	mockBunResolution(t)
	mockAllExec(t, successExec)

	ctx, dir := makeTestCtx(t)
	ctx.Params = pctx.Params{"mode": json.RawMessage(`"serve"`)}
	projectPath := filepath.Join(dir, "project")

	os.MkdirAll(filepath.Join(projectPath, "src"), 0755)
	os.WriteFile(filepath.Join(projectPath, "src", "index.ts"), []byte("const x = 1;"), 0644)

	emit := jsonl.New()
	result, err := doGenerate(ctx, emit, projectPath, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Mode != "serve" {
		t.Errorf("expected mode 'serve', got %q", result.Mode)
	}
}

// TestDoGenerate_ManifestDoesNotRecordTheMode holds that the build and the test
// generate of one project write the same .gen/generate-result.json. Both tasks
// declare that .gen tree as their output, so a manifest that differs by mode
// alone makes each restore of one rewrite the tree the other left.
func TestDoGenerate_ManifestDoesNotRecordTheMode(t *testing.T) {
	mockBunResolution(t)
	mockAllExec(t, successExec)

	manifests := map[string]string{}
	for _, mode := range []string{"build", "test"} {
		ctx, dir := makeTestCtx(t)
		ctx.Params = pctx.Params{"mode": json.RawMessage(`"` + mode + `"`)}
		projectPath := filepath.Join(dir, "project")
		os.MkdirAll(filepath.Join(projectPath, "src"), 0755)
		os.WriteFile(filepath.Join(projectPath, "src", "index.ts"), []byte("const x = 1;"), 0644)

		result, err := doGenerate(ctx, jsonl.New(), projectPath, nil)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", mode, err)
		}
		if result.Mode != mode {
			t.Errorf("%s: in-memory mode = %q", mode, result.Mode)
		}
		data, err := os.ReadFile(filepath.Join(projectPath, ".gen", "generate-result.json"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), `"mode"`) {
			t.Errorf("%s: generate-result.json records the mode:\n%s", mode, data)
		}
		manifests[mode] = string(data)
	}
	if manifests["build"] != manifests["test"] {
		t.Errorf("the build and test generate wrote different manifests:\nbuild: %s\ntest: %s", manifests["build"], manifests["test"])
	}
}

func TestDoGenerate_SyncsCommittedInfraRequirements(t *testing.T) {
	spectest.Proves(t, "infra/infrastructure-requirements-contract", "committed-requirements-are-synced-from-the-fragments", "the-typescript-extension-syncs-the-committed-requirements")
	mockBunResolution(t)

	ctx, dir := makeTestCtx(t)
	projectPath := filepath.Join(dir, "project")
	if err := os.MkdirAll(filepath.Join(projectPath, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectPath, "src", "index.ts"), []byte("const x = 1;"), 0o644); err != nil {
		t.Fatal(err)
	}

	depDir := filepath.Join(projectPath, "node_modules", "infra-ext")
	if err := os.MkdirAll(depDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(depDir, "putnami.extension.json"),
		[]byte(`{"hooks":{"preBuild":{"kind":"command","command":"bun","args":["gen.ts"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectPath, "package.json"),
		[]byte(`{"name":"@test/pkg","dependencies":{"infra-ext":"^1.0.0"}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	mockAllExec(t, func(_ string, _ []string, _ ...exec.Option) (*exec.Result, error) {
		sidecar := filepath.Join(projectPath, ".gen", "infra", "database.json")
		if err := os.MkdirAll(filepath.Dir(sidecar), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sidecar,
			[]byte(`{"protocolVersion":2,"databases":[{"name":"primary","engine":"postgres","schemas":["app"]}]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		return &exec.Result{Success: true, ExitCode: 0, Stdout: completeHookSummary + "\n"}, nil
	})

	emit := jsonl.New()
	if _, err := doGenerate(ctx, emit, projectPath, nil); err != nil {
		t.Fatalf("doGenerate: %v", err)
	}

	data, err := os.ReadFile(infra.ProjectRequirementsPath(projectPath))
	if err != nil {
		t.Fatalf("read committed infra requirements: %v", err)
	}
	var manifest infra.PerProjectManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("parse committed infra requirements: %v", err)
	}
	if len(manifest.Databases) != 1 || manifest.Databases[0].Name != "primary" {
		t.Fatalf("databases = %+v, want primary", manifest.Databases)
	}
}

// secretsFragment is the scratch fragment the @putnami/application preBuild hook
// writes from its activated config registry (bin/generate.ts →
// emitInfraRequirements). Canonical NAMES only: the emitter never has a value to
// serialize, and these tests assert the sync keeps it that way.
func secretsFragment(names ...string) string {
	quoted := make([]string, 0, len(names))
	for _, n := range names {
		quoted = append(quoted, strconv.Quote(n))
	}
	return `{"$schema":"https://putnami.dev/schemas/putnami-infra.json","protocolVersion":2,"secrets":[` +
		strings.Join(quoted, ",") + `]}`
}

const databaseFragment = `{"protocolVersion":2,"databases":[{"name":"primary","engine":"postgres","schemas":["app"]}]}`

const migrationFragment = `{"protocolVersion":2,"databases":[{"name":"ledger","engine":"postgres","schemas":["ledger"]}]}`

// newInfraHookProject builds a project whose package.json declares one
// dependency that registers a preBuild hook, which is what makes doGenerate
// actually run hooks — and therefore run the committed infra sync.
func newInfraHookProject(t *testing.T) (*pctx.Context, string) {
	t.Helper()
	ctx, dir := makeTestCtx(t)
	projectPath := filepath.Join(dir, "project")
	if err := os.MkdirAll(filepath.Join(projectPath, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectPath, "src", "index.ts"), []byte("const x = 1;"), 0o644); err != nil {
		t.Fatal(err)
	}
	depDir := filepath.Join(projectPath, "node_modules", "infra-ext")
	if err := os.MkdirAll(depDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(depDir, "putnami.extension.json"),
		[]byte(`{"hooks":{"preBuild":{"kind":"command","command":"bun","args":["gen.ts"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectPath, "package.json"),
		[]byte(`{"name":"@test/pkg","dependencies":{"infra-ext":"^1.0.0"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return ctx, projectPath
}

// mockInfraFragmentHook makes the mocked preBuild hook write the given
// <slug>.json scratch fragments under <project>/.gen/infra, the way the real bun
// hooks do: @putnami/application writes secrets.json, the database and migration
// producers write their own slugs. Every call rewrites the same set, so a test
// can run doGenerate twice with different sets and watch the committed manifest
// converge on the second one.
func mockInfraFragmentHook(t *testing.T, projectPath string, fragments map[string]string) {
	t.Helper()
	mockAllExec(t, func(_ string, _ []string, _ ...exec.Option) (*exec.Result, error) {
		dir := filepath.Join(projectPath, ".gen", "infra")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		for slug, body := range fragments {
			if err := os.WriteFile(filepath.Join(dir, slug+".json"), []byte(body), 0o644); err != nil {
				return nil, err
			}
		}
		return &exec.Result{Success: true, ExitCode: 0, Stdout: completeHookSummary + "\n"}, nil
	})
}

func readCommittedInfra(t *testing.T, projectPath string) infra.PerProjectManifest {
	t.Helper()
	data, err := os.ReadFile(infra.ProjectRequirementsPath(projectPath))
	if err != nil {
		t.Fatalf("read committed infra requirements: %v", err)
	}
	var manifest infra.PerProjectManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("parse committed infra requirements: %v", err)
	}
	return manifest
}

// TestDoGenerate_CommitsSecretNamesAlongsideOtherProducers is the lifecycle
// regression for the dropped-secret defect: the @putnami/application preBuild
// hook emitted its secrets fragment from a config registry that had not been
// activated (no generated-loader imports, no ConfigContributor walk), so the
// committed manifest carried the database requirement and nothing else while
// schema/config.json declared the sensitive field. The Go side owns the other
// half of that contract — one sync, after every producer, merging every slug.
func TestDoGenerate_CommitsSecretNamesAlongsideOtherProducers(t *testing.T) {
	mockBunResolution(t)
	ctx, projectPath := newInfraHookProject(t)
	mockInfraFragmentHook(t, projectPath, map[string]string{
		"database":  databaseFragment,
		"migration": migrationFragment,
		"secrets":   secretsFragment("analytics.secret", "billing.api_key"),
	})

	if _, err := doGenerate(ctx, jsonl.New(), projectPath, nil); err != nil {
		t.Fatalf("doGenerate: %v", err)
	}

	manifest := readCommittedInfra(t, projectPath)
	if !reflect.DeepEqual(manifest.Secrets, []string{"analytics.secret", "billing.api_key"}) {
		t.Fatalf("secrets = %+v, want both canonical names", manifest.Secrets)
	}
	// Adding secrets must not cost the other producers their resources: the sync
	// merges every fragment slug rather than replacing the committed file with
	// whichever producer wrote last.
	names := make([]string, 0, len(manifest.Databases))
	for _, db := range manifest.Databases {
		names = append(names, db.Name)
	}
	sort.Strings(names)
	if !reflect.DeepEqual(names, []string{"ledger", "primary"}) {
		t.Fatalf("databases = %+v, want ledger and primary to survive the merge", names)
	}
}

// TestDoGenerate_DropsOnlyTheRemovedSecret pins the removal half. The committed
// manifest is rebuilt from the fragments on every run — never patched — so a
// sensitive field deleted from the source removes exactly its own secret name
// and leaves every other requirement standing.
func TestDoGenerate_DropsOnlyTheRemovedSecret(t *testing.T) {
	mockBunResolution(t)
	ctx, projectPath := newInfraHookProject(t)

	mockInfraFragmentHook(t, projectPath, map[string]string{
		"database": databaseFragment,
		"secrets":  secretsFragment("analytics.secret", "billing.api_key"),
	})
	if _, err := doGenerate(ctx, jsonl.New(), projectPath, nil); err != nil {
		t.Fatalf("first doGenerate: %v", err)
	}

	mockInfraFragmentHook(t, projectPath, map[string]string{
		"database": databaseFragment,
		"secrets":  secretsFragment("analytics.secret"),
	})
	if _, err := doGenerate(ctx, jsonl.New(), projectPath, nil); err != nil {
		t.Fatalf("second doGenerate: %v", err)
	}

	manifest := readCommittedInfra(t, projectPath)
	if !reflect.DeepEqual(manifest.Secrets, []string{"analytics.secret"}) {
		t.Fatalf("secrets = %+v, want only analytics.secret", manifest.Secrets)
	}
	if len(manifest.Databases) != 1 || manifest.Databases[0].Name != "primary" {
		t.Fatalf("databases = %+v, want primary to survive the secret removal", manifest.Databases)
	}
}

// TestDoGenerate_DropsSecretsWhenTheProducerStops covers the producer that stops
// emitting entirely: ClearGeneratedRequirementSidecars runs before the hooks, so
// a fragment nobody rewrote cannot survive into the committed manifest. Without
// that ordering a workload that removed its last sensitive field would keep
// requiring a secret forever.
func TestDoGenerate_DropsSecretsWhenTheProducerStops(t *testing.T) {
	mockBunResolution(t)
	ctx, projectPath := newInfraHookProject(t)

	mockInfraFragmentHook(t, projectPath, map[string]string{
		"database": databaseFragment,
		"secrets":  secretsFragment("analytics.secret"),
	})
	if _, err := doGenerate(ctx, jsonl.New(), projectPath, nil); err != nil {
		t.Fatalf("first doGenerate: %v", err)
	}

	mockInfraFragmentHook(t, projectPath, map[string]string{"database": databaseFragment})
	if _, err := doGenerate(ctx, jsonl.New(), projectPath, nil); err != nil {
		t.Fatalf("second doGenerate: %v", err)
	}

	manifest := readCommittedInfra(t, projectPath)
	if len(manifest.Secrets) != 0 {
		t.Fatalf("secrets = %+v, want none once the producer stopped emitting", manifest.Secrets)
	}
	if len(manifest.Databases) != 1 {
		t.Fatalf("databases = %+v, want the database requirement untouched", manifest.Databases)
	}
}

// TestDoGenerate_CommittedInfraIsBatchEqualToSolo pins the property the whole
// sidecar protocol rests on: build-generate may run concurrently for the build
// and the test pipeline, and batched for several projects in one process, so the
// committed bytes must depend only on the fragments — not on which path wrote
// them. Compared as BYTES because the committed manifest is reviewed in a diff.
func TestDoGenerate_CommittedInfraIsBatchEqualToSolo(t *testing.T) {
	mockBunResolution(t)

	fragments := map[string]string{
		"database": databaseFragment,
		"secrets":  secretsFragment("billing.api_key", "analytics.secret"),
	}

	soloCtx, soloPath := newInfraHookProject(t)
	mockInfraFragmentHook(t, soloPath, fragments)
	if _, err := doGenerate(soloCtx, jsonl.New(), soloPath, nil); err != nil {
		t.Fatalf("solo doGenerate: %v", err)
	}
	solo, err := os.ReadFile(infra.ProjectRequirementsPath(soloPath))
	if err != nil {
		t.Fatalf("read solo committed manifest: %v", err)
	}

	batchCtx, batchPath := newInfraHookProject(t)
	mockInfraFragmentHook(t, batchPath, fragments)
	batchCtx.SelectedProjects = []pctx.ProjectRef{
		{ID: "/project", Name: "@test/pkg", Path: "project", FullPath: batchPath},
	}
	if _, _, err := runBuildGenerateBatch(batchCtx); err != nil {
		t.Fatalf("batch generate: %v", err)
	}
	batch, err := os.ReadFile(infra.ProjectRequirementsPath(batchPath))
	if err != nil {
		t.Fatalf("read batch committed manifest: %v", err)
	}

	if string(solo) != string(batch) {
		t.Fatalf("batch committed manifest != solo\nsolo:\n%s\nbatch:\n%s", solo, batch)
	}
	// The fragment listed its secrets unsorted; the committed bytes are sorted
	// and deterministic, which is what makes two writers interchangeable.
	if !strings.Contains(string(solo), `"analytics.secret",`) {
		t.Fatalf("committed manifest is not in sorted order:\n%s", solo)
	}
}

// ---- runServe ----

func TestRunServe_NoEntrypoint(t *testing.T) {
	mockBunResolution(t)
	mockAllExec(t, successExec)

	ctx, _ := makeTestCtx(t)
	emit := jsonl.New()

	status, _, err := runServe(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "FAILED" {
		t.Errorf("expected FAILED for missing entrypoint, got %q", status)
	}
}

// ---- runBuild ----

func TestRunBuild_OnlyGenerate(t *testing.T) {
	mockBunResolution(t)
	mockAllExec(t, successExec)

	ctx, dir := makeTestCtx(t)
	ctx.Params = pctx.Params{"generate": json.RawMessage(`true`)}
	projectPath := filepath.Join(dir, "project")

	os.MkdirAll(filepath.Join(projectPath, "src"), 0755)
	os.WriteFile(filepath.Join(projectPath, "src", "index.ts"), []byte("export const x = 1;"), 0644)

	emit := jsonl.New()
	status, _, err := runBuild(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK, got %q", status)
	}
}

func TestRunBuild_TranspileSuccess(t *testing.T) {
	mockBunResolution(t)

	ctx, dir := makeTestCtx(t)
	ctx.Params = pctx.Params{"transpile": json.RawMessage(`true`)}
	projectPath := filepath.Join(dir, "project")

	os.MkdirAll(filepath.Join(projectPath, "src"), 0755)
	os.WriteFile(filepath.Join(projectPath, "src", "index.ts"), []byte("export const x = 1;"), 0644)
	os.WriteFile(filepath.Join(projectPath, "package.json"), []byte(`{"name":"@test/pkg","exports":{"./index":"./src/index.ts"}}`), 0644)

	mockAllExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		// Create transpile output
		libDir := filepath.Join(ctx.OutputPath, "lib")
		os.MkdirAll(libDir, 0755)
		os.WriteFile(filepath.Join(libDir, "index.js"), []byte("const x = 1;"), 0644)
		return &exec.Result{Success: true, ExitCode: 0}, nil
	})

	emit := jsonl.New()
	status, _, err := runBuild(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK, got %q", status)
	}
}

func TestRunBuild_TypesSuccess(t *testing.T) {
	mockBunResolution(t)

	ctx, dir := makeTestCtx(t)
	ctx.Params = pctx.Params{"types": json.RawMessage(`true`)}
	projectPath := filepath.Join(dir, "project")

	os.MkdirAll(filepath.Join(projectPath, "src"), 0755)
	os.WriteFile(filepath.Join(projectPath, "src", "index.ts"), []byte("export type Foo = string;"), 0644)

	mockAllExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		typesDir := filepath.Join(ctx.OutputPath, "types")
		os.MkdirAll(typesDir, 0755)
		os.WriteFile(filepath.Join(typesDir, "index.d.ts"), []byte("export type Foo = string;"), 0644)
		return &exec.Result{Success: true, ExitCode: 0}, nil
	})

	emit := jsonl.New()
	status, _, err := runBuild(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK, got %q", status)
	}
}

func TestRunBuild_CompileSuccess(t *testing.T) {
	mockBunResolution(t)

	ctx, dir := makeTestCtx(t)
	ctx.Params = pctx.Params{"compile": json.RawMessage(`true`)}
	// The entrypoint arrives in this extension's OWN namespaced probe metadata
	// since an earlier migration; job context v2 no longer carries `main`.
	// Seeding the superseded ctx.Project.Main still COMPILES (the wire type keeps
	// the doc-marked-superseded member) but resolves to no entrypoint, so this
	// test used to return at runBuild's empty-entrypoint guard and emit JSONL
	// byte-identical to its own _CompileNoEntrypoint twin.
	ctx.Project.Metadata = map[string]json.RawMessage{
		tsExtensionName: json.RawMessage(`{"main":"src/main.ts"}`),
	}
	projectPath := filepath.Join(dir, "project")
	os.MkdirAll(filepath.Join(projectPath, "src"), 0755)
	os.WriteFile(filepath.Join(projectPath, "src", "main.ts"), []byte("console.log('hi')"), 0644)

	mockAllExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		for i, a := range args {
			if a == "--outfile" && i+1 < len(args) {
				os.MkdirAll(filepath.Dir(args[i+1]), 0755)
				os.WriteFile(args[i+1], []byte("binary"), 0755)
			}
		}
		return &exec.Result{Success: true, ExitCode: 0}, nil
	})

	events := captureEvents(t, func() {
		status, _, err := runBuild(ctx, jsonl.New(), nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if status != "OK" {
			t.Errorf("expected OK, got %q", status)
		}
	})

	// "OK" alone cannot tell the compiled branch from the skipped one — both
	// return OK. The metric and the artifacts on disk only exist if RunCompile
	// actually ran.
	assertCompiledExecutables(t, events, 1)
	assertCompileArtifacts(t, ctx.OutputPath, "main")
	if findEvent(events, func(e map[string]any) bool {
		return e["type"] == "log" && strings.Contains(str(e["message"]), "No compile entrypoint found")
	}) != nil {
		t.Error("the compile phase was skipped for want of an entrypoint")
	}
}

func TestRunBuild_CompileNoEntrypoint(t *testing.T) {
	mockBunResolution(t)
	mockAllExec(t, successExec)

	ctx, _ := makeTestCtx(t)
	ctx.Params = pctx.Params{"compile": json.RawMessage(`true`)}

	events := captureEvents(t, func() {
		status, _, err := runBuild(ctx, jsonl.New(), nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if status != "OK" {
			t.Errorf("expected OK (skip compile), got %q", status)
		}
	})

	// runBuild opens the phase before resolving, so the skip is visible as the
	// log line plus the ABSENCE of the metric — not as a missing phase.
	if findEvent(events, func(e map[string]any) bool {
		return e["type"] == "log" && strings.Contains(str(e["message"]), "No compile entrypoint found")
	}) == nil {
		t.Errorf("the skip was not reported; events = %v", events)
	}
	if findEvent(events, func(e map[string]any) bool {
		return e["type"] == "metric" && e["name"] == "compiled-executables"
	}) != nil {
		t.Errorf("a project with no entrypoint reported compiled executables; events = %v", events)
	}
}

// ---- runBuildTranspile ----

func TestRunBuildTranspile_Success(t *testing.T) {
	mockBunResolution(t)

	ctx, dir := makeTestCtx(t)
	projectPath := filepath.Join(dir, "project")

	os.MkdirAll(filepath.Join(projectPath, "src"), 0755)
	os.WriteFile(filepath.Join(projectPath, "src", "index.ts"), []byte("export const x = 1;"), 0644)
	os.WriteFile(filepath.Join(projectPath, "package.json"), []byte(`{"name":"@test/pkg","exports":{"./index":"./src/index.ts"}}`), 0644)

	mockAllExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		libDir := filepath.Join(ctx.OutputPath, "lib")
		os.MkdirAll(libDir, 0755)
		os.WriteFile(filepath.Join(libDir, "index.js"), []byte("const x = 1;"), 0644)
		return &exec.Result{Success: true, ExitCode: 0}, nil
	})

	emit := jsonl.New()
	status, _, err := runBuildTranspile(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK, got %q", status)
	}
}

// ---- runBuildTypes ----

func TestRunBuildTypes_Success(t *testing.T) {
	mockBunResolution(t)

	ctx, dir := makeTestCtx(t)
	projectPath := filepath.Join(dir, "project")

	os.MkdirAll(filepath.Join(projectPath, "src"), 0755)
	os.WriteFile(filepath.Join(projectPath, "src", "index.ts"), []byte("export type Foo = string;"), 0644)

	mockAllExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		typesDir := filepath.Join(ctx.OutputPath, "types")
		os.MkdirAll(typesDir, 0755)
		os.WriteFile(filepath.Join(typesDir, "index.d.ts"), []byte("export type Foo = string;"), 0644)
		return &exec.Result{Success: true, ExitCode: 0}, nil
	})

	emit := jsonl.New()
	status, _, err := runBuildTypes(ctx, emit, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "OK" {
		t.Errorf("expected OK, got %q", status)
	}
}

// ---- runBuildCompile ----

// captureEvents runs fn with os.Stdout pointed at a temp file and returns the
// JSONL events it emitted, decoded.
//
// A job's observable contract IS its event stream, and a "did the phase run?"
// question cannot be answered from the returned status: a skipped compile and a
// successful one both return OK. Writing to a file rather than a pipe avoids
// deadlocking on a stream larger than the pipe buffer.
func captureEvents(t *testing.T, fn func()) []map[string]any {
	t.Helper()
	path := filepath.Join(t.TempDir(), "events.jsonl")
	out, err := os.Create(path) //nolint:gosec // test fixture path
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = out
	func() {
		defer func() {
			os.Stdout = original
			_ = out.Close()
		}()
		fn()
	}()

	data, err := os.ReadFile(path) //nolint:gosec // test fixture path
	if err != nil {
		t.Fatal(err)
	}
	var events []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("emitted a line that is not JSONL: %q (%v)", line, err)
		}
		events = append(events, event)
	}
	return events
}

func findEvent(events []map[string]any, match func(map[string]any) bool) map[string]any {
	for _, event := range events {
		if match(event) {
			return event
		}
	}
	return nil
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// assertCompiledExecutables pins the compile phase's SUCCESS branch: the
// compiled-executables metric and the phase-end success event are emitted only
// after build.RunCompile returned without errors.
func assertCompiledExecutables(t *testing.T, events []map[string]any, want int) {
	t.Helper()
	metric := findEvent(events, func(e map[string]any) bool {
		return e["type"] == "metric" && e["name"] == "compiled-executables"
	})
	if metric == nil {
		t.Fatalf("no compiled-executables metric — the compile phase never ran; events = %v", events)
	}
	if value, _ := metric["value"].(float64); int(value) != want {
		t.Errorf("compiled-executables = %v, want %d", metric["value"], want)
	}
	if findEvent(events, func(e map[string]any) bool {
		return e["type"] == "phase" && e["name"] == "compile" &&
			str(e["action"]) == "end" && str(e["status"]) == "success"
	}) == nil {
		t.Errorf("no successful compile phase-end event; events = %v", events)
	}
}

// assertCompileArtifacts pins the tree effect: the executable of the host's
// bun target, under the output path's compile directory.
func assertCompileArtifacts(t *testing.T, outputPath, entrypointBase string) {
	t.Helper()
	host, err := build.HostCompileTarget(goruntime.GOOS, goruntime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(outputPath, "compile", entrypointBase+build.TargetSuffix(host))
	if _, err := os.Stat(artifact); err != nil {
		t.Errorf("compiled artifact %s is missing: %v", artifact, err)
	}
}

func TestRunBuildCompile_Success(t *testing.T) {
	mockBunResolution(t)

	ctx, dir := makeTestCtx(t)
	// See TestRunBuild_CompileSuccess: seeding the superseded ctx.Project.Main
	// compiles but resolves to nothing, so this test used to return at
	// runBuildCompile's empty-entrypoint guard without emitting a single compile
	// event — indistinguishable from its own _NoEntrypoint twin.
	ctx.Project.Metadata = map[string]json.RawMessage{
		tsExtensionName: json.RawMessage(`{"main":"src/main.ts"}`),
	}
	projectPath := filepath.Join(dir, "project")
	os.MkdirAll(filepath.Join(projectPath, "src"), 0755)
	os.WriteFile(filepath.Join(projectPath, "src", "main.ts"), []byte("console.log('hi')"), 0644)

	mockAllExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		for i, a := range args {
			if a == "--outfile" && i+1 < len(args) {
				os.MkdirAll(filepath.Dir(args[i+1]), 0755)
				os.WriteFile(args[i+1], []byte("binary"), 0755)
			}
		}
		return &exec.Result{Success: true, ExitCode: 0}, nil
	})

	events := captureEvents(t, func() {
		status, _, err := runBuildCompile(ctx, jsonl.New(), nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if status != "OK" {
			t.Errorf("expected OK, got %q", status)
		}
	})

	assertCompiledExecutables(t, events, 1)
	assertCompileArtifacts(t, ctx.OutputPath, "main")
}

// A compile of the bundled serve entry copies the project's client files
// beside the executable, and the next one leaves none of the earlier copy.
func TestRunBuildCompile_StagesTheClientFilesBesideTheExecutable(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "compile", "a-compile-stages-the-client-files-beside-the-executable")
	mockBunResolution(t)
	ctx, dir := makeTestCtx(t)
	ctx.Params = pctx.Params{"compile-start-check": json.RawMessage(`false`)}
	ctx.Project.Metadata = map[string]json.RawMessage{
		tsExtensionName: json.RawMessage(`{"main":".gen/src/serve.bundled.ts"}`),
	}
	projectPath := filepath.Join(dir, "project")
	entry := filepath.Join(projectPath, ".gen", "src", "serve.bundled.ts")
	script := filepath.Join(projectPath, ".gen", "public", "react", "hydrate.js.gz")
	for path, content := range map[string]string{entry: "serve", script: "first"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mockAllExec(t, func(string, []string, ...exec.Option) (*exec.Result, error) {
		return &exec.Result{Success: true, ExitCode: 0, Stdout: "1.4.5"}, nil
	})
	staged := filepath.Join(ctx.OutputPath, "compile", ".gen", "public", "react")
	for _, name := range []string{"hydrate.js.gz", "hydrate.next.js.gz"} {
		if name != "hydrate.js.gz" {
			if err := os.Rename(script, filepath.Join(filepath.Dir(script), name)); err != nil {
				t.Fatal(err)
			}
		}
		if status, _, err := runBuildCompile(ctx, jsonl.New(), nil); err != nil || status != "OK" {
			t.Fatalf("runBuildCompile = %s, %v", status, err)
		}
		entries, err := os.ReadDir(staged)
		if err != nil || len(entries) != 1 || entries[0].Name() != name {
			t.Fatalf("%s holds %v, %v; want %s alone", staged, entries, err, name)
		}
	}
}

// TestRunBuildCompile_DockerChannelCompilesOneTarget is the TypeScript half of
// Channel scoping: `package --docker` compiles the image's bun target and
// nothing else.
//
// The package pipeline schedules this step only for the docker channel, and an
// image carries ONE executable — the three other targets were compiled and
// discarded on every packaged service. The assertion is on the `--target`
// arguments bun was actually invoked with, because that is the work being paid
// for, and on the resulting file name, because that is what the docker packager
// looks up by suffix.
func TestRunBuildCompile_DockerChannelCompilesOneTarget(t *testing.T) {
	mockBunResolution(t)

	ctx, dir := makeTestCtx(t)
	ctx.Project.Metadata = map[string]json.RawMessage{
		tsExtensionName: json.RawMessage(`{"main":"src/main.ts"}`),
	}
	ctx.Params = pctx.Params{
		"docker":   json.RawMessage(`true`),
		"platform": json.RawMessage(`"linux/arm64"`),
	}
	projectPath := filepath.Join(dir, "project")
	os.MkdirAll(filepath.Join(projectPath, "src"), 0755)
	os.WriteFile(filepath.Join(projectPath, "src", "main.ts"), []byte("console.log('hi')"), 0644)

	var compiledTargets []string
	mockAllExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		for i, a := range args {
			if a == "--target" && i+1 < len(args) {
				compiledTargets = append(compiledTargets, args[i+1])
			}
			if a == "--outfile" && i+1 < len(args) {
				os.MkdirAll(filepath.Dir(args[i+1]), 0755)
				os.WriteFile(args[i+1], []byte("binary"), 0755)
			}
		}
		return &exec.Result{Success: true, ExitCode: 0}, nil
	})

	events := captureEvents(t, func() {
		status, _, err := runBuildCompile(ctx, jsonl.New(), nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if status != "OK" {
			t.Errorf("expected OK, got %q", status)
		}
	})

	if want := []string{"bun-linux-arm64"}; !reflect.DeepEqual(compiledTargets, want) {
		t.Errorf("bun compiled %v, want %v: the image consumes one executable", compiledTargets, want)
	}
	assertCompiledExecutables(t, events, 1)
	artifact := filepath.Join(ctx.OutputPath, "compile", "main-linux-arm64")
	if _, err := os.Stat(artifact); err != nil {
		t.Errorf("compiled artifact %s is missing: %v", artifact, err)
	}
}

func TestRunBuildCompile_NoEntrypoint(t *testing.T) {
	mockBunResolution(t)
	mockAllExec(t, successExec)

	ctx, _ := makeTestCtx(t)

	events := captureEvents(t, func() {
		status, _, err := runBuildCompile(ctx, jsonl.New(), nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if status != "OK" {
			t.Errorf("expected OK (skip compile), got %q", status)
		}
	})

	// Assert the SKIP, not just the status: OK is what the success branch
	// returns too, so without this the case is indistinguishable from
	// TestRunBuildCompile_Success.
	if findEvent(events, func(e map[string]any) bool { return e["type"] == "phase" && e["name"] == "compile" }) != nil {
		t.Errorf("a project with no entrypoint emitted a compile phase; events = %v", events)
	}
}

// devDepsWorkspace is a root manifest with sorted devDependencies, the
// extension's three workspace devDependencies, and the member web whose
// putnami.json is config, "" for none.
func devDepsWorkspace(t *testing.T, config string) (*pctx.Context, string) {
	t.Helper()
	wsDir := t.TempDir()
	extDir := t.TempDir()
	writeProbeFile(t, filepath.Join(extDir, "putnami.extension.json"),
		`{"workspaceDevDependencies":{"typescript":"^6.0.2","@types/bun":"^1.4.0","@biomejs/biome":"2.5.15"}}`)
	original := "{\n  \"name\": \"shop\",\n  \"private\": true,\n  \"devDependencies\": {\n    \"eslint\": \"^9.0.0\",\n    \"zod\": \"^3.0.0\"\n  }\n}\n"
	writeProbeFile(t, filepath.Join(wsDir, "package.json"), original)
	writeProbeFile(t, filepath.Join(wsDir, "web", "package.json"), `{"name":"web","scripts":{"lint":"eslint ."}}`)
	if config != "" {
		writeProbeFile(t, filepath.Join(wsDir, "web", "putnami.json"), config)
	}
	ctx := &pctx.Context{
		WorkspaceRoot:     wsDir,
		Extension:         pctx.Extension{Root: extDir},
		WorkspaceProjects: []pctx.ProjectRef{{Name: "shop", Path: "."}, {Name: "web", Path: "web"}},
	}
	return ctx, original
}

// An imported member whose every task stays on the repository's tool needs
// no devDependency, so the root manifest, and with it the lockfile, stays
// byte-identical.
func TestEnsureWorkspaceDevDeps_AddsNothingNoMovedTaskNeeds(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install",
		"a-workspace-whose-tasks-need-no-package-keeps-its-manifest")
	ctx, original := devDepsWorkspace(t, `{"extensions":["@putnami/turbo"]}`)
	if err := ensureWorkspaceDevDeps(ctx, jsonl.New()); err != nil {
		t.Fatal(err)
	}
	if got := readTextFile(t, filepath.Join(ctx.WorkspaceRoot, "package.json")); got != original {
		t.Fatalf("package.json =\n%s\nwant it unchanged", got)
	}
}

// A member that moved its build to this extension and kept its test on the
// repository's tool, and lints with ESLint, needs the TypeScript compiler and
// Bun's types its type check reads, and no Biome.
func TestEnsureWorkspaceDevDeps_AddsOnlyWhatAMovedTaskNeeds(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install",
		"a-devdependency-is-added-for-a-moved-task-only")
	ctx, _ := devDepsWorkspace(t, `{"extensions":["@putnami/turbo","@putnami/typescript"],"disable":{"jobs":["@putnami/turbo:build","@putnami/typescript:test"]}}`)
	if err := ensureWorkspaceDevDeps(ctx, jsonl.New()); err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"name\": \"shop\",\n  \"private\": true,\n  \"devDependencies\": {\n    \"@types/bun\": \"^1.4.0\",\n    \"eslint\": \"^9.0.0\",\n    \"typescript\": \"^6.0.2\",\n    \"zod\": \"^3.0.0\"\n  }\n}\n"
	if got := readTextFile(t, filepath.Join(ctx.WorkspaceRoot, "package.json")); got != want {
		t.Fatalf("package.json =\n%s\nwant\n%s", got, want)
	}
}

// A member with no putnami.json runs every job of the extension, so it needs
// every devDependency, Biome excepted while it lints with ESLint.
func TestEnsureWorkspaceDevDeps_AMemberWithoutConfigNeedsItsJobsTools(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install",
		"a-devdependency-is-added-for-a-moved-task-only")
	ctx, _ := devDepsWorkspace(t, "")
	if err := ensureWorkspaceDevDeps(ctx, jsonl.New()); err != nil {
		t.Fatal(err)
	}
	var pkg struct {
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal([]byte(readTextFile(t, filepath.Join(ctx.WorkspaceRoot, "package.json"))), &pkg); err != nil {
		t.Fatal(err)
	}
	if _, ok := pkg.DevDependencies["@biomejs/biome"]; ok || pkg.DevDependencies["@types/bun"] == "" || pkg.DevDependencies["typescript"] == "" {
		t.Fatalf("devDependencies = %v, want @types/bun and typescript, no Biome", pkg.DevDependencies)
	}
}

// The validate job reads the API with the TypeScript parser, so a member that
// keeps its build and test elsewhere still needs the compiler, and no Bun
// types: its package builds with the build it does not run. The linter is
// the one the member's own putnami.json chooses, over what its lint script
// runs.
func TestEnsureWorkspaceDevDeps_ReadsTheMembersJobsAndLinter(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install",
		"a-devdependency-is-added-for-a-moved-task-only")
	ctx, _ := devDepsWorkspace(t, `{"disable":{"jobs":["build","test"]},"options":{"@putnami/typescript":{"lint":{"linter":"biome"}}}}`)
	if err := ensureWorkspaceDevDeps(ctx, jsonl.New()); err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"name\": \"shop\",\n  \"private\": true,\n  \"devDependencies\": {\n    \"@biomejs/biome\": \"2.5.15\",\n    \"eslint\": \"^9.0.0\",\n    \"typescript\": \"^6.0.2\",\n    \"zod\": \"^3.0.0\"\n  }\n}\n"
	if got := readTextFile(t, filepath.Join(ctx.WorkspaceRoot, "package.json")); got != want {
		t.Fatalf("package.json =\n%s\nwant\n%s", got, want)
	}
}
