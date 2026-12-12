package orchestration

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
// it, checked with fix off, a Go workload that nests a module of its own and a
// generated client, and the @putnami/cloud extension, whose validate runs on
// every project. The client is a project nested in the workload's module whose
// client generation writes client.gen.go from the workload's committed
// contract, with no edge to the workload's tasks: the ADR's B2, where a
// workload task keyed before the generation re-keyed after a cold run. It
// compiles against stand-ins of the client runtime modules, which the go.work
// replaces as it replaces the framework.
var goWorkFiles = map[string]string{
	".gitignore": ".putnami\n.gen\napp/clients/go/client.gen.go\n",
	"putnami.workspace.json": `{"name": "counts", "extensions": ["/.ext/go", "/.ext/dev", "/.ext/cloud", "/.ext/clientgen"],` +
		` "includes": ["libs", "app"], "options": {"@putnami/go": {"fix": false}}}` + "\n",
	"go.work": "go 1.26\n\nuse (\n\t./app\n\t./app/clients/go\n\t./app/nested\n\t./libs/core\n)\n\n" +
		"replace example.com/framework => ./vendor/framework\n\n" +
		"replace go.putnami.dev/app => ./vendor/runtime/app\n\n" +
		"replace go.putnami.dev/client => ./vendor/runtime/client\n\n" +
		"replace go.putnami.dev/inject => ./vendor/runtime/inject\n",
	"vendor/framework/go.mod":         "module example.com/framework\n\ngo 1.26\n",
	"vendor/framework/framework.go":   "// Package framework stands for a framework module the workspace pins.\npackage framework\n\n// Name names the framework.\nconst Name = \"framework\"\n",
	"vendor/runtime/app/go.mod":       "module go.putnami.dev/app\n\ngo 1.26\n",
	"vendor/runtime/app/app.go":       runtimeApp,
	"vendor/runtime/client/go.mod":    "module go.putnami.dev/client\n\ngo 1.26\n",
	"vendor/runtime/client/client.go": runtimeClient,
	"vendor/runtime/inject/go.mod":    "module go.putnami.dev/inject\n\ngo 1.26\n",
	"vendor/runtime/inject/inject.go": runtimeInject,
	"libs/core/putnami.json":          `{"name": "core", "extensions": ["@putnami/go"]}` + "\n",
	"libs/core/go.mod":                "module example.com/core\n\ngo 1.26\n\nrequire example.com/framework v0.0.1\n",
	"libs/core/core.go":               "// Package core reads the framework.\npackage core\n\nimport \"example.com/framework\"\n\n// Name names the framework core reads.\nfunc Name() string { return framework.Name }\n",
	"app/putnami.json":                `{"name": "app", "extensions": ["@putnami/go", "@putnami/cloud"]}` + "\n",
	"app/go.mod":                      "module example.com/app\n\ngo 1.26\n",
	"app/main.go":                     "// Package main serves.\npackage main\n\nfunc main() {}\n",
	"app/schema/openapi.json":         appContract,
	"app/nested/putnami.json":         `{"name": "nested", "extensions": ["@putnami/go"]}` + "\n",
	"app/nested/go.mod":               "module example.com/app/nested\n\ngo 1.26\n",
	"app/nested/nested.go":            "// Package nested is a module nested in the workload.\npackage nested\n\n// Value is a value.\nconst Value = 1\n",
	"app/clients/go/putnami.json": `{"name": "app-client", "type": "library", "extensions": ["@putnami/go", "@putnami/clientgen"],` +
		` "generatedFrom": {"service": "app", "language": "go"}}` + "\n",
	"app/clients/go/go.mod": "module example.com/app/clients/go\n\ngo 1.26\n\nrequire (\n" +
		"\tgo.putnami.dev/app v0.0.1\n\tgo.putnami.dev/client v0.0.1\n\tgo.putnami.dev/inject v0.0.1\n)\n",
	"app/clients/go/doc.go": "// Package client is the generated client of app.\npackage client\n",
}

// appContract is the committed contract of app: one first-party operation,
// so its client generation writes a Go file.
const appContract = `{"openapi":"3.0.3","info":{"title":"App","version":"1.0.0"},` +
	`"x-putnami-client":{"protocolVersion":1,"service":{"id":"app","audience":"urn:app"},"credentials":{}},"paths":{` +
	`"/ping":{"get":{"operationId":"ping","responses":{"204":{"description":"No Content"}},` +
	`"x-putnami-client":{"stream":"unary","transports":[{"protocol":"rest-json","path":"/ping","encoding":"json"}],` +
	`"security":{"alternatives":[{"allOf":[]}]},"errors":[],"idempotency":{"kind":"safe"}}}}}}` + "\n"

