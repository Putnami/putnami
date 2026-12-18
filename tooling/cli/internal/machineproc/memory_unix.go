//go:build linux || darwin

package machineproc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"go.putnami.dev/sdk/extension/gitread"
	"go.putnami.dev/tooling/cli/internal/git"
	"go.putnami.dev/tooling/cli/internal/lockfile"
)

// The worker's memory of the last run it served per worktree, and whether a
// request could be answered from it. The worker decides;
// the engine answers each of its runs of a request decided answerable from
// what the held run's engine run at the same position loaded and planned
// (RunMemory, engine.HeldRuns), and the scheduler each plan from the record
// the held run's plan left (scheduler.HeldRuns). Either one computes what it
// holds nothing for.

// memorySyncTimeout bounds the sync point a decision waits for.
const memorySyncTimeout = 2 * time.Second

// lastMemoryName records the worker's last decision on a request it served,
// and lastSettleName on its last settling run; `putnami machine status` shows
// both.
const (
	lastMemoryName = "last-memory.json"
	lastSettleName = "last-settle.json"
)

// heldRun is what a worker keeps of the last run it served in a worktree.
type heldRun struct {
	request string
	seq     uint64
	witness map[string]string
	// lock is the workspace lock as the decision read it, nil when absent
	// or unreadable: the lock the held run loaded and planned on.
	lock []byte
	// plans are the records the run's plans left the scheduler to answer the
	// next request with, in the order the run executed them; nil when one of
	// them left none.
	plans []any
	// runs are what the run's engine runs computed before they executed, in
	// order; nil when one of them left nothing or plans is nil.
	runs []heldEngineRun
	// dispatch is what the run's App.Run loaded before it dispatched, or nil
	// (TakeDispatch).
	dispatch any
}

// heldEngineRun is what an engine run computed before it executed: its
// workspace, extensions, selection and plan (engine.HeldRuns), and the
// position of the plan it handed the scheduler, whose record answers it.
type heldEngineRun struct {
	record any
	plan   int
}

var memory = struct {
	sync.Mutex
	watcher *Watcher
	failed  bool
	watched map[string]bool
	held    map[string]*heldRun
	gitDirs map[string][]string
	// gitLayout is, per worktree gitDirs read, the layout the in-process
	// listing of its index reads.
	gitLayout map[string]gitLayout
	// gitConfig is, per worktree, the files of Git's configuration a run's
	// Git reads, listed under the stats memo holds (gitConfigFiles).
	gitConfig map[string]*gitConfigMemo
	// run is the memory of the run the worker serves now.
	run runMemory
	// withdrawn is why the worker last withdrew every run it held once a
	// run returned, until it holds one again.
	withdrawn string
	// unsettled is, per worktree, the request whose settling run ended not
	// kept, and not stopped by a request: the worker does not settle that
	// request again until it holds a run of the worktree.
	unsettled map[string]string
	// reusedPlans is, per worktree, the fingerprint of the plan the last
	// request took from the held run on a changed tree (Planned), until the
	// next request that is not a settling run.
	reusedPlans map[string]string
}{reusedPlans: map[string]string{}, watched: map[string]bool{}, held: map[string]*heldRun{}, gitDirs: map[string][]string{}, gitLayout: map[string]gitLayout{}, gitConfig: map[string]*gitConfigMemo{}, unsettled: map[string]string{}}

// runMemory is what the scheduler reads and leaves during the run the worker
// serves: the records the held run's plans left, offered to the run's plans
// in order when the worker decided it answerable, and the records its own
// plans leave. It is armed only for a run that may be kept.
type runMemory struct {
	armed bool
	root  string
	// offered are the held run's records; nil unless the run is answerable.
	offered []any
	// taken counts the plans that asked for a record.
	taken int
	// plans are the records the run's plans left; partial says one plan left
	// none, or ran in another workspace, so the run holds none.
	plans   []any
	partial bool
	// answered and computed count the plans answered from a record and the
	// plans that ran; planAnswered says it of each plan, in order.
	answered, computed int
	planAnswered       []bool
	// check is the state the decision took, which an engine run takes again
	// before it skips loading and planning; nil unless the run is answerable.
	check *memoryCheck
	// offeredRuns are what the held run's engine runs computed; nil unless
	// the run is answerable.
	offeredRuns []heldEngineRun
	// runsTaken counts the engine runs that asked, and runPlan is the
	// position of the plan the current one hands the scheduler.
	runsTaken, runPlan int
	// runs are what the run's engine runs computed; runsPartial says one of
	// them left nothing, or its plan was not answered from a record.
	runs        []heldEngineRun
	runsPartial bool
	// skipped and planned count the engine runs answered from what the held
	// run computed and those that loaded and planned.
	skipped, planned int
	// refused says why a plan the held run's record matched was not answered
	// from it: an entry a task of the held run was served from moved since.
	refused string
	// reused counts, per step an engine run may take from the held run rather
	// than compute ("versions", "finalizers"), the engine runs that took it
	// and those that computed it (Reused).
	reused map[string]*reuseCount
	// offeredDispatch is what the held run's App.Run loaded before it
	// dispatched; nil unless the run is answerable. dispatch is what this
	// run's App.Run loaded, and dispatchHeld says it took the offered one.
	offeredDispatch, dispatch any
	dispatchHeld              bool
	// sampled counts the input record's sampled answers of the run the
	// worker collected again once the run returned, in sampledTime, and
	// withdrawn names the first that differed (checkSamples).
	sampled     int
	sampledTime time.Duration
	withdrawn   string
	// settling says the run is the worker's own settling run (settle_unix.go).
	settling bool
	// shaped and unshaped count the engine runs that had the shape of a held
	// run, with no hook, and those that had not (Settleable).
	shaped, unshaped int
	// jobCommand says App.Run ran the request as a job command, and nothing
	// else (MarkJobCommand).
	jobCommand bool
	// changedOffered are the held run's records, and changed the paths of the
	// worktree that changed since it, outside .putnami, sorted, absolute: what
	// the run's plans are offered on a changed tree (TakeChanged). Both are
	// nil unless the decision found the tree changed and nothing else moved.
	changedOffered []any
	changed        []string
	// changedLock is the lock the held run planned on, offered with changed
	// when the lock is among them (ChangedLock). storeMoved says a directory
	// of the Putnami home that holds toolchains moved since the held run, as
	// an install of a moved pin moves it (ToolchainStoreMoved).
	changedLock []byte
	storeMoved  bool
	// changedRuns and changedDispatch are what the held run's engine runs
	// and App.Run computed, offered on a changed tree with changed: the
	// engine and App.Run take them only when no changed path reaches what
	// they read (engine.HeldChanged, cli.takeHeldDispatch).
	changedRuns     []heldEngineRun
	changedDispatch any
	// replanned is why the first engine run offered the held run on a
	// changed tree loaded and planned (Replanned).
	replanned string
	// dispatchKept says App.Run handed the worker what it loaded or took
	// (KeepDispatch): it ran a job command.
	dispatchKept bool
	// lookups are the tasks the run's plans looked up in the store (Looked).
	lookups int
	// reprobed are the providers the probe asked again on a changed tree
	// (Reprobed).
	reprobed []string
	// reloaded counts the project configurations an engine run read again on
	// a changed tree, and replannedProjects, unitsComputed and unitsReused
	// what its plan computed again and took from the held run (Reloaded).
	reloaded                   int
	replannedProjects          []string
	unitsComputed, unitsReused int
	// unentered are the directories of the worktree the watcher does not
	// enter (Watcher.Skipped), which a changed tree weighs as changed
	// anywhere.
	unentered []string
	// answeredTasks and keyedTasks count the tasks the run's plans answered
	// from a record on a changed tree and those they keyed (Partial).
	answeredTasks, keyedTasks int
	// digests and reads are what the run's file index answered and read
	// (FileReads).
	digests, reads int
	// seeded are the build stamps the run's first plan wrote before it keyed
	// anything, with the SHA-256 of the bytes each left (SeededStamps);
	// seededLate says a later plan wrote one, after the run keyed tasks.
	seeded     map[string]string
	seededLate bool
	// settleHeld says the worker settles the run although it held it, and
	// heldWhole that it held the run's plans and engine runs whole
	// (afterRun).
	settleHeld, heldWhole bool
}

// reuseCount is how many engine runs of a run took a step from the held run,
// and how many computed it.
type reuseCount struct{ held, computed int }

// allHeld says every engine run that reached the step took it from the held
// run, and at least one did.
func (r *runMemory) allHeld(step string) bool {
	c := r.reused[step]
	return c != nil && c.held > 0 && c.computed == 0
}

// memoryCheck is the state a decision took before the run: the journal
// sequence after the sync point and the witnesses of what the journal does
// not see.
type memoryCheck struct {
	root    string
	request string
	seq     uint64
	witness map[string]string
	started time.Time
	// lock is the workspace lock as the decision read it (heldRun.lock).
	lock []byte
}

