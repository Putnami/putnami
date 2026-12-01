package compose

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.putnami.dev/tooling/dev/internal/proxy"
)

// Run kinds a composition reports (ADR 0005 §7).
const (
	// RunPrimary: the run holds its worktree's serve lock. Its members keep
	// the ports the worktree's record remembers, its front proxy routes their
	// names, and their databases are kept for the worktree.
	RunPrimary = "primary"
	// RunSecondary: another run holds the worktree's lock, or the caller asked
	// for none (qualify). Its members take ephemeral ports, it opens no front
	// proxy, gives each datasource a database of its own and writes no record.
	RunSecondary = "secondary"
)

// collectTimeout bounds the collection of the stale records a primary run's
// allocation found.
const collectTimeout = 5 * time.Second

// addresses is where a composition's members are reached: their listeners,
// the worktree's front proxy, and the worktree record behind them.
type addresses struct {
	run string
	// worktree is the primary run's hold on the worktree's record; nil on a
	// secondary run.
	worktree *proxy.Worktree
	// key is the worktree record's key, which names the kept databases.
	key   string
	front *proxy.Front
	names map[string]proxy.Names
	// members are the listeners of the members, by project id.
	members map[string]*proxy.Member
	// allocation is the primary run's allocation; zero on a secondary run.
	allocation proxy.Allocation
	// collected closes once the collection of stale records ended; nil when
	// none started.
	collected chan struct{}
}

// openWorktree takes the worktree's serve lock under home. An empty home, or
// a lock another run holds, makes the run secondary.
func openWorktree(home, root string) (*addresses, error) {
	a := &addresses{run: RunSecondary, key: proxy.WorktreeKey(root), members: map[string]*proxy.Member{}}
	if home == "" {
		return a, nil
	}
	worktree, err := proxy.Open(home, root, proxy.Options{})
	switch {
	case errors.Is(err, proxy.ErrSecondary):
		return a, nil
	case err != nil:
		return nil, proxyError("", PhaseProxies, err)
	}
	a.run, a.worktree, a.key = RunPrimary, worktree, worktree.Key()
	return a, nil
}

// proxyError is a proxy package failure as a composition error.
func proxyError(member, phase string, err error) *Error {
	var proxyErr *proxy.Error
	if errors.As(err, &proxyErr) {
		if member == "" {
			member = proxyErr.Member
		}
		return newError(proxyErr.Code, member, phase, proxyErr.Message)
	}
	return newError(CodeProxyFailed, member, phase, err.Error())
}

// allocate chooses, on a primary run, the ports of the members and of the
// excluded projects upstream of them, and the front port, in one step under
// the machine's allocation lock. The member a --port places (fixed) takes no
// derived port. An excluded project keeps its remembered port while it is
// busy: the developer is expected to run it there.
func (a *addresses) allocate(ctx context.Context, plan *Plan, fixed *Member) error {
	if a.worktree == nil {
		return nil
	}
	request := proxy.Request{Front: true}
	for _, member := range plan.Members {
		if member != fixed {
			request.Members = append(request.Members, member.Project.ID)
		}
	}
	for _, excluded := range plan.Excluded {
		request.Members = append(request.Members, excluded.Project.ID)
		request.Keep = append(request.Keep, excluded.Project.ID)
	}
	allocation, err := a.worktree.Allocate(ctx, request)
	if err != nil {
		return proxyError("", PhaseProxies, err)
	}
	a.allocation = allocation
	for _, id := range allocation.Moved {
		if member, ok := plan.Member(id); ok {
			member.notes = append(member.notes, fmt.Sprintf("its remembered port was busy or held; its address moved to port %d", allocation.Members[id]))
		}
	}
	return nil
}

// excludedPort is the port of an excluded project's address: the
// allocation's on a primary run; on a secondary run, the one the worktree's
// record remembers, else its preferred port.
func (a *addresses) excludedPort(home, projectID string) int {
	if port, ok := a.allocation.Members[projectID]; ok {
		return port
	}
	if home != "" {
		if record, err := proxy.ReadRecord(proxy.NewLayout(home).RecordPath(a.key)); err == nil {
			if port, ok := record.Members[projectID]; ok {
				return port
			}
		}
	}
	return proxy.PreferredMemberPort(projectID)
}

// listen opens a member's address: on fixedPort when the member has one, on
// its allocated port on a primary run, on an ephemeral port otherwise. A
// primary run whose allocated port was taken since forgets it and allocates
// that member again once.
func (a *addresses) listen(ctx context.Context, member *Member, fixedPort *int) (*proxy.Member, error) {
	id := member.Project.ID
	if fixedPort != nil {
		listener, err := proxy.ListenMember(id, *fixedPort)
		if err != nil {
			return nil, proxyError(id, PhaseProxies, err)
		}
		return listener, nil
	}
	port, allocated := a.allocation.Members[id]
	if a.worktree == nil || !allocated {
		listener, err := proxy.ListenMember(id, 0)
		if err != nil {
			return nil, proxyError(id, PhaseProxies, err)
		}
		return listener, nil
	}
	listener, err := proxy.ListenMember(id, port)
	if err == nil {
		return listener, nil
	}
	a.worktree.Forget(port)
	again, allocErr := a.worktree.Allocate(ctx, proxy.Request{Members: []string{id}})
	if allocErr != nil {
		return nil, proxyError(id, PhaseProxies, allocErr)
	}
	a.allocation.Members[id] = again.Members[id]
	member.notes = append(member.notes, fmt.Sprintf("port %d was taken before its address opened; its address moved to port %d", port, again.Members[id]))
	listener, err = proxy.ListenMember(id, again.Members[id])
	if err != nil {
		return nil, proxyError(id, PhaseProxies, err)
	}
	return listener, nil
}

