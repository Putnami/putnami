package compose

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	pdb "go.putnami.dev/protocol/database"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/porttest"
	"go.putnami.dev/tooling/dev/internal/proxy"
)

func TestConfigData_ServicesAndDatabasesNeverLeakIntoOutput(t *testing.T) {
	spectest.Proves(t, "tooling/workload-qualification", "injected-configuration-never-reaches-output",
		"the-document-carries-urls-and-bindings-and-the-status-carries-section-names-only")
	provider := &Member{
		Project:    &Project{ID: "/provider", Name: "go.acme.dev/provider"},
		Address:    "http://127.0.0.1:41001",
		serviceIDs: []string{"items"},
	}
	consumer := &Member{
		Project:  &Project{ID: "/consumer", Name: "consumer"},
		Address:  "http://127.0.0.1:41002",
		upstream: []*Member{provider},
		// The consumer's generated client of service "catalog" is bound to
		// the provider, beside the service id its own contract declares.
		clientServices: map[*Member][]string{provider: {"catalog"}},
		Databases: []DatabaseBinding{{
			Datasource: "default",
			Schema:     "app",
			Database:   "compose_0123456789abcdef__consumer_default",
			connection: &pdb.Connection{Host: "127.0.0.1", Port: 55432, Database: "compose_0123456789abcdef__consumer_default", User: "putnami", Password: fakePassword},
		}},
	}
	plan := &Plan{Target: consumer, Members: []*Member{provider, consumer}}

	document, sections, err := configData(consumer, plan)
	if err != nil {
		t.Fatalf("configData: %v", err)
	}
	if !slices.Equal(sections, []string{SectionClients, SectionDatabase}) {
		t.Errorf("sections = %v", sections)
	}
	var decoded struct {
		Clients struct {
			Services map[string]struct {
				URL string `json:"url"`
			} `json:"services"`
		} `json:"clients"`
		Database pdb.Binding `json:"database"`
	}
	if err := json.Unmarshal(document, &decoded); err != nil {
		t.Fatalf("CONFIG_DATA is not JSON: %v", err)
	}
	for _, key := range []string{"items", "catalog", "go.acme.dev/provider"} {
		if decoded.Clients.Services[key].URL != provider.Address {
			t.Errorf("clients.services[%q].url = %q, want the provider proxy URL", key, decoded.Clients.Services[key].URL)
		}
	}
	bound := decoded.Database.Databases["default"]
	if decoded.Database.ProtocolVersion != pdb.ProtocolVersion || bound.Engine != pdb.EnginePostgres || bound.Schema != "app" ||
		bound.Connection == nil || bound.Connection.Database != consumer.Databases[0].Database || bound.Connection.Password != fakePassword {
		t.Errorf("database section = %+v", decoded.Database)
	}

	// A member that runs with nobody and declares no database gets no document.
	empty, emptySections, err := configData(provider, plan)
	if err != nil {
		t.Fatalf("configData(provider): %v", err)
	}
	if len(emptySections) != 0 || string(empty) != "{}" {
		t.Errorf("provider document = %s, sections %v; want an empty document", empty, emptySections)
	}
	if _, set := memberEnv(true, nil)[configDataEnv]; set {
		t.Errorf("an empty document still set %s", configDataEnv)
	}

	// The status a composition prints carries section and datasource names only.
	proxyA, err := proxy.ListenMember("/provider", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = proxyA.Close(t.Context()) }()
	proxyB, err := proxy.ListenMember("/consumer", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = proxyB.Close(t.Context()) }()
	c := &Composition{
		id:   "0123456789abcdef",
		plan: plan,
		runtimes: []*memberRuntime{
			newMemberRuntime(provider, proxyA, memberEnv(true, empty), nil, false),
			newMemberRuntime(consumer, proxyB, memberEnv(false, document), sections, true),
		},
		databases: &databaseSet{isolation: IsolationDatabase},
	}
	status, err := json.Marshal(c.Status())
	if err != nil {
		t.Fatalf("marshal status: %v", err)
	}
	for _, secret := range []string{fakePassword, "55432", configDataEnv, "compose_0123456789abcdef__consumer_default"} {
		if strings.Contains(string(status), secret) {
			t.Errorf("status leaks %q: %s", secret, status)
		}
	}
	if !strings.Contains(string(status), `"configSections":["clients","database"]`) || !strings.Contains(string(status), `"databases":["default"]`) {
		t.Errorf("status lacks the section and datasource names: %s", status)
	}
	composeErr := newError(CodeReadyTimeout, "/consumer", PhaseReadiness, "no typed ready event")
	if strings.Contains(composeErr.Error(), fakePassword) {
		t.Errorf("an error message carries the password: %s", composeErr.Error())
	}
}

