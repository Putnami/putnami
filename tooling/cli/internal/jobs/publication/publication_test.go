package publication

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	modelextension "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/cli/model/workspace"
	distribution "go.putnami.dev/protocol/distribution"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	registryproto "go.putnami.dev/protocol/registry"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/npmpublish"
	"go.putnami.dev/sdk/extension/pkgmeta"
	"go.putnami.dev/sdk/extension/publicationoutbox"
	"go.putnami.dev/sdk/extension/publicationupload/publicationuploadtest"
	"go.putnami.dev/sdk/extension/releaseset"
	"go.putnami.dev/tooling/cli/internal/credentialprovider/providertest"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/planner"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/store"
)

// publicationBearer is the publish credential the test provider issues.
const publicationBearer = "publication-bearer-fixture"

// sessionPublication is the publication surface of one providertest session,
// as the credential provider's broker serves it: every request is checked
// with the protocol's own parser first, and a refusal is an error that names
// its code. It has no publish credential to hand out: the provider uploads
// with the credential it holds.
type sessionPublication struct {
	session *providertest.Session

	mu       sync.Mutex
	ops      []string
	releases []registryproto.ReleaseParams
	// onOpen runs when open is asked, before the provider answers.
	onOpen func()
}

func newSessionPublication(t *testing.T, config providertest.Config) (*providertest.Provider, *sessionPublication) {
	t.Helper()
	provider := providertest.New(config)
	session := provider.NewSession()
	session.Initialize([]string{registryproto.CapabilityCredentialV1, registryproto.CapabilityPublicationV1, registryproto.CapabilityUploaderV1})
	if !session.Publication() {
		t.Fatal("the test provider did not negotiate publication-v1")
	}
	return provider, &sessionPublication{session: session}
}

func (p *sessionPublication) record(op string) {
	p.mu.Lock()
	p.ops = append(p.ops, op)
	p.mu.Unlock()
}

// recorded returns the ops asked so far, in order.
func (p *sessionPublication) recorded() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.ops)
}

func refusalError(op string, refusal *registryproto.CredentialRefusal) error {
	return fmt.Errorf("the credential provider refused %s (%s): %s", op, refusal.Code, refusal.Message)
}

func (p *sessionPublication) Resolve(_ context.Context, request *distribution.ResolveRequest) (*distribution.ResolveResponse, error) {
	p.record("resolve")
	result, refusal := p.session.Resolve(*request)
	if refusal != nil {
		return nil, refusalError("resolve", refusal)
	}
	return &result.Response, nil
}

func (p *sessionPublication) Open(_ context.Context, params *registryproto.OpenParams) error {
	p.record("open")
	if p.onOpen != nil {
		p.onOpen()
	}
	encoded, err := json.Marshal(params)
	if err != nil {
		return err
	}
	parsed, err := registryproto.ParseOpenParams(encoded)
	if err != nil {
		return fmt.Errorf("the engine sent an invalid open: %w", err)
	}
	if _, refusal := p.session.Open(*parsed); refusal != nil {
		return refusalError("open", refusal)
	}
	return nil
}

func (p *sessionPublication) Release(_ context.Context, params *registryproto.ReleaseParams) (*distribution.ReleaseResponse, error) {
	p.record("release")
	encoded, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	parsed, err := registryproto.ParseReleaseParams(encoded)
	if err != nil {
		return nil, fmt.Errorf("the engine sent an invalid release: %w", err)
	}
	p.mu.Lock()
	p.releases = append(p.releases, *parsed)
	p.mu.Unlock()
	result, refusal := p.session.Release(*parsed)
	if refusal != nil {
		return nil, refusalError("release", refusal)
	}
	return &result.Response, nil
}

func (p *sessionPublication) Upload(ctx context.Context, params *registryproto.UploadParams) (*registryproto.UploadResult, error) {
	p.record("upload")
	encoded, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	parsed, err := registryproto.ParseUploadParams(encoded)
	if err != nil {
		return nil, fmt.Errorf("the engine sent an invalid upload: %w", err)
	}
	result, refusal := p.session.Upload(ctx, *parsed)
	if refusal != nil {
		return nil, refusalError("upload", refusal)
	}
	return result, nil
}

// fixedAncestry is an ancestry snapshot holding the commits it lists, the
// bound commit first.
type fixedAncestry []string

func (a fixedAncestry) SourceRevision() string {
	if len(a) == 0 {
		return ""
	}
	return a[0]
}
func (a fixedAncestry) Commits() int  { return len(a) }
func (a fixedAncestry) Shallow() bool { return false }
func (a fixedAncestry) Err() error    { return nil }
func (a fixedAncestry) Position(rev string) (int, bool) {
	index := slices.Index(a, rev)
	return index, index >= 0
}

// publicationHarness is a workspace whose projects publish one managed member
// each through a fixture publication job, planned as a publication-v1 run over
// a providertest session.
type publicationHarness struct {
	t         *testing.T
	root      string
	provider  *providertest.Provider
	session   *sessionPublication
	publisher *modelextension.ExtensionDescription
	projects  []*workspace.Project
	members   []releaseset.PlannedMember
	routes    map[string]releaseMemberRoute
	jobs      []*jobmodel.ScheduledJob
	publish   map[string]*jobmodel.ScheduledJob
	run       *ReleaseSetRun
	// cache serves and stores reusable results when set; without it every
	// job executes.
	cache *store.CacheManager
	// renderer records what the last execute rendered.
	renderer *mockRenderer
	// reuseChannel, reuseHead, reuseSourceRevision and reused are what the
	// plan takes from another channel's head without building it
	// (reuseMember); empty, the plan reuses nothing.
	reuseChannel        string
	reuseHead           *distribution.ChannelHead
	reuseSourceRevision string
	reused              []releaseset.PlannedMember
}

func newPublicationHarness(t *testing.T, config providertest.Config) *publicationHarness {
	t.Helper()
	provider, session := newSessionPublication(t, config)
	root := t.TempDir()
	return &publicationHarness{
		t: t, root: root, provider: provider, session: session,
		publisher: &modelextension.ExtensionDescription{Name: "@test/publisher", Path: root},
		routes:    map[string]releaseMemberRoute{},
		publish:   map[string]*jobmodel.ScheduledJob{},
	}
}

// addMember adds a project publishing ecosystem/coordinate@version, with its
// package job and a publication job that runs script.
func (h *publicationHarness) addMember(ecosystem, coordinate, version, path string, registries map[string]string, script fixtureScript) *jobmodel.ScheduledJob {
	h.t.Helper()
	project := &workspace.Project{
		ID: "/" + path, Name: path, Path: path, Version: version, Type: "library",
		Registries: map[string]json.RawMessage{},
	}
	for name, entry := range registries {
		project.Registries[name] = json.RawMessage(entry)
	}
	if err := os.MkdirAll(filepath.Join(h.root, path), 0o755); err != nil {
		h.t.Fatal(err)
	}
	h.projects = append(h.projects, project)
	member := releaseset.PlannedMember{
		Ecosystem: distribution.Ecosystem(ecosystem), Coordinate: coordinate, Version: version,
		Dependencies: []distribution.ReleaseSetDependency{}, SourceRevision: testRevision,
		SelectionFingerprint: testFingerprint(project.ID), Selected: true, ProjectID: project.ID,
	}
	h.members = append(h.members, member)
	h.routes[releaseset.MemberKey(member.Ecosystem, coordinate)] = releaseMemberRoute{
		projectID: project.ID, publisher: h.publisher.Name, packagePublisher: h.publisher.Name,
		packageCommand: "package", packageStep: ecosystem, publishCommand: "publish", publishStep: ecosystem,
	}
	packageJob := &jobmodel.ScheduledJob{Project: project, Extension: h.publisher, JobDef: &modelextension.JobDefinition{
		Name: "package~" + ecosystem, CommandName: "package", StepID: ecosystem, ExtensionName: h.publisher.Name,
	}}
	fixtureTask(h.t, packageJob.JobDef, fixtureScript{{"print", releaseSetSuccessLine}})
	publishJob := &jobmodel.ScheduledJob{Project: project, Extension: h.publisher, JobDef: &modelextension.JobDefinition{
		Name: "publish~" + ecosystem, CommandName: "publish", StepID: ecosystem, ExtensionName: h.publisher.Name, Traits: registryPublication,
	}, DependsOn: []string{packageJob.Key()}}
	fixtureTask(h.t, publishJob.JobDef, script.then(fixtureScript{{"print", releaseSetSuccessLine}}))
	h.jobs = append(h.jobs, packageJob, publishJob)
	h.publish[ecosystem] = publishJob
	return publishJob
}

// reuseMember adds to the plan record, which the head of channel carries and
// the run releases without building it, rebound to the run's revision and to
// tree, the run's tree, as the CLI rebinds a reused member
// (protocols/distribution ADR a-publication-may-reuse-a-member-another-channel-published-with-the-same-fingerprint). The project with id projectID owns it,
// and the record's revision is the run's reuse source revision.
func (h *publicationHarness) reuseMember(channel string, head *distribution.ChannelHead, record distribution.ReleaseSetMember, projectID, tree string) {
	h.reuseChannel, h.reuseHead, h.reuseSourceRevision = channel, head, record.SourceRevision
	h.reused = append(h.reused, releaseset.PlannedMember{
		Ecosystem: record.Ecosystem, Coordinate: record.Coordinate, Version: record.Version,
		ArtifactDigest: record.ArtifactDigest, Dependencies: record.Dependencies,
		SourceRevision: testRevision, SelectionFingerprint: record.SelectionFingerprint,
		SourceTree: tree, ProjectID: projectID,
	})
}