// runtimeApp, runtimeClient and runtimeInject stand for the client runtime
// modules: the declarations a generated client of appContract references, and
// no behavior.
const (
	runtimeApp = "// Package app stands for the application runtime.\npackage app\n\n" +
		"// Module is an application module.\ntype Module struct{}\n\n" +
		"// Provide adds providers to the module.\nfunc (m *Module) Provide(...any) *Module { return m }\n"
	runtimeClient = "// Package client stands for the client runtime.\npackage client\n\n" +
		"import (\n\t\"context\"\n\t\"net/http\"\n\t\"net/url\"\n)\n\n" +
		"// Client is a transport.\ntype Client struct{}\n\n" +
		"// Close releases the transport.\nfunc (*Client) Close() error { return nil }\n\n" +
		"// ServiceDescriptor describes a service.\ntype ServiceDescriptor struct{}\n\n" +
		"// Operation describes an operation.\ntype Operation struct{}\n\n" +
		"// ServiceBinding binds a service.\ntype ServiceBinding struct{}\n\n" +
		"// ServiceBindings are the bindings of every service.\ntype ServiceBindings struct{}\n\n" +
		"// Request is a request.\ntype Request struct {\n\tMethod      string\n\tPath        string\n" +
		"\tQueryValues url.Values\n\tHeaders     http.Header\n\tBody        []byte\n}\n\n" +
		"// OperationCall is a call of an operation.\ntype OperationCall struct {\n\tRequest    *Request\n" +
		"\tPathParams map[string]string\n}\n\n" +
		"// MustOperation describes an operation.\nfunc MustOperation(string, ...string) *Operation { return &Operation{} }\n\n" +
		"// MustServiceDescriptorWithOperations describes a service.\n" +
		"func MustServiceDescriptorWithOperations(string, string, ...*Operation) *ServiceDescriptor {\n" +
		"\treturn &ServiceDescriptor{}\n}\n\n" +
		"// RequireRuntimeCapabilities names the capabilities a client needs.\n" +
		"func RequireRuntimeCapabilities(...string) bool { return true }\n\n" +
		"// WithGeneratedServiceDescriptor returns the transport.\n" +
		"func WithGeneratedServiceDescriptor(c *Client, _ *ServiceDescriptor) *Client { return c }\n\n" +
		"// NewServiceClientBinding binds a transport.\n" +
		"func NewServiceClientBinding(ServiceBinding, *ServiceDescriptor) (*Client, error) { return &Client{}, nil }\n\n" +
		"// BindServiceClient binds a transport.\n" +
		"func BindServiceClient(ServiceBinding, *ServiceDescriptor) (*Client, error) { return &Client{}, nil }\n\n" +
		"// NewServiceClient resolves a transport.\n" +
		"func NewServiceClient(*ServiceBindings, *ServiceDescriptor) (*Client, error) { return &Client{}, nil }\n\n" +
		"// CallOperationVoid calls an operation that answers no body.\n" +
		"func CallOperationVoid(context.Context, *Client, *OperationCall, *Operation) error { return nil }\n\n" +
		"// CallOperation calls an operation.\n" +
		"func CallOperation[T any](context.Context, *Client, *OperationCall, *Operation) (T, error) {\n" +
		"\tvar zero T\n\treturn zero, nil\n}\n"
	runtimeInject = "// Package inject stands for the dependency injection runtime.\npackage inject\n\n" +
		"// Token names a dependency.\ntype Token struct{}\n\n" +
		"// TokenOf names the dependency of type T.\nfunc TokenOf[T any]() Token { return Token{} }\n\n" +
		"// Resolver resolves dependencies.\ntype Resolver interface{}\n\n" +
		"// Provider provides a dependency.\ntype Provider struct{}\n\n" +
		"// Option configures a provider.\ntype Option struct{}\n\n" +
		"// WithDeps names the dependencies of a provider.\nfunc WithDeps(...Token) Option { return Option{} }\n\n" +
		"// Provide provides a dependency.\nfunc Provide(Token, func(Resolver) (any, error), ...Option) Provider { return Provider{} }\n\n" +
		"// ResolveAs resolves a dependency as T.\nfunc ResolveAs[T any](Resolver, Token) (T, error) {\n\tvar zero T\n\treturn zero, nil\n}\n"
)

