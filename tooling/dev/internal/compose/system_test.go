package compose

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	runtimeproto "go.putnami.dev/protocol/runtime"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/dev/internal/proxy"
)

const localSystem = "tooling/local-system"

// client is a generated client project of service, bound to provider ("" for
// none).
func client(id, service, provider string) *Project {
	return &Project{ID: id, Name: strings.TrimPrefix(id, "/"), Type: "library", BoundProvider: provider,
		Config: &wsproto.ProjectConfig{GeneratedFrom: &wsproto.GeneratedFrom{Service: service, Language: wsproto.GeneratedLanguageGo}}}
}

func memberIDs(members []*Member) []string {
	ids := make([]string, 0, len(members))
	for _, member := range members {
		ids = append(ids, member.Project.ID)
	}
	return ids
}

func TestPlanSystem_MembersAreTheSelectedServeableProjectsAndTheirUpstream(t *testing.T) {
	spectest.Proves(t, localSystem, "members-are-the-selection-and-its-upstream",
		"the-members-are-the-selected-serveable-projects-and-their-upstream")
	web := &Project{ID: "/apps/web", Name: "web", RunsWith: []string{"api"}}
	api := &Project{ID: "/apps/api", Name: "api", RunsWith: []string{"store"}}
	store := &Project{ID: "/apps/store", Name: "store"}
	other := &Project{ID: "/apps/other", Name: "other"}
	ws := planWorkspace(t, web, api, store, other)
	serveable := []string{"/apps/api", "/apps/other", "/apps/store", "/apps/web"}

	plan, err := planSystem(ws, Selection{Serveable: serveable, Selected: []string{"/apps/web"}})
	if err != nil {
		t.Fatalf("PlanSystem: %v", err)
	}
	if got := plan.ProjectIDs(); !slices.Equal(got, []string{"/apps/store", "/apps/api", "/apps/web"}) {
		t.Errorf("members = %v, want the web app and its upstream, upstream first", got)
	}
	if got := plan.SelectedIDs(); !slices.Equal(got, []string{"/apps/web"}) || plan.Target == nil || plan.Target.Project != web {
		t.Errorf("selected = %v, target %v", got, plan.Target)
	}

	// The whole workspace: every serveable project, and no single target.
	all, err := planSystem(ws, Selection{Serveable: serveable, Selected: serveable, WholeWorkspace: true})
	if err != nil {
		t.Fatalf("PlanSystem all: %v", err)
	}
	if got := all.ProjectIDs(); len(got) != 4 || all.Target != nil {
		t.Errorf("all members = %v, target %v", got, all.Target)
	}
}

func TestPlanSystem_AnExcludedProjectIsNoMember(t *testing.T) {
	spectest.Proves(t, localSystem, "members-are-the-selection-and-its-upstream", "an-excluded-project-is-no-member")
	web := &Project{ID: "/apps/web", Name: "web", RunsWith: []string{"api"}}
	api := &Project{ID: "/apps/api", Name: "api", RunsWith: []string{"store"}}
	store := &Project{ID: "/apps/store", Name: "store"}
	ws := planWorkspace(t, web, api, store)

	plan, err := planSystem(ws, Selection{
		Serveable: []string{"/apps/api", "/apps/store", "/apps/web"},
		Selected:  []string{"/apps/web"},
		Excluded:  []string{"/apps/api"},
	})
	if err != nil {
		t.Fatalf("PlanSystem: %v", err)
	}
	// The closure goes through the excluded api to its own upstream, which
	// still serves; the api itself starts nowhere.
	if got := plan.ProjectIDs(); !slices.Equal(got, []string{"/apps/store", "/apps/web"}) {
		t.Errorf("members = %v, want the web app and the store", got)
	}
	webMember, _ := plan.Member("/apps/web")
	if len(webMember.upstream) != 0 || !slices.ContainsFunc(webMember.notes, func(note string) bool {
		return strings.Contains(note, "upstream /apps/api is excluded")
	}) {
		t.Errorf("web upstream %v, notes %v; want the excluded api named", memberIDs(webMember.upstream), webMember.notes)
	}
}