// addGate adds a test job to the project at path that writes marker.
func (h *publicationHarness) addGate(path, marker string) *jobmodel.ScheduledJob {
	h.t.Helper()
	index := slices.IndexFunc(h.projects, func(project *workspace.Project) bool { return project.Path == path })
	if index < 0 {
		h.t.Fatalf("no project at %s", path)
	}
	gate := &jobmodel.ScheduledJob{Project: h.projects[index], Extension: h.publisher, JobDef: &modelextension.JobDefinition{
		Name: "test~unit", CommandName: "test", StepID: "unit", ExtensionName: h.publisher.Name,
	}}
	fixtureTask(h.t, gate.JobDef, fixtureScript{{"write", "passed", marker}, {"print", releaseSetSuccessLine}})
	h.jobs = append(h.jobs, gate)
	return gate
}

// plan builds the run over the members added, the plan nodes, and their
// in-process runners, as the engine does: plan, bind, attach.
func (h *publicationHarness) plan(heads map[string]*distribution.ChannelHead, ancestry AncestryReader, barrier []string) ([]*jobmodel.ScheduledJob, map[string]scheduler.InternalJobRunner) {
	h.t.Helper()
	if heads == nil {
		heads = map[string]*distribution.ChannelHead{"canary": nil}
	}
	members := slices.Concat(h.members, h.reused)
	slices.SortFunc(members, func(a, b releaseset.PlannedMember) int {
		return strings.Compare(releaseset.MemberKey(a.Ecosystem, a.Coordinate), releaseset.MemberKey(b.Ecosystem, b.Coordinate))
	})
	plan := &releaseset.Plan{
		ProtocolVersion: distribution.ProtocolVersion, Namespace: "putnami",
		Channels: []string{"canary"}, Heads: heads, Members: members,
	}
	if h.reuseChannel != "" {
		plan.Heads = maps.Clone(heads)
		plan.Heads[h.reuseChannel] = h.reuseHead
		plan.ReuseChannel, plan.SourceRevision, plan.ReuseSourceRevision = h.reuseChannel, testRevision, h.reuseSourceRevision
		for _, member := range h.reused {
			plan.Reused = append(plan.Reused, releaseset.MemberRef{Ecosystem: member.Ecosystem, Coordinate: member.Coordinate})
		}
		plan = releaseset.NormalizePlan(plan)
	}
	if err := releaseset.ValidatePlan(plan); err != nil {
		h.t.Fatalf("plan: %v", err)
	}
	h.run = &ReleaseSetRun{
		provider: sessionResolver{h.session}, publication: h.session, plan: plan, routes: h.routes,
		sourceRevision: testRevision, root: h.root,
	}
	planned, err := h.run.AttachPlan(slices.Clone(h.jobs))
	if err != nil {
		h.t.Fatalf("attach plan: %v", err)
	}
	if err := h.run.BindPublication(ancestry, barrier); err != nil {
		h.t.Fatalf("bind publication: %v", err)
	}
	planned, internal, err := h.run.AttachBarrier(planned)
	if err != nil {
		h.t.Fatalf("attach publication: %v", err)
	}
	return planned, internal
}

// execute runs the plan in ctx, then the session finalizer, and returns every
// result.
func (h *publicationHarness) execute(ctx context.Context, planned []*jobmodel.ScheduledJob, internal map[string]scheduler.InternalJobRunner, authorization *scheduler.ProcessCapabilityAuthorization) map[string]*jobmodel.JobResult {
	h.t.Helper()
	ctx, closeOutboxes, err := h.run.PublicationContext(ctx)
	if err != nil {
		h.t.Fatalf("publication context: %v", err)
	}
	defer closeOutboxes()
	h.renderer = &mockRenderer{}
	result := scheduler.RunPlan(ctx, scheduler.RunRequest{
		Workspace: workspace.NewWorkspace(h.root, &wsproto.Config{Name: "putnami"}, h.projects),
		Plan:      planned, InternalJobs: internal, ProcessCapabilityAuthorization: authorization,
		Config:   scheduler.SchedulerConfig{MaxParallel: 4, NoCache: h.cache == nil, ContinueOnError: true},
		Renderer: h.renderer, Cache: h.cache,
	})
	if finalize := h.run.Finalizer(ctx); finalize != nil {
		finalize(result.Results)
	}
	return result.Results
}

// uploadKey is the key of the upload node of the publication job publish.
func (h *publicationHarness) uploadKey(publish *jobmodel.ScheduledJob) string {
	h.t.Helper()
	for upload, job := range h.run.uploads {
		if job == publish.Key() {
			return upload
		}
	}
	h.t.Fatalf("%s has no upload node", publish.Key())
	return ""
}

