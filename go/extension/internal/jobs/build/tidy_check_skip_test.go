package build

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	if _, err := toolchain.ResolveGo(); err != nil {
		t.Skipf("go toolchain unavailable: %v", err)
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "-modcacherw")
	t.Setenv("GOPROXY", goproxy)
	t.Setenv("GOSUMDB", "off")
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
	for _, ev := range events {
		if ev["type"] != "result" {
			continue
		}
		data, _ := ev["data"].(map[string]any)
		failure, _ := data["error"].(map[string]any)
		code, _ := failure["code"].(string)
		return status, code
	}
	t.Fatalf("no result event in %+v", events)
	return "", ""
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

// absentProxy is a module proxy that answers 404 to every request.
func absentProxy(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	return server.URL
}

func TestRunTidyCheck_AnAbsentVersionGoWorkProvidesSkipsWithoutHostUnsupported(t *testing.T) {
	spectest.Proves(t, "go/unchanged-run-keys", tidySkipRequirement, "a-not-found-version-skips-without-host-unsupported")
	dir := writeImportingModule(t, true)
	status, code := resultErrorCode(t, dir, absentProxy(t))
	if status != "SKIP" || code != "" {
		t.Fatalf("status %q, error code %q; want a SKIP without host-unsupported: go.work, which the key holds, provides the module the proxy answers absent", status, code)
	}
}

func TestRunTidyCheck_AFailureTheKeyDoesNotExplainSkipsHostUnsupported(t *testing.T) {
	spectest.Proves(t, "go/unchanged-run-keys", tidySkipRequirement, "a-transient-failure-skips-host-unsupported")
	for name, tc := range map[string]struct {
		replaced bool
		proxy    func(t *testing.T) string
	}{
		// A proxy nothing listens on refuses the connection.
		"a refused connection": {true, func(*testing.T) string { return "http://127.0.0.1:1" }},
		// A file:// proxy that is not there answers no version at all.
		"a missing file:// proxy": {true, func(t *testing.T) string { return "file://" + filepath.ToSlash(filepath.Join(t.TempDir(), "absent")) }},
		// A later publication or another host's module cache may resolve a
		// version of a module go.work does not provide.
		"an absent version go.work does not provide": {false, absentProxy},
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeImportingModule(t, tc.replaced)
			status, code := resultErrorCode(t, dir, tc.proxy(t))
			if status != "SKIP" || code != "host-unsupported" {
				t.Fatalf("status %q, error code %q; want a SKIP marked host-unsupported, which is never recorded", status, code)
			}
		})
	}
}

func TestTidyFailureFromInputs(t *testing.T) {
	spectest.Proves(t, "go/unchanged-run-keys", tidySkipRequirement, "any-other-lookup-failure-is-host-unsupported")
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
		"no go.work":                    {absent, nil, false},
		"a forbidden lookup":            {"go: x imports\n\tgo.putnami.dev/app: go.putnami.dev/app@v0.0.1: reading https://go.putnami.dev/go.putnami.dev/app/@v/v0.0.1.zip: 403 Forbidden\n", provided, false},
		"a server error":                {"go: x imports\n\tgo.putnami.dev/app: go.putnami.dev/app@v0.0.1: reading https://go.putnami.dev/x: 502 Bad Gateway\n", provided, false},
		"a missing file:// proxy":       {"go: x imports\n\tgo.putnami.dev/app: go.putnami.dev/app@v0.0.1: reading file:///proxy/go.putnami.dev/app/@v/v0.0.1.zip: open /proxy/x: no such file or directory\n", provided, false},
		"a refused connection":          {"go: x imports\n\tgo.putnami.dev/app: go.putnami.dev/app@v0.0.1: Get \"http://127.0.0.1:1/x\": dial tcp 127.0.0.1:1: connect: connection refused\n", provided, false},
		"no failure statement":          {"go: downloading example.com/dep v1.0.0\n", provided, false},
		"a version without the package": {"go: x imports\n\texample.com/lib/sub: module example.com/lib@latest found (v0.2.0), but does not contain package example.com/lib/sub\n", map[string]bool{"example.com/lib": true}, false},
	} {
		if got := tidyFailureFromInputs(tc.output, tc.provided); got != tc.want {
			t.Errorf("%s: tidyFailureFromInputs = %t, want %t", name, got, tc.want)
		}
	}
}
