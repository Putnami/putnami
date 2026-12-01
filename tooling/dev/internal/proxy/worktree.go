package proxy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"go.putnami.dev/sdk/extension/filelock"
)

// ErrSecondary is returned by Open when another run holds the worktree lock:
// the caller is a secondary run, which writes no record.
var ErrSecondary = errors.New("another run holds this worktree's serve lock")

const (
	defaultPollInterval   = 20 * time.Millisecond
	defaultCollectTimeout = 5 * time.Second
)

// Options tune a Worktree. The zero value is the production behavior.
type Options struct {
	// PortFree reports whether a port can be bound now. Nil uses PortFree.
	PortFree func(port int) bool
	// PollInterval is the cadence at which a busy lock is tried again.
	PollInterval time.Duration
}

// Worktree is the primary run of one worktree: it holds the worktree lock
// until Close, or until the process ends.
type Worktree struct {
	layout Layout
	root   string
	key    string
	lock   *filelock.Lock
	opts   Options

	mu     sync.Mutex
	record Record
	// given are the ports earlier allocations of this run chose: the run may
	// have bound them, so they are kept without a check that they are free.
	given map[int]bool
}

// Open takes the worktree lock of root under the Putnami home. A lock another
// run holds answers ErrSecondary. root is the worktree's root directory; its
// symbolic links are resolved before it is keyed and recorded.
func Open(home, root string, opts Options) (*Worktree, error) {
	if opts.PortFree == nil {
		opts.PortFree = PortFree
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = defaultPollInterval
	}
	root = canonicalRoot(root)
	layout := NewLayout(home)
	if err := os.MkdirAll(layout.WorktreesDir(), 0o700); err != nil {
		return nil, newError(CodeRecordFailed, "", "create the serve state directory", err)
	}
	key := WorktreeKey(root)
	lock, err := filelock.Acquire(layout.LockPath(key), true, true)
	if errors.Is(err, filelock.ErrBusy) {
		return nil, ErrSecondary
	}
	if err != nil {
		return nil, newError(CodeRecordFailed, "", "take the worktree lock", err)
	}
	return &Worktree{layout: layout, root: root, key: key, lock: lock, opts: opts}, nil
}

// canonicalRoot is root made absolute and cleaned, with its symbolic links
// resolved when it exists, so one worktree reached by two paths has one key.
// Letter case is kept as given: a caller on a case-insensitive volume passes
// the root as the file system spells it.
func canonicalRoot(root string) string {
	if absolute, err := filepath.Abs(root); err == nil {
		root = absolute
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(root)
}

// Key is the worktree's record key.
func (w *Worktree) Key() string { return w.key }

// Root is the worktree's root.
func (w *Worktree) Root() string { return w.root }

// Layout names the serve state files this worktree uses.
func (w *Worktree) Layout() Layout { return w.layout }

// Record is a copy of the record this run last wrote, empty before the first
// Allocate.
func (w *Worktree) Record() Record {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.record.clone()
}

// Close releases the worktree lock. The record stays: it remembers the ports
// for the next run.
func (w *Worktree) Close() error {
	return w.lock.Release()
}

// Request names what one allocation chooses.
type Request struct {
	// Members are the project ids that need a member port.
	Members []string
	// Keep are project ids among Members whose remembered port stays theirs
	// while it is busy, unless another record holds it: an excluded project
	// that the developer runs on its address keeps that address.
	Keep []string
	// Front asks for the worktree's front port.
	Front bool
}

// Allocation is what one allocation chose.
type Allocation struct {
	// FrontPort is the front port, 0 when the request asked for none.
	FrontPort int
	// Members maps each requested project id to its member port.
	Members map[string]int
	// Moved lists the requested project ids whose remembered port was busy or
	// held and was replaced, sorted.
	Moved []string
	// Stale lists the keys of the records found stale, sorted: pass them to
	// Collect once the run is up.
	Stale []string
}

// Allocate takes the machine allocation lock, reads every record, chooses the
// ports of the request and writes this worktree's record, replaced
// atomically, in one step. A record whose worktree root no longer exists is
// marked stale there, and its ports are free again. The ports this
// worktree's record remembers for members the request does not name stay
// held, and a port an earlier Allocate of this run gave is kept although the
// run may have bound it. A range with no port left answers CodeNoFreePort and
// writes nothing.
func (w *Worktree) Allocate(ctx context.Context, req Request) (Allocation, error) {
	var result Allocation
	err := w.withAllocationLock(ctx, func() error {
		held, stale, err := w.scanRecords()
		if err != nil {
			return err
		}
		own, err := w.readOwnRecord()
		if err != nil {
			return err
		}
		allocation, record, err := w.choose(req, own, held)
		if err != nil {
			return err
		}
		allocation.Stale = stale
		if err := writeRecord(w.layout.RecordPath(w.key), record); err != nil {
			return newError(CodeRecordFailed, "", "write the worktree record", err)
		}
		w.mu.Lock()
		w.record = record.clone()
		if w.given == nil {
			w.given = map[int]bool{}
		}
		for _, port := range allocation.Members {
			w.given[port] = true
		}
		if allocation.FrontPort != 0 {
			w.given[allocation.FrontPort] = true
		}
		w.mu.Unlock()
		result = allocation
		return nil
	})
	return result, err
}

// Forget drops port from the ports this run was given, so the next Allocate
// checks it again before it keeps it: a listener that could not bind its
// port, or one the run closed, hands it back.
func (w *Worktree) Forget(port int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.given, port)
}