func TestPlanSystem_ASelectedProjectThatIsNotServeableIsSkipped(t *testing.T) {
	spectest.Proves(t, localSystem, "members-are-the-selection-and-its-upstream",
		"a-selected-project-that-is-not-serveable-is-skipped-and-listed")
	web := &Project{ID: "/apps/web", Name: "web"}
	items := client("/clients/items", "items", "")
	ws := planWorkspace(t, web, items)

	plan, err := planSystem(ws, Selection{Serveable: []string{"/apps/web"}, Selected: []string{"/apps/web", "/clients/items"}})
	if err != nil {
		t.Fatalf("PlanSystem: %v", err)
	}
	if !slices.Equal(plan.ProjectIDs(), []string{"/apps/web"}) || !slices.Equal(plan.Skipped, []string{"/clients/items"}) {
		t.Errorf("members %v, skipped %v", plan.ProjectIDs(), plan.Skipped)
	}

	_, err = planSystem(ws, Selection{Serveable: []string{"/apps/web"}, Selected: []string{"/clients/items"}})
	if composeErr := composeError(t, err); composeErr.Code != CodeNothingToServe || !strings.Contains(composeErr.Message, "/clients/items") {
		t.Errorf("error = %v, want %s naming the skipped client", err, CodeNothingToServe)
	}
}

func TestPlanSystem_ABoundClientBringsItsProvider(t *testing.T) {
	spectest.Proves(t, localSystem, "upstream-is-runs-with-and-bound-providers", "a-bound-client-brings-its-provider")
	spectest.Proves(t, localSystem, "upstream-is-runs-with-and-bound-providers", "a-dependant-reaches-a-bound-provider-under-the-client-service-id")
	consumer := &Project{ID: "/apps/consumer", Name: "consumer", Dependencies: []string{"/clients/items"}}
	items := client("/clients/items", "items", "/apps/provider")
	provider := &Project{ID: "/apps/provider", Name: "provider"}
	ws := planWorkspace(t, consumer, items, provider)

	plan, err := planSystem(ws, Selection{Serveable: []string{"/apps/consumer", "/apps/provider"}, Selected: []string{"/apps/consumer"}})
	if err != nil {
		t.Fatalf("PlanSystem: %v", err)
	}
	if got := plan.ProjectIDs(); !slices.Equal(got, []string{"/apps/provider", "/apps/consumer"}) {
		t.Fatalf("members = %v, want the provider before its consumer", got)
	}
	member, _ := plan.Member("/apps/consumer")
	providerMember, _ := plan.Member("/apps/provider")
	providerMember.Address = "http://127.0.0.1:41001"
	if !slices.Equal(member.clientServices[providerMember], []string{"items"}) {
		t.Errorf("client services = %v, want items", member.clientServices)
	}
	document, _, err := configData(member, plan)
	if err != nil || !strings.Contains(string(document), `"items":{"url":"http://127.0.0.1:41001"}`) {
		t.Errorf("document = %s (%v), want the provider under the client's service id", document, err)
	}
}

func TestPlanSystem_ALibraryOrAModuleGraphDependencyBringsNoProvider(t *testing.T) {
	spectest.Proves(t, localSystem, "upstream-is-runs-with-and-bound-providers",
		"a-library-or-module-graph-dependency-brings-no-provider")
	// The consumer imports a library that depends on a client: the closure
	// goes through members only. Its module graph also needs a second client,
	// which no source imports.
	consumer := &Project{ID: "/apps/consumer", Name: "consumer",
		Dependencies: []string{"/libs/shared", "/clients/billing"}, ModuleGraphDependencies: []string{"/clients/billing"}}
	shared := &Project{ID: "/libs/shared", Name: "shared", Type: "library", Dependencies: []string{"/clients/items"}}
	items := client("/clients/items", "items", "/apps/items")
	billing := client("/clients/billing", "billing", "/apps/billing")
	itemsApp := &Project{ID: "/apps/items", Name: "items-app"}
	billingApp := &Project{ID: "/apps/billing", Name: "billing-app"}
	ws := planWorkspace(t, consumer, shared, items, billing, itemsApp, billingApp)

	plan, err := planSystem(ws, Selection{Serveable: []string{"/apps/billing", "/apps/consumer", "/apps/items"}, Selected: []string{"/apps/consumer"}})
	if err != nil {
		t.Fatalf("PlanSystem: %v", err)
	}
	if got := plan.ProjectIDs(); !slices.Equal(got, []string{"/apps/consumer"}) {
		t.Errorf("members = %v, want the consumer alone", got)
	}
}

