//go:build unix

package devserve

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"go.putnami.dev/tooling/cli/internal/fixtureproc"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// TestServeKeepsAStableAddressThroughARestartAndStopsWithTheCLI starts a
// two-member system through the real CLI. The watched member restarts on a
// change to its files behind the same address, and its new serve step
// receives its provider's address again; a stream upgraded through the front
// proxy reaches the member's backend; the next run of the worktree finds the
// same addresses; and killing the CLI outright tears the system down.
func TestServeKeepsAStableAddressThroughARestartAndStopsWithTheCLI(t *testing.T) {
	repotest.Require(t)
	requireFixtureTools(t)
	cli := fixtureproc.CLI(t)
	root := newFixture(t, runtimeFor(t))
	home, starts := t.TempDir(), t.TempDir()

	s := serve(t, cli, root, home, starts, "app")
	if s.start.Data.Run != "primary" || s.start.Data.Front == "" {
		t.Fatalf("run %q, front %q: want a primary run with a front proxy\n%s", s.start.Data.Run, s.start.Data.Front, s.stdout.String())
	}
	app, provider := s.start.address("/devserve/app"), s.start.address("/devserve/provider")
	if app == "" || provider == "" {
		t.Fatalf("the start document names no address of /app or /provider:\n%s", s.stdout.String())
	}
	first := awaitPID(t, app, 0, s)
	checkProviderAddress(t, starts, first, provider)

	// A change to /app's files restarts its serve step behind its address.
	var second int
	for attempt := 0; second == 0; attempt++ {
		if attempt == 6 {
			t.Fatalf("no change to app/src restarted /app's serve step\nstderr:\n%s", s.stderr.String())
		}
		writeFixtureFile(t, root, "devserve/app/src/change-"+strconv.Itoa(attempt)+".txt", "change\n")
		second = awaitPIDWithin(app, first, 20*time.Second, s)
	}
	checkProviderAddress(t, starts, second, provider)

	// Front proxy → member address → backend, on an upgraded stream.
	front := strings.TrimSuffix(s.start.Data.Front, "/")
	frontPort := front[strings.LastIndex(front, ":")+1:]
	if echo := echoThrough(t, front, "app.localhost:"+frontPort, "ping"); echo != "/devserve/app ping" {
		t.Errorf("the stream through the front proxy echoed %q, want /devserve/app ping", echo)
	}
	if whoami := answer(front+"/whoami", "provider.localhost:"+frontPort); whoami != "/devserve/provider" {
		t.Errorf("provider.localhost answered %q", whoami)
	}

	// Killing the CLI outright, which signals nothing, tears the system down.
	if err := s.cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-s.done
	deadline := time.Now().Add(2 * time.Minute)
	for dialable(app) || dialable(provider) || processAlive(second) {
		if time.Now().After(deadline) {
			t.Fatalf("the system outlived its killed CLI: app %t, provider %t, member %d %t",
				dialable(app), dialable(provider), second, processAlive(second))
		}
		time.Sleep(100 * time.Millisecond)
	}

	// The next run of the worktree finds the same addresses.
	again := serve(t, cli, root, home, starts, "app")
	if again.start.address("/devserve/app") != app || again.start.address("/devserve/provider") != provider {
		t.Errorf("the next run moved the member addresses:\n%s\nwant /devserve/app %s, /devserve/provider %s", again.stdout.String(), app, provider)
	}
	// The front port derives from no id: every run searches it from 3000, so
	// another suite's run may take the front this one released. It may move
	// only to a port the worktree's record now remembers, while the old one is
	// someone else's.
	if front := again.start.Data.Front; front != s.start.Data.Front {
		if !heldByAnother(s.start.Data.Front) || recordedFront(t, home, root) != portOfURL(front) {
			t.Errorf("the front moved from %s to %s, while its old port is free or the record remembers another", s.start.Data.Front, front)
		}
	}
}

// recordedFront is the front port the record of the worktree at root
// remembers under home, 0 when no record names that root.
func recordedFront(t *testing.T, home, root string) int {
	t.Helper()
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	paths, _ := filepath.Glob(filepath.Join(home, "serve", "worktrees", "*.json"))
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var record struct {
			Root      string `json:"root"`
			FrontPort int    `json:"frontPort"`
		}
		if json.Unmarshal(data, &record) == nil && record.Root == canonical {
			return record.FrontPort
		}
	}
	return 0
}

// portOfURL is the port of an http://host:port/ URL, 0 when it has none.
func portOfURL(url string) int {
	url = strings.TrimSuffix(url, "/")
	port, _ := strconv.Atoi(url[strings.LastIndex(url, ":")+1:])
	return port
}

