package compose

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"

	pdb "go.putnami.dev/protocol/database"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/dev/internal/proxy"
)

func databasePlan() *Plan {
	api := &Member{Project: &Project{ID: "/apps/api"}, Databases: []DatabaseBinding{{Datasource: "default", Schema: "public"}}}
	worker := &Member{Project: &Project{ID: "/apps/worker"}, Databases: []DatabaseBinding{{Datasource: "default", Schema: "jobs"}, {Datasource: "audit", Schema: "public"}}}
	web := &Member{Project: &Project{ID: "/apps/web"}}
	return &Plan{Target: web, Members: []*Member{api, worker, web}}
}

func TestProvisionDatabases_ProvidedServerIsSharedAndReportedAsIsolationNone(t *testing.T) {
	spectest.Proves(t, "tooling/workload-qualification", "ephemeral-databases-per-composition",
		"a-provided-server-is-shared-and-reported-as-isolation-none")
	lease, err := createLease(t.TempDir(), "/apps/web")
	if err != nil {
		t.Fatalf("createLease: %v", err)
	}
	defer func() { _ = lease.release() }()
	plan := databasePlan()

	set, err := provisionDatabases(context.Background(), lease.lease.ID, plan, lease, sharedServer{}, databaseMode{})
	if err != nil {
		t.Fatalf("provisionDatabases: %v", err)
	}
	if set.isolation != IsolationNone || len(set.created) != 0 {
		t.Errorf("isolation %q, created %v; want none and nothing created", set.isolation, set.created)
	}
	for _, member := range plan.Members {
		for _, binding := range member.Databases {
			if binding.Database != "shared" || binding.connection == nil || binding.connection.Database != "shared" {
				t.Errorf("%s/%s bound to %q, want the provided server's database", member.Project.ID, binding.Datasource, binding.Database)
			}
		}
	}
	if recorded := lease.snapshot(); len(recorded.Databases) != 0 || recorded.ProvisionerDigest != "shareddigest" {
		t.Errorf("lease = %+v, want the digest and no database to drop", recorded)
	}
	if leftovers, _ := set.drop(context.Background()); len(leftovers) != 0 {
		t.Errorf("dropping a shared server's composition reported %v", leftovers)
	}
}

func TestProvisionDatabases_IsolatingProviderRecordsEachDatabaseBeforeCreatingIt(t *testing.T) {
	lease, err := createLease(t.TempDir(), "/apps/web")
	if err != nil {
		t.Fatalf("createLease: %v", err)
	}
	defer func() { _ = lease.release() }()
	plan := databasePlan()
	isolator := &recordingIsolator{lease: lease}

	set, err := provisionDatabases(context.Background(), lease.lease.ID, plan, lease, isolator, databaseMode{})
	if err != nil {
		t.Fatalf("provisionDatabases: %v", err)
	}
	prefix := databasePrefix(lease.lease.ID)
	want := []string{prefix + "_apps_api_default", prefix + "_apps_worker_default", prefix + "_apps_worker_audit"}
	if set.isolation != IsolationDatabase || !slices.Equal(set.created, want) {
		t.Fatalf("created %v (isolation %s), want %v", set.created, set.isolation, want)
	}
	for i, recorded := range isolator.recordedBeforeCreate {
		if !recorded {
			t.Errorf("database %s was created before the lease named it", isolator.created[i])
		}
	}
	worker := plan.Members[1]
	if worker.Databases[0].connection.Database != want[1] || worker.Databases[0].Schema != "jobs" || worker.Databases[0].connection.Password != fakePassword {
		t.Errorf("worker default binding = %+v / %+v", worker.Databases[0], worker.Databases[0].connection)
	}

	if leftovers, _ := set.drop(context.Background()); len(leftovers) != 0 {
		t.Errorf("drop leftovers = %v", leftovers)
	}
	isolator.existing[prefix+"_stray_default"] = true
	if leftovers, _ := set.drop(context.Background()); len(leftovers) != 1 || !strings.Contains(leftovers[0], "_stray_default") {
		t.Errorf("a database of this composition that survived was not reported: %v", leftovers)
	}
}

func TestProvisionDatabases_FailureNamesTheMemberAndPhase(t *testing.T) {
	lease, err := createLease(t.TempDir(), "/apps/web")
	if err != nil {
		t.Fatalf("createLease: %v", err)
	}
	defer func() { _ = lease.release() }()
	_, err = provisionDatabases(context.Background(), lease.lease.ID, databasePlan(), lease, failingServer{}, databaseMode{})
	composeErr := composeError(t, err)
	if composeErr.Code != CodeDatabaseFailed || composeErr.Member != "/apps/api" || composeErr.Phase != PhaseDatabases {
		t.Fatalf("error = %v, want serve.database_failed for /apps/api", err)
	}
	if strings.Contains(err.Error(), fakePassword) {
		t.Errorf("the error carries a password: %v", err)
	}

	set, err := provisionDatabases(context.Background(), lease.lease.ID, &Plan{Members: []*Member{{Project: &Project{ID: "/web"}}}}, lease, nil, databaseMode{})
	if err != nil || set.isolation != IsolationNone {
		t.Errorf("a composition without databases touched the provider: %v", err)
	}
}

