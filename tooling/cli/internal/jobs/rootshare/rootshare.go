// Package rootshare answers the digest of a project's share of a
// workspace-root file, such as bun.lock: it asks the extension that lists the
// file in its workspace adapter's rootShares, through the workspace protocol's
// root-share call, and keeps each answer for the length of the process, and in
// a record for the next runs, by the file's content digest. The task keys read
// the share of the file in the tree (ShareRootFile), and --impacted compares
// the shares of its bytes at the diff base and in the tree (RootFileShares).
//
// Each share is a function of the file's bytes and its project alone,
// whatever other projects a request asks (wsproto.RootShareRequest), so a
// share kept for one content digest serves every run, checkout and plan that
// reads the same bytes, and one call asks every project at once. An extension
// that cannot digest a project's share answers it unattributed: that project
// keys the whole file, and that answer is kept too; a file unattributed as a
// whole keys every asked project on the whole file, kept the same way. A call
// that fails, or an answer core rejects, keys the whole file for the rest of
// the process and is never kept between runs, so the next run asks again.
package rootshare

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/store"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// provider answers one root-share request for one extension.
// workspace.ExecProbeProvider is the production provider.
type provider interface {
	ShareRootFiles(wsproto.RootShareRequest) (wsproto.RootShareResult, error)
}

// Resolver answers root-share queries for a set of extensions. It is safe for
// concurrent use: answers are kept under one lock, and the calls to one
// extension run one at a time, so a query that waits for a call reads its
// answer.
type Resolver struct {
	// listed maps an extension's name to the root files its workspace adapter
	// lists in rootShares.
	listed map[string][]string
	// newProvider builds an extension's provider on its first call; nil when
	// the extension cannot be asked.
	newProvider func(name string) provider

	// records are the answers kept between runs; nil keeps none.
	records *records

	mu        sync.Mutex
	providers map[string]provider
	files     map[fileKey]*fileAnswers
	// interest are the projects a plan's keys will ask about, by extension
	// and file (PrimeRootShares): the first call for a file asks for all of
	// them.
	interest map[interestKey]map[string]bool
	calls    map[string]*sync.Mutex
}

// fileKey names one root file's bytes as one extension shares them out.
type fileKey struct {
	extension, path, digest string
}

// interestKey names one root file of one extension, whatever its bytes.
type interestKey struct {
	extension, path string
}

// fileAnswers is what the resolver knows of one fileKey.
type fileAnswers struct {
	// shares holds each answered project's share digest, "" for a project
	// that keys the whole file.
	shares map[string]string
	// reasons holds why the extension could not digest a project's share,
	// for the answers of this process.
	reasons map[string]string
	// loaded says the record was read.
	loaded bool
	// failed says why the extension did not answer during this process:
	// every project keys the whole file until the process ends.
	failed error
}

// New returns the resolver for the workspace ws and the extensions a run
// loaded. The first extension of a name wins, so a caller lists the
// descriptions its runtime phase prepared first. An extension's runtime is
// prepared on its first call when the run has not prepared it, as a workspace
// probe's provider is, and preparation lands in report, which may be nil. ctx
// scopes the preparation and every call.
func New(ctx context.Context, ws *workspacemodel.Workspace, extensions []*extensionmodel.ExtensionDescription, report *scheduler.PreparationReport) *Resolver {
	byName := make(map[string]*extensionmodel.ExtensionDescription, len(extensions))
	for _, ext := range extensions {
		if ext != nil && byName[ext.Name] == nil {
			byName[ext.Name] = ext
		}
	}
	resolver := newResolver(extensions, func(name string) provider {
		ext := byName[name]
		if ext == nil {
			return nil
		}
		return &workspace.ExecProbeProvider{
			Extension:         ext.Name,
			Dir:               ws.Root,
			Context:           ctx,
			Resolve:           runtimeResolver(ctx, ws, ext, report),
			PreparedBeforeRun: !extension.StartsRepositoryCode(ws.Root, ext),
		}
	})
	resolver.records = newRecords(store.ResolveArtifactStoreRoot(ws.Root), ws.Root, byName)
	return resolver
}