func TestPlanSystem_AnUnboundClientIsNoted(t *testing.T) {
	spectest.Proves(t, localSystem, "upstream-is-runs-with-and-bound-providers", "an-unbound-client-is-noted")
	consumer := &Project{ID: "/apps/consumer", Name: "consumer", Dependencies: []string{"/clients/stripe"}}
	stripe := client("/clients/stripe", "stripe", "")
	ws := planWorkspace(t, consumer, stripe)

	plan, err := planSystem(ws, Selection{Serveable: []string{"/apps/consumer"}, Selected: []string{"/apps/consumer"}})
	if err != nil {
		t.Fatalf("PlanSystem: %v", err)
	}
	member, _ := plan.Member("/apps/consumer")
	if len(plan.Members) != 1 || len(member.notes) != 1 || !strings.Contains(member.notes[0], "client /clients/stripe of service stripe is bound to no provider") {
		t.Errorf("members %v, notes %v", plan.ProjectIDs(), member.notes)
	}
}

func TestPlanSystem_MembersStartInWavesAndACycleSharesOne(t *testing.T) {
	spectest.Proves(t, localSystem, "members-start-in-waves", "a-member-starts-once-its-upstream-is-ready-or-failed")
	spectest.Proves(t, localSystem, "members-start-in-waves", "a-cycle-starts-in-one-wave")
	web := &Project{ID: "/web", Name: "web", RunsWith: []string{"a", "c"}}
	a := &Project{ID: "/a", Name: "a", RunsWith: []string{"b"}}
	b := &Project{ID: "/b", Name: "b", RunsWith: []string{"a", "store"}}
	c := &Project{ID: "/c", Name: "c"}
	store := &Project{ID: "/store", Name: "store"}
	ws := planWorkspace(t, web, a, b, c, store)

	plan, err := planSystem(ws, Selection{Selected: []string{"/web"}})
	if err != nil {
		t.Fatalf("PlanSystem: %v", err)
	}
	var got [][]string
	for _, wave := range plan.Waves {
		got = append(got, memberIDs(wave))
	}
	want := [][]string{{"/c", "/store"}, {"/a", "/b"}, {"/web"}}
	if len(got) != len(want) {
		t.Fatalf("waves = %v, want %v", got, want)
	}
	for i := range want {
		if !slices.Equal(got[i], want[i]) {
			t.Errorf("wave %d = %v, want %v (all waves %v)", i, got[i], want[i], got)
		}
	}
}

func TestRunBounded_AWavePreparesAtMostItsLimitAtOnce(t *testing.T) {
	spectest.Proves(t, localSystem, "members-start-in-waves", "a-wave-prepares-at-most-the-cpu-count")
	var preparing, peak, waiting, peakWaiting atomic.Int32
	raise := func(peak *atomic.Int32, now int32) {
		for {
			old := peak.Load()
			if now <= old || peak.CompareAndSwap(old, now) {
				return
			}
		}
	}
	var mu sync.Mutex
	var ran []int
	allWaiting := make(chan struct{})
	var once sync.Once
	runBounded(context.Background(), 2, 6, func(i int, release func()) {
		raise(&peak, preparing.Add(1))
		time.Sleep(20 * time.Millisecond)
		preparing.Add(-1)
		// The preparation is over: the slot goes to another member while
		// this one waits for its ready event.
		release()
		now := waiting.Add(1)
		raise(&peakWaiting, now)
		if now == 6 {
			once.Do(func() { close(allWaiting) })
		}
		select {
		case <-allWaiting:
		case <-time.After(5 * time.Second):
		}
		mu.Lock()
		ran = append(ran, i)
		mu.Unlock()
	})
	if peak.Load() != 2 || len(ran) != 6 {
		t.Errorf("peak %d, ran %v; want 2 preparing at once and all 6", peak.Load(), ran)
	}
	if peakWaiting.Load() != 6 {
		t.Errorf("%d members waited for readiness at once, want all 6: a slot bounds the preparation only", peakWaiting.Load())
	}
}

