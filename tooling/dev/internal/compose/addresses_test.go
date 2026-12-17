package compose

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/dev/internal/proxy"
)

// startSystem starts a composition of fixture under home, failing the test
// when it does not start, and closes it at the test's end.
func startSystem(t *testing.T, fixture *compositionFixture, home string, sel Selection, provider databaseProvider) *Composition {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), hangDetector)
	defer cancel()
	comp, err := up(ctx, Options{
		Workspace: fixture.ws, Executable: fixture.executable, Selection: sel,
		Home: home, KeepDatabases: true, KeepRunning: true, ReadyTimeout: hangDetector,
	}, fixture.deps(provider))
	if err != nil {
		t.Fatalf("Up: %v", err)
	}
	t.Cleanup(func() { comp.Close(context.Background()) })
	return comp
}

func addressesOf(status Status) map[string]string {
	addresses := map[string]string{}
	for _, member := range status.Members {
		addresses[member.Project] = member.Address
	}
	for _, excluded := range status.Excluded {
		addresses[excluded.Project] = excluded.Address
	}
	return addresses
}

func getHost(t *testing.T, url, host string) (int, string) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = host
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("GET %s (Host %s): %v", url, host, err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(body)
}

func inMemberRange(address string) bool {
	port := portOf(address)
	return port >= proxy.MemberPortFirst && port < proxy.MemberPortFirst+proxy.MemberPortCount
}

func TestUp_APrimaryRunKeepsItsAddressesAndRoutesTheirNames(t *testing.T) {
	spectest.Proves(t, localSystem, "members-are-reached-at-stable-addresses", "a-member-address-survives-a-restart")
	spectest.Proves(t, localSystem, "members-are-reached-at-stable-addresses", "a-dependant-receives-the-upstream-addresses")
	spectest.Proves(t, localSystem, "members-are-reached-at-stable-addresses", "the-front-proxy-routes-the-members-names")
	// Project ids no other suite serves: a member of another suite cannot
	// take these ids' preferred ports between the two runs.
	home := t.TempDir()
	fixture := newCompositionFixture(t,
		fixtureProject{id: "/stablesvc/provider", name: "provider"},
		fixtureProject{id: "/stableapps/web", name: "web", runsWith: []string{"provider"}, mode: fixtureRecordFirst},
	)
	sel := Selection{Serveable: []string{"/stableapps/web", "/stablesvc/provider"}, Selected: []string{"/stableapps/web"}}

	first := startSystem(t, fixture, home, sel, nil)
	status := first.Status()
	if status.Run != RunPrimary || status.Front == "" {
		t.Fatalf("run %q, front %q: want a primary run with a front proxy", status.Run, status.Front)
	}
	addresses := addressesOf(status)
	for id, address := range addresses {
		if !inMemberRange(address) {
			t.Errorf("%s is at %s, outside the derived member ports", id, address)
		}
	}
	// The dependant reached its provider at the address CONFIG_DATA gave it.
	if reply := fixture.record(t, "/stableapps/web").DependencyReply; !strings.HasPrefix(reply, "200 /stablesvc/provider") {
		t.Errorf("web's startup call to its provider got %q", reply)
	}
	record, err := proxy.ReadRecord(proxy.NewLayout(home).RecordPath(proxy.WorktreeKey(fixture.root)))
	if err != nil {
		t.Fatal(err)
	}
	for id, address := range addresses {
		if record.Members[id] != portOf(address) {
			t.Errorf("the record remembers %s at %d, the run serves it at %s", id, record.Members[id], address)
		}
	}
	// The front proxy routes the full and the short name, and answers the
	// index at its root.
	front := strings.TrimSuffix(status.Front, "/")
	frontPort := strconv.Itoa(portOf(front))
	for _, host := range []string{"web.stableapps.localhost:" + frontPort, "web.localhost:" + frontPort, "provider.localhost:" + frontPort} {
		code, body := getHost(t, front+"/whoami", host)
		want := "/stableapps/web"
		if strings.HasPrefix(host, "provider") {
			want = "/stablesvc/provider"
		}
		if code != http.StatusOK || !strings.HasPrefix(body, want+" host="+host) {
			t.Errorf("GET %s: %d %q, want %s", host, code, body, want)
		}
	}
	if code, body := getHost(t, front+"/", "localhost:"+frontPort); code != http.StatusOK || !strings.Contains(body, "/stablesvc/provider") {
		t.Errorf("index: %d %q", code, body)
	}
	if urls := status.Members[1].URLs; !slices.Equal(urls, []string{"http://web.stableapps.localhost:" + frontPort + "/", "http://web.localhost:" + frontPort + "/"}) {
		t.Errorf("web's urls = %v", urls)
	}
	if !answersIndexOf(status.Front, addresses) {
		t.Fatalf("the front %s does not answer this run's index", status.Front)
	}
	first.Close(context.Background())
	if answersIndexOf(status.Front, addresses) {
		t.Fatalf("the front %s still answers after Close", status.Front)
	}

	// The next run of the worktree finds every address again.
	second := startSystem(t, fixture, home, sel, nil)
	if again := addressesOf(second.Status()); !mapsEqual(again, addresses) {
		t.Errorf("the second run moved the member addresses: %v, want %v", again, addresses)
	}
	// The front port derives from no id: every run searches it from 3000, so
	// another suite's run may take the front this one released. It may move
	// only to the port the record now remembers, while the old one is someone
	// else's.
	if front := second.FrontURL(); front != status.Front {
		record, err := proxy.ReadRecord(proxy.NewLayout(home).RecordPath(proxy.WorktreeKey(fixture.root)))
		if err != nil || record.FrontPort != portOf(strings.TrimSuffix(front, "/")) || !heldByAnother(status.Front) {
			t.Errorf("the front moved from %s to %s, while its old port is free or the record remembers another (%v)", status.Front, front, err)
		}
	}
}