// newResolver is New with the provider of each extension built by
// newProvider.
func newResolver(extensions []*extensionmodel.ExtensionDescription, newProvider func(string) provider) *Resolver {
	listed := make(map[string][]string, len(extensions))
	for _, ext := range extensions {
		if ext == nil {
			continue
		}
		if _, known := listed[ext.Name]; known {
			continue
		}
		listed[ext.Name] = nil
		if ext.Workspace != nil {
			listed[ext.Name] = slices.Clone(ext.Workspace.RootShares)
		}
	}
	return &Resolver{
		listed:      listed,
		newProvider: newProvider,
		providers:   make(map[string]provider),
		files:       make(map[fileKey]*fileAnswers),
		interest:    make(map[interestKey]map[string]bool),
		calls:       make(map[string]*sync.Mutex),
	}
}

// runtimeResolver prepares the runtime of ext on first use and returns its
// executable. A run that prepared it in its runtime phase reads the
// executable it recorded. A preparation that failed fails every later call
// with its error, so one broken runtime is prepared once per resolver. The
// calls to one extension run one at a time, so the closure needs no lock.
func runtimeResolver(ctx context.Context, ws *workspacemodel.Workspace, ext *extensionmodel.ExtensionDescription, report *scheduler.PreparationReport) func() (string, error) {
	var failed error
	return func() (string, error) {
		if ext.RuntimeExecutable == "" && failed == nil {
			failed = scheduler.SynchronizeExtensionRuntimes(ctx, ws, []*extensionmodel.ExtensionDescription{ext}, report)
		}
		if failed != nil {
			return "", failed
		}
		return ext.RuntimeExecutable, nil
	}
}

// valid reports whether the resolver may ask about query: an extension that
// lists the file, a file at the workspace root and a project below it.
func (r *Resolver) valid(query store.RootShareQuery) bool {
	return query.Root != "" && r.shares(query.Extension, query.Path) && askable(query.Project)
}

// shares reports whether extension lists path, a file at the workspace root,
// in rootShares.
func (r *Resolver) shares(extension, path string) bool {
	if !slices.Contains(r.listed[extension], path) {
		return false
	}
	cleaned, ok := wsproto.NormalizeProbePath(path)
	return ok && cleaned == path && filepath.Base(path) == path
}

// askable reports whether project names a project the request may carry: a
// clean relative slash path below the workspace root.
func askable(project string) bool {
	cleaned, ok := wsproto.NormalizeProbePath(project)
	return ok && cleaned == project && project != wsproto.ProbeRootPath
}

// PrimeRootShares names the projects the plan's keys will ask about, so the
// first call for a file asks the extension for all of them at once. It asks
// nothing. A nil resolver primes nothing.
func (r *Resolver) PrimeRootShares(queries []store.RootShareQuery) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, query := range queries {
		if r.valid(query) {
			r.interestedLocked(query)
		}
	}
}

// Watch names, for each extension of recorded, the probe answers a run
// adopted, every project below the workspace root its probe watches a root
// file it shares out for: the first call for the file asks the extension for
// all of them at once, and the record serves every later run that asks about
// one of them, whatever it selects. It asks nothing. A nil resolver watches
// nothing.
func (r *Resolver) Watch(recorded []wsproto.ProbeResult) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, result := range recorded {
		files := r.listed[result.Extension]
		if len(files) == 0 {
			continue
		}
		for _, project := range result.Projects {
			path, ok := wsproto.NormalizeProbePath(project.Path)
			if !ok || !askable(path) {
				continue
			}
			for _, watched := range project.WatchedFiles {
				if file, ok := wsproto.NormalizeProbePath(watched); ok && slices.Contains(files, file) {
					r.interestedLocked(store.RootShareQuery{Extension: result.Extension, Path: file, Project: path})
				}
			}
		}
	}
}

func (r *Resolver) interestedLocked(query store.RootShareQuery) {
	key := interestKey{extension: query.Extension, path: query.Path}
	if r.interest[key] == nil {
		r.interest[key] = make(map[string]bool)
	}
	r.interest[key][query.Project] = true
}