// openFront opens the primary run's front proxy on its allocated port, once
// again on a newly allocated one when that port was taken since.
func (a *addresses) openFront(ctx context.Context, entries []proxy.Entry) error {
	if a.worktree == nil {
		return nil
	}
	front, err := proxy.ListenFront(a.allocation.FrontPort, entries)
	if err != nil {
		a.worktree.Forget(a.allocation.FrontPort)
		again, allocErr := a.worktree.Allocate(ctx, proxy.Request{Front: true})
		if allocErr != nil {
			return proxyError("", PhaseProxies, allocErr)
		}
		a.allocation.FrontPort = again.FrontPort
		if front, err = proxy.ListenFront(again.FrontPort, entries); err != nil {
			return proxyError("", PhaseProxies, err)
		}
	}
	a.front = front
	return nil
}

// runKind is RunPrimary or RunSecondary.
func (a *addresses) runKind() string {
	if a == nil {
		return RunSecondary
	}
	return a.run
}

// frontURL is the index's URL, empty without a front proxy.
func (a *addresses) frontURL() string {
	if a == nil || a.front == nil {
		return ""
	}
	return a.front.URL()
}

// urls are a project's front URLs, none without a front proxy.
func (a *addresses) urls(projectID string) []string {
	if a == nil || a.front == nil {
		return []string{}
	}
	urls := a.names[projectID].URLs(a.front.Port())
	if urls == nil {
		return []string{}
	}
	return urls
}

// setState shows a member's state in the index.
func (a *addresses) setState(projectID, state string) {
	if a != nil && a.front != nil {
		a.front.SetState(projectID, state)
	}
}

// recordDatabases names the kept databases in the worktree's record, beside
// those it already names.
func (a *addresses) recordDatabases(ctx context.Context, kept []string) error {
	if a.worktree == nil || len(kept) == 0 {
		return nil
	}
	err := a.worktree.Update(ctx, func(record *proxy.Record) {
		record.Databases = sortedUnique(append(record.Databases, kept...))
	})
	if err != nil {
		return proxyError("", PhaseDatabases, err)
	}
	return nil
}

// collect removes, in the background and within collectTimeout, the stale
// records the allocation found, dropping their kept databases through drop.
// close waits for it.
func (a *addresses) collect(drop proxy.DropDatabases) {
	if a.worktree == nil || len(a.allocation.Stale) == 0 {
		return
	}
	a.collected = make(chan struct{})
	go func() {
		defer close(a.collected)
		a.worktree.Collect(context.Background(), a.allocation.Stale, collectTimeout, drop)
	}()
}

// close closes every listener, waits for the collection, and lets the
// worktree's lock go. It names what it could not close.
func (a *addresses) close(ctx context.Context) []string {
	if a == nil {
		return nil
	}
	var leftovers []string
	ids := make([]string, 0, len(a.members))
	for id := range a.members {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if err := a.members[id].Close(ctx); err != nil {
			leftovers = append(leftovers, err.Error())
		}
	}
	if a.front != nil {
		if err := a.front.Close(ctx); err != nil {
			leftovers = append(leftovers, err.Error())
		}
	}
	if a.collected != nil {
		select {
		case <-a.collected:
		case <-ctx.Done():
		}
	}
	if a.worktree != nil {
		if err := a.worktree.Close(); err != nil {
			leftovers = append(leftovers, "worktree lock "+a.worktree.Key()+" ("+err.Error()+")")
		}
	}
	return leftovers
}

// excludedCommand is the command that serves an excluded project on its
// address: a run of that project alone on that port, beside this one.
func excludedCommand(projectID string, port int) string {
	return "putnami serve " + projectID + " --port " + strconv.Itoa(port)
}

// projectsOf returns the workspace projects of ids, as the proxy package's
// projects; ids that name no project are left out.
func projectsOf(ws *Workspace, ids []string) []proxy.Project {
	projects := make([]proxy.Project, 0, len(ids))
	for _, id := range ids {
		if project := ws.ProjectByID(id); project != nil {
			projects = append(projects, proxy.Project{ID: project.ID, Path: project.Path})
		}
	}
	return projects
}

// portOf is the port of an http://127.0.0.1:<port> address, 0 when it has
// none.
func portOf(address string) int {
	index := strings.LastIndex(address, ":")
	if index < 0 {
		return 0
	}
	port, _ := strconv.Atoi(address[index+1:])
	return port
}
