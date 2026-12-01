package compose

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"go.putnami.dev/sdk/extension/dbtestenv"
)

// DefaultReadyTimeout bounds each member's wait for its typed ready event.
const DefaultReadyTimeout = 60 * time.Second

// memberStopTimeout bounds how long Close waits for a member's serve run to
// exit after SIGTERM, before it sends SIGKILL. The run stops its serve step
// with SIGTERM and SIGKILL after five seconds, and forces its own exit after
// ten, so this is a hang detector, not a grace period.
const memberStopTimeout = 30 * time.Second

// teardownTimeout bounds a composition's teardown, after it stopped or after
// its start failed. putnami waits 90s for the interactive command it runs this
// executable as to exit after a signal, then kills it; the teardown ends 15s
// before that, so the composition reports what it left behind and releases its
// lease itself.
const teardownTimeout = 75 * time.Second

// Cleanup states.
const (
	CleanupClean   = "clean"
	CleanupPartial = "partial"
)

// Options configure one composition.
type Options struct {
	// Workspace is the membership the composition plans against; its root is
	// the workspace the composition runs in.
	Workspace *Workspace
	// Selection is what the composition serves: its members are the selected
	// serveable projects and their upstream (PlanSystem).
	Selection Selection
	// ProxyPort is the proxy port of the selected member when the selection
	// has exactly one; 0 picks an ephemeral port. Every other member's proxy
	// takes an ephemeral port. DefaultTargetProxyPort is the value a caller
	// that was given none uses.
	ProxyPort int
	// Watch has the selected members watch their files, and every member when
	// the selection is the whole workspace. Other members never watch.
	Watch bool
	// KeepRunning keeps the composition up when a member fails before it is
	// ready: the member is reported, its dependants still start, and Up
	// returns the composition. Without it, the first member that fails fails
	// Up and tears everything down.
	KeepRunning bool
	// KeepDatabases keeps each member's databases for the worktree
	// (keptDatabaseName) rather than dropping them at the end; ResetDatabases
	// drops and recreates the selected members' kept databases first.
	KeepDatabases  bool
	ResetDatabases bool
	// MemberArgs are the per-project flags of the serve verb the invocation
	// carries, which the selected members' serve runs take as they are.
	MemberArgs []string
	// Profile is the deployment profile every member's serve run takes as
	// --profile; empty passes none.
	Profile string
	// NoCache has every member's serve run take --no-cache.
	NoCache bool
	// Concurrency bounds the members a wave prepares at once; zero is the
	// machine's CPU count.
	Concurrency int
	// ReadyTimeout bounds each member's wait for its ready event; zero is
	// DefaultReadyTimeout.
	ReadyTimeout time.Duration
	// Executable is the putnami CLI each member's serve run starts. It is
	// required: a composition never guesses which CLI serves its members.
	Executable string
	// Logs receives each member's serve log, the text its serve run renders
	// on stderr as `putnami serve` renders it. Nil discards it; a failure keeps
	// its last lines either way (Error.Detail).
	Logs io.Writer
	// Failures receives, once a member's serve run failed its preparation,
	// the member, why, and the output of the step that failed: its log events,
	// diagnostics and error from the session stream. When no step failed, as
	// when the run refused its arguments, it receives the last lines the run
	// wrote. Steps that succeeded and the serve log never reach it. Nil reports
	// none. A caller that discards Logs sets it so a failed preparation still
	// says why.
	Failures io.Writer
	// MemberDown is told each time a member's serve ends while the
	// composition runs, once its start is over: the serve step's own end, or
	// the serve run's exit. Nil reports none.
	MemberDown func(*Error)
	// Verbose, Quiet and NoColor are the caller's --verbose, --quiet and
	// --no-color, which each member's serve run takes as its own: they shape
	// the text it renders on stderr.
	Verbose bool
	Quiet   bool
	NoColor bool
}

// CleanupReport is what a composition's teardown left behind.
type CleanupReport struct {
	State     string   `json:"state"`
	Leftovers []string `json:"leftovers,omitempty"`
}

// upDeps are the effects Up acts through, replaceable in tests.
type upDeps struct {
	provider func() databaseProvider
	reap     func(workspaceRoot string) []ReapedLease
}

func defaultUpDeps() upDeps {
	return upDeps{
		provider: func() databaseProvider { return dbtestenv.SelectProvider() },
		reap:     ReapOrphans,
	}
}

