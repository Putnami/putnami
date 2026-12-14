package scheduler

// Task-output locks: two sessions of one workspace never write the same task
// output at the same time, and a task never reads a resource while another
// session's task writes it as a declared output.
//
// The in-session planner orders the writers of one resource and its readers
// (serializeWriteResources), and the cache lease coalesces two requesters of
// one cache key. Neither sees a second session in the same workspace that runs
// the same task, or another task of the same project, under different flags:
// its cache key differs, and its plan is its own. A task-output lock is the
// cross-session exclusion, held by the scheduler around every write a task
// makes to its outputs and every read it makes of a resource another task
// writes.
//
// # Keys
//
// A task takes, from its plan node and its declaration alone, its writer
// keys:
//
//   - command-output:<project>/<command>, always. It is the job context's
//     OutputPath: runJob detaches and creates it, extensions write undeclared
//     files into it (the Go test job's coverage profile), and every
//     command-output declared output lives inside it. The key is the whole
//     directory because detaching a cached symlink rewrites the whole
//     directory, not one declared path. A serve-workload step, the terminal
//     uncacheable step of a serve pipeline that the engine starts
//     (SchedulerConfig.ServeSteps, the steps `--serve-env` reaches), whose
//     task declares no command-output output, holds it only until its process
//     started: see What a hold covers.
//   - project:<project>, when the task declares a durable project-rooted
//     output. One key per project rather than per path: a pathFrom output's
//     path is known only after the task ran, a literal .gen output contains
//     subpaths other tasks declare, and two lock files exclude each other only
//     when their keys are equal. The project key is the one key that is
//     knowable before the run and shared by every overlapping writer.
//   - workspace:, when the task declares a durable workspace-rooted output,
//     for the same reason.
//
// An executing task also takes a reader key for every resource its
// definition reads and does not write (taskReadLockNames): project:<project>
// for a project-scoped resource such as gen, workspace: for a
// workspace-scoped one. A source-bound task also takes project:<project>: its
// subprocess reads the project's version stamp, whose binding its outputs
// embed. A serve-workload step holds its reader keys only until its process
// claimed readiness: see What a hold covers. It is derived from the reader's
// declaration alone, so
// it is knowable before the run and the same in every session. A reader key
// excludes only the writers that hold that key: the tasks that declare a
// durable output rooted in that project or in the workspace, such as the
// generate task that declares .gen. A writer of the resource that declares no
// such output holds no key and is not excluded: a task that writes a
// workspace-scoped resource and declares no output does not protect that
// resource's readers from it. The sources resource takes no
// key: the tasks that write it mutate the source tree, which no output key
// covers. A reader key that no writer holds delays nobody.
//
// An executing task also takes project:<project> for its preparation alone
// when that preparation writes the project tree
// (preparationWritesProjectTree): the extension declares a preBuild hook,
// which writes the project's .gen, or this session has not yet refreshed the
// project's version stamp, .gen/version.json, or the task is source-bound,
// whose preparation brings that stamp to the current tree
// (restampSourceBinding). The flag refreshVersionFile
// reads turns true only inside a preparation, so the task that writes the
// stamp is always one that took the key. The key is released when the
// preparation ends, before the subprocess starts, unless the task's
// declaration needs it later, as a writer key until capture or a reader key:
// a long-running task, such as a serve, that reads nothing another task
// writes never keeps another session out of its project, and a serve-workload
// step that reads its project's gen keeps it out only until its process
// claimed readiness.
//
// Invocation-scoped outputs live in the invocation's private tree and take no
// key. A key id is a digest of the canonical workspace root and the key name,
// so ids from another workspace never match.
//
// # Modes
//
// A writer key and a preparation key are exclusive; a reader key is shared.
// Within one acquisition a key needed in both modes is exclusive: a task that
// reads its project's gen and declares a project-rooted output, or whose
// preparation writes the project tree, holds the project key exclusively
// until its capture. Nothing else decides a mode: a reader needs its reader
// key shared whatever else its session plans, so the readers of one resource
// in several sessions run together.
//
// # What a hold covers
//
// Inside one session a key is reference-counted: every task of the session
// that needs it references one flock, held in the mode of the need that
// locked it. A shared need joins the session's hold in either mode, so a
// reader that joins a writer's exclusive hold keeps it exclusive until the
// session's last holder released it. An exclusive need joins an exclusive
// hold. An exclusive need never converts the session's shared hold in place:
// converting a flock is not atomic, and two sessions converting one at once
// would each wait for the other. It waits until the session released its last
// shared reference, then locks the file exclusively; a need that arrives
// meanwhile waits behind it, so readers cannot starve it. That drain is the
// only wait the locks add to the session's own schedule, and the only way a
// key changes mode within a session. The planner orders a resource's writer
// before the readers that derive from it, so the drain is met by a writer the
// planner does not order against the session's readers, and by a preparation
// that writes the project tree, which only the run decides.
//
// Across sessions a shared flock coexists with other shared ones and an
// exclusive flock with none: the readers of one resource in several sessions
// run together, unless a reader joined its own session's writer hold, and its
// writer waits for every one of them. A hold covers a
// cache restore into the task's outputs (restoreDeclaredCacheHit) with the
// writer keys alone: the restore writes the recorded outputs and reads no
// resource. For an execution it covers everything from output preparation
// through capture, but for a serve-workload step's command-output key
// (below): the pre-run detach, the version-stamp refresh, the
// preBuild hook, the subprocess and its retries, the capture into the cache
// and the drift judgement (executeJobGroup). The reader keys span the same
// stretch, since the subprocess reads the resource and the capture stores
// what it read, but for a serve-workload step's (below). A follower of a plan-level shared node (scheduler_shared.go)
// executes nothing and writes nothing: it captures the outputs its leader
// wrote. It holds the project and workspace keys an execution of its task
// holds, all shared, and no command-output key (acquireCapture), so its
// session's readers never delay it, and another session's writer waits for
// its capture. A finalizer takes no lock: it reclaims invocation-scoped
// resources on the cleanup path, and a cleanup never waits for another
// session.
//
// A serve-workload step whose task declares no command-output output releases
// its command-output key once its process started (serveStarted), and holds it
// no more through its retries and its capture: it is the one writer key a hold
// releases before the capture. Such a step owns no declared bytes in that
// directory, so its retry empties nothing there (emptyOwnedOutputs) and its
// capture stores nothing from it. A serve-workload step whose task declares a
// command-output output keeps the key until its capture, like a finite step:
// its retry empties that output, and its capture stores it.
// Another session therefore runs the finite steps of that project's serve
// command, which write that directory, while the step serves: the serve run
// of a project that depends on it, from a second terminal or a composition's
// next member. Those steps can rewrite the step's command output while it
// serves; a cache hit restores the bytes the directory already holds. The
// rule covers that key alone. A finite step of a serve pipeline keeps it
// until its capture, although its command's traits declare the serve
// workload too: the predicate is the engine's (SchedulerConfig.ServeSteps),
// not the trait every step of the pipeline carries. The serve-workload step
// keeps every writer key until its capture: the writer key of a durable
// project-rooted or workspace-rooted output.
//
// A serve-workload step holds its reader keys, shared, from its preparation
// until its process claimed readiness: the first typed ready event its stream
// carries for a server or a workload (isServeReadyEvent), or
// serveReadyGrace after the process started when no claim came first
// (serveReady). Its program has then loaded what it imports from the
// resource, and a serve that runs for hours keeps no other session's writer
// of the resource out. A preparation key on the same project key is held as
// long, exclusive: the release point of a key is the latest of its needs
// (outputLockRelease), and a flock does not change mode atomically, so
// another session's readers of the project wait for the claim too. The first
// claim, for a server or a workload, ends the hold: what the program imports
// statically is loaded by then, and a module it imports later, from a start
// hook or a lazily loaded route, is not covered. The grace runs from the first
// attempt's process start and a retry does not re-arm it, since a released
// key is never taken back. It bounds the hold of a serve whose program never
// claims readiness; a writer of the resource can rewrite it while that
// program still loads after the grace. The serve's capture stores nothing it
// read. A run step, a one-shot workload, is a finite step: it keeps its reader
// keys until its capture.
//
// prepareRun's version-stamp seed is not excluded: it takes no lock. It runs
// before any cache key exists and rewrites a project's stamp only when the
// identity recorded there (every field except the build time) differs from
// this session's: after the revision, the dirty state or a source binding
// changed. Once one session wrote the current identity, a session over the
// same worktree state writes nothing. Another session that reads or captures
// that project's .gen while a seed writes can see the earlier stamp or the new
// one, never a partial one: every stamp write replaces the file whole
// (replaceVersionStamp). A restore re-stamps what it restores
// (restampRestoredVersionStamp), so a captured stamp is never served as is.
// Locking the seed would make each session wait, before its first cache key,
// for every execution another session runs in any planned project.
//
// # Deadlock freedom
//
// A task takes every key it needs in one call, in the global lock order
// (outputLockOrder): its command-output keys, then project keys, then the
// workspace key, by ascending id within each class, whatever each key's mode;
// a batch takes the union of its members' keys the same way. The class order
// keeps a waiter from holding a wider key: a session that waits for another
// session's command output holds no project key meanwhile, so a third
// session's preparation in that project never waits for an execution it does
// not share. While a task holds a key it waits only for keys later in that
// order, or for work that finishes without it: its subprocess, and a preBuild
// hook another task of the session runs under its own keys and a bounded
// timeout. Every other wait of the lifecycle happens before the acquisition
// and holds no key: the cache lease, a shared-execution leader, a restore. A
// task may hold its cache lease while it waits for a key, and no key holder
// ever waits for a lease. Releasing the preparation keys early, a
// serve-workload step's command-output key once its process started, and its
// ready keys once its process claimed readiness, only shortens a hold: none is
// taken back. A shared hold excludes fewer holders
// than an exclusive one. The drain, the one in-session wait, keeps the
// argument: an exclusive need that waits for its own session's readers waits,
// like any waiter of that key, for holders that obey the same rules, and the
// needs queued behind it wait for the same key. Under those rules the holder
// of the highest contended key always progresses, so the waits form no cycle. A
// shared flock is granted whenever no exclusive one is held, so a writer
// whose key other sessions keep reading waits until none does.
//
// # Nested sessions
//
// A task can start a nested putnami session in its own workspace: the
// clientgen workspace sync builds the providers it reads, and a task may run
// any command. A nested task that waited for a key its spawning task holds
// would wait for its own parent. The scheduler therefore exports as
// heldOutputLocksEnv the ids of the keys the task holds at that moment,
// together with the ids its session inherited, and a session treats an
// inherited id as already held, in either mode. The preBuild hook receives the
// ids held during the preparation, the subprocess the ids held from the end of
// the preparation on. A nested task that writes under a key its ancestor
// holds only for reading therefore does not wait: another session's writer
// still waits for the ancestor's shared hold, but another session's reader may
// read while the nested task writes. Waiting instead would mean waiting for
// its own ancestor. The subprocess of a serve-workload step whose task declares
// no command-output output does not receive its command-output key, nor does
// any serve-workload step's subprocess receive its ready keys: the step
// releases them once its process started or claimed readiness, so a session
// that process starts waits for those keys like any other session, and at
// most serveReadyGrace for a ready key.
//
// A nested session still waits for a key a task of another session, or a
// sibling of its spawning task, holds. That wait is the one exception to the
// argument above, which counts the subprocess as work that finishes without a
// key. When the unrelated session in turn waits for a key the spawning task
// holds, or when the spawning task reads under a shared hold and a sibling
// that holds a key the nested session needs waits for that hold to drain,
// neither progresses until one is canceled or the spawning task's timeout
// kills its subprocess; that task then fails with a timeout. A wait line
// printed before names the other session's holder; a sibling's wait for its
// own session prints none.
//
// # Waiting
//
// A busy key is polled with LOCK_NB every outputLockPollInterval, so a
// canceled session stops waiting promptly and no goroutine stays parked in
// flock(2). No wall-clock bound turns a wait into a failure. The first busy
// poll prints one line. Only an exclusive holder records itself in the lock
// file, since it is then the only holder: its session, pid and tasks, and
// whether any of those tasks writes under the key. It rewrites the record
// whenever the set of its tasks holding the key changes and empties it before
// the last one unlocks. Shared holders never write the file, because several
// sessions hold it at once. An exclusive request that a shared request would
// pass, and that still fails right after, is blocked by readers: its line
// says another putnami process is reading the subject, and names no one.
// Otherwise the line names the recorded holder and says it is writing the
// subject, or reading it when none of its tasks writes; a record whose pid is
// not alive names no one, so the line never names a holder that is gone. A
// wait for the session's own readers prints nothing.
//
// Lock files live in .putnami/locks/task-outputs. No input walk visits
// .putnami and no declared output root contains that directory. The files are
// never deleted: a waiter that locked an unlinked file and a newcomer that
// created its replacement would each hold a lock on a different inode.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/sdk/extension/dirlink"
	"go.putnami.dev/sdk/extension/filelock"
	"go.putnami.dev/sdk/extension/proctree"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/planner"
)

