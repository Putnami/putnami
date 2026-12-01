package dbtestenv

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	pdb "go.putnami.dev/protocol/database"
)

// serveProvisioner is the serve provisioner wired to the fake docker.
func serveProvisioner(fd *fakeDocker) *Provisioner {
	p := testProvisioner(fd, okProbe)
	p.label = serveLabelKey
	p.prefix = serveNamePrefix
	p.cfg.Database = serveDatabase
	p.persistent = true
	return p
}

// clearServeEnv unsets every variable that makes a serve start no database.
func clearServeEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{EnvCI, EnvServeBindings, envDatabaseURL, envConfigData, envNodeEnv, envEnv} {
		t.Setenv(name, "")
	}
}

// existingDatabases answers the docker calls of a serve provision: no
// container runs yet, the run starts one on a loopback port, and the server
// holds the databases listed.
func existingDatabases(listed ...string) func(args []string) (string, error) {
	return func(args []string) (string, error) {
		switch verb(args) {
		case "port":
			return "127.0.0.1:55432", nil
		case "exec":
			if hasSub(args, "SELECT datname") {
				return strings.Join(listed, "\n"), nil
			}
		}
		return "", nil
	}
}

// putnami serve starts the project's development database on its own server,
// labeled for serve, makes one database per declared datasource, and binds
// every datasource through the runtime binding transport.
func TestServeBindingBindsEveryDatasourceOnTheServeServer(t *testing.T) {
	clearServeEnv(t)
	f := newFixture(t, nil)
	f.declareDatabases(t, "svc",
		`{"protocolVersion":2,"databases":[`+
			`{"name":"default","engine":"postgres","schemas":["public"]},`+
			`{"name":"orders","engine":"postgres","schemas":["sales"]}]}`)
	defaultDB := ServeDatabaseName(f.ctx.WorkspaceRoot, "svc", "default")
	ordersDB := ServeDatabaseName(f.ctx.WorkspaceRoot, "svc", "orders")
	fd := &fakeDocker{respond: existingDatabases(ordersDB)}

	result := ServeBinding(f.ctx, serveProvisioner(fd))
	if result.Binding == "" {
		t.Fatalf("no binding: %s", result.Skipped)
	}

	run := findCall(fd.calls, "run")
	if run == nil || !hasSub(run, "putnami.serve.workspace=") || !hasSub(run, "putnami-serve-pg-") || hasSub(run, labelKey) {
		t.Fatalf("docker run = %v, want the serve label and name, never the test server's", run)
	}
	// The data outlives the container, and no serve removes another's server.
	if hasSub(run, "--rm") || !hasSub(run, "-data:/var/lib/postgresql/data") {
		t.Fatalf("docker run = %v, want a named data volume and no --rm", run)
	}
	if volume := findCall(fd.calls, "volume"); volume == nil || !hasSub(volume, "putnami.serve.workspace=") {
		t.Fatalf("volume create = %v, want the volume labeled for serve", volume)
	}

	var created []string
	for _, call := range fd.calls {
		if verb(call) == "exec" && hasSub(call, "CREATE DATABASE") {
			created = append(created, call[len(call)-1])
		}
	}
	if len(created) != 1 || !strings.Contains(created[0], `"`+defaultDB+`"`) {
		t.Fatalf("created %v, want only the missing %s", created, defaultDB)
	}

	binding, diags := pdb.ParseAndValidateBinding([]byte(result.Binding))
	if len(diags) > 0 {
		t.Fatalf("binding is invalid: %+v", diags)
	}
	for name, want := range map[string]struct{ schema, database string }{
		"default": {"public", defaultDB},
		"orders":  {"sales", ordersDB},
	} {
		db, ok := binding.Databases[name]
		if !ok || db.Connection == nil {
			t.Fatalf("binding has no %s datasource: %s", name, result.Binding)
		}
		if db.Schema != want.schema || db.Connection.Database != want.database || db.Connection.Port != 55432 {
			t.Errorf("%s = %+v / %+v, want schema %s on database %s", name, db, *db.Connection, want.schema, want.database)
		}
	}
	for _, line := range result.Databases {
		if strings.Contains(line, "local-dev-secret") {
			t.Fatalf("the log names a credential: %v", result.Databases)
		}
	}
}

