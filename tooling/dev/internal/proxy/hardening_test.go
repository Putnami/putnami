package proxy

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
)

func TestAKeptPortStaysWhileBusy(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "a-remembered-port-is-kept-while-free", "a-kept-port-stays-while-busy")
	home, root := t.TempDir(), t.TempDir()
	w := openWorktree(t, home, root, allFree)
	first, err := w.Allocate(context.Background(), Request{Members: []string{"api", "web"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close()

	// The developer runs api on its address in a debugger: its port is busy.
	busyPorts := busy(first.Members["api"], first.Members["web"])
	again := openWorktree(t, home, root, busyPorts)
	second, err := again.Allocate(context.Background(), Request{Members: []string{"api", "web"}, Keep: []string{"api"}})
	if err != nil {
		t.Fatal(err)
	}
	if second.Members["api"] != first.Members["api"] {
		t.Fatalf("the kept api moved from %d to %d", first.Members["api"], second.Members["api"])
	}
	if second.Members["web"] == first.Members["web"] || !slicesEqual(second.Moved, []string{"web"}) {
		t.Fatalf("web kept its busy port: %+v", second)
	}
}

func TestAKeptPortHeldByAnotherRecordMoves(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	a := openWorktree(t, home, t.TempDir(), allFree)
	first, err := a.Allocate(context.Background(), Request{Members: []string{"api"}})
	if err != nil {
		t.Fatal(err)
	}
	b := openWorktree(t, home, t.TempDir(), allFree)
	// b's own record remembers a's port, as two records written before a
	// collision: the other record wins.
	if err := b.Update(context.Background(), func(r *Record) { r.Members["api"] = first.Members["api"] }); err != nil {
		t.Fatal(err)
	}
	second, err := b.Allocate(context.Background(), Request{Members: []string{"api"}, Keep: []string{"api"}})
	if err != nil {
		t.Fatal(err)
	}
	if second.Members["api"] == first.Members["api"] {
		t.Fatalf("a kept port another record holds was kept: %d", second.Members["api"])
	}
}

func TestAForgottenPortIsCheckedAgain(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "a-remembered-port-is-kept-while-free", "a-forgotten-port-is-checked-again")
	var taken map[int]bool
	w := openWorktree(t, t.TempDir(), t.TempDir(), func(port int) bool { return !taken[port] })
	first, err := w.Allocate(context.Background(), Request{Members: []string{"a"}})
	if err != nil {
		t.Fatal(err)
	}
	// Another process took the port before the run could bind it.
	taken = map[int]bool{first.Members["a"]: true}
	kept, err := w.Allocate(context.Background(), Request{Members: []string{"a"}})
	if err != nil || kept.Members["a"] != first.Members["a"] {
		t.Fatalf("a given port was rechecked before Forget: %+v %v", kept, err)
	}
	w.Forget(first.Members["a"])
	moved, err := w.Allocate(context.Background(), Request{Members: []string{"a"}})
	if err != nil {
		t.Fatal(err)
	}
	if moved.Members["a"] == first.Members["a"] || !slicesEqual(moved.Moved, []string{"a"}) {
		t.Fatalf("a forgotten busy port was kept: %+v", moved)
	}
}

func TestTheWorktreeKeyResolvesSymbolicLinks(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "one-record-per-worktree", "the-worktree-key-resolves-symbolic-links")
	root := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if WorktreeKey(link) != WorktreeKey(root) || WorktreeKey(root+"/.") != WorktreeKey(root) {
		t.Fatalf("one worktree has two keys: %s %s", WorktreeKey(link), WorktreeKey(root))
	}
}

func TestAnInterruptedWriteLeavesNoRecord(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "a-record-is-written-whole", "an-interrupted-write-leaves-no-record")
	home, root := t.TempDir(), t.TempDir()
	layout := NewLayout(home)
	if err := os.MkdirAll(layout.WorktreesDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	leftover := filepath.Join(layout.WorktreesDir(), ".0badc0de.json.123456.tmp")
	if err := os.WriteFile(leftover, []byte(`{"version":1,"root":"/x","members":{"a":20001}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(layout.WorktreesDir(), "notes.txt")
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	w := openWorktree(t, home, root, allFree)
	if _, err := w.Allocate(context.Background(), Request{Members: []string{"a"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(leftover); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the temporary file of an interrupted write stayed: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("a file that is no temporary record was removed: %v", err)
	}
	keys, err := recordKeys(layout.WorktreesDir())
	if err != nil || !slicesEqual(keys, []string{w.Key()}) {
		t.Fatalf("records %v %v", keys, err)
	}
}

func TestAMemberListenerRefusesAForeignHost(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "listeners-answer-loopback-hosts-only", "a-member-listener-refuses-a-foreign-host")
	member, err := ListenMember("app", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = member.Close(context.Background()) }()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer backend.Close()
	member.SetBackend(backendPort(t, backend))
	for _, host := range []string{"", "127.0.0.1", "localhost:20001", "[::1]:20001", "app.localhost:3000", "LOCALHOST.", "host.docker.internal:20001"} {
		if status, body, _ := get(t, member.Address(), host, ""); status != http.StatusOK || body != "ok" {
			t.Errorf("host %q: %d %q", host, status, body)
		}
	}
	for _, host := range []string{"attacker.example", "attacker.example:20001", "localhost.attacker.example", ".localhost", "10.0.0.1"} {
		if status, _, _ := get(t, member.Address(), host, ""); status != http.StatusMisdirectedRequest {
			t.Errorf("host %q answered %d, want 421", host, status)
		}
	}
}

func TestClosingAListenerCutsHijackedConnections(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "listeners-answer-loopback-hosts-only", "closing-a-listener-cuts-hijacked-connections")
	upgraded := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
		_ = rw.Flush()
		close(upgraded)
		_, _ = io.Copy(conn, conn)
	}))
	defer backend.Close()
	member, err := ListenMember("app", 0)
	if err != nil {
		t.Fatal(err)
	}
	member.SetBackend(backendPort(t, backend))

	conn, err := net.Dial("tcp", strings.TrimPrefix(member.Address(), "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "GET /socket HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(status, "101") {
		t.Fatalf("upgrade: %q %v", status, err)
	}
	<-upgraded
	for line, _ := reader.ReadString('\n'); line != "\r\n" && line != ""; line, _ = reader.ReadString('\n') {
	}
	_, _ = io.WriteString(conn, "ping\n")
	if echo, err := reader.ReadString('\n'); err != nil || echo != "ping\n" {
		t.Fatalf("echo through the upgraded stream: %q %v", echo, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := member.Close(ctx); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := reader.ReadString('\n'); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("the upgraded stream outlived its listener: %v", err)
	}
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
