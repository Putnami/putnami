package proxy

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
)

const feature = "tooling/serve-addresses"

// allFree reports every port free, so a test decides which ports are busy.
func allFree(int) bool { return true }

func busy(ports ...int) func(int) bool {
	set := map[int]bool{}
	for _, port := range ports {
		set[port] = true
	}
	return func(port int) bool { return !set[port] }
}

func openWorktree(t *testing.T, home, root string, free func(int) bool) *Worktree {
	t.Helper()
	w, err := Open(home, root, Options{PortFree: free, PollInterval: time.Millisecond})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = w.Close() })
	return w
}

func TestRecordIsVersionedAndKeyedByTheWorktreeRoot(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "one-record-per-worktree", "the-record-is-versioned-and-keyed-by-the-worktree-root")
	home, root := t.TempDir(), t.TempDir()
	sum := sha256.Sum256([]byte(canonicalRoot(root)))
	key := WorktreeKey(canonicalRoot(root) + string(filepath.Separator))
	if want := filepathHex(sum[:4]); key != want {
		t.Fatalf("key %q, want %q", key, want)
	}
	w := openWorktree(t, home, root, allFree)
	if err := w.Update(context.Background(), func(r *Record) { r.Databases = []string{"serve_db"} }); err != nil {
		t.Fatal(err)
	}
	allocation, err := w.Allocate(context.Background(), Request{Members: []string{"b", "a"}, Front: true})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "serve", "worktrees", key+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if raw["version"] != float64(1) || raw["root"] != canonicalRoot(root) ||
		raw["frontPort"] != float64(allocation.FrontPort) {
		t.Fatalf("record %s", data)
	}
	members, _ := raw["members"].(map[string]any)
	if members["a"] != float64(allocation.Members["a"]) || members["b"] != float64(allocation.Members["b"]) {
		t.Fatalf("members %v, allocation %v", members, allocation.Members)
	}
	if dbs, _ := raw["databases"].([]any); len(dbs) != 1 || dbs[0] != "serve_db" {
		t.Fatalf("databases %v", raw["databases"])
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == ".tmp" {
			t.Fatalf("temporary file left: %s", entry.Name())
		}
	}
}

func filepathHex(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 2*len(b))
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&0xf])
	}
	return string(out)
}

