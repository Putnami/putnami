package compose

import (
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.putnami.dev/sdk/extension/dbtestenv"
	"go.putnami.dev/tooling/dev/internal/proxy"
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
	// serveable projects and their upstream (planSystem).
	Selection Selection
	// Home is the Putnami home whose serve state the composition uses. With a
	// home, the run that takes the worktree's serve lock is
	// its primary run: its members' addresses are on the ports the worktree's
	// record remembers, its front proxy routes their names, and their
	// databases are kept for the worktree under KeepDatabases. Without one, or
	// when another run holds the lock, the run is secondary: ephemeral ports,
	// no front proxy, a database per run.
	Home string
	// TargetPort, when set, is the port of the selected member's address when
	// the selection has exactly one, for this run only: 0 picks an ephemeral
	// port, and the worktree's record keeps what it remembers.
	TargetPort *int
	// Watch has the selected members watch their files, and every member when
	// the selection is the whole workspace. Other members never watch.
	Watch bool
	// KeepRunning keeps the composition up when a member fails before it is
	// ready: the member is reported, its dependants still start, and Up
	// returns the composition. Without it, the first member that fails fails
	// Up and tears everything down.
	KeepRunning bool
	// KeepDatabases keeps each member's databases for the worktree
	// (keptDatabaseName) rather than dropping them at the end, on a primary
	// run only; ResetDatabases drops and recreates the selected members' kept
	// databases first.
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
	// FailOnDrift has every member's serve run take --fail-on-drift.
	FailOnDrift bool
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
	reap     func(workspaceRoot string) []reapedLease
}

func defaultUpDeps() upDeps {
	return upDeps{
		provider: func() databaseProvider { return dbtestenv.SelectProvider() },
		reap:     func(root string) []reapedLease { return reapOrphans(root, defaultReapDeps()) },
	}
}