// Composition is a running composition.
type Composition struct {
	id        string
	root      string
	plan      *Plan
	lease     *leaseHandle
	databases *databaseSet
	proxies   []*proxy
	runtimes  []*memberRuntime
	reaped    []ReapedLease

	// pgMu orders every change to the recorded process groups, in memory and
	// in the lease, so a release never removes a record made after its check.
	pgMu  sync.Mutex
	pgids map[int]trackedGroup

	closeOnce sync.Once
	report    CleanupReport
}

// Up starts a composition: it reaps orphaned compositions, plans the
// members, provisions the databases, starts one proxy per member, then starts
// each member as an ordinary serve run of the putnami CLI, wave by wave: a
// member starts once every member upstream of it is ready, or has failed under
// Options.KeepRunning, and a wave prepares at most Options.Concurrency members
// at once. The serve run prepares the member's serve pipeline and starts its
// serve step: only the engine starts a serve step.
//
// On failure everything already started is torn down before Up returns the
// error, a *Error which names the member and the phase and, once anything was
// acquired, carries the teardown report (Error.Cleanup).
func Up(ctx context.Context, opts Options) (*Composition, error) {
	return up(ctx, opts, defaultUpDeps())
}

func up(ctx context.Context, opts Options, deps upDeps) (composition *Composition, err error) {
	var reaped []ReapedLease
	defer func() {
		var composeErr *Error
		if err != nil && errors.As(err, &composeErr) {
			composeErr.Reaped = reaped
		}
	}()
	if opts.Workspace == nil {
		return nil, newError(CodeUnknownMember, "", PhasePlan, "no workspace to compose")
	}
	if opts.ReadyTimeout <= 0 {
		opts.ReadyTimeout = DefaultReadyTimeout
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = runtime.NumCPU()
	}
	if os.Getenv(ConfigDataEnv) != "" {
		return nil, newError(CodeConfigDataConflict, "", PhasePlan,
			ConfigDataEnv+" is already set in this environment; putnami injects it and refuses to merge or replace a value it does not own")
	}

	root := opts.Workspace.Root
	reaped = deps.reap(root)

	plan, err := PlanSystem(opts.Workspace, opts.Selection)
	if err != nil {
		return nil, err
	}
	markWatch(plan, opts.Watch, opts.Selection.WholeWorkspace)
	if opts.Executable == "" {
		return nil, newError(CodeStartFailed, "", PhasePlan, "no putnami executable to start the members' serve runs with")
	}

	lease, err := createLease(root, strings.Join(plan.SelectedIDs(), ","))
	if err != nil {
		return nil, newError(CodeLeaseFailed, "", PhasePlan, err.Error())
	}
	c := &Composition{
		id:     lease.lease.ID,
		root:   root,
		plan:   plan,
		lease:  lease,
		reaped: reaped,
		pgids:  make(map[int]trackedGroup),
	}
	// fail tears down what the start acquired and reports that teardown on the
	// error, so a caller that records cleanup (qualify --target local) states
	// what a failed start left behind instead of assuming nothing.
	fail := func(err error) (*Composition, error) {
		teardown, stop := context.WithTimeout(context.Background(), teardownTimeout)
		defer stop()
		report := c.Close(teardown)
		var composeErr *Error
		if !errors.As(err, &composeErr) {
			composeErr = newError(CodeStartFailed, "", PhaseStart, err.Error())
			err = composeErr
		}
		composeErr.ID, composeErr.Cleanup = c.id, &report
		return nil, err
	}

	mode := databaseMode{reset: opts.ResetDatabases}
	if opts.KeepDatabases {
		mode.keepRoot = worktreeRoot(root)
	}
	c.databases, err = provisionDatabases(ctx, c.id, plan, lease, deps.provider(), mode)
	if err != nil {
		return fail(err)
	}

	for _, member := range plan.Members {
		port := 0
		if member == plan.Target {
			port = opts.ProxyPort
		}
		p, err := startProxy(member.Project.ID, port)
		if err != nil {
			return fail(err)
		}
		c.proxies = append(c.proxies, p)
		member.ProxyURL = p.URL()
		if err := lease.update(func(l *Lease) { l.ProxyPorts = append(l.ProxyPorts, p.port) }); err != nil {
			return fail(newError(CodeLeaseFailed, member.Project.ID, PhaseProxies, err.Error()))
		}
	}

	index := 0
	for _, wave := range plan.Waves {
		runtimes := make([]*memberRuntime, 0, len(wave))
		for _, member := range wave {
			document, sections, err := configData(member, plan)
			if err != nil {
				return fail(err)
			}
			rt := newMemberRuntime(member, c.proxies[index], memberEnv(!member.Watch, document), sections, member.Watch)
			index++
			rt.executable, rt.root, rt.logs, rt.failures = opts.Executable, root, opts.Logs, opts.Failures
			rt.args = serveRunArgs(member, opts)
			memberID := member.Project.ID
			rt.observeProcess = func(pgid int, leaderStart string) { c.recordProcessGroup(memberID, pgid, leaderStart) }
			rt.releaseProcess = c.releaseProcessGroup
			if opts.MemberDown != nil {
				rt.watchDown(opts.MemberDown)
			}
			c.runtimes = append(c.runtimes, rt)
			runtimes = append(runtimes, rt)
		}
		if err := c.startWave(ctx, runtimes, opts); err != nil {
			return fail(err)
		}
	}
	for _, rt := range c.runtimes {
		rt.member.BackendPort = rt.proxy.backendPort()
	}
	return c, nil
}