func TestASecondRunOfAWorktreeIsSecondary(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "the-primary-run-allocates-under-the-machine-lock", "a-second-run-of-a-worktree-is-secondary")
	home, root := t.TempDir(), t.TempDir()
	first := openWorktree(t, home, root, allFree)
	if _, err := Open(home, root, Options{}); !errors.Is(err, ErrSecondary) {
		t.Fatalf("second Open: %v, want ErrSecondary", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Open(home, root, Options{})
	if err != nil {
		t.Fatalf("Open after the primary ended: %v", err)
	}
	_ = again.Close()
}

func TestAllocationWritesItsRecordUnderTheMachineLock(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "the-primary-run-allocates-under-the-machine-lock", "the-allocation-writes-its-record-under-the-machine-lock")
	home, root := t.TempDir(), t.TempDir()
	w := openWorktree(t, home, root, allFree)
	held, err := acquireWaiting(context.Background(), w.Layout().AllocateLock(), time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := w.Allocate(ctx, Request{Members: []string{"a"}}); err == nil {
		t.Fatal("Allocate succeeded while another holder had the allocation lock")
	}
	if _, err := os.Stat(w.Layout().RecordPath(w.Key())); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a record was written without the lock: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := w.Allocate(context.Background(), Request{Members: []string{"a"}})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("Allocate returned while another holder had the allocation lock: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	_ = held.Release()
	if err := <-done; err != nil {
		t.Fatalf("Allocate after the lock was released: %v", err)
	}
	if _, err := ReadRecord(w.Layout().RecordPath(w.Key())); err != nil {
		t.Fatal(err)
	}
}

func TestPreferredPortDerivesFromTheProjectID(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "member-ports-derive-from-the-project-id", "the-preferred-port-derives-from-the-project-id")
	for _, id := range []string{"@putnami/dev", "go-sample-application", "", "é"} {
		sum := sha256.Sum256([]byte(id))
		want := 20000 + int(binary.BigEndian.Uint32(sum[:4])%10000)
		if got := PreferredMemberPort(id); got != want || got < 20000 || got > 29999 {
			t.Fatalf("PreferredMemberPort(%q) = %d, want %d", id, got, want)
		}
	}
	home := t.TempDir()
	w := openWorktree(t, home, t.TempDir(), allFree)
	allocation, err := w.Allocate(context.Background(), Request{Members: []string{"@putnami/dev"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := allocation.Members["@putnami/dev"]; got != PreferredMemberPort("@putnami/dev") {
		t.Fatalf("allocated %d, want the preferred port", got)
	}
}

// idsWithPreferred finds n project ids that prefer the same port.
func idsWithPreferred(t *testing.T, n int) ([]string, int) {
	t.Helper()
	byPort := map[int][]string{}
	for i := 0; ; i++ {
		id := "project-" + itoa(i)
		port := PreferredMemberPort(id)
		byPort[port] = append(byPort[port], id)
		if len(byPort[port]) == n {
			return byPort[port], port
		}
	}
}

func itoa(i int) string {
	b, _ := json.Marshal(i)
	return string(b)
}

func TestSearchSkipsHeldGivenAndBusyPorts(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "member-ports-derive-from-the-project-id", "the-search-skips-held-given-and-busy-ports")
	ids, preferred := idsWithPreferred(t, 2)
	slices.Sort(ids)
	next := func(port, step int) int { return MemberPortFirst + (port-MemberPortFirst+step)%MemberPortCount }

	home := t.TempDir()
	// Another worktree holds the preferred port.
	other := openWorktree(t, home, t.TempDir(), allFree)
	if _, err := other.Allocate(context.Background(), Request{Members: []string{ids[0]}}); err != nil {
		t.Fatal(err)
	}
	// The next one is busy on the machine.
	w := openWorktree(t, home, t.TempDir(), busy(next(preferred, 1)))
	allocation, err := w.Allocate(context.Background(), Request{Members: ids})
	if err != nil {
		t.Fatal(err)
	}
	// Both ids prefer the same port: the first sorted takes next+2, the other
	// skips the port the same allocation just gave.
	got := []int{allocation.Members[ids[0]], allocation.Members[ids[1]]}
	if got[0] != next(preferred, 2) || got[1] != next(preferred, 3) {
		t.Fatalf("allocated %v, preferred %d", got, preferred)
	}

	// The search starts at the preferred port and wraps around the range
	// once.
	var order []int
	for port := range memberCandidates(29998) {
		order = append(order, port)
	}
	if len(order) != MemberPortCount || order[0] != 29998 || order[1] != 29999 || order[2] != 20000 ||
		order[len(order)-1] != 29997 {
		t.Fatalf("candidates start %v, end %d, count %d", order[:3], order[len(order)-1], len(order))
	}
}

func TestARememberedPortIsKeptWhileFree(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "a-remembered-port-is-kept-while-free", "a-remembered-port-is-kept-while-free")
	home, root := t.TempDir(), t.TempDir()
	first := openWorktree(t, home, root, allFree)
	initial, err := first.Allocate(context.Background(), Request{Members: []string{"a", "b"}, Front: true})
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Close()

	// A later run keeps both while free, and keeps b's port held although b is
	// not served this time.
	second := openWorktree(t, home, root, busy(initial.Members["a"]))
	moved, err := second.Allocate(context.Background(), Request{Members: []string{"a"}, Front: true})
	if err != nil {
		t.Fatal(err)
	}
	if moved.Members["a"] == initial.Members["a"] || moved.Members["a"] == initial.Members["b"] {
		t.Fatalf("a busy remembered port was kept or took b's: %v vs %v", moved.Members, initial.Members)
	}
	if len(moved.Moved) != 1 || moved.Moved[0] != "a" {
		t.Fatalf("Moved %v", moved.Moved)
	}
	if moved.FrontPort != initial.FrontPort {
		t.Fatalf("front %d, want %d", moved.FrontPort, initial.FrontPort)
	}
	record := second.Record()
	if record.Members["a"] != moved.Members["a"] || record.Members["b"] != initial.Members["b"] {
		t.Fatalf("record %v", record.Members)
	}
	_ = second.Close()

	third := openWorktree(t, home, root, allFree)
	again, err := third.Allocate(context.Background(), Request{Members: []string{"a", "b"}})
	if err != nil {
		t.Fatal(err)
	}
	if again.Members["a"] != moved.Members["a"] || again.Members["b"] != initial.Members["b"] {
		t.Fatalf("free remembered ports moved: %v", again.Members)
	}
}

func TestAnExhaustedRangeFailsWithNoFreePort(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "a-remembered-port-is-kept-while-free", "an-exhausted-range-fails-with-no-free-port")
	home := t.TempDir()
	w := openWorktree(t, home, t.TempDir(), func(port int) bool { return port < MemberPortFirst })
	_, err := w.Allocate(context.Background(), Request{Members: []string{"a"}})
	var failure *Error
	if !errors.As(err, &failure) || failure.Code != CodeNoFreePort || failure.Member != "a" {
		t.Fatalf("err %v, want %s for a", err, CodeNoFreePort)
	}
	if _, err := os.Stat(w.Layout().RecordPath(w.Key())); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a failed allocation wrote a record: %v", err)
	}
	front := openWorktree(t, home, t.TempDir(), func(port int) bool { return port >= MemberPortFirst })
	_, err = front.Allocate(context.Background(), Request{Front: true})
	if !errors.As(err, &failure) || failure.Code != CodeNoFreePort {
		t.Fatalf("front err %v", err)
	}
}