// Composition is a running composition.
type Composition struct {
	id        string
	root      string
	plan      *Plan
	lease     *leaseHandle
	databases *databaseSet
	addresses *addresses
	runtimes  []*memberRuntime
	reaped    []reapedLease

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
	var reaped []reapedLease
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
	if os.Getenv(configDataEnv) != "" {
		return nil, newError(CodeConfigDataConflict, "", PhasePlan,
			configDataEnv+" is already set in this environment; putnami injects it and refuses to merge or replace a value it does not own")
	}

	root := opts.Workspace.Root
	reaped = deps.reap(root)

	plan, err := planSystem(opts.Workspace, opts.Selection)
	if err != nil {
		return nil, err
	}
	markWatch(plan, opts.Watch, opts.Selection.WholeWorkspace)
	if opts.Executable == "" {
		return nil, newError(CodeStartFailed, "", PhasePlan, "no putnami executable to start the members' serve runs with")
	}

	addrs, err := openWorktree(opts.Home, root)
	if err != nil {
		return nil, err
	}
	var fixed *Member
	if opts.TargetPort != nil && plan.Target != nil {
		fixed = plan.Target
	}
	if err := addrs.allocate(ctx, plan, fixed); err != nil {
		_ = addrs.close(context.Background())
		return nil, err
	}

	lease, err := createLease(root, strings.Join(plan.SelectedIDs(), ","))
	if err != nil {
		_ = addrs.close(context.Background())
		return nil, newError(CodeLeaseFailed, "", PhasePlan, err.Error())
	}
	c := &Composition{
		id:        lease.lease.ID,
		root:      root,
		plan:      plan,
		lease:     lease,
		addresses: addrs,
		reaped:    reaped,
		pgids:     make(map[int]trackedGroup),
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
	provider := deps.provider()
	if opts.KeepDatabases && addrs.run == RunPrimary {
		mode.keepKey = addrs.key
		// On a provider that creates databases, the record names the kept
		// ones before any is created, so one created by a provisioning that
		// fails halfway is still collected with its worktree; dropping a name
		// never created drops nothing. A shared server keeps none.
		if _, isolates := provider.(dbtestenv.DatabaseIsolator); isolates {
			if err := addrs.recordDatabases(ctx, keptDatabaseNames(addrs.key, plan)); err != nil {
				return fail(err)
			}
		}
	}
	c.databases, err = provisionDatabases(ctx, c.id, plan, lease, provider, mode)
	if err != nil {
		return fail(err)
	}
	addrs.collect(c.databases.dropKept)

	if err := c.openAddresses(ctx, opts, fixed); err != nil {
		return fail(err)
	}

	for _, wave := range plan.Waves {
		runtimes := make([]*memberRuntime, 0, len(wave))
		for _, member := range wave {
			document, sections, err := configData(member, plan)
			if err != nil {
				return fail(err)
			}
			memberID := member.Project.ID
			if member.Watch {
				// A watched member restarts on each change: a page open on its
				// address reloads once it serves again.
				addrs.members[memberID].ReloadPages()
			}
			rt := newMemberRuntime(member, addrs.members[memberID], memberEnv(!member.Watch, document), sections, member.Watch)
			rt.stateChanged = func(state string) { addrs.setState(memberID, state) }
			rt.executable, rt.root, rt.logs, rt.failures = opts.Executable, root, opts.Logs, opts.Failures
			rt.args = serveRunArgs(member, opts)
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
		rt.member.BackendPort = rt.address.Backend()
	}
	return c, nil
}

// openAddresses opens the address of every member, the fixed member's first
// so its port is its own, records the ports in the lease, gives each excluded
// project upstream of a member its address, and opens the front proxy of a
// primary run. Every dependant's CONFIG_DATA is complete once it returns.
func (c *Composition) openAddresses(ctx context.Context, opts Options, fixed *Member) error {
	addrs, plan := c.addresses, c.plan
	order := slices.Clone(plan.Members)
	if fixed != nil {
		order = append([]*Member{fixed}, slices.DeleteFunc(order, func(m *Member) bool { return m == fixed })...)
	}
	for _, member := range order {
		var port *int
		if member == fixed {
			port = opts.TargetPort
		}
		listener, err := addrs.listen(ctx, member, port)
		if err != nil {
			return err
		}
		addrs.members[member.Project.ID] = listener
		member.Address = listener.Address()
		if err := c.lease.update(func(l *Lease) { l.ProxyPorts = append(l.ProxyPorts, listener.Port()) }); err != nil {
			return newError(CodeLeaseFailed, member.Project.ID, PhaseProxies, err.Error())
		}
	}
	for _, excluded := range plan.Excluded {
		excluded.Address = proxyAddress(addrs.excludedPort(opts.Home, excluded.Project.ID))
	}

	serveable := opts.Selection.Serveable
	if serveable == nil {
		serveable = plan.ProjectIDs()
	}
	named := slices.Concat(plan.ProjectIDs(), excludedIDs(plan))
	addrs.names = proxy.DeriveNames(projectsOf(opts.Workspace, serveable), projectsOf(opts.Workspace, named))
	if addrs.worktree == nil {
		return nil
	}
	entries := make([]proxy.Entry, 0, len(named))
	for _, member := range plan.Members {
		entries = append(entries, proxy.Entry{
			ProjectID: member.Project.ID, Path: member.Project.Path, Names: addrs.names[member.Project.ID],
			Address: member.Address, State: proxy.StateStarting,
		})
	}
	for _, excluded := range plan.Excluded {
		entries = append(entries, proxy.Entry{
			ProjectID: excluded.Project.ID, Path: excluded.Project.Path, Names: addrs.names[excluded.Project.ID],
			Address: excluded.Address, State: proxy.StateExcluded,
			Command: excludedCommand(excluded.Project.ID, portOf(excluded.Address)),
		})
	}
	return addrs.openFront(ctx, entries)
}

// proxyAddress is the address of a member port.
func proxyAddress(port int) string {
	return "http://127.0.0.1:" + strconv.Itoa(port)
}

// excludedIDs are the ids of the plan's excluded upstream projects.
func excludedIDs(plan *Plan) []string {
	ids := make([]string, 0, len(plan.Excluded))
	for _, excluded := range plan.Excluded {
		ids = append(ids, excluded.Project.ID)
	}
	return ids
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
	runBounded(waveCtx, opts.Concurrency, len(runtimes), func(i int, release func()) {
		rt := runtimes[i]
		if waveCtx.Err() != nil {
			release()
			errs[i] = canceledBeforeReady(rt.member.Project.ID, waveCtx.Err())
			return
		}
		if err := rt.start(); err != nil {
			release()
			errs[i] = newError(CodeStartFailed, rt.member.Project.ID, PhaseStart, err.Error())
		} else {
			// The slot bounds the preparation: once the serve step started,
			// or the run failed or ended first, another member prepares
			// while this one waits for its ready event.
			rt.waitPrepared(waveCtx)
			release()
			errs[i] = rt.waitReady(waveCtx, opts.ReadyTimeout)
		}
		rt.startOver.Store(true)
		rt.publishState()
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
// returns once every call returned. A call holds its slot until it calls
// release, or returns; release may be called more than once. A call waiting
// for its turn when ctx is done still runs, so it can record why it did not
// start.
func runBounded(ctx context.Context, limit, n int, run func(i int, release func())) {
	slots := make(chan struct{}, max(limit, 1))
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release := func() {}
			select {
			case slots <- struct{}{}:
				var once sync.Once
				release = func() { once.Do(func() { <-slots }) }
			case <-ctx.Done():
			}
			defer release()
			run(i, release)
		}()
	}
	wg.Wait()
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

// Endpoint returns the stable address of a member.
func (c *Composition) Endpoint(projectID string) (string, bool) {
	member, ok := c.plan.Member(projectID)
	if !ok || member.Address == "" {
		return "", false
	}
	return member.Address, true
}

// Run is RunPrimary or RunSecondary.
func (c *Composition) Run() string { return c.addresses.runKind() }

// FrontURL is the index of the worktree's front proxy, empty on a secondary
// run.
func (c *Composition) FrontURL() string { return c.addresses.frontURL() }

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
	// announced readiness again; its address answers 503.
	StateDown = "down"
)

// memberFailure is why a member failed its start: the code, the phase and
// the message of its error, never its output.
type memberFailure struct {
	Code    string `json:"code"`
	Phase   string `json:"phase"`
	Message string `json:"message"`
}

// memberStatus is one member as a composition reports it. It carries no
// configuration value, connection string or password.
type memberStatus struct {
	Project string `json:"project"`
	// Address is the member's stable address, for programs.
	Address string `json:"address"`
	// URLs are the front proxy's URLs of the member, for people; none on a
	// secondary run, or for a member without a name.
	URLs           []string       `json:"urls"`
	BackendPort    int            `json:"backendPort"`
	State          string         `json:"state"`
	Selected       bool           `json:"selected"`
	Watch          bool           `json:"watch"`
	Databases      []string       `json:"databases"`
	ConfigSections []string       `json:"configSections"`
	ReadyMs        int64          `json:"readyMs"`
	Failure        *memberFailure `json:"failure,omitempty"`
	Notes          []string       `json:"notes,omitempty"`
	// databaseAccess is the databases as the human output names them.
	databaseAccess []databaseAccess
}

// excludedStatus is an excluded project upstream of a member: its address,
// which its dependants receive, its front URLs, and the command that serves
// it there.
type excludedStatus struct {
	Project string   `json:"project"`
	Address string   `json:"address"`
	URLs    []string `json:"urls"`
	Command string   `json:"command"`
}

// Status is the structured projection of a composition.
type Status struct {
	ID string `json:"id"`
	// Run is RunPrimary or RunSecondary; Front the index of the worktree's
	// front proxy, empty on a secondary run.
	Run   string `json:"run"`
	Front string `json:"front,omitempty"`
	// Selected are the selected members; Skipped the selected projects that
	// are not serveable, which the composition does not start; Excluded the
	// excluded projects upstream of a member.
	Selected  []string         `json:"selected"`
	Skipped   []string         `json:"skipped"`
	Excluded  []excludedStatus `json:"excluded"`
	Members   []memberStatus   `json:"members"`
	Isolation string           `json:"isolation"`
	Cleanup   *CleanupReport   `json:"cleanup,omitempty"`
	Reaped    []reapedLease    `json:"reaped,omitempty"`
}

// Status reports the composition's members as they are now.
func (c *Composition) Status() Status {
	status := Status{
		ID:        c.id,
		Run:       c.addresses.runKind(),
		Front:     c.addresses.frontURL(),
		Selected:  c.plan.SelectedIDs(),
		Skipped:   append([]string{}, c.plan.Skipped...),
		Excluded:  make([]excludedStatus, 0, len(c.plan.Excluded)),
		Members:   make([]memberStatus, 0, len(c.plan.Members)),
		Isolation: c.Isolation(),
		Reaped:    c.reaped,
	}
	for _, excluded := range c.plan.Excluded {
		status.Excluded = append(status.Excluded, excludedStatus{
			Project: excluded.Project.ID,
			Address: excluded.Address,
			URLs:    c.addresses.urls(excluded.Project.ID),
			Command: excludedCommand(excluded.Project.ID, portOf(excluded.Address)),
		})
	}
	for i, member := range c.plan.Members {
		entry := memberStatus{
			Project:        member.Project.ID,
			Address:        member.Address,
			URLs:           c.addresses.urls(member.Project.ID),
			State:          StateDown,
			Selected:       member.Selected,
			Watch:          member.Watch,
			Databases:      []string{},
			ConfigSections: []string{},
			Notes:          member.notes,
		}
		for _, binding := range member.Databases {
			entry.Databases = append(entry.Databases, binding.Datasource)
			entry.databaseAccess = append(entry.databaseAccess, binding.access)
		}
		if i < len(c.runtimes) {
			rt := c.runtimes[i]
			entry.BackendPort = rt.address.Backend()
			if rt.isServing() {
				entry.State = StateReady
			}
			entry.ReadyMs = rt.readyMs.Load()
			entry.ConfigSections = append(entry.ConfigSections, rt.sections...)
			if err := rt.startError(); err != nil {
				entry.Failure = &memberFailure{Code: err.Code, Phase: err.Phase, Message: err.Message}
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
// reverse start order (each run stops its serve step), closes the members'
// addresses and the front proxy, drops the databases of this run, releases
// the lease, and lets the worktree's lock go. Anything that survives is named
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

	leftovers = append(leftovers, c.addresses.close(ctx)...)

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