// Update applies change to this worktree's record and writes it under the
// allocation lock. It records what the run keeps, such as its databases.
func (w *Worktree) Update(ctx context.Context, change func(*Record)) error {
	return w.withAllocationLock(ctx, func() error {
		own, err := w.readOwnRecord()
		if err != nil {
			return err
		}
		change(&own)
		own.Root = w.root
		own.Stale = false
		if err := writeRecord(w.layout.RecordPath(w.key), own); err != nil {
			return newError(CodeRecordFailed, "", "write the worktree record", err)
		}
		w.mu.Lock()
		w.record = own.clone()
		w.mu.Unlock()
		return nil
	})
}

// scanRecords reads every other record: the ports the live ones hold, and the
// keys of the stale ones, marking stale each record whose root is gone.
func (w *Worktree) scanRecords() (map[int]bool, []string, error) {
	// Every record is written under the allocation lock this step holds, so
	// a temporary file found now is what a write a crash interrupted left.
	removeTemporaryRecords(w.layout.WorktreesDir())
	keys, err := recordKeys(w.layout.WorktreesDir())
	if err != nil {
		return nil, nil, newError(CodeRecordFailed, "", "list the worktree records", err)
	}
	held := map[int]bool{}
	var stale []string
	for _, key := range keys {
		if key == w.key {
			continue
		}
		path := w.layout.RecordPath(key)
		record, err := ReadRecord(path)
		if err != nil {
			continue
		}
		if !record.Stale && !rootExists(record.Root) {
			record.Stale = true
			if err := writeRecord(path, record); err != nil {
				return nil, nil, newError(CodeRecordFailed, "", "mark the record "+key+" stale", err)
			}
		}
		if record.Stale {
			stale = append(stale, key)
			continue
		}
		for _, port := range record.ports() {
			held[port] = true
		}
	}
	return held, stale, nil
}

// readOwnRecord reads this worktree's record, or a new one. A record another
// root wrote under the same key, or one this package cannot read, is replaced.
func (w *Worktree) readOwnRecord() (Record, error) {
	record, err := ReadRecord(w.layout.RecordPath(w.key))
	switch {
	case err == nil && filepath.Clean(record.Root) == w.root:
		record.Stale = false
		return record, nil
	case err == nil, errors.Is(err, errUnsupportedRecord), errors.Is(err, fs.ErrNotExist):
		return Record{Version: RecordVersion, Root: w.root, Members: map[string]int{}, Databases: []string{}}, nil
	default:
		return Record{}, newError(CodeRecordFailed, "", "read the worktree record", err)
	}
}