// heldOutputLocksEnv carries the comma-separated ids of the task-output locks
// held for a subprocess: the ids its own task holds and the ids that task's
// session inherited. It is execution-only: runJob sets it on cmd.Env last,
// runPreBuildHook passes it to the hook last, and no cache key, run marker or
// job context reads it.
const heldOutputLocksEnv = "PUTNAMI_HELD_OUTPUT_LOCKS"

// serveReadyGrace is how long a serve-workload step keeps its ready keys
// after its process started when the process claims no readiness first: a
// serve whose program never emits a ready event releases them then, so it
// keeps another session's writer out only while its program loads.
const serveReadyGrace = 30 * time.Second

// outputLockPollInterval is how often a busy key is polled. It bounds how long
// a canceled wait takes to return and how late a released key is noticed.
const outputLockPollInterval = 50 * time.Millisecond

// outputLockHolderReads is how many busy polls may find no live holder record
// (the holder is writing it, or it names a process that is gone) before the
// wait line is printed without a holder.
const outputLockHolderReads = 3

// outputLockKey is one lock a task needs.
type outputLockKey struct {
	// id is the lock file stem and the token heldOutputLocksEnv carries.
	id string
	// name is the canonical key, e.g. command-output:tooling/cli/test.
	name string
	// subject is the workspace-relative location the wait line names.
	subject string
	// preparation is true when no task of the acquisition needs the key after
	// its preparation: the hold releases it before the subprocess starts.
	preparation bool
	// serve is true when every task of the acquisition that needs the key is
	// a serve-workload step and the key is its command-output key: the hold
	// releases it once the step's process started (serveStarted).
	serve bool
	// ready is true when every need of the key ends once a serve-workload
	// step's process claimed readiness: the step's reader need, or a
	// preparation need beside it. The hold releases it on that claim, or
	// serveReadyGrace after the process started (serveReady).
	ready bool
	// exclusive is true when a task of the acquisition writes under the key:
	// a writer key, or a preparation that writes the project tree. A key the
	// acquisition only reads under is shared.
	exclusive bool
}