// markWatch has the selected members watch, and every member when the
// selection is the whole workspace; nothing watches without watch.
func markWatch(plan *Plan, watch, wholeWorkspace bool) {
	for _, member := range plan.Members {
		member.Watch = watch && (member.Selected || wholeWorkspace)
	}
}

// startWave starts the members of one wave, at most opts.Concurrency at a
// time, and waits for each one's ready event. Under opts.KeepRunning a member
// that fails is recorded on its runtime (startErr) and the wave goes on;
// otherwise the first failure stops the wave and is returned. A canceled ctx
// always ends the start.
func (c *Composition) startWave(ctx context.Context, runtimes []*memberRuntime, opts Options) error {
	waveCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make([]error, len(runtimes))
	var firstMu sync.Mutex
	first := -1
	runBounded(waveCtx, opts.Concurrency, len(runtimes), func(i int) {
		rt := runtimes[i]
		if waveCtx.Err() != nil {
			errs[i] = canceledBeforeReady(rt.member.Project.ID, waveCtx.Err())
			return
		}
		if err := rt.start(); err != nil {
			errs[i] = newError(CodeStartFailed, rt.member.Project.ID, PhaseStart, err.Error())
		} else {
			errs[i] = rt.waitReady(waveCtx, opts.ReadyTimeout)
		}
		rt.startOver.Store(true)
		if errs[i] != nil && !opts.KeepRunning {
			firstMu.Lock()
			if first < 0 {
				first = i
				cancel()
			}
			firstMu.Unlock()
		}
	})
	if err := ctx.Err(); err != nil {
		for _, waveErr := range errs {
			if waveErr != nil {
				return waveErr
			}
		}
		return newError(CodeStartFailed, "", PhaseReadiness, "canceled while starting: "+err.Error())
	}
	if first >= 0 {
		return errs[first]
	}
	for i, err := range errs {
		if err != nil {
			runtimes[i].setStartErr(err)
		}
	}
	return nil
}

// runBounded calls run for each index below n, at most limit at a time, and
// returns once every call returned. A call waiting for its turn when ctx is
// done still runs, so it can record why it did not start.
func runBounded(ctx context.Context, limit, n int, run func(i int)) {
	slots := make(chan struct{}, max(limit, 1))
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
			}
			run(i)
		}()
	}
	wg.Wait()
}

// worktreeRoot is the root a composition keeps databases for: the workspace
// root, absolute and with its symbolic links resolved when they resolve.
func worktreeRoot(root string) string {
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	return root
}

// trackedGroup is a member's process group as the composition recorded it: its
// serve run's, or a serve step's.
type trackedGroup struct {
	member string
	// leaderStart identifies the group's leader (proctree.StartTime); empty when
	// it could not be read, which leaves the group unconfirmable.
	leaderStart string
}

// recordProcessGroup adds a member's process group to the lease, with its
// leader's start time, before anything else can happen to it: the serve run's
// own group as it starts, and each serve step's as the run's session stream
// names it.
func (c *Composition) recordProcessGroup(member string, pgid int, leaderStart string) {
	c.pgMu.Lock()
	defer c.pgMu.Unlock()
	c.pgids[pgid] = trackedGroup{member: member, leaderStart: leaderStart}
	_ = c.lease.update(func(l *Lease) { l.recordGroup(pgid, leaderStart) })
}