// stage writes one outbox holding members under a new directory and returns
// it.
func stageOutbox(t *testing.T, write func(*publicationoutbox.Writer) []extensionproto.OutboxMember) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "outbox")
	writer, err := publicationoutbox.NewWriter(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range write(writer) {
		if err := writer.Add(member); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Commit(); err != nil {
		t.Fatal(err)
	}
	return dir
}

// npmOutboxMember writes the tarball and manifest of name@version into writer
// and returns the member that names them, packed for registry.
func npmOutboxMember(t *testing.T, writer *publicationoutbox.Writer, registry, project, name, version string) extensionproto.OutboxMember {
	t.Helper()
	tarball, err := writer.WriteFile("npm/"+strings.ReplaceAll(name, "/", "_")+".tgz", []byte("tarball of "+name+"@"+version))
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := writer.WriteFile("npm/"+strings.ReplaceAll(name, "/", "_")+".json", []byte(fmt.Sprintf(`{"name":%q,"version":%q}`, name, version)))
	if err != nil {
		t.Fatal(err)
	}
	return extensionproto.OutboxMember{
		Ecosystem: extensionproto.OutboxEcosystemNPM, Coordinate: name, Version: version, Project: project,
		NPM: &extensionproto.OutboxNPM{Registry: registry, Tarball: tarball, Manifest: manifest},
	}
}

// npmRegistry is the shared fake npm registry (publicationuploadtest),
// answering the publication bearer.
type npmRegistry struct {
	*publicationuploadtest.NPMRegistry
	server *httptest.Server
}

func newNPMRegistry(t *testing.T) *npmRegistry {
	t.Helper()
	reg := publicationuploadtest.NewNPMRegistry(t, publicationBearer)
	return &npmRegistry{NPMRegistry: reg, server: reg.Server}
}

func (reg *npmRegistry) stored(name, version string) ([]byte, int) {
	return reg.Stored(name, version)
}

// goRegistry is the shared fake Go module registry (publicationuploadtest),
// answering the publication bearer.
type goRegistry struct {
	*publicationuploadtest.GoRegistry
	server *httptest.Server
}

func newGoRegistry(t *testing.T) *goRegistry {
	t.Helper()
	reg := publicationuploadtest.NewGoRegistry(t, publicationBearer)
	return &goRegistry{GoRegistry: reg, server: reg.Server}
}

func serverHost(t *testing.T, server *httptest.Server) string {
	t.Helper()
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return target.Host
}

func registriesEntry(field, endpoint string) string {
	return fmt.Sprintf(`{%q:%q}`, field, endpoint)
}

func uploadEvents(t *testing.T, result *jobmodel.JobResult) []*extensionproto.PublishedMember {
	t.Helper()
	var members []*extensionproto.PublishedMember
	if result == nil {
		return nil
	}
	for _, event := range result.Events {
		if kind, _ := event.Data["kind"].(string); event.Type != jobmodel.EventTypeArtifact || kind != extensionproto.PublishedMemberEventKind {
			continue
		}
		member, err := parsePublishedMemberEvent(event.Data)
		if err != nil {
			t.Fatalf("published-member event: %v", err)
		}
		members = append(members, member)
	}
	return members
}

func resultMessage(result *jobmodel.JobResult) string {
	if result == nil {
		return "<no result>"
	}
	if result.Error == nil {
		return result.Status
	}
	return result.Status + ": " + result.Error.Message
}

// The open node waits for every task that neither publishes nor depends on a
// publication, or, for a bound request, for every task of its barrier
// commands. It is sent once, with the plan the release-plan contract states,
// and before any upload.
func TestSessionOpenIsSentOnceAfterEveryBarrierLeaf(t *testing.T) {
	spectest.Proves(t, "cli/provider-publication", "open-credential-release-through-one-provider", "open-follows-every-barrier-leaf-once")
	for name, barrier := range map[string][]string{"local run": nil, "bound request": {"test"}} {
		t.Run(name, func(t *testing.T) {
			npm := newNPMRegistry(t)
			h := newPublicationHarness(t, providertest.Config{Bearer: publicationBearer, Hosts: []string{serverHost(t, npm.server)}})
			outbox := stageOutbox(t, func(w *publicationoutbox.Writer) []extensionproto.OutboxMember {
				return []extensionproto.OutboxMember{npmOutboxMember(t, w, npm.server.URL, "/web", "@putnami/web", "1.2.3")}
			})
			h.addMember("npm", "@putnami/web", "1.2.3", "web", map[string]string{"npm": registriesEntry("publish", npm.server.URL)},
				fixtureScript{{"copy-tree", outbox, "$PUTNAMI_PUBLICATION_OUTBOX"}})
			markers := []string{filepath.Join(h.root, "first-gate"), filepath.Join(h.root, "second-gate")}
			first := h.addGate("web", markers[0])
			second := &jobmodel.ScheduledJob{Project: first.Project, Extension: h.publisher, JobDef: &modelextension.JobDefinition{
				Name: "test~integration", CommandName: "test", StepID: "integration", ExtensionName: h.publisher.Name,
			}, DependsOn: []string{first.Key()}}
			fixtureTask(t, second.JobDef, fixtureScript{{"write", "passed", markers[1]}, {"print", releaseSetSuccessLine}})
			h.jobs = append(h.jobs, second)
			var openedAfter []bool
			h.session.onOpen = func() {
				for _, marker := range markers {
					_, err := os.Stat(marker)
					openedAfter = append(openedAfter, err == nil)
				}
			}

			planned, internal := h.plan(nil, fixedAncestry{testRevision}, barrier)
			open := planner.JobsByPlanKey(planned)[publicationOpenKey]
			if open == nil || !slices.Contains(open.DependsOn, first.Key()) || !slices.Contains(open.DependsOn, second.Key()) {
				t.Fatalf("open waits for %v, want both gate tasks", open.DependsOn)
			}
			if slices.Contains(open.DependsOn, h.publish["npm"].Key()) {
				t.Fatalf("open waits for the publication job %s", h.publish["npm"].Key())
			}
			handoff, err := h.run.capabilityPlan()
			if err != nil || h.run.open.Plan.PlanDigest != handoff.PlanDigest {
				t.Fatalf("open plan digest %s, release-plan contract %s (%v)", h.run.open.Plan.PlanDigest, handoff.PlanDigest, err)
			}

			results := h.execute(context.Background(), planned, internal, nil)
			if outcome := results[releaseSetResultKey]; outcome == nil || outcome.Status != "success" {
				t.Fatalf("release: %s", resultMessage(outcome))
			}
			ops := h.session.recorded()
			if count := len(slices.DeleteFunc(slices.Clone(ops), func(op string) bool { return op != "open" })); count != 1 {
				t.Fatalf("ops %v, want exactly one open", ops)
			}
			if !slices.Equal(openedAfter, []bool{true, true}) {
				t.Fatalf("open was sent before every gate finished: %v", openedAfter)
			}
			if index := slices.Index(ops, "open"); index < 0 || slices.Index(ops, "upload") < index {
				t.Fatalf("ops %v: an upload was sent before open", ops)
			}
			if opens := h.provider.Opens(); len(opens) != 1 || opens[0].Plan.PlanDigest != h.run.open.Plan.PlanDigest {
				t.Fatalf("the provider opened %d plans", len(opens))
			}
		})
	}
}

// The legacy handoff and the publication session state one plan digest for a
// selection, whatever order the planner met its members in: the plan holds
// them in canonical order, both sides keep that order, and both refuse a plan
// out of it.
func TestHandoffAndSessionStateOnePlanDigestInAnyMemberOrder(t *testing.T) {
	spectest.Proves(t, "cli/provider-publication", "open-credential-release-through-one-provider", "open-follows-every-barrier-leaf-once")
	member := func(ecosystem, coordinate, version string, fingerprint byte) releaseset.PlannedMember {
		return releaseset.PlannedMember{
			Ecosystem: distribution.Ecosystem(ecosystem), Coordinate: coordinate, Version: version,
			Dependencies: []distribution.ReleaseSetDependency{}, SourceRevision: testRevision,
			SelectionFingerprint: digestFor(fingerprint), Selected: true, ProjectID: "/" + coordinate,
		}
	}
	// Every ecosystem, and coordinates that prefix one another or differ in
	// one byte after a shared prefix.
	met := []releaseset.PlannedMember{
		member("oci", "team/app", "1.2.3", '1'),
		member("npm", "@putnami/web-ui", "1.2.3", '2'),
		member("go", "example.test/mod/v2", "v2.0.0", '3'),
		member("npm", "@putnami/web", "1.2.3", '4'),
		member("go", "example.test/mod", "v1.2.3", '5'),
		member("npm", "@putnami/web.js", "1.2.3", '6'),
	}
	runOver := func(members []releaseset.PlannedMember) *ReleaseSetRun {
		return &ReleaseSetRun{plan: &releaseset.Plan{
			ProtocolVersion: distribution.ProtocolVersion, Namespace: "putnami", Channels: []string{"canary"},
			Heads: map[string]*distribution.ChannelHead{"canary": nil}, Members: members,
		}, sourceRevision: testRevision}
	}
	canonical := func(a, b releaseset.PlannedMember) int {
		return strings.Compare(releaseset.MemberKey(a.Ecosystem, a.Coordinate), releaseset.MemberKey(b.Ecosystem, b.Coordinate))
	}
	digest := ""
	for _, order := range [][]int{{0, 1, 2, 3, 4, 5}, {5, 4, 3, 2, 1, 0}, {3, 0, 5, 1, 4, 2}} {
		members := make([]releaseset.PlannedMember, 0, len(order))
		for _, index := range order {
			members = append(members, met[index])
		}
		slices.SortFunc(members, canonical)
		run := runOver(members)
		handoff, err := run.capabilityPlan()
		if err != nil {
			t.Fatalf("order %v: handoff: %v", order, err)
		}
		session, err := run.publicationPlan()
		if err != nil {
			t.Fatalf("order %v: session plan: %v", order, err)
		}
		if handoff.PlanDigest != session.PlanDigest {
			t.Fatalf("order %v: the handoff states %s, the session %s", order, handoff.PlanDigest, session.PlanDigest)
		}
		if digest != "" && session.PlanDigest != digest {
			t.Fatalf("order %v: plan digest %s, another order %s", order, session.PlanDigest, digest)
		}
		digest = session.PlanDigest
	}

	reversed := slices.Clone(met)
	slices.SortFunc(reversed, func(a, b releaseset.PlannedMember) int { return canonical(b, a) })
	run := runOver(reversed)
	if _, err := run.capabilityPlan(); err == nil {
		t.Fatal("the handoff stated a plan out of canonical order")
	}
	if _, err := run.publicationPlan(); err == nil {
		t.Fatal("the session stated a plan out of canonical order")
	}
}

// A publication job of a publication-v1 run receives a private outbox and no
// credential: not the captured cloud token, not the job credential
// descriptor, not a registry route, and not the publish bearer the provider
// uploads with.
func TestPublishJobReceivesNoCredentialUnderPublicationV1(t *testing.T) {
	spectest.Proves(t, "cli/provider-publication", "uploads-go-to-the-credential-provider", "a-publication-job-holds-no-credential")
	const token = "captured-cloud-token-fixture"
	t.Setenv("PUTNAMI_REGISTRY_NPM_URL", "http://127.0.0.1:1/npm")
	t.Setenv("PUTNAMI_REGISTRY_FUTUREKIND_URL", "http://127.0.0.1:1/futurekind")
	t.Setenv(extensionproto.PublicationOutboxEnv, filepath.Join(t.TempDir(), "inherited-outbox"))
	ctx := capturedCapabilityContext(t, token, "test")
	npm := newNPMRegistry(t)
	h := newPublicationHarness(t, providertest.Config{Bearer: publicationBearer, Hosts: []string{serverHost(t, npm.server)}})
	outbox := stageOutbox(t, func(w *publicationoutbox.Writer) []extensionproto.OutboxMember {
		return []extensionproto.OutboxMember{npmOutboxMember(t, w, npm.server.URL, "/web", "@putnami/web", "1.2.3")}
	})
	environ := filepath.Join(h.root, "publication-environ")
	mode := filepath.Join(h.root, "publication-outbox-mode")
	h.addMember("npm", "@putnami/web", "1.2.3", "web", map[string]string{"npm": registriesEntry("publish", npm.server.URL)}, fixtureScript{
		{"write-environ", environ},
		{"write-mode", extensionproto.PublicationOutboxEnv, mode},
		{"copy-tree", outbox, "$PUTNAMI_PUBLICATION_OUTBOX"},
	})
	h.addGate("web", filepath.Join(h.root, "gate"))
	planned, internal := h.plan(nil, fixedAncestry{testRevision}, nil)
	if err := scheduler.PlanProcessCapabilityGates(ctx, planned); err != nil {
		t.Fatal(err)
	}
	authorization, err := scheduler.AuthorizeProcessCapabilities(ctx, planned, true)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}

	results := h.execute(ctx, planned, internal, authorization)
	if outcome := results[releaseSetResultKey]; outcome == nil || outcome.Status != "success" {
		t.Fatalf("release: %s; publish %s; upload %s", resultMessage(outcome),
			resultMessage(results[h.publish["npm"].Key()]), resultMessage(results[h.uploadKey(h.publish["npm"])]))
	}
	dump, err := os.ReadFile(environ)
	if err != nil {
		t.Fatal(err)
	}
	outboxes := 0
	for _, line := range strings.Split(string(dump), "\n") {
		name, value, _ := strings.Cut(line, "=")
		if scheduler.WithheldFromOutboxJob(name) {
			t.Errorf("the publication job received %s", name)
		}
		if strings.Contains(value, token) || strings.Contains(value, publicationBearer) {
			t.Errorf("the publication job's %s carries a credential", name)
		}
		if name == extensionproto.PublicationOutboxEnv {
			outboxes++
			if strings.HasSuffix(value, "inherited-outbox") {
				t.Errorf("the publication job received the inherited %s", name)
			}
		}
	}
	if outboxes != 1 {
		t.Fatalf("the publication job received %d %s entries, want 1", outboxes, extensionproto.PublicationOutboxEnv)
	}
	if got, err := os.ReadFile(mode); err != nil || string(got) != "0700" {
		t.Fatalf("the outbox mode is %q (%v), want 0700", got, err)
	}
	if tarball, _ := npm.stored("@putnami/web", "1.2.3"); string(tarball) != "tarball of @putnami/web@1.2.3" {
		t.Fatalf("the provider uploaded %q", tarball)
	}
}