// outputLockHolder is the record a session holding a key exclusively keeps in
// its lock file, and a waiter reads to name it.
type outputLockHolder struct {
	Session string `json:"session,omitempty"`
	PID     int    `json:"pid"`
	// Task is the first of Tasks.
	Task string `json:"task,omitempty"`
	// Tasks are the session's tasks holding the lock, in acquisition order.
	Tasks []string `json:"tasks,omitempty"`
	Lock  string   `json:"lock,omitempty"`
	// Reading is true when none of Tasks writes under the lock: the task
	// that locked it exclusively released, and readers of the session that
	// joined its hold still hold it. A record without it names writers.
	Reading bool `json:"reading,omitempty"`
}

// taskOutputLocks is one session's view of the workspace's task-output locks.
// A nil manager takes no lock.
type taskOutputLocks struct {
	root string
	dir  string
	// holder is this session's identity; the task and lock fields are filled
	// per lock.
	holder outputLockHolder
	// inherited holds the ids an ancestor task holds for this session.
	inherited map[string]bool
	// serveSteps names, by job key, the session's serve-workload steps
	// (SchedulerConfig.ServeSteps): each holds its command-output key until
	// its process started, and its reader keys until that process claimed
	// readiness. Nil names none.
	serveSteps map[string]bool
	// serveReadyGrace is how long after a serve-workload step's process
	// started its ready keys stay held when no readiness claim came first.
	serveReadyGrace time.Duration
	// notify receives the one wait line of a contended acquisition.
	notify func(message string)
	// onOwnSessionWait observes a task that waits for its own session's shared
	// hold to drain, or queues behind such a task. Tests install it; production
	// leaves it nil.
	onOwnSessionWait func(task string)

	mu   sync.Mutex
	held map[string]*outputLockEntry
}

// outputLockEntry is one key this session holds or is acquiring.
type outputLockEntry struct {
	// ready is closed once the acquisition settled, either way.
	ready chan struct{}
	// key is the key the entry locks.
	key outputLockKey
	// exclusive is the mode the entry locks its file in.
	exclusive bool
	// lock is nil until acquired.
	lock *filelock.Lock
	// tasks has one element per reference the session holds on the acquired
	// lock, in acquisition order: its length is the reference count.
	tasks []string
	// writes tells, for each element of tasks, whether that reference writes
	// under the key.
	writes []bool
	// successor is the exclusive acquisition that waits for this shared entry
	// to drain. While it is set no need joins this entry: each waits for the
	// successor instead.
	successor *outputLockEntry
	// drained is closed when the last reference is released.
	drained chan struct{}
}