// releaseProcessGroup forgets a member's process group once its process ended
// and nothing of the group runs any more, so a composition never keeps an id
// the host can hand to another process: every watch restart releases the
// group of the serve step it replaces. A group that outlives its process stays
// recorded; its leader is gone, so a later teardown or reap names it instead of
// signaling it.
func (c *Composition) releaseProcessGroup(pgid int) {
	if len(waitForGroups([]int{pgid}, groupReleaseWait)) > 0 {
		return
	}
	c.pgMu.Lock()
	defer c.pgMu.Unlock()
	// Checked again under the lock: a member that spawned since and was handed
	// the same id recorded its own group, which is running.
	if processGroupAlive(pgid) {
		return
	}
	delete(c.pgids, pgid)
	_ = c.lease.update(func(l *Lease) { l.forgetGroup(pgid) })
}

// ID is the composition's 16-hex identity; its databases and lease carry it.
func (c *Composition) ID() string { return c.id }

// Isolation reports how the members' databases are isolated.
func (c *Composition) Isolation() string {
	if c.databases == nil || c.databases.isolation == "" {
		return IsolationNone
	}
	return c.databases.isolation
}

// Endpoint returns the stable proxy URL of a member.
func (c *Composition) Endpoint(projectID string) (string, bool) {
	member, ok := c.plan.Member(projectID)
	if !ok || member.ProxyURL == "" {
		return "", false
	}
	return member.ProxyURL, true
}

// Wait returns once ctx is done. A member that fails meanwhile leaves the
// composition running: Options.MemberDown reports it, and Down names the
// members that are down when the composition stops.
func (c *Composition) Wait(ctx context.Context) {
	<-ctx.Done()
}

// Down lists, in start order, the members that are not up at this moment: a
// member that failed, or one whose serve step stopped and has not announced
// readiness again. A member up whose claim named no endpoint, such as a
// worker, is not down.
func (c *Composition) Down() []string {
	var down []string
	for _, rt := range c.runtimes {
		if !rt.isServing() {
			down = append(down, rt.member.Project.ID)
		}
	}
	return down
}

// WaitStartup returns once a member's application reported completed startup:
// a typed ready event whose target is workload, which the Go and TypeScript
// application frameworks emit only after every plugin starter and module start
// hook returned. The member's readiness (its first claim, which is all Up
// waits for) is not that report: a server claim states only that a listener is
// bound. WaitStartup fails with CodeMemberExited when the member's serve step
// ends first, returns ctx's error when ctx is done first, and fails with
// CodeUnknownMember for a project that is not a member.
func (c *Composition) WaitStartup(ctx context.Context, projectID string) error {
	for _, rt := range c.runtimes {
		if rt.member.Project.ID == projectID {
			return rt.waitStartup(ctx)
		}
	}
	return newError(CodeUnknownMember, projectID, PhaseReadiness, "the project is not a member of this composition")
}

// Member states a composition reports.
const (
	// StateReady: the member's serve step announced readiness and runs.
	StateReady = "ready"
	// StateDown: the member failed, or its serve step stopped and has not
	// announced readiness again; its proxy answers 503.
	StateDown = "down"
)

// MemberFailure is why a member failed its start: the code, the phase and
// the message of its error, never its output.
type MemberFailure struct {
	Code    string `json:"code"`
	Phase   string `json:"phase"`
	Message string `json:"message"`
}

// MemberStatus is one member as a composition reports it. It carries no
// configuration value, connection string or password.
type MemberStatus struct {
	Project        string         `json:"project"`
	ProxyURL       string         `json:"proxyUrl"`
	BackendPort    int            `json:"backendPort"`
	State          string         `json:"state"`
	Selected       bool           `json:"selected"`
	Watch          bool           `json:"watch"`
	Databases      []string       `json:"databases"`
	ConfigSections []string       `json:"configSections"`
	ReadyMs        int64          `json:"readyMs"`
	Failure        *MemberFailure `json:"failure,omitempty"`
	Notes          []string       `json:"notes,omitempty"`
}

// Status is the structured projection of a composition.
type Status struct {
	ID string `json:"id"`
	// Selected are the selected members; Skipped the selected projects that
	// are not serveable, which the composition does not start.
	Selected  []string       `json:"selected"`
	Skipped   []string       `json:"skipped"`
	Members   []MemberStatus `json:"members"`
	Isolation string         `json:"isolation"`
	Cleanup   *CleanupReport `json:"cleanup,omitempty"`
	Reaped    []ReapedLease  `json:"reaped,omitempty"`
}

