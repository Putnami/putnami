package orchestration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// goWorkFiles is a go.work workspace: Go modules that require a framework
// version only a go.work replace provides, so module-mode tidy cannot resolve
// it, checked with fix off, a Go workload that nests a module of its own, and
// the @putnami/cloud extension, whose validate runs on every project. It holds
// no generated client nested in a module: a client nothing orders before the
// tidy check that keys it re-keys the check after a cold run (the ADR's B2), so
// a workspace that nests one does not hold to this test yet.
var goWorkFiles = map[string]string{
	".gitignore": ".putnami\n.gen\n",
	"putnami.workspace.json": `{"name": "counts", "extensions": ["/.ext/go", "/.ext/dev", "/.ext/cloud"],` +
		` "includes": ["libs", "app"], "options": {"@putnami/go": {"fix": false}}}` + "\n",
	"go.work": "go 1.26\n\nuse (\n\t./app\n\t./app/nested\n\t./libs/core\n)\n\n" +
		"replace example.com/framework => ./vendor/framework\n",
	"vendor/framework/go.mod":       "module example.com/framework\n\ngo 1.26\n",
	"vendor/framework/framework.go": "// Package framework stands for a framework module the workspace pins.\npackage framework\n\n// Name names the framework.\nconst Name = \"framework\"\n",
	"libs/core/putnami.json":        `{"name": "core", "extensions": ["@putnami/go"]}` + "\n",
	"libs/core/go.mod":              "module example.com/core\n\ngo 1.26\n\nrequire example.com/framework v0.0.1\n",
	"libs/core/core.go":             "// Package core reads the framework.\npackage core\n\nimport \"example.com/framework\"\n\n// Name names the framework core reads.\nfunc Name() string { return framework.Name }\n",
	"app/putnami.json":              `{"name": "app", "extensions": ["@putnami/go", "@putnami/cloud"]}` + "\n",
	"app/go.mod":                    "module example.com/app\n\ngo 1.26\n",
	"app/main.go":                   "// Package main serves.\npackage main\n\nfunc main() {}\n",
	"app/nested/putnami.json":       `{"name": "nested", "extensions": ["@putnami/go"]}` + "\n",
	"app/nested/go.mod":             "module example.com/app/nested\n\ngo 1.26\n",
	"app/nested/nested.go":          "// Package nested is a module nested in the workload.\npackage nested\n\n// Value is a value.\nconst Value = 1\n",
}

// TestAGoWorkWorkspaceWithoutNestedClientsRunTwiceExecutesNoTask runs the gate
// of goWorkFiles, then runs it again unchanged, and fails on any task the
// second run executes. The module proxy is an http proxy that answers 404 to
// every lookup, so the
// tidy check of core cannot resolve the framework version its go.mod
// requires: that skip follows from its inputs and is recorded, where it used
// to run again on every run.
func TestAGoWorkWorkspaceWithoutNestedClientsRunTwiceExecutesNoTask(t *testing.T) {
	repotest.Require(t)
	clitest.RequireShell(t)
	spectest.Proves(t, "cli/job-planning-execution", "failure-replay-cache",
		"a-go-work-workspace-without-nested-clients-run-twice-executes-no-task")
	tc := extensionCase{
		name:       "go-work-unchanged",
		extensions: []string{"@putnami/go", "@putnami/cloud"},
		links:      map[string]string{".ext/go": "go/extension", ".ext/dev": "tooling/dev", ".ext/cloud": "cloud/extension"},
		tools:      []string{"go"},
		toolchains: []string{"go"},
		files:      goWorkFiles,
		setup:      [][]string{{"projects", "sync"}},
		// lint is left out: its tools are provisioned only where a lint ran,
		// and a skipped case proves nothing. The tidy check and the Config
		// member run under build and validate.
		command: []string{"test,build,validate", "--all", "--max-parallel", "1"},
	}
	// The module proxy answers 404 to every lookup, as a proxy answers for a
	// placeholder version only a go.work replace provides.
	proxy := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(proxy.Close)
	t.Setenv("GOPROXY", proxy.URL)
	t.Setenv("GOFLAGS", "")
	root := prepareExtensionCase(t, t.TempDir(), tc)

	first := runGateRecords(t, root, everyWorker(tc.command))
	skipped := false
	for _, record := range first {
		if record.Task.Identity.Key == "/libs/core:build~@putnami/go~tidy-check" {
			skipped = record.Task.Status == protocolcli.TaskStatusSkipped
		}
	}
	if !skipped {
		var ended []string
		for _, record := range first {
			ended = append(ended, record.Task.Identity.Key+" "+record.Task.Status)
		}
		t.Fatalf("the tidy check of core did not skip on the first run; the case no longer holds a module tidy cannot resolve: %v", ended)
	}
	clitest.ForgetTaskHistory(t, root)

	var executed []string
	for _, record := range runGateRecords(t, root, tc.command) {
		if record.Task.Reuse == protocolcli.TaskReuseNone && record.Task.ExecutionID != "" {
			executed = append(executed, record.Task.Identity.Key)
		}
	}
	if len(executed) > 0 {
		t.Errorf("a run after a run of the unchanged workspace executed %v, want no task", executed)
	}

	// The Config member of a project validates what its build writes, so it
	// waits for the build steps that write it, whatever order a cold run takes.
	holdValidateAfterBuild(t, root)
}

// holdValidateAfterBuild holds that the Config member step of app depends on
// the build steps that write the files its key reads.
func holdValidateAfterBuild(t *testing.T, root string) {
	t.Helper()
	code, out := clitest.RunGateArgs(t, root, "validate", "--projects", "app", "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("putnami validate --dry-run exit %d:\n%s", code, out)
	}
	var plan struct {
		Plan struct {
			Tasks []struct {
				Identity struct {
					Key string `json:"key"`
				} `json:"identity"`
				DependsOn []string `json:"dependsOn"`
			} `json:"tasks"`
		} `json:"plan"`
	}
	// The output ends with the dry run's notice on stderr.
	start := strings.Index(out, "{")
	if start < 0 {
		t.Fatalf("the dry run printed no plan:\n%s", out)
	}
	if err := json.NewDecoder(strings.NewReader(out[start:])).Decode(&plan); err != nil {
		t.Fatalf("parse the dry run: %v\n%s", err, out)
	}
	for _, task := range plan.Plan.Tasks {
		if task.Identity.Key != "/app:validate~@putnami/cloud~cloud-config-member" {
			continue
		}
		// describe is planned only for a project it describes; generate always.
		if want := "/app:build~@putnami/go~generate"; !slices.Contains(task.DependsOn, want) {
			t.Errorf("the Config member of app depends on %v, want %s", task.DependsOn, want)
		}
		return
	}
	t.Errorf("validate planned no Config member for app")
}

// runGateRecords runs args in root and returns the task:end records it wrote.
func runGateRecords(t *testing.T, root string, args []string) []protocolcli.SessionStreamRecord {
	t.Helper()
	code, out := clitest.RunGateArgs(t, root, append(args, "--output=jsonl")...)
	if code != 0 {
		t.Fatalf("putnami %s exit %d:\n%s", strings.Join(args, " "), code, out)
	}
	var records []protocolcli.SessionStreamRecord
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		var record protocolcli.SessionStreamRecord
		if !strings.HasPrefix(line, "{") || json.Unmarshal([]byte(line), &record) != nil ||
			record.Record != protocolcli.RecordTaskEnd || record.Task == nil {
			continue
		}
		records = append(records, record)
	}
	if len(records) == 0 {
		t.Fatalf("putnami %s ended no task:\n%s", strings.Join(args, " "), out)
	}
	return records
}