// newOutputLockEntry returns an entry that is not acquired yet, in key's mode.
func newOutputLockEntry(key outputLockKey) *outputLockEntry {
	return &outputLockEntry{
		ready:     make(chan struct{}),
		key:       key,
		exclusive: key.exclusive,
		drained:   make(chan struct{}),
	}
}

// outputLockHold is the references one acquisition holds. A nil hold holds
// nothing.
type outputLockHold struct {
	m    *taskOutputLocks
	task string
	// keys are every key the acquisition covers, inherited ones included, in
	// the global lock order.
	keys []outputLockKey

	mu sync.Mutex
	// taken are the keys this hold references, in acquisition order.
	taken []outputLockKey
	// prepared is true once endPreparation released the preparation keys.
	prepared bool
	// readyTimer releases the ready keys serveReadyGrace after the process
	// started; nil until serveStarted armed it.
	readyTimer *time.Timer
}

// outputLockHoldKey carries the hold of a task's execution from the end of
// its preparation to runJob, which releases its serve keys once a
// serve-workload step's process started (releaseServeOutputLocks).
type outputLockHoldKey struct{}

// newTaskOutputLocks returns the manager for one session of the workspace at
// root. inherited is the heldOutputLocksEnv value the session started with.
func newTaskOutputLocks(root string, holder outputLockHolder, inherited string, notify func(string)) *taskOutputLocks {
	if root == "" {
		return nil
	}
	canonical := canonicalOutputLockRoot(root)
	m := &taskOutputLocks{
		root:            canonical,
		dir:             filepath.Join(root, ".putnami", "locks", "task-outputs"),
		holder:          holder,
		inherited:       make(map[string]bool),
		serveReadyGrace: serveReadyGrace,
		notify:          notify,
		held:            make(map[string]*outputLockEntry),
	}
	for _, id := range strings.Split(inherited, ",") {
		if id = strings.TrimSpace(id); id != "" {
			m.inherited[id] = true
		}
	}
	return m
}

// canonicalOutputLockRoot resolves the workspace root the key ids are derived
// from, so two spellings of one directory derive the same ids: a directory link,
// a junction on Windows included, is followed.
func canonicalOutputLockRoot(root string) string {
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	if resolved, err := dirlink.Resolve(root); err == nil {
		root = resolved
	}
	return filepath.Clean(root)
}

// taskOutputLockNames returns the canonical names of the writer keys one task
// holds until its capture. See the file comment for why each key has the
// granularity it has.
func taskOutputLockNames(job *jobmodel.ScheduledJob) []string {
	if job == nil || job.Project == nil || job.JobDef == nil {
		return nil
	}
	names := []string{"command-output:" + cachekey.CommandOutputRel(job.Project.Path, jobmodel.JobCommandName(job))}
	declaration := jobmodel.TaskDeclarationOf(job)
	if declaration == nil {
		return names
	}
	projectRooted, workspaceRooted := false, false
	for _, output := range declaration.Outputs {
		if output.IsInvocationScoped() {
			continue
		}
		switch output.EffectiveRoot() {
		case extensionmodel.OutputRootProject:
			projectRooted = true
		case extensionmodel.OutputRootWorkspace:
			workspaceRooted = true
		}
	}
	if projectRooted {
		names = append(names, projectOutputLockName(job))
	}
	if workspaceRooted {
		names = append(names, "workspace:")
	}
	return names
}

// taskReadLockNames returns the canonical key names one executing task holds,
// shared, until its capture: for each resource its definition reads and does
// not write, the key that resource's writers hold until theirs. A
// project-scoped resource maps to the task's project key, a workspace-scoped
// one to the workspace key. The sources resource maps to none: the tasks that
// write it mutate the source tree, which no output key covers. A source-bound
// task also reads its project's version stamp, whose binding its outputs
// embed, so it holds its project key until its capture whatever it declares.
func taskReadLockNames(job *jobmodel.ScheduledJob) []string {
	if job == nil || job.Project == nil || job.JobDef == nil {
		return nil
	}
	written := make(map[string]bool, len(job.JobDef.Writes))
	for _, ref := range job.JobDef.Writes {
		written[planner.ResourceConflictKey(job.Project.ID, ref)] = true
	}
	projectRead, workspaceRead := cachekey.TaskIsSourceBound(job), false
	for _, ref := range job.JobDef.Reads {
		if ref.ID == extensionmodel.ResourceIDSources || written[planner.ResourceConflictKey(job.Project.ID, ref)] {
			continue
		}
		if ref.EffectiveScope() == extensionmodel.ResourceScopeWorkspace {
			workspaceRead = true
		} else {
			projectRead = true
		}
	}
	var names []string
	if projectRead {
		names = append(names, projectOutputLockName(job))
	}
	if workspaceRead {
		names = append(names, "workspace:")
	}
	return names
}

// projectOutputLockName is the key of job's project tree.
func projectOutputLockName(job *jobmodel.ScheduledJob) string {
	return "project:" + cachekey.ProjectRelPath(job)
}

// keyID is the lock file stem of the key name in this workspace.
func (m *taskOutputLocks) keyID(name string) string {
	sum := sha256.Sum256([]byte(m.root + "\x00" + name))
	return hex.EncodeToString(sum[:16])
}

// outputLockSubject renders a key name as the location the wait line names.
func outputLockSubject(name string) string {
	kind, rest, _ := strings.Cut(name, ":")
	switch kind {
	case "command-output":
		return rest
	case "project":
		return "the project-rooted outputs of " + rest
	default:
		return "the workspace-rooted declared outputs"
	}
}