// Status reports the composition's members as they are now.
func (c *Composition) Status() Status {
	status := Status{
		ID:        c.id,
		Selected:  c.plan.SelectedIDs(),
		Skipped:   append([]string{}, c.plan.Skipped...),
		Members:   make([]MemberStatus, 0, len(c.plan.Members)),
		Isolation: c.Isolation(),
		Reaped:    c.reaped,
	}
	for i, member := range c.plan.Members {
		entry := MemberStatus{
			Project:        member.Project.ID,
			ProxyURL:       member.ProxyURL,
			State:          StateDown,
			Selected:       member.Selected,
			Watch:          member.Watch,
			Databases:      []string{},
			ConfigSections: []string{},
			Notes:          member.notes,
		}
		for _, binding := range member.Databases {
			entry.Databases = append(entry.Databases, binding.Datasource)
		}
		if i < len(c.runtimes) {
			rt := c.runtimes[i]
			entry.BackendPort = rt.proxy.backendPort()
			if rt.isServing() {
				entry.State = StateReady
			}
			entry.ReadyMs = rt.readyMs.Load()
			entry.ConfigSections = append(entry.ConfigSections, rt.sections...)
			if err := rt.startError(); err != nil {
				entry.Failure = &MemberFailure{Code: err.Code, Phase: err.Phase, Message: err.Message}
			}
		}
		status.Members = append(status.Members, entry)
	}
	return status
}

// StartFailures are the errors of the members that failed their start under
// Options.KeepRunning, in start order, with their output tails.
func (c *Composition) StartFailures() []*Error {
	var failures []*Error
	for _, rt := range c.runtimes {
		if err := rt.startError(); err != nil {
			failures = append(failures, err)
		}
	}
	return failures
}

// Close tears the composition down: it stops the members' serve runs in
// reverse start order (each run stops its serve step), closes the proxies,
// drops the databases, and releases the lease. Anything that survives is named
// in the report, whose state is then "partial", and stays recorded in the
// lease for the next invocation to reap. Close is idempotent.
func (c *Composition) Close(ctx context.Context) CleanupReport {
	c.closeOnce.Do(func() {
		c.report = c.close(ctx)
	})
	return c.report
}

func (c *Composition) close(ctx context.Context) CleanupReport {
	var leftovers []string
	for i := len(c.runtimes) - 1; i >= 0; i-- {
		if leftover := c.runtimes[i].stop(ctx); leftover != "" {
			leftovers = append(leftovers, leftover)
		}
	}

	for _, p := range c.proxies {
		if err := p.close(ctx); err != nil {
			leftovers = append(leftovers, err.Error())
		}
	}

	dropCtx, drop := context.WithTimeout(ctx, reapDropTimeout)
	dropLeftovers, undropped := c.databases.drop(dropCtx)
	leftovers = append(leftovers, dropLeftovers...)
	drop()

	// A recorded group whose id now names another process's group is not a
	// leftover of this composition; one whose leader is gone cannot be
	// confirmed and is named, never signaled.
	c.pgMu.Lock()
	pgids := make([]int, 0, len(c.pgids))
	for pgid := range c.pgids {
		pgids = append(pgids, pgid)
	}
	sort.Ints(pgids)
	survivors := make(map[int]bool)
	for _, pgid := range pgids {
		group := c.pgids[pgid]
		switch identifyGroup(pgid, group.leaderStart) {
		case groupOwned:
			survivors[pgid] = true
			leftovers = append(leftovers, describeProcessGroup(group.member, pgid))
		case groupUnverified:
			survivors[pgid] = true
			leftovers = append(leftovers, describeProcessGroup(group.member, pgid)+" (its leader is gone; not signaled)")
		}
	}
	c.pgMu.Unlock()

	if len(leftovers) == 0 {
		if err := c.lease.release(); err != nil {
			leftovers = append(leftovers, "lease "+c.lease.dir+" ("+err.Error()+")")
		}
		if len(leftovers) == 0 {
			return CleanupReport{State: CleanupClean}
		}
		return CleanupReport{State: CleanupPartial, Leftovers: leftovers}
	}

	// Keep what survived on record and let the lock go: the next invocation
	// reaps it once this process is gone.
	_ = c.lease.update(func(l *Lease) {
		l.keepGroups(func(pgid int) bool { return survivors[pgid] })
		l.Databases = append([]string{}, undropped...)
		l.ProxyPorts = []int{}
	})
	_ = c.lease.lock.Release()
	return CleanupReport{State: CleanupPartial, Leftovers: leftovers}
}