func TestFrontPortStartsAt3000AndIsRemembered(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "the-front-port-is-chosen-once-and-remembered", "the-front-port-starts-at-3000-and-is-remembered")
	home := t.TempDir()
	rootA, rootB := t.TempDir(), t.TempDir()
	a := openWorktree(t, home, rootA, busy(3000))
	first, err := a.Allocate(context.Background(), Request{Front: true})
	if err != nil {
		t.Fatal(err)
	}
	if first.FrontPort != 3001 {
		t.Fatalf("front %d, want 3001", first.FrontPort)
	}
	b := openWorktree(t, home, rootB, allFree)
	second, err := b.Allocate(context.Background(), Request{Front: true})
	if err != nil {
		t.Fatal(err)
	}
	if second.FrontPort != 3000 {
		t.Fatalf("second worktree front %d, want 3000", second.FrontPort)
	}
	_ = a.Close()
	// The first worktree keeps 3001 although 3000 is free again, and 3000
	// stays with the second worktree's record.
	again := openWorktree(t, home, rootA, allFree)
	remembered, err := again.Allocate(context.Background(), Request{Front: true})
	if err != nil {
		t.Fatal(err)
	}
	if remembered.FrontPort != 3001 {
		t.Fatalf("remembered front %d, want 3001", remembered.FrontPort)
	}
}

func TestARecordWithoutItsRootFreesItsPorts(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "stale-records-are-collected", "a-record-without-its-root-frees-its-ports")
	home := t.TempDir()
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	old := openWorktree(t, home, gone, allFree)
	taken, err := old.Allocate(context.Background(), Request{Members: []string{"a"}, Front: true})
	if err != nil {
		t.Fatal(err)
	}
	goneKey := old.Key()
	_ = old.Close()
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	w := openWorktree(t, home, t.TempDir(), allFree)
	allocation, err := w.Allocate(context.Background(), Request{Members: []string{"a"}, Front: true})
	if err != nil {
		t.Fatal(err)
	}
	if allocation.Members["a"] != taken.Members["a"] || allocation.FrontPort != taken.FrontPort {
		t.Fatalf("stale ports stayed held: %v / %v", allocation, taken)
	}
	if len(allocation.Stale) != 1 || allocation.Stale[0] != goneKey {
		t.Fatalf("Stale %v", allocation.Stale)
	}
	record, err := ReadRecord(w.Layout().RecordPath(goneKey))
	if err != nil || !record.Stale {
		t.Fatalf("record %+v, %v: want it marked stale", record, err)
	}
}