func TestMarkWatch_TheSelectedMembersWatch(t *testing.T) {
	spectest.Proves(t, localSystem, "the-selected-members-watch", "a-selection-watches-only-the-selected-members")
	spectest.Proves(t, localSystem, "the-selected-members-watch", "the-whole-workspace-watches-every-member")
	spectest.Proves(t, localSystem, "the-selected-members-watch", "no-watch-turns-watch-off")
	plan := func() *Plan {
		return &Plan{Members: []*Member{
			{Project: &Project{ID: "/provider"}}, {Project: &Project{ID: "/app"}, Selected: true},
		}}
	}
	watches := func(p *Plan) []bool { return []bool{p.Members[0].Watch, p.Members[1].Watch} }

	selection := plan()
	markWatch(selection, true, false)
	if got := watches(selection); !slices.Equal(got, []bool{false, true}) {
		t.Errorf("a selection watches %v, want the app alone", got)
	}
	whole := plan()
	markWatch(whole, true, true)
	if got := watches(whole); !slices.Equal(got, []bool{true, true}) {
		t.Errorf("the whole workspace watches %v, want every member", got)
	}
	off := plan()
	markWatch(off, false, true)
	if got := watches(off); !slices.Equal(got, []bool{false, false}) {
		t.Errorf("--no-watch watches %v, want none", got)
	}

	// A member that does not watch runs production-mode, and its serve run
	// says so.
	for _, member := range selection.Members {
		args := strings.Join(serveRunArgs(member, Options{}), " ")
		if strings.Contains(args, "--no-watch") == member.Watch {
			t.Errorf("%s (watch %t) starts as %q", member.Project.ID, member.Watch, args)
		}
	}
}

func TestServeRunArgs_TheSelectedMembersTakeTheVerbFlagsAndEveryMemberTheProfile(t *testing.T) {
	spectest.Proves(t, localSystem, "per-project-flags-reach-the-selected-members",
		"the-selected-members-receive-the-verb-flags-and-the-profile")
	opts := Options{MemberArgs: []string{"--race", "--args", "-v"}, Profile: "staging", NoColor: true, NoCache: true, FailOnDrift: true}
	selected := serveRunArgs(&Member{Project: &Project{ID: "/app"}, Selected: true, Watch: true}, opts)
	want := []string{"serve", "--projects", "/app", "--port", "0", "--serve-env", "-", "--output=jsonl", "--no-color", "--no-cache", "--fail-on-drift", "--profile", "staging", "--race", "--args", "-v"}
	if !slices.Equal(selected, want) {
		t.Errorf("selected member args = %q, want %q", selected, want)
	}
	upstream := serveRunArgs(&Member{Project: &Project{ID: "/provider"}}, opts)
	want = []string{"serve", "--projects", "/provider", "--port", "0", "--no-watch", "--serve-env", "-", "--output=jsonl", "--no-color", "--no-cache", "--fail-on-drift", "--profile", "staging"}
	if !slices.Equal(upstream, want) {
		t.Errorf("upstream member args = %q, want %q", upstream, want)
	}
}

// A member is up from its ready claim, endpoint or not, until its serve step
// ends; a watcher installed before it started is told of that end, which a
// member that goes down while a later wave starts relies on.
func TestMemberRuntime_AReadyWorkerIsUpAndItsEndIsReported(t *testing.T) {
	spectest.Proves(t, localSystem, "a-failed-member-keeps-the-system-running", "a-member-down-at-stop-exits-one")
	p, err := proxy.ListenMember("/worker", 0)
	if err != nil {
		t.Fatalf("ListenMember: %v", err)
	}
	defer func() { _ = p.Close(context.Background()) }()
	rt := newMemberRuntime(&Member{Project: &Project{ID: "/worker"}}, p, nil, nil, false)
	rt.observeProcess, rt.releaseProcess = func(int, string) {}, func(int) {}
	var downs []*Error
	rt.watchDown(func(err *Error) { downs = append(downs, err) })

	rt.observeEvent("/worker:serve", map[string]any{"type": eventTypeProcess, "group": float64(4242), "leaderStart": "1"})
	rt.observeClaim(&runtimeproto.ReadyData{Target: runtimeproto.ReadyTargetWorkload})
	comp := &Composition{runtimes: []*memberRuntime{rt}, plan: &Plan{Members: []*Member{rt.member}, Skipped: []string{}}}
	if down := comp.Down(); len(down) != 0 || comp.Status().Members[0].State != StateReady {
		t.Errorf("a ready worker without an endpoint: down %v, state %s", down, comp.Status().Members[0].State)
	}
	rt.observeTaskEnd("/worker:serve", &protocolcli.TaskRecord{Status: protocolcli.TaskStatusFailed, ExitCode: 3})
	if len(downs) != 1 || downs[0].Code != CodeMemberExited || downs[0].Member != "/worker" {
		t.Fatalf("downs = %v, want the worker's end reported once", downs)
	}
	if down := comp.Down(); !slices.Equal(down, []string{"/worker"}) {
		t.Errorf("Down = %v, want the worker", down)
	}
}