// compose owns CONFIG_DATA: a composition started from an environment that
// already carries one is refused before anything starts. A serve task that
// declares it in its own env is the serve run's usage error
// (serve.prepare_failed).
func TestConfigData_RefusesAnEnvironmentThatAlreadyCarriesConfigData(t *testing.T) {
	fixture := newCompositionFixture(t, fixtureProject{id: "/app", name: "app"})
	t.Setenv(configDataEnv, `{"clients":{}}`)
	_, err := up(t.Context(), Options{Workspace: fixture.ws, Executable: fixture.executable, Selection: selectOne(fixture.projects["/app"])}, fixture.deps(nil))
	if err == nil || composeError(t, err).Code != CodeConfigDataConflict {
		t.Fatalf("Up with an inherited %s = %v, want serve.config_data_conflict", configDataEnv, err)
	}
	if dirs := leaseDirs(t, fixture.root); len(dirs) != 0 {
		t.Errorf("a refused start left leases behind: %v", dirs)
	}
}

func TestProxy_503UntilBackendKnown_ThenForwardsAndKeepsHost(t *testing.T) {
	spectest.Proves(t, "tooling/workload-qualification", "a-member-is-reached-through-its-stable-proxy",
		"the-proxy-answers-unavailable-until-the-backend-is-known")
	var seenHost string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHost = r.Host
		_, _ = io.WriteString(w, "backend "+r.URL.Path+"?"+r.URL.RawQuery)
	}))
	defer backend.Close()
	backendURL, _ := url.Parse(backend.URL)
	backendPort, _ := strconv.Atoi(backendURL.Port())

	p, err := proxy.ListenMember("/app", 0)
	if err != nil {
		t.Fatalf("ListenMember: %v", err)
	}
	defer func() { _ = p.Close(t.Context()) }()

	resp, err := http.Get(p.Address() + "/readyz")
	if err != nil {
		t.Fatalf("GET before backend: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || string(body) != proxy.BackendNotReadyBody {
		t.Fatalf("before the backend is known: %d %s", resp.StatusCode, body)
	}

	p.SetBackend(backendPort)
	request, _ := http.NewRequest(http.MethodGet, p.Address()+"/items?limit=2", nil)
	request.Host = "consumer.localhost:3911"
	resp, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("GET through the proxy: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "backend /items?limit=2" {
		t.Fatalf("forwarded response: %d %s", resp.StatusCode, body)
	}
	if seenHost != "consumer.localhost:3911" {
		t.Errorf("backend saw Host %q, want the caller's", seenHost)
	}

	// A backend that went away while its port is still recorded is
	// unavailable, not a transport error. The recorded port is then one that
	// refuses every connection.
	backend.Close()
	p.SetBackend(porttest.Refusing(t).Port)
	resp, err = http.Get(p.Address() + "/readyz")
	if err != nil {
		t.Fatalf("GET after backend loss: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || string(body) != proxy.BackendUnreachableBody {
		t.Fatalf("after the backend left: %d %s", resp.StatusCode, body)
	}

	p.SetBackend(0)
	resp, err = http.Get(p.Address() + "/")
	if err != nil {
		t.Fatalf("GET after restart began: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("a restarting backend answered %d", resp.StatusCode)
	}
}

func TestDatabaseName_SlugsTheProjectAndStaysWithinTheIdentifierLimit(t *testing.T) {
	if got := databaseName("0123456789abcdef", "/Go/samples/api", "default"); got != "compose_0123456789abcdef__go_samples_api_default" {
		t.Errorf("databaseName = %q", got)
	}
	long := databaseName("0123456789abcdef", "/typescript/samples/06-database", "default")
	if len(long) != maxDatabaseNameBytes || !strings.HasPrefix(long, "compose_0123456789abcdef__typescript_samples_06_databa_") {
		t.Errorf("long databaseName = %q (%d bytes)", long, len(long))
	}
	if again := databaseName("0123456789abcdef", "/typescript/samples/06-database", "default"); again != long {
		t.Errorf("databaseName is not deterministic: %q then %q", long, again)
	}
	if cut := databaseName("0123456789abcdef", strings.Repeat("a", 36), "dé"); len(cut) > maxDatabaseNameBytes || !strings.HasPrefix(cut, databasePrefix("0123456789abcdef")) {
		t.Errorf("truncated name = %q", cut)
	}
}

func TestDatabaseName_KeepsDatasourcesDistinctPastTheCut(t *testing.T) {
	const id = "59a9f92748a2dfb8"
	const project = "/identity/workloads/identity-api"
	seen := map[string]string{}
	for _, datasource := range []string{"platform_iam", "runtime_placement", "runtime_profiles"} {
		name := databaseName(id, project, datasource)
		if len(name) > maxDatabaseNameBytes || !utf8.ValidString(name) || !strings.HasPrefix(name, databasePrefix(id)) {
			t.Errorf("databaseName(%q) = %q (%d bytes)", datasource, name, len(name))
		}
		if other, ok := seen[name]; ok {
			t.Errorf("datasources %q and %q share database %q", other, datasource, name)
		}
		seen[name] = datasource
	}
}