// choose picks the ports of req given the ports other records hold and this
// worktree's own record, and returns the record to write.
func (w *Worktree) choose(req Request, own Record, others map[int]bool) (Allocation, Record, error) {
	record := own.clone()
	record.Version = RecordVersion
	record.Root = w.root
	record.Stale = false
	allocation := Allocation{Members: map[string]int{}}
	given := map[int]bool{}

	// Every port this worktree remembers stays held from the search, so a
	// member never takes another member's remembered address.
	ownHeld := map[int]bool{}
	for _, port := range own.ports() {
		ownHeld[port] = true
	}
	takenElsewhere := func(port int) bool { return others[port] || given[port] }
	w.mu.Lock()
	ownGiven := maps.Clone(w.given)
	w.mu.Unlock()
	keepable := func(port int) bool {
		return !takenElsewhere(port) && (ownGiven[port] || w.opts.PortFree(port))
	}
	searchable := func(port int) bool {
		return !others[port] && !ownHeld[port] && !given[port] && w.opts.PortFree(port)
	}

	members := slices.Clone(req.Members)
	slices.Sort(members)
	members = slices.Compact(members)
	kept := map[string]bool{}
	for _, id := range req.Keep {
		kept[id] = true
	}

	var pending []string
	for _, id := range members {
		port, remembered := own.Members[id]
		if remembered && inMemberRange(port) && (keepable(port) || (kept[id] && !takenElsewhere(port))) {
			allocation.Members[id] = port
			given[port] = true
			continue
		}
		if remembered {
			allocation.Moved = append(allocation.Moved, id)
		}
		pending = append(pending, id)
	}
	for _, id := range pending {
		chosen := 0
		for port := range memberCandidates(PreferredMemberPort(id)) {
			if searchable(port) {
				chosen = port
				break
			}
		}
		if chosen == 0 {
			return Allocation{}, Record{}, newError(CodeNoFreePort, id,
				fmt.Sprintf("no free member port in %d-%d", MemberPortFirst, MemberPortFirst+MemberPortCount-1), nil)
		}
		allocation.Members[id] = chosen
		given[chosen] = true
	}

	if req.Front {
		port := own.FrontPort
		if !(inFrontRange(port) && keepable(port)) {
			port = 0
			for candidate := range frontCandidates {
				if searchable(candidate) {
					port = candidate
					break
				}
			}
			if port == 0 {
				return Allocation{}, Record{}, newError(CodeNoFreePort, "",
					fmt.Sprintf("no free front port in %d-%d", FrontPortFirst, FrontPortLast), nil)
			}
		}
		allocation.FrontPort = port
		given[port] = true
		record.FrontPort = port
	}

	for id, port := range allocation.Members {
		record.Members[id] = port
	}
	return allocation, record, nil
}

func inMemberRange(port int) bool {
	return port >= MemberPortFirst && port < MemberPortFirst+MemberPortCount
}

func inFrontRange(port int) bool {
	return port >= FrontPortFirst && port <= FrontPortLast
}

// withAllocationLock runs step while this process holds the machine
// allocation lock, waiting for it as long as ctx allows.
func (w *Worktree) withAllocationLock(ctx context.Context, step func() error) error {
	lock, err := acquireWaiting(ctx, w.layout.AllocateLock(), w.opts.PollInterval)
	if err != nil {
		return newError(CodeRecordFailed, "", "take the allocation lock", err)
	}
	defer func() { _ = lock.Release() }()
	return step()
}

// acquireWaiting takes an exclusive lock on path, trying again every poll
// until ctx ends.
func acquireWaiting(ctx context.Context, path string, poll time.Duration) (*filelock.Lock, error) {
	for {
		lock, err := filelock.Acquire(path, true, true)
		if err == nil {
			return lock, nil
		}
		if !errors.Is(err, filelock.ErrBusy) {
			return nil, err
		}
		timer := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