// TestTwoWorktreesAllocateTheirAddressesConcurrently starts the same system
// in two worktrees at once under one Putnami home: the same project ids prefer
// the same member ports, so the machine's allocation lock gives each worktree
// its own, and both runs are primary with fronts of their own.
func TestTwoWorktreesAllocateTheirAddressesConcurrently(t *testing.T) {
	repotest.Require(t)
	requireFixtureTools(t)
	cli := fixtureproc.CLI(t)
	runtime := runtimeFor(t)
	home := t.TempDir()
	roots := []string{newFixture(t, runtime), newFixture(t, runtime)}
	systems := make([]*system, len(roots))
	errs := make([]error, len(roots))
	var wg sync.WaitGroup
	for i, root := range roots {
		starts := t.TempDir()
		wg.Add(1)
		go func() {
			defer wg.Done()
			systems[i], errs[i] = launch(t, cli, root, home, starts, "app")
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("worktree %d: %v", i, err)
		}
	}
	seen := map[string]string{}
	for i, s := range systems {
		if s.start.Data.Run != "primary" || s.start.Data.Front == "" {
			t.Fatalf("worktree %d: run %q, front %q", i, s.start.Data.Run, s.start.Data.Front)
		}
		addresses := []string{s.start.Data.Front}
		for _, member := range s.start.Data.Members {
			addresses = append(addresses, member.Address)
		}
		for _, address := range addresses {
			port := address[strings.LastIndex(strings.TrimSuffix(address, "/"), ":")+1:]
			port = strings.TrimSuffix(port, "/")
			if owner, taken := seen[port]; taken {
				t.Fatalf("port %s is both %s and worktree %d's %s", port, owner, i, address)
			}
			seen[port] = "worktree " + strconv.Itoa(i) + "'s " + address
		}
		if whoami := answer(s.start.address("/devserve/app")+"/whoami", ""); whoami != "/devserve/app" {
			t.Errorf("worktree %d's /app answered %q", i, whoami)
		}
	}
}

// awaitPID returns the pid the backend behind address reports once it is
// other than previous, failing the test when none does within a minute.
func awaitPID(t *testing.T, address string, previous int, s *system) int {
	t.Helper()
	pid := awaitPIDWithin(address, previous, time.Minute, s)
	if pid == 0 {
		t.Fatalf("no backend behind %s reported a pid other than %d\nstderr:\n%s", address, previous, s.stderr.String())
	}
	return pid
}

func awaitPIDWithin(address string, previous int, limit time.Duration, s *system) int {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if len(s.done) > 0 {
			return 0
		}
		if pid, err := strconv.Atoi(answer(address+"/pid", "")); err == nil && pid != previous {
			return pid
		}
		time.Sleep(100 * time.Millisecond)
	}
	return 0
}

// checkProviderAddress checks that /app's serve step with pid received the
// provider's stable address in CONFIG_DATA, never the port its serve step
// bound.
func checkProviderAddress(t *testing.T, starts string, pid int, provider string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(starts, strconv.Itoa(pid)+".json"))
	if err != nil {
		t.Fatalf("the serve step %d recorded no start: %v", pid, err)
	}
	var record fixtureStart
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	var document struct {
		Clients struct {
			Services map[string]struct {
				URL string `json:"url"`
			} `json:"services"`
		} `json:"clients"`
	}
	if err := json.Unmarshal([]byte(record.ConfigData), &document); err != nil {
		t.Fatalf("serve step %d received no CONFIG_DATA document (%v)", pid, err)
	}
	if got := document.Clients.Services["provider"].URL; record.Member != "/devserve/app" || got != provider {
		t.Fatalf("serve step %d (%s) binds provider to %q, want its address %s", pid, record.Member, got, provider)
	}
}

// dialable reports whether something accepts a connection at address.
func dialable(address string) bool {
	conn, err := net.DialTimeout("tcp", strings.TrimSuffix(strings.TrimPrefix(address, "http://"), "/"), time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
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

// dialable reads the host and port of an address with or without the
// trailing slash a front URL carries.
func TestDialableReadsAFrontURL(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	for _, url := range []string{"http://127.0.0.1:" + strconv.Itoa(port), "http://localhost:" + strconv.Itoa(port) + "/"} {
		if !dialable(url) {
			t.Errorf("dialable(%q) = false, want true", url)
		}
	}
	if portOfURL("http://localhost:3001/") != 3001 {
		t.Errorf("portOfURL")
	}
}