// The engine sends every packed member to the provider's upload, with the
// registry it resolved for the member and no credential, records the
// published image beside the publication job's output, reports one
// published-member event per upload, and releases the uploaded digests with
// their routes as evidence.
func TestEngineUploadsManagedMembersAndEmitsPublishedMembers(t *testing.T) {
	spectest.Proves(t, "cli/provider-publication", "uploads-go-to-the-credential-provider", "each-packed-member-goes-to-the-session")
	npm := newNPMRegistry(t)
	gomod := newGoRegistry(t)
	hosts := []string{serverHost(t, npm.server), serverHost(t, gomod.server), testOCIHost}
	slices.Sort(hosts)
	h := newPublicationHarness(t, providertest.Config{Bearer: publicationBearer, Hosts: slices.Compact(hosts)})

	npmOutbox := stageOutbox(t, func(w *publicationoutbox.Writer) []extensionproto.OutboxMember {
		return []extensionproto.OutboxMember{npmOutboxMember(t, w, npm.server.URL, "/web", "@putnami/web", "1.2.3")}
	})
	zip := []byte("module zip of example.test/mod@v1.2.3")
	goMod := []byte("module example.test/mod\n")
	goOutbox := stageOutbox(t, func(w *publicationoutbox.Writer) []extensionproto.OutboxMember {
		zipFile, err := w.WriteFile("go/mod.zip", zip)
		if err != nil {
			t.Fatal(err)
		}
		modFile, err := w.WriteFile("go/go.mod", goMod)
		if err != nil {
			t.Fatal(err)
		}
		infoFile, err := w.WriteFile("go/mod.info", []byte(`{"Version":"v1.2.3"}`))
		if err != nil {
			t.Fatal(err)
		}
		return []extensionproto.OutboxMember{{
			Ecosystem: extensionproto.OutboxEcosystemGo, Coordinate: "example.test/mod", Version: "v1.2.3", Project: "/mod",
			Go: &extensionproto.OutboxGo{Zip: zipFile, Mod: modFile, Info: infoFile},
		}}
	})
	copyOutbox := func(dir string) fixtureScript {
		return fixtureScript{{"copy-tree", dir, "$PUTNAMI_PUBLICATION_OUTBOX"}}
	}
	npmJob := h.addMember("npm", "@putnami/web", "1.2.3", "web", map[string]string{"npm": registriesEntry("publish", npm.server.URL)}, copyOutbox(npmOutbox))
	goJob := h.addMember("go", "example.test/mod", "v1.2.3", "mod", map[string]string{"go": registriesEntry("origin", gomod.server.URL)}, copyOutbox(goOutbox))
	ociJob, imageDigest := addOCIMember(t, h, testOCIHost, testOCIHost)

	planned, internal := h.plan(nil, fixedAncestry{testRevision}, nil)
	results := h.execute(context.Background(), planned, internal, nil)
	outcome := results[releaseSetResultKey]
	if outcome == nil || outcome.Status != "success" {
		t.Fatalf("release: %s; uploads %s, %s, %s", resultMessage(outcome), resultMessage(results[h.uploadKey(npmJob)]),
			resultMessage(results[h.uploadKey(goJob)]), resultMessage(results[h.uploadKey(ociJob)]))
	}
	tarball, _ := npm.stored("@putnami/web", "1.2.3")
	want := map[string]string{
		"npm\x00@putnami/web":    npmpublish.Digest(tarball),
		"go\x00example.test/mod": fmt.Sprintf("sha256:%x", sha256.Sum256(zip)),
		"oci\x00team/app":        imageDigest,
	}
	for _, job := range []*jobmodel.ScheduledJob{npmJob, goJob, ociJob} {
		if events := uploadEvents(t, results[job.Key()]); len(events) != 0 {
			t.Fatalf("the publication job %s reported %d published members", job.Key(), len(events))
		}
		events := uploadEvents(t, results[h.uploadKey(job)])
		if len(events) != 1 || events[0].ArtifactDigest != want[events[0].Ecosystem+"\x00"+events[0].Coordinate] {
			t.Fatalf("upload of %s reported %+v", job.Key(), events)
		}
		rendered := uploadEvents(t, &jobmodel.JobResult{Events: h.renderer.eventsOfType(h.uploadKey(job), jobmodel.EventTypeArtifact)})
		if len(rendered) != 1 || !reflect.DeepEqual(rendered[0], events[0]) {
			t.Fatalf("upload of %s rendered %+v; want its published member %+v", job.Key(), rendered, events[0])
		}
	}
	head, moved := h.provider.Head("putnami", "canary")
	set, stored := h.provider.ReleaseSet(head)
	if !moved || !stored || len(set.Members) != 3 {
		t.Fatalf("released head %v (%t), set %+v", head, moved, set)
	}
	for _, member := range set.Members {
		if member.ArtifactDigest != want[string(member.Ecosystem)+"\x00"+member.Coordinate] {
			t.Fatalf("released %s/%s at %s", member.Ecosystem, member.Coordinate, member.ArtifactDigest)
		}
	}
	published, err := readPublishedImageManifest(filepath.Join(h.root, ".putnami", "out", "app", "~publish"))
	if err != nil || published.Digest != imageDigest || !published.Verified || published.ImmutableRef != testOCIHost+"/team/app@"+imageDigest ||
		published.TargetRegistry != testOCIHost {
		t.Fatalf("published image %+v, %v", published, err)
	}
	wantRegistries := map[string]string{
		"npm": npm.server.URL, "go": gomod.server.URL, "oci": "http://" + testOCIHost,
	}
	uploads := h.provider.Uploads()
	if len(uploads) != 3 {
		t.Fatalf("the provider applied %d uploads, want 3", len(uploads))
	}
	for _, upload := range uploads {
		if upload.Params.Registry != wantRegistries[upload.Params.Member.Ecosystem] || upload.Params.Kind != "" ||
			upload.Params.PlanDigest != h.run.open.Plan.PlanDigest {
			t.Fatalf("upload of %s: registry %q, kind %q, plan %s", upload.Params.Member.Coordinate, upload.Params.Registry, upload.Params.Kind, upload.Params.PlanDigest)
		}
	}
	releases := h.session.releases
	if len(releases) != 1 || len(releases[0].Evidence.Members) != 3 || len(releases[0].Evidence.Images) != 1 ||
		releases[0].Evidence.Images[0].Project != "app" || releases[0].Evidence.Images[0].Digest != imageDigest ||
		releases[0].PlanDigest != h.run.open.Plan.PlanDigest {
		t.Fatalf("release evidence %+v", releases)
	}
}

// testOCIHost is the registry host the OCI members of these tests name. The
// test provider checks an OCI layout and pushes nothing, so no registry
// listens there.
const testOCIHost = "127.0.0.1:5000"

// writeImageLayout writes an OCI image layout of one image, one layer of
// content, at dir and returns the digest of its manifest.
func writeImageLayout(t *testing.T, dir string, content []byte) string {
	t.Helper()
	blobs := filepath.Join(dir, "blobs", "sha256")
	if err := os.MkdirAll(blobs, 0o755); err != nil {
		t.Fatal(err)
	}
	type descriptor struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
		Size      int    `json:"size"`
	}
	writeBlob := func(mediaType string, data []byte) descriptor {
		sum := fmt.Sprintf("%x", sha256.Sum256(data))
		if err := os.WriteFile(filepath.Join(blobs, sum), data, 0o644); err != nil {
			t.Fatal(err)
		}
		return descriptor{MediaType: mediaType, Digest: "sha256:" + sum, Size: len(data)}
	}
	const manifestType = "application/vnd.oci.image.manifest.v1+json"
	manifest, err := json.Marshal(struct {
		SchemaVersion int          `json:"schemaVersion"`
		MediaType     string       `json:"mediaType"`
		Config        descriptor   `json:"config"`
		Layers        []descriptor `json:"layers"`
	}{
		SchemaVersion: 2, MediaType: manifestType,
		Config: writeBlob("application/vnd.oci.image.config.v1+json", []byte(`{"architecture":"amd64","os":"linux","rootfs":{"type":"layers","diff_ids":[]}}`)),
		Layers: []descriptor{writeBlob("application/vnd.oci.image.layer.v1.tar", content)},
	})
	if err != nil {
		t.Fatal(err)
	}
	image := writeBlob(manifestType, manifest)
	index, err := json.Marshal(struct {
		SchemaVersion int          `json:"schemaVersion"`
		Manifests     []descriptor `json:"manifests"`
	}{SchemaVersion: 2, Manifests: []descriptor{image}})
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"index.json": index, "oci-layout": []byte(`{"imageLayoutVersion":"1.0.0"}`)} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return image.Digest
}