func TestServeBindingStartsNothingItIsNotAskedFor(t *testing.T) {
	declared := `{"protocolVersion":2,"databases":[{"name":"default","engine":"postgres"}]}`
	for name, setup := range map[string]func(t *testing.T, f *fixture){
		"bindings set": func(t *testing.T, f *fixture) {
			raw, _ := json.Marshal(pdb.Binding{ProtocolVersion: pdb.ProtocolVersion})
			t.Setenv(EnvServeBindings, string(raw))
			f.declareDatabases(t, "svc", declared)
		},
		"on CI": func(t *testing.T, f *fixture) {
			t.Setenv(EnvCI, "true")
			f.declareDatabases(t, "svc", declared)
		},
		"database url set": func(t *testing.T, f *fixture) {
			t.Setenv(envDatabaseURL, "postgres://localhost/mine")
			f.declareDatabases(t, "svc", declared)
		},
		"composed run": func(t *testing.T, f *fixture) {
			t.Setenv(envConfigData, `{"database":{}}`)
			f.declareDatabases(t, "svc", declared)
		},
		"production": func(t *testing.T, f *fixture) {
			t.Setenv(envNodeEnv, "production")
			f.declareDatabases(t, "svc", declared)
		},
		"no database declared": func(t *testing.T, f *fixture) {},
	} {
		t.Run(name, func(t *testing.T) {
			clearServeEnv(t)
			f := newFixture(t, nil)
			setup(t, f)
			fd := &fakeDocker{respond: existingDatabases()}
			result := ServeBinding(f.ctx, serveProvisioner(fd))
			if result.Binding != "" || result.Skipped == "" || len(fd.calls) != 0 {
				t.Fatalf("result = %+v after %d docker calls, want a skip and no docker call", result, len(fd.calls))
			}
		})
	}
}

func TestServeDatabaseNameKeepsCheckoutsAndNamesApart(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	name := ServeDatabaseName(a, "@example/api", "default")
	if !strings.HasPrefix(name, "example_api__default_") || len(name) > maxIdentifierBytes {
		t.Fatalf("name = %q", name)
	}
	for _, other := range []string{
		ServeDatabaseName(b, "@example/api", "default"),
		ServeDatabaseName(a, "example-api", "default"),
		ServeDatabaseName(a, "@example/api", "default.db"),
	} {
		if other == name {
			t.Fatalf("%q is shared by two checkouts, projects or datasources", name)
		}
	}
	if again := ServeDatabaseName(a, "@example/api", "default"); again != name {
		t.Fatalf("the name moved: %q then %q", name, again)
	}
	long := ServeDatabaseName(a, strings.Repeat("p", 80), "default")
	if len(long) > maxIdentifierBytes || long == ServeDatabaseName(a, strings.Repeat("p", 81), "default") {
		t.Fatalf("long name %q is not bounded and distinct", long)
	}
}

// A concurrent serve that created the database between the read and the
// create is not an error.
func TestServeBindingToleratesAConcurrentCreate(t *testing.T) {
	clearServeEnv(t)
	f := newFixture(t, nil)
	f.declareDatabases(t, "svc", `{"protocolVersion":2,"databases":[{"name":"default","engine":"postgres"}]}`)
	physical := ServeDatabaseName(f.ctx.WorkspaceRoot, "svc", "default")
	created := false
	fd := &fakeDocker{respond: func(args []string) (string, error) {
		switch {
		case verb(args) == "port":
			return "127.0.0.1:55432", nil
		case hasSub(args, "CREATE DATABASE"):
			created = true
			return "", errors.New("exit status 1")
		case hasSub(args, "SELECT datname") && created:
			return physical, nil
		}
		return "", nil
	}}
	if result := ServeBinding(f.ctx, serveProvisioner(fd)); result.Binding == "" {
		t.Fatalf("no binding after a concurrent create: %s", result.Skipped)
	}
}