// keysFor returns the unique keys the jobs need, in the global lock order
// every session acquires in (outputLockOrder). preparing reports the jobs
// whose preparation writes their project tree; nil reports none. reading adds
// the reader keys of the resources the jobs read: an execution reads them, a
// restore does not. Each need of a key ends at a release point
// (outputLockRelease), and the key is held until the latest of them: a
// preparation key when every need ends with the preparation, a serve key
// when every need is the command-output need of a serve-workload step
// (serveSteps) whose task declares no command-output output, or a
// preparation, a ready key when every need ends by a serve-workload step's
// readiness claim: the step's reader need, or a preparation. A key is
// exclusive when any job writes under it.
func (m *taskOutputLocks) keysFor(jobs []*jobmodel.ScheduledJob, preparing func(*jobmodel.ScheduledJob) bool, reading bool) []outputLockKey {
	index := make(map[string]int)
	var keys []outputLockKey
	add := func(name string, exclusive bool, until outputLockRelease) {
		id := m.keyID(name)
		if i, seen := index[id]; seen {
			keys[i].setRelease(max(keys[i].release(), until))
			keys[i].exclusive = keys[i].exclusive || exclusive
			return
		}
		index[id] = len(keys)
		key := outputLockKey{
			id:        id,
			name:      name,
			subject:   outputLockSubject(name),
			exclusive: exclusive,
		}
		key.setRelease(until)
		keys = append(keys, key)
	}
	for _, job := range jobs {
		serveStep := m.serveSteps[job.Key()]
		serving := serveStep && !planner.DeclaresCommandOutput(job)
		names := taskOutputLockNames(job)
		for _, name := range names {
			until := releaseAtCapture
			if serving && outputLockClass(name) == outputLockClassCommandOutput {
				until = releaseAtStart
			}
			add(name, true, until)
		}
		if len(names) > 0 && preparing != nil && preparing(job) {
			add(projectOutputLockName(job), true, releaseAtPreparation)
		}
		if reading {
			until := releaseAtCapture
			if serveStep {
				until = releaseAtReady
			}
			for _, name := range taskReadLockNames(job) {
				add(name, false, until)
			}
		}
	}
	sort.Slice(keys, func(i, j int) bool { return outputLockOrder(keys[i], keys[j]) < 0 })
	return keys
}

// outputLockRelease is the point of a task's execution at which one need of
// a key ends, from the earliest to the latest.
type outputLockRelease int

const (
	// releaseAtPreparation ends with the preparation (endPreparation).
	releaseAtPreparation outputLockRelease = iota
	// releaseAtStart ends once a serve-workload step's process started
	// (serveStarted).
	releaseAtStart
	// releaseAtReady ends once a serve-workload step's process claimed
	// readiness, or serveReadyGrace after it started (serveReady).
	releaseAtReady
	// releaseAtCapture ends with the capture (release).
	releaseAtCapture
)

// release is the point at which the hold releases the key.
func (k outputLockKey) release() outputLockRelease {
	switch {
	case k.preparation:
		return releaseAtPreparation
	case k.serve:
		return releaseAtStart
	case k.ready:
		return releaseAtReady
	default:
		return releaseAtCapture
	}
}

// setRelease makes the hold release the key at until.
func (k *outputLockKey) setRelease(until outputLockRelease) {
	k.preparation = until == releaseAtPreparation
	k.serve = until == releaseAtStart
	k.ready = until == releaseAtReady
}

// outputLockOrder is the one global acquisition order: command-output keys,
// then project keys, then the workspace key, and ascending id within a class.
// The id is a digest of the root and the name, so the order is total and the
// same in every session of the workspace.
func outputLockOrder(a, b outputLockKey) int {
	if c := outputLockClass(a.name) - outputLockClass(b.name); c != 0 {
		return c
	}
	return strings.Compare(a.id, b.id)
}

// The key classes, from the narrowest to the widest.
const (
	outputLockClassCommandOutput = iota
	outputLockClassProject
	outputLockClassWorkspace
)

// outputLockClass ranks a key name's kind from the narrowest to the widest.
func outputLockClass(name string) int {
	kind, _, _ := strings.Cut(name, ":")
	switch kind {
	case "command-output":
		return outputLockClassCommandOutput
	case "project":
		return outputLockClassProject
	default:
		return outputLockClassWorkspace
	}
}

// acquire takes every key the jobs need, in the global lock order, and waits for
// each key another session holds in a conflicting mode. preparing and reading
// are as for keysFor. A nil manager, and an error, return a nil hold.
func (m *taskOutputLocks) acquire(
	ctx context.Context,
	jobs []*jobmodel.ScheduledJob,
	preparing func(*jobmodel.ScheduledJob) bool,
	reading bool,
) (*outputLockHold, error) {
	if m == nil || len(jobs) == 0 {
		return nil, nil
	}
	return m.acquireKeys(ctx, jobs[0].Key(), m.keysFor(jobs, preparing, reading))
}

// acquireCapture takes the keys a follower of a plan-level shared node holds
// until its capture: the keys an execution of its task holds, except the
// command-output key, all shared. It writes nothing, so it needs no exclusive
// key and no preparation key, and it never drains its session's readers; the
// shared hold keeps another session's writer out of the outputs it captures.
// A command-output directory resolves per command and a follower never
// declares one (planner.DeclaresCommandOutput).
func (m *taskOutputLocks) acquireCapture(ctx context.Context, job *jobmodel.ScheduledJob) (*outputLockHold, error) {
	if m == nil || job == nil {
		return nil, nil
	}
	var keys []outputLockKey
	for _, key := range m.keysFor([]*jobmodel.ScheduledJob{job}, nil, true) {
		if strings.HasPrefix(key.name, "command-output:") {
			continue
		}
		key.exclusive = false
		key.setRelease(releaseAtCapture)
		keys = append(keys, key)
	}
	return m.acquireKeys(ctx, job.Key(), keys)
}