// ShareRootFile returns the digest of query.Project's share of the root file
// whose bytes have the SHA-256 raw, or "" when the task keys the whole file:
// the extension does not list the file, answers it unattributed, or did not
// answer. A nil resolver answers "" to every query.
func (r *Resolver) ShareRootFile(query store.RootShareQuery, raw []byte) string {
	if r == nil || len(raw) != sha256.Size {
		return ""
	}
	r.mu.Lock()
	valid := r.valid(query)
	if valid {
		r.interestedLocked(query)
	}
	r.mu.Unlock()
	if !valid {
		return ""
	}
	key := fileKey{extension: query.Extension, path: query.Path, digest: hex.EncodeToString(raw)}
	if share, ok := r.answered(key, query.Project); ok {
		return share
	}
	call := r.call(query.Extension)
	call.Lock()
	defer call.Unlock()
	// A call that held the lock may have answered this project.
	if share, ok := r.answered(key, query.Project); ok {
		return share
	}
	r.load(key)
	if share, ok := r.answered(key, query.Project); ok {
		return share
	}
	return r.ask(key, query)
}

// answered returns the share the resolver knows for project in key, and
// whether it knows one.
func (r *Resolver) answered(key fileKey, project string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	answers := r.files[key]
	if answers == nil {
		return "", false
	}
	if answers.failed != nil {
		return "", true
	}
	share, ok := answers.shares[project]
	return share, ok
}

// answersLocked returns the answers of key, creating them.
func (r *Resolver) answersLocked(key fileKey) *fileAnswers {
	answers := r.files[key]
	if answers == nil {
		answers = &fileAnswers{shares: make(map[string]string), reasons: make(map[string]string)}
		r.files[key] = answers
	}
	return answers
}

