package build

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/go/extension/internal/toolchain"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"

	"go.putnami.dev/protocol/features/spectest"
)

const tidySkipRequirement = "a-tidy-check-records-a-skip-its-inputs-explain"

// resultErrorCode runs the tidy-check phase on the module in dir, under the
// GOPROXY given, and returns its status and the error code of the result
// event the emitter writes for it.
func resultErrorCode(t *testing.T, dir, goproxy string) (string, string) {
	t.Helper()
	status, code, _ := runTidyCheckPhase(t, dir, goproxy)
	return status, code
}

// runTidyCheckPhase is resultErrorCode, with the messages of the diagnostics
// the phase emitted.
func runTidyCheckPhase(t *testing.T, dir, goproxy string) (string, string, []string) {
	t.Helper()
	if _, err := toolchain.ResolveGo(); err != nil {
		t.Skipf("go toolchain unavailable: %v", err)
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "-modcacherw")
	useGoProxy(t, goproxy)
	t.Setenv("GONOSUMDB", "")
	t.Setenv("GOPRIVATE", "")
	t.Setenv("GONOPROXY", "")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOMODCACHE", t.TempDir())
	t.Setenv("NO_PROXY", "127.0.0.1")
	t.Setenv("no_proxy", "127.0.0.1")
	var status string
	events := captureEvents(t, func(emit *jsonl.Emitter) {
		var err error
		status, _, err = Run(&pctx.Context{
			WorkspaceRoot: filepath.Dir(dir),
			Project:       pctx.Project{Name: "app", FullPath: dir},
		}, emit, []string{"--phase", "tidy-check"})
		if err != nil {
			t.Errorf("Run tidy-check: %v", err)
		}
		emit.Result(status, nil)
	})
	var diagnostics []string
	for _, ev := range events {
		if ev["type"] == "diagnostic" {
			message, _ := ev["message"].(string)
			diagnostics = append(diagnostics, message)
		}
		if ev["type"] != "result" {
			continue
		}
		data, _ := ev["data"].(map[string]any)
		failure, _ := data["error"].(map[string]any)
		code, _ := failure["code"].(string)
		return status, code, diagnostics
	}
	t.Fatalf("no result event in %+v", events)
	return "", "", nil
}

// writeImportingModule writes, in a workspace of its own, a module that
// imports a package of example.com/dep v1.0.0, which no proxy of the test
// serves. With replaced, the workspace's go.work replaces example.com/dep
// with a directory, as a workspace pins a framework release.
func writeImportingModule(t *testing.T, replaced bool) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "app")
	for _, sub := range []string{"app", "dep"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeTidyFile(t, dir, "go.mod", "module example.com/app\n\ngo 1.24\n\nrequire example.com/dep v1.0.0\n")
	writeTidyFile(t, dir, "main.go", "package main\n\nimport _ \"example.com/dep\"\n\nfunc main() {}\n")
	if replaced {
		writeTidyFile(t, filepath.Join(root, "dep"), "go.mod", "module example.com/dep\n\ngo 1.24\n")
		writeTidyFile(t, filepath.Join(root, "dep"), "dep.go", "package dep\n")
		writeTidyFile(t, root, "go.work", "go 1.24\n\nuse ./app\n\nreplace example.com/dep => ./dep\n")
	}
	return dir
}