// TakeChanged returns, for the plan Take was last called for, the record the
// held run's plan at the same position left, the paths of the worktree that
// changed since the held run and the directories its watcher does not enter, for a run the decision found on a changed
// tree with nothing else moved (scheduler.ChangedTree); nil once a plan of the
// run was computed, and once anything changed after the decision, which
// withdraws everything the held run offers the run (recheck). The scheduler
// decides which tasks those paths reach.
func (RunMemory) TakeChanged(root string) (any, []string, []string) {
	memory.Lock()
	r := &memory.run
	i := r.taken - 1
	if !r.armed || !sameRoot(r.root, root) || r.check == nil || r.computed > 0 ||
		i < 0 || i >= len(r.changedOffered) || len(r.changed) == 0 {
		memory.Unlock()
		return nil, nil, nil
	}
	offered, changed, skipped, check, w := r.changedOffered[i], slices.Clone(r.changed), slices.Clone(r.unentered), r.check, memory.watcher
	memory.Unlock()
	if !recheck(root, w, check) {
		return nil, nil, nil
	}
	return offered, changed, skipped
}

// Partial records how many tasks a plan of the run on a changed tree answered
// from the held record and how many it keyed, or why it answered none.
func (RunMemory) Partial(root string, answered, keyed int, reason string) {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	if !r.armed || !sameRoot(r.root, root) {
		return
	}
	r.answeredTasks += answered
	r.keyedTasks += keyed
	if reason != "" && r.refused == "" {
		r.refused = "the changed tree was computed whole: " + reason
	}
}

// FileReads records what an engine run's file index answered from its record
// and what it read, for the decision `putnami machine status` shows.
func (RunMemory) FileReads(root string, digests, reads int) {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	if !r.armed || !sameRoot(r.root, root) {
		return
	}
	r.digests += digests
	r.reads += reads
}

// RunMemory is the worker's memory as the engine and the scheduler read it
// (engine.HeldRuns, scheduler.HeldRuns): main installs it in a worker, never
// elsewhere.
type RunMemory struct{}

// Take returns the record the held run left for the next plan of the run in
// root, or nil: for a run not decided answerable, past the plans the held run
// executed, once a plan of the run was computed, after which the held records
// no longer describe what the run left on disk, and once anything the
// decision witnessed moved since it was taken, which withdraws everything the
// held run offers the run (recheck). A plan's record matches by its jobs
// alone, so it answers only a run whose world is still the decision's.
func (RunMemory) Take(root string) any {
	memory.Lock()
	r := &memory.run
	if !r.armed || !sameRoot(r.root, root) {
		memory.Unlock()
		return nil
	}
	i := r.taken
	r.taken++
	if r.computed > 0 || i >= len(r.offered) || r.check == nil {
		memory.Unlock()
		return nil
	}
	offered, check, w := r.offered[i], r.check, memory.watcher
	memory.Unlock()
	if !recheck(root, w, check) {
		return nil
	}
	return offered
}

// Keep records what a plan of the run left, and whether it was answered.
func (RunMemory) Keep(root string, record any, answered bool) {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	if !r.armed {
		return
	}
	if record == nil || !sameRoot(r.root, root) {
		r.partial = true
	}
	r.plans = append(r.plans, record)
	r.planAnswered = append(r.planAnswered, answered)
	if answered {
		r.answered++
	} else {
		r.computed++
	}
}

// Refused records why the record Take returned answered no plan of the run:
// the scheduler found that an entry a task of the held run was served from
// moved since. The decision records the first reason.
func (RunMemory) Refused(root, reason string) {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	if r.armed && sameRoot(r.root, root) && r.refused == "" {
		r.refused = reason
	}
}

// TakeRun returns what the held run's engine run at the same position
// computed before it executed, for the next engine run of the run in root, or
// nil: for a run not decided answerable, past the engine runs the held run
// made, when the plan this one would hand the scheduler is not the one whose
// record the held run paired with it, once anything of the run was computed,
// and when anything the decision witnessed moved since it was taken. What ran
// in this process before the engine, a first-use bootstrap or a before-hook,
// can write the worktree or move Git, and the engine then loads and plans what
// is there.
func (RunMemory) TakeRun(root string) any {
	return offerRun(root, true)
}

// TakeChangedRun returns, for the engine run TakeRun was last called for in
// root, what the held run's engine run at the same position computed, and the
// paths of the worktree that changed since the held run, for a run the
// decision found on a changed tree with nothing else moved; nil under the
// conditions TakeRun has, and once anything changed after the decision. The
// engine takes it only when no changed path reaches what its phases 1 to 3
// read (engine.HeldChanged).
func (RunMemory) TakeChangedRun(root string) (any, []string) {
	memory.Lock()
	r := &memory.run
	i, plan := r.runsTaken-1, r.runPlan
	if !r.armed || !sameRoot(r.root, root) || r.check == nil || r.computed > 0 || r.planned > 0 ||
		len(r.changed) == 0 || i < 0 || i >= len(r.changedRuns) || r.changedRuns[i].plan != plan || r.taken != plan {
		memory.Unlock()
		return nil, nil
	}
	offered, changed, check, w := r.changedRuns[i].record, slices.Clone(r.changed), r.check, memory.watcher
	memory.Unlock()
	if !recheck(root, w, check) {
		return nil, nil
	}
	if moved := movedRecord(offered); moved != "" {
		withdraw(root, "a file the held run's discovery read moved: "+moved)
		return nil, nil
	}
	return offered, changed
}

// Replanned records why an engine run of the run in root, offered the held
// run on a changed tree, loaded and planned: the first reason is kept.
func (RunMemory) Replanned(root, reason string) {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	if r.armed && sameRoot(r.root, root) && r.replanned == "" {
		r.replanned = reason
	}
}

// Planned hands the worker the fingerprint of the plan an engine run of the
// run in root handed the scheduler (engine.HeldPlanning): taken from the held
// run on a changed tree (reused), or computed. The worker keeps the
// fingerprint of a reused plan, whether or not it keeps the run, until the
// next request; the settling run that follows plans the tree itself, and a
// plan of it whose fingerprint differs means a read the reach rule does not
// name moved the plan: nothing the worker holds is trusted then.
func (RunMemory) Planned(root, fingerprint string, reused bool) {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	if !r.armed || !sameRoot(r.root, root) {
		return
	}
	if reused {
		memory.reusedPlans[r.root] = fingerprint
		return
	}
	held, ok := memory.reusedPlans[r.root]
	if !ok || !r.settling {
		return
	}
	delete(memory.reusedPlans, r.root)
	if held != fingerprint && r.withdrawn == "" {
		r.withdrawn = "the plan a run took from the held run on a changed tree differs from the plan of the tree"
	}
}

// Reprobed records the providers the probe asked again on a changed tree
// before an engine run of the run in root took the held phases.
func (RunMemory) Reprobed(root string, providers []string) {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	if r.armed && sameRoot(r.root, root) {
		r.reprobed = append(r.reprobed, providers...)
	}
}

// Reloaded records that an engine run of the run in root read configurations
// changed project configurations again on a changed tree, and planned again
// the units of the projects computed, unitsComputed in all, taking
// unitsReused units from the held run (engine.HeldReloading).
func (RunMemory) Reloaded(root string, configurations int, computed []string, unitsComputed, unitsReused int) {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	if r.armed && sameRoot(r.root, root) {
		r.reloaded += configurations
		r.replannedProjects = append(r.replannedProjects, computed...)
		r.unitsComputed += unitsComputed
		r.unitsReused += unitsReused
	}
}

// Looked records how many tasks a plan of the run looked up in the store
// (scheduler.HeldCounting).
func (RunMemory) Looked(root string, lookups int) {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	if r.armed && sameRoot(r.root, root) {
		r.lookups += lookups
	}
}

// PeekRun returns what TakeRun would return for the next engine run of the
// run in root, under the same conditions and after the same check of what the
// decision witnessed, without taking it: the engine run that asks it before
// its hooks, for the version snapshot the held run read, still takes once its
// hooks ran.
func (RunMemory) PeekRun(root string) any {
	return offerRun(root, false)
}

// Reused records whether an engine run of the run in root took step from what
// the held run computed (held) or computed it.
func (RunMemory) Reused(root, step string, held bool) {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	if !r.armed || !sameRoot(r.root, root) {
		return
	}
	if r.reused == nil {
		r.reused = map[string]*reuseCount{}
	}
	c := r.reused[step]
	if c == nil {
		c = &reuseCount{}
		r.reused[step] = c
	}
	if held {
		c.held++
	} else {
		c.computed++
	}
}

// Settling says whether the run in root is the worker's settling run: its
// engine records and reports nothing, and its scheduler executes no task
// (engine.HeldSettling, scheduler.Settling).
func (RunMemory) Settling(root string) bool {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	return r.armed && r.settling && sameRoot(r.root, root)
}

// Settleable records whether an engine run of the run in root had the shape
// of a held run, with no hook: only a request whose every engine run had it
// is settled.
func (RunMemory) Settleable(root string, ok bool) {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	if !r.armed {
		return
	}
	if ok && sameRoot(r.root, root) {
		r.shaped++
	} else {
		r.unshaped++
	}
}

// readLock is the workspace lock of root, or nil when it is absent or cannot
// be read.
func readLock(root string) []byte {
	data, err := os.ReadFile(filepath.Join(root, lockfile.LockFilename))
	if err != nil {
		return nil
	}
	return data
}