// load reads the record of key once per process, and keeps every share it
// holds that the process does not know yet.
func (r *Resolver) load(key fileKey) {
	r.mu.Lock()
	answers := r.answersLocked(key)
	loaded := answers.loaded
	answers.loaded = true
	r.mu.Unlock()
	if loaded {
		return
	}
	recorded, ok := r.records.read(key)
	if !ok {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for project, share := range recorded {
		if _, known := answers.shares[project]; !known {
			answers.shares[project] = share
		}
	}
}

// ask asks the extension, in one call, for query.Project's share of the file
// in the tree and that of every other project of interest it holds no answer
// for, keeps and records the answer, and returns query.Project's share. The
// caller holds the extension's call lock. A file whose bytes no longer have
// the asked digest is keyed whole by the key that read them, and nothing is
// kept.
func (r *Resolver) ask(key fileKey, query store.RootShareQuery) string {
	content, err := os.ReadFile(filepath.Join(query.Root, query.Path)) //nolint:gosec // a root file the extension lists
	if err != nil {
		return ""
	}
	if sum := sha256.Sum256(content); hex.EncodeToString(sum[:]) != key.digest {
		return ""
	}
	r.askContent(key, content, query.Project)
	share, _ := r.answered(key, query.Project)
	return share
}

// askContent asks the extension, in one call, for project's share of
// content, the bytes key names, and that of every other project of interest
// it holds no answer for, and keeps and records the answer. A call that fails
// or an answer core rejects keys every project of key whole for the rest of
// the process. The caller holds the extension's call lock.
func (r *Resolver) askContent(key fileKey, content []byte, project string) {
	p := r.provider(key.extension)
	if p == nil {
		r.fail(key, errors.New("its runtime cannot be started"))
		return
	}
	projects := r.batch(key, project)
	result, err := p.ShareRootFiles(wsproto.RootShareRequest{
		Version:   wsproto.RootShareProtocolVersion,
		Extension: key.extension,
		Files:     []wsproto.RootShareQuery{{Path: key.path, Content: content, Projects: projects}},
	})
	if err == nil && (len(result.Files) != 1 || result.Files[0].Path != key.path) {
		err = fmt.Errorf("it answered %d files, not %s alone", len(result.Files), key.path)
	}
	if err != nil {
		r.fail(key, err)
		return
	}
	decided, reasons, ok := decide(result.Files[0], projects)
	if !ok {
		r.fail(key, errors.New("its answer does not give exactly the asked shares"))
		return
	}
	r.mu.Lock()
	answers := r.answersLocked(key)
	for project, share := range decided {
		answers.shares[project] = share
	}
	maps.Copy(answers.reasons, reasons)
	all := maps.Clone(answers.shares)
	r.mu.Unlock()
	r.records.write(key, all)
}

// RootFileShares returns each of projects' share of the root file path whose
// bytes are content, as extension shares it out (workspace.RootShareSource):
// its digest, or, for a project that keys the whole file, why. It reads the
// answers this process and the records hold for the same bytes, and asks the
// extension, in one call, for the projects they lack. It fails when the
// extension does not list path or a project cannot be asked, and when the
// extension did not answer for these bytes during this process.
func (r *Resolver) RootFileShares(extension, path string, content []byte, projects []string) (map[string]workspace.RootShare, error) {
	if r == nil {
		return nil, errors.New("no share resolver")
	}
	r.mu.Lock()
	if !r.shares(extension, path) {
		r.mu.Unlock()
		return nil, fmt.Errorf("%s does not share out %s", extension, path)
	}
	for _, project := range projects {
		if !askable(project) {
			r.mu.Unlock()
			return nil, fmt.Errorf("project %q cannot be asked", project)
		}
		r.interestedLocked(store.RootShareQuery{Extension: extension, Path: path, Project: project})
	}
	r.mu.Unlock()
	sum := sha256.Sum256(content)
	key := fileKey{extension: extension, path: path, digest: hex.EncodeToString(sum[:])}
	call := r.call(extension)
	call.Lock()
	defer call.Unlock()
	r.load(key)
	for _, project := range projects {
		if _, ok := r.answered(key, project); !ok {
			r.askContent(key, content, project)
			break
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	answers := r.answersLocked(key)
	if answers.failed != nil {
		return nil, answers.failed
	}
	shares := make(map[string]workspace.RootShare, len(projects))
	for _, project := range projects {
		digest, ok := answers.shares[project]
		if !ok {
			return nil, fmt.Errorf("it gave no share for %s", project)
		}
		share := workspace.RootShare{Digest: digest}
		if digest == "" {
			share.Reason = cmp.Or(answers.reasons[project], "a recorded answer keys it on the whole file")
		}
		shares[project] = share
	}
	return shares, nil
}

// decide returns what answer gives each of the asked projects: its share
// digest, or "" when the answer is unattributed as a whole or for that
// project, which then keys the whole file, with the reason. It reports false
// for an answer that does not give exactly the asked projects or gives a
// share no answer could give; the provider checks an answer against its
// request, so a rejected one keys the whole file for this process alone.
func decide(answer wsproto.RootShareAnswer, projects []string) (map[string]string, map[string]string, bool) {
	decided := make(map[string]string, len(projects))
	reasons := make(map[string]string)
	if answer.Unattributed != "" {
		for _, project := range projects {
			decided[project] = ""
			reasons[project] = answer.Unattributed
		}
		return decided, reasons, true
	}
	for _, share := range answer.Shares {
		if !slices.Contains(projects, share.Project) {
			return nil, nil, false
		}
		switch {
		case share.Unattributed != "":
			decided[share.Project] = ""
			reasons[share.Project] = share.Unattributed
		case shareDigest(share.Digest):
			decided[share.Project] = share.Digest
		default:
			return nil, nil, false
		}
	}
	if len(decided) != len(projects) || len(answer.Shares) != len(projects) {
		return nil, nil, false
	}
	return decided, reasons, true
}

// batch returns the projects to ask about key with project: project and every
// other project of interest the resolver holds no answer for, sorted.
func (r *Resolver) batch(key fileKey, project string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	answers := r.answersLocked(key)
	projects := []string{project}
	for candidate := range r.interest[interestKey{extension: key.extension, path: key.path}] {
		if _, known := answers.shares[candidate]; known || candidate == project || !askable(candidate) {
			continue
		}
		projects = append(projects, candidate)
	}
	sort.Strings(projects)
	return projects
}

// fail keys every project of key whole for the rest of the process, for
// cause.
func (r *Resolver) fail(key fileKey, cause error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answersLocked(key).failed = cause
}

// call returns the lock that serializes the calls to one extension.
func (r *Resolver) call(extension string) *sync.Mutex {
	r.mu.Lock()
	defer r.mu.Unlock()
	call := r.calls[extension]
	if call == nil {
		call = &sync.Mutex{}
		r.calls[extension] = call
	}
	return call
}

// provider returns an extension's provider, building it on first use. The
// caller holds the extension's call lock.
func (r *Resolver) provider(extension string) provider {
	r.mu.Lock()
	p, ok := r.providers[extension]
	r.mu.Unlock()
	if ok {
		return p
	}
	p = r.newProvider(extension)
	r.mu.Lock()
	r.providers[extension] = p
	r.mu.Unlock()
	return p
}