// recordingIsolator checks, at every create, that the lease already names the
// database.
type recordingIsolator struct {
	fakeIsolator
	lease                *leaseHandle
	recordedBeforeCreate []bool
}

func (r *recordingIsolator) CreateDatabase(ctx context.Context, digest, name string) error {
	r.recordedBeforeCreate = append(r.recordedBeforeCreate, slices.Contains(r.lease.snapshot().Databases, name))
	return r.fakeIsolator.CreateDatabase(ctx, digest, name)
}

type failingServer struct{}

func (failingServer) Provision() (pdb.Connection, string, error) {
	return pdb.Connection{}, "", errors.New("docker: failed to start postgres test container")
}

func TestKeptDatabaseName_CarriesTheWorktreeAndAHash(t *testing.T) {
	spectest.Proves(t, "tooling/local-system", "databases-are-kept-per-worktree",
		"a-kept-database-name-carries-the-worktree-and-a-hash")
	root := "/home/dev/acme"
	rootSum := sha256.Sum256([]byte(root))
	idSum := sha256.Sum256([]byte("/apps/api\x00default"))
	want := "serve_" + hex.EncodeToString(rootSum[:])[:8] + "__apps_api_default_" + hex.EncodeToString(idSum[:])[:8]
	if got := keptDatabaseName(proxy.WorktreeKey(root), "/apps/api", "default"); got != want {
		t.Errorf("keptDatabaseName = %q, want %q", got, want)
	}
	// Two project ids that share a slug keep distinct databases.
	if keptDatabaseName(proxy.WorktreeKey(root), "/apps/a-b", "default") == keptDatabaseName(proxy.WorktreeKey(root), "/apps/a_b", "default") {
		t.Error("two project ids that share a slug share a database")
	}
	// Another worktree keeps its own.
	if keptDatabaseName(proxy.WorktreeKey("/home/dev/acme-2"), "/apps/api", "default") == want {
		t.Error("two worktrees share a database")
	}
	long := keptDatabaseName(proxy.WorktreeKey(root), "/apps/"+strings.Repeat("é", 40), "default")
	if len(long) > maxDatabaseNameBytes || !strings.HasPrefix(long, keptDatabasePrefix(proxy.WorktreeKey(root))) {
		t.Errorf("long name %q (%d bytes)", long, len(long))
	}
	if suffix := long[len(long)-9:]; suffix[0] != '_' {
		t.Errorf("a cut name does not end with _<hash>: %q", long)
	}
}

func TestProvisionDatabases_KeptDatabasesSurviveTheStopAndTheReap(t *testing.T) {
	spectest.Proves(t, "tooling/local-system", "databases-are-kept-per-worktree",
		"a-kept-database-survives-the-stop-and-the-reap")
	root := t.TempDir()
	lease, err := createLease(root, "/apps/web")
	if err != nil {
		t.Fatalf("createLease: %v", err)
	}
	defer func() { _ = lease.release() }()
	api := keptDatabaseName(proxy.WorktreeKey(root), "/apps/api", "default")
	isolator := &fakeIsolator{existing: map[string]bool{api: true}}
	plan := databasePlan()

	set, err := provisionDatabases(context.Background(), lease.lease.ID, plan, lease, isolator, databaseMode{keepKey: proxy.WorktreeKey(root)})
	if err != nil {
		t.Fatalf("provisionDatabases: %v", err)
	}
	// The existing database is found again; the missing ones are created.
	want := []string{keptDatabaseName(proxy.WorktreeKey(root), "/apps/worker", "default"), keptDatabaseName(proxy.WorktreeKey(root), "/apps/worker", "audit")}
	if !slices.Equal(isolator.created, want) {
		t.Errorf("created %v, want %v", isolator.created, want)
	}
	if plan.Members[0].Databases[0].Database != api {
		t.Errorf("api bound to %q, want its kept database", plan.Members[0].Databases[0].Database)
	}
	if recorded := lease.snapshot(); len(recorded.Databases) != 0 || len(set.created) != 0 {
		t.Errorf("lease databases %v, created %v: a kept database must never be recorded for a drop", recorded.Databases, set.created)
	}
	if leftovers, _ := set.drop(context.Background()); len(leftovers) != 0 || len(isolator.dropped) != 0 {
		t.Errorf("the stop dropped %v (leftovers %v)", isolator.dropped, leftovers)
	}
}