// answersIndexOf reports whether the front at url answers an index whose
// members are those of addresses, each at its address. A front of another run
// that took the port answers its own members, or nothing a front answers.
func answersIndexOf(url string, addresses map[string]string) bool {
	if !dialable(url) {
		return false
	}
	request, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	request.Host = "localhost"
	request.Header.Set("Accept", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return false
	}
	defer func() { _ = response.Body.Close() }()
	var index struct {
		Members []struct {
			ProjectID string `json:"projectId"`
			Address   string `json:"address"`
		} `json:"members"`
	}
	if err := json.NewDecoder(response.Body).Decode(&index); err != nil || len(index.Members) != len(addresses) {
		return false
	}
	for _, member := range index.Members {
		if addresses[member.ProjectID] != member.Address {
			return false
		}
	}
	return true
}

// heldByAnother reports whether something accepts connections at url, trying
// a few times so a listener that is still starting counts.
func heldByAnother(url string) bool {
	for range 5 {
		if dialable(url) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// dialable reports whether something accepts a connection at the host and
// port of url.
func dialable(url string) bool {
	host := strings.TrimSuffix(strings.TrimPrefix(url, "http://"), "/")
	conn, err := net.DialTimeout("tcp", host, time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func TestUp_ASecondRunOfAWorktreeRunsBesideTheFirst(t *testing.T) {
	spectest.Proves(t, localSystem, "a-second-run-of-a-worktree-runs-beside-the-first", "a-second-run-takes-ephemeral-ports-and-no-front-proxy")
	spectest.Proves(t, localSystem, "a-second-run-of-a-worktree-runs-beside-the-first", "a-second-run-drops-its-own-databases")
	home := t.TempDir()
	fixture := newCompositionFixture(t, fixtureProject{
		id: "/app", name: "app",
		requirements: `{"protocolVersion":2,"databases":[{"name":"default","engine":"postgres","schemas":["public"]}]}`,
	})
	sel := Selection{Serveable: []string{"/app"}, Selected: []string{"/app"}}
	primaryDatabases := &fakeIsolator{}
	primary := startSystem(t, fixture, home, sel, primaryDatabases)
	kept := keptDatabaseName(proxy.WorktreeKey(fixture.root), "/app", "default")
	if !slices.Equal(primaryDatabases.created, []string{kept}) {
		t.Fatalf("the primary run created %v, want its kept database", primaryDatabases.created)
	}

	secondaryDatabases := &fakeIsolator{existing: map[string]bool{kept: true}}
	secondary := startSystem(t, fixture, home, sel, secondaryDatabases)
	status := secondary.Status()
	if status.Run != RunSecondary || status.Front != "" || len(status.Members[0].URLs) != 0 {
		t.Fatalf("second run: run %q, front %q, urls %v; want a secondary run without a front proxy", status.Run, status.Front, status.Members[0].URLs)
	}
	if status.Members[0].Address == primary.Status().Members[0].Address {
		t.Errorf("the second run took the first run's address %s", status.Members[0].Address)
	}
	if code, body := get(t, status.Members[0].Address+"/whoami"); code != http.StatusOK || !strings.HasPrefix(body, "/app") {
		t.Errorf("the second run's member answered %d %q", code, body)
	}
	own := databaseName(secondary.ID(), "/app", "default")
	if !slices.Equal(secondaryDatabases.created, []string{own}) {
		t.Fatalf("the second run created %v, want a database of its own", secondaryDatabases.created)
	}
	if report := secondary.Close(context.Background()); report.State != CleanupClean {
		t.Fatalf("cleanup %+v", report)
	}
	if !slices.Equal(secondaryDatabases.dropped, []string{own}) || !secondaryDatabases.existing[kept] {
		t.Errorf("the second run dropped %v; want its own database only, the kept one left", secondaryDatabases.dropped)
	}
	record, err := proxy.ReadRecord(proxy.NewLayout(home).RecordPath(proxy.WorktreeKey(fixture.root)))
	if err != nil || !slices.Equal(record.Databases, []string{kept}) {
		t.Errorf("record databases %v (%v), want the primary run's kept database only", record.Databases, err)
	}
}

func TestUp_AnExcludedUpstreamKeepsItsAddress(t *testing.T) {
	spectest.Proves(t, localSystem, "an-excluded-upstream-keeps-its-address", "an-excluded-upstream-keeps-its-busy-port")
	spectest.Proves(t, localSystem, "an-excluded-upstream-keeps-its-address", "a-dependant-receives-the-excluded-address")
	home := t.TempDir()
	fixture := newCompositionFixture(t,
		fixtureProject{id: "/excludedsvc/provider", name: "provider"},
		fixtureProject{id: "/excludedsvc/web", name: "web", runsWith: []string{"provider"}, mode: fixtureRecordFirst},
	)
	sel := Selection{Serveable: []string{"/excludedsvc/provider", "/excludedsvc/web"}, Selected: []string{"/excludedsvc/web"}, Excluded: []string{"/excludedsvc/provider"}}

	first := startSystem(t, fixture, home, sel, nil)
	status := first.Status()
	if len(status.Members) != 1 || len(status.Excluded) != 1 || status.Excluded[0].Project != "/excludedsvc/provider" {
		t.Fatalf("members %+v, excluded %+v", status.Members, status.Excluded)
	}
	address := status.Excluded[0].Address
	if !inMemberRange(address) || status.Excluded[0].Command != "putnami serve /excludedsvc/provider --port "+strconv.Itoa(portOf(address)) {
		t.Fatalf("excluded = %+v", status.Excluded[0])
	}
	first.Close(context.Background())

	// The developer runs the provider on its address, in a debugger: the
	// port is busy, and the next run keeps it.
	listener, err := net.Listen("tcp", strings.TrimPrefix(address, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "debugged provider")
	})}
	go func() { _ = server.Serve(listener) }()
	defer func() { _ = server.Close() }()
	if err := os.Remove(filepath.Join(fixture.root, "excludedsvc", "web", "record.json")); err != nil {
		t.Fatal(err)
	}

	second := startSystem(t, fixture, home, sel, nil)
	status = second.Status()
	if status.Excluded[0].Address != address {
		t.Fatalf("the excluded provider moved from %s to %s while its port was busy", address, status.Excluded[0].Address)
	}
	if reply := fixture.record(t, "/excludedsvc/web").DependencyReply; reply != "200 debugged provider" {
		t.Errorf("web's call to its excluded provider got %q, want the developer's process", reply)
	}
	front := strings.TrimSuffix(status.Front, "/")
	if code, body := getHost(t, front+"/", "localhost"); code != http.StatusOK || !strings.Contains(body, "putnami serve /excludedsvc/provider --port") {
		t.Errorf("the index does not name the excluded provider's command: %d %q", code, body)
	}
}

func TestUp_ADeletedWorktreesKeptDatabasesAreCollected(t *testing.T) {
	spectest.Proves(t, localSystem, "databases-are-kept-per-worktree", "a-kept-database-is-recorded-and-collected")
	home := t.TempDir()
	requirements := `{"protocolVersion":2,"databases":[{"name":"default","engine":"postgres","schemas":["public"]}]}`
	goneRoot := filepath.Join(t.TempDir(), "gone")
	gone := newCompositionFixtureAt(t, goneRoot, fixtureProject{id: "/app", name: "app", requirements: requirements})
	sel := Selection{Serveable: []string{"/app"}, Selected: []string{"/app"}}
	goneDatabases := &fakeIsolator{}
	comp := startSystem(t, gone, home, sel, goneDatabases)
	goneKey := proxy.WorktreeKey(goneRoot)
	goneKept := keptDatabaseName(goneKey, "/app", "default")
	record, err := proxy.ReadRecord(proxy.NewLayout(home).RecordPath(goneKey))
	if err != nil || !slices.Equal(record.Databases, []string{goneKept}) {
		t.Fatalf("the record names %v (%v), want the kept database", record.Databases, err)
	}
	comp.Close(context.Background())
	// A name the record holds that is no database kept for that worktree,
	// another worktree's or none of serve's, is never dropped.
	foreign := []string{keptDatabaseName("0badc0de", "/app", "default"), "orders"}
	record.Databases = append(record.Databases, foreign...)
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(proxy.NewLayout(home).RecordPath(goneKey), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(goneRoot); err != nil {
		t.Fatal(err)
	}

	live := newCompositionFixture(t, fixtureProject{id: "/app", name: "app", requirements: requirements})
	databases := &fakeIsolator{existing: map[string]bool{goneKept: true}}
	next := startSystem(t, live, home, sel, databases)
	next.Close(context.Background())
	if !slices.Contains(databases.dropped, goneKept) {
		t.Errorf("the deleted worktree's kept database was not dropped: dropped %v", databases.dropped)
	}
	for _, name := range foreign {
		if slices.Contains(databases.dropped, name) {
			t.Errorf("the collection dropped %s, which the worktree does not keep", name)
		}
	}
	if _, err := os.Stat(proxy.NewLayout(home).RecordPath(goneKey)); !os.IsNotExist(err) {
		t.Errorf("the deleted worktree's record stays: %v", err)
	}
}

// A provisioning that fails halfway leaves the kept databases it created
// named in the record, so a collection of the worktree drops them; a shared
// server keeps none, and its record names none.
func TestUp_TheRecordNamesTheKeptDatabasesBeforeTheyAreCreated(t *testing.T) {
	spectest.Proves(t, localSystem, "databases-are-kept-per-worktree", "a-kept-database-is-recorded-and-collected")
	requirements := `{"protocolVersion":2,"databases":[{"name":"default","engine":"postgres","schemas":["public"]},{"name":"audit","engine":"postgres","schemas":["public"]}]}`
	for _, tc := range []struct {
		name     string
		provider databaseProvider
		want     func(key string) []string
	}{
		{"isolating", &fakeIsolator{createErr: errors.New("disk full")}, func(key string) []string {
			return []string{keptDatabaseName(key, "/app", "audit"), keptDatabaseName(key, "/app", "default")}
		}},
		{"shared", sharedServer{}, func(string) []string { return []string{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			fixture := newCompositionFixture(t, fixtureProject{id: "/app", name: "app", requirements: requirements})
			ctx, cancel := context.WithTimeout(context.Background(), hangDetector)
			defer cancel()
			comp, err := up(ctx, Options{
				Workspace: fixture.ws, Executable: fixture.executable, Selection: Selection{Selected: []string{"/app"}},
				Home: home, KeepDatabases: true, KeepRunning: true, ReadyTimeout: hangDetector,
			}, fixture.deps(tc.provider))
			if comp != nil {
				comp.Close(context.Background())
			}
			if tc.name == "isolating" && err == nil {
				t.Fatal("a failed creation started the system")
			}
			key := proxy.WorktreeKey(fixture.root)
			record, readErr := proxy.ReadRecord(proxy.NewLayout(home).RecordPath(key))
			if readErr != nil {
				t.Fatal(readErr)
			}
			if want := tc.want(key); !slices.Equal(record.Databases, want) {
				t.Errorf("record databases %v, want %v", record.Databases, want)
			}
		})
	}
}

func TestEveryCodeIsAServeCode(t *testing.T) {
	spectest.Proves(t, localSystem, "the-start-document-names-addresses-and-urls", "every-code-is-a-serve-code")
	for _, code := range []string{
		CodeNotServeable, CodeServeDisabled, CodeUnknownMember, CodeNothingToServe, CodeInvalidRequirement,
		CodeConfigDataConflict, CodePrepareFailed, CodeDatabaseFailed, CodeProxyFailed, CodeStartFailed,
		CodeMemberExited, CodeMemberDown, CodeReadyTimeout, CodeLeaseFailed, CodeResetRefused,
		CodeNoFreePort, CodeRecordFailed,
	} {
		if !strings.HasPrefix(code, "serve.") {
			t.Errorf("code %s is no serve code", code)
		}
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		if b[key] != value {
			return false
		}
	}
	return true
}