// acquireKeys takes keys, given in the global lock order, for task.
func (m *taskOutputLocks) acquireKeys(ctx context.Context, task string, keys []outputLockKey) (*outputLockHold, error) {
	hold := &outputLockHold{m: m, task: task, keys: keys}
	for _, key := range hold.keys {
		if m.inherited[key.id] {
			continue
		}
		if err := m.acquireOne(ctx, key, hold.task); err != nil {
			hold.release()
			return nil, err
		}
		hold.taken = append(hold.taken, key)
	}
	return hold, nil
}

// value is the heldOutputLocksEnv value for what the hold covers now: the
// inherited ids and the ids of its keys, without the preparation keys, the
// serve keys and the ready keys once the preparation ended. A serve key and a
// ready key are still held then, until the step's process started or claimed
// readiness, but that process never holds them.
func (h *outputLockHold) value() string {
	if h == nil {
		return ""
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := make([]string, 0, len(h.m.inherited)+len(h.keys))
	for id := range h.m.inherited {
		ids = append(ids, id)
	}
	for _, key := range h.keys {
		if h.m.inherited[key.id] || (h.prepared && key.release() != releaseAtCapture) {
			continue
		}
		ids = append(ids, key.id)
	}
	sort.Strings(ids)
	return strings.Join(ids, ",")
}

// endPreparation releases the preparation keys and returns ctx carrying the
// value the subprocesses receive from then on, and the hold, whose serve keys
// runJob releases once a serve-workload step's process started. A second call
// changes nothing.
func (h *outputLockHold) endPreparation(ctx context.Context) context.Context {
	if h == nil {
		return ctx
	}
	h.mu.Lock()
	if !h.prepared {
		h.prepared = true
		h.releaseTaken(releaseAtPreparation)
	}
	h.mu.Unlock()
	ctx = context.WithValue(ctx, outputLockHoldKey{}, h)
	return context.WithValue(ctx, heldOutputLocksKey{}, h.value())
}

// serveStarted releases the serve keys: a serve-workload step's process
// started. It also arms the release of the ready keys serveReadyGrace later,
// for a process that claims no readiness. A second call, and a hold without a
// serve key or a ready key, change nothing.
func (h *outputLockHold) serveStarted() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.releaseTaken(releaseAtStart)
	if h.readyTimer == nil && slices.ContainsFunc(h.taken, func(key outputLockKey) bool { return key.ready }) {
		h.readyTimer = time.AfterFunc(h.m.serveReadyGrace, h.serveReady)
	}
}

// serveReady releases the ready keys: a serve-workload step's process claimed
// readiness, or serveReadyGrace passed since it started. A second call, and a
// hold without a ready key, change nothing.
func (h *outputLockHold) serveReady() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.releaseTaken(releaseAtReady)
}

// releaseTaken drops the references whose key the hold releases at until.
// The caller holds h.mu.
func (h *outputLockHold) releaseTaken(until outputLockRelease) {
	kept := make([]outputLockKey, 0, len(h.taken))
	for _, key := range h.taken {
		if key.release() == until {
			h.m.releaseOne(key.id, h.task)
			continue
		}
		kept = append(kept, key)
	}
	h.taken = kept
}

// releaseServeOutputLocks releases the serve keys of the hold ctx carries.
// serveStepStarted calls it once the process of a step that runs under
// withServeStep started; under any other context it changes nothing.
func releaseServeOutputLocks(ctx context.Context) {
	if serving, _ := ctx.Value(serveStepKey{}).(bool); !serving {
		return
	}
	hold, _ := ctx.Value(outputLockHoldKey{}).(*outputLockHold)
	hold.serveStarted()
}

// releaseServeReadyLocks releases the ready keys of the hold ctx carries.
// runJob calls it on the first readiness claim of a step that runs under
// withServeStep; under any other context it changes nothing.
func releaseServeReadyLocks(ctx context.Context) {
	if serving, _ := ctx.Value(serveStepKey{}).(bool); !serving {
		return
	}
	hold, _ := ctx.Value(outputLockHoldKey{}).(*outputLockHold)
	hold.serveReady()
}

// release drops every reference the hold still has. A second call changes
// nothing.
func (h *outputLockHold) release() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.readyTimer != nil {
		h.readyTimer.Stop()
	}
	for i := len(h.taken) - 1; i >= 0; i-- {
		h.m.releaseOne(h.taken[i].id, h.task)
	}
	h.taken = nil
}