// A watched member that failed its start, and fails again before it is ready
// once a change restarted it, is told to the down watcher: only the failure
// within its own start is the start's to report.
func TestMemberRuntime_AWatchedMemberThatFailsAgainBeforeReadyIsReported(t *testing.T) {
	spectest.Proves(t, localSystem, "a-failed-member-keeps-the-system-running",
		"a-member-that-fails-before-ready-leaves-the-others-running")
	p, err := proxy.ListenMember("/app", 0)
	if err != nil {
		t.Fatalf("ListenMember: %v", err)
	}
	defer func() { _ = p.Close(context.Background()) }()
	rt := newMemberRuntime(&Member{Project: &Project{ID: "/app"}}, p, nil, nil, true)
	rt.observeProcess, rt.releaseProcess = func(int, string) {}, func(int) {}
	var downs []*Error
	rt.watchDown(func(err *Error) { downs = append(downs, err) })

	// The first serve step fails within the start: the start reports it.
	rt.observeEvent("/app:serve", map[string]any{"type": eventTypeProcess, "group": float64(4242), "leaderStart": "1"})
	rt.observeTaskEnd("/app:serve", &protocolcli.TaskRecord{Status: protocolcli.TaskStatusFailed, ExitCode: 1})
	if len(downs) != 0 {
		t.Fatalf("a failure within the start was told to the down watcher: %v", downs)
	}
	rt.startOver.Store(true)

	// A change restarts it, and it fails again before it is ready.
	rt.observeEvent("/app:serve", map[string]any{"type": eventTypeProcess, "group": float64(4243), "leaderStart": "2"})
	rt.observeTaskEnd("/app:serve", &protocolcli.TaskRecord{Status: protocolcli.TaskStatusFailed, ExitCode: 1})
	if len(downs) != 1 || downs[0].Member != "/app" {
		t.Errorf("downs = %v, want the second failure reported once", downs)
	}
}

// A member that missed its ready timeout and comes up later has recovered:
// its start failure is cleared, and it reads ready.
func TestMemberRuntime_AMemberThatComesUpLateClearsItsStartFailure(t *testing.T) {
	spectest.Proves(t, localSystem, "a-failed-member-keeps-the-system-running",
		"a-member-that-fails-before-ready-leaves-the-others-running")
	p, err := proxy.ListenMember("/app", 0)
	if err != nil {
		t.Fatalf("ListenMember: %v", err)
	}
	defer func() { _ = p.Close(context.Background()) }()
	rt := newMemberRuntime(&Member{Project: &Project{ID: "/app"}}, p, nil, nil, true)
	rt.observeProcess, rt.releaseProcess = func(int, string) {}, func(int) {}
	rt.setStartErr(newError(CodeReadyTimeout, "/app", PhaseReadiness, "no typed ready event within 1s"))
	rt.startOver.Store(true)
	comp := &Composition{runtimes: []*memberRuntime{rt}, plan: &Plan{Members: []*Member{rt.member}, Skipped: []string{}}}
	if status := comp.Status().Members[0]; status.State != StateDown || status.Failure == nil {
		t.Fatalf("before the claim: %+v, want down with its failure", status)
	}
	rt.observeEvent("/app:serve", map[string]any{"type": eventTypeProcess, "group": float64(4242), "leaderStart": "1"})
	rt.observeClaim(&runtimeproto.ReadyData{Target: runtimeproto.ReadyTargetWorkload})
	if status := comp.Status().Members[0]; status.State != StateReady || status.Failure != nil || len(comp.StartFailures()) != 0 {
		t.Errorf("after the claim: %+v, want ready without a failure", status)
	}
	// A wait that gives up after the claim records nothing.
	rt.setStartErr(newError(CodeReadyTimeout, "/app", PhaseReadiness, "late"))
	if rt.startError() != nil {
		t.Errorf("a start failure was recorded for a member that is up")
	}
}