// ChangedLock returns, for a run in root offered the held run on a changed
// tree, the workspace lock the held run loaded and planned on, read when the
// worker decided that run; ok is false when the run is offered no changed
// tree, the lock is not among the changed paths, or the held run's lock was
// absent or unreadable. A lock read now is compared with it
// (lockfile.CompareForHost): the journal named the lock, so it moved since.
func (RunMemory) ChangedLock(root string) (lock []byte, ok bool) {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	if !r.armed || !sameRoot(r.root, root) || r.changedLock == nil ||
		!slices.Contains(r.changed, filepath.Join(r.root, lockfile.LockFilename)) {
		return nil, false
	}
	return r.changedLock, true
}

// ToolchainStoreMoved says whether, for a run in root offered the held run on
// a changed tree whose lock change moved toolchain pins at most, a directory
// of the Putnami home that holds toolchains moved since the held run: a
// toolchain the held run resolved unavailable may resolve now, so the engine
// resolves every toolchain of the held extensions again.
func (RunMemory) ToolchainStoreMoved(root string) bool {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	return r.armed && sameRoot(r.root, root) && r.storeMoved
}

// storeWitnesses are the directories of the Putnami home that hold
// toolchains, which an install of a toolchain pin writes. The artifact
// store's blobs, which hold prepared extension runtimes too, are not among
// them.
func storeWitnesses() map[string]bool {
	store := map[string]bool{}
	for _, home := range putnamiHomes() {
		store[filepath.Join(home, "toolchains")] = true
		store[filepath.Join(home, "tools")] = true
	}
	return store
}

// storeDirectories are the directories of the Putnami homes that hold
// toolchains and tools, and each directory directly in them: an install adds
// a release under toolchains/<identity>/, which moves that directory, and
// the toolchains directory only for an identity it holds no release of yet.
func storeDirectories() []string {
	var dirs []string
	for store := range storeWitnesses() {
		dirs = append(dirs, store)
		entries, err := os.ReadDir(store)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			// A directory an identity reaches through a link holds its
			// releases in the link's target, which storeWitness reads.
			if entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 {
				dirs = append(dirs, filepath.Join(store, entry.Name()))
			}
		}
	}
	sort.Strings(dirs)
	return dirs
}

// storeWitness is the witness of a directory storeDirectories names: its own
// stat, and, through a symbolic link, the stat of what the link leads to,
// with the same fields, its inode and change time included, which an install
// into the link's target moves while the link stays put, even one that
// restores the target's modification time or replaces it by a rename. A
// link that leads nowhere is witnessed so, without failing.
func storeWitness(path string) string {
	witness := statWitness(path)
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&fs.ModeSymlink == 0 {
		return witness
	}
	target, ok := TargetSigOf(path)
	if !ok {
		return witness + " -> dangling"
	}
	return witness + " -> " + sigString(target)
}

// isStoreWitness says whether path is a directory storeDirectories names, or
// one it would name once created.
func isStoreWitness(store map[string]bool, path string) bool {
	return store[path] || store[filepath.Dir(path)]
}

// putnamiHomes are the Putnami homes a run reads from: .putnami under the
// user's home, and PUTNAMI_HOME when set elsewhere, where
// toolchain.PutnamiHome reads toolchains and tools from.
func putnamiHomes() []string {
	var homes []string
	if home, err := os.UserHomeDir(); err == nil {
		homes = append(homes, filepath.Join(home, ".putnami"))
	}
	if root := strings.TrimSpace(os.Getenv("PUTNAMI_HOME")); root != "" && !slices.Contains(homes, filepath.Clean(root)) {
		homes = append(homes, filepath.Clean(root))
	}
	return homes
}

// onlyStoreMoved says whether every witness that moved between held and now
// is a directory of storeWitnesses, and one did.
func onlyStoreMoved(held, now map[string]string) bool {
	store := storeWitnesses()
	moved := false
	for path, sig := range held {
		if now[path] != sig {
			if !isStoreWitness(store, path) {
				return false
			}
			moved = true
		}
	}
	for path := range now {
		if _, ok := held[path]; !ok {
			if !isStoreWitness(store, path) {
				return false
			}
			moved = true
		}
	}
	return moved
}

// Aside runs fn, a step of the run the worker serves in which no held run
// takes part, with the run's memory set aside: the first-use install App.Run
// runs before it dispatches, after a change of the lock. Its engine runs and
// plans take no position among the held run's, and leave the run nothing to
// hold. What fn writes in the worktree, the journal names, and the run's
// next check withdraws what the held run offers.
func Aside(fn func()) {
	memory.Lock()
	saved := memory.run
	memory.run = runMemory{}
	memory.Unlock()
	defer func() {
		memory.Lock()
		memory.run = saved
		memory.Unlock()
	}()
	fn()
}

// SeededStamps records the build stamps a plan of the run in root wrote
// before it keyed anything (scheduler.HeldStamps), with the SHA-256 of the
// bytes each left. Only the first plan's are the run's own writes in keep:
// a later plan writes its stamps after the plans before it keyed tasks, which
// may read them.
func (RunMemory) SeededStamps(root string, stamps map[string]string) {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	if !r.armed || !sameRoot(r.root, root) {
		return
	}
	if r.taken > 1 {
		r.seededLate = true
		return
	}
	if r.seeded == nil {
		r.seeded = make(map[string]string, len(stamps))
	}
	maps.Copy(r.seeded, stamps)
}

// MarkJobCommand records that App.Run runs the request the worker serves as
// a job command (`build`, `test`, `lint`, ...): only such a request is
// settled, never a structured or extension command, whose effects no
// settling run's guard covers.
func MarkJobCommand() {
	memory.Lock()
	defer memory.Unlock()
	if memory.run.armed {
		memory.run.jobCommand = true
	}
}

// Settling says whether this process runs a settling run now: App.Run then
// collects no telemetry and runs no first-use install.
func Settling() bool {
	memory.Lock()
	defer memory.Unlock()
	return memory.run.armed && memory.run.settling
}

// Witness is the stat of path as the decision's witnesses hold it: an engine
// run that may be held takes it of each path its discovery probes for an
// extension, before discovery reads it (engine.HeldRuns).
func (RunMemory) Witness(path string) string { return statWitness(path) }

// offerRun is TakeRun, which takes the engine run's position when take is set,
// and PeekRun, which does not. What the held engine run computed is offered
// only while nothing the decision witnessed moved (recheck) and every file
// its discovery read holds the stat it was read with (movedRecord); either
// that moved withdraws everything the held run offers the run, as a moved
// manifest of the held dispatch does.
func offerRun(root string, take bool) any {
	memory.Lock()
	r := &memory.run
	if !r.armed || !sameRoot(r.root, root) {
		memory.Unlock()
		return nil
	}
	i, plan := r.runsTaken, len(r.plans)
	if take {
		r.runsTaken++
		r.runPlan = plan
	}
	if r.check == nil || r.computed > 0 || r.planned > 0 || i >= len(r.offeredRuns) ||
		r.offeredRuns[i].plan != plan || r.taken != plan {
		memory.Unlock()
		return nil
	}
	offered, check, w := r.offeredRuns[i].record, r.check, memory.watcher
	memory.Unlock()
	if !recheck(root, w, check) {
		return nil
	}
	if moved := movedRecord(offered); moved != "" {
		withdraw(root, "a file the held run's discovery read moved: "+moved)
		return nil
	}
	return offered
}

// witnessed is a record the worker holds that carries witnesses of its own:
// the stats of the files it read that the worktree's journal does not see and
// the decision's witnesses do not cover, taken as it read them (Witness). The
// engine's record of an engine run carries those of the extension manifests
// and roots its discovery read, and App.Run's held dispatch those of the
// manifests its discovery read.
type witnessed interface{ Witnesses() map[string]string }

// movedRecord names the first file record read whose stat moved since, in
// path order, or "".
func movedRecord(record any) string {
	w, ok := record.(witnessed)
	if !ok {
		return ""
	}
	held := w.Witnesses()
	paths := make([]string, 0, len(held))
	for path := range held {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		if statWitness(path) != held[path] {
			return path
		}
	}
	return ""
}

// heldMoved names the first file a record of held read whose stat moved
// since, or "": its dispatch's, then its engine runs' in order.
func heldMoved(held *heldRun) string {
	if moved := movedRecord(held.dispatch); moved != "" {
		return moved
	}
	for _, run := range held.runs {
		if moved := movedRecord(run.record); moved != "" {
			return moved
		}
	}
	return ""
}

// heldMovedUnwatched is heldMoved for the files the worktree's journal does
// not see: those outside the worktree, and those below a directory its
// watcher skips.
func heldMovedUnwatched(held *heldRun, root string) string {
	if moved := movedUnwatched(held.dispatch, root); moved != "" {
		return moved
	}
	for _, run := range held.runs {
		if moved := movedUnwatched(run.record, root); moved != "" {
			return moved
		}
	}
	return ""
}