// TestAGoWorkWorkspaceWithANestedClientRunTwiceExecutesNoTask runs the gate of
// goWorkFiles cold, then runs it again unchanged, and fails on any task the
// second run executes. The module proxy is an http proxy that answers 404 to
// every lookup, so the tidy check of core cannot resolve the framework version
// its go.mod requires: that skip follows from its inputs and is recorded,
// where it used to run again on every run. The cold run starts with app
// alone, so the tasks of the workload that read its Go sources key before the
// nested client is generated: the order in which B2 re-keyed them once the
// client was written.
func TestAGoWorkWorkspaceWithANestedClientRunTwiceExecutesNoTask(t *testing.T) {
	repotest.Require(t)
	clitest.RequireShell(t)
	spectest.Proves(t, "cli/job-planning-execution", "failure-replay-cache",
		"a-go-work-workspace-with-a-nested-client-run-twice-executes-no-task")
	tc := extensionCase{
		name:       "go-work-unchanged",
		extensions: []string{"@putnami/go", "@putnami/cloud", "@putnami/clientgen"},
		links: map[string]string{
			".ext/go": "go/extension", ".ext/dev": "tooling/dev", ".ext/cloud": "cloud/extension",
			".ext/clientgen": "tooling/clientgen-extension",
		},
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

	holdWorkloadKeyedBeforeTheNestedClient(t, root)
	first := runGateRecords(t, root, everyWorker(tc.command))
	var ended []string
	skipped := false
	for _, record := range first {
		ended = append(ended, record.Task.Identity.Key+" "+record.Task.Status)
		if record.Task.Identity.Key == "/libs/core:build~@putnami/go~tidy-check" {
			skipped = record.Task.Status == protocolcli.TaskStatusSkipped
		}
	}
	if !skipped {
		t.Fatalf("the tidy check of core did not skip on the first run; the case no longer holds a module tidy cannot resolve: %v", ended)
	}
	holdNestedClientWriteKeepsTheWorkloadKeys(t, root, first, ended)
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

// workloadSourceReaders are tasks of app whose keys read its Go sources: the
// tasks B2 re-keyed once the client nested in app was generated.
var workloadSourceReaders = []string{
	"/app:build~@putnami/go~generate",
	"/app:build~@putnami/go~compile",
	"/app:build~@putnami/go~tidy-check",
}

// holdWorkloadKeyedBeforeTheNestedClient runs the gate of app alone, which
// plans no task of the client nested in it, and holds that it executed every
// workload source reader while the client was not generated yet.
func holdWorkloadKeyedBeforeTheNestedClient(t *testing.T, root string) {
	t.Helper()
	client := filepath.Join(root, "app", "clients", "go", "client.gen.go")
	executed := map[string]bool{}
	for _, record := range runGateRecords(t, root, []string{"test,build,validate", "--projects", "app", "--max-parallel", "1"}) {
		key := record.Task.Identity.Key
		if strings.HasPrefix(key, "/app/clients/go:") {
			t.Fatalf("a run of app alone planned %s of the client nested in it", key)
		}
		if record.Task.Reuse == protocolcli.TaskReuseNone && record.Task.ExecutionID != "" {
			executed[key] = true
		}
	}
	for _, reader := range workloadSourceReaders {
		if !executed[reader] {
			t.Fatalf("a cold run of app alone did not execute %s; executed %v", reader, slices.Sorted(maps.Keys(executed)))
		}
	}
	if _, err := os.Stat(client); !os.IsNotExist(err) {
		t.Fatalf("a run of app alone left the nested client generated (%v); its readers no longer key before it", err)
	}
}

// holdNestedClientWriteKeepsTheWorkloadKeys holds that the cold run of the
// whole workspace generated the nested client into the workload's module and
// served every workload source reader the run of app alone keyed: a write into
// the nested project moves no key of the enclosing workload. ended is every
// task the run ended, for the failure message.
func holdNestedClientWriteKeepsTheWorkloadKeys(t *testing.T, root string, first []protocolcli.SessionStreamRecord, ended []string) {
	t.Helper()
	generated := false
	var rekeyed []string
	for _, record := range first {
		key := record.Task.Identity.Key
		executed := record.Task.Reuse == protocolcli.TaskReuseNone && record.Task.ExecutionID != ""
		if key == "/app/clients/go:client-generate~go" {
			generated = executed && record.Task.Status == protocolcli.TaskStatusSuccess
		}
		if executed && slices.Contains(workloadSourceReaders, key) {
			rekeyed = append(rekeyed, key)
		}
	}
	if !generated {
		t.Fatalf("the cold run did not execute the nested client's generation: %v", ended)
	}
	if info, err := os.Stat(filepath.Join(root, "app", "clients", "go", "client.gen.go")); err != nil || info.Size() == 0 {
		t.Fatalf("the nested client's generation wrote no client.gen.go (%v); the case no longer writes Go files into the workload's module", err)
	}
	if len(rekeyed) > 0 {
		t.Errorf("after the nested client's generation, the cold run executed %v again, want each served from the run of app alone", rekeyed)
	}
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