// addOCIMember adds the project app, whose publication job packs an image as
// ociHost/team/app at 1.2.3 and whose package step built it, under
// registries.oci.publish declared. It returns the publication job and the
// image's manifest digest.
func addOCIMember(t *testing.T, h *publicationHarness, ociHost, declared string) (*jobmodel.ScheduledJob, string) {
	t.Helper()
	layout := filepath.Join(t.TempDir(), "layout")
	imageDigest := writeImageLayout(t, layout, []byte("image layer of team/app"))
	outbox := stageOutbox(t, func(w *publicationoutbox.Writer) []extensionproto.OutboxMember {
		if err := w.CopyLayout("oci/layout", layout); err != nil {
			t.Fatal(err)
		}
		return []extensionproto.OutboxMember{{
			Ecosystem: extensionproto.OutboxEcosystemOCI, Coordinate: "team/app", Version: "1.2.3", Project: "/app",
			OCI: &extensionproto.OutboxOCI{Layout: "oci/layout", Repository: ociHost + "/team/app", Digest: imageDigest, Tags: []string{"1.2.3"}},
		}}
	})
	job := h.addMember("oci", "team/app", "1.2.3", "app", map[string]string{"oci": registriesEntry("publish", declared)},
		fixtureScript{{"copy-tree", outbox, "$PUTNAMI_PUBLICATION_OUTBOX"}})
	candidate := pkgmeta.DockerManifest{Image: ociHost + "/team/app", Version: "1.2.3", ContentHash: "content-hash", Digest: imageDigest, Layout: "layout"}
	encoded, err := json.Marshal(candidate)
	if err != nil {
		t.Fatal(err)
	}
	candidatePath := filepath.Join(pkgmeta.PackageOutputDir(h.root, "app", "docker"), "manifest.json")
	if err := os.MkdirAll(filepath.Dir(candidatePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(candidatePath, encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	return job, imageDigest
}

// The engine sends an npm member's upload for the registry the member names.
// A project that declares registries.npm.publish must declare that registry,
// written in any form the managed rules normalize alike; a project that
// declares another is refused, naming both, before any upload is sent or any
// byte reaches either registry.
func TestNPMUploadGoesToTheRegistryTheMemberNames(t *testing.T) {
	spectest.Proves(t, "cli/provider-publication", "uploads-go-to-the-credential-provider", "each-packed-member-goes-to-the-session")
	for name, tc := range map[string]struct {
		// declared is the registries.npm.publish entry, "" for none, given
		// the registry the member names and another one.
		declared func(packed, other string) string
		refused  bool
	}{
		"no declaration":                     {declared: func(string, string) string { return "" }},
		"a declaration of the same registry": {declared: func(packed, _ string) string { return "HTTP" + strings.TrimPrefix(packed, "http") + "/" }},
		"a declaration of another registry":  {declared: func(_, other string) string { return other }, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			npm, other := newNPMRegistry(t), newNPMRegistry(t)
			hosts := []string{serverHost(t, npm.server), serverHost(t, other.server)}
			slices.Sort(hosts)
			h := newPublicationHarness(t, providertest.Config{Bearer: publicationBearer, Hosts: hosts})
			outbox := stageOutbox(t, func(w *publicationoutbox.Writer) []extensionproto.OutboxMember {
				return []extensionproto.OutboxMember{npmOutboxMember(t, w, npm.server.URL, "/web", "@putnami/web", "1.2.3")}
			})
			var registries map[string]string
			if declared := tc.declared(npm.server.URL, other.server.URL); declared != "" {
				registries = map[string]string{"npm": registriesEntry("publish", declared)}
			}
			job := h.addMember("npm", "@putnami/web", "1.2.3", "web", registries, fixtureScript{{"copy-tree", outbox, "$PUTNAMI_PUBLICATION_OUTBOX"}})
			planned, internal := h.plan(nil, fixedAncestry{testRevision}, nil)
			results := h.execute(context.Background(), planned, internal, nil)

			upload := results[h.uploadKey(job)]
			tarball, requests := npm.stored("@putnami/web", "1.2.3")
			if _, otherRequests := other.stored("@putnami/web", "1.2.3"); otherRequests != 0 {
				t.Fatalf("the registry the member does not name received %d requests", otherRequests)
			}
			if !tc.refused {
				if upload == nil || upload.Status != "success" || string(tarball) != "tarball of @putnami/web@1.2.3" {
					t.Fatalf("upload: %s; stored %q", resultMessage(upload), tarball)
				}
				return
			}
			if upload == nil || upload.Status != "failed" || upload.Error == nil ||
				!strings.Contains(upload.Error.Message, npm.server.URL) || !strings.Contains(upload.Error.Message, other.server.URL) {
				t.Fatalf("upload under a contradicting declaration: %s", resultMessage(upload))
			}
			if requests != 0 || slices.Contains(h.session.recorded(), "upload") {
				t.Fatalf("a contradicting declaration sent %d requests; ops %v", requests, h.session.recorded())
			}
		})
	}
}

// memberRegistryEndpoint accepts a declaration that names the member's
// registry in another spelling, refuses one that names another registry with a
// bounded error naming both, and never prints a declaration that carries a
// credential.
func TestMemberRegistryEndpointComparesTheNormalizedRegistry(t *testing.T) {
	spectest.Proves(t, "cli/provider-publication", "uploads-go-to-the-credential-provider", "each-packed-member-goes-to-the-session")
	long := "https://npm.acme.dev/" + strings.Repeat("a", 4096)
	for name, tc := range map[string]struct {
		packed, declared, want, refusal string
	}{
		"no declaration":       {packed: "https://npm.acme.dev/team", want: "https://npm.acme.dev/team"},
		"the default port":     {packed: "https://npm.acme.dev/team", declared: "https://NPM.acme.dev:443/team/", want: "https://npm.acme.dev/team"},
		"a loopback port":      {packed: "http://127.0.0.1:4873", declared: "HTTP://127.0.0.1:4873/", want: "http://127.0.0.1:4873"},
		"another path":         {packed: "https://npm.acme.dev/team", declared: "https://npm.acme.dev/other", refusal: `names "https://npm.acme.dev/other"`},
		"another path case":    {packed: "https://npm.acme.dev/team", declared: "https://npm.acme.dev/Team", refusal: "registries.npm.publish names"},
		"another port":         {packed: "https://npm.acme.dev", declared: "https://npm.acme.dev:8443", refusal: "registries.npm.publish names"},
		"another scheme":       {packed: "http://localhost:4873", declared: "https://localhost:4873", refusal: "registries.npm.publish names"},
		"another host":         {packed: "https://npm.acme.dev", declared: "https://registry.npmjs.org", refusal: `the registry "https://npm.acme.dev"`},
		"a credentialed entry": {packed: "https://npm.acme.dev", declared: "https://publisher:secret@npm.acme.dev", refusal: "registries.npm.publish: managed npm registry"},
		"a cleartext entry":    {packed: "https://npm.acme.dev", declared: "http://npm.acme.dev", refusal: "HTTP is allowed only for loopback"},
		"a long entry":         {packed: "https://npm.acme.dev", declared: long, refusal: "registries.npm.publish names"},
	} {
		t.Run(name, func(t *testing.T) {
			project := &workspace.Project{Registries: map[string]json.RawMessage{}}
			if tc.declared != "" {
				project.Registries["npm"] = json.RawMessage(registriesEntry("publish", tc.declared))
			}
			got, err := memberRegistryEndpoint(project, extensionproto.OutboxMember{
				Ecosystem: extensionproto.OutboxEcosystemNPM, Coordinate: "@acme/web", NPM: &extensionproto.OutboxNPM{Registry: tc.packed},
			})
			if tc.refusal == "" {
				if err != nil || got != tc.want {
					t.Fatalf("memberRegistryEndpoint = %q, %v; want %q", got, err, tc.want)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.refusal) {
				t.Fatalf("memberRegistryEndpoint = %q, %v; want a refusal naming %q", got, err, tc.refusal)
			}
			if strings.Contains(err.Error(), "secret") || len(err.Error()) > 1024 {
				t.Fatalf("refusal is not bounded or names a credential: %d bytes", len(err.Error()))
			}
		})
	}
}

// The declared OCI registry names its host as a repository prefix or as a
// URL. Either form naming the image's host lets the engine send the upload;
// either form naming another host, or a URL carrying a credential, is refused
// before any upload is sent.
func TestOCIUploadReadsTheDeclaredHostInEitherForm(t *testing.T) {
	spectest.Proves(t, "cli/provider-publication", "uploads-go-to-the-credential-provider", "each-packed-member-goes-to-the-session")
	spectest.Proves(t, "oci/registry-fast-path-contract", "consumers-read-the-host-by-the-rules", "the-cli-sends-an-image-only-to-the-declared-host")
	for name, tc := range map[string]struct {
		declared func(host string) string
		refusal  string
	}{
		"a repository prefix":          {declared: func(host string) string { return host + "/team" }},
		"a URL":                        {declared: func(host string) string { return "http://" + host + "/team" }},
		"a prefix naming another host": {declared: func(string) string { return "other.example/team" }, refusal: "registries.oci.publish names other.example"},
		"a URL naming another host":    {declared: func(string) string { return "https://other.example/team" }, refusal: "registries.oci.publish names other.example"},
		"a URL carrying a credential":  {declared: func(host string) string { return "https://publisher:secret@" + host }, refusal: "without credentials"},
	} {
		t.Run(name, func(t *testing.T) {
			host := testOCIHost
			h := newPublicationHarness(t, providertest.Config{Bearer: publicationBearer, Hosts: []string{host}})
			job, imageDigest := addOCIMember(t, h, host, tc.declared(host))
			planned, internal := h.plan(nil, fixedAncestry{testRevision}, nil)
			results := h.execute(context.Background(), planned, internal, nil)

			upload := results[h.uploadKey(job)]
			if tc.refusal == "" {
				events := uploadEvents(t, upload)
				if upload == nil || upload.Status != "success" || len(events) != 1 || events[0].ArtifactDigest != imageDigest {
					t.Fatalf("upload: %s; events %+v", resultMessage(upload), events)
				}
				return
			}
			if upload == nil || upload.Status != "failed" || upload.Error == nil ||
				!strings.Contains(upload.Error.Message, tc.refusal) || strings.Contains(upload.Error.Message, "secret") {
				t.Fatalf("upload under a contradicting declaration: %s", resultMessage(upload))
			}
			if slices.Contains(h.session.recorded(), "upload") {
				t.Fatalf("ops %v after a contradicting declaration", h.session.recorded())
			}
		})
	}
}

// declaredOCIRegistryHost reads the host of either form, normalized as an
// image repository's host, and refuses an entry naming no host without
// printing it.
func TestDeclaredOCIRegistryHost(t *testing.T) {
	spectest.Proves(t, "oci/registry-fast-path-contract", "consumers-read-the-host-by-the-rules", "the-cli-normalizes-the-declared-registry-host")
	for declared, want := range map[string]string{
		"":                           "",
		"ghcr.io":                    "ghcr.io",
		"ghcr.io/team/":              "ghcr.io",
		"https://ghcr.io":            "ghcr.io",
		"https://ghcr.io/team":       "ghcr.io",
		"localhost:5000/team":        "localhost:5000",
		"http://localhost:5000/team": "localhost:5000",
		"docker.io/library":          "index.docker.io",
	} {
		project := &workspace.Project{Registries: map[string]json.RawMessage{}}
		if declared != "" {
			project.Registries["oci"] = json.RawMessage(registriesEntry("publish", declared))
		}
		if got, err := declaredOCIRegistryHost(project, "oci"); err != nil || got != want {
			t.Errorf("declaredOCIRegistryHost(%q) = %q, %v; want %q", declared, got, err, want)
		}
	}
	for _, declared := range []string{"publisher:secret@ghcr.io/team", "https://publisher:secret@ghcr.io", "https:///team", "https://ghcr.io:bad/secret"} {
		project := &workspace.Project{Registries: map[string]json.RawMessage{"oci": json.RawMessage(registriesEntry("publish", declared))}}
		if got, err := declaredOCIRegistryHost(project, "oci"); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("declaredOCIRegistryHost(%q) = %q, %v; want a refusal that does not print it", declared, got, err)
		}
	}
}

// An artifact changed after the descriptor named its digest is refused by
// digest before any byte reaches the registry: the provider re-hashes every
// file it reads from the outbox, and its refusal fails the upload with the
// code it names. Nothing is released.
func TestTamperedOutboxArtifactIsRefusedByDigest(t *testing.T) {
	spectest.Proves(t, "cli/provider-publication", "uploads-go-to-the-credential-provider", "a-tampered-artifact-is-refused-by-digest")
	npm := newNPMRegistry(t)
	h := newPublicationHarness(t, providertest.Config{Bearer: publicationBearer, Hosts: []string{serverHost(t, npm.server)}})
	outbox := stageOutbox(t, func(w *publicationoutbox.Writer) []extensionproto.OutboxMember {
		return []extensionproto.OutboxMember{npmOutboxMember(t, w, npm.server.URL, "/web", "@putnami/web", "1.2.3")}
	})
	tampered := t.TempDir()
	original, err := os.ReadFile(filepath.Join(outbox, "npm", "@putnami_web.tgz"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tampered, "npm"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tampered, "npm", "@putnami_web.tgz"), []byte(strings.ToUpper(string(original))), 0o644); err != nil {
		t.Fatal(err)
	}
	job := h.addMember("npm", "@putnami/web", "1.2.3", "web", map[string]string{"npm": registriesEntry("publish", npm.server.URL)}, fixtureScript{
		{"copy-tree", outbox, "$PUTNAMI_PUBLICATION_OUTBOX"},
		{"copy-tree", tampered, "$PUTNAMI_PUBLICATION_OUTBOX"},
	})
	planned, internal := h.plan(nil, fixedAncestry{testRevision}, nil)
	results := h.execute(context.Background(), planned, internal, nil)

	upload := results[h.uploadKey(job)]
	if upload == nil || upload.Status != "failed" || upload.Error == nil || !strings.Contains(upload.Error.Message, "digest mismatch") ||
		!strings.Contains(upload.Error.Message, registryproto.RefusalArtifactDigestMismatch) {
		t.Fatalf("upload of a tampered artifact: %s", resultMessage(upload))
	}
	if _, requests := npm.stored("@putnami/web", "1.2.3"); requests != 0 {
		t.Fatalf("the registry received %d requests", requests)
	}
	if slices.Contains(h.session.recorded(), "release") {
		t.Fatalf("ops %v after a tampered artifact", h.session.recorded())
	}
	if _, moved := h.provider.Head("putnami", "canary"); moved {
		t.Fatal("a tampered artifact moved the channel")
	}
}

// The provider's answer must name the packed artifact digest, and platforms
// only for an archive member, and only a put or archive member may be
// adopted: an upload answered otherwise fails, reports no
// published member, records no published image, and releases nothing.
func TestAnAnsweredDigestOtherThanThePackedOneFailsTheUpload(t *testing.T) {
	spectest.Proves(t, "cli/provider-publication", "uploads-go-to-the-credential-provider", "the-answered-digest-must-be-the-packed-one")
	spectest.Proves(t, "cli/provider-publication", "an-adopted-upload-names-the-plans-commit", "an-adopted-answer-for-another-version-fails")
	for name, tc := range map[string]struct {
		oci     bool
		answer  func(registryproto.UploadResult) registryproto.UploadResult
		refusal string
	}{
		"an npm member at another digest": {
			answer: func(registryproto.UploadResult) registryproto.UploadResult {
				return registryproto.UploadResult{Digest: digestFor('f')}
			},
			refusal: "the credential provider answered digest " + digestFor('f'),
		},
		"an OCI member at another digest": {
			oci: true,
			answer: func(registryproto.UploadResult) registryproto.UploadResult {
				return registryproto.UploadResult{Digest: digestFor('f')}
			},
			refusal: "the credential provider answered digest " + digestFor('f'),
		},
		"an npm member that says adopted": {
			answer: func(registryproto.UploadResult) registryproto.UploadResult {
				return registryproto.UploadResult{Digest: digestFor('f'), Adopted: true}
			},
			refusal: "only a put or archive member is adopted",
		},
		"an npm member with platforms": {
			answer: func(answer registryproto.UploadResult) registryproto.UploadResult {
				answer.Platforms = map[string]string{"linux/amd64": digestFor('f')}
				return answer
			},
			refusal: "answered platforms for the npm member @putnami/web, which has none",
		},
	} {
		t.Run(name, func(t *testing.T) {
			npm := newNPMRegistry(t)
			hosts := []string{testOCIHost, serverHost(t, npm.server)}
			slices.Sort(hosts)
			h := newPublicationHarness(t, providertest.Config{
				Bearer: publicationBearer, Hosts: hosts,
				UploadAnswer: func(_ registryproto.UploadParams, answer registryproto.UploadResult) registryproto.UploadResult {
					return tc.answer(answer)
				},
			})
			var job *jobmodel.ScheduledJob
			packed := ""
			if tc.oci {
				job, packed = addOCIMember(t, h, testOCIHost, testOCIHost)
			} else {
				outbox := stageOutbox(t, func(w *publicationoutbox.Writer) []extensionproto.OutboxMember {
					member := npmOutboxMember(t, w, npm.server.URL, "/web", "@putnami/web", "1.2.3")
					packed = member.NPM.Tarball.Digest
					return []extensionproto.OutboxMember{member}
				})
				job = h.addMember("npm", "@putnami/web", "1.2.3", "web", map[string]string{"npm": registriesEntry("publish", npm.server.URL)},
					fixtureScript{{"copy-tree", outbox, "$PUTNAMI_PUBLICATION_OUTBOX"}})
			}
			planned, internal := h.plan(nil, fixedAncestry{testRevision}, nil)
			results := h.execute(context.Background(), planned, internal, nil)

			upload := results[h.uploadKey(job)]
			if upload == nil || upload.Status != "failed" || upload.Error == nil || !strings.Contains(upload.Error.Message, tc.refusal) {
				t.Fatalf("upload answered otherwise: %s; want a refusal that says %q", resultMessage(upload), tc.refusal)
			}
			if answer := tc.answer(registryproto.UploadResult{}); answer.Digest != "" && !answer.Adopted && !strings.Contains(upload.Error.Message, packed) {
				t.Fatalf("the refusal %q does not name the packed digest %s", upload.Error.Message, packed)
			}
			if events := uploadEvents(t, upload); len(events) != 0 {
				t.Fatalf("a refused answer reported %+v", events)
			}
			if _, err := os.Stat(pkgmeta.PublishedImageManifestPath(filepath.Join(h.root, ".putnami", "out", "app", "~publish"))); !os.IsNotExist(err) {
				t.Fatalf("a refused answer recorded a published image (%v)", err)
			}
			if slices.Contains(h.session.recorded(), "release") {
				t.Fatalf("ops %v after a refused answer", h.session.recorded())
			}
			if _, moved := h.provider.Head("putnami", "canary"); moved {
				t.Fatal("a refused answer moved the channel")
			}
		})
	}
}

// Every packed member is checked against the plan before any upload: a member
// the plan does not select is refused, and a job that packed nothing
// published on its own route.
func TestPackedMembersAreCheckedAgainstThePlan(t *testing.T) {
	spectest.Proves(t, "cli/provider-publication", "uploads-go-to-the-credential-provider", "a-member-the-plan-does-not-select-is-refused")
	t.Run("a member the plan does not select", func(t *testing.T) {
		npm := newNPMRegistry(t)
		h := newPublicationHarness(t, providertest.Config{Bearer: publicationBearer, Hosts: []string{serverHost(t, npm.server)}})
		outbox := stageOutbox(t, func(w *publicationoutbox.Writer) []extensionproto.OutboxMember {
			return []extensionproto.OutboxMember{
				npmOutboxMember(t, w, npm.server.URL, "/web", "@putnami/other", "1.2.3"),
				npmOutboxMember(t, w, npm.server.URL, "/web", "@putnami/web", "1.2.3"),
			}
		})
		job := h.addMember("npm", "@putnami/web", "1.2.3", "web", map[string]string{"npm": registriesEntry("publish", npm.server.URL)},
			fixtureScript{{"copy-tree", outbox, "$PUTNAMI_PUBLICATION_OUTBOX"}})
		planned, internal := h.plan(nil, fixedAncestry{testRevision}, nil)
		results := h.execute(context.Background(), planned, internal, nil)
		upload := results[h.uploadKey(job)]
		if upload == nil || upload.Status != "failed" || upload.Error == nil || !strings.Contains(upload.Error.Message, "which the plan does not select") {
			t.Fatalf("upload of an unselected member: %s", resultMessage(upload))
		}
		if _, requests := npm.stored("@putnami/web", "1.2.3"); requests != 0 || slices.Contains(h.session.recorded(), "upload") {
			t.Fatalf("the registry received %d requests; ops %v", requests, h.session.recorded())
		}
	})
	t.Run("a job that packed nothing", func(t *testing.T) {
		h := newPublicationHarness(t, providertest.Config{})
		h.addMember("npm", "@putnami/web", "1.2.3", "web", nil, fixtureScript{})
		planned, internal := h.plan(nil, fixedAncestry{testRevision}, nil)
		publish := h.publish["npm"]
		publish.JobDef.Env = nil
		member := h.run.plan.SelectedMembers()[0]
		fixtureTask(t, publish.JobDef, fixtureScript{
			{"print", publishedMemberRuntimeLine(member, digestFor('e'))},
			{"print", releaseSetSuccessLine},
		})
		results := h.execute(context.Background(), planned, internal, nil)
		if upload := results[h.uploadKey(publish)]; upload == nil || upload.Status != "success" || len(upload.Events) != 0 {
			t.Fatalf("upload of an empty outbox: %s", resultMessage(upload))
		}
		if outcome := results[releaseSetResultKey]; outcome == nil || outcome.Status != "success" {
			t.Fatalf("release: %s", resultMessage(outcome))
		}
	})
}

// A channel head the ancestry snapshot does not hold is stated as not an
// ancestor, and the provider refuses the open: nothing is uploaded and no
// channel moves.
func TestNotForwardHeadIsRefusedAtOpen(t *testing.T) {
	spectest.Proves(t, "registry/credential-seam-contract", "nothing-moves-before-an-open", "the-cli-moves-no-channel-on-a-not-forward-open")
	const elsewhere = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	npm := newNPMRegistry(t)
	h := newPublicationHarness(t, providertest.Config{Bearer: publicationBearer, Hosts: []string{serverHost(t, npm.server)}})
	outbox := stageOutbox(t, func(w *publicationoutbox.Writer) []extensionproto.OutboxMember {
		return []extensionproto.OutboxMember{npmOutboxMember(t, w, npm.server.URL, "/web", "@putnami/web", "1.2.3")}
	})
	job := h.addMember("npm", "@putnami/web", "1.2.3", "web", map[string]string{"npm": registriesEntry("publish", npm.server.URL)},
		fixtureScript{{"copy-tree", outbox, "$PUTNAMI_PUBLICATION_OUTBOX"}})
	set := distribution.ReleaseSet{ProtocolVersion: distribution.ProtocolVersion, Namespace: "putnami", Members: []distribution.ReleaseSetMember{{
		Ecosystem: "npm", Coordinate: "@putnami/web", Version: "1.2.2", ArtifactDigest: digestFor('a'),
		Dependencies: []distribution.ReleaseSetDependency{}, SourceRevision: elsewhere, SelectionFingerprint: digestFor('b'),
	}}}
	ref, err := h.provider.SetHead("putnami", "canary", set)
	if err != nil {
		t.Fatal(err)
	}
	head := &distribution.ChannelHead{Ref: ref, Generation: 1, ReleaseSet: distribution.NormalizeReleaseSet(&set)}
	planned, internal := h.plan(map[string]*distribution.ChannelHead{"canary": head}, fixedAncestry{testRevision}, nil)
	if entry := h.run.open.Ancestry.Channels[0]; entry.HeadSourceRevision != elsewhere || entry.Ancestor {
		t.Fatalf("ancestry statement %+v, want %s stated as no ancestor", entry, elsewhere)
	}
	results := h.execute(context.Background(), planned, internal, nil)

	open := results[publicationOpenKey]
	if open == nil || open.Status != "failed" || open.Error == nil || !strings.Contains(open.Error.Message, registryproto.RefusalNotForward) {
		t.Fatalf("open: %s", resultMessage(open))
	}
	if upload := results[h.uploadKey(job)]; upload == nil || upload.Status == "success" {
		t.Fatalf("upload after a refused open: %s", resultMessage(upload))
	}
	if ops := h.session.recorded(); slices.Contains(ops, "upload") || slices.Contains(ops, "release") {
		t.Fatalf("ops %v after a refused open", ops)
	}
	if current, _ := h.provider.Head("putnami", "canary"); current != ref || h.provider.Releases() != 0 {
		t.Fatal("a refused open moved the channel")
	}
	if _, requests := npm.stored("@putnami/web", "1.2.3"); requests != 0 {
		t.Fatalf("the registry received %d requests", requests)
	}
}

// protocols/distribution ADR a-publication-may-reuse-a-member-another-channel-published-with-the-same-fingerprint through the reference provider: a plan that
// builds web and reuses lib from pr-7 opens with web alone, uploads web alone,
// and releases a set carrying pr-7's lib record rebound to this commit and to
// the tree web was built from. The provider accepts that release, and canary
// moves to the set.
func TestReferenceProviderReleasesAPlanThatReusesAMember(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "release-set-reuse-channel", "a-selected-member-is-released-from-the-reuse-channel")
	npm := newNPMRegistry(t)
	h := newPublicationHarness(t, providertest.Config{Bearer: publicationBearer, Hosts: []string{serverHost(t, npm.server)}})
	outbox := stageOutbox(t, func(w *publicationoutbox.Writer) []extensionproto.OutboxMember {
		return []extensionproto.OutboxMember{npmOutboxMember(t, w, npm.server.URL, "/web", "@putnami/web", "1.2.3")}
	})
	h.addMember("npm", "@putnami/web", "1.2.3", "web", map[string]string{"npm": registriesEntry("publish", npm.server.URL)},
		fixtureScript{{"copy-tree", outbox, "$PUTNAMI_PUBLICATION_OUTBOX"}})
	h.members[0].SourceTree = testTree
	lib := distribution.ReleaseSetMember{
		Ecosystem: "npm", Coordinate: "@putnami/lib", Version: "1.1.0", ArtifactDigest: digestFor('c'),
		Dependencies: []distribution.ReleaseSetDependency{}, SourceRevision: reuseTestRevision, SelectionFingerprint: digestFor('9'),
		SourceTree: strings.Repeat("d", 40),
	}
	pullRequest := distribution.ReleaseSet{ProtocolVersion: distribution.ProtocolVersion, Namespace: "putnami", Members: []distribution.ReleaseSetMember{lib}}
	ref, err := h.provider.SetHead("putnami", "pr-7", pullRequest)
	if err != nil {
		t.Fatal(err)
	}
	h.reuseMember("pr-7", &distribution.ChannelHead{Ref: ref, Generation: 1, ReleaseSet: distribution.NormalizeReleaseSet(&pullRequest)}, lib, "/lib", testTree)
	planned, internal := h.plan(nil, fixedAncestry{testRevision}, nil)
	if opened := h.run.open.Plan; len(opened.Members) != 1 || opened.Members[0].Coordinate != "@putnami/web" || !slices.Equal(opened.Channels, []string{"canary"}) {
		t.Fatalf("open plan = %+v, want web alone on canary", opened)
	}
	results := h.execute(context.Background(), planned, internal, nil)

	if outcome := results[releaseSetResultKey]; outcome == nil || outcome.Status != "success" {
		t.Fatalf("release: %s", resultMessage(outcome))
	}
	canary, moved := h.provider.Head("putnami", "canary")
	if !moved || h.provider.Releases() != 1 {
		t.Fatal("the provider did not release the set that reuses lib")
	}
	set, _ := h.provider.ReleaseSet(canary)
	rebound := lib
	rebound.SourceRevision, rebound.SourceTree = testRevision, testTree
	for _, member := range set.Members {
		if member.SourceTree != testTree {
			t.Fatalf("released %s carries tree %q, want the run's %q on every member", member.Coordinate, member.SourceTree, testTree)
		}
		if member.Coordinate == lib.Coordinate && !releaseSetE2EMembersEqual(member, rebound) {
			t.Fatalf("released lib = %+v, want pr-7's record rebound to this commit %+v", member, rebound)
		}
	}
	if len(set.Members) != 2 {
		t.Fatalf("released set = %+v, want web and lib", set.Members)
	}
	if current, _ := h.provider.Head("putnami", "pr-7"); current != ref {
		t.Fatal("the release moved the reuse channel")
	}
	if data, _ := npm.stored("@putnami/lib", "1.1.0"); data != nil {
		t.Fatal("the run uploaded the reused member")
	}
	if data, _ := npm.stored("@putnami/web", "1.2.3"); data == nil {
		t.Fatal("the run did not upload the member it built")
	}
}

// A release the provider refuses fails the run with a bounded error that
// names the code, and no channel moves.
func TestReleaseNamingAMemberWithNoArtifactIsRefusedWithABoundedError(t *testing.T) {
	spectest.Proves(t, "cli/provider-publication", "open-credential-release-through-one-provider", "a-refused-release-moves-no-channel")
	npm := newNPMRegistry(t)
	h := newPublicationHarness(t, providertest.Config{
		Bearer: publicationBearer, Hosts: []string{serverHost(t, npm.server)},
		Stored: func(string, string, string) (string, bool) { return "", false },
	})
	outbox := stageOutbox(t, func(w *publicationoutbox.Writer) []extensionproto.OutboxMember {
		return []extensionproto.OutboxMember{npmOutboxMember(t, w, npm.server.URL, "/web", "@putnami/web", "1.2.3")}
	})
	h.addMember("npm", "@putnami/web", "1.2.3", "web", map[string]string{"npm": registriesEntry("publish", npm.server.URL)},
		fixtureScript{{"copy-tree", outbox, "$PUTNAMI_PUBLICATION_OUTBOX"}})
	planned, internal := h.plan(nil, fixedAncestry{testRevision}, nil)
	results := h.execute(context.Background(), planned, internal, nil)

	outcome := results[releaseSetResultKey]
	if outcome == nil || outcome.Status != "failed" || outcome.Error == nil ||
		!strings.Contains(outcome.Error.Message, registryproto.RefusalArtifactMissing) || len(outcome.Error.Message) > 1024 {
		t.Fatalf("release of a member with no artifact: %s", resultMessage(outcome))
	}
	if _, moved := h.provider.Head("putnami", "canary"); moved || h.provider.Releases() != 0 {
		t.Fatal("a refused release moved the channel")
	}
}

// A run whose provider negotiated publication-v1 resolves through that
// session: no provider process starts, and a provider failure fails the
// publish instead of falling back to one.
func TestResolveRunsThroughTheSessionNotTheNestedProvider(t *testing.T) {
	spectest.Proves(t, "cli/provider-publication", "open-credential-release-through-one-provider", "resolve-runs-through-the-session")
	ctx := context.Background()
	useReleaseSetProvenance(t, nil)
	nested := 0
	previous := newReleaseSetProvider
	newReleaseSetProvider = func(context.Context, *extension.ResolvedProvider) (releaseSetProvider, error) {
		nested++
		return nil, fmt.Errorf("no provider process may start")
	}
	t.Cleanup(func() { newReleaseSetProvider = previous })
	_, session := newSessionPublication(t, providertest.Config{})
	restore := InstallPublicationProvider(func(context.Context) (PublicationProvider, error) { return session, nil })
	t.Cleanup(restore)

	ws, upstream, downstream := releaseSetE2EWorkspace(t, "1.0.0")
	run := releaseSetE2EPrepare(t, ctx, releaseSetE2EAllOptions(), ws, []*workspace.Project{upstream, downstream})
	if !run.Publication() || nested != 0 {
		t.Fatalf("publication %t, nested provider started %d times", run.Publication(), nested)
	}
	if ops := session.recorded(); !slices.Equal(ops, []string{"resolve"}) {
		t.Fatalf("ops %v, want one resolve through the session", ops)
	}

	failing := InstallPublicationProvider(func(context.Context) (PublicationProvider, error) {
		return nil, fmt.Errorf("the credential provider failed to start")
	})
	defer failing()
	if _, err := PrepareReleaseSet(ctx, releaseSetE2EAllOptions(), ws, []*workspace.Project{upstream, downstream},
		releaseSetE2EDiscovery(), releaseSetTestFingerprints(t, ws)); err == nil || nested != 0 {
		t.Fatalf("a failed provider: %v, nested provider started %d times", err, nested)
	}
}

// Without a publication-v1 echo the run publishes as before: the provider
// process resolves and releases, the publication job uploads itself, and the
// plan holds no open and no upload node.
func TestLegacyPathIsUnchangedWhenTheCapabilityIsNotEchoed(t *testing.T) {
	spectest.Proves(t, "cli/provider-publication", "open-credential-release-through-one-provider", "without-the-echo-the-legacy-path-runs")
	ctx := context.Background()
	useReleaseSetProvenance(t, nil)
	ledger := newReleaseSetE2ELedger()
	factoryCalls := useReleaseSetE2EProvider(t, ledger)
	restore := InstallPublicationProvider(func(context.Context) (PublicationProvider, error) { return nil, nil })
	t.Cleanup(restore)

	root := t.TempDir()
	project := &workspace.Project{
		ID: "/app", Name: "@putnami/app", Path: "app", Version: "1.0.0", Type: "library", Publish: []string{"npm"},
		Metadata: releaseSetProjectMetadata(t, "npm", "@putnami/app"),
	}
	if err := os.MkdirAll(filepath.Join(root, project.Path), 0o755); err != nil {
		t.Fatal(err)
	}
	ws := workspace.NewWorkspace(root, &wsproto.Config{Name: "putnami"}, []*workspace.Project{project})
	run := releaseSetE2EPrepare(t, ctx, releaseSetE2EAllOptions(), ws, []*workspace.Project{project})
	if run.Publication() || *factoryCalls != 1 {
		t.Fatalf("publication %t, provider process started %d times", run.Publication(), *factoryCalls)
	}
	member := run.Plan().SelectedMembers()[0]
	owner := &modelextension.ExtensionDescription{Name: "test-provider", Path: root}
	environ := filepath.Join(root, "environ")
	packageJob := &jobmodel.ScheduledJob{Project: project, Extension: owner, JobDef: &modelextension.JobDefinition{
		Name: "package~npm", CommandName: "package", StepID: "npm", ExtensionName: owner.Name,
	}}
	fixtureTask(t, packageJob.JobDef, fixtureScript{{"print", releaseSetSuccessLine}})
	publish := &jobmodel.ScheduledJob{Project: project, Extension: owner, JobDef: &modelextension.JobDefinition{
		Name: "publish~npm", CommandName: "publish", StepID: "npm", ExtensionName: owner.Name, Traits: registryPublication,
	}, DependsOn: []string{packageJob.Key()}}
	fixtureTask(t, publish.JobDef, fixtureScript{
		{"write-environ", environ},
		{"print", publishedMemberRuntimeLine(member, digestFor('c'))},
		{"print", releaseSetSuccessLine},
	})
	planned, err := run.AttachPlan([]*jobmodel.ScheduledJob{packageJob, publish})
	if err != nil {
		t.Fatal(err)
	}
	if err := run.BindPublication(nil, nil); err != nil || run.open != nil {
		t.Fatalf("bind without publication-v1: %v, open %v", err, run.open)
	}
	planned, internal, err := run.AttachBarrier(planned)
	if err != nil || len(internal) != 0 || len(planned) != 2 {
		t.Fatalf("legacy plan: %d nodes, %d internal, %v", len(planned), len(internal), err)
	}
	runCtx, closeOutboxes, err := run.PublicationContext(ctx)
	if err != nil || runCtx != ctx {
		t.Fatalf("legacy publication context changed: %v", err)
	}
	defer closeOutboxes()
	result := scheduler.RunPlan(runCtx, scheduler.RunRequest{
		Workspace: ws, Plan: planned, Config: scheduler.SchedulerConfig{MaxParallel: 1, NoCache: true}, Renderer: &mockRenderer{},
	})
	run.Finalizer(runCtx)(result.Results)
	outcome := releaseSetE2EOutcome(t, result.Results)
	if released := ledger.mustReleaseSet(t, outcome.Ref); released.Members[0].ArtifactDigest != digestFor('c') {
		t.Fatalf("released %+v", released.Members)
	}
	dump, err := os.ReadFile(environ)
	if err != nil || strings.Contains(string(dump), extensionproto.PublicationOutboxEnv+"=") {
		t.Fatalf("the legacy publication job received an outbox (%v)", err)
	}
}

// readPublishedImageManifest decodes the publish-owned verified image record.
func readPublishedImageManifest(publishOutputDir string) (*pkgmeta.PublishedImageManifest, error) {
	data, err := os.ReadFile(pkgmeta.PublishedImageManifestPath(publishOutputDir))
	if err != nil {
		return nil, err
	}
	var manifest pkgmeta.PublishedImageManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, err
	}
	return &manifest, nil
}