// movedUnwatched is movedRecord for the files of record the worktree's
// journal at root does not see.
func movedUnwatched(record any, root string) string {
	w, ok := record.(witnessed)
	if !ok {
		return ""
	}
	held := w.Witnesses()
	paths := make([]string, 0, len(held))
	for path := range held {
		if !watchedPath(path, root) {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	for _, path := range paths {
		if statWitness(path) != held[path] {
			return path
		}
	}
	return ""
}

// watchedPath says whether the worktree's journal at root sees a write of
// path: path lies in the worktree, and no directory between them is one the
// watcher skips.
func watchedPath(path, root string) bool {
	path, root = filepath.Clean(path), filepath.Clean(root)
	if !within(path, root) {
		return false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if skippedDirs[part] {
			return false
		}
	}
	return true
}

// movedSince checks again, at a sync point, what the decision witnessed, and
// names what moved since it was taken: a write in the worktree, or a witness
// outside it; "" when nothing did.
func movedSince(w *Watcher, check *memoryCheck) string {
	if w == nil {
		return "the platform has no watcher"
	}
	if err := w.Sync(check.root, memorySyncTimeout); err != nil {
		return "the watcher did not reach its sync point"
	}
	if changed := worktreeChanges(w.Since(check.root, check.seq), check.root); changed != "" {
		return "the worktree changed after the decision: " + changed
	}
	now := outsideWitness(check.root)
	if moved := movedWitness(check.witness, now); moved != "" {
		// The install a moved toolchain pin starts, as the first-use install
		// before the run dispatches, adds the toolchain to the Putnami home:
		// the engine resolves every toolchain again (ToolchainStoreMoved).
		memory.Lock()
		r := &memory.run
		armed := r.armed && sameRoot(r.root, check.root)
		changed, base := slices.Clone(r.changed), r.changedLock
		memory.Unlock()
		tolerated := armed && onlyStoreMoved(check.witness, now) && lockfile.MovesToolchainsAtMost(check.root, changed, base, base != nil)
		if tolerated {
			memory.Lock()
			if r := &memory.run; r.armed && sameRoot(r.root, check.root) {
				r.storeMoved = true
			}
			memory.Unlock()
		}
		if !tolerated {
			return "a witness outside the worktree moved after the decision: " + moved
		}
	}
	return ""
}

// recheck reports whether nothing the decision witnessed moved since it was
// taken. When something did (a first-use bootstrap or a before-hook wrote the
// worktree, Git moved), it withdraws everything the held run offers the run in
// root, the engine runs, the dispatch and the plans' records alike, and
// records why: what the run computes from then on was never the held run's.
func recheck(root string, w *Watcher, check *memoryCheck) bool {
	moved := movedSince(w, check)
	if moved == "" {
		return true
	}
	withdraw(root, moved)
	return false
}

// TakeDispatch returns what the held run's App.Run loaded before it
// dispatched (the workspace configuration and the extensions its dispatch
// discovered), for the App.Run of a run in root the worker decided
// answerable, before any engine run or plan of it, once the worker checked
// again what the decision witnessed; nil otherwise. What
// moved since the decision withdraws everything the held run offers the run
// (recheck).
func TakeDispatch(root string) any {
	memory.Lock()
	r := &memory.run
	if !r.armed || !sameRoot(r.root, root) || r.check == nil || r.offeredDispatch == nil ||
		r.taken > 0 || r.runsTaken > 0 {
		memory.Unlock()
		return nil
	}
	offered, check, w := r.offeredDispatch, r.check, memory.watcher
	memory.Unlock()
	if !recheck(root, w, check) {
		return nil
	}
	return offered
}

// KeepsDispatch says whether the worker may hold what the App.Run of the run
// in root loads (KeepDispatch): never outside a worker, nor for a run the
// worker does not keep.
func KeepsDispatch(root string) bool {
	memory.Lock()
	defer memory.Unlock()
	return memory.run.armed && sameRoot(memory.run.root, root)
}

// KeepDispatch hands the worker what the App.Run of the run in root loaded
// before it dispatched, and whether it took it from TakeDispatch. It is held
// with the run when the run is kept.
func KeepDispatch(root string, record any, held bool) {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	if !r.armed || !sameRoot(r.root, root) {
		return
	}
	r.dispatch, r.dispatchHeld, r.dispatchKept = record, held && record != nil, true
}

// TakeChangedDispatch returns what the held run's App.Run loaded, and the
// paths of the worktree that changed since the held run, for the App.Run of
// a run in root the worker found on a changed tree, before any engine run or
// plan of it, once the worker checked again what the decision witnessed; nil
// otherwise. App.Run takes it only when no changed path reaches what it read.
func TakeChangedDispatch(root string) (any, []string) {
	memory.Lock()
	r := &memory.run
	if !r.armed || !sameRoot(r.root, root) || r.check == nil || r.changedDispatch == nil ||
		len(r.changed) == 0 || r.taken > 0 || r.runsTaken > 0 {
		memory.Unlock()
		return nil, nil
	}
	offered, changed, check, w := r.changedDispatch, slices.Clone(r.changed), r.check, memory.watcher
	memory.Unlock()
	if !recheck(root, w, check) {
		return nil, nil
	}
	return offered, changed
}

// DispatchMoved withdraws everything the held run offers the run in root:
// App.Run found that a file it read to dispatch, which no witness of the
// decision covers, moved since the held run read it. Every engine run and
// plan of the run computes, and the decision records why.
func DispatchMoved(root, reason string) { withdraw(root, reason) }

// withdraw withdraws everything the held run offers the run in root, which
// then computes every engine run and plan, and records why.
func withdraw(root, reason string) {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	if !r.armed || !sameRoot(r.root, root) {
		return
	}
	r.check, r.offered, r.offeredRuns, r.offeredDispatch, r.changedOffered = nil, nil, nil, nil, nil
	r.changedRuns, r.changedDispatch = nil, nil
	if r.refused == "" {
		r.refused = reason
	}
}

// KeepRun records what an engine run of the run computed before it executed,
// and whether it was answered from what TakeRun returned. It is held only when
// the engine run handed the scheduler one plan and the scheduler answered it
// from the held run's record: a value whose plan executed is not held, so what
// a later run reuses was never touched by an execution.
func (RunMemory) KeepRun(root string, record any, skipped bool) {
	memory.Lock()
	defer memory.Unlock()
	r := &memory.run
	if !r.armed {
		return
	}
	if skipped {
		r.skipped++
	} else {
		r.planned++
	}
	p := r.runPlan
	if record == nil || !sameRoot(r.root, root) || len(r.plans) != p+1 || r.plans[p] == nil || !r.planAnswered[p] {
		r.runsPartial = true
		return
	}
	r.runs = append(r.runs, heldEngineRun{record: record, plan: p})
}

// sameRoot says whether a and b name the same worktree, through any symbolic
// link: the engine resolves the workspace root its own way.
func sameRoot(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

// beforeRun decides whether req could be answered from memory, and takes the
// state the run is held under when it qualifies. It returns nil when the
// request names no worktree or the platform has no watcher.
func beforeRun(req request, settling bool) (*memoryCheck, MemoryDecision) {
	memory.Lock()
	memory.run = runMemory{}
	memory.Unlock()
	decision := MemoryDecision{Time: time.Now().UTC().Format(time.RFC3339), Settle: settling}
	root := worktreeRoot(req.Dir)
	decision.Root = root
	if !settling {
		memory.Lock()
		delete(memory.reusedPlans, root)
		memory.Unlock()
	}
	if root == "" {
		decision.Reason = "the command names no workspace"
		return nil, decision
	}
	w := memoryWatcher()
	if w == nil {
		decision.Reason = "this platform has no watcher"
		return nil, decision
	}
	memory.Lock()
	first := !memory.watched[root]
	memory.watched[root] = true
	memory.Unlock()
	if first {
		_ = w.Watch(root)
	}
	if err := w.Sync(root, memorySyncTimeout); err != nil {
		decision.Reason = "the watcher did not reach its sync point: " + err.Error()
		return nil, decision
	}
	check := &memoryCheck{
		root: root, request: requestDigest(req), started: time.Now(),
		seq: w.Since(root, ^uint64(0)).Seq, witness: outsideWitness(root),
		lock: readLock(root),
	}
	memory.Lock()
	held := memory.held[root]
	withdrawn := memory.withdrawn
	memory.Unlock()
	var changedTree []string
	storeMoved := false
	switch {
	case first:
		decision.Reason = "the worktree was not watched before this request"
	case held == nil && withdrawn != "":
		decision.Reason = "the worker withdrew what it held once the last run returned: " + withdrawn
	case held == nil:
		decision.Reason = "no run of this worktree is held"
	case held.request != check.request:
		decision.Reason = "the request differs from the held one"
	default:
		journal := w.Since(root, held.seq)
		outside, discovery := movedWitness(held.witness, check.witness), heldMoved(held)
		if outside != "" && onlyStoreMoved(held.witness, check.witness) && lockfile.MovesToolchainsAtMost(root, journal.Changed, held.lock, held.lock != nil) {
			outside, storeMoved = "", true
		}
		if changed := worktreeChanges(journal, root); changed != "" {
			decision.Reason = "the worktree changed: " + changed
			// Only the worktree moved, and the journal names every path that
			// did: the run's plans weigh them against the held run's records.
			// A watched directory of the worktree the held run's discovery
			// probed moves with any entry written in it, which the journal
			// names.
			if outside == "" && heldMovedUnwatched(held, root) == "" && held.plans != nil {
				changedTree = changedPaths(journal, root)
			}
		} else if outside != "" {
			decision.Reason = "a witness outside the worktree moved: " + outside
		} else if discovery != "" {
			decision.Reason = "a file the held run's discovery read moved: " + discovery
		} else {
			decision.Answerable = true
		}
	}
	// The run's plans and engine runs leave their records for keep, and a run
	// decided answerable is offered the held run's: the decision and the offer
	// read the same held run.
	run := runMemory{armed: true, root: root, settling: settling}
	if decision.Answerable {
		run.offered, run.offeredRuns, run.check, run.offeredDispatch = held.plans, held.runs, check, held.dispatch
	}
	// A settling run keys every task: what it holds is what a run of the
	// request computes on the tree as it stands.
	if len(changedTree) > 0 && !settling {
		run.changedOffered, run.changed, run.check = held.plans, changedTree, check
		run.changedRuns, run.changedDispatch = held.runs, held.dispatch
		run.unentered = w.Skipped(root)
		run.changedLock, run.storeMoved = held.lock, storeMoved
		decision.ChangedTree = true
	}
	memory.Lock()
	memory.run = run
	memory.Unlock()
	return check, decision
}

// afterRun keeps the run it followed when it ended with code 0, executed no
// task the answer could not hold, and wrote nothing in the worktree, and
// records the decision. It returns whether the worker settles the run next
// (settles).
func afterRun(check *memoryCheck, decision MemoryDecision, code int) bool {
	memory.Lock()
	run := memory.run
	memory.run = runMemory{}
	memory.Unlock()
	decision.Answered = run.answered > 0 && run.computed == 0
	decision.PlanSkipped = run.skipped > 0 && run.planned == 0
	decision.VersionsHeld = run.allHeld("versions")
	decision.FinalizersHeld = run.allHeld("finalizers")
	decision.DispatchHeld = run.dispatchHeld
	if run.refused != "" {
		decision.Reason = run.refused
	}
	decision.Sampled, decision.SampledMillis = run.sampled, run.sampledTime.Milliseconds()
	decision.TasksAnswered, decision.TasksKeyed = run.answeredTasks, run.keyedTasks
	decision.DigestsAnswered, decision.FilesRead = run.digests, run.reads
	decision.PlansComputed, decision.CacheLookups = run.planned, run.lookups
	decision.WorkspaceLoads = run.planned
	if run.dispatchKept && !run.dispatchHeld {
		decision.WorkspaceLoads++
	}
	decision.Replanned = run.replanned
	decision.Reprobed = run.reprobed
	decision.ProjectsReloaded, decision.ProjectsReplanned = run.reloaded, run.replannedProjects
	decision.UnitsComputed, decision.UnitsReused = run.unitsComputed, run.unitsReused
	switch {
	case run.withdrawn != "":
		// A sampled answer of the run differed once the run returned: no
		// answer the worker holds is trusted, the run's included.
		memory.Lock()
		clear(memory.held)
		memory.withdrawn = run.withdrawn
		memory.Unlock()
		decision.Withdrawn = run.withdrawn
		decision.Kept = "not kept: a sampled answer of the input record differed"
		if held := memory.withdrawn; strings.HasPrefix(held, "the plan a run took") {
			decision.Kept = "not kept: " + held
		}
	case check != nil:
		plans, runs := run.plans, run.runs
		if run.partial || len(plans) == 0 {
			plans = nil
		}
		// What an engine run computed answers only with the record of the plan
		// it handed the scheduler.
		if plans == nil || run.runsPartial || len(runs) == 0 {
			runs = nil
		}
		var seeded map[string]string
		if !run.seededLate {
			seeded = run.seeded
		}
		var pastStamps bool
		decision.Kept, pastStamps = keep(check, code, plans, runs, run.dispatch, run.settling, seeded)
		// A run held past the stamps it rewrote, whose plans or engine runs
		// it does not hold whole, is settled, as it was when those writes
		// kept it from being held: the settling run holds them.
		run.settleHeld = pastStamps && (plans == nil || runs == nil)
		run.heldWhole = decision.Kept == "kept" && plans != nil && runs != nil
	}
	if dir, err := Dir(os.Getenv, false); err == nil {
		if data, err := json.Marshal(decision); err == nil {
			name := lastMemoryName
			if run.settling {
				name = lastSettleName
			}
			path := filepath.Join(dir, name)
			if os.WriteFile(path+".tmp", data, 0o600) == nil {
				_ = os.Rename(path+".tmp", path)
			}
		}
	}
	if run.settling && check != nil && decision.Kept != "kept" && code != settleStopped {
		memory.Lock()
		memory.unsettled[check.root] = check.request
		memory.Unlock()
	}
	return settles(check, decision, code, run)
}

// settles says whether the worker settles the run run was the memory of: it
// runs the same request again, answer-only, so that it holds it
// (settle_unix.go). Only a job command is settled, and only a run that ended
// with code 0, whose every engine run had the shape of a held run with no
// hook, and whose sampled answers held. A run the user asked is settled when
// the worker could not hold it: it executed tasks, or the tree had changed
// before it, unless its last settling run ended not kept. A settling run that
// was kept is settled once more when its engine runs computed and it does
// not hold them whole, so that the next run of the user's skips them too.
func settles(check *memoryCheck, decision MemoryDecision, code int, run runMemory) bool {
	if check == nil || code != 0 || run.withdrawn != "" || !run.jobCommand || run.shaped == 0 || run.unshaped > 0 {
		return false
	}
	if !run.settling {
		memory.Lock()
		request, recorded := memory.unsettled[check.root]
		unsettled := recorded && request == check.request
		memory.Unlock()
		// A run kept on a changed tree loaded and planned: settling it holds
		// that too.
		return (decision.Kept != "kept" || decision.ChangedTree || run.settleHeld) && !unsettled
	}
	// A settling run that holds the plans and the engine runs it computed
	// whole needs no other: the next run of the user's skips them.
	return decision.Kept == "kept" && !decision.PlanSkipped && !run.heldWhole
}

func keep(check *memoryCheck, code int, plans []any, runs []heldEngineRun, dispatch any, settling bool, seeded map[string]string) (string, bool) {
	memory.Lock()
	// A settling run that is not kept leaves the held run alone: it wrote
	// nothing, and the next decision checks the held run's own witnesses.
	if !settling {
		delete(memory.held, check.root)
	}
	w := memory.watcher
	memory.Unlock()
	if code != 0 {
		return "not kept: the run exited " + strconv.Itoa(code), false
	}
	// A settling run records no session, and its scheduler executes no task:
	// a task it could not serve failed it, and code says so.
	if !settling {
		if reason := sessionDisqualifies(check.root, check.started); reason != "" {
			return "not kept: " + reason, false
		}
	}
	if err := w.Sync(check.root, memorySyncTimeout); err != nil {
		return "not kept: the watcher did not reach its sync point", false
	}
	journal, seq := w.Since(check.root, check.seq), check.seq
	if worktreeChanges(journal, check.root) != "" {
		if changed := worktreeChanges(withoutSeeded(journal, seeded), check.root); changed != "" {
			return "not kept: the run changed the worktree: " + changed, false
		}
		// The run's only writes are the stamps it wrote before it keyed
		// anything: the run is held at the journal past them.
		seq = journal.Seq
	}
	memory.Lock()
	memory.held[check.root] = &heldRun{request: check.request, seq: seq, witness: check.witness, lock: check.lock, plans: plans, runs: runs, dispatch: dispatch}
	memory.withdrawn = ""
	delete(memory.unsettled, check.root)
	memory.Unlock()
	return "kept", seq != check.seq
}

// memoryWatcher is the worker's watcher, started on first use; nil where the
// platform has none.
func memoryWatcher() *Watcher {
	memory.Lock()
	defer memory.Unlock()
	if memory.watcher == nil && !memory.failed {
		w, err := NewWatcher(defaultWatchBudget())
		if err != nil {
			memory.failed = true
			return nil
		}
		memory.watcher = w
	}
	return memory.watcher
}

// requestDigest identifies what the request asks and the context it runs in.
func requestDigest(req request) string {
	h := sha256.New()
	env := append([]string(nil), req.Env...)
	sort.Strings(env)
	for _, part := range [][]string{req.Args, {req.Dir, req.Build, req.Executable, req.Fingerprint, strconv.FormatUint(uint64(req.Umask), 8), strconv.FormatBool(req.Terminal), strconv.FormatBool(req.StderrTerminal)}, env} {
		for _, s := range part {
			h.Write([]byte(s)) //nolint:errcheck // hash.Hash.Write never errors
			h.Write([]byte{0}) //nolint:errcheck // hash.Hash.Write never errors
		}
		h.Write([]byte{1}) //nolint:errcheck // hash.Hash.Write never errors
	}
	return hex.EncodeToString(h.Sum(nil))
}

// worktreeChanges names the first change the journal holds outside the
// worktree's .putnami directory, the run's own state, or "".
func worktreeChanges(j Journal, root string) string {
	state := filepath.Join(root, ".putnami")
	for _, b := range j.Broken {
		if !within(b, state) {
			return "broken " + b
		}
	}
	for _, c := range j.Changed {
		if !within(c, state) {
			return c
		}
	}
	return ""
}

// withoutSeeded is j without the paths that are the run's own writes of the
// build stamps it seeded (SeededStamps): a stamp that still holds the bytes
// the run wrote, the temporary file it wrote them through, now gone, beside
// it, and the directory that holds it. A broken subtree is left in: its
// events may have been lost.
func withoutSeeded(j Journal, seeded map[string]string) Journal {
	if len(seeded) == 0 {
		return j
	}
	dirs := make(map[string]bool, len(seeded))
	for stamp, digest := range seeded {
		if fileDigest(stamp) == digest {
			dirs[filepath.Dir(stamp)] = true
		}
	}
	changed := make([]string, 0, len(j.Changed))
	for _, path := range j.Changed {
		dir := filepath.Dir(path)
		switch {
		case seeded[path] != "" && dirs[dir]:
			continue
		case dirs[dir] && stampTemporary(filepath.Base(path)) && absent(path):
			continue
		case dirs[path] && isDir(path):
			continue
		}
		changed = append(changed, path)
	}
	j.Changed = changed
	return j
}

// stampTemporary says whether name is the name of a temporary file the
// scheduler writes a build stamp through (scheduler.replaceVersionStamp).
func stampTemporary(name string) bool {
	return strings.HasPrefix(name, ".version.json-") && strings.HasSuffix(name, ".tmp")
}

// fileDigest is the SHA-256 of the file at path, hex, or "" when it cannot
// be read.
func fileDigest(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// absent says whether nothing stands at path.
func absent(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// isDir says whether a directory, not a link, stands at path.
func isDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

// changedPaths are the paths the journal names outside the worktree's
// .putnami directory, sorted, or nil when a subtree outside it broke: its
// events may have been lost, so the journal does not name every path that
// changed.
func changedPaths(j Journal, root string) []string {
	state := filepath.Join(root, ".putnami")
	for _, b := range j.Broken {
		if !within(b, state) {
			return nil
		}
	}
	var changed []string
	for _, c := range j.Changed {
		if !within(c, state) {
			changed = append(changed, c)
		}
	}
	return changed
}

// outsideWitness takes what a run reads that the worktree's journal does not
// see: the stats of Git's HEAD, configuration, packed refs, every directory
// of its refs and, in a reftable repository, the table list, the digest of the index's entries (a run's status
// refreshes the index's cached stats without changing an entry), the stats
// of the directories of the Putnami home that hold extension runtimes and
// toolchains, each toolchain identity's directory included, which an install
// of another release of it moves (storeDirectories), and of its global
// configuration, which every load of the workspace's configuration merges.
//
// The version snapshot a held run read is reused under it,
// so it also takes what Git's status, diff and abbreviated names read besides
// the worktree, the index and the refs: the repository's exclude and
// attributes files, its grafts and alternates, the directory of its packs,
// whose object count sets an abbreviation's length, and every file of Git's
// configuration (gitConfigFiles).
func outsideWitness(root string) map[string]string {
	paths := []string{}
	for _, dir := range gitDirs(root) {
		// A reftable repository keeps its refs in tables that tables.list
		// names, and rewrites that list on every ref update: HEAD then stays
		// `ref: refs/heads/.invalid`, and refs/ holds nothing that moves.
		for _, name := range []string{"HEAD", "config", "config.worktree", "packed-refs", "shallow", "commondir",
			"reftable", "reftable/tables.list",
			"info/exclude", "info/attributes", "info/grafts", "objects/info/alternates", "objects/pack"} {
			paths = append(paths, filepath.Join(dir, name))
		}
		_ = filepath.WalkDir(filepath.Join(dir, "refs"), func(path string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				paths = append(paths, path)
			}
			return nil
		})
	}
	configured, settled := gitConfigFiles(root)
	paths = append(paths, configured...)
	for _, home := range putnamiHomes() {
		for _, name := range []string{"config.json", "artifacts", "artifacts/sha256", "artifacts/cli-source"} {
			paths = append(paths, filepath.Join(home, name))
		}
	}
	witness := make(map[string]string, len(paths)+2)
	for _, path := range paths {
		witness[path] = statWitness(path)
	}
	for _, path := range storeDirectories() {
		witness[path] = storeWitness(path)
	}
	witness["git index entries"] = indexEntries(root)
	if !settled {
		// A list of Git's configuration that moved while Git listed it may
		// miss a file: the witness holds nothing it could match later.
		witness["git configuration"] = "moved while listed at " + strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	return witness
}

// Witness is the stat of path as the decision's witnesses hold it; an absent
// path is witnessed absent. App.Run witnesses with it the files it reads to
// dispatch that the decision does not cover.
func Witness(path string) string { return statWitness(path) }

// statWitness is the stat of path as a witness holds it; an absent path is
// witnessed absent.
func statWitness(path string) string {
	sig, _ := SigOf(path)
	return sigString(sig)
}

// gitConfigMemo is the list gitConfigFiles made for a worktree, and the stat
// of each file it read to make it.
type gitConfigMemo struct {
	sigs  map[string]string
	paths []string
}

// gitConfigFiles names the files of Git's configuration a run's Git reads in
// root, and the ignore and attributes files they make it read: the system,
// global and repository configuration at their default places, the files they
// include, the excludes and attributes files they name, and the default global
// ones. Git lists them once per worktree; the list is made again when one of
// the files it was made from, or HEAD, which a conditional include reads, moved
// since. An absent file is in it, witnessed absent.
//
// The stat of each file a list is made from is taken before Git reads it: Git
// lists the configuration, the files that listing names are stated, and Git
// lists it again. The list is kept under those stats only when the second
// listing names the same files and none of them moved while Git read them;
// otherwise it is not kept, and settled is false: the list may miss a file
// written in between.
func gitConfigFiles(root string) (paths []string, settled bool) {
	memory.Lock()
	memo := memory.gitConfig[root]
	memory.Unlock()
	if memo != nil && memo.holds() {
		return memo.paths, true
	}
	defaults := defaultGitConfigFiles(root)
	read := slices.Clone(defaults)
	for _, dir := range gitDirs(root) {
		read = append(read, filepath.Join(dir, "HEAD"))
	}
	list := func() ([]string, bool) {
		out, err := gitConfigListing(root)
		if err != nil {
			return defaults, false
		}
		listed := append(slices.Clone(defaults), configuredGitFiles(root, out)...)
		sort.Strings(listed)
		return slices.Compact(listed), true
	}
	first, ok := list()
	if !ok {
		// An unreadable configuration is witnessed by its files alone, and
		// listed again at the next decision.
		return first, true
	}
	memo = &gitConfigMemo{sigs: map[string]string{}, paths: first}
	for _, path := range append(read, first...) {
		memo.sigs[path] = statWitness(path)
	}
	second, ok := list()
	if !ok || !slices.Equal(first, second) || !memo.holds() {
		return second, false
	}
	memory.Lock()
	memory.gitConfig[root] = memo
	memory.Unlock()
	return first, true
}

// gitConfigListing is Git's listing of its configuration in root, with the
// origin of each entry. It is a variable only so a test can write a file
// while Git lists it.
var gitConfigListing = func(root string) ([]byte, error) {
	if repo, ok := git.OpenRepository(root); ok {
		return repo.ConfigListing, nil
	}
	return exec.Command(gitread.Executable(), "-C", root, "config", "--list", "--show-origin", "-z").Output() //nolint:gosec // fixed arguments
}

// holds says no file the list was made from moved since.
func (m *gitConfigMemo) holds() bool {
	for path, sig := range m.sigs {
		if statWitness(path) != sig {
			return false
		}
	}
	return true
}

// defaultGitConfigFiles are the places Git reads its configuration and its
// global ignore and attributes files from when nothing names others.
func defaultGitConfigFiles(root string) []string {
	return defaultGitConfigFilesIn(gitDirs(root))
}

// defaultGitConfigFilesIn is defaultGitConfigFiles for the Git directories
// dirs.
func defaultGitConfigFilesIn(dirs []string) []string {
	paths := []string{"/etc/gitconfig"}
	for _, name := range []string{"GIT_CONFIG_SYSTEM", "GIT_CONFIG_GLOBAL"} {
		if v := os.Getenv(name); v != "" {
			paths = append(paths, v)
		}
	}
	xdg := os.Getenv("XDG_CONFIG_HOME")
	if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, filepath.Join(home, ".gitconfig"))
		if xdg == "" {
			xdg = filepath.Join(home, ".config")
		}
	}
	if xdg != "" {
		for _, name := range []string{"config", "ignore", "attributes"} {
			paths = append(paths, filepath.Join(xdg, "git", name))
		}
	}
	for _, dir := range dirs {
		paths = append(paths, filepath.Join(dir, "config"), filepath.Join(dir, "config.worktree"))
	}
	return paths
}

// configuredGitFiles reads Git's listing of its configuration with origins
// (`git config --list --show-origin -z`) and names the files it read and the
// files its entries make Git read: an included file, and the excludes and
// attributes files.
func configuredGitFiles(root string, listing []byte) []string {
	var paths []string
	fields := strings.Split(string(listing), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		origin, entry := fields[i], fields[i+1]
		from := ""
		if file, ok := strings.CutPrefix(origin, "file:"); ok {
			from = gitPath(root, file)
			paths = append(paths, from)
		}
		key, value, _ := strings.Cut(entry, "\n")
		key = strings.ToLower(key)
		switch {
		case key == "core.excludesfile" || key == "core.attributesfile":
			paths = append(paths, gitPath(root, value))
		case from != "" && (key == "include.path" || strings.HasPrefix(key, "includeif.") && strings.HasSuffix(key, ".path")):
			paths = append(paths, gitPath(filepath.Dir(from), value))
		}
	}
	return paths
}

// gitPath resolves a path Git's configuration names: a leading ~/ is the
// home directory, and a relative path is relative to dir.
func gitPath(dir, path string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	if !filepath.IsAbs(path) {
		return filepath.Join(dir, path)
	}
	return filepath.Clean(path)
}

func sigString(sig FileSig) string {
	return strconv.FormatUint(sig.Dev, 16) + ":" + strconv.FormatUint(sig.Ino, 16) + ":" + strconv.FormatUint(sig.Mode, 8) + ":" +
		strconv.FormatUint(sig.Uid, 10) + ":" + strconv.FormatUint(sig.Gid, 10) + ":" + strconv.FormatInt(sig.Size, 10) + ":" +
		strconv.FormatInt(sig.ModNano, 10) + ":" + strconv.FormatInt(sig.CtimeNano, 10)
}

// indexEntries is the digest of the index's entries under root: mode,
// object, stage and path of each, as `git ls-files --stage -z` lists them
// there. The worker reads them in-process, from the layout gitDirs read and
// checks again on each witness: a warm request starts no git process for
// them, where it started one per witness, five on an unchanged run answered
// from memory. What the reader does not read, a layout Git did not name, a
// variable that points Git elsewhere, an index it does not parse, asks Git,
// whose listing has the same digest. On an index of 13,946 entries, one
// witness took 11.9 ms through Git; read in-process, 3.9 ms, and 20 µs,
// the layout checked again, while the index is the one read last.
func indexEntries(root string) string {
	if digest, ok := stagedDigest(root); ok {
		return digest
	}
	out, err := stagedListingByGit(root)
	if err != nil {
		return "unreadable"
	}
	sum := sha256.Sum256(out)
	return hex.EncodeToString(sum[:])
}

// stagedDigest is the digest of the listing of the index's entries under
// root read in-process, and false when the worker holds no layout for root
// or the reader does not read the index.
func stagedDigest(root string) (string, bool) {
	gitDirs(root)
	memory.Lock()
	layout, ok := memory.gitLayout[root]
	memory.Unlock()
	if !ok {
		return "", false
	}
	digest, err := git.StagedListingDigest(layout.gitDir, layout.prefix, layout.linked)
	return digest, err == nil
}

// stagedListingByGit is Git's listing of the index's entries under root. It
// is a variable only so a test can count the calls.
var stagedListingByGit = func(root string) ([]byte, error) {
	return exec.Command(gitread.Executable(), "-C", root, "ls-files", "--stage", "-z").Output() //nolint:gosec // fixed arguments
}

// movedWitness names the first path whose stat differs, or "".
func movedWitness(held, now map[string]string) string {
	for path, sig := range held {
		if now[path] != sig {
			return path
		}
	}
	for path := range now {
		if _, ok := held[path]; !ok {
			return path
		}
	}
	return ""
}

// gitDirs is the worktree's Git directory and its common directory, with the
// worktree's place under the work tree's root (gitLayout). They are read from
// Git once, and again whenever what Git discovers them from moved
// (gitLayout.holds). A worktree Git does not manage is asked again each time:
// a repository created in it later is witnessed from then on.
func gitDirs(root string) []string {
	env := gitEnvironment()
	memory.Lock()
	dirs, ok := memory.gitDirs[root]
	layout := memory.gitLayout[root]
	configured := memory.gitConfig[root]
	memory.Unlock()
	if ok && layout.env == env && layout.holds() && layout.configHolds(configured) {
		return dirs
	}
	// The configuration files are stated before Git reads the layout, as its
	// discovery is: a file that moves meanwhile reads the layout again.
	configSigs := configSnapshot(configured)
	layout, ok = readGitLayout(root)
	memory.Lock()
	defer memory.Unlock()
	layout.env, layout.configSigs = env, configSigs
	for path, sig := range layout.discovery {
		if _, listed := configSigs[path]; !listed && !strings.HasPrefix(path, followedMark) {
			// The repository's configuration and HEAD, stated with discovery.
			configSigs[path] = sig
		}
	}
	if !ok {
		delete(memory.gitDirs, root)
		delete(memory.gitLayout, root)
		return nil
	}
	dirs = []string{layout.gitDir}
	if layout.linked {
		dirs = append(dirs, layout.commonDir)
	}
	memory.gitDirs[root] = dirs
	memory.gitLayout[root] = layout
	return dirs
}

// readGitLayout reads the layout of root from Git, with what Git discovers it
// from (discoverySigs). The signatures are taken between two readings of
// Git: a layout that moved while it was read keeps none, and is read again
// at the next witness.
func readGitLayout(root string) (gitLayout, bool) {
	first, ok := askGitLayout(root)
	if !ok {
		return gitLayout{}, false
	}
	discovery := discoverySigs(root, first)
	second, ok := askGitLayout(root)
	if !ok {
		return gitLayout{}, false
	}
	if second.gitDir == first.gitDir && second.commonDir == first.commonDir && second.prefix == first.prefix {
		second.discovery = discovery
	}
	return second, true
}

// askGitLayout asks Git where the Git directories of root are, and where
// root lies under the work tree's root.
func askGitLayout(root string) (gitLayout, bool) {
	if repo, ok := git.OpenRepository(root); ok {
		// The engine's in-process reader reads a root that holds its .git:
		// the prefix is empty.
		return gitLayout{gitDir: repo.GitDir, commonDir: repo.CommonDir, linked: repo.Linked}, true
	}
	out, err := exec.Command(gitread.Executable(), "-C", root, "rev-parse", "--absolute-git-dir", "--git-common-dir", "--show-prefix").Output() //nolint:gosec // fixed arguments
	if err != nil {
		return gitLayout{}, false
	}
	// Three lines: the prefix, the last, is empty at the work tree's root.
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(lines) != 3 {
		return gitLayout{}, false
	}
	resolved := make([]string, 2)
	for i, line := range lines[:2] {
		dir := line
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(root, dir)
		}
		resolved[i] = filepath.Clean(dir)
	}
	layout := gitLayout{gitDir: resolved[0], commonDir: resolved[1], prefix: lines[2]}
	// A main worktree reached through a symbolic link is not linked.
	if resolved[0] != resolved[1] {
		a, errA := filepath.EvalSymlinks(resolved[0])
		b, errB := filepath.EvalSymlinks(resolved[1])
		layout.linked = errA != nil || errB != nil || a != b
	}
	return layout, true
}

// gitLayout is what gitDirs read of a worktree Git manages, which the
// in-process listing of its index reads: its Git directories, its place
// under the work tree's root as `git rev-parse --show-prefix` prints it, and
// whether the Git directory is a linked worktree's; with what Git discovered
// them from.
type gitLayout struct {
	gitDir, commonDir, prefix string
	linked                    bool
	// discovery is discoverySigs of the layout; nil when it moved while Git
	// read it.
	discovery map[string]string
	// env is gitEnvironment as Git read the layout: the worker runs each
	// request in that request's environment, which may point Git elsewhere.
	env string
	// configSigs is, for each of Git's configuration files at their default
	// places and the ones the worker listed (gitConfigFiles), its stat when
	// the layout was read: safe.directory and includes read from them.
	configSigs map[string]string
}

// configHolds says no configuration file listed now moved since the layout
// was read, and none is listed that was not stated then: the default places
// and the files the list named when the layout was read.
func (l gitLayout) configHolds(configured *gitConfigMemo) bool {
	if configured == nil {
		return true
	}
	for path := range configured.sigs {
		sig, ok := l.configSigs[path]
		if !ok || statWitness(path) != sig {
			return false
		}
	}
	return true
}

// configSnapshot is the stat now of each of Git's configuration files at
// their default places outside the repository and of each file configured
// lists, for configHolds.
func configSnapshot(configured *gitConfigMemo) map[string]string {
	paths := map[string]string{}
	if configured != nil {
		for path := range configured.sigs {
			paths[path] = ""
		}
	}
	for _, path := range defaultGitConfigFilesIn(nil) {
		paths[path] = ""
	}
	return statsOf(paths)
}

// statsOf is the stat now of each path of sigs.
func statsOf(sigs map[string]string) map[string]string {
	now := make(map[string]string, len(sigs))
	for path := range sigs {
		now[path] = statWitness(path)
	}
	return now
}

// gitEnvironment is the variables of the process that move what Git
// discovers and reads: every GIT_ variable (GIT_DIR, GIT_WORK_TREE,
// GIT_COMMON_DIR, GIT_CONFIG_PARAMETERS and GIT_CONFIG_COUNT among them),
// HOME and XDG_CONFIG_HOME, sorted and joined.
func gitEnvironment() string {
	var vars []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "GIT_") || name == "HOME" || name == "XDG_CONFIG_HOME" {
			vars = append(vars, kv)
		}
	}
	sort.Strings(vars)
	return strings.Join(vars, "\x00")
}