// acquireOne takes one reference on key for task, in key's mode. The first
// task of the session to need the key locks its file; the others wait for that
// acquisition and join it, except an exclusive need of a shared hold: it waits
// until the session released its last reference on the shared hold, then
// locks the file exclusively, and every need that arrives meanwhile waits for
// that acquisition.
func (m *taskOutputLocks) acquireOne(ctx context.Context, key outputLockKey, task string) error {
	for {
		m.mu.Lock()
		entry := m.held[key.id]
		if entry == nil {
			entry = newOutputLockEntry(key)
			m.held[key.id] = entry
			m.mu.Unlock()
			return m.settle(ctx, entry, task)
		}
		if entry.lock != nil && entry.successor == nil {
			if entry.exclusive || !key.exclusive {
				entry.tasks = append(entry.tasks, task)
				entry.writes = append(entry.writes, key.exclusive)
				m.recordHolder(entry)
				m.mu.Unlock()
				return nil
			}
			next := newOutputLockEntry(key)
			entry.successor = next
			m.mu.Unlock()
			m.ownSessionWait(task)
			return m.awaitDrain(ctx, entry, next, task)
		}
		ready := entry.ready
		if entry.successor != nil {
			ready = entry.successor.ready
		}
		queued := entry.successor != nil
		m.mu.Unlock()
		if queued {
			m.ownSessionWait(task)
		}
		select {
		case <-ready:
			// Acquired: the next pass joins it. Failed: the entry is gone, or
			// the shared entry it waited behind is joinable again, and the next
			// pass decides anew.
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// settle locks the file of entry, the session's entry for its key, for task,
// and publishes the outcome to the needs that wait for it.
func (m *taskOutputLocks) settle(ctx context.Context, entry *outputLockEntry, task string) error {
	lock, err := m.lockFile(ctx, entry.key, entry.exclusive, task)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		if m.held[entry.key.id] == entry {
			delete(m.held, entry.key.id)
		}
	} else {
		entry.lock = lock
		entry.tasks = []string{task}
		entry.writes = []bool{entry.key.exclusive}
		m.recordHolder(entry)
	}
	close(entry.ready)
	return err
}

// awaitDrain waits until the session's shared entry has no reference left,
// which installs next, its exclusive successor, as the session's entry, and
// then locks next for task. A canceled wait withdraws next, so the needs
// queued behind it decide anew.
func (m *taskOutputLocks) awaitDrain(ctx context.Context, entry, next *outputLockEntry, task string) error {
	select {
	case <-entry.drained:
		return m.settle(ctx, next, task)
	case <-ctx.Done():
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry.successor == next {
		entry.successor = nil
	}
	if m.held[next.key.id] == next {
		delete(m.held, next.key.id)
	}
	close(next.ready)
	return ctx.Err()
}

// ownSessionWait reports a task that waits for its own session's readers.
func (m *taskOutputLocks) ownSessionWait(task string) {
	if m.onOwnSessionWait != nil {
		m.onOwnSessionWait(task)
	}
}

// releaseOne drops task's reference. With references left it rewrites the
// holder record; with the last one it empties the record, unlocks the file,
// and hands the key to the exclusive successor waiting for the drain, if any.
// All of it happens under the mutex, so a task of this session that needs the
// key next never finds the file still locked by this session, and a waiter
// never reads a record naming a task that released.
func (m *taskOutputLocks) releaseOne(id, task string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.held[id]
	if entry == nil || entry.lock == nil || len(entry.tasks) == 0 {
		return
	}
	i := slices.Index(entry.tasks, task)
	if i < 0 {
		i = len(entry.tasks) - 1
	}
	entry.tasks = slices.Delete(entry.tasks, i, i+1)
	entry.writes = slices.Delete(entry.writes, i, i+1)
	if len(entry.tasks) > 0 {
		m.recordHolder(entry)
		return
	}
	if entry.successor != nil {
		m.held[id] = entry.successor
	} else {
		delete(m.held, id)
	}
	if entry.exclusive {
		_ = entry.lock.File().Truncate(0)
	}
	_ = entry.lock.Release()
	close(entry.drained)
}

// lockFile locks key's file, exclusively or shared, polling while another
// session holds it in a conflicting mode, until it is acquired or ctx ends.
func (m *taskOutputLocks) lockFile(ctx context.Context, key outputLockKey, exclusive bool, task string) (*filelock.Lock, error) {
	if err := os.MkdirAll(m.dir, 0o755); err != nil {
		return nil, fmt.Errorf("prepare task-output locks: %w", err)
	}
	lockPath := filepath.Join(m.dir, key.id+".lock")
	announced := false
	reads := 0
	ticker := time.NewTicker(outputLockPollInterval)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lock, err := filelock.Acquire(lockPath, exclusive, true)
		if err == nil {
			return lock, nil
		}
		if !errors.Is(err, filelock.ErrBusy) {
			return nil, fmt.Errorf("lock %s: %w", key.subject, err)
		}
		if !announced {
			if exclusive && heldForReading(lockPath) {
				// Readers held the key a moment ago. When the last of them has
				// released since, the key is free: take it without a line.
				if lock, err := filelock.Acquire(lockPath, true, true); err == nil {
					return lock, nil
				}
				m.announce(outputLockReadWaitMessage(task, key))
				announced = true
			} else {
				holder, known := readOutputLockHolder(lockPath)
				reads++
				if known || reads >= outputLockHolderReads {
					m.announce(outputLockWaitMessage(task, key, holder, known))
					announced = true
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

// heldForReading reports whether the lock file at lockPath can be locked
// shared right now. After an exclusive request found it busy, that means
// readers hold it. The probe releases its lock at once.
func heldForReading(lockPath string) bool {
	lock, err := filelock.Acquire(lockPath, false, true)
	if err != nil {
		return false
	}
	_ = lock.Release()
	return true
}

// recordHolder writes this session's identity and the entry's holding tasks
// into the lock file of an exclusive entry; a shared entry writes nothing,
// because other sessions may hold the file with it. The caller holds the
// mutex. The record is written over the previous one before the file is
// truncated to its length, so a reader never finds the file empty while the
// lock is held; a reader decodes the first JSON value and ignores a longer
// previous record's tail.
func (m *taskOutputLocks) recordHolder(entry *outputLockEntry) {
	if !entry.exclusive {
		return
	}
	holder := m.holder
	holder.Task = entry.tasks[0]
	holder.Tasks = slices.Clone(entry.tasks)
	holder.Lock = entry.key.name
	holder.Reading = !slices.Contains(entry.writes, true)
	data, err := json.Marshal(holder)
	if err != nil {
		return
	}
	data = append(data, '\n')
	file := entry.lock.File()
	if _, err := file.WriteAt(data, 0); err != nil {
		return
	}
	_ = file.Truncate(int64(len(data)))
}

func (m *taskOutputLocks) announce(message string) {
	if m.notify != nil {
		m.notify(message)
		return
	}
	printOutputLockWait(message)
}

// printOutputLockWait writes a wait line to stderr, which keeps it out of
// machine output on stdout.
func printOutputLockWait(message string) {
	iox.Fprintf(os.Stderr, "putnami: %s\n", message)
}

// readOutputLockHolder reads the holder record of a lock file. known is false
// when the file holds no complete record, or when the process it names is not
// alive: a holder killed before it emptied its record left it behind.
func readOutputLockHolder(lockPath string) (outputLockHolder, bool) {
	data, err := os.ReadFile(lockPath)
	if err != nil {
		return outputLockHolder{}, false
	}
	var holder outputLockHolder
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&holder); err != nil || !proctree.ProcessAlive(holder.PID) {
		return outputLockHolder{}, false
	}
	return holder, true
}

// outputLockWaitMessage is the one line a contended acquisition prints.
func outputLockWaitMessage(task string, key outputLockKey, holder outputLockHolder, known bool) string {
	who := "another putnami process"
	if known {
		if holder.Session != "" {
			who = fmt.Sprintf("session %s (pid %d", holder.Session, holder.PID)
		} else {
			who = fmt.Sprintf("another putnami process (pid %d", holder.PID)
		}
		tasks := holder.Tasks
		if len(tasks) == 0 && holder.Task != "" {
			tasks = []string{holder.Task}
		}
		switch len(tasks) {
		case 0:
		case 1:
			who += ", task " + tasks[0]
		default:
			who += fmt.Sprintf(", task %s and %d more", tasks[0], len(tasks)-1)
		}
		who += ")"
	}
	doing := "writing"
	if known && holder.Reading {
		doing = "reading"
	}
	return fmt.Sprintf("%s waits for %s, which is %s %s", task, who, doing, key.subject)
}

// outputLockReadWaitMessage is the one line an exclusive acquisition prints
// while readers hold the key. Readers record no holder, so it names none.
func outputLockReadWaitMessage(task string, key outputLockKey) string {
	return fmt.Sprintf("%s waits for another putnami process, which is reading %s", task, key.subject)
}

// heldOutputLocksKey carries a task's heldOutputLocksEnv value to runJob and
// to the preBuild hook.
type heldOutputLocksKey struct{}

// withHeldOutputLocks returns ctx carrying the heldOutputLocksEnv value runJob
// sets on the subprocess. An empty value leaves ctx unchanged.
func withHeldOutputLocks(ctx context.Context, value string) context.Context {
	if value == "" {
		return ctx
	}
	return context.WithValue(ctx, heldOutputLocksKey{}, value)
}

// heldOutputLocksValue is the heldOutputLocksEnv value ctx carries, or "".
func heldOutputLocksValue(ctx context.Context) string {
	value, _ := ctx.Value(heldOutputLocksKey{}).(string)
	return value
}

// applyHeldOutputLocks sets heldOutputLocksEnv from ctx, last, so neither the
// inherited environment nor a manifest's Env can state another value. Without
// a value in ctx the environment is returned unchanged.
func applyHeldOutputLocks(ctx context.Context, env []string) []string {
	value := heldOutputLocksValue(ctx)
	if value == "" {
		return env
	}
	return setEnv(env, heldOutputLocksEnv, value)
}

// heldOutputLocksHookEnv is the environment a preBuild hook receives after
// its manifest's Env: heldOutputLocksEnv from ctx, or nothing, in which case
// the hook inherits the session's own value like the subprocess does.
func heldOutputLocksHookEnv(ctx context.Context) []string {
	value := heldOutputLocksValue(ctx)
	if value == "" {
		return nil
	}
	return []string{heldOutputLocksEnv + "=" + value}
}

// announceOutputLockWait delivers a contended task-output lock's wait line.
func (s *Scheduler) announceOutputLockWait(message string) {
	if s.onOutputLockWait != nil {
		s.onOutputLockWait(message)
		return
	}
	printOutputLockWait(message)
}

// preBuildHookKey names the extension+project pair whose preBuild hook a
// session runs at most once (runPreBuildHook's slot key).
func preBuildHookKey(job *jobmodel.ScheduledJob) string {
	return job.Extension.Name + ":" + job.Project.Name
}

// preparationWritesProjectTree reports whether preparing job writes its
// project tree: this session has not yet started the extension's preBuild hook
// for the project (runPreBuildHook runs it with the project as its working
// directory and .gen as its output root), or refreshVersionFile has not yet
// stamped the project in this session. A hook slot and versionFiles[project]
// are only created inside a preparation that already holds the project key,
// so a task that reads them absent takes the key, and a task that reads them
// present writes nothing: it waits for the session's hook run or skips the
// stamp. A source-bound task always writes it: its preparation brings the
// project's stamp to the current tree (restampSourceBinding).
func (s *Scheduler) preparationWritesProjectTree(job *jobmodel.ScheduledJob) bool {
	if job == nil || job.Project == nil {
		return false
	}
	if cachekey.TaskIsSourceBound(job) {
		return true
	}
	if job.Extension != nil && job.Extension.Hooks != nil && job.Extension.Hooks.PreBuild != nil {
		s.hooksMu.Lock()
		_, started := s.hookSlots[preBuildHookKey(job)]
		s.hooksMu.Unlock()
		if !started {
			return true
		}
	}
	s.versionFilesMu.Lock()
	defer s.versionFilesMu.Unlock()
	return !s.versionFiles[job.Project.Path]
}

// lockTaskOutputs acquires the task-output locks the jobs need; preparing and
// reading are as for keysFor. It returns ctx carrying the value the preBuild
// hook and the subprocesses inherit, and the hold, nil on error.
func (s *Scheduler) lockTaskOutputs(
	ctx context.Context,
	jobs []*jobmodel.ScheduledJob,
	preparing func(*jobmodel.ScheduledJob) bool,
	reading bool,
) (context.Context, *outputLockHold, error) {
	hold, err := s.outputLocks.acquire(ctx, jobs, preparing, reading)
	if err != nil {
		return ctx, nil, err
	}
	return withHeldOutputLocks(ctx, hold.value()), hold, nil
}

// lockFollowerOutputs acquires the keys a follower of a plan-level shared node
// holds until its capture (acquireCapture), and returns ctx as lockTaskOutputs
// does.
func (s *Scheduler) lockFollowerOutputs(ctx context.Context, job *jobmodel.ScheduledJob) (context.Context, *outputLockHold, error) {
	hold, err := s.outputLocks.acquireCapture(ctx, job)
	if err != nil {
		return ctx, nil, err
	}
	return withHeldOutputLocks(ctx, hold.value()), hold, nil
}