func TestProvisionDatabases_ResetRecreatesTheSelectedMembersDatabases(t *testing.T) {
	spectest.Proves(t, "tooling/local-system", "databases-are-kept-per-worktree",
		"reset-databases-recreates-the-selected-members-databases")
	root := t.TempDir()
	lease, err := createLease(root, "/apps/web")
	if err != nil {
		t.Fatalf("createLease: %v", err)
	}
	defer func() { _ = lease.release() }()
	api := keptDatabaseName(proxy.WorktreeKey(root), "/apps/api", "default")
	worker := keptDatabaseName(proxy.WorktreeKey(root), "/apps/worker", "default")
	audit := keptDatabaseName(proxy.WorktreeKey(root), "/apps/worker", "audit")
	isolator := &fakeIsolator{existing: map[string]bool{api: true, worker: true, audit: true}}
	plan := databasePlan()
	plan.Members[0].Selected = true // the api is selected; the worker is upstream

	if _, err := provisionDatabases(context.Background(), lease.lease.ID, plan, lease, isolator, databaseMode{keepKey: proxy.WorktreeKey(root), reset: true}); err != nil {
		t.Fatalf("provisionDatabases: %v", err)
	}
	if !slices.Equal(isolator.dropped, []string{api}) || !slices.Equal(isolator.created, []string{api}) {
		t.Errorf("dropped %v, created %v; want the selected api's database alone recreated", isolator.dropped, isolator.created)
	}
}

func TestProvisionDatabases_ResetIsRefusedOnAProvidedServer(t *testing.T) {
	spectest.Proves(t, "tooling/local-system", "databases-are-kept-per-worktree",
		"reset-databases-is-refused-on-a-provided-server")
	lease, err := createLease(t.TempDir(), "/apps/web")
	if err != nil {
		t.Fatalf("createLease: %v", err)
	}
	defer func() { _ = lease.release() }()
	_, err = provisionDatabases(context.Background(), lease.lease.ID, databasePlan(), lease, sharedServer{}, databaseMode{keepKey: proxy.WorktreeKey("/ws"), reset: true})
	if composeErr := composeError(t, err); composeErr.Code != CodeResetRefused {
		t.Errorf("error = %v, want %s", err, CodeResetRefused)
	}
	t.Setenv(providedDatabaseEnv, "postgres://127.0.0.1:5432/shared")
	var stdout, stderr strings.Builder
	code := Run(Request{Args: []string{"--reset-databases"}, Workspace: &Workspace{}, Stdout: &stdout, Stderr: &stderr})
	if code != 2 || !strings.Contains(stderr.String(), "--reset-databases is refused") {
		t.Errorf("Run --reset-databases with a provided server = %d, %q", code, stderr.String())
	}
}

// openingServer is a shared server that names the command that opens it.
type openingServer struct{ sharedServer }

func (openingServer) OpenCommand(digest string, conn pdb.Connection) string {
	return "open-db " + digest + " " + conn.Database
}

func TestStartOutput_NamesEachDatabaseAndHowToOpenIt(t *testing.T) {
	spectest.Proves(t, "tooling/local-system", "the-start-output-names-each-database",
		"the-human-start-output-names-each-database-and-how-to-open-it")
	spectest.Proves(t, "tooling/local-system", "the-start-output-names-each-database",
		"no-password-reaches-the-start-output")
	t.Setenv(providedDatabaseEnv, "postgres://ci:"+fakePassword+"@db:5432/shared")
	for _, test := range []struct {
		name     string
		provider databaseProvider
		open     string
	}{
		{"a server putnami starts", openingServer{}, "open-db shareddigest shared"},
		{"a provided server", sharedServer{}, `psql "$PUTNAMI_TEST_PG_URL"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			lease, err := createLease(t.TempDir(), "/apps/web")
			if err != nil {
				t.Fatalf("createLease: %v", err)
			}
			defer func() { _ = lease.release() }()
			plan := databasePlan()
			set, err := provisionDatabases(context.Background(), lease.lease.ID, plan, lease, test.provider, databaseMode{})
			if err != nil {
				t.Fatalf("provisionDatabases: %v", err)
			}
			status := (&Composition{id: "0123456789abcdef", plan: plan, databases: set, addresses: &addresses{}}).Status()
			var human bytes.Buffer
			if err := writeStatus(&human, "", status, nil); err != nil {
				t.Fatal(err)
			}
			want := "      database audit: postgres://putnami:***@127.0.0.1:55432/shared\n        open it: " + test.open + "\n"
			if !strings.Contains(human.String(), want) {
				t.Errorf("the start output does not hold %q:\n%s", want, human.String())
			}
			if strings.Contains(human.String(), fakePassword) {
				t.Errorf("the start output holds the password:\n%s", human.String())
			}
		})
	}
}

func TestMaskedURL_OfAConnectionStringKeepsNoSecret(t *testing.T) {
	for dsn, want := range map[string]string{
		"postgres://app:hunter2@db.example.com:5432/shop?password=hunter2": "postgres://app:***@db.example.com:5432/shop",
		"postgres://db.example.com/shop":                                   "postgres://db.example.com/shop",
		"postgres://app:pa@ss/word@db/shop":                                "a connection string that is not a URL",
		"postgres://app:2024#Secret@db/shop":                               "a connection string that is not a URL",
		"postgres://app:20/24@db/shop":                                     "a connection string that is not a URL",
		"host=db password=hunter2":                                         "a connection string that is not a URL",
	} {
		if got := maskedURL(pdb.Connection{DSN: dsn}); got != want {
			t.Errorf("maskedURL(%q) = %q, want %q", dsn, got, want)
		}
	}
}
