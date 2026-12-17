package stacks

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"go.putnami.dev/sdk/extension/jsonl"
)

// procFixture writes a proc file system under a test directory: the tcp and
// tcp6 tables, and for each process its stat file and its socket links.
type procFixture struct {
	t    *testing.T
	root string
}

func newProcFixture(t *testing.T, tcp, tcp6 string) procFixture {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "net"), "tcp", tcp)
	writeFile(t, filepath.Join(root, "net"), "tcp6", tcp6)
	return procFixture{t: t, root: root}
}

// process adds a process named comm, child of parent, that holds sockets.
func (p procFixture) process(pid, parent int, comm string, sockets ...string) {
	p.t.Helper()
	dir := filepath.Join(p.root, strconv.Itoa(pid))
	writeFile(p.t, dir, "stat", strconv.Itoa(pid)+" ("+comm+") S "+strconv.Itoa(parent)+" 1 1 0 -1\n")
	if err := os.MkdirAll(filepath.Join(dir, "fd"), 0o755); err != nil {
		p.t.Fatal(err)
	}
	for i, inode := range sockets {
		if err := os.Symlink("socket:["+inode+"]", filepath.Join(dir, "fd", strconv.Itoa(i+3))); err != nil {
			p.t.Fatal(err)
		}
	}
}

const tcpHeader = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"

// tcpLine is a /proc/net/tcp line of a socket on local in state st.
func tcpLine(local, st, inode string) string {
	return "   0: " + local + " 00000000:0000 " + st + " 00000000:00000000 00:00000000 00000000  1000        0 " + inode + " 1 0000000000000000 100 0 0 10 0\n"
}

func TestProcListenerOwnerTellsTheProcessTreeFromAnotherProcess(t *testing.T) {
	// Port 3000 is 0BB8.
	proc := newProcFixture(t,
		tcpHeader+
			tcpLine("0100007F:0BB8", "0A", "111")+ // 127.0.0.1:3000, listening
			tcpLine("0100007F:0BB9", "0A", "222")+ // 127.0.0.1:3001, listening
			tcpLine("0100007F:0BBA", "01", "333")+ // 127.0.0.1:3002, established
			tcpLine("0500000A:0BBB", "0A", "444")+ // 10.0.0.5:3003, listening
			tcpLine("00000000:0BBE", "0A", "777")+ // 0.0.0.0:3006, listening
			tcpLine("0100007F:0BBF", "0A", "999"), // 127.0.0.1:3007, listening
		tcpHeader+
			tcpLine("00000000000000000000000000000000:0BBC", "0A", "555")+ // [::]:3004
			tcpLine("0000000000000000FFFF00000100007F:0BBD", "0A", "666")+ // [::ffff:127.0.0.1]:3005
			tcpLine("00000000000000000000000000000000:0BBE", "0A", "888")+ // [::]:3006, IPv6-only beside 0.0.0.0:3006
			tcpLine("00000000000000000000000000000000:0BBF", "0A", "998")) // [::]:3007, IPv6-only of another process beside the app's 127.0.0.1:3007
	proc.process(10, 1, "putnami-rust")
	proc.process(11, 10, "cargo (run)", "111")
	proc.process(12, 11, "app", "555", "777", "999")
	proc.process(20, 1, "other", "222", "333", "444", "666", "888", "998")

	for _, c := range []struct {
		port int
		want listenerOwner
	}{
		{3000, listenerOwned},   // a grandchild's listener on 127.0.0.1
		{3004, listenerOwned},   // a great-grandchild's dual-stack listener
		{3001, listenerForeign}, // another process's listener
		{3005, listenerForeign}, // another process's IPv4-mapped listener
		{3002, listenerUnknown}, // no socket listens
		{3003, listenerUnknown}, // a listener a connection to 127.0.0.1 never reaches
		{3006, listenerOwned},   // an IPv6-only wildcard of another process never counts beside an IPv4 listener
		{3007, listenerOwned},   // the same, where the app owns the IPv4 listener and another process the IPv6-only wildcard: without the skip, the wildcard makes it foreign
		{3999, listenerUnknown},
	} {
		if got := procListenerOwner(proc.root, 10, c.port); got != c.want {
			t.Errorf("port %d: owner %d, want %d", c.port, got, c.want)
		}
	}
	if got := procListenerOwner(t.TempDir(), 10, 3000); got != listenerUnknown {
		t.Errorf("a proc without tables: owner %d, want unknown", got)
	}
}

func TestProcessTreeFollowsParentsThroughAnyCommandName(t *testing.T) {
	proc := newProcFixture(t, tcpHeader, tcpHeader)
	proc.process(10, 1, "job")
	proc.process(11, 10, "a) S 99 (b")
	proc.process(12, 11, "leaf")
	proc.process(13, 99, "stranger")
	if got := processTree(proc.root, 10); !slices.Equal(got, []int{10, 11, 12}) {
		t.Errorf("tree of 10 = %v, want [10 11 12]", got)
	}
}

func TestListenerOwnerOfSeesThisProcessListener(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	if got := listenerOwnerOf(listener.Addr().(*net.TCPAddr).Port); got != listenerOwned {
		t.Fatalf("a listener of this process: owner %d, want owned", got)
	}
}

// foreignListenerEnv names the file a helper process writes the port it
// listens on to.
const foreignListenerEnv = "STACKS_FOREIGN_LISTENER_FILE"

// TestForeignListenerHelper is the process another test starts outside its own
// process tree: it listens on a loopback port, writes the port to the file
// foreignListenerEnv names, and exits after a minute at the latest.
func TestForeignListenerHelper(t *testing.T) {
	path := os.Getenv(foreignListenerEnv)
	if path == "" {
		return
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		os.Exit(2)
	}
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	if os.WriteFile(path+".tmp", []byte(port), 0o600) != nil || os.Rename(path+".tmp", path) != nil {
		os.Exit(2)
	}
	time.Sleep(time.Minute)
	os.Exit(0)
}

// A server of a process this one did not start, on the port a serve waits on,
// is never announced ready.
func TestAnnounceReadyNeverAnnouncesAListenerOfAnotherProcessTree(t *testing.T) {
	file := filepath.Join(t.TempDir(), "port")
	// sh starts the helper in the background and exits: the helper's parent is
	// then no process of this tree.
	start := exec.Command("sh", "-c", `"$0" -test.run='^TestForeignListenerHelper$' </dev/null >/dev/null 2>&1 & echo $!`, os.Args[0])
	start.Env = append(os.Environ(), foreignListenerEnv+"="+file)
	out, err := start.Output()
	if err != nil {
		t.Fatalf("start the helper: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("helper pid %q: %v", out, err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	var port int
	for deadline := time.Now().Add(30 * time.Second); ; {
		if data, err := os.ReadFile(file); err == nil {
			if port, err = strconv.Atoi(string(data)); err != nil {
				t.Fatalf("helper port %q: %v", data, err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the helper wrote no port within 30s")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if got := listenerOwnerOf(port); got != listenerForeign {
		t.Fatalf("a listener of another process tree: owner %d, want foreign", got)
	}
	serving, cancel := context.WithTimeout(context.Background(), 5*readyPollInterval)
	defer cancel()
	events := captureStdout(t, func() { AnnounceReady(serving, jsonl.New(), port) })
	if strings.Contains(events, `"ready"`) || strings.Count(events, CodePortTaken) != 1 {
		t.Errorf("want no ready event and one %s diagnostic: %s", CodePortTaken, events)
	}
}