// TestServeBindingAgainstARealServer starts the serve server from the pinned
// image, makes the project's database on it, and runs a query on it as the
// binding names it: the database exists, keeps what a first serve wrote for
// the next one, and lives on the serve container, not the test one.
func TestServeBindingAgainstARealServer(t *testing.T) {
	if testing.Short() || os.Getenv(EnvCI) != "" || !DockerAvailable() {
		//putnami:allow-skip this package never starts infrastructure of its own on CI, so the test needs a contributor's docker daemon
		t.Skip("needs a local docker daemon outside CI")
	}
	clearServeEnv(t)
	f := newFixture(t, nil)
	f.ctx.Project.Name = "dbtestenv-serve-live"
	f.declareDatabases(t, "svc", `{"protocolVersion":2,"databases":[{"name":"default","engine":"postgres"}]}`)
	p := NewServeProvisioner()
	if _, _, err := p.Provision(); err != nil {
		t.Skipf("docker is on PATH but no server could be provisioned: %v", err)
	}
	first := ServeBinding(f.ctx, p)
	if first.Binding == "" {
		t.Fatalf("no binding: %s", first.Skipped)
	}
	binding, _ := pdb.ParseAndValidateBinding([]byte(first.Binding))
	database := binding.Databases["default"].Connection.Database
	digest := p.cfg.digest()
	t.Cleanup(func() { _ = p.DropDatabase(context.Background(), digest, database) })
	// The serve container and its volume are shared by every serve of this
	// machine, as a developer's; the test removes only its own database.

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	query := func(statement string) string {
		t.Helper()
		out, err := p.docker(ctx, dockerRunTimeout, "exec", p.ContainerName(digest),
			"psql", "-U", p.cfg.User, "-d", database, "-v", "ON_ERROR_STOP=1", "-Atc", statement)
		if err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
		return out
	}
	query("CREATE TABLE IF NOT EXISTS kept (v int); INSERT INTO kept VALUES (1)")
	if again := ServeBinding(f.ctx, p); again.Binding != first.Binding {
		t.Fatalf("a second serve binds another database: %s", again.Binding)
	}
	if got := query("SELECT count(*) FROM kept"); got != "1" {
		t.Fatalf("the second serve's database holds %q rows, want what the first wrote", got)
	}
	if !strings.HasPrefix(p.ContainerName(digest), serveNamePrefix) {
		t.Fatalf("the serve database lives on %s", p.ContainerName(digest))
	}
}

// A serve never removes a container, even one of another digest a different
// CLI release left; the test provisioner still reaps those and runs --rm.
func TestServeProvisionerNeverReapsAndTheTestOneStillDoes(t *testing.T) {
	stale := func(args []string) (string, error) {
		switch verb(args) {
		case "ps":
			// Every labeled container lists the stale one; the current
			// digest's filter (label=<key>=<digest>) lists none.
			if hasSub(args, "-a") && !hasSub(args, ".workspace=") {
				return "stale-container", nil
			}
		case "port":
			return "127.0.0.1:55432", nil
		}
		return "", nil
	}
	serve := &fakeDocker{respond: stale}
	if _, _, err := serveProvisioner(serve).Provision(); err != nil {
		t.Fatal(err)
	}
	for _, call := range serve.calls {
		if verb(call) == "rm" && hasSub(call, "-f") {
			t.Fatalf("the serve force-removed a container: %v", call)
		}
	}
	test := &fakeDocker{respond: stale}
	if _, _, err := testProvisioner(test, okProbe).Provision(); err != nil {
		t.Fatal(err)
	}
	reaped := false
	for _, call := range test.calls {
		reaped = reaped || (verb(call) == "rm" && hasSub(call, "-f") && hasSub(call, "stale-container"))
	}
	run := findCall(test.calls, "run")
	if !reaped || !hasSub(run, "--rm") || hasSub(run, "--volume") || findCall(test.calls, "volume") != nil {
		t.Fatalf("test provisioner: reaped=%t run=%v, want a reaped stale container, --rm and no volume", reaped, run)
	}
}