// forbiddenProxy is a module proxy that fails the test on any request: the
// tidy check reaches no proxy.
func forbiddenProxy(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the tidy check reached the module proxy: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestRunTidyCheck_AModuleGoWorkProvidesSkipsWithoutHostUnsupported(t *testing.T) {
	spectest.Proves(t, "go/unchanged-run-keys", tidySkipRequirement, "a-not-found-version-skips-without-host-unsupported")
	spectest.Proves(t, "go/go-environment", "tidy-check-runs-offline", "the-tidy-check-reaches-no-proxy")
	dir := writeImportingModule(t, true)
	status, code, diagnostics := runTidyCheckPhase(t, dir, forbiddenProxy(t))
	if status != "SKIP" || code != "" {
		t.Fatalf("status %q, error code %q, diagnostics %q; want a SKIP without host-unsupported: go.work, which the key holds, provides the module the offline check cannot look up", status, code, diagnostics)
	}
}

func TestRunTidyCheck_ATidyModulePassesWithoutAProxy(t *testing.T) {
	spectest.Proves(t, "go/go-environment", "tidy-check-runs-offline", "the-tidy-check-reaches-no-proxy")
	dir := filepath.Join(t.TempDir(), "app")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTidyFile(t, dir, "go.mod", "module example.com/app\n\ngo 1.24\n")
	writeTidyFile(t, dir, "main.go", "package main\n\nfunc main() {}\n")
	if status, code := resultErrorCode(t, dir, forbiddenProxy(t)); status != "OK" || code != "" {
		t.Fatalf("status %q, error code %q; want OK for a tidy module", status, code)
	}
}

func TestRunTidyCheck_AModuleTheCacheLacksFailsNamingInstall(t *testing.T) {
	spectest.Proves(t, "go/unchanged-run-keys", tidySkipRequirement, "any-other-lookup-failure-fails-naming-putnami-install")
	dir := writeImportingModule(t, false)
	status, _, diagnostics := runTidyCheckPhase(t, dir, forbiddenProxy(t))
	if status != "FAILED" {
		t.Fatalf("status %q; want FAILED for a module go.work does not provide and the module cache lacks", status)
	}
	joined := strings.Join(diagnostics, "\n")
	if !strings.Contains(joined, "example.com/dep") || !strings.Contains(joined, "putnami install") {
		t.Fatalf("diagnostics %q; want the module and putnami install named", diagnostics)
	}
}

func TestTidyFailureFromInputs(t *testing.T) {
	spectest.Proves(t, "go/unchanged-run-keys", tidySkipRequirement, "any-other-lookup-failure-fails-naming-putnami-install")
	absent := "go: downloading go.putnami.dev/app v0.0.1\n" +
		"go: example.com/workspace/workloads/api/clients/go imports\n" +
		"\tgo.putnami.dev/app: go.putnami.dev/app@v0.0.1: reading https://go.putnami.dev/go.putnami.dev/app/@v/v0.0.1.zip: 404 Not Found\n" +
		"go: example.com/workspace/libs/core/audit/internal imports\n" +
		"\tgithub.com/jackc/pgx/v5 tested by\n" +
		"\tgithub.com/jackc/pgx/v5.test imports\n" +
		"\tgithub.com/stretchr/testify/assert: go.putnami.dev/protocol/diagnostic@v0.1.1: reading https://go.putnami.dev/go.putnami.dev/protocol/diagnostic/@v/v0.1.1.mod: 410 Gone\n"
	provided := map[string]bool{"go.putnami.dev/app": true, "go.putnami.dev/protocol/diagnostic": true}
	for name, tc := range map[string]struct {
		output   string
		provided map[string]bool
		want     bool
	}{
		"absent versions of modules go.work provides":            {absent, provided, true},
		"an absent version of a module go.work does not provide": {absent, map[string]bool{"go.putnami.dev/app": true}, false},
		"no go.work":                                {absent, nil, false},
		"lookups GOPROXY=off refused":               {"go: x imports\n\tgo.putnami.dev/app: go.putnami.dev/app@v0.0.1: module lookup disabled by GOPROXY=off\n", provided, true},
		"a refused lookup go.work does not provide": {"go: x imports\n\texample.com/other: example.com/other@v0.0.1: module lookup disabled by GOPROXY=off\n", provided, false},
		"a forbidden lookup":                        {"go: x imports\n\tgo.putnami.dev/app: go.putnami.dev/app@v0.0.1: reading https://go.putnami.dev/go.putnami.dev/app/@v/v0.0.1.zip: 403 Forbidden\n", provided, false},
		"a server error":                            {"go: x imports\n\tgo.putnami.dev/app: go.putnami.dev/app@v0.0.1: reading https://go.putnami.dev/x: 502 Bad Gateway\n", provided, false},
		"a missing file:// proxy":                   {"go: x imports\n\tgo.putnami.dev/app: go.putnami.dev/app@v0.0.1: reading file:///proxy/go.putnami.dev/app/@v/v0.0.1.zip: open /proxy/x: no such file or directory\n", provided, false},
		"a refused connection":                      {"go: x imports\n\tgo.putnami.dev/app: go.putnami.dev/app@v0.0.1: Get \"http://127.0.0.1:1/x\": dial tcp 127.0.0.1:1: connect: connection refused\n", provided, false},
		"no failure statement":                      {"go: downloading example.com/dep v1.0.0\n", provided, false},
		"a version without the package":             {"go: x imports\n\texample.com/lib/sub: module example.com/lib@latest found (v0.2.0), but does not contain package example.com/lib/sub\n", map[string]bool{"example.com/lib": true}, false},
	} {
		if got := tidyFailureFromInputs(tc.output, tc.provided); got != tc.want {
			t.Errorf("%s: tidyFailureFromInputs = %t, want %t", name, got, tc.want)
		}
	}
}

func TestTidyFailureFromInputs_APackageOfAProvidedModule(t *testing.T) {
	spectest.Proves(t, "go/unchanged-run-keys", tidySkipRequirement, "a-refused-package-lookup-of-a-provided-module-skips")
	// GOPROXY=off names the package it could not resolve, not its module.
	refused := func(path string) string {
		return "go: example.com/consumer.test imports\n\t" + path + ": module lookup disabled by GOPROXY=off\n"
	}
	provided := map[string]bool{"go.putnami.dev/protocol/features": true, "go.putnami.dev/logger": true}
	for name, tc := range map[string]struct {
		output string
		want   bool
	}{
		"a package of a module go.work provides":         {refused("go.putnami.dev/protocol/features/spectest"), true},
		"a deeper package of a module go.work provides":  {refused("go.putnami.dev/logger/logtest/internal"), true},
		"two packages of modules go.work provides":       {refused("go.putnami.dev/protocol/features/spectest") + refused("go.putnami.dev/logger/logtest"), true},
		"a package of a module go.work does not provide": {refused("go.putnami.dev/database/testprovider"), false},
		"a sibling path that only shares a prefix":       {refused("go.putnami.dev/protocol/featuresx/spectest"), false},
		"one provided and one not":                       {refused("go.putnami.dev/logger/logtest") + refused("example.com/other/pkg"), false},
		"a versioned lookup of a nested module":          {"go: x imports\n\tgo.putnami.dev/protocol/features/spectest: go.putnami.dev/protocol/features/spectest@v0.0.1: module lookup disabled by GOPROXY=off\n", false},
	} {
		if got := tidyFailureFromInputs(tc.output, provided); got != tc.want {
			t.Errorf("%s: tidyFailureFromInputs = %t, want %t", name, got, tc.want)
		}
	}
}