func TestAStaleRecordIsCollectedUnderItsWorktreeLock(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "stale-records-are-collected", "a-stale-record-is-collected-under-its-worktree-lock")
	home := t.TempDir()
	parent := t.TempDir()
	gone := filepath.Join(parent, "gone")
	if err := os.Mkdir(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	old := openWorktree(t, home, gone, allFree)
	if _, err := old.Allocate(context.Background(), Request{Members: []string{"a"}}); err != nil {
		t.Fatal(err)
	}
	if err := old.Update(context.Background(), func(r *Record) { r.Databases = []string{"serve_x_a_main_00000000"} }); err != nil {
		t.Fatal(err)
	}
	key := old.Key()
	_ = old.Close()
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	w := openWorktree(t, home, t.TempDir(), allFree)
	allocation, err := w.Allocate(context.Background(), Request{Members: []string{"b"}})
	if err != nil {
		t.Fatal(err)
	}

	// While a run holds that worktree's lock, nothing is collected.
	holder, err := Open(home, gone, Options{})
	if err != nil {
		t.Fatal(err)
	}
	results := w.Collect(context.Background(), allocation.Stale, 30*time.Millisecond, nil)
	if len(results) != 1 || results[0].Removed || results[0].Err == nil {
		t.Fatalf("collected under a held lock: %+v", results)
	}
	_ = holder.Close()

	// Nothing to drop the kept databases with keeps the record.
	if kept := w.Collect(context.Background(), allocation.Stale, time.Second, nil); kept[0].Removed || kept[0].Err == nil {
		t.Fatalf("a record with databases was removed without a drop: %+v", kept)
	}

	// A failing drop keeps the record.
	failing := w.Collect(context.Background(), allocation.Stale, time.Second, func(context.Context, string, Record) error {
		return errors.New("server unreachable")
	})
	if failing[0].Removed || failing[0].Err == nil {
		t.Fatalf("a failed drop removed the record: %+v", failing)
	}

	var dropped []string
	results = w.Collect(context.Background(), allocation.Stale, time.Second, func(_ context.Context, droppedKey string, r Record) error {
		if droppedKey != key {
			t.Errorf("drop told key %q, want %q", droppedKey, key)
		}
		dropped = append(dropped, r.Databases...)
		return nil
	})
	if len(results) != 1 || !results[0].Removed || results[0].Err != nil || results[0].Key != key {
		t.Fatalf("results %+v", results)
	}
	if len(dropped) != 1 || dropped[0] != "serve_x_a_main_00000000" {
		t.Fatalf("dropped %v", dropped)
	}
	if _, err := os.Stat(w.Layout().RecordPath(key)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("record still there: %v", err)
	}
}

func TestARecreatedRootIsNotCollected(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "wt")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	old := openWorktree(t, home, root, allFree)
	if _, err := old.Allocate(context.Background(), Request{Members: []string{"a"}}); err != nil {
		t.Fatal(err)
	}
	_ = old.Close()
	_ = os.Remove(root)
	w := openWorktree(t, home, t.TempDir(), allFree)
	allocation, err := w.Allocate(context.Background(), Request{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	results := w.Collect(context.Background(), allocation.Stale, time.Second, func(context.Context, string, Record) error {
		t.Fatal("dropped the databases of a recreated worktree")
		return nil
	})
	if results[0].Removed {
		t.Fatal("removed the record of a recreated worktree")
	}
}

func TestAnUnreadableRecordHoldsNothingAndStays(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	layout := NewLayout(home)
	if err := os.MkdirAll(layout.WorktreesDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	future := layout.RecordPath("ffffffff")
	if err := os.WriteFile(future, []byte(`{"version":2,"members":{"a":`+itoa(PreferredMemberPort("a"))+`}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	w := openWorktree(t, home, t.TempDir(), allFree)
	allocation, err := w.Allocate(context.Background(), Request{Members: []string{"a"}})
	if err != nil {
		t.Fatal(err)
	}
	if allocation.Members["a"] != PreferredMemberPort("a") {
		t.Fatalf("allocated %d", allocation.Members["a"])
	}
	if _, err := os.Stat(future); err != nil {
		t.Fatalf("a record of another version was touched: %v", err)
	}
}

func TestARunKeepsThePortsItAlreadyGave(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	var given map[int]bool
	w := openWorktree(t, home, t.TempDir(), func(port int) bool { return !given[port] })
	first, err := w.Allocate(context.Background(), Request{Members: []string{"a"}, Front: true})
	if err != nil {
		t.Fatal(err)
	}
	// The run bound what it was given: those ports are busy now.
	given = map[int]bool{first.Members["a"]: true, first.FrontPort: true}
	second, err := w.Allocate(context.Background(), Request{Members: []string{"a", "b"}, Front: true})
	if err != nil {
		t.Fatal(err)
	}
	if second.Members["a"] != first.Members["a"] || second.FrontPort != first.FrontPort || len(second.Moved) != 0 {
		t.Fatalf("second allocation moved the run's own ports: %+v vs %+v", second, first)
	}
}

func TestASymlinkedRootSharesItsWorktreeKey(t *testing.T) {
	t.Parallel()
	home, root := t.TempDir(), t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	w := openWorktree(t, home, root, allFree)
	if _, err := Open(home, link, Options{}); !errors.Is(err, ErrSecondary) {
		t.Fatalf("a symlinked root opened a second primary run: %v", err)
	}
	if w.Root() != canonicalRoot(link) {
		t.Fatalf("root %q", w.Root())
	}
}