// holds says the layout is still the one Git discovers from root: nothing
// discoverySigs states moved. A layout without its signatures does not hold.
func (l gitLayout) holds() bool {
	if l.discovery == nil {
		return false
	}
	for path, sig := range l.discovery {
		if entrySig(path) != sig {
			return false
		}
	}
	return true
}

// discoverySigs states what Git reads to find the repository of root and
// to accept it, as the in-process reader models it (git.discover):
//   - root and each directory above it, by identity and owner: a mount, a
//     move or a new owner, which safe.directory may refuse;
//   - in each of them, the .git entry, and the HEAD, objects, refs and
//     commondir that make it, or the .git directory in it, a repository: a
//     repository created, removed or turned bare above root;
//   - the layout's Git directories, with their HEAD, commondir and gitdir
//     files, and the repository's configuration files, which core.worktree,
//     core.bare and extensions read from;
//   - each step of the paths written in those files (writtenDiscoveryPaths),
//     which may pass through a symbolic link outside root's ancestors.
//
// Git's other configuration files, which safe.directory and includes read
// from, are the ones gitConfigFiles lists: gitDirs reads the layout again
// when its list no longer holds.
//
// A directory is stated by identity and owner only: the files Git writes in
// it move its times. A file is stated whole; an absent path, as absent.
func discoverySigs(root string, layout gitLayout) map[string]string {
	sigs := map[string]string{}
	add := func(path string) { sigs[path] = entrySig(path) }
	marks := []string{"HEAD", "objects", "refs", "commondir"}
	dir := filepath.Clean(root)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	for {
		add(dir)
		add(filepath.Join(dir, ".git"))
		for _, mark := range marks {
			add(filepath.Join(dir, mark))
			add(filepath.Join(dir, ".git", mark))
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	for _, gitDir := range []string{layout.gitDir, layout.commonDir} {
		add(gitDir)
		for _, name := range []string{"HEAD", "commondir", "gitdir", "config", "config.worktree"} {
			add(filepath.Join(gitDir, name))
		}
	}
	// A path written in a file discovery reads may pass through a symbolic
	// link that is no ancestor of root: each step of it, as written, is
	// stated, so a link retargeted on the way reads the layout again.
	// root as the request names it: a link on its way, retargeted, takes
	// `git -C root` to another repository.
	for _, path := range append(writtenDiscoveryPaths(dir0(root), layout), root) {
		// The path as written, followed: a link it ends on, or a .. after a
		// link, resolves where the kernel takes it, which lstat of its steps
		// does not see.
		sigs[followedMark+path] = entrySig(followedMark + path)
		for step := path; ; step = filepath.Dir(step) {
			add(step)
			if filepath.Dir(step) == step {
				break
			}
		}
	}
	return sigs
}

// followedSig is the device and inode path resolves to, following every
// link, or "absent".
func followedSig(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return "absent"
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "unknown " + strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	return strconv.FormatUint(uint64(st.Dev), 16) + ":" + strconv.FormatUint(st.Ino, 16) //nolint:unconvert // Dev's type differs by platform
}

// dir0 is root with its symbolic links resolved, when they resolve.
func dir0(root string) string {
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		return resolved
	}
	return filepath.Clean(root)
}

// writtenDiscoveryPaths are the paths, as written, that Git's discovery
// follows from root: the gitdir line of each .git file at or above root,
// the commondir each Git directory names, and core.worktree.
func writtenDiscoveryPaths(root string, layout gitLayout) []string {
	var paths []string
	commondir := func(gitDir string) {
		if data, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil { //nolint:gosec // a Git directory's own file
			paths = append(paths, resolveFrom(gitDir, strings.TrimRight(string(data), "\r\n")))
		}
	}
	for dir := root; ; dir = filepath.Dir(dir) {
		entry := filepath.Join(dir, ".git")
		if info, err := os.Lstat(entry); err == nil && info.Mode().IsRegular() {
			if data, err := os.ReadFile(entry); err == nil { //nolint:gosec // a .git file
				if target, ok := strings.CutPrefix(strings.TrimRight(string(data), "\r\n"), "gitdir: "); ok && target != "" {
					target = resolveFrom(dir, target)
					paths = append(paths, target)
					commondir(target)
				}
			}
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	commondir(layout.gitDir)
	if worktree, ok := gitCoreWorktree(root); ok {
		paths = append(paths, resolveFrom(layout.gitDir, worktree))
	}
	return paths
}

// resolveFrom is path, relative to dir when it is not absolute, as written:
// not cleaned, since a .. after a symbolic link is the link's parent's.
func resolveFrom(dir, path string) string {
	if !filepath.IsAbs(path) {
		return dir + string(filepath.Separator) + path
	}
	return path
}

// followedMark prefixes, in discoverySigs, a path stated by the identity of
// what it resolves to rather than by its lstat.
const followedMark = "\x00followed:"

// gitCoreWorktree is core.worktree as Git reads it in root, and false when
// it is not set. It is a variable only so a test can count the calls.
var gitCoreWorktree = func(root string) (string, bool) {
	if _, ok := git.OpenRepository(root); ok {
		// The in-process reader reads no repository with a core.worktree.
		return "", false
	}
	out, err := exec.Command(gitread.Executable(), "-C", root, "config", "--get", "core.worktree").Output() //nolint:gosec // fixed arguments
	if err != nil {
		return "", false
	}
	value := strings.TrimRight(string(out), "\n")
	return value, value != ""
}

// entrySig states a path for discoverySigs: a directory by its identity and
// owner, which the files Git writes in it do not move; anything else by its
// whole lstat; an absent path as absent; a path under followedMark by
// followedSig.
func entrySig(path string) string {
	if written, ok := strings.CutPrefix(path, followedMark); ok {
		return followedSig(written)
	}
	sig, ok := SigOf(path)
	if !ok {
		return "absent"
	}
	if sig.Mode&0o170000 == 0o040000 {
		return strconv.FormatUint(sig.Dev, 16) + ":" + strconv.FormatUint(sig.Ino, 16) + ":" + strconv.FormatUint(sig.Mode, 8) + ":" + strconv.FormatUint(sig.Uid, 10)
	}
	return sigString(sig)
}

// sessionDisqualifies reads the session the run recorded and names why it
// cannot be held: a task that executed, whatever its status, or that ended
// neither served from the cache nor skipped. A skip the scheduler decided
// without starting the task carries no execution; a skip the task reported
// itself ran, and one the cache does not record, such as a skip marked
// host-unsupported, must run again on the next run.
func sessionDisqualifies(root string, started time.Time) string {
	sessions := filepath.Join(root, ".putnami", "sessions")
	entries, err := os.ReadDir(sessions)
	if err != nil {
		return "the run recorded no session"
	}
	newest, newestTime := "", time.Time{}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !e.IsDir() || info.ModTime().Before(started) {
			continue
		}
		if info.ModTime().After(newestTime) {
			newest, newestTime = e.Name(), info.ModTime()
		}
	}
	if newest == "" {
		return "the run recorded no session"
	}
	data, err := os.ReadFile(filepath.Join(sessions, newest, "session.json")) //nolint:gosec // the run's own session
	if err != nil {
		return "the run's session cannot be read"
	}
	var session struct {
		Tasks []struct {
			Identity struct {
				Key string `json:"key"`
			} `json:"identity"`
			Status      string `json:"status"`
			Reuse       string `json:"reuse"`
			ExecutionID string `json:"executionId"`
		} `json:"tasks"`
	}
	if json.Unmarshal(data, &session) != nil {
		return "the run's session cannot be read"
	}
	executed := 0
	first := ""
	for _, t := range session.Tasks {
		if t.Reuse == "local-cache" || (t.Status == "skipped" && t.ExecutionID == "") {
			continue
		}
		executed++
		if first == "" {
			first = t.Identity.Key
		}
	}
	if executed > 0 {
		return strconv.Itoa(executed) + " tasks executed, first " + first
	}
	return ""
}

// ReadLastMemory is the worker's last decision on a request it served, or
// nil.
func ReadLastMemory() *MemoryDecision { return readDecision(lastMemoryName) }

// ReadLastSettle is the worker's last settling run's decision, or nil.
func ReadLastSettle() *MemoryDecision { return readDecision(lastSettleName) }

// readDecision reads the decision recorded under name, or nil.
func readDecision(name string) *MemoryDecision {
	dir, err := Dir(os.Getenv, false)
	if err != nil {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return nil
	}
	var d MemoryDecision
	if json.Unmarshal(data, &d) != nil {
		return nil
	}
	return &d
}
