package hooks

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/sdk/extension/exec"
)

// writeRunnerProject writes a project that depends on @putnami/application
// and a second extension, both declaring a preBuild hook, and returns the path
// of the generate runner when withRunner ships it.
func writeRunnerProject(t *testing.T, dir string, withRunner bool) string {
	t.Helper()
	manifest := `{"hooks":{"preBuild":{"kind":"command","command":"bun","args":["run","{extensionRoot}/bin/generate"]}}}`
	for _, dep := range []string{"@putnami/application", "@putnami/web"} {
		root := filepath.Join(dir, "node_modules", filepath.FromSlash(dep))
		if err := os.MkdirAll(filepath.Join(root, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "putnami.extension.json"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pkg := `{"name":"app","dependencies":{"@putnami/application":"1.0.0","@putnami/web":"1.0.0"}}`
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkg), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := filepath.Join(dir, "node_modules", "@putnami", "application", "bin", "putnami-generate.ts")
	if withRunner {
		if err := os.WriteFile(runner, []byte("// runner\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return runner
}

func TestRunHooksPreBuild_RunsTheHooksThroughTheRunner(t *testing.T) {
	dir := t.TempDir()
	runner := writeRunnerProject(t, dir, true)

	var calls [][]string
	withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		calls = append(calls, append([]string{name}, args...))
		return &exec.Result{Success: true, Stdout: strings.Join([]string{
			`{"v":1,"type":"log","level":"info","message":"from web"}`,
			`{"v":1,"type":"summary","level":"info","message":"generate completed","data":{"exports":{"loader":"/p/loader.ts"},"assets":{"public/a.js":"/p/a.js"},"hookCount":2,"statuses":["","fresh"],"unavailable":["hook @putnami/web reported its routes unavailable: no entry"]}}`,
		}, "\n") + "\n"}, nil
	})

	var logs []string
	result, err := RunHooks(dir, dir, "app", HookPreBuild, "serve", "/bin/bun", true, nil, func(level, message string) {
		logs = append(logs, level+":"+message)
	})
	if err != nil {
		t.Fatalf("RunHooks: %v", err)
	}

	want := []string{"/bin/bun", "run", runner, "--hooks-only", "--jsonl", "--project", dir, "--mode", "serve", "--debug"}
	if len(calls) != 1 || !slices.Equal(calls[0], want) {
		t.Fatalf("exec calls = %q, want one call %q", calls, want)
	}
	if result.Exports["loader"] != "/p/loader.ts" || result.Assets["public/a.js"] != "/p/a.js" {
		t.Errorf("result = %+v, want the runner's exports and assets", result)
	}
	if result.HookCount != 2 || !slices.Equal(result.Statuses, []string{"", "fresh"}) {
		t.Errorf("hook count %d, statuses %q, want 2 and the runner's statuses", result.HookCount, result.Statuses)
	}
	if len(result.Unavailable) != 1 || !strings.Contains(result.Unavailable[0], "no entry") {
		t.Errorf("unavailable = %q, want the runner's cause", result.Unavailable)
	}
	if !slices.Equal(logs, []string{"info:from web"}) {
		t.Errorf("logs = %q, want the hook's log forwarded", logs)
	}
}

func TestRunHooksPreBuild_ReportsTheFailedHookTheRunnerNames(t *testing.T) {
	dir := t.TempDir()
	writeRunnerProject(t, dir, true)
	withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		return &exec.Result{Success: false, ExitCode: 1, Stdout: `{"v":1,"type":"error","level":"error","message":"hook @putnami/web: hook exited with code 1: boom"}` + "\n"}, nil
	})

	_, err := RunHooks(dir, dir, "app", HookPreBuild, "build", "bun", false, nil, nil)
	if err == nil || err.Error() != "hook @putnami/web: hook exited with code 1: boom" {
		t.Fatalf("err = %v, want the runner's hook error as RunHooks words it", err)
	}
}

func TestRunHooksPreBuild_RunnerWithoutSummaryFails(t *testing.T) {
	dir := t.TempDir()
	writeRunnerProject(t, dir, true)
	withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		return &exec.Result{Success: true, Stdout: `{"v":1,"type":"summary","data":{"exports":{}}}` + "\n"}, nil
	})

	_, err := RunHooks(dir, dir, "app", HookPreBuild, "build", "bun", false, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "no hookCount") {
		t.Fatalf("err = %v, want a summary without hookCount refused", err)
	}

	withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		return &exec.Result{Success: false, ExitCode: 2, Stderr: "usage"}, nil
	})
	_, err = RunHooks(dir, dir, "app", HookPreBuild, "build", "bun", false, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "exited with code 2: usage") {
		t.Fatalf("err = %v, want the runner's exit code and stderr", err)
	}
}

func TestRunHooksPreBuild_AFrameworkWithoutTheRunnerRunsEachHook(t *testing.T) {
	dir := t.TempDir()
	writeRunnerProject(t, dir, false)

	var calls int
	withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		calls++
		if slices.Contains(args, "--hooks-only") {
			t.Fatalf("ran the runner, which the framework does not ship: %q", args)
		}
		return &exec.Result{Success: true, Stdout: `{"type":"summary","data":{"httpRoutes":{"v":1,"state":"complete"}}}` + "\n"}, nil
	})

	result, err := RunHooks(dir, dir, "app", HookPreBuild, "build", "bun", false, nil, nil)
	if err != nil {
		t.Fatalf("RunHooks: %v", err)
	}
	if calls != 2 || result.HookCount != 2 {
		t.Fatalf("calls %d, hook count %d, want each of the 2 hooks run", calls, result.HookCount)
	}
}

func TestLocateRunner_FindsTheFrameworkUnderAHookPackage(t *testing.T) {
	dir := t.TempDir()
	web := filepath.Join(dir, "web")
	runner := filepath.Join(web, "node_modules", "@putnami", "application", "bin", "putnami-generate.ts")
	if err := os.MkdirAll(filepath.Dir(runner), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runner, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	got := locateRunner(dir, filepath.Join(dir, "app"), []discoveredHook{{name: "@putnami/web", extensionRoot: web}})
	if got != runner {
		t.Fatalf("locateRunner = %q, want %q", got, runner)
	}
	if got := locateRunner(dir, filepath.Join(dir, "app"), nil); got != "" {
		t.Fatalf("locateRunner without hooks = %q, want none", got)
	}
}

func TestRunnerTimeout_SumsTheHookTimeouts(t *testing.T) {
	got := runnerTimeout([]discoveredHook{
		{hook: &hookDefinition{TimeoutMs: 1000}},
		{hook: &hookDefinition{}},
	})
	if want := runnerSlack + time.Second + defaultHookTimeout; got != want {
		t.Fatalf("runnerTimeout = %v, want %v", got, want)
	}
}
