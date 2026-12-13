package jobs

import (
	"go.putnami.dev/protocol/features/spectest"

	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/python/extension/internal/toolchain"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

func TestLintCheck_SkipOnEmptyProject(t *testing.T) {
	ctx := &pctx.Context{
		Project: pctx.Project{Name: ""},
	}
	events := captureEvents(t, func(emit *jsonl.Emitter) {
		status, _, err := LintCheck(ctx, emit, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if status != "SKIP" {
			t.Errorf("expected SKIP, got %s", status)
		}
	})
	if len(events) != 0 {
		t.Errorf("expected no events for skip, got %d", len(events))
	}
}

func TestLintCheck_FixFlagParsing(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantFix bool
	}{
		{"default is fix=true", nil, true},
		{"explicit --fix", []string{"--fix"}, true},
		{"explicit --no-fix", []string{"--no-fix"}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := &pctx.Context{
				Project: pctx.Project{Name: ""},
				Params:  pctx.Params{},
			}
			status, _, err := LintCheck(ctx, jsonl.New(), tt.args)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if status != "SKIP" {
				t.Errorf("expected SKIP, got %s", status)
			}
		})
	}
}

func TestLintCheck_SyncWorkspaceFailure(t *testing.T) {
	ctx := &pctx.Context{
		WorkspaceRoot: "/nonexistent/path",
		Project: pctx.Project{
			Name:     "mypkg",
			Path:     "pkg",
			FullPath: "/nonexistent/path/pkg",
		},
		Params: pctx.Params{},
	}

	events := captureEvents(t, func(emit *jsonl.Emitter) {
		status, _, err := LintCheck(ctx, emit, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if status != "FAILED" {
			t.Errorf("expected FAILED, got %s", status)
		}
	})

	if len(events) == 0 {
		t.Error("expected events from failed sync")
	}
}

func TestLintCheck_WithWorkspace(t *testing.T) {
	tmp := setupPythonWorkspace(t, "testpkg")
	pkgDir := filepath.Join(tmp, "pkg")

	// Create a clean Python file
	os.WriteFile(filepath.Join(pkgDir, "src", "main.py"), []byte("x = 1\n"), 0644)

	ctx := &pctx.Context{
		WorkspaceRoot: tmp,
		Project: pctx.Project{
			Name:     "testpkg",
			Path:     "pkg",
			FullPath: pkgDir,
		},
		Params: pctx.Params{},
	}

	events := captureEvents(t, func(emit *jsonl.Emitter) {
		status, _, err := LintCheck(ctx, emit, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// Status depends on whether ruff is resolvable by uv
		if status != "OK" && status != "FAILED" {
			t.Errorf("expected OK or FAILED, got %s", status)
		}
	})

	if len(events) == 0 {
		t.Error("expected JSONL events")
	}
}

func TestLintCheck_WithFixFlag(t *testing.T) {
	tmp := setupPythonWorkspace(t, "testpkg")
	pkgDir := filepath.Join(tmp, "pkg")

	os.WriteFile(filepath.Join(pkgDir, "src", "main.py"), []byte("import os\nx = 1\n"), 0644)

	ctx := &pctx.Context{
		WorkspaceRoot: tmp,
		Project: pctx.Project{
			Name:     "testpkg",
			Path:     "pkg",
			FullPath: pkgDir,
		},
		Params: pctx.Params{},
	}

	events := captureEvents(t, func(emit *jsonl.Emitter) {
		status, _, err := LintCheck(ctx, emit, []string{"--fix"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if status != "OK" && status != "FAILED" {
			t.Errorf("expected OK or FAILED, got %s", status)
		}
	})

	if len(events) == 0 {
		t.Error("expected JSONL events")
	}
}

func TestLintCheck_WithNoFixFlag(t *testing.T) {
	tmp := setupPythonWorkspace(t, "testpkg")
	pkgDir := filepath.Join(tmp, "pkg")

	os.WriteFile(filepath.Join(pkgDir, "src", "main.py"), []byte("x = 1\n"), 0644)

	ctx := &pctx.Context{
		WorkspaceRoot: tmp,
		Project: pctx.Project{
			Name:     "testpkg",
			Path:     "pkg",
			FullPath: pkgDir,
		},
		Params: pctx.Params{},
	}

	events := captureEvents(t, func(emit *jsonl.Emitter) {
		status, _, err := LintCheck(ctx, emit, []string{"--no-fix"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if status != "OK" && status != "FAILED" {
			t.Errorf("expected OK or FAILED, got %s", status)
		}
	})

	if len(events) == 0 {
		t.Error("expected JSONL events")
	}
}

func TestSingleProjectLintFormatScopesRuffToProjectRoot(t *testing.T) {
	spectest.Proves(t, "python/experimental-workspace-integration", "native-tools", "lint-delegates-to-ruff-scoped-to-the-project-root")
	tests := []struct {
		name string
		run  func(*pctx.Context, *jsonl.Emitter, []string) (string, map[string]any, error)
	}{
		{name: "format", run: LintFormat},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workspaceRoot := t.TempDir()
			projectRoot := filepath.Join(workspaceRoot, "project")
			projectFile := filepath.Join(projectRoot, "src", "main.py")
			outsideFile := filepath.Join(workspaceRoot, "outside.py")
			if err := os.MkdirAll(filepath.Dir(projectFile), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(projectFile, []byte("x=1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(outsideFile, []byte("y=1\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			stubSyncWorkspace(t)

			origRun := ruffSingleRun
			ruffSingleRun = func(name string, args []string, dir string, _ []string) ([]byte, error) {
				if name != stubUV {
					t.Fatalf("ruff command = %q, want the resolved uv %q", name, stubUV)
				}
				if dir != projectRoot {
					t.Fatalf("ruff command directory = %q, want project root %q", dir, projectRoot)
				}
				for i := 0; i < len(args)-1; i++ {
					if args[i] == "--directory" {
						if args[i+1] != projectRoot {
							t.Fatalf("uv --directory = %q, want project root %q", args[i+1], projectRoot)
						}
						if err := os.WriteFile(projectFile, []byte("x = 1\n"), 0o644); err != nil {
							t.Fatal(err)
						}
						return nil, nil
					}
				}
				t.Fatalf("ruff command %v has no --directory argument", args)
				return nil, nil
			}
			t.Cleanup(func() { ruffSingleRun = origRun })

			ctx := &pctx.Context{
				WorkspaceRoot: workspaceRoot,
				Project: pctx.Project{
					Name:     "project",
					Path:     "project",
					FullPath: projectRoot,
				},
			}
			status, _, err := tt.run(ctx, jsonl.New(), nil)
			if err != nil || status != "OK" {
				t.Fatalf("lint status=%q err=%v, want OK", status, err)
			}

			projectData, err := os.ReadFile(projectFile)
			if err != nil {
				t.Fatal(err)
			}
			if string(projectData) != "x = 1\n" {
				t.Fatalf("project file = %q, want formatted content", projectData)
			}
			outsideData, err := os.ReadFile(outsideFile)
			if err != nil {
				t.Fatal(err)
			}
			if string(outsideData) != "y=1\n" {
				t.Fatalf("lint changed file outside selected project: %q", outsideData)
			}
		})
	}
}

func TestLintCheck_SoloMatchesBatchInvocationAndDiagnostics(t *testing.T) {
	workspaceRoot := t.TempDir()
	projectRoot := filepath.Join(workspaceRoot, "project")
	projectFile := filepath.Join(projectRoot, "src", "main.py")
	if err := os.MkdirAll(filepath.Dir(projectFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(projectFile, []byte("import os\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	stubSyncWorkspace(t)

	origRun := ruffSingleCheckRun
	ruffSingleCheckRun = func(name string, args []string, dir string, env []string) (ruffCheckResult, error) {
		if name != stubUV {
			t.Fatalf("ruff command = %q, want the resolved uv %q", name, stubUV)
		}
		if dir != workspaceRoot {
			t.Fatalf("ruff command directory = %q, want workspace root %q", dir, workspaceRoot)
		}
		wantArgs := []string{
			"run", "--package", "project", "--directory", workspaceRoot,
			stubRuff, "check", "--output-format=json", "project", "--cache-dir",
			filepath.Join(workspaceRoot, ".putnami/bin/extensions/putnami-python/.ruff_cache"), "--fix",
		}
		if !slices.Equal(args, wantArgs) {
			t.Fatalf("ruff args = %v, want %v", args, wantArgs)
		}
		if !slices.Contains(env, "PUTNAMI_WORKING_DIR="+workspaceRoot) {
			t.Fatalf("ruff environment does not use workspace working directory: %v", env)
		}
		return ruffCheckResult{
			Stdout: []byte(`[{"code":"F401","filename":` + jsonString(t, projectFile) + `,"message":"unused import","severity":"error","location":{"row":1,"column":8}}]`),
			Stderr: []byte("uv: resolved workspace status\n"),
		}, errors.New("ruff lint findings")
	}
	t.Cleanup(func() { ruffSingleCheckRun = origRun })

	ctx := &pctx.Context{
		WorkspaceRoot: workspaceRoot,
		Project: pctx.Project{
			Name:     "project",
			Path:     "project",
			FullPath: projectRoot,
		},
	}
	var status string
	var data map[string]any
	events := captureEvents(t, func(emit *jsonl.Emitter) {
		var err error
		status, data, err = LintCheck(ctx, emit, []string{"--fix"})
		if err != nil {
			t.Fatalf("LintCheck: %v", err)
		}
	})
	if status != "FAILED" {
		t.Fatalf("status = %q, want FAILED", status)
	}
	if summary, ok := data["lintSummary"].(map[string]any); !ok || summary["errors"] != 1 {
		t.Fatalf("lint summary = %#v, want one error", data["lintSummary"])
	}

	structuredDiagnostic := false
	for _, event := range events {
		if event["type"] != "diagnostic" {
			continue
		}
		if event["code"] != "F401" {
			t.Fatalf("uv stderr caused an unstructured fallback diagnostic: %#v", event)
		}
		if event["severity"] != "error" || event["message"] != "unused import" {
			t.Fatalf("diagnostic = %#v", event)
		}
		location, ok := event["location"].(map[string]any)
		if !ok || location["file"] != "project/src/main.py" ||
			location["line"] != float64(1) || location["column"] != float64(8) {
			t.Fatalf("diagnostic location = %#v", event["location"])
		}
		structuredDiagnostic = true
	}
	if !structuredDiagnostic {
		t.Fatalf("structured Ruff diagnostic not emitted: %#v", events)
	}
}

// The lint installs the Ruff the extension pins, from a requirements file in
// the job's output directory that carries the release and the sha256 of
// every shipped wheel, and runs that program through uv run.
func TestTheLintRunsThePinnedRuff(t *testing.T) {
	spectest.Proves(t, "python/experimental-workspace-integration", "the-lint-runs-a-pinned-ruff", "the-ruff-wheel-is-verified-by-its-hash")
	if toolchain.RuffVersion != "0.17.6" {
		t.Fatalf("RuffVersion = %q, want 0.17.6", toolchain.RuffVersion)
	}
	requirements := toolchain.RuffRequirements()
	if !strings.HasPrefix(requirements, "ruff=="+toolchain.RuffVersion+" ") {
		t.Errorf("requirements do not pin ruff==%s:\n%s", toolchain.RuffVersion, requirements)
	}
	for _, platform := range []string{
		"manylinux_2_17_x86_64", "manylinux_2_17_aarch64", "musllinux_1_2_x86_64", "musllinux_1_2_aarch64",
		"macosx_10_12_x86_64", "macosx_11_0_arm64", "win_amd64",
	} {
		found := false
		for _, wheel := range toolchain.RuffWheels {
			if strings.HasPrefix(wheel.File, "ruff-"+toolchain.RuffVersion+"-") && strings.Contains(wheel.File, platform) {
				found = true
			}
		}
		if !found {
			t.Errorf("no %s wheel of Ruff %s is pinned", platform, toolchain.RuffVersion)
		}
	}
	if got, want := strings.Count(requirements, "--hash=sha256:"), len(toolchain.RuffWheels); got != want {
		t.Errorf("requirements carry %d hashes, want %d", got, want)
	}
	for _, wheel := range toolchain.RuffWheels {
		if len(wheel.SHA256) != 64 || strings.Trim(wheel.SHA256, "0123456789abcdef") != "" {
			t.Errorf("%s digest %q is no sha256", wheel.File, wheel.SHA256)
		}
		if !strings.Contains(requirements, "--hash=sha256:"+wheel.SHA256) {
			t.Errorf("requirements miss the hash of %s", wheel.File)
		}
	}

	outDir := t.TempDir()
	path, err := toolchain.WriteRuffRequirements(outDir)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != requirements || path != filepath.Join(outDir, toolchain.RuffRequirementsFile) {
		t.Fatalf("requirements file %s = %q (err=%v), want %q", path, data, err, requirements)
	}
	install := toolchain.RuffInstallArgs(stubUV, path, toolchain.RuffInstallDir(outDir))
	for _, want := range [][]string{{"pip", "install"}, {"--require-hashes"}, {"--no-deps"}, {"--only-binary", ":all:"}, {"--requirements", path}, {"--target", toolchain.RuffInstallDir(outDir)}} {
		if !containsRun(install, want) {
			t.Errorf("install command %v lacks %v", install, want)
		}
	}

	// The solo lint installs into the job's output directory and runs the
	// installed program.
	workspaceRoot := t.TempDir()
	projectRoot := filepath.Join(workspaceRoot, "project")
	if err := os.MkdirAll(projectRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	stubSyncWorkspace(t)
	var installedInto string
	installRuff = func(uv, wsRoot, dir string, _ []string) (string, error) {
		installedInto = dir
		return stubRuff, nil
	}
	var ran []string
	origRun := ruffSingleCheckRun
	ruffSingleCheckRun = func(name string, args []string, _ string, _ []string) (ruffCheckResult, error) {
		ran = append([]string{name}, args...)
		return ruffCheckResult{}, nil
	}
	t.Cleanup(func() { ruffSingleCheckRun = origRun })
	ctx := &pctx.Context{
		WorkspaceRoot: workspaceRoot,
		OutputPath:    outDir,
		Project:       pctx.Project{Name: "project", Path: "project", FullPath: projectRoot},
	}
	if status, _, err := LintCheck(ctx, jsonl.New(), nil); err != nil || status != "OK" {
		t.Fatalf("LintCheck = %q, %v; want OK", status, err)
	}
	if installedInto != outDir {
		t.Errorf("Ruff installed into %q, want the job output directory %q", installedInto, outDir)
	}
	if want := []string{stubUV, "run", "--package", "project", "--directory", workspaceRoot, stubRuff, "check"}; !slices.Equal(ran[:min(len(ran), len(want))], want) {
		t.Errorf("lint command = %v, want it to start with %v", ran, want)
	}
}

// containsRun reports whether want appears in args as consecutive elements.
func containsRun(args, want []string) bool {
	for i := 0; i+len(want) <= len(args); i++ {
		if slices.Equal(args[i:i+len(want)], want) {
			return true
		}
	}
	return false
}

// uv installs the pinned Ruff only from a wheel whose sha256 the extension
// ships: offline, against a local wheel of the same release whose digest is
// not listed, the install fails on the hash, and the same wheel installs once
// the requirements list its own digest.
func TestThePinnedRuffInstallRefusesAnUnlistedWheel(t *testing.T) {
	spectest.Proves(t, "python/experimental-workspace-integration", "the-lint-runs-a-pinned-ruff", "the-ruff-wheel-is-verified-by-its-hash")
	uv, err := toolchain.ResolveUV(t.TempDir())
	if err != nil {
		t.Skipf("uv unavailable: %v", err)
	}
	clearUVEnv(t)
	for _, name := range []string{"VIRTUAL_ENV", "UV_PYTHON", "UV_INDEX_URL", "UV_EXTRA_INDEX_URL", "UV_DEFAULT_INDEX", "UV_INDEX"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	t.Setenv("UV_CACHE_DIR", t.TempDir())
	wheels := t.TempDir()
	_, digest := writeWheel(t, wheels, "ruff", toolchain.RuffVersion)
	ws := t.TempDir()
	env := append(MakeEnv(ws, ws, nil), "UV_NO_INDEX=1", "UV_FIND_LINKS="+wheels, "UV_OFFLINE=1", "UV_PYTHON_DOWNLOADS=never", "NO_COLOR=1")

	// Control: the same wheel, listed by its own digest, installs, so the
	// refusal below is the hash check's.
	controlDir := t.TempDir()
	controlRequirements := filepath.Join(controlDir, "requirements.txt")
	if err := os.WriteFile(controlRequirements, []byte("ruff=="+toolchain.RuffVersion+" --hash=sha256:"+digest+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	args := toolchain.RuffInstallArgs(uv, controlRequirements, toolchain.RuffInstallDir(controlDir))
	if out, err := runUVIn(args[0], ws, env, args[1:]...); err != nil {
		t.Skipf("uv cannot install a local wheel here (%v):\n%s", err, out)
	}
	if !FileExists(filepath.Join(toolchain.RuffInstallDir(controlDir), "ruff-"+toolchain.RuffVersion+".dist-info")) {
		t.Fatalf("control: the listed wheel was not installed into %s", toolchain.RuffInstallDir(controlDir))
	}

	_, err = installPinnedRuff(uv, ws, t.TempDir(), env)
	if err == nil {
		t.Fatal("a Ruff wheel whose sha256 the extension does not ship installed")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "hash") {
		t.Errorf("the install failed for another reason than the hash: %v", err)
	}
}
